package stats

import (
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
)

func TestPBPassive(t *testing.T) {
	h := http.Header{"Server-Timing": {"gw;dur=invalid, hb;dur=123", "other;dur=1, gw;dur=123.4, hb;dur=15000"}}
	if gw, hb := Timing(h); gw != 123400*time.Microsecond || hb != 15*time.Second {
		t.Fatal(gw, hb)
	}
	for _, v := range []string{"gw;dur=-1", "gw;dur=NaN", "gw;dur=3600001", "hb;dur=999", "hb;dur=120001"} {
		if gw, hb := Timing(http.Header{"Server-Timing": {v}}); gw != -1 || hb != 0 {
			t.Error(v)
		}
	}
	b := New(core.Defaults().Routing)
	now := time.Now()
	sample := ExchangeSample{Start: now, Written: now, Head: now.Add(8050 * time.Millisecond), GW: 8 * time.Second}
	b.Exchange("aa", sample)
	b.Connected("aa", dial.Timings{TCP: time.Millisecond})
	sample.Bytes = 1 << 20
	sample.Head = sample.Head.Add(2 * time.Second)
	b.Exchange("aa", sample)
	sample.GW = -1
	b.Exchange("aa", sample)
	s := b.Snapshots()["aa"]
	if s.RTT != 50*time.Millisecond || s.Uplink != 4<<20 {
		t.Fatal(s)
	}
}

func TestPBBreaker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New(core.Defaults().Routing)
		for i := range 2 {
			for range 2 {
				b.Observe("aa", Unreachable)
			}
			s := b.Snapshots()["aa"]
			if s.Health != Open || time.Until(s.RetryAt) != 30*time.Second<<i {
				t.Fatal(s)
			}
			time.Sleep(time.Until(s.RetryAt))
			b.Advance(time.Now())
			if b.Snapshots()["aa"].Health != HalfOpen {
				t.Fatal("recovery")
			}
			b.Ping("aa", time.Millisecond)
			if b.Snapshots()["aa"].Health != Closed {
				t.Fatal("closed")
			}
		}
		b.Wake()
		for range 3 {
			b.Observe("aa", Unreachable)
		}
		if b.Snapshots()["aa"].Health != Closed {
			t.Fatal("wake")
		}
	})
}

func TestNetworkChangeAndWake(t *testing.T) {
	b := New(core.Defaults().Routing)
	for _, v := range []string{"local-a", "local:v6", "local-a", "local-b"} {
		b.Connected("aa", dial.Timings{Local: v})
	}
	if len(b.Events) != 1 || (<-b.Events).Signal != Network {
		t.Fatal("change detection")
	}
	b.Wake()
	b.Exchange("aa", ExchangeSample{Start: time.Now().Add(-time.Hour), Failed: true})
	if b.Snapshots()["aa"].FailureShare != 0 {
		t.Fatal("pre-wake sample admitted")
	}
}

func TestSplitRouting(t *testing.T) {
	b := New(core.Defaults().Routing)
	for range 10 {
		b.Connected("aa", dial.Timings{Local: "interface-a"})
		b.Connected("bb", dial.Timings{Local: "interface-b"})
	}
	if len(b.Events) != 0 {
		t.Fatal("split routing signalled a network change")
	}
	b.Connected("aa", dial.Timings{Local: "interface-b"})
	if len(b.Events) != 1 || (<-b.Events) != (Event{ID: "aa", Signal: Network}) {
		t.Fatal("expected exactly one change")
	}
}

func TestHistoryRing(t *testing.T) {
	var r record
	now := time.Now()
	for i := 1; i <= 20; i++ {
		r.RTT = time.Duration(i)
		r.sample(now)
		r.RTT += 100
		r.sample(now.Add(4999 * time.Millisecond))
		now = now.Add(5 * time.Second)
	}
	if r.HistoryN != 16 || r.History[0] != 105 || r.History[15] != 120 {
		t.Fatal(r.History)
	}
	b := New(core.Defaults().Routing)
	for i := range 128 {
		b.Ping(core.EndpointID(string(rune(i))), time.Millisecond)
	}
	var got Snapshots
	n := testing.AllocsPerRun(100, func() { got = b.Snapshots() })
	if n > 10 || len(got) != 128 {
		t.Fatal("allocations", n, len(got))
	}
	b.Ping("a", time.Second)
	if got["a"].History[0] != time.Millisecond {
		t.Fatal("snapshot aliased mutable book")
	}
}

func TestWindowRingPrunesAndCounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := core.Defaults().Routing
		cfg.FailureWindowSeconds = 10
		cfg.EjectStreamFailures = 100
		b := New(cfg)
		for range 50 {
			b.Observe("aa", Served)
		}
		for range 50 {
			b.Observe("aa", Lost)
		}
		if got := b.Snapshots().Get("aa").FailureShare; got != 0.5 {
			t.Fatalf("FailureShare = %v, want 0.5", got)
		}
		time.Sleep(11 * time.Second)
		if got := b.Snapshots().Get("aa").FailureShare; got != 0 {
			t.Fatalf("FailureShare after window = %v, want 0", got)
		}
	})
}
