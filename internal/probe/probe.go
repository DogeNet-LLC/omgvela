package probe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/pool"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
)

const Path = "/v1/mock/probe"

var (
	payloadMu  sync.Mutex
	payloadBuf []byte
)

func uploadPayload(n int) []byte {
	payloadMu.Lock()
	defer payloadMu.Unlock()
	if len(payloadBuf) < n {
		buf := make([]byte, n)
		rng := rand.NewChaCha8([32]byte{1})
		_, _ = rng.Read(buf)
		payloadBuf = buf
	}
	return payloadBuf[:n]
}

type Kind uint8

const (
	Ping Kind = iota
	Upload
	Stream
)

type Progress struct {
	Active           bool
	Phase, Scope     string
	Completed, Total int
	PhasePct         int       `json:"phasePct,omitempty"`
	PhaseStartedAt   time.Time `json:"phaseStartedAt,omitzero"`
	StartedAt        time.Time
}

func (r *Runner) Progress() Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.progress.Active {
		return Progress{Phase: "idle"}
	}
	p := r.progress
	// Count frames without taking the progress lock on every stream read.
	// The final "done" events can arrive after all probe frames.
	if p.Phase == "sse" && p.Completed < p.Total && r.expectedFrames > 0 {
		p.PhasePct = min(99, int(r.frames.Load()*100/r.expectedFrames))
	}
	return p
}

func (r *Runner) publish(p Progress, framesPerStream int) {
	r.mu.Lock()
	r.progress = p
	if p.Phase == "sse" {
		r.frames.Store(0)
		r.expectedFrames = int64(p.Total) * int64(max(1, framesPerStream))
	}
	r.mu.Unlock()
}

func (r *Runner) completed() {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := &r.progress
	if p.Total <= 0 {
		return
	}
	p.Completed++
	if p.Phase != "sse" || p.Completed == p.Total {
		p.PhasePct = p.Completed * 100 / p.Total
	}
}

type Runner struct {
	progress       Progress
	frames         atomic.Int64
	expectedFrames int64
	Pool           *pool.Pool
	Stats          *stats.Book
	Config         func() core.Config
	Busy           func() bool
	// Measured receives a value, without blocking the run, after each phase
	// that records measurements.
	Measured chan<- struct{}
	mu       sync.Mutex
	paused   [3]time.Time
	cycle    sync.Mutex
}

// eligible reports whether the current configuration still routes to ep.
func (r *Runner) eligible(ep core.Endpoint) bool {
	return slices.ContainsFunc(r.Config().Endpoints, func(x core.Endpoint) bool { return x.Weight > 0 && x.SameTarget(ep) })
}

func (r *Runner) measured() {
	select {
	case r.Measured <- struct{}{}:
	default:
	}
}

func (r *Runner) Paused(k Kind) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Now().Before(r.paused[k])
}

func (r *Runner) pause(k Kind, v string) {
	n, e := strconv.Atoi(v)
	if e != nil {
		if t, e := http.ParseTime(v); e == nil {
			n = int(time.Until(t).Seconds())
		}
	}
	until := time.Now().Add(time.Duration(min(3600, max(60, n))) * time.Second)
	r.mu.Lock()
	defer r.mu.Unlock()
	if until.After(r.paused[k]) {
		r.paused[k] = until
	}
}

type sample struct {
	elapsed time.Duration
	stall   float64
	ok      bool
}

func (r *Runner) one(ctx context.Context, ep core.Endpoint, c core.Probe, k Kind, payload []byte, fresh bool, ready func() bool) (s sample) {
	if ready != nil {
		defer func() {
			if ready != nil {
				ready()
			}
		}()
	}
	if ctx.Err() != nil || r.Paused(k) || !r.eligible(ep) {
		return
	}
	acquire := r.Pool.Acquire
	if fresh {
		acquire = r.Pool.Fresh
	}
	l, e := acquire(ctx, ep)
	if e != nil {
		if ctx.Err() == nil {
			var de *dial.Error
			if errors.As(e, &de) {
				r.Stats.Observe(ep.ID, stats.Unreachable)
			}
		}
		return
	}
	if !l.Reused {
		r.Stats.Connected(ep.ID, l.Timings)
	}
	var resp *http.Response
	complete := false
	defer func() {
		if l != nil {
			l.Finish(resp, complete)
		}
	}()
	if ready != nil {
		goAhead := ready()
		ready = nil
		if !goAhead {
			return
		}
	}
	// Configuration can change while a dial or the SSE barrier is pending.
	if ctx.Err() != nil || r.Paused(k) || !r.eligible(ep) {
		return
	}
	query := "?mode=upload"
	timeout := 10 * time.Second
	switch k {
	case Upload:
		timeout = time.Duration(c.UploadTimeoutMs) * time.Millisecond
	case Stream:
		timeout = time.Duration(c.SSEFrames*c.SSEIntervalMs)*time.Millisecond + 15*time.Second
		query = fmt.Sprintf("?mode=sse&frames=%d&interval_ms=%d&pad=%d", c.SSEFrames, c.SSEIntervalMs, c.SSEPadBytes)
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "POST", ep.Base.String()+Path+query, bytes.NewReader(payload))
	if e != nil {
		return
	}
	req.Header["User-Agent"] = nil
	start := time.Now()
	resp, e = l.Send(req)
	if errors.Is(e, pool.ErrStale) && !l.Committed() {
		l.Finish(nil, false)
		l, e = r.Pool.Fresh(ctx, ep)
		if e == nil {
			r.Stats.Connected(ep.ID, l.Timings)
			start = time.Now()
			resp, e = l.Send(req)
		}
	}
	if e != nil {
		if parent.Err() == nil {
			if l != nil && k == Upload && ctx.Err() == context.DeadlineExceeded {
				r.Stats.Upload(ep.ID, 8*float64(min(l.Sent(), uint64(len(payload))))/timeout.Seconds())
			} else {
				r.Stats.Observe(ep.ID, stats.Unanswered)
			}
		}
		return
	}
	s.elapsed = time.Since(start)
	switch resp.StatusCode {
	case 429, 503:
		if resp.Header.Values("X-Api-Version") != nil {
			r.pause(k, resp.Header.Get("Retry-After"))
		} else {
			r.Stats.Observe(ep.ID, stats.Unanswered)
		}
		return
	case 404, 405:
		r.Stats.Observe(ep.ID, stats.Missing)
		return
	case 200:
	default:
		if resp.Header.Values("X-Api-Version") == nil {
			r.Stats.Observe(ep.ID, stats.Unanswered)
		}
		return
	}
	if resp.Header.Values("Age") != nil {
		return
	}
	if k == Stream {
		if !strings.EqualFold(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]), "text/event-stream") {
			return
		}
		s.stall, s.ok = readStream(resp.Body, c, func() { r.frames.Add(1) })
		complete = s.ok
		if !s.ok && parent.Err() == nil {
			r.Stats.Observe(ep.ID, stats.Unanswered)
		}
		return
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, 8193))
	if e != nil || len(data) > 8192 {
		return
	}
	complete = true
	var body struct {
		Probe    string
		Received *int `json:"received_bytes"`
	}
	gw, _ := stats.Timing(resp.Header)
	if json.Unmarshal(data, &body) != nil || body.Probe != "upload" || body.Received == nil || *body.Received != len(payload) || gw < 0 || gw > s.elapsed+5*time.Millisecond {
		return
	}
	s.elapsed = max(time.Microsecond, s.elapsed-gw)
	s.ok = true
	return
}

func readStream(reader io.Reader, c core.Probe, onFrame func()) (float64, bool) {
	scan := bufio.NewScanner(io.LimitReader(reader, 2<<20))
	var start, last time.Time
	var stalled time.Duration
	var seq, prev int
	var event string
	done := false
	interval := time.Duration(c.SSEIntervalMs) * time.Millisecond
	for scan.Scan() {
		line := scan.Text()
		if name, ok := strings.CutPrefix(line, "event:"); ok {
			event = strings.TrimSpace(name)
			continue
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		var v struct {
			Seq *int
			T   *int `json:"t_ms"`
		}
		if done || json.Unmarshal([]byte(data), &v) != nil || v.Seq == nil || v.T == nil || *v.Seq != seq || *v.T < prev || *v.T > 120000 {
			return 0, false
		}
		now := time.Now()
		if seq == 0 {
			start = now
		} else {
			stalled += max(0, now.Sub(last)-3*interval)
		}
		last = now
		prev = *v.T
		if event == "done" && seq == c.SSEFrames {
			done = true
		} else if event == "probe" && seq < c.SSEFrames {
			seq++
			if onFrame != nil {
				onFrame()
			}
		} else {
			return 0, false
		}
		event = ""
	}
	return min(1, stalled.Seconds()/max(.001, last.Sub(start).Seconds())), done && scan.Err() == nil
}

func (r *Runner) ping(ctx context.Context, ep core.Endpoint, c core.Probe) bool {
	best := time.Duration(0)
	for i := range c.PingCount {
		s := r.one(ctx, ep, c, Ping, nil, i == 0, nil)
		if !s.ok {
			break
		}
		if best == 0 || s.elapsed < best {
			best = s.elapsed
		}
	}
	if best > 0 {
		r.Stats.Ping(ep.ID, best)
	} else if ctx.Err() == nil && !r.Paused(Ping) && r.eligible(ep) {
		r.Stats.Observe(ep.ID, stats.Inconclusive)
	}
	return best > 0
}

func (r *Runner) Run(ctx context.Context, scope Scope, ids []core.EndpointID, top func(int) []core.EndpointID) {
	r.cycle.Lock()
	defer r.cycle.Unlock()
	c := r.Config()
	health := r.Stats.Snapshots()
	var list []core.Endpoint
	for _, ep := range c.Endpoints {
		if ep.Weight <= 0 || len(ids) > 0 && !slices.Contains(ids, ep.ID) {
			continue
		}
		state := health.Get(ep.ID).Health
		if state == stats.Open || scope == Recovery && state != stats.HalfOpen {
			continue
		}
		list = append(list, ep)
	}
	if scope == Recovery {
		c.Probe.PingCount = 1
	}
	started := time.Now()
	publish := func(phase string, n int) {
		r.publish(Progress{Active: true, Phase: phase, Scope: scope.String(), StartedAt: started, PhaseStartedAt: time.Now(), Total: n}, c.Probe.SSEFrames)
	}
	if scope != Recovery {
		publish("ping", len(list))
		defer r.publish(Progress{}, 0)
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	measured := make([]bool, len(list))
	for i, ep := range list {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			measured[i] = r.ping(ctx, ep, c.Probe)
			if scope != Recovery {
				r.completed()
			}
		})
	}
	wg.Wait()
	r.measured()
	if scope == Recovery || ctx.Err() != nil {
		return
	}
	if scope == Periodic || scope == Degraded {
		ids = top(c.Probe.PeriodicTopN)
	}
	s := r.Stats.Snapshots()
	selected := make([]core.Endpoint, 0, len(list))
	for i, ep := range list {
		if (measured[i] || r.Paused(Ping) && s.Get(ep.ID).BaseRTT > 0) && (len(ids) == 0 || slices.Contains(ids, ep.ID)) {
			selected = append(selected, ep)
		}
	}
	if len(selected) == 0 {
		return
	}
	sort.SliceStable(selected, func(i, j int) bool { return s.Get(selected[i].ID).RTT < s.Get(selected[j].ID).RTT })
	publish("upload", len(selected))
	phase, stop := context.WithTimeout(ctx, 90*time.Second)
	data := uploadPayload(c.Probe.UploadBytes)
	for _, ep := range selected {
		if phase.Err() != nil || r.Paused(Upload) {
			break
		}
		if r.Busy != nil {
			until := time.Now().Add(time.Minute)
			for r.Busy() {
				if !time.Now().Before(until) {
					stop()
					return
				}
				select {
				case <-time.After(time.Second):
				case <-phase.Done():
					stop()
					return
				}
			}
		}
		m := r.one(phase, ep, c.Probe, Upload, data, false, nil)
		r.completed()
		if m.ok {
			d := max(time.Millisecond, m.elapsed-s.Get(ep.ID).RTT)
			r.Stats.Upload(ep.ID, float64(len(data))*8/d.Seconds())
		}
	}
	stop()
	if ctx.Err() != nil {
		return
	}
	r.measured()
	publish("sse", len(selected))
	// Warm all leases first, so DNS and TLS latency cannot skew the barrier.
	var pending sync.WaitGroup
	start := make(chan struct{})
	pending.Add(len(selected))
	for _, ep := range selected {
		wg.Go(func() {
			defer r.completed()
			m := r.one(ctx, ep, c.Probe, Stream, nil, false, func() bool { pending.Done(); <-start; return ctx.Err() == nil })
			if m.ok {
				r.Stats.Stream(ep.ID, m.stall)
			}
		})
	}
	pending.Wait()
	close(start)
	wg.Wait()
	r.measured()
}
