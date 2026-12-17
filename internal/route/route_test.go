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

func TestBootstrapReplacement(t *testing.T) {
	c := pair()
	c.Endpoints[0].ID = "bootstrap-1"
	r := New()
	r.Random = func() float64 { return 0 }
	r.Build(c, nil)
	r.Build(pair(), nil)
	for _, sw := range r.Load().Switches {
		if sw.From != "bootstrap-1" || sw.To != "aa" || sw.Reason != "initial" {
			t.Fatal(sw)
		}
	}
}

func ping(ms int) *stats.Snapshot {
	d := time.Duration(ms) * time.Millisecond
	return &stats.Snapshot{RTT: d, BaseRTT: d}
}

func measured(ms int, mbps float64) *stats.Snapshot {
	s := ping(ms)
	s.Uplink = mbps * 1e6
	return s
}

func TestProvisionalChoice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := pair()
		c.Routing.MinDwellSeconds, c.Routing.SwitchConfirmations = 60, 3
		r := New()
		r.Random = func() float64 { return 0 }
		check := func(ss stats.Snapshots, want core.EndpointID, reason string) {
			t.Helper()
			r.Build(c, ss)
			if tab := r.Load(); tab.Plans[BucketS][0].ID != want || tab.Switches[BucketS].Reason != reason {
				t.Fatal(tab.Switches[BucketS])
			}
		}
		check(nil, "aa", "initial")
		// A score change alone is insufficient if the leader is still unmeasured.
		check(stats.Snapshots{"aa": {Stall: .5}}, "aa", "initial")
		slow, fast := ping(284), ping(39)
		ss := stats.Snapshots{"aa": slow, "bb": fast}
		time.Sleep(2 * time.Second)
		check(ss, "bb", "out_of_band")

		// The replacement was measured at selection. Enforce the entire dwell.
		ss["aa"], ss["bb"] = fast, slow
		check(ss, "bb", "out_of_band")
		time.Sleep(time.Minute - time.Nanosecond)
		check(ss, "bb", "out_of_band")
		time.Sleep(time.Nanosecond)
		check(ss, "aa", "out_of_band")

		// All pings finished with the original primary in band. After dwell,
		// a later regression must still span all three confirmations.
		r = New()
		r.Random = func() float64 { return 0 }
		check(nil, "aa", "initial")
		check(ss, "aa", "initial")
		time.Sleep(time.Minute)
		ss["aa"], ss["bb"] = slow, fast
		check(ss, "aa", "initial")
		time.Sleep(2*confirmation - time.Nanosecond)
		check(ss, "aa", "initial")
		time.Sleep(time.Nanosecond)
		check(ss, "bb", "out_of_band")
	})
}

func TestProvisionalUploadBuckets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := pair()
		c.Routing.MinDwellSeconds, c.Routing.SwitchConfirmations = 60, 3
		r := New()
		r.Random = func() float64 { return 0 }
		r.Build(c, nil)
		// Ping completes with aa still inside the M/L band under the default
		// 5 Mbps uplink assumption: S settles, while M and L stay provisional.
		ss := stats.Snapshots{"aa": ping(118), "bb": ping(39)}
		time.Sleep(2 * time.Second)
		r.Build(c, ss)
		if tab := r.Load(); tab.Plans[BucketS][0].ID != "bb" || tab.Plans[BucketM][0].ID != "aa" || tab.Plans[BucketL][0].ID != "aa" {
			t.Fatal(tab.Plans)
		}
		if r.choices[BucketS].provisional || !r.choices[BucketM].provisional || !r.choices[BucketL].provisional {
			t.Fatalf("unexpected provisional flags: %+v", r.choices)
		}

		// Upload completes: bb is far faster, so M and L switch immediately and
		// retire provisional status.
		time.Sleep(5 * time.Second)
		ss["aa"], ss["bb"] = measured(118, 7.9), measured(39, 21.6)
		r.Build(c, ss)
		for _, b := range []Bucket{BucketM, BucketL} {
			if tab := r.Load(); tab.Plans[b][0].ID != "bb" || tab.Switches[b].Reason != "out_of_band" || r.choices[b].provisional {
				t.Fatalf("bucket %d: plan=%s sw=%+v prov=%v", b, tab.Plans[b][0].ID, tab.Switches[b], r.choices[b].provisional)
			}
		}

		// Once upload-measured, M and L must enforce the full dwell window.
		ss["aa"], ss["bb"] = measured(39, 21.6), measured(118, 7.9)
		r.Build(c, ss)
		time.Sleep(time.Minute - time.Nanosecond)
		r.Build(c, ss)
		for _, b := range []Bucket{BucketM, BucketL} {
			if got := r.Load().Plans[b][0].ID; got != "bb" {
				t.Fatalf("bucket %d switched early to %s", b, got)
			}
		}
		time.Sleep(time.Nanosecond)
		r.Build(c, ss)
		for _, b := range []Bucket{BucketM, BucketL} {
			if got := r.Load().Plans[b][0].ID; got != "aa" {
				t.Fatalf("bucket %d did not switch after dwell: %s", b, got)
			}
		}
	})
}

func TestBootstrapFailover(t *testing.T) {
	for _, tc := range []struct {
		name              string
		next              core.EndpointID
		removed, disabled bool
	}{
		{name: "breaker", next: "bootstrap-2"},
		{name: "removed bootstrap", next: "bootstrap-2", removed: true},
		{name: "configured breaker", next: "bb"},
		{name: "configured zero weight", next: "bb", disabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pair()
			c.Endpoints[0].ID, c.Endpoints[1].ID = "bootstrap-1", tc.next
			r := New()
			r.Random = func() float64 { return 0 }
			r.Build(c, nil)
			ss := stats.Snapshots{}
			switch {
			case tc.removed:
				c.Endpoints = c.Endpoints[1:]
			case tc.disabled:
				c.Endpoints[0].Weight = 0
			default:
				ss["bootstrap-1"] = &stats.Snapshot{Health: stats.Open}
			}
			r.Build(c, ss)
			for _, sw := range r.Load().Switches {
				if sw.From != "bootstrap-1" || sw.To != tc.next || sw.Reason != "ineligible" {
					t.Fatal(sw)
				}
			}
		})
	}
}

func TestProvisionalMidPing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := pair()
		c.Endpoints[2] = core.Endpoint{ID: "cc", Tier: core.TierPublic, Weight: 100}
		r := New()
		r.Random = func() float64 { return 0 }
		ss := stats.Snapshots{}
		check := func(id core.EndpointID, provisional bool) {
			t.Helper()
			r.Build(c, ss)
			if got := r.Load().Plans[BucketS][0].ID; got != id || r.choices[BucketS].provisional != provisional {
				t.Fatalf("want %s provisional=%v, got %+v", id, provisional, r.choices[BucketS])
			}
		}
		check("aa", true)
		time.Sleep(time.Second)
		ss["bb"] = ping(100)
		check("bb", true)
		// Rebuilding while the measured primary is in band must still
		// leave room for the outstanding pings.
		check("bb", true)
		time.Sleep(200 * time.Millisecond)
		ss["cc"] = ping(39)
		check("cc", true)
		ss["aa"] = ping(284)
		check("cc", false)
		ss["cc"] = ping(300)
		check("cc", false)
	})
}

func TestProvisionalTCPOnly(t *testing.T) {
	c := pair()
	r := New()
	r.Random = func() float64 { return 0 }
	ss := stats.Snapshots{"aa": {RTT: time.Millisecond}}
	r.Build(c, ss)
	r.Build(c, ss)
	if !r.choices[BucketS].provisional {
		t.Fatal("TCP handshake ended provisional selection")
	}
	ss["bb"] = &stats.Snapshot{RTT: time.Millisecond}
	ss["aa"] = ping(284)
	r.Build(c, ss)
	if got := r.Load().Plans[BucketS][0].ID; got != "aa" {
		t.Fatal("switched on TCP alone", got)
	}
	ss["bb"] = ping(39)
	r.Build(c, ss)
	if sw := r.Load().Switches[BucketS]; sw.To != "bb" || sw.Reason != "out_of_band" || r.choices[BucketS].provisional {
		t.Fatal(sw)
	}
}

func TestProvisionalStraggler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := pair()
		c.Routing.MinDwellSeconds, c.Routing.SwitchConfirmations = 60, 3
		c.Endpoints[2] = core.Endpoint{ID: "cc", Tier: core.TierPublic, Weight: 100}
		r := New()
		r.Random = func() float64 { return 0 }
		r.Build(c, nil)
		time.Sleep(20 * time.Second)
		ss := stats.Snapshots{"bb": ping(100)}
		r.Build(c, ss)
		if sw := r.Load().Switches[BucketS]; sw.To != "bb" {
			t.Fatal(sw)
		}
		// cc never answers. At the original deadline, bb has 20s of dwell left.
		time.Sleep(40 * time.Second)
		ss["aa"] = ping(39)
		r.Build(c, ss)
		if got := r.choices[BucketS]; got.id != "bb" || got.provisional {
			t.Fatal(got)
		}
		time.Sleep(20*time.Second - time.Nanosecond)
		r.Build(c, ss)
		if got := r.Load().Plans[BucketS][0].ID; got != "bb" {
			t.Fatal(got)
		}
		time.Sleep(time.Nanosecond)
		r.Build(c, ss)
		if got := r.Load().Plans[BucketS][0].ID; got != "aa" {
			t.Fatal(got)
		}
	})
}
