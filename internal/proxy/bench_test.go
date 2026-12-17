package proxy_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/netsim"
	"github.com/DogeNet-LLC/omgvela/internal/proxy"
)

func newBenchProxy(b *testing.B, upstream http.Handler) (*httptest.Server, func()) {
	b.Helper()
	w := netsim.New()
	ep := w.Add("ep-1", &netsim.Gateway{Handler: upstream})
	h := setup(w, ep)
	h.Observe = func(proxy.Trace) {}
	srv := httptest.NewServer(h)
	return srv, func() {
		srv.Close()
		h.Pool.Close()
		w.Close()
	}
}

func BenchmarkProxyRelay64KB(b *testing.B) {
	payload := bytes.Repeat([]byte("a"), 64<<10)
	srv, cleanup := newBenchProxy(b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server-Timing", "gw;dur=1")
		w.Write(payload)
	}))
	defer cleanup()
	client := srv.Client()
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		resp, err := client.Get(srv.URL + "/v1/chat/completions")
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
}

func BenchmarkProxySSE100Frames(b *testing.B) {
	frame := []byte("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
	srv, cleanup := newBenchProxy(b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Server-Timing", fmt.Sprintf("gw;dur=1, hb;dur=%d", (15*time.Second).Milliseconds()))
		fl := w.(http.Flusher)
		for range 100 {
			w.Write(frame)
			fl.Flush()
		}
	}))
	defer cleanup()
	client := srv.Client()
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		resp, err := client.Get(srv.URL + "/v1/chat/completions")
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
}
