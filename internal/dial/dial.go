// Package dial owns upstream resolution, address policy and TLS.
package dial

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	_ "golang.org/x/crypto/x509roots/fallback"
	"golang.org/x/net/http/httpproxy"
	"golang.org/x/net/proxy"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
)

type Stage string

const (
	StageDNS   Stage = "dns"
	StageTCP   Stage = "tcp"
	StageProxy Stage = "proxy"
	StageTLS   Stage = "tls"
)

type Error struct {
	Stage Stage
	Class string
	cause error
}

func (e *Error) Error() string        { return string(e.Stage) + ": " + e.Class }
func (e *Error) GoString() string     { return e.Error() }
func (e *Error) Is(target error) bool { return errors.Is(e.cause, target) }
func failure(stage Stage, e error) *Error {
	class := "unreachable"
	var ne net.Error
	var cert *tls.CertificateVerificationError
	var dns *net.DNSError
	switch {
	case errors.As(e, &ne) && ne.Timeout():
		class = "timeout"
	case errors.As(e, &cert):
		class = "cert_invalid"
	case errors.As(e, &dns) && dns.IsNotFound:
		class = "no_such_host"
	case stage == StageTLS:
		class = "handshake"
	case stage == StageTCP:
		class = "refused"
	}
	return &Error{stage, class, e}
}

type Timings struct {
	DNS, TCP, Proxy, TLS time.Duration
	Local                string
}

type Dialer interface {
	Dial(context.Context, core.Endpoint) (*Conn, Timings, error)
}

type Options struct {
	Roots         *x509.CertPool
	AllowPrivate  bool
	UpstreamProxy string
	Registry      *scrub.Registry
}

type Client struct {
	opts  Options
	cache tls.ClientSessionCache
}

func New(opts Options) *Client { return &Client{opts, tls.NewLRUClientSessionCache(128)} }

type counter struct {
	net.Conn
	sent       atomic.Uint64
	ready      atomic.Bool
	deadlineAt atomic.Int64
}

func (c *counter) Write(b []byte) (int, error) {
	if c.ready.Load() {
		now := time.Now()
		d := now.UnixNano() - c.deadlineAt.Load()
		if d < 0 || d >= int64(15*time.Second) {
			c.deadlineAt.Store(now.UnixNano())
			c.SetWriteDeadline(now.Add(time.Minute))
		}
	}
	n, e := c.Conn.Write(b)
	c.sent.Add(uint64(n))
	return n, e
}

type Conn struct {
	*tls.Conn
	raw   *counter
	base  uint64
	slash atomic.Int64
}

// Prepare preserves double-slash origin-form targets. URL.RequestURI adds
// a scheme to these opaque URLs, so temporarily escape one byte and restore
// it in the request line immediately above TLS.
func (c *Conn) Prepare(req *http.Request) {
	if strings.HasPrefix(req.URL.Opaque, "//") {
		req.URL.Opaque = "/!" + req.URL.Opaque[2:]
		c.slash.Store(int64(len(req.Method) + 3))
	}
}

func (c *Conn) Write(p []byte) (int, error) {
	if n := c.slash.Load(); n > 0 {
		if n > int64(len(p)) {
			c.slash.Add(-int64(len(p)))
		} else {
			c.slash.Store(0)
			if p[n-1] != '!' {
				return 0, errors.New("invalid request target offset")
			}
			p = append([]byte(nil), p...)
			p[n-1] = '/'
		}
	}
	return c.Conn.Write(p)
}

func (c *Conn) Sent() uint64 { return c.raw.sent.Load() - c.base }

// Abort interrupts stalled reads and writes without waiting for TLS shutdown.
func (c *Conn) Abort() { c.raw.Close() }

var blocked = []netip.Prefix{
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("::/96"), netip.MustParsePrefix("fec0::/10"),
}

func Allowed(ip netip.Addr) bool {
	for _, prefix := range blocked {
		if prefix.Contains(ip) {
			return false
		}
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	if ip.Is4() {
		a := ip.As4()
		return a[0] != 0 && a[0] < 224
	}
	return true
}

func Address(u *url.URL) string {
	p := u.Port()
	if p == "" {
		p = "443"
	}
	return net.JoinHostPort(u.Hostname(), p)
}

func (d *Client) Dial(ctx context.Context, ep core.Endpoint) (*Conn, Timings, error) {
	var t Timings
	if ep.Base == nil || ep.Base.Scheme != "https" || ep.Base.Hostname() == "" || ep.Base.User != nil {
		return nil, t, &Error{StageTLS, "invalid_origin", nil}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, t, e := d.connect(ctx, ep)
	if e != nil {
		return nil, t, e
	}
	var c *Conn
	c, t.TLS, e = d.Handshake(ctx, raw, ep)
	return c, t, e
}

// Handshake secures raw for ep and reports how long it took. It closes raw
// when the handshake fails.
func (d *Client) Handshake(ctx context.Context, raw net.Conn, ep core.Endpoint) (*Conn, time.Duration, error) {
	count := &counter{Conn: raw}
	s := tls.Client(count, &tls.Config{ServerName: ep.Base.Hostname(), NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12, RootCAs: d.opts.Roots, ClientSessionCache: d.cache})
	start := time.Now()
	ctx, stop := context.WithTimeout(ctx, 7*time.Second)
	defer stop()
	e := s.HandshakeContext(ctx)
	elapsed := time.Since(start)
	if e != nil {
		raw.Close()
		return nil, elapsed, failure(StageTLS, e)
	}
	count.ready.Store(true)
	return &Conn{Conn: s, raw: count, base: count.sent.Load()}, elapsed, nil
}

var ErrProxy = errors.New("invalid upstream proxy, expected http, socks5 or socks5h")

// Proxy resolves the upstream proxy setting for target and returns nil for a
// direct connection. "env" reads HTTPS_PROXY, then ALL_PROXY, and connects
// directly to targets that NO_PROXY lists. A nil target skips NO_PROXY.
func Proxy(setting string, target *url.URL) (*url.URL, error) {
	if setting == "" {
		return nil, nil
	}
	raw := setting
	var env *httpproxy.Config
	if setting == "env" {
		env = httpproxy.FromEnvironment()
		raw = cmp.Or(env.HTTPSProxy, os.Getenv("ALL_PROXY"), os.Getenv("all_proxy"))
		if raw != "" && !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
	}
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "socks5" && u.Scheme != "socks5h" || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return nil, ErrProxy
	}
	if setting == "env" && target != nil {
		env.HTTPSProxy = raw
		if p, _ := env.ProxyFunc()(target); p == nil {
			return nil, nil
		}
	}
	return u, nil
}

func (d *Client) connect(ctx context.Context, ep core.Endpoint) (net.Conn, Timings, error) {
	var t Timings
	start := time.Now()
	lookup, stop := context.WithTimeout(ctx, 5*time.Second)
	ips, e := net.DefaultResolver.LookupNetIP(lookup, "ip", ep.Base.Hostname())
	stop()
	t.DNS = time.Since(start)
	if e != nil {
		return nil, t, failure(StageDNS, e)
	}
	if len(ips) == 0 {
		return nil, t, &Error{StageDNS, "no_such_host", nil}
	}
	for _, ip := range ips {
		if !d.opts.AllowPrivate && !Allowed(ip) {
			return nil, t, &Error{StageDNS, "guard", nil}
		}
	}
	px, e := Proxy(d.opts.UpstreamProxy, ep.Base)
	if e != nil {
		return nil, t, failure(StageProxy, e)
	}
	tcp := &net.Dialer{KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: 15 * time.Second, Interval: 5 * time.Second, Count: 4}}
	_, port, _ := net.SplitHostPort(Address(ep.Base))
	start = time.Now()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Use only pinned numeric destinations, including inside CONNECT and SOCKS.
	type result struct {
		c   net.Conn
		err error
	}
	done := make(chan result)
	trigger := make([]chan struct{}, len(ips))
	for i := range trigger {
		trigger[i] = make(chan struct{})
	}
	for i, ip := range ips {
		go func() {
			if i > 0 {
				t := time.NewTimer(time.Duration(i) * 250 * time.Millisecond)
				select {
				case <-t.C:
				case <-trigger[i-1]:
					t.Stop()
				case <-ctx.Done():
					t.Stop()
					return
				}
			}
			addr := net.JoinHostPort(ip.Unmap().String(), port)
			var c net.Conn
			var err error
			if px == nil {
				c, err = tcp.DialContext(ctx, "tcp", addr)
			} else {
				c, err = d.tunnel(ctx, tcp, px, addr)
			}
			if err != nil {
				close(trigger[i])
			}
			select {
			case done <- result{c, err}:
			case <-ctx.Done():
				if c != nil {
					c.Close()
				}
			}
		}()
	}
	stage := StageTCP
	if px != nil {
		stage = StageProxy
	}
	for range ips {
		select {
		case r := <-done:
			if r.err != nil {
				e = r.err
				continue
			}
			t.TCP = time.Since(start)
			if px != nil {
				t.Proxy = t.TCP
				t.TCP = 0
			}
			t.Local, _, _ = net.SplitHostPort(r.c.LocalAddr().String())
			return r.c, t, nil
		case <-ctx.Done():
			return nil, t, failure(stage, ctx.Err())
		}
	}
	return nil, t, failure(stage, e)
}

func (d *Client) tunnel(ctx context.Context, tcp *net.Dialer, p *url.URL, addr string) (net.Conn, error) {
	if p.User != nil && d.opts.Registry != nil {
		pw, _ := p.User.Password()
		d.opts.Registry.Add(p.User.String(), pw, p.User.Username()+":"+pw)
	}
	if p.Scheme == "socks5h" {
		copyURL := *p
		copyURL.Scheme = "socks5"
		p = &copyURL
	}
	if p.Scheme == "socks5" {
		x, e := proxy.FromURL(p, tcp)
		if e != nil {
			return nil, e
		}
		return x.(proxy.ContextDialer).DialContext(ctx, "tcp", addr)
	}
	if p.Scheme != "http" || p.Hostname() == "" {
		return nil, errors.New("unsupported proxy")
	}
	port := p.Port()
	if port == "" {
		port = "80"
	}
	c, e := tcp.DialContext(ctx, "tcp", net.JoinHostPort(p.Hostname(), port))
	if e != nil {
		return nil, e
	}
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	req := &http.Request{Method: "CONNECT", URL: &url.URL{Opaque: addr}, Host: addr, Header: http.Header{"User-Agent": nil}}
	if p.User != nil {
		pw, _ := p.User.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(strings.Join([]string{p.User.Username(), pw}, ":"))))
	}
	if e = req.Write(c); e == nil {
		var resp *http.Response
		resp, e = http.ReadResponse(bufio.NewReader(c), req)
		if e == nil && resp.StatusCode == 200 {
			c.SetDeadline(time.Time{})
			return c, nil
		}
	}
	c.Close()
	return nil, errors.New("proxy tunnel failed")
}
