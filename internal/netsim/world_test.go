package netsim

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/pool"
)

func TestBlackholeCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := New()
		defer w.Close()
		g := &Gateway{Link: Link{Blackhole: true, Latency: time.Millisecond}}
		ep := w.Add("aa", g)
		p := pool.New(w.Dialer)
		defer p.Close()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		r, _ := http.NewRequestWithContext(ctx, "POST", ep.Base.String(), nil)
		if _, _, err := p.Fetch(r, ep, 100); err == nil || g.Ledger().BillableExecutions != 1 || ctx.Err() != context.DeadlineExceeded {
			t.Fatal(err, g.Ledger())
		}
	})
}
