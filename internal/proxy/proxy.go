// Package proxy forwards one exchange to at most one committed connection.
package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/pool"
	"github.com/DogeNet-LLC/omgvela/internal/route"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
)

// Traffic counts the requests of every Handler that shares it.
type Traffic struct {
	Active, Uploads atomic.Int64
	Draining        atomic.Bool
	Tunnels         TunnelRegistry
}

type Handler struct {
	Observe func(Trace)
	Pool    *pool.Pool
	Router  *route.Router
	Stats   *stats.Book
	Traffic *Traffic
}

var relayBufPool = sync.Pool{New: func() any { b := make([]byte, 64<<10); return &b }}

func local(w http.ResponseWriter, status int, code, msg string) {
	if tr, ok := w.(*tracking); ok {
		tr.q.ErrorCode = code
	}
	w.Header().Set("X-Omgvela-Error", code)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": "vela_error", "code": code, "message": "OhMyGPT Vela: " + msg}})
}

func clean(h http.Header) {
	for _, line := range h.Values("Connection") {
		for _, name := range strings.Split(line, ",") {
			h.Del(strings.TrimSpace(name))
		}
	}
	for _, k := range []string{"Connection", "Keep-Alive", "Proxy-Connection", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"} {
		h.Del(k)
	}
}

func hasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, s := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(s), token) {
				return true
			}
		}
	}
	return false
}

func upgrade(r *http.Request) string {
	if hasToken(r.Header, "Connection", "upgrade") {
		return r.Header.Get("Upgrade")
	}
	return ""
}

type body struct {
	io.ReadCloser
	in           *http.Request
	out          http.Header
	slow, failed atomic.Bool
}

func (b *body) Read(p []byte) (int, error) {
	var start time.Time
	checkSlow := !b.slow.Load()
	if checkSlow {
		start = time.Now()
	}
	n, e := b.ReadCloser.Read(p)
	if checkSlow && time.Since(start) > 50*time.Millisecond {
		b.slow.Store(true)
	}
	if e == io.EOF {
		for k, v := range b.in.Trailer {
			b.out[k] = v
		}
	} else if e != nil {
		b.failed.Store(true)
	}
	return n, e
}

func outgoing(r *http.Request, ep core.Endpoint, up string) (*http.Request, *body) {
	out := r.Clone(r.Context())
	out.Close = false
	out.GetBody = nil
	out.RequestURI = ""
	out.Host = ep.Base.Host
	// Opaque carries the exact origin-form target, including query delimiters.
	target := ep.Base.EscapedPath() + r.RequestURI
	out.URL = &url.URL{Scheme: "https", Host: out.Host, Opaque: target}
	clean(out.Header)
	out.Header.Del("Expect")
	if _, ok := out.Header["User-Agent"]; !ok {
		out.Header["User-Agent"] = nil
	}
	if up != "" {
		out.Header.Set("Connection", "Upgrade")
		out.Header.Set("Upgrade", up)
	}
	if out.Trailer == nil && len(r.TransferEncoding) > 0 {
		out.Trailer = make(http.Header)
	}
	b := &body{ReadCloser: r.Body, in: r, out: out.Trailer}
	if r.Body != nil && r.Body != http.NoBody {
		out.Body = b
	} else {
		out.Body = nil
	}
	return out, b
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var tr *tracking
	if h.Observe != nil {
		tr = &tracking{ResponseWriter: w, notify: h.Observe, q: Trace{ID: sequence.Add(1), Start: time.Now(), Method: r.Method, Path: r.URL.EscapedPath()}}
		tr.notify(tr.q)
		defer tr.end()
		w = tr
	}
	if h.Traffic.Draining.Load() {
		w.Header().Set("Retry-After", "1")
		local(w, 503, "vela_draining", "Restart in progress.")
		return
	}
	if r.Method == "CONNECT" || !strings.HasPrefix(r.RequestURI, "/") || r.URL.IsAbs() {
		local(w, 400, "vela_not_a_forward_proxy", "Expected an origin-form request.")
		return
	}
	h.Traffic.Active.Add(1)
	defer h.Traffic.Active.Add(-1)
	t := h.Router.Load()
	bucket := route.Size(r.ContentLength)
	if tr != nil {
		tr.q.Bucket = string("SML"[bucket])
	}
	plan := t.Plans[bucket]
	if len(plan) == 0 {
		local(w, 502, "vela_no_endpoint", "No eligible endpoint configured.")
		return
	}
	// Handle Continue on the handler goroutine. Otherwise the transport
	// writer can trigger an automatic 100 concurrently with an upstream 103.
	if r.ContentLength != 0 && hasToken(r.Header, "Expect", "100-continue") {
		w.WriteHeader(http.StatusContinue)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	up := upgrade(r)
	var details []string
	for index, ep := range plan[:min(len(plan), 4)] {
		if ctx.Err() != nil {
			break
		}
		if tr != nil {
			tr.q.Endpoint = string(ep.ID)
			tr.q.RouteReason = "primary"
			if index > 0 {
				tr.q.RouteReason = "fallback"
			}
		}
		if up != "" {
			c, timing, e := h.Pool.Dialer.Dial(ctx, ep)
			if e != nil {
				details = append(details, h.failure(r, ep, e))
				continue
			}
			cancel()
			if tr != nil {
				tr.q.Connect = time.Since(tr.q.Start).Milliseconds()
			}
			h.Stats.Connected(ep.ID, timing)
			h.handshake(w, r, c, ep, up, t.Routing)
			return
		}
		for attempt := range 2 {
			var lease *pool.Lease
			var e error
			if attempt == 0 {
				lease, e = h.Pool.Acquire(ctx, ep)
			} else {
				lease, e = h.Pool.Fresh(ctx, ep)
			}
			if e != nil {
				details = append(details, h.failure(r, ep, e))
				break
			}
			if tr != nil {
				tr.q.Connect = time.Since(tr.q.Start).Milliseconds()
				tr.q.Reused = lease.Reused
				if attempt > 0 {
					tr.q.RouteReason = "retry"
				}
			}
			if !lease.Reused {
				h.Stats.Connected(ep.ID, lease.Timings)
			}
			if h.exchange(w, r, lease, ep, t.Routing) {
				return
			}
		}
	}
	if r.Context().Err() == nil {
		local(w, 502, "vela_no_endpoint_reachable", "Unable to connect. "+strings.Join(details, ", "))
	} else {
		abort(w, "client_closed")
	}
}

func (h *Handler) failure(r *http.Request, ep core.Endpoint, e error) string {
	var de *dial.Error
	if !errors.As(e, &de) {
		return string(ep.ID) + " unavailable"
	}
	if r.Context().Err() == nil {
		h.Stats.Observe(ep.ID, stats.Unreachable)
	}
	return string(ep.ID) + " " + de.Error()
}

func informational(w http.ResponseWriter, status int, headers textproto.MIMEHeader) error {
	if status == 100 {
		return nil
	}
	hdr := http.Header(headers).Clone()
	clean(hdr)
	for k, v := range hdr {
		w.Header()[k] = v
	}
	w.WriteHeader(status)
	clear(w.Header())
	return nil
}

// false is possible only when a stale connection was detected before Commit.
func (h *Handler) exchange(w http.ResponseWriter, r *http.Request, l *pool.Lease, ep core.Endpoint, cfg core.Routing) bool {
	out, b := outgoing(r, ep, "")
	var written atomic.Pointer[time.Time]
	var uploading atomic.Bool
	if r.ContentLength >= 256<<10 || r.ContentLength < 0 {
		h.Traffic.Uploads.Add(1)
		uploading.Store(true)
	}
	endUpload := func() {
		if uploading.Swap(false) {
			h.Traffic.Uploads.Add(-1)
		}
	}
	defer endUpload()
	// RoundTrip may return a write error while the reader is still
	// delivering an interim head. Never let that callback outlive the writer.
	var interim sync.Mutex
	finished := false
	trace := &httptrace.ClientTrace{WroteRequest: func(i httptrace.WroteRequestInfo) {
		endUpload()
		if i.Err == nil {
			now := time.Now()
			written.Store(&now)
		}
	}, Got1xxResponse: func(code int, h textproto.MIMEHeader) error {
		interim.Lock()
		defer interim.Unlock()
		if finished {
			return nil
		}
		return informational(w, code, h)
	}}
	out = out.WithContext(httptrace.WithClientTrace(r.Context(), trace))
	ctrl := http.NewResponseController(w)
	if out.Body != nil {
		ctrl.EnableFullDuplex()
	}
	sample := stats.ExchangeSample{Start: time.Now(), GW: -1, Bytes: r.ContentLength}
	resp, err := l.Send(out)
	interim.Lock()
	finished = true
	interim.Unlock()
	eof := false
	defer func() { l.Finish(resp, eof) }()
	if errors.Is(err, pool.ErrStale) && !l.Committed() {
		return false
	}
	if err != nil {
		// Snapshot client failure before SetReadDeadline can abort b.Read.
		clientFailed := r.Context().Err() != nil || b.failed.Load()
		// A peer can disappear before the local client has finished
		// producing a body. Unblock the transport writer before returning.
		if out.Body != nil && written.Load() == nil {
			w.Header().Set("Connection", "close")
			ctrl.SetReadDeadline(time.Now())
		}
		if clientFailed {
			abort(w, "client_closed")
		}
		if !l.Reused || l.IdleAge < time.Second {
			sample.Failed = true
			h.Stats.Exchange(ep.ID, sample)
		}
		lost(w)
		return true
	}
	sample.Head = time.Now()
	if t := written.Load(); t != nil {
		sample.Written = *t
		if tr, ok := w.(*tracking); ok {
			tr.q.Upload = t.Sub(sample.Start).Milliseconds()
		}
	} else if out.Body != nil {
		// A final response can arrive before the upload has completed. Stop the
		// client read now: writing the header waits on the body lock that the
		// transport's writer holds while it reads the client.
		w.Header().Set("Connection", "close")
		ctrl.SetReadDeadline(time.Now())
		resp.Close = true
	}
	sample.SkipTiming = b.slow.Load() || r.Header.Get("Expect") != "" || r.Method == "GET" || r.Method == "HEAD" || resp.Header.Values("Age") != nil
	if resp.StatusCode == 101 {
		lost(w)
		return true
	}
	eof = h.relay(w, r, ep, resp, cfg, l.Abort, sample)
	return true
}

func lost(w http.ResponseWriter) {
	local(w, 502, "vela_upstream_lost", "The upstream connection was lost. The request was not repeated to avoid charging it twice.")
}

func (h *Handler) relay(w http.ResponseWriter, r *http.Request, ep core.Endpoint, resp *http.Response, cfg core.Routing, interrupt func(), s stats.ExchangeSample) bool {
	s.GW, s.HB = stats.Timing(resp.Header)
	if s.GW >= 0 {
		if tr, ok := w.(*tracking); ok {
			tr.q.Gateway = s.GW.Milliseconds()
		}
	}
	if !strings.EqualFold(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]), "text/event-stream") {
		s.HB = 0
	}
	s.Failed = stats.Edge(resp)
	clean(resp.Header)
	for k, v := range resp.Header {
		w.Header()[k] = v
	}
	for _, k := range []string{"Content-Type", "Date"} {
		if resp.Header.Values(k) == nil {
			w.Header()[k] = nil
		}
	}
	var announced map[string]bool
	if len(resp.Trailer) > 0 {
		announced = make(map[string]bool, len(resp.Trailer))
		for k := range resp.Trailer {
			w.Header().Add("Trailer", k)
			announced[k] = true
		}
	}
	ctrl := http.NewResponseController(w)
	deadlineSetAt := time.Now()
	ctrl.SetWriteDeadline(deadlineSetAt.Add(30 * time.Second))
	defer ctrl.SetWriteDeadline(time.Time{})
	w.WriteHeader(resp.StatusCode)
	if ctrl.Flush() != nil {
		abort(w, "client_closed")
	}
	bp := relayBufPool.Get().(*[]byte)
	defer relayBufPool.Put(bp)
	buf := *bp
	stallLimit := s.HB * time.Duration(cfg.StallMultiplier)
	var timer *time.Timer
	if s.HB > 0 && cfg.StallAbort {
		timer = time.AfterFunc(stallLimit, interrupt)
		defer timer.Stop()
	}
	for iter := 0; ; iter++ {
		if timer != nil && iter > 0 {
			timer.Reset(stallLimit)
		}
		var start time.Time
		if s.HB > 0 {
			start = time.Now()
		}
		n, err := resp.Body.Read(buf)
		if timer != nil && !timer.Stop() {
			s.Stalled = true
		}
		if s.HB > 0 && time.Since(start) >= stallLimit {
			s.Stalled = true
		}
		if n > 0 {
			if now := time.Now(); now.Sub(deadlineSetAt) >= 5*time.Second {
				deadlineSetAt = now
				ctrl.SetWriteDeadline(now.Add(30 * time.Second))
			}
			if _, e := w.Write(buf[:n]); e != nil || ctrl.Flush() != nil {
				abort(w, "client_closed")
			}
		}
		if err == io.EOF && !(cfg.StallAbort && s.Stalled) {
			break
		}
		if err != nil || cfg.StallAbort && s.Stalled {
			if r.Context().Err() == nil {
				s.Failed = true
				h.Stats.Exchange(ep.ID, s)
			}
			code := "upstream_reset"
			if s.Stalled {
				code = "stalled"
			} else if r.Context().Err() != nil {
				code = "client_closed"
			}
			abort(w, code)
		}
	}
	for k, v := range resp.Trailer {
		if !announced[k] {
			k = http.TrailerPrefix + k
		}
		w.Header()[k] = v
	}
	h.Stats.Exchange(ep.ID, s)
	return true
}

func abort(w http.ResponseWriter, code string) {
	if tr, ok := w.(*tracking); ok {
		tr.q.ErrorCode = code
	}
	panic(http.ErrAbortHandler)
}

type Trace struct {
	Connect, Upload, Gateway       int64
	Bucket, ErrorCode, RouteReason string
	Reused                         bool
	ID                             uint64
	Start                          time.Time
	Method, Path, Endpoint         string
	Status                         int
	Head, Bytes, Duration          int64
	Stream, Done                   bool
}

var sequence atomic.Uint64

type tracking struct {
	http.ResponseWriter
	q      Trace
	notify func(Trace)
}

func (t *tracking) Unwrap() http.ResponseWriter { return t.ResponseWriter }
func (t *tracking) head(code int) {
	t.q.Status = code
	t.q.Head = time.Since(t.q.Start).Milliseconds()
	t.q.Stream = code == 101 || strings.HasPrefix(t.Header().Get("Content-Type"), "text/event-stream")
	t.notify(t.q)
}

func (t *tracking) WriteHeader(code int) {
	if code >= 200 {
		t.head(code)
	}
	t.ResponseWriter.WriteHeader(code)
}

func (t *tracking) Write(b []byte) (int, error) {
	n, e := t.ResponseWriter.Write(b)
	t.q.Bytes += int64(n)
	return n, e
}

func (t *tracking) end() {
	t.q.Done = true
	t.q.Duration = time.Since(t.q.Start).Milliseconds()
	t.notify(t.q)
}
