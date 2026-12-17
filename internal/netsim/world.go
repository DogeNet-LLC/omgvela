// Package netsim models upstream links over net.Pipe. Run within synctest
// for virtual time. No test identity is injected into the HTTP request.
package netsim

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
)

type Link struct {
	DNS, TCP, TLS, Latency, Idle        time.Duration
	Jitter                              []time.Duration
	UpBps, DownBps                      int64
	Fail                                dial.Stage
	BadCert, Expired, OldTLS, ZeroWrite bool
	ResetUp, ResetDown                  int
	StallAt                             int
	Stall                               time.Duration
	Blackhole                           bool
}

type Ledger struct {
	Connections, TLSHandshakes, HTTPRequestBytes, RequestStarts, CompleteRequests, BillableExecutions, ResponseBytes int
	ByConn                                                                                                           map[int]int
}

type Gateway struct {
	Link    Link
	Handler http.Handler
	// Script takes ownership of the application stream for raw framing tests.
	Script func(net.Conn)
	mu     sync.Mutex
	ledger Ledger
}

func (g *Gateway) Ledger() Ledger {
	g.mu.Lock()
	defer g.mu.Unlock()
	l := g.ledger
	l.ByConn = map[int]int{}
	for k, v := range g.ledger.ByConn {
		l.ByConn[k] = v
	}
	return l
}

type World struct {
	Hosts  map[string]*Gateway
	Dialer dial.Dialer
	ca     *x509.Certificate
	key    ed25519.PrivateKey
	mu     sync.Mutex
	conns  map[net.Conn]bool
	closed chan struct{}
	once   sync.Once
	wg     sync.WaitGroup
}

func New() *World {
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	must(e)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Unix(0, 0), NotAfter: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, e := x509.CreateCertificate(rand.Reader, ca, ca, pub, key)
	must(e)
	ca, e = x509.ParseCertificate(der)
	must(e)
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	w := &World{Hosts: map[string]*Gateway{}, ca: ca, key: key, conns: map[net.Conn]bool{}, closed: make(chan struct{})}
	w.Dialer = simulator{w, dial.New(dial.Options{Roots: roots})}
	return w
}

func must(e error) {
	if e != nil {
		panic(e)
	}
}

func (w *World) Add(id string, g *Gateway) core.Endpoint {
	host := id + ".example.test"
	w.Hosts[host] = g
	return core.Endpoint{ID: core.EndpointID(id), Base: &url.URL{Scheme: "https", Host: host}, Label: host, Weight: 100, Tier: core.TierPublic}
}

func (w *World) Close() {
	w.once.Do(func() { close(w.closed) })
	w.mu.Lock()
	for c := range w.conns {
		c.Close()
	}
	w.mu.Unlock()
	w.wg.Wait()
}

func (w *World) connect(ctx context.Context, ep core.Endpoint) (*wire, dial.Timings, error) {
	host := ep.Base.Hostname()
	g := w.Hosts[host]
	if g == nil {
		return nil, dial.Timings{}, &dial.Error{Stage: dial.StageDNS, Class: "no_such_host"}
	}
	l := g.Link
	t := dial.Timings{DNS: l.DNS, TCP: l.TCP}
	for _, p := range []struct {
		stage dial.Stage
		delay time.Duration
	}{{dial.StageDNS, l.DNS}, {dial.StageTCP, l.TCP}} {
		if p.delay > 0 {
			select {
			case <-ctx.Done():
				return nil, t, &dial.Error{Stage: p.stage, Class: "timeout"}
			case <-time.After(p.delay):
			}
		}
		if l.Fail == p.stage {
			return nil, t, &dial.Error{Stage: p.stage, Class: "refused"}
		}
	}
	a, b := net.Pipe()
	g.mu.Lock()
	g.ledger.Connections++
	id := g.ledger.Connections
	if g.ledger.ByConn == nil {
		g.ledger.ByConn = map[int]int{}
	}
	g.mu.Unlock()
	w.mu.Lock()
	w.conns[b] = true
	w.mu.Unlock()
	client := &wire{Conn: a, closed: make(chan struct{}), zeroWrite: l.ZeroWrite}
	w.wg.Go(func() {
		defer func() { b.Close(); w.mu.Lock(); delete(w.conns, b); w.mu.Unlock() }()
		if l.Fail == dial.StageTLS {
			return
		}
		if l.TLS > 0 {
			select {
			case <-time.After(l.TLS):
			case <-ctx.Done():
				return
			}
		}
		if l.BadCert {
			host = "wrong.example.test"
		}
		leaf := &x509.Certificate{SerialNumber: big.NewInt(int64(id + 1)), DNSNames: []string{host}, NotBefore: w.ca.NotBefore, NotAfter: w.ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		if l.Expired {
			leaf.NotAfter = time.Unix(1, 0)
		}
		der, e := x509.CreateCertificate(rand.Reader, leaf, w.ca, w.key.Public(), w.key)
		must(e)
		cfg := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: w.key}}, NextProtos: []string{"http/1.1"}, SessionTicketsDisabled: true}
		if l.OldTLS {
			cfg.MinVersion = tls.VersionTLS10
			cfg.MaxVersion = tls.VersionTLS11
		}
		tc := tls.Server(b, cfg)
		if tc.Handshake() != nil {
			return
		}

		g.mu.Lock()
		g.ledger.TLSHandshakes++
		g.mu.Unlock()
		c := &stream{Conn: tc, g: g, id: id, raw: b, link: l, done: make(chan struct{}), world: w.closed, peer: client.closed}
		defer c.Close()
		if g.Script != nil {
			g.Script(c)
			return
		}
		srv := http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			g.mu.Lock()
			g.ledger.RequestStarts++
			g.mu.Unlock()
			body, err := io.ReadAll(r.Body)
			if err != nil {
				panic(http.ErrAbortHandler)
			}
			g.mu.Lock()
			g.ledger.CompleteRequests++
			g.ledger.BillableExecutions++
			g.mu.Unlock()
			r.Body = io.NopCloser(bytes.NewReader(body))
			if g.Handler != nil {
				g.Handler.ServeHTTP(rw, r)
			} else {
				io.WriteString(rw, "ok")
			}
		}), IdleTimeout: l.Idle, ErrorLog: log.New(io.Discard, "", 0)}
		srv.Serve(&listener{stream: c})
	})
	return client, t, nil
}

// simulator runs the real TLS client over a virtual link.
type simulator struct {
	world *World
	tls   *dial.Client
}

func (s simulator) Dial(ctx context.Context, ep core.Endpoint) (*dial.Conn, dial.Timings, error) {
	raw, t, err := s.world.connect(ctx, ep)
	if err != nil {
		return nil, t, err
	}
	c, d, err := s.tls.Handshake(ctx, raw, ep)
	t.TLS = d
	// Arm a zero-byte write fault at the handshake boundary.
	if err == nil && raw.zeroWrite {
		raw.fail.Store(true)
	}
	return c, t, err
}

type wire struct {
	closed chan struct{}
	once   sync.Once
	net.Conn
	zeroWrite bool
	fail      atomic.Bool
}

func (w *wire) Close() error { w.once.Do(func() { close(w.closed) }); return w.Conn.Close() }
func (w *wire) Write(b []byte) (int, error) {
	if w.fail.Load() {
		w.Close()
		return 0, io.ErrClosedPipe
	}
	return w.Conn.Write(b)
}

type listener struct {
	*stream
	used bool
}

func (l *listener) Accept() (net.Conn, error) {
	if !l.used {
		l.used = true
		return l.stream, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

func (l *listener) Addr() net.Addr { return l.LocalAddr() }

type stream struct {
	world, peer <-chan struct{}
	net.Conn
	raw                         net.Conn
	link                        Link
	g                           *Gateway
	id, up, down, reads, writes int
	once                        sync.Once
	done                        chan struct{}
}

func (c *stream) Close() error { c.once.Do(func() { c.raw.Close(); close(c.done) }); return nil }
func (c *stream) delay(bps int64, n, i int) {
	d := c.link.Latency
	if bps > 0 {
		d += time.Duration(n) * 8 * time.Second / time.Duration(bps)
	}
	if len(c.link.Jitter) > 0 {
		d += c.link.Jitter[i%len(c.link.Jitter)]
	}
	if d > 0 {
		select {
		case <-c.done:
		case <-c.peer:
		case <-c.world:
		case <-time.After(d):
		}
	}
}

func (c *stream) Read(b []byte) (int, error) {
	if limit := c.link.ResetUp; limit > 0 {
		if c.up >= limit {
			c.Close()
			return 0, io.ErrUnexpectedEOF
		}
		b = b[:min(len(b), limit-c.up)]
	}
	n, e := c.Conn.Read(b)
	if n > 0 {
		c.delay(c.link.UpBps, n, c.reads)
		c.reads++
		c.up += n
		c.g.mu.Lock()
		c.g.ledger.HTTPRequestBytes += n
		c.g.ledger.ByConn[c.id] += n
		c.g.mu.Unlock()
		if c.up == c.link.ResetUp {
			c.Close()
			return n, io.ErrUnexpectedEOF
		}
	}
	return n, e
}

func (c *stream) Write(b []byte) (int, error) {
	if limit := c.link.ResetDown; limit > 0 {
		if c.down >= limit {
			c.Close()
			return 0, io.ErrClosedPipe
		}
		b = b[:min(len(b), limit-c.down)]
	}
	if c.link.Blackhole {
		select {
		case <-c.done:
		case <-c.peer:
		case <-c.world:
		}
		return 0, io.ErrClosedPipe
	}
	if c.down >= c.link.StallAt && c.link.Stall > 0 {
		select {
		case <-c.world:
			return 0, io.ErrClosedPipe
		case <-c.peer:
			return 0, io.ErrClosedPipe
		case <-c.done:
			return 0, io.ErrClosedPipe
		case <-time.After(c.link.Stall):
		}
		c.link.Stall = 0
	}
	c.delay(c.link.DownBps, len(b), c.writes)
	c.writes++
	n, e := c.Conn.Write(b)
	c.down += n
	c.g.mu.Lock()
	c.g.ledger.ResponseBytes += n
	c.g.mu.Unlock()
	if c.down == c.link.ResetDown && c.down > 0 {
		c.Close()
		return n, io.ErrClosedPipe
	}
	return n, e
}
