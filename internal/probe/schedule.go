package probe

import (
	"context"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
)

type Scope int

const (
	Startup Scope = iota
	Periodic
	Degraded
	Added
	Network
	Manual
	Recovery
)

func (s Scope) String() string {
	if s < Startup || s > Recovery {
		return ""
	}
	return [...]string{"startup", "periodic", "degraded", "added", "network", "manual", "recovery"}[s]
}

type State struct {
	Progress
	Pending    bool
	FinishedAt time.Time
	Cooldown   time.Duration
}

func (s *Scheduler) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := State{Progress: s.Runner.Progress(), FinishedAt: s.finishedAt, Cooldown: max(0, time.Until(s.manual))}
	v.Active = s.running
	for scope := range s.pending {
		if scope != Recovery {
			v.Pending = true
			break
		}
	}
	return v
}

type Scheduler struct {
	running          bool
	finishedAt       time.Time
	Runner           *Runner
	Top              func(int) []core.EndpointID
	mu               sync.Mutex
	pending          map[Scope][]core.EndpointID
	signal           chan struct{}
	manual, cooldown time.Time
}

func New(r *Runner, top func(int) []core.EndpointID) *Scheduler {
	return &Scheduler{Runner: r, Top: top, pending: map[Scope][]core.EndpointID{}, signal: make(chan struct{}, 1)}
}

func (s *Scheduler) Trigger(scope Scope, ids ...core.EndpointID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	switch scope {
	case Manual:
		if now.Before(s.manual) {
			return false
		}
		s.manual = now.Add(time.Minute)
	case Degraded, Network:
		if now.Before(s.cooldown) {
			return false
		}
		s.cooldown = now.Add(time.Duration(s.Runner.Config().Probe.DegradedCooldownSeconds) * time.Second)
	}
	if old, ok := s.pending[scope]; !ok {
		s.pending[scope] = append([]core.EndpointID(nil), ids...)
	} else if len(ids) == 0 {
		s.pending[scope] = nil
	} else if len(old) > 0 {
		for _, id := range ids {
			if !slices.Contains(old, id) {
				old = append(old, id)
			}
		}
		s.pending[scope] = old
	}
	select {
	case s.signal <- struct{}{}:
	default:
	}
	return true
}

func Jitter(seconds int) time.Duration {
	return time.Duration((.9 + .2*rand.Float64()) * float64(seconds) * 1e9)
}

func (s *Scheduler) Serve(ctx context.Context) {
	timer := time.NewTimer(Jitter(s.Runner.Config().Probe.PeriodicSeconds))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.Trigger(Periodic)
			timer.Reset(Jitter(s.Runner.Config().Probe.PeriodicSeconds))
		case <-s.signal:
			for scope := Startup; scope <= Recovery; scope++ {
				s.mu.Lock()
				ids, ok := s.pending[scope]
				delete(s.pending, scope)
				s.running = ok && scope != Recovery
				s.mu.Unlock()
				if ok && ctx.Err() == nil {
					s.Runner.Run(ctx, scope, ids, s.Top)
				}
				if ok && scope != Recovery {
					s.mu.Lock()
					s.running = false
					s.finishedAt = time.Now()
					s.mu.Unlock()
				}
			}
		}
	}
}
