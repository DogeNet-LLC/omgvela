package route

import (
	"math"
	"math/rand/v2"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
)

func pair() core.Config {
	c := core.Defaults()
	c.Endpoints = []core.Endpoint{{ID: "aa", Tier: core.TierPublic, Weight: 100}, {ID: "bb", Tier: core.TierPublic, Weight: 100}, {ID: "zz", Weight: 0}}
	return c
}

func TestPBBucketsHysteresis(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := pair()
		c.Routing.MinDwellSeconds = 0
		s := stats.Snapshots{"aa": {RTT: 10 * time.Millisecond, Uplink: 2e6}, "bb": {RTT: 120 * time.Millisecond, Uplink: 50e6}}
		r := New()
		r.Build(c, s)
		primary := func(b Bucket) core.EndpointID { return r.Load().Plans[b][0].ID }
		if primary(BucketS) != "aa" || primary(BucketL) != "bb" || Size(-1) != BucketM || Size(65536) != BucketM || Size(1<<20) != BucketL {
			t.Fatal(r.Load())
		}
		for i := range 10 {
			if i%2 == 0 {
				s["aa"] = &stats.Snapshot{Stall: .3}
			} else {
				s["aa"] = &stats.Snapshot{RTT: time.Millisecond, Uplink: 50e6}
			}
			r.Build(c, s)
			if primary(BucketS) != "aa" {
				t.Fatal("flapping")
			}
			time.Sleep(confirmation)
		}
		// Three confirmations span ten seconds however often routes rebuild.
		s["aa"] = &stats.Snapshot{Stall: .5}
		for range 20 {
			r.Build(c, s)
		}
		time.Sleep(10*time.Second - time.Nanosecond)
		r.Build(c, s)
		if primary(BucketS) != "aa" {
			t.Fatal("switched before confirmation")
		}
		time.Sleep(time.Nanosecond)
		r.Build(c, s)
		if primary(BucketS) != "bb" {
			t.Fatal("confirmation")
		}
		c.Endpoints[0].Tier = core.TierPrivate
		r.Build(c, s)
		if primary(BucketS) != "aa" {
			t.Fatal("private")
		}
		s["aa"] = &stats.Snapshot{Health: stats.Open}
		r.Build(c, s)
		if primary(BucketS) != "bb" {
			t.Fatal("fallback")
		}
		s["aa"] = &stats.Snapshot{}
		r.Build(c, s)
		if primary(BucketS) != "aa" {
			t.Fatal("recovery")
		}
	})
}

func TestPBWeights(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	primary := func(c core.Config, r *Router) bool {
		r.Random = rng.Float64
		r.Build(c, nil)
		return r.Load().Plans[0][0].ID == "aa"
	}
	var first, kept, weighted int
	for range 10000 {
		c := pair()
		r := New()
		if primary(c, r) {
			first++
		}
		// Tripling bb's weight halves aa's share, so aa stays primary with
		// probability 1/2, plus 1/2 × 1/4 when the redraw picks it again.
		c.Endpoints[1].Weight = 300
		if primary(c, r) {
			kept++
		}
		if primary(c, New()) {
			weighted++
		}
	}
	if math.Abs(float64(first)-5000) > 200 || math.Abs(float64(kept)-5000*.625) > 200 || math.Abs(float64(weighted)-2500) > 200 {
		t.Fatal(first, kept, weighted)
	}
}

func TestLastSwitch(t *testing.T) {
	c := pair()
	r := New()
	r.Random = func() float64 { return 0 }
	r.Build(c, nil)
	for _, s := range r.Load().Switches {
		if s.From != "" || s.To != "aa" || s.Reason != "initial" || s.At.IsZero() {
			t.Fatal(s)
		}
	}
	c.Endpoints[0].Weight = 0
	r.Build(c, nil)
	v := r.Load().Switches
	r.Build(c, nil)
	for i, s := range v {
		if s.From != "aa" || s.To != "bb" || s.Reason != "ineligible" || s.At.IsZero() || s != r.Load().Switches[i] {
			t.Fatal(s)
		}
	}
}
