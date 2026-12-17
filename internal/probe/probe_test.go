package probe

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/netsim"
	"github.com/DogeNet-LLC/omgvela/internal/pool"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
)

func TestPBPhases(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		p := pool.New(w.Dialer)
		defer p.Close()
		c := core.Defaults()
		c.Probe.PingCount = 2
		c.Probe.SSEFrames = 3
		c.Probe.UploadBytes = 65536
		var mu sync.Mutex
		var pings, uploads, ongoing, streams int
		var starts []time.Time
		r := &Runner{Pool: p, Stats: stats.New(c.Routing), Config: func() core.Config { return c }}
		seen := map[string]int{}
		var started time.Time
		phaseStarts := map[string]time.Time{}
		for i := range 4 {
			g := &netsim.Gateway{Link: netsim.Link{Latency: 5 * time.Millisecond, UpBps: 8 << 20}, Handler: http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				mu.Lock()
				v := r.Progress()
				phase := "ping"
				if req.ContentLength > 0 {
					phase = "upload"
				}
				if req.URL.Query().Get("mode") == "sse" {
					phase = "sse"
				}
				if !v.Active || v.Phase != phase || v.Scope != "startup" || v.StartedAt.IsZero() || v.Total != 4 || v.Completed < seen[phase] || v.Completed >= v.Total {
					t.Errorf("progress %+v expected %s", v, phase)
				}
				if started.IsZero() {
					started = v.StartedAt
				}
				if at, ok := phaseStarts[phase]; !ok {
					phaseStarts[phase] = v.PhaseStartedAt
				} else if at != v.PhaseStartedAt {
					t.Errorf("phase clock reset: %+v", v)
				}
				if v.StartedAt != started || v.PhaseStartedAt.Before(started) || v.PhasePct != v.Completed*100/4 {
					t.Errorf("phase progress: %+v", v)
				}
				seen[phase] = v.Completed
				mu.Unlock()
				if req.Method != "POST" || req.URL.Path != Path || req.ContentLength < 0 || req.Header.Get("Authorization") != "" || req.UserAgent() != "" {
					t.Error("invalid anonymous probe")
				}
				rw.Header().Set("Server-Timing", "gw;dur=0")
				mu.Lock()
				if req.URL.Query().Get("mode") == "upload" {
					if req.ContentLength > 0 {
						if ongoing != 0 || streams != 0 || pings != 8 {
							t.Error("overlapping upload")
						}
						uploads++
						ongoing++
						mu.Unlock()
						time.Sleep(time.Millisecond)
						mu.Lock()
						ongoing--
					} else {
						pings++
					}
					mu.Unlock()
					fmt.Fprintf(rw, `{"probe":"upload","received_bytes":%d}`, req.ContentLength)
					return
				}
				if ongoing != 0 || uploads != 4 {
					t.Error("early stream")
				}
				streams++
				starts = append(starts, time.Now())
				mu.Unlock()
				rw.Header().Set("Content-Type", "text/event-stream")
				for i := range 4 {
					if i > 0 {
						time.Sleep(50 * time.Millisecond)
						// All four streams have delivered i frames, none has finished.
						v := r.Progress()
						if v.Completed != 0 || v.PhasePct != min(99, i*100/3) {
							t.Errorf("after %d frames per stream: %+v", i, v)
						}
					}
					event := "probe"
					if i == 3 {
						event = "done"
					}
					fmt.Fprintf(rw, "event: %s\ndata: {\"seq\":%d,\"t_ms\":%d}\n\n", event, i, i*50)
					rw.(http.Flusher).Flush()
				}
			})}
			c.Endpoints = append(c.Endpoints, w.Add("ep"+strconv.Itoa(i), g))
		}
		b := r.Stats
		r.Run(t.Context(), Startup, nil, nil)
		if v := r.Progress(); v.Phase != "idle" || v.Active || len(seen) != 3 {
			t.Fatal(v, seen)
		}
		mu.Lock()
		defer mu.Unlock()
		if !phaseStarts["sse"].After(phaseStarts["upload"]) || !phaseStarts["upload"].After(phaseStarts["ping"]) {
			t.Fatal(phaseStarts)
		}
		if streams != 4 || starts[3].Sub(starts[0]) > 50*time.Millisecond {
			t.Fatal(pings, uploads, streams, starts)
		}
		for _, v := range b.Snapshots() {
			if v.Uplink <= 0 || v.RTT <= 0 || v.FailureShare != 0 {
				t.Fatal(v)
			}
		}
	})
}

func TestPBPausesAndDeferral(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		p := pool.New(w.Dialer)
		defer p.Close()
		c := core.Defaults()
		c.Probe.PingCount = 1
		r := &Runner{Pool: p, Stats: stats.New(c.Routing), Config: func() core.Config { return c }, Busy: func() bool { return true }}
		for _, status := range []int{429, 503, 404, 405, 200} {
			g := &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "1")
				w.Header().Set("Server-Timing", "gw;dur=0")
				w.Header().Set("X-Api-Version", "1")
				w.WriteHeader(status)
				fmt.Fprint(w, `{"probe":"upload","received_bytes":0}`)
			})}
			ep := w.Add("ep"+strconv.Itoa(status), g)
			c.Endpoints = []core.Endpoint{ep}
			now := time.Now()
			r.Run(t.Context(), Startup, nil, nil)
			s := r.Stats.Snapshots()[ep.ID]
			if s.Health != stats.Closed || s.FailureShare != 0 {
				t.Fatal(s)
			}
			if status == 429 || status == 503 {
				if !r.Paused(Ping) {
					t.Fatal(status)
				}
				time.Sleep(time.Minute)
				if r.Paused(Ping) {
					t.Fatal("pause remained")
				}
			}
			if status == 404 || status == 405 {
				if !s.Unmeasured {
					t.Fatal(status)
				}
			}
			if status == 200 && (time.Since(now) < time.Minute || g.Ledger().RequestStarts != 1) {
				t.Fatal("busy", g.Ledger())
			}
		}
		if _, ok := readStream(strings.NewReader("event: done\ndata: {\"seq\":600,\"t_ms\":0}\n\n"), c.Probe, nil); ok {
			t.Fatal("accepted gap")
		}
	})
}

func TestPBScheduler48h(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := core.Defaults()
		r := &Runner{Stats: stats.New(c.Routing), Config: func() core.Config { return c }}
		cycles := 0
		s := New(r, func(n int) []core.EndpointID {
			if n != 3 {
				t.Error(n)
			}
			cycles++
			return nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if !s.Trigger(Manual) || s.Trigger(Manual) || !s.Trigger(Degraded) || s.Trigger(Network) {
			t.Fatal("cooldown")
		}
		go s.Serve(ctx)
		time.Sleep(48 * time.Hour)
		synctest.Wait()
		if cycles < 8 || cycles > 10 || !s.Trigger(Network) || !s.Trigger(Manual) {
			t.Fatal(cycles)
		}
	})
}

func TestSchedulerState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var r Runner
		if p := r.Progress(); p.Active || p.Phase != "idle" {
			t.Fatal(p)
		}
		r.Stats = stats.New(core.Defaults().Routing)
		measured := make(chan struct{}, 1)
		r.Measured = measured
		gate := make(chan struct{})
		calls := 0
		var s *Scheduler
		r.Config = func() core.Config {
			switch calls++; calls {
			case 2: // the manual run
				<-gate
			case 3: // the recovery run
				if v := s.State(); v.Active || v.Pending {
					t.Error("recovery shown", v)
				}
			}
			return core.Defaults()
		}
		s = New(&r, nil)
		if !s.Trigger(Manual) || !s.State().Pending || s.State().Cooldown != time.Minute {
			t.Fatal(s.State())
		}

		go s.Serve(ctx)
		synctest.Wait()
		if v := s.State(); !v.Active || v.Pending || !v.FinishedAt.IsZero() {
			t.Fatal(v)
		}
		time.Sleep(time.Second)
		close(gate)
		synctest.Wait()
		v := s.State()
		if v.Active || v.Pending || v.FinishedAt.IsZero() || v.Cooldown != 59*time.Second {
			t.Fatal(v)
		}
		<-measured
		s.Trigger(Recovery)
		if s.State().Pending {
			t.Fatal("recovery shown as pending")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if after := s.State(); after.FinishedAt != v.FinishedAt || after.Phase != "idle" || len(measured) != 1 {
			t.Fatal(after, len(measured))
		}
	})
}

func TestTriggerAllWidensSubset(t *testing.T) {
	s := New(&Runner{Config: core.Defaults}, nil)
	s.Trigger(Added, "ep-1")
	s.Trigger(Added)
	s.mu.Lock()
	ids := s.pending[Added]
	s.mu.Unlock()
	if ids != nil {
		t.Fatalf("expected all-endpoints (nil), got %v", ids)
	}
}

func TestStreamProgressResets(t *testing.T) {
	var r Runner
	for range 2 {
		r.publish(Progress{Active: true, Phase: "sse", Total: 2}, 600)
		check := func(completed, pct int) {
			t.Helper()
			if p := r.Progress(); p.Completed != completed || p.Total != 2 || p.PhasePct != pct {
				t.Fatalf("want %d completed and %d%%, got %+v", completed, pct, p)
			}
		}
		check(0, 0)
		r.frames.Add(600)
		check(0, 50)
		r.completed()
		check(1, 50)
		r.frames.Add(600)
		check(1, 99)
		r.completed()
		check(2, 100)
	}
}

func TestProgressWithoutTotals(t *testing.T) {
	r := Runner{progress: Progress{Active: true, Phase: "sse", Total: 1}}
	if p := r.Progress(); p.PhasePct != 0 {
		t.Fatal(p)
	}
	r.publish(Progress{Active: true, Phase: "ping"}, 0)
	r.completed()
	if p := r.Progress(); p.PhasePct != 0 || p.Completed != 0 {
		t.Fatal(p)
	}
}
