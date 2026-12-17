// Package engine composes the data plane. It has no dependency on a UI or control server.
package engine

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/listen"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/pool"
	"github.com/DogeNet-LLC/omgvela/internal/probe"
	"github.com/DogeNet-LLC/omgvela/internal/proxy"
	"github.com/DogeNet-LLC/omgvela/internal/remote"
	"github.com/DogeNet-LLC/omgvela/internal/route"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
)

// Event is a change the engine reports to the activity log; Message says it in English.
type Event struct {
	Kind    string
	Code    EventCode
	Params  map[string]string
	Message string
}

type EventCode string

const (
	ConfigUpdated EventCode = "config.updated" // the config server sent a new snapshot
	ProbeMeasured EventCode = "probe.measured"
	RouteSwitched EventCode = "switch.route" // params bucket, from, to, reason
)

type Options struct {
	Observe     func(proxy.Trace)
	Event       func(Event)
	Registry    *scrub.Registry
	Paths       paths.Paths
	Settings    settings.Settings
	Overrides   settings.Overrides // reapplied to every settings change
	Credentials settings.Credentials
	Dialer      dial.Dialer
	Log         io.Writer
}

type Engine struct {
	dispatch    sync.RWMutex
	mu          sync.Mutex
	opts        Options
	ctx         context.Context
	cancel      context.CancelFunc
	Listener    *listen.Manager
	Registry    *scrub.Registry
	current     atomic.Pointer[plane]
	traffic     proxy.Traffic
	retiring    sync.WaitGroup
	Errors      chan error
	previousLog io.Writer
}

type refreshKind uint8

const (
	refreshNone refreshKind = iota
	refreshPrivate
	refreshFull
)

type plane struct {
	*proxy.Handler
	client     *remote.Client
	scheduler  *probe.Scheduler
	event      func(Event)
	errors     chan<- error
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	requests   sync.WaitGroup
	discovered chan struct{} // closed when the first discovery cycle ends
	measured   chan struct{}
	refresh    chan struct{}

	mu          sync.Mutex
	interrupt   context.CancelFunc // cancels the discovery cycle in progress
	refreshKind refreshKind

	// Only watch reads or writes these once the plane has started.
	last    core.Config
	started bool
}

func Start(parent context.Context, o Options) (*Engine, error) {
	if err := o.Settings.Validate(); err != nil {
		return nil, err
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	ctx, cancel := context.WithCancel(parent)
	e := &Engine{ctx: ctx, cancel: cancel, opts: o, Registry: new(scrub.Registry), Errors: make(chan error, 8)}
	if o.Registry != nil {
		e.Registry = o.Registry
	}
	writer := scrub.Redactor{Registry: e.Registry}.Writer(o.Log)
	p, err := e.newPlane(o.Settings)
	if err != nil {
		cancel()
		return nil, err
	}
	e.current.Store(p)
	e.Listener = listen.New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.dispatch.RLock()
		p := e.current.Load()
		p.requests.Add(1)
		e.dispatch.RUnlock()
		defer p.requests.Done()
		p.ServeHTTP(w, r)
	}), writer)
	if err = e.Listener.Rebind(target(o.Settings)); err != nil {
		cancel()
		p.stop()
		return nil, err
	}
	// The standard HTTP stack can report unsolicited bytes via the global logger.
	e.previousLog = log.Writer()
	log.SetOutput(writer)
	p.start()
	go func() {
		select {
		case <-parent.Done():
		case <-ctx.Done():
			if parent.Err() == nil {
				return
			}
		}
		shutdown, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		e.Shutdown(shutdown)
	}()
	return e, nil
}

func (e *Engine) ProbeState() probe.State  { return e.current.Load().scheduler.State() }
func (e *Engine) Origins() []core.Endpoint { return e.current.Load().client.Origins() }
func (e *Engine) Dialer() dial.Dialer {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.dialer(e.opts.Settings)
}
func (e *Engine) dialer(s settings.Settings) dial.Dialer {
	if e.opts.Dialer != nil {
		return e.opts.Dialer
	}
	return dial.New(dial.Options{AllowPrivate: s.AllowPrivate, UpstreamProxy: s.UpstreamProxy, Registry: e.Registry})
}
func target(s settings.Settings) listen.Target { return listen.Target{Port: s.Listen.Port, LAN: s.LAN} }
func (e *Engine) newPlane(s settings.Settings) (*plane, error) {
	pl := pool.New(e.dialer(s))
	dir := e.opts.Paths.Cache
	if dir == "" && e.opts.Paths.Data != "" {
		dir = filepath.Join(e.opts.Paths.Data, "cache")
	}
	client, err := remote.New(pl, dir, s.ConfigURLs, s.Endpoints, e.opts.Credentials.Key, e.Registry)
	if err != nil {
		pl.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(e.ctx)
	p := &plane{
		Handler: &proxy.Handler{Observe: e.opts.Observe, Pool: pl, Router: route.New(), Stats: stats.New(client.Config().Routing), Traffic: &e.traffic},
		client:  client, event: e.opts.Event, errors: e.Errors, ctx: ctx, cancel: cancel,
		discovered: make(chan struct{}), measured: make(chan struct{}, 1), refresh: make(chan struct{}, 1),
	}
	runner := &probe.Runner{Pool: pl, Stats: p.Stats, Config: client.Config, Busy: func() bool { return e.traffic.Uploads.Load() > 0 }, Measured: p.measured}
	p.scheduler = probe.New(runner, p.top)
	p.build()
	return p, nil
}

func (p *plane) start() {
	p.wg.Go(func() { p.discover(p.ctx) })
	p.wg.Go(func() { p.watch(p.ctx) })
}

func (p *plane) top(n int) []core.EndpointID {
	plans := p.Router.Load().Plans
	var ids []core.EndpointID
	for _, plan := range plans {
		if len(plan) > 0 && !slices.Contains(ids, plan[0].ID) {
			ids = append(ids, plan[0].ID)
		}
	}
	for _, ep := range plans[route.BucketM] {
		if len(ids) >= n {
			break
		}
		if !slices.Contains(ids, ep.ID) {
			ids = append(ids, ep.ID)
		}
	}
	return ids
}

// build applies the current configuration and measurements to the routes.
// Only watch calls it once the plane has started.
func (p *plane) build() {
	c := p.client.Config()
	p.Stats.Configure(c.Routing)
	old := map[core.EndpointID]core.Endpoint{}
	for _, ep := range p.last.Endpoints {
		old[ep.ID] = ep
	}
	var added []core.EndpointID
	for _, ep := range c.Endpoints {
		before, ok := old[ep.ID]
		delete(old, ep.ID)
		if !ok || !before.SameTarget(ep) || before.Weight == 0 && ep.Weight > 0 {
			if ok {
				p.Pool.Forget(ep.ID)
			}
			if ep.Weight > 0 {
				added = append(added, ep.ID)
			}
		} else if ep.Weight == 0 && before.Weight > 0 {
			p.Pool.Forget(ep.ID)
		}
	}
	for id := range old {
		p.Pool.Forget(id)
	}
	p.last = c
	p.Router.Build(c, p.Stats.Snapshots())
	if len(added) > 0 && p.started {
		p.scheduler.Trigger(probe.Added, added...)
	}
}

// discover fetches the configuration. The client signals each change, so
// watch rebuilds the routes.
func (p *plane) discover(ctx context.Context) {
	attempts := 0
	for first := true; ctx.Err() == nil; {
		cycle, cancel := context.WithCancel(ctx)
		p.mu.Lock()
		p.interrupt = cancel
		skipPublic := !first && p.refreshKind == refreshPrivate
		p.refreshKind = refreshNone
		p.mu.Unlock()
		var pub, priv error
		if !skipPublic {
			pub = p.client.Public(cycle)
		}
		if cycle.Err() == nil {
			priv = p.client.Private(cycle)
		}
		p.mu.Lock()
		p.interrupt = nil
		p.mu.Unlock()
		interrupted := cycle.Err() != nil
		cancel()
		wait := probe.Jitter(p.client.Config().RefreshSeconds)
		if !interrupted {
			if first {
				first = false
				close(p.discovered)
			}
			if pub != nil || priv != nil {
				select {
				case p.errors <- errors.Join(pub, priv):
				default:
				}
				if pub != nil || !errors.Is(priv, remote.ErrRejected) {
					wait = time.Second * time.Duration([]int{2, 5, 15, 60, 300}[min(attempts, 4)])
					attempts++
				}
			} else {
				attempts = 0
			}
		}
		// An interrupted cycle left a refresh request, so this restarts at once.
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		case <-p.refresh:
		}
	}
}

func (p *plane) checkWake(wall, elapsed time.Duration) {
	if drift := wall - elapsed; drift > time.Minute || drift < -time.Minute {
		p.Pool.Flush()
		p.Stats.Wake()
	}
}

func (p *plane) watch(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	last := time.Now()
	bad := map[core.EndpointID]int{}
	discovered := p.discovered
	var expiryTimer *time.Timer
	var expiryAt time.Time
	defer func() {
		if expiryTimer != nil {
			expiryTimer.Stop()
		}
	}()
	for {
		var expiry <-chan time.Time
		nextExpiry := p.client.Expiry()
		if !nextExpiry.Equal(expiryAt) {
			expiryAt = nextExpiry
			if expiryTimer != nil {
				expiryTimer.Stop()
				expiryTimer = nil
			}
			if d := time.Until(expiryAt); d > 0 {
				expiryTimer = time.NewTimer(d)
			}
		}
		if expiryTimer != nil {
			expiry = expiryTimer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-discovered:
			// Startup precedes every Added probe because both start here.
			discovered = nil
			p.build()
			p.started = true
			p.scheduler.Trigger(probe.Startup)
			p.wg.Go(func() { p.scheduler.Serve(ctx) })
		case <-expiry:
			expiryTimer = nil
			p.build()
		case ev := <-p.Router.Events:
			if p.event != nil {
				bucket := string("SML"[ev.Bucket])
				p.event(Event{
					Kind: "switch", Code: RouteSwitched,
					Params:  map[string]string{"bucket": bucket, "from": string(ev.From), "to": string(ev.To), "reason": ev.Reason},
					Message: bucket + " " + string(ev.From) + " → " + string(ev.To) + " " + ev.Reason,
				})
			}
		case <-p.client.Changed:
			if p.event != nil {
				p.event(Event{Kind: "config", Code: ConfigUpdated, Message: "snapshot updated"})
			}
			p.build()
		case <-p.measured:
			if p.event != nil {
				p.event(Event{Kind: "probe", Code: ProbeMeasured, Message: "measurements updated"})
			}
			p.build()
		case ev := <-p.Stats.Events:
			switch ev.Signal {
			case stats.Network:
				p.Pool.Flush()
				if p.scheduler.Trigger(probe.Network) {
					p.requestRefresh(false)
				}
			case stats.Opened, stats.Stalled, stats.SlowUplink:
				if ev.Signal == stats.Opened {
					p.Pool.Forget(ev.ID)
				}
				if slices.Contains(p.top(0), ev.ID) {
					p.scheduler.Trigger(probe.Degraded)
				}
			}
			p.build()
		case <-tick.C:
			now := time.Now()
			p.checkWake(now.Round(0).Sub(last.Round(0)), now.Sub(last))
			last = now
			p.Stats.Advance(now)
			p.build()
			ss := p.Stats.Snapshots()
			for _, id := range p.top(0) {
				s := ss.Get(id)
				if s.BaseRTT > 0 && s.RTT > 2*s.BaseRTT {
					bad[id]++
					if bad[id] >= 3 {
						p.scheduler.Trigger(probe.Degraded)
					}
				} else {
					bad[id] = 0
				}
			}
			for id, s := range ss {
				if s.Health == stats.HalfOpen {
					p.scheduler.Trigger(probe.Recovery, id)
				}
			}
		}
	}
}

// requestRefresh starts a discovery cycle now, cancelling the one in progress.
func (p *plane) requestRefresh(privateOnly bool) {
	p.mu.Lock()
	if !privateOnly {
		p.refreshKind = refreshFull
	} else if p.refreshKind == refreshNone {
		p.refreshKind = refreshPrivate
	}
	if p.interrupt != nil {
		p.interrupt()
	}
	p.mu.Unlock()
	select {
	case p.refresh <- struct{}{}:
	default:
	}
}

func (p *plane) stop()                    { p.cancel(); p.wg.Wait(); p.Pool.Close() }
func (e *Engine) Handler() *proxy.Handler { return e.current.Load().Handler }
func (e *Engine) Probe(ids ...core.EndpointID) bool {
	return e.current.Load().scheduler.Trigger(probe.Manual, ids...)
}

// ErrKeyFromEnv refuses to replace a key the environment supplies.
var ErrKeyFromEnv = errors.New("API key supplied by the environment")

func (e *Engine) SetKey(k scrub.Secret) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx.Err() != nil {
		return e.ctx.Err()
	}
	if e.opts.Credentials.Environment {
		return ErrKeyFromEnv
	}
	if err := settings.SaveKey(e.opts.Paths.Data, k); err != nil {
		return err
	}
	e.opts.Credentials.Key = k
	p := e.current.Load()
	err := p.client.SetKey(k)
	p.requestRefresh(true)
	return err
}

// Apply commits the file snapshot only after binding its effective listener.
func (e *Engine) Apply(file settings.Settings) error {
	s, err := settings.Effective(file, e.opts.Overrides)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := file.Validate(); err != nil {
		return err
	}
	if e.ctx.Err() != nil || e.traffic.Draining.Load() {
		return errors.New("shutting down")
	}
	old := e.opts.Settings
	swap := old.AllowPrivate != s.AllowPrivate || old.UpstreamProxy != s.UpstreamProxy || !slices.Equal(old.ConfigURLs, s.ConfigURLs) || !slices.Equal(old.Endpoints, s.Endpoints)
	var next *plane
	err = e.Listener.Apply(target(s), func() error {
		if swap {
			var err error
			next, err = e.newPlane(s)
			if err != nil {
				return err
			}
		}
		return settings.Save(e.opts.Paths.Data, file)
	})
	if err != nil {
		if next != nil {
			next.stop()
		}
		return err
	}
	e.opts.Settings = s
	if swap {
		e.dispatch.Lock()
		prev := e.current.Swap(next)
		e.dispatch.Unlock()
		prev.cancel()
		next.start()
		e.retiring.Go(func() {
			prev.requests.Wait()
			prev.stop()
		})
	}
	return nil
}

func (e *Engine) Shutdown(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cancel()
	e.traffic.Draining.Store(true)
	err := e.Listener.Shutdown(ctx)
	e.traffic.Tunnels.Close()
	e.current.Load().stop()
	e.retiring.Wait()
	if e.previousLog != nil {
		log.SetOutput(e.previousLog)
		e.previousLog = nil
	}
	return err
}

// Snapshot is the engine state that status reports show.
type Snapshot struct {
	Config       core.Config
	Settings     settings.Settings
	Key          string // settings.Credentials.State
	Verification string
	Age          int64 // seconds since the public configuration was fetched
	Active       int64
	Tunnels      int
}

func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := e.current.Load()
	v := Snapshot{Config: p.client.Config(), Settings: e.opts.Settings, Key: e.opts.Credentials.State()}
	v.Verification, v.Age = p.client.State()
	v.Active, v.Tunnels = e.traffic.Active.Load(), e.traffic.Tunnels.Count()
	return v
}

func (e *Engine) Idle() bool {
	return e.traffic.Active.Load() == 0 && e.traffic.Tunnels.Count() == 0 && e.Listener.Idle()
}

func (e *Engine) Drain() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.traffic.Draining.Store(true)
	e.Listener.Drain()
}

func (e *Engine) ProbeTop() bool {
	p := e.current.Load()
	return e.Probe(p.top(p.client.Config().Probe.PeriodicTopN)...)
}
