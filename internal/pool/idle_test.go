package pool

import (
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
)

func TestCloseNotifyAndCap(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	u, _ := url.Parse(srv.URL)
	ep := core.Endpoint{ID: "aa", Base: u}
	p := New(dial.New(dial.Options{AllowPrivate: true, Roots: roots}))
	defer p.Close()
	var first *entry
	for i := range 9 {
		l, e := p.Fresh(t.Context(), ep)
		if e != nil {
			t.Fatal(e)
		}
		if i == 0 {
			first = l.entry
		}
		r, _ := http.NewRequest("GET", srv.URL, nil)
		resp, e := l.Send(r)
		if e != nil {
			t.Fatal(e)
		}
		io.Copy(io.Discard, resp.Body)
		l.Finish(resp, true)
	}
	if first.cc.Err() == nil || len(p.groups[ep.ID].idle) != 8 {
		t.Fatal("oldest not evicted")
	}
	l, e := p.Acquire(t.Context(), ep)
	if e != nil || !l.Reused {
		t.Fatal(e)
	}
	srv.CloseClientConnections()
	until := time.Now().Add(2 * time.Second)
	for l.entry.cc.Err() == nil && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	r, _ := http.NewRequest("GET", srv.URL, nil)
	_, e = l.Send(r)
	if !errors.Is(e, ErrStale) || l.Committed() {
		t.Fatal("alert committed", e, l.Sent())
	}
	l.Finish(nil, false)
	p.Flush()
	if len(p.groups) != 0 {
		t.Fatal("flush")
	}
}
