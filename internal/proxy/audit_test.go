package proxy_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/netsim"
	"github.com/DogeNet-LLC/omgvela/internal/pool"
	"github.com/DogeNet-LLC/omgvela/internal/proxy"
	"github.com/DogeNet-LLC/omgvela/internal/route"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
)

type beforeWrite struct {
	*httptest.ResponseRecorder
	once sync.Once
	hook func()
}

func (w *beforeWrite) EnableFullDuplex() error { w.once.Do(w.hook); return nil }
func TestTCPReuseBoundary(t *testing.T) {
	for _, early := range []bool{true, false} {
		var hits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			if hits.Add(1) == 2 && !early {
				c, _, _ := w.(http.Hijacker).Hijack()
				raw := c.(*tls.Conn).NetConn().(*net.TCPConn)
				raw.SetLinger(0)
				raw.Close()
				return
			}
			io.WriteString(w, "ok")
		}))
		roots := x509.NewCertPool()
		roots.AddCert(srv.Certificate())
		u, _ := url.Parse(srv.URL)
		p := pool.New(dial.New(dial.Options{Roots: roots, AllowPrivate: true}))
		cfg := core.Defaults()
		cfg.Endpoints = []core.Endpoint{{ID: "aa", Tier: core.TierPublic, Weight: 1, Base: u}}
		rt := route.New()
		rt.Build(cfg, nil)
		h := &proxy.Handler{Pool: p, Router: rt, Stats: stats.New(cfg.Routing), Traffic: new(proxy.Traffic)}
		if call(h, "GET", "").Code != 200 {
			t.Fatal("warmup")
		}
		if !early {
			time.Sleep(1050 * time.Millisecond)
		}
		w := &beforeWrite{ResponseRecorder: httptest.NewRecorder(), hook: func() {
			if early {
				srv.CloseClientConnections()
				time.Sleep(100 * time.Millisecond)
			}
		}}
		var trace proxy.Trace
		h.Observe = func(q proxy.Trace) { trace = q }
		h.ServeHTTP(w, httptest.NewRequest("POST", "/call", strings.NewReader("once")))
		if early && trace.RouteReason != "retry" || !early && trace.ErrorCode != "vela_upstream_lost" {
			t.Fatal(trace)
		}
		if hits.Load() != 2 || early && w.Code != 200 || !early && (w.Code != 502 || p.TTL("aa") != 15*time.Second) {
			t.Fatal(early, hits.Load(), w.Code, p.TTL("aa"))
		}
		p.Close()
		srv.Close()
	}
}

func TestRawDoubleSlashAndLateTrailer(t *testing.T) {
	w := netsim.New()
	defer w.Close()
	g := &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "//v1/{x}|y?q=1" || r.Trailer.Get("X-End") != "ok" {
			t.Error(r.RequestURI, r.Trailer)
		}
	})}
	h := setup(w, w.Add("aa", g))
	defer h.Pool.Close()
	req, e := http.ReadRequest(bufio.NewReader(strings.NewReader("POST //v1/{x}|y?q=1 HTTP/1.1\r\nHost: app.example.test\r\nTransfer-Encoding: chunked\r\n\r\n1\r\nx\r\n0\r\nX-End: ok\r\n\r\n")))
	if e != nil {
		t.Fatal(e)
	}
	h.ServeHTTP(httptest.NewRecorder(), req)
}

func TestWSCommitBoundary(t *testing.T) {
	for _, pre := range []bool{true, false} {
		w := netsim.New()
		a, b := new(netsim.Gateway), new(netsim.Gateway)
		if pre {
			a.Link.Fail = dial.StageTCP
		} else {
			a.Link.ZeroWrite = true
		}
		h := setup(w, w.Add("aa", a), w.Add("bb", b))
		req := httptest.NewRequest("GET", "/socket", nil)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if pre && (rec.Code != 200 || b.Ledger().RequestStarts != 1) || !pre && (rec.Code != 502 || b.Ledger().Connections != 0) {
			t.Fatal(pre, rec.Code, b.Ledger())
		}
		h.Pool.Close()
		w.Close()
	}
}

func TestClientAbortAndChunkedDeferral(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		a := &netsim.Gateway{Script: func(c net.Conn) { io.Copy(io.Discard, c) }}
		h := setup(w, w.Add("aa", a))
		defer h.Pool.Close()
		ctx, cancel := context.WithCancel(t.Context())
		rd, wr := io.Pipe()
		req := httptest.NewRequestWithContext(ctx, "POST", "/upload", rd)
		done := make(chan any, 1)
		go func() { defer func() { done <- recover() }(); h.ServeHTTP(httptest.NewRecorder(), req) }()
		fmt.Fprint(wr, strings.Repeat("a", 1<<18))
		synctest.Wait()
		if h.Traffic.Uploads.Load() != 1 {
			t.Error("chunked upload not registered")
		}
		cancel()
		wr.CloseWithError(context.Canceled)
		if err := <-done; err != http.ErrAbortHandler {
			t.Fatal(err)
		}
		synctest.Wait()
		if h.Traffic.Active.Load() != 0 || h.Traffic.Uploads.Load() != 0 || a.Ledger().Connections != 1 {
			t.Fatal("leaked exchange")
		}
	})
}

type brokenClient struct{ *httptest.ResponseRecorder }

func (*brokenClient) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func TestDownstreamWriteFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		a := &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: hello\n\n")
		})}
		b := new(netsim.Gateway)
		h := setup(w, w.Add("aa", a), w.Add("bb", b))
		defer h.Pool.Close()
		defer func() {
			if recover() != http.ErrAbortHandler || h.Traffic.Active.Load() != 0 || b.Ledger().Connections != 0 {
				t.Error("client disconnect retried or leaked")
			}
		}()
		h.ServeHTTP(&brokenClient{httptest.NewRecorder()}, httptest.NewRequest("GET", "/stream", nil))
	})
}

type tunnelClient struct {
	*httptest.ResponseRecorder
	c net.Conn
}

func (w tunnelClient) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.c, bufio.NewReadWriter(bufio.NewReader(w.c), bufio.NewWriter(w.c)), nil
}

func TestWSHalfCloseTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		a := &netsim.Gateway{Script: func(c net.Conn) {
			http.ReadRequest(bufio.NewReader(c))
			io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		}}
		h := setup(w, w.Add("aa", a))
		defer h.Pool.Close()
		down, client := net.Pipe()
		defer client.Close()
		req := httptest.NewRequest("GET", "/stream", nil)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		done := make(chan struct{})
		go func() { defer close(done); h.ServeHTTP(tunnelClient{httptest.NewRecorder(), down}, req) }()
		if res, err := http.ReadResponse(bufio.NewReader(client), req); err != nil || res.StatusCode != 101 {
			t.Fatal(err)
		}
		synctest.Wait()
		if h.Traffic.Tunnels.Count() != 1 {
			t.Fatal("not tracked")
		}
		start := time.Now()
		<-done
		if time.Since(start) != 10*time.Second || h.Traffic.Tunnels.Count() != 0 {
			t.Fatal("timeout", time.Since(start))
		}
	})
}
