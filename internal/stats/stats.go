package stats

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
)

// Timing returns a negative gateway duration when no usable metric exists.
func Timing(h http.Header) (gw, hb time.Duration) {
	gw = -1
	for _, line := range h.Values("Server-Timing") {
		for _, part := range strings.Split(line, ",") {
			fields := strings.Split(part, ";")
			name := strings.TrimSpace(fields[0])
			for _, p := range fields[1:] {
				k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
				if k != "dur" {
					continue
				}
				n, e := strconv.ParseFloat(strings.Trim(v, "\" "), 64)
				if e != nil {
					continue
				}
				if name == "gw" && n >= 0 && n <= 3600000 {
					gw = time.Duration(n * 1e6)
				}
				if name == "hb" && n >= 1000 && n <= 120000 {
					hb = time.Duration(n * 1e6)
				}
			}
		}
	}
	return
}

func Edge(r *http.Response) bool {
	return r.StatusCode >= 500 && r.Header.Values("X-Api-Version") == nil
}

type Health uint8

const (
	Closed Health = iota
	Open
	HalfOpen
)

func (h Health) String() string { return [...]string{"closed", "open", "half-open"}[h] }

// Outcome is what one exchange with an endpoint showed about its health.
type Outcome uint8

const (
	Served       Outcome = iota // traffic got a response
	Lost                        // traffic failed after it was sent
	Unreachable                 // no connection could be established
	Answered                    // a probe got a valid answer
	Unanswered                  // a probe failed
	Missing                     // the endpoint does not serve the probe path
	Inconclusive                // a probe ran without a measurement
)

const HistoryLen = 16

type Snapshot struct {
	History                                 [HistoryLen]time.Duration
	HistoryN                                int
	LastProbe                               time.Time
	TCP, RTT, BaseRTT                       time.Duration
	Uplink, BaseUplink, Stall, FailureShare float64
	LastSuccess, RetryAt                    time.Time
	Health                                  Health
	Unmeasured                              bool
}

type winBucket struct {
	at            time.Time
	total, failed int
}

type windowRing struct {
	buf           []winBucket
	head, count   int
	total, failed int
}

func (w *windowRing) reset() {
	w.head, w.count, w.total, w.failed = 0, 0, 0, 0
}

func (w *windowRing) prune(cutoff time.Time) {
	for w.count > 0 && w.buf[w.head].at.Before(cutoff) {
		b := w.buf[w.head]
		w.total -= b.total
		w.failed -= b.failed
		w.head++
		if w.head == len(w.buf) {
			w.head = 0
		}
		w.count--
	}
}

func (w *windowRing) add(now time.Time, failed bool) {
	w.total++
	if failed {
		w.failed++
	}
	if w.count > 0 {
		tail := (w.head + w.count - 1) % len(w.buf)
		if d := now.Sub(w.buf[tail].at); d >= 0 && d < 100*time.Millisecond {
			w.buf[tail].total++
			if failed {
				w.buf[tail].failed++
			}
			return
		}
	}
	if w.count == len(w.buf) {
		nextCap := max(16, len(w.buf)*2)
		next := make([]winBucket, nextCap)
		if w.count > 0 {
			n := copy(next, w.buf[w.head:])
			copy(next[n:], w.buf[:w.head])
		}
		w.buf = next
		w.head = 0
	}
	idx := (w.head + w.count) % len(w.buf)
	f := 0
	if failed {
		f = 1
	}
	w.buf[idx] = winBucket{at: now, total: 1, failed: f}
	w.count++
}

func (r *record) sample(now time.Time) {
	if r.RTT <= 0 {
		return
	}
	if r.HistoryN == 0 || now.Sub(r.histAt) >= 5*time.Second {
		if r.HistoryN == HistoryLen {
			copy(r.History[:], r.History[1:])
		} else {
			r.HistoryN++
		}
		r.histAt = now
	}
	r.History[r.HistoryN-1] = r.RTT
}

type record struct {
	histAt time.Time
	local  [2]string
	Snapshot
	window                windowRing
	connects, opens       int
	healthy, upload, last time.Time
	hasStall              bool
}

// Signal names a change that watch acts on.
type Signal uint8

const (
	Opened Signal = iota
	Recovered
	Network
	Stalled
	SlowUplink
)

type Event struct {
	ID     core.EndpointID
	Signal Signal
}

type Book struct {
	mu   sync.Mutex
	rows map[core.EndpointID]*record
	cfg  core.Routing
	wake time.Time

	Events chan Event
}

func New(c core.Routing) *Book {
	return &Book{rows: map[core.EndpointID]*record{}, cfg: c, Events: make(chan Event, 128)}
}

func (b *Book) Configure(c core.Routing) { b.mu.Lock(); b.cfg = c; b.mu.Unlock() }
func (b *Book) row(id core.EndpointID) *record {
	r := b.rows[id]
	if r == nil {
		r = &record{}
		b.rows[id] = r
	}
	r.last = time.Now()
	return r
}

func (b *Book) emit(id core.EndpointID, s Signal) {
	select {
	case b.Events <- Event{id, s}:
	default:
	}
}

func (b *Book) Wake() { b.mu.Lock(); defer b.mu.Unlock(); b.wake = time.Now(); b.emit("", Network) }
func (b *Book) prune(r *record, now time.Time) {
	r.window.prune(now.Add(-time.Duration(b.cfg.FailureWindowSeconds) * time.Second))
}

// Snapshots owns a contiguous copy of the book. A map of Snapshot values
// would allocate an indirect object per entry (values exceed 128 bytes).
type Snapshots map[core.EndpointID]*Snapshot

// Get supplies the initial, closed state for unmeasured endpoints.
func (ss Snapshots) Get(id core.EndpointID) Snapshot {
	if row := ss[id]; row != nil {
		return *row
	}
	return Snapshot{}
}

// Advance drops rows idle for a day, forgets uplink measurements older than
// 12 hours and lets open breakers past their retry time accept a trial.
func (b *Book) Advance(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, r := range b.rows {
		if now.Sub(r.last) > 24*time.Hour {
			delete(b.rows, id)
			continue
		}
		if now.Sub(r.upload) > 12*time.Hour {
			r.Uplink = 0
		}
		if r.Health == Open && !now.Before(r.RetryAt) {
			r.Health = HalfOpen
		}
	}
}

func (b *Book) Snapshots() Snapshots {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	out := make(Snapshots, len(b.rows))
	rows := make([]Snapshot, 0, len(b.rows))
	for id, r := range b.rows {
		b.prune(r, now)
		r.FailureShare = float64(r.window.failed) / float64(max(1, r.window.total))
		rows = append(rows, r.Snapshot)
		out[id] = &rows[len(rows)-1]
	}
	return out
}

func (b *Book) Observe(id core.EndpointID, o Outcome) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.observe(id, b.row(id), o)
}

func (b *Book) observe(id core.EndpointID, r *record, o Outcome) {
	if o == Missing {
		r.Unmeasured = true
	}
	// Only probes and connection attempts judge a half-open endpoint, and a
	// probe without a measurement fails the trial.
	trial := r.Health == HalfOpen
	if r.Health == Open || trial && (o == Served || o == Lost) || !trial && o == Inconclusive {
		return
	}
	failed := o == Lost || o == Unreachable || o == Unanswered || trial && (o == Missing || o == Inconclusive)
	now := time.Now()
	if failed && now.Sub(b.wake) < 5*time.Second {
		return
	}
	if !failed && r.Health == HalfOpen {
		r.Health = Closed
		r.window.reset()
		r.healthy = now
		b.emit(id, Recovered)
	}
	if o == Unreachable {
		r.connects++
	} else {
		r.connects = 0
	}
	b.prune(r, now)
	r.window.add(now, failed)
	if !failed {
		r.LastSuccess = now
		if !r.healthy.IsZero() && now.Sub(r.healthy) >= 10*time.Minute {
			r.opens = 0
		}
		return
	}
	r.healthy = time.Time{}
	n := r.window.failed
	if r.Health == HalfOpen || r.connects >= b.cfg.EjectConnectFailures || n >= b.cfg.EjectStreamFailures && 2*n >= r.window.total {
		r.Health = Open
		r.RetryAt = now.Add(time.Second * time.Duration(min(b.cfg.BreakerMaxSeconds, b.cfg.BreakerBaseSeconds<<min(r.opens, 16))))
		r.opens++
		b.emit(id, Opened)
	}
}

func avg(old, v, a float64) float64 {
	if old == 0 {
		return v
	}
	return old*(1-a) + a*v
}

func (b *Book) Connected(id core.EndpointID, t dial.Timings) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.row(id)
	r.connects = 0
	r.TCP = t.TCP
	if t.Local != "" {
		// Alternating IPv4 and IPv6 endpoints is not a network change.
		family := 0
		if strings.Contains(t.Local, ":") {
			family = 1
		}
		if r.local[family] != "" && r.local[family] != t.Local {
			b.emit(id, Network)
		}
		r.local[family] = t.Local
	}
	if t.TCP > 0 && !(t.TCP < 2*time.Millisecond && r.RTT > 10*t.TCP) {
		r.RTT = time.Duration(avg(float64(r.RTT), float64(t.TCP), .15))
		r.sample(time.Now())
	}
}

func (b *Book) Ping(id core.EndpointID, d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.row(id)
	r.LastProbe = time.Now()
	r.Unmeasured = false
	if r.BaseRTT == 0 && r.TCP < 2*time.Millisecond && d > 10*r.TCP {
		r.RTT = 0
	}
	r.BaseRTT = d
	r.RTT = time.Duration(avg(float64(r.RTT), float64(d), .3))
	r.sample(time.Now())
	b.observe(id, r, Answered)
}

func (b *Book) Upload(id core.EndpointID, bps float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.row(id)
	r.upload = time.Now()
	r.BaseUplink = bps
	r.Uplink = avg(r.Uplink, bps, .3)
}

func (r *record) stall(f float64) {
	if !r.hasStall {
		r.Stall = f
		r.hasStall = true
	} else {
		r.Stall = .8*r.Stall + .2*f
	}
}

func (b *Book) Stream(id core.EndpointID, stall float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.row(id).stall(stall)
}

type ExchangeSample struct {
	Start, Written, Head        time.Time
	GW, HB                      time.Duration
	Bytes                       int64
	Failed, Stalled, SkipTiming bool
}

func (b *Book) Exchange(id core.EndpointID, s ExchangeSample) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.row(id)
	if s.Start.Before(b.wake) {
		return
	}
	o := Served
	if s.Failed || s.Stalled {
		o = Lost
	}
	b.observe(id, r, o)
	if s.HB > 0 {
		f := 0.
		if s.Stalled {
			f = min(1, float64(s.HB*time.Duration(b.cfg.StallMultiplier))/float64(max(1, time.Since(s.Head))))
			b.emit(id, Stalled)
		}
		r.stall(f)
	}
	if s.Failed || s.SkipTiming || s.GW < 0 || s.Bytes < 0 || s.Written.IsZero() || s.Written.After(s.Head) {
		return
	}
	if s.Bytes <= 16<<10 {
		d := s.Head.Sub(s.Written) - s.GW
		if d >= -5*time.Millisecond && d <= 30*time.Second {
			r.RTT = time.Duration(avg(float64(r.RTT), float64(max(time.Microsecond, d)), .3))
			r.sample(time.Now())
		}
	}
	if s.Bytes >= 256<<10 && r.RTT > 0 {
		d := s.Head.Sub(s.Start) - s.GW - r.RTT
		if d >= 50*time.Millisecond {
			v := float64(s.Bytes) * 8 / d.Seconds()
			if v < r.BaseUplink/2 {
				b.emit(id, SlowUplink)
			}
			r.upload = time.Now()
			r.Uplink = avg(r.Uplink, v, .3)
		}
	}
}
