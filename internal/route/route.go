package route

import (
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
)

type Bucket uint8

const (
	BucketS Bucket = iota
	BucketM
	BucketL
)

func Size(n int64) Bucket {
	if n >= 1<<20 {
		return BucketL
	}
	if n >= 0 && n < 64<<10 {
		return BucketS
	}
	return BucketM
}

type Plan []core.Endpoint
type Table struct {
	Switches   [3]Switch
	Estimates  map[core.EndpointID][3]int
	Membership map[core.EndpointID]string
	Revision   uint64
	Plans      [3]Plan
	Routing    core.Routing
}

type Switch struct {
	At       time.Time
	Bucket   Bucket
	From, To core.EndpointID
	Reason   string
}

// confirmation spaces the observations that SwitchConfirmations counts, so a
// burst of rebuilds cannot confirm a switch.
const confirmation = 5 * time.Second

type sticky struct {
	id               core.EndpointID
	provisional      bool
	provisionalSince time.Time // first blind draw, unchanged by mid-ping switches
	since            time.Time
	outside          time.Time // when the primary was first seen outside the band
	share            float64
	weights          map[core.EndpointID]int
}

type Router struct {
	last    [3]Switch
	mu      sync.Mutex
	table   atomic.Pointer[Table]
	choices [3]sticky
	Events  chan Switch
	Random  func() float64
}

func New() *Router {
	r := &Router{Random: rand.Float64, Events: make(chan Switch, 64)}
	r.table.Store(&Table{Routing: core.Defaults().Routing})
	return r
}

func (r *Router) Load() *Table { return r.table.Load() }
func (r *Router) Build(cfg core.Config, ss stats.Snapshots) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := &Table{
		Estimates:  make(map[core.EndpointID][3]int, len(cfg.Endpoints)),
		Membership: make(map[core.EndpointID]string, len(cfg.Endpoints)),
		Revision:   cfg.Revision,
		Routing:    cfg.Routing,
	}
	type scoredEp struct {
		ep       core.Endpoint
		baseTerm float64
		invUp    float64 // 8000 / uplink
	}
	healthy := make([]scoredEp, 0, len(cfg.Endpoints))
	var other, open []scoredEp
	var privSpeeds, pubSpeeds []float64
	for _, ep := range cfg.Endpoints {
		if ep.Weight <= 0 {
			continue
		}
		s := ss.Get(ep.ID)
		if s.Health != stats.Closed {
			open = append(open, scoredEp{ep: ep})
			continue
		}
		if s.Uplink > 0 {
			if ep.Tier == core.TierPrivate {
				privSpeeds = append(privSpeeds, s.Uplink)
			} else {
				pubSpeeds = append(pubSpeeds, s.Uplink)
			}
		}
		if ep.Tier == core.TierPrivate {
			healthy = append(healthy, scoredEp{ep: ep})
		} else {
			other = append(other, scoredEp{ep: ep})
		}
	}
	if len(healthy) == 0 {
		healthy, other = other, nil
	}
	if len(open) > 1 {
		sort.SliceStable(open, func(i, j int) bool { return ss.Get(open[i].ep.ID).LastSuccess.After(ss.Get(open[j].ep.ID).LastSuccess) })
	}
	median := func(v []float64) float64 {
		if len(v) == 0 {
			return 5e6
		}
		slices.Sort(v)
		return (v[(len(v)-1)/2] + v[len(v)/2]) / 2
	}
	tierUp := [3]float64{5e6, median(privSpeeds), median(pubSpeeds)}
	nominal := float64(cfg.Routing.NominalStreamMs)
	epTerms := func(ep core.Endpoint) (baseTerm, invUp float64) {
		s := ss.Get(ep.ID)
		up := s.Uplink
		if up == 0 {
			if int(ep.Tier) < len(tierUp) {
				up = tierUp[ep.Tier]
			} else {
				up = 5e6
			}
		}
		rt := s.RTT
		if rt <= 0 {
			rt = 200 * time.Millisecond
		}
		return float64(rt)/1e6 + s.Stall*nominal + 5000*s.FailureShare, 8000 / up
	}
	for i := range healthy {
		healthy[i].baseTerm, healthy[i].invUp = epTerms(healthy[i].ep)
	}
	for i := range other {
		other[i].baseTerm, other[i].invUp = epTerms(other[i].ep)
	}
	for _, ep := range cfg.Endpoints {
		base, invUp := epTerms(ep)
		t.Estimates[ep.ID] = [3]int{
			int(base + 8192*invUp + .5),
			int(base + (256<<10)*invUp + .5),
			int(base + (4<<20)*invUp + .5),
		}
	}
	bandFactor := 1 + float64(cfg.Routing.PoolBandPercent)/100
	sizes := [3]float64{8192, 256 << 10, 4 << 20}
	for i, size := range sizes {
		sort.SliceStable(healthy, func(a, b int) bool {
			return healthy[a].baseTerm+size*healthy[a].invUp < healthy[b].baseTerm+size*healthy[b].invUp
		})
		if len(other) > 1 {
			sort.SliceStable(other, func(a, b int) bool {
				return other[a].baseTerm+size*other[a].invUp < other[b].baseTerm+size*other[b].invUp
			})
		}
		count := 0
		if len(healthy) > 0 {
			limit := (healthy[0].baseTerm + size*healthy[0].invUp) * bandFactor
			for _, x := range healthy {
				if x.baseTerm+size*x.invUp <= limit {
					count++
				} else {
					break
				}
			}
		}
		candidates := make(Plan, len(healthy))
		for j, x := range healthy {
			candidates[j] = x.ep
		}
		for _, ep := range candidates[:count] {
			t.Membership[ep.ID] += string("SML"[i])
		}
		primary := r.choose(Bucket(i), candidates, count, &cfg, ss)
		p := make(Plan, 0, len(healthy)+len(other)+len(open))
		if primary >= 0 {
			p = append(p, candidates[primary])
		}
		for j, ep := range candidates {
			if j != primary {
				p = append(p, ep)
			}
		}
		for _, x := range other {
			p = append(p, x.ep)
		}
		for _, x := range open {
			p = append(p, x.ep)
		}
		t.Plans[i] = p
	}
	t.Switches = r.last
	r.table.Store(t)
}

func bootstrapReplaced(prev, leader core.EndpointID, endpoints []core.Endpoint) bool {
	return strings.HasPrefix(string(prev), "bootstrap-") &&
		!strings.HasPrefix(string(leader), "bootstrap-") &&
		!slices.ContainsFunc(endpoints, func(ep core.Endpoint) bool { return ep.ID == prev })
}

func (r *Router) choose(b Bucket, candidates Plan, n int, cfg *core.Config, ss stats.Snapshots) int {
	// RTT alone can be a local proxy's TCP handshake; medium and large buckets
	// also depend on measured uplink before retiring a blind startup pick.
	pingMeasured := func(id core.EndpointID) bool { return ss.Get(id).BaseRTT > 0 }
	measured := func(id core.EndpointID) bool {
		v := ss.Get(id)
		return v.BaseRTT > 0 && (b == BucketS || v.Uplink > 0)
	}
	s := &r.choices[b]
	now := time.Now()
	dwell := time.Duration(cfg.Routing.MinDwellSeconds) * time.Second
	if s.provisional && now.Sub(s.provisionalSince) >= dwell {
		s.provisional = false
	}
	prev := s.id
	idx := -1
	total := 0
	weights := map[core.EndpointID]int{}
	for i, ep := range candidates {
		if ep.ID == prev {
			idx = i
		}
		if i < n {
			total += ep.Weight
			weights[ep.ID] = ep.Weight
		}
	}
	reason := ""
	switch {
	case n == 0:
		reason = "unavailable"
	case prev == "" || (idx < 0 && bootstrapReplaced(prev, candidates[0].ID, cfg.Endpoints)):
		// A fetched configuration gets its own window after bootstrap.
		s.provisional = false
		reason = "initial"
	case idx < 0:
		reason = "ineligible"
	case idx >= n && s.provisional && pingMeasured(candidates[0].ID):
		// Allow each new leader through as concurrent pings and uploads finish.
		reason = "out_of_band"
	case idx >= n:
		if s.outside.IsZero() {
			s.outside = now
		}
		if now.Sub(s.outside) >= time.Duration(cfg.Routing.SwitchConfirmations-1)*confirmation && now.Sub(s.since) >= dwell {
			reason = "out_of_band"
		}
	default:
		s.outside = time.Time{}
		share := float64(weights[s.id]) / float64(total)
		changed := false
		for id, w := range weights {
			if old, ok := s.weights[id]; ok && old != w {
				changed = true
			}
		}
		if changed && share < s.share && r.Random() < 1-share/s.share {
			reason = "weight"
		}
	}
	if reason != "" {
		idx = -1
		if n > 0 {
			draw := int(r.Random() * float64(total))
			for j, ep := range candidates[:n] {
				draw -= ep.Weight
				if draw < 0 {
					idx = j
					break
				}
			}
		}
		s.id = ""
		if idx >= 0 {
			s.id = candidates[idx].ID
		}
		if prev != s.id {
			s.since = now
			if !s.provisional && idx >= 0 && dwell > 0 && !measured(s.id) {
				s.provisional = true
				s.provisionalSince = now
			}
			r.last[b] = Switch{Bucket: b, From: prev, To: s.id, Reason: reason, At: s.since}
			select {
			case r.Events <- r.last[b]:
			default:
			}
		}
		s.outside = time.Time{}
	}
	// The final ping can itself change the leader, so retire the bypass
	// only after evaluating this build.
	if s.provisional {
		s.provisional = slices.ContainsFunc(candidates, func(ep core.Endpoint) bool { return !measured(ep.ID) })
	}
	if n > 0 && idx < n {
		s.share = float64(weights[s.id]) / float64(total)
		s.weights = weights
	}
	return idx
}
