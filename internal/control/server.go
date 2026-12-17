package control

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/ipc"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
)

// Server answers the local API. It owns the event log, the request ledger,
// the restart and the counters in Status; the Hooks supply the rest.
type Server struct {
	Hello    Hello
	Hooks    Hooks
	Redactor scrub.Redactor

	events    events
	ledger    ledger
	restarter restarter
	doctor    doctorCache
	http      *http.Server
}

// Publish adds e to the activity log, redacting its text.
func (s *Server) Publish(e Event) {
	e.Kind, e.Message = s.Redactor.Redact(e.Kind), s.Redactor.Redact(e.Message)
	if e.Params != nil {
		params := make(map[string]string, len(e.Params))
		for k, v := range e.Params {
			params[k] = s.Redactor.Redact(v)
		}
		e.Params = params
	}
	s.events.publish(e)
}

func isTraceCode(s string) bool {
	if len(s) == 0 || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if (s[i] < 'a' || s[i] > 'z') && s[i] != '_' {
			return false
		}
	}
	return true
}

func (s *Server) Record(q Request) {
	if q.Bucket != "S" && q.Bucket != "M" && q.Bucket != "L" {
		q.Bucket = ""
	}
	if !isTraceCode(q.ErrorCode) {
		q.ErrorCode = ""
	}
	if !isTraceCode(q.RouteReason) {
		q.RouteReason = ""
	}
	q.Method = s.Redactor.Redact(q.Method)
	path, _, _ := strings.Cut(q.Path, "?")
	path = s.Redactor.Redact(path)
	q.Path = path[:min(len(path), 120)]
	q.Endpoint = s.Redactor.Redact(q.Endpoint)
	kind := s.ledger.record(q)
	var b strings.Builder
	b.Grow(len(q.Method) + len(q.Path) + len(q.Endpoint) + 8)
	b.WriteString(q.Method)
	b.WriteByte(' ')
	b.WriteString(q.Path)
	b.WriteByte(' ')
	b.WriteString(q.Endpoint)
	b.WriteByte(' ')
	var num [20]byte
	b.Write(strconv.AppendInt(num[:0], int64(q.Status), 10))
	s.events.publish(Event{Kind: kind, Message: s.Redactor.Redact(b.String())})
}

func (s *Server) status() (Status, []Endpoint) {
	snap, endpoints := s.Hooks.Snapshot()
	st := Status{Snapshot: snap, Restart: s.restarter.state()}
	st.Total, st.Failed = s.ledger.counts()
	return st, endpoints
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	decode := func(dst any) bool {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		d.DisallowUnknownFields()
		if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
			w.WriteHeader(400)
			return false
		}
		return true
	}
	var result any = struct{}{}
	code := 200
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/doctor":
		if s.Hooks.Doctor == nil {
			w.WriteHeader(404)
			return
		}
		result = s.doctor.get(s.Hooks.Doctor)
	case "GET /v1/hello":
		result = s.Hello
	case "GET /v1/status":
		result, _ = s.status()
	case "GET /v1/endpoints":
		_, result = s.status()
	case "GET /v1/requests":
		result = s.ledger.requests()
	case "GET /v1/events":
		s.events.stream(w, r)
		return
	case "PATCH /v1/settings":
		var p Patch
		if !decode(&p) {
			return
		}
		if err := s.Hooks.Apply(p); err != nil {
			code = refusal(err)
		} else {
			s.Publish(Event{Kind: "settings", Code: "settings.updated", Message: "updated"})
			result, _ = s.status()
		}
	case "PUT /v1/key", "DELETE /v1/key":
		var k struct {
			APIKey string `json:"apiKey"`
		}
		if r.Method == "PUT" {
			if !decode(&k) {
				return
			}
			if k.APIKey == "" || strings.ContainsAny(k.APIKey, "\r\n") {
				w.WriteHeader(400)
				return
			}
		}
		if err := s.Hooks.Key(k.APIKey); err != nil {
			code = refusal(err)
		} else {
			a, _ := s.Hooks.Snapshot()
			result = a.Key
			s.Publish(Event{Kind: "key", Code: "key.updated", Message: "updated"})
		}
	case "POST /v1/probe":
		var q Probe
		if !decode(&q) {
			return
		}
		if q.Scope != ProbeAll && q.Scope != ProbeTop && (q.Scope != ProbeEndpoint || q.ID == "") {
			code = 400
		} else if !s.Hooks.Probe(q) {
			code = 429
		} else {
			code = 202
			s.Publish(Event{Kind: "probe", Code: "probe.scheduled", Message: "scheduled"})
		}
	case "POST /v1/diagnostics":
		b, e := s.bundle()
		if e != nil {
			w.WriteHeader(422)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Write(b)
		return
	case "POST /v1/restart":
		opt := DefaultRestart
		if r.ContentLength != 0 && !decode(&opt) {
			return
		}
		if !opt.Valid() {
			w.WriteHeader(400)
			return
		}
		code = 409
		if s.restarter.start(opt, s.Hooks.Lifecycle) {
			code = 202
		}
	case "GET /v1/restart":
		result = s.restarter.state()
	case "DELETE /v1/restart":
		if !s.restarter.abort() {
			code = 409
		}
	case "POST /v1/shutdown":
		opt := struct {
			Grace int `json:"graceSeconds"`
		}{10}
		if r.ContentLength != 0 && !decode(&opt) {
			return
		}
		if opt.Grace < 0 || opt.Grace > 3600 {
			w.WriteHeader(400)
			return
		}
		code = 202
		time.AfterFunc(50*time.Millisecond, func() { s.Hooks.Exit(0, time.Duration(opt.Grace)*time.Second) })
	default:
		w.WriteHeader(404)
		return
	}
	data, err := s.safeJSON(result)
	if err != nil {
		w.WriteHeader(500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	w.Write(data)
}

// refusal is the status for a change a hook refused: its HTTPError, or 409.
func refusal(err error) int {
	var status HTTPError
	if errors.As(err, &status) {
		return int(status)
	}
	return int(ErrRefused)
}

func (s *Server) Listen(p paths.Paths) (*ipc.Listener, error) {
	s.http = &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32768, ErrorLog: log.New(io.Discard, "", 0)}
	return ipc.Listen(p)
}

func (s *Server) Serve(l *ipc.Listener) error {
	return s.http.Serve(l)
}

func (s *Server) Close() error {
	s.restarter.stop()
	return s.http.Close()
}
