package probe

import (
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/netsim"
	"github.com/DogeNet-LLC/omgvela/internal/pool"
	"github.com/DogeNet-LLC/omgvela/internal/route"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
)

func TestDeadOriginAndRecovery(t *testing.T) {
	for _, code := range []int{403, 451, 429, 521, 503, 530} {
		synctest.Test(t, func(t *testing.T) {
			w := netsim.New()
			defer w.Close()
			p := pool.New(w.Dialer)
			defer p.Close()
			bad := w.Add("bad", &netsim.Gateway{Link: netsim.Link{TCP: time.Millisecond}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })})
			good := w.Add("good", &netsim.Gateway{Link: netsim.Link{Latency: 30 * time.Millisecond}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Server-Timing", "gw;dur=0")
				fmt.Fprintf(w, `{"probe":"upload","received_bytes":%d}`, r.ContentLength)
			})})
			c := core.Defaults()
			c.Endpoints = []core.Endpoint{bad, good}
			r := Runner{Pool: p, Stats: stats.New(c.Routing), Config: func() core.Config { return c }}
			r.Run(t.Context(), Startup, nil, nil)
			rt := route.New()
			rt.Build(c, r.Stats.Snapshots())
			if r.Paused(Ping) || rt.Load().Plans[0][0].ID != "good" || r.Stats.Snapshots()["bad"].FailureShare == 0 {
				t.Fatal("dead primary", code)
			}
			r.Stats.Observe("bad", stats.Unanswered)
			time.Sleep(31 * time.Second)
			r.Stats.Advance(time.Now())
			r.Run(t.Context(), Recovery, []core.EndpointID{"bad"}, nil)
			s := r.Stats.Snapshots()["bad"]
			if s.Health != stats.Open || time.Until(s.RetryAt) != time.Minute {
				t.Fatal(s)
			}
		})
	}
}

func TestStreamStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, w := io.Pipe()
		go func() {
			defer w.Close()
			fmt.Fprint(w, "event: probe\ndata: {\"seq\":0,\"t_ms\":0}\n\n")
			time.Sleep(500 * time.Millisecond)
			fmt.Fprint(w, "event: done\ndata: {\"seq\":1,\"t_ms\":50}\n\n")
		}()
		stall, ok := readStream(r, core.Probe{SSEIntervalMs: 50, SSEFrames: 1}, nil)
		if !ok || stall != .7 {
			t.Fatal(stall, ok)
		}
	})
}

func TestSlowUpload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		p := pool.New(w.Dialer)
		defer p.Close()
		ep := w.Add("aa", &netsim.Gateway{Link: netsim.Link{Blackhole: true}})
		c := core.Defaults()
		c.Endpoints = []core.Endpoint{ep}
		r := Runner{Pool: p, Stats: stats.New(c.Routing), Config: func() core.Config { return c }}
		r.one(t.Context(), ep, c.Probe, Upload, make([]byte, 65536), false, nil)
		if r.Stats.Snapshots()["aa"].Uplink <= 0 {
			t.Fatal("timeout ignored")
		}
	})
}

func TestProbePrecommitRetry(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Server-Timing", "gw;dur=0")
		fmt.Fprintf(w, `{"probe":"upload","received_bytes":%d}`, r.ContentLength)
	}))
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	u, _ := url.Parse(srv.URL)
	ep := core.Endpoint{Base: u, ID: "aa", Weight: 1}
	p := pool.New(dial.New(dial.Options{AllowPrivate: true, Roots: roots}))
	defer p.Close()
	c := core.Defaults()
	c.Endpoints = []core.Endpoint{ep}
	r := Runner{Pool: p, Stats: stats.New(c.Routing), Config: func() core.Config { return c }}
	for _, barrier := range []func() bool{nil, func() bool {
		srv.CloseClientConnections()
		time.Sleep(100 * time.Millisecond)
		return true
	}} {
		if !r.one(t.Context(), ep, c.Probe, Ping, []byte("ping"), false, barrier).ok {
			t.Fatal("probe failed")
		}
	}
	if n.Load() != 2 {
		t.Fatal("unexpected request count", n.Load())
	}
}

func TestHalfOpenPing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		p := pool.New(w.Dialer)
		defer p.Close()
		g := &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) })}
		ep := w.Add("aa", g)
		c := core.Defaults()
		c.Endpoints = []core.Endpoint{ep}
		r := Runner{Pool: p, Stats: stats.New(c.Routing), Config: func() core.Config { return c }}
		for range 5 {
			r.Stats.Observe(ep.ID, stats.Unanswered)
		}
		time.Sleep(31 * time.Second)
		r.Stats.Advance(time.Now())
		if r.Stats.Snapshots()[ep.ID].Health != stats.HalfOpen {
			t.Fatal("breaker not ready")
		}
		r.pause(Ping, "900")
		for range 3 {
			r.Run(t.Context(), Recovery, nil, nil)
			time.Sleep(time.Minute)
			if r.Stats.Snapshots()[ep.ID].Health != stats.HalfOpen || g.Ledger().RequestStarts != 0 {
				t.Fatal("paused ping penalized endpoint")
			}
		}
		time.Sleep(901 * time.Second)
		// The endpoint leaves the configuration after the run has selected it.
		calls := 0
		r.Config = func() core.Config {
			if calls++; calls == 1 {
				return c
			}
			return core.Defaults()
		}
		r.Run(t.Context(), Recovery, nil, nil)
		if r.Stats.Snapshots()[ep.ID].Health != stats.HalfOpen || g.Ledger().RequestStarts != 0 {
			t.Fatal("removed endpoint penalized")
		}
		r.Config = func() core.Config { return c }
		r.Run(t.Context(), Recovery, nil, nil)
		if r.Stats.Snapshots()[ep.ID].Health != stats.Open || g.Ledger().RequestStarts != 1 {
			t.Fatal("actual failure ignored")
		}
	})
}
