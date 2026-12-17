package proxy_test

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DogeNet-LLC/omgvela/internal/netsim"
)

// Each isolated world represents one original request. Its connection ledger
// therefore needs no application-visible correlation field.
func TestZRSeededFaults(t *testing.T) {
	seeds := 10000
	if testing.Short() {
		seeds = 100
	}
	for shard := range 4 {
		t.Run(fmt.Sprint(shard), func(t *testing.T) {
			t.Parallel()
			for seed := shard; seed < seeds; seed += 4 {
				fault(t, seed)
			}
		})
	}
}

func fault(t *testing.T, seed int) {
	rng := rand.New(rand.NewPCG(7, uint64(seed)))
	link := netsim.Link{}
	payload := strings.Repeat("t", rng.IntN(4097))
	reply := strings.Repeat("0123456789", 128)
	if rng.IntN(2) == 0 {
		link.ResetUp = 1 + rng.IntN(len(payload)+200)
	} else {
		link.ResetDown = 1 + rng.IntN(len(reply)+200)
	}
	w := netsim.New()
	defer w.Close()
	g := &netsim.Gateway{Link: link, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, reply) })}
	other := new(netsim.Gateway)
	h := setup(w, w.Add("aa", g), w.Add("bb", other))
	defer h.Pool.Close()
	rec := httptest.NewRecorder()
	var aborted any
	func() {
		defer func() { aborted = recover() }()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/call", strings.NewReader(payload)))
	}()
	a, b := g.Ledger(), other.Ledger()
	if a.Connections != 1 || a.RequestStarts > 1 || a.BillableExecutions > 1 || len(a.ByConn) > 1 || b.Connections != 0 || aborted != nil && aborted != http.ErrAbortHandler {
		t.Fatal("seed", seed, a, b, aborted)
	}
	if rec.Code == 200 {
		if !strings.HasPrefix(reply, rec.Body.String()) || rec.Body.Len() < len(reply) && aborted == nil {
			t.Fatal("response prefix", seed, rec.Body.Len(), aborted)
		}
	} else if rec.Code != 502 || rec.Header().Get("X-Omgvela-Error") != "vela_upstream_lost" {
		t.Fatal("unexpected response", seed, rec.Code)
	}
}
