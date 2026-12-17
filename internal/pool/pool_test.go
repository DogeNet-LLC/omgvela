package pool

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/netsim"
)

func TestPLOrderTTLForget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		g := &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Keep-Alive", "timeout=10")
			io.WriteString(w, "ok")
		})}
		ep := w.Add("aa", g)
		p := New(w.Dialer)
		defer p.Close()
		acquire := func() *Lease {
			l, e := p.Acquire(t.Context(), ep)
			if e != nil {
				t.Fatal(e)
			}
			return l
		}
		send := func(l *Lease) {
			r, _ := http.NewRequest("GET", ep.Base.String(), nil)
			resp, e := l.Send(r)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = l.Send(r); !errors.Is(e, ErrCommitted) {
				t.Fatal("second send", e)
			}
			if _, e = io.ReadAll(resp.Body); e != nil {
				t.Fatal(e)
			}
			l.Finish(resp, true)
			if l.Sent() == 0 {
				t.Fatal("missing sent counter")
			}
		}
		if p.TTL(ep.ID) != 30*time.Second {
			t.Fatal("initial ttl")
		}
		a, b := acquire(), acquire()
		send(a)
		send(b)
		synctest.Wait()
		c := acquire()
		if !c.Reused || c.entry != b.entry || p.TTL(ep.ID) != 8*time.Second {
			t.Fatal("reuse order or ttl", c.Reused, p.TTL(ep.ID))
		}
		p.Forget(ep.ID)
		send(c)
		d := acquire()
		if d.Reused {
			t.Fatal("resurrected forgotten connection")
		}
		send(d)
		time.Sleep(9 * time.Second)
		f := acquire()
		if f.Reused {
			t.Fatal("expired lease")
		}
		f.Finish(nil, false)
	})
}

func TestPLIdleClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		ep := w.Add("aa", &netsim.Gateway{Link: netsim.Link{Idle: time.Second}})
		p := New(w.Dialer)
		defer p.Close()
		r, _ := http.NewRequest("GET", ep.Base.String(), nil)
		if _, _, e := p.Fetch(r, ep, 100); e != nil {
			t.Fatal(e)
		}
		time.Sleep(2 * time.Second)
		if p.TTL(ep.ID) != 5*time.Second {
			t.Fatal(p.TTL(ep.ID))
		}
		l, e := p.Acquire(t.Context(), ep)
		if e != nil || l.Reused {
			t.Fatal(e)
		}
		l.Finish(nil, false)
	})
}

func TestPLConcurrency(t *testing.T) {
	w := netsim.New()
	defer w.Close()
	g := new(netsim.Gateway)
	ep := w.Add("aa", g)
	p := New(w.Dialer)
	defer p.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			for i := range 100 {
				if i%25 == 0 {
					p.Forget(ep.ID)
				}
				r, _ := http.NewRequestWithContext(ctx, "GET", ep.Base.String(), nil)
				if _, b, e := p.Fetch(r, ep, 100); e != nil || string(b) != "ok" {
					t.Error(e)
					return
				}
			}
		})
	}
	wg.Wait()
	if g.Ledger().BillableExecutions != 1000 {
		t.Fatal(g.Ledger())
	}
}
