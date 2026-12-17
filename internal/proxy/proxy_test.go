package proxy_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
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

func setup(w *netsim.World, eps ...core.Endpoint) *proxy.Handler {
	cfg := core.Defaults()
	cfg.Endpoints = eps
	r := route.New()
	r.Random = func() float64 { return 0 }
	r.Build(cfg, nil)
	return &proxy.Handler{Pool: pool.New(w.Dialer), Stats: stats.New(cfg.Routing), Router: r, Traffic: new(proxy.Traffic)}
}

func call(h http.Handler, method string, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/v1/call", strings.NewReader(body))
	r.Header.Set("Idempotency-Key", "test")
	r.Header.Set("X-Idempotency-Key", "test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestZREstablishment(t *testing.T) {
	for i, link := range []netsim.Link{{Fail: dial.StageDNS}, {Fail: dial.StageTCP}, {Fail: dial.StageTLS}, {Expired: true}, {BadCert: true}, {OldTLS: true}, {TLS: 8 * time.Second}} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := netsim.New()
				defer w.Close()
				a, b := &netsim.Gateway{Link: link}, new(netsim.Gateway)
				h := setup(w, w.Add("aa", a), w.Add("bb", b))
				defer h.Pool.Close()
				var trace proxy.Trace
				h.Observe = func(q proxy.Trace) { trace = q }
				if rec := call(h, "POST", "hi"); trace.RouteReason != "fallback" || rec.Code != 200 || a.Ledger().HTTPRequestBytes != 0 || b.Ledger().BillableExecutions != 1 {
					t.Fatal(rec.Code, rec.Body, a.Ledger(), b.Ledger())
				}
			})
		})
	}
	w := netsim.New()
	defer w.Close()
	h := setup(w, w.Add("no", &netsim.Gateway{Link: netsim.Link{Fail: dial.StageTCP}}))
	defer h.Pool.Close()
	var q proxy.Trace
	h.Observe = func(v proxy.Trace) { q = v }
	if r := call(h, "GET", ""); q.ErrorCode != "vela_no_endpoint_reachable" || r.Code != 502 || r.Header().Get("X-Omgvela-Error") != "vela_no_endpoint_reachable" {
		t.Fatal(r.Code)
	}
}

func TestZRCommit(t *testing.T) {
	for _, method := range []string{"GET", "POST", "HEAD", "DELETE", "PUT"} {
		for _, offset := range []int{0, 1, 24, 99, 128, 500, 8192, 16384, 99999} {
			t.Run(fmt.Sprint(method, offset), func(t *testing.T) {
				w := netsim.New()
				defer w.Close()
				a := &netsim.Gateway{Link: netsim.Link{ResetUp: offset, ZeroWrite: offset == 0}, Script: func(c net.Conn) {
					r, e := http.ReadRequest(bufio.NewReader(c))
					if e == nil {
						io.Copy(io.Discard, r.Body)
					}
				}}
				b := new(netsim.Gateway)
				h := setup(w, w.Add("aa", a), w.Add("bb", b))
				defer h.Pool.Close()
				r := call(h, method, strings.Repeat("x", 16384))
				if r.Code != 502 || r.Header().Get("X-Omgvela-Error") != "vela_upstream_lost" || b.Ledger().Connections != 0 || len(a.Ledger().ByConn) > 1 {
					t.Fatal(r.Code, a.Ledger(), b.Ledger())
				}
			})
		}
	}
}

func TestZRStatus(t *testing.T) {
	for _, status := range []int{301, 302, 307, 308, 401, 429, 500, 502, 503, 504} {
		w := netsim.New()
		a := &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://other.example.test")
			w.WriteHeader(status)
			io.WriteString(w, "original")
		})}
		b := new(netsim.Gateway)
		h := setup(w, w.Add("aa", a), w.Add("bb", b))
		r := call(h, "POST", "hi")
		if r.Code != status || r.Body.String() != "original" || a.Ledger().BillableExecutions != 1 || b.Ledger().Connections != 0 {
			t.Fatal(status, r.Code, r.Body)
		}
		h.Pool.Close()
		w.Close()
	}
}

func TestTRTargetHeadersTrailers(t *testing.T) {
	w := netsim.New()
	defer w.Close()
	const target = "/v1/%2f%2F+/%41?key=sk-test-0000&a=%2B&a=&b"
	const data = "\x00\xff\r\n"
	g := &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if string(b) != data || r.RequestURI != "/synthetic"+target || r.Host != "aa.example.test" || r.Trailer.Get("X-End") != "yes" || len(r.Header.Values("X-Dup")) != 2 || r.Header.Get("X-Hop") != "" || r.UserAgent() != "" || r.Header.Get("Via") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Accept-Encoding") != "" || r.Header.Get("Authorization") != "Bearer sk-test-0000" {
			t.Errorf("request mismatch %q %v %v", r.RequestURI, r.Header, r.Trailer)
		}
		w.Header().Set("Trailer", "X-End")
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(201)
		w.Write(b)
		w.Header().Set("X-End", "yes")
	})}
	ep := w.Add("aa", g)
	ep.Base.Path = "/synthetic"
	ep.Tier = core.TierPrivate
	h := setup(w, ep)
	defer h.Pool.Close()
	req, e := http.ReadRequest(bufio.NewReader(strings.NewReader("POST " + target + " HTTP/1.1\r\nHost: local.example.test\r\nTransfer-Encoding: chunked\r\nTrailer: X-End\r\nAuthorization: Bearer sk-test-0000\r\nX-Dup: a\r\nX-Dup: b\r\nConnection: X-Hop\r\nX-Hop: hidden\r\n\r\n4\r\n" + data + "\r\n0\r\nX-End: yes\r\n\r\n")))
	if e != nil {
		t.Fatal(e)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 || rec.Body.String() != data || rec.Result().Trailer.Get("X-End") != "yes" || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal(rec.Code, rec.Header(), rec.Body)
	}
	for _, v := range [][2]string{{"CONNECT", "aa.example.test:443"}, {"GET", "https://aa.example.test/v1"}} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(v[0], v[1], nil))
		if rr.Code != 400 {
			t.Fatal(rr.Code)
		}
	}
}

func TestZRStream(t *testing.T) {
	for _, tc := range []struct {
		gap      int
		hb, drop bool
	}{{44, true, false}, {46, true, false}, {90, false, false}, {1, true, true}} {
		synctest.Test(t, func(t *testing.T) {
			w := netsim.New()
			defer w.Close()
			g := &netsim.Gateway{Script: func(c net.Conn) {
				http.ReadRequest(bufio.NewReader(c))
				hb := ""
				if tc.hb {
					hb = "Server-Timing: gw;dur=0.1, hb;dur=15000\r\n"
				}
				io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n"+hb+"Transfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n")
				time.Sleep(time.Duration(tc.gap) * time.Second)
				if !tc.drop {
					io.WriteString(c, "3\r\ndef\r\n0\r\n\r\n")
				}
			}}
			h := setup(w, w.Add("aa", g))
			defer h.Pool.Close()
			rec := httptest.NewRecorder()
			start := time.Now()
			var trace proxy.Trace
			h.Observe = func(q proxy.Trace) { trace = q }
			var aborted any
			func() { defer func() { aborted = recover() }(); h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil)) }()
			if tc.drop && trace.ErrorCode != "upstream_reset" || tc.hb && tc.gap > 45 && trace.ErrorCode != "stalled" {
				t.Fatal(trace)
			}
			if tc.drop || tc.hb && tc.gap > 45 {
				if aborted != http.ErrAbortHandler || rec.Body.String() != "abc" || time.Since(start) > 45*time.Second {
					t.Fatal(tc, aborted, rec.Body, time.Since(start))
				}
			} else if aborted != nil || rec.Body.String() != "abcdef" {
				t.Fatal(tc, aborted, rec.Body)
			}
		})
	}
}

func TestWSTunnel(t *testing.T) {
	const path = "/v1/realtime"
	w := netsim.New()
	defer w.Close()
	frames := []byte{1, 1, 'a', 128, 1, 'b', 130, 1, 255, 137, 0, 138, 0, 136, 0}
	g := &netsim.Gateway{Script: func(c net.Conn) {
		br := bufio.NewReader(c)
		r, e := http.ReadRequest(br)
		if e != nil || r.RequestURI != path+"?key=sk-test-0000" || r.Header.Get("Sec-WebSocket-Protocol") != "openai-insecure-api-key.sk-test-0000" || r.Header.Get("Sec-WebSocket-Extensions") != "permessage-deflate" || r.UserAgent() != "" {
			t.Error("invalid handshake")
			return
		}
		io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\nready")
		b := make([]byte, len(frames))
		io.ReadFull(br, b)
		c.Write(b)
	}}
	h := setup(w, w.Add("aa", g))
	defer h.Pool.Close()
	srv := httptest.NewServer(h)
	defer srv.Close()
	c, e := net.Dial("tcp", srv.Listener.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(c, "GET %s?key=sk-test-0000 HTTP/1.1\r\nHost: local.example.test\r\nConnection: keep-alive, Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Protocol: openai-insecure-api-key.sk-test-0000\r\nSec-WebSocket-Extensions: permessage-deflate\r\n\r\n%s", path, frames)
	br := bufio.NewReader(c)
	resp, e := http.ReadResponse(br, nil)
	if e != nil || resp.StatusCode != 101 {
		t.Fatal(resp, e)
	}
	b := make([]byte, len(frames)+5)
	_, e = io.ReadFull(br, b)
	if e != nil || !bytes.Equal(b, append([]byte("ready"), frames...)) {
		t.Fatal(e, b)
	}
}

func TestTraceBreakdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		g := &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			time.Sleep(12 * time.Millisecond)
			w.Header().Set("Server-Timing", "gw;dur=12")
			io.WriteString(w, "ok")
		})}
		h := setup(w, w.Add("aa", g))
		defer h.Pool.Close()
		var q proxy.Trace
		h.Observe = func(v proxy.Trace) { q = v }
		for i, n := range []int{1, 1 << 16, 1 << 20} {
			call(h, "POST", strings.Repeat("a", n))
			if !q.Done || q.Status != 200 || q.Gateway != 12 || q.RouteReason != "primary" || q.Bucket != string("SML"[i]) || q.Connect+q.Upload > q.Head || q.Head > q.Duration || i > 0 && (!q.Reused || q.Connect > 1) {
				t.Fatal(q)
			}
		}
		h.Traffic.Draining.Store(true)
		call(h, "GET", "")
		if q.ErrorCode != "vela_draining" {
			t.Fatal(q)
		}
		h.Traffic.Draining.Store(false)
		call(h, "CONNECT", "")
		if q.ErrorCode != "vela_not_a_forward_proxy" {
			t.Fatal(q)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		func() {
			defer func() {
				if recover() != http.ErrAbortHandler {
					t.Error("abort")
				}
			}()
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/", nil))
		}()
		if q.ErrorCode != "client_closed" {
			t.Fatal(q)
		}
		h.Router.Build(core.Defaults(), nil)
		call(h, "GET", "")
		if q.ErrorCode != "vela_no_endpoint" {
			t.Fatal(q)
		}
	})
}

func TestStaleRetryUsesFresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		g := &netsim.Gateway{Link: netsim.Link{Idle: 2 * time.Second}}
		ep := w.Add("aa", g)
		h := setup(w, ep)
		defer h.Pool.Close()
		// Populate two idle connections in the pool for the same endpoint.
		l1, err := h.Pool.Acquire(t.Context(), ep)
		if err != nil {
			t.Fatal(err)
		}
		l2, err := h.Pool.Acquire(t.Context(), ep)
		if err != nil {
			t.Fatal(err)
		}
		req, _ := http.NewRequest("GET", ep.Base.String()+"/v1/ok", nil)
		r1, err := l1.Send(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, r1.Body)
		r2, err := l2.Send(req.Clone(t.Context()))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, r2.Body)
		l1.Finish(r1, true)
		l2.Finish(r2, true)
		// Let both pooled connections go stale on the server side while still within TTL.
		time.Sleep(2500 * time.Millisecond)
		synctest.Wait()
		if rec := call(h, "POST", "hello"); rec.Code != 200 {
			t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
		}
	})
}
