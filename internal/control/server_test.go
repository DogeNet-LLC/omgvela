package control

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
)

func TestLocalAPI(t *testing.T) {
	root := filepath.Join(t.TempDir(), "d")
	p := paths.Paths{Data: root, Run: filepath.Join(root, "r")}
	var idle, dirty atomic.Bool
	exit := make(chan int, 2)
	reg := new(scrub.Registry)
	reg.Add("private.example.test")
	s := &Server{Hello: Hello{Protocol: 1, MinProtocol: 1, Version: "1.2.0", DataDir: "/long-temporary-directory-name"}, Redactor: scrub.Redactor{Registry: reg}, Hooks: Hooks{
		Snapshot:  func() (Snapshot, []Endpoint) { return Snapshot{}, []Endpoint{{Label: "private.example.test"}} },
		Lifecycle: Lifecycle{Idle: idle.Load, Drain: func() {}, Exit: func(n int, _ time.Duration) { exit <- n }},
		Apply:     func(Patch) error { return errors.New("occupied") }, Probe: func(Probe) bool { return false },
		Key: func(k string) error { reg.Add(k); return nil },
		Logs: func() []byte {
			if dirty.Load() {
				return []byte("private.example.test")
			}
			return []byte("clean")
		},
	}}
	l, e := s.Listen(p)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	go s.Serve(l)
	defer s.Close()
	c := Client{p}
	ctx := t.Context()
	h, e := c.Hello(ctx)
	if e != nil || h.Version != "1.2.0" {
		t.Fatal(h, e)
	}
	if eps, err := c.Endpoints(ctx); err != nil || len(eps) != 1 || eps[0].Label != "[redacted]" {
		t.Fatal(err, "unscrubbed response")
	}
	for name, item := range map[string]struct {
		err  error
		want HTTPError
	}{
		"apply": {c.Apply(ctx, Patch{}), 409}, "probe cooldown": {c.Probe(ctx, Probe{Scope: ProbeAll}), 429},
		"set key": {c.SetKey(ctx, "sk-test-0000"), 0}, "clear key": {c.SetKey(ctx, ""), 0}, "probe without scope": {c.Probe(ctx, Probe{}), 400},
	} {
		if item.want != 0 && !errors.Is(item.err, item.want) || item.want == 0 && item.err != nil {
			t.Fatal(name, item.err)
		}
	}
	for i := range 2001 {
		s.Publish(Event{Kind: "switch", Params: map[string]string{"to": "private.example.test"}, Message: "private.example.test"})
		s.Record(Request{ID: uint64(i), Path: "/api?key=secret", Done: true})
	}
	if history, e := c.Requests(ctx); e != nil || len(history) != 200 || history[0].Path != "/api" {
		t.Fatal(e)
	}
	stream, cancel := context.WithTimeout(ctx, 2*time.Second)
	var events []Event
	c.Events(stream, 0, func(ev Event) {
		events = append(events, ev)
		if len(events) == 2000 {
			cancel()
		}
	})
	cancel()
	if len(events) != 2000 || events[0].Message == "private.example.test" || events[0].Params["to"] != "[redacted]" {
		t.Fatal(len(events))
	}
	data, e := c.Diagnostics(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = zip.NewReader(bytes.NewReader(data), int64(len(data))); e != nil {
		t.Fatal(e)
	}
	dirty.Store(true)
	if _, e = c.Diagnostics(ctx); !errors.Is(e, HTTPError(422)) {
		t.Fatal(e)
	}
	if e = c.Restart(ctx, Restart{Wait: 60, Timeout: Cancel}); e != nil {
		t.Fatal(e)
	}
	c.CancelRestart(ctx)
	if v, _ := c.RestartProgress(ctx); v.State != RestartCancelled {
		t.Fatal(v)
	}
	idle.Store(true)
	for _, step := range []struct {
		send func() error
		exit int
	}{
		{func() error { return c.Restart(ctx, Restart{Timeout: Cancel}) }, ExitUpgrade},
		{func() error { return c.Shutdown(ctx, 0) }, 0},
	} {
		if e = step.send(); e != nil {
			t.Fatal(e)
		}
		select {
		case n := <-exit:
			if n != step.exit {
				t.Fatal(n)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no exit")
		}
	}
}

func TestRestartTimeoutAndForce(t *testing.T) {
	drained := make(chan struct{})
	exited := make(chan int, 1)
	s := Server{Hooks: Hooks{Lifecycle: Lifecycle{Idle: func() bool { return false }, Drain: func() { close(drained) }, Exit: func(n int, _ time.Duration) { exited <- n }}}}
	call := func(method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(method, "/v1/restart", strings.NewReader(body)))
		return rec
	}
	state := func() RestartState {
		var p Progress
		json.Unmarshal(call("GET", "").Body.Bytes(), &p)
		return p.State
	}
	if rec := call("POST", `{"waitSeconds":0,"onTimeout":"cancel"}`); rec.Code != 202 {
		t.Fatal(rec.Code)
	}
	for i := 0; state() != RestartCancelled; i++ {
		if i == 100 {
			t.Fatal(state())
		}
		time.Sleep(5 * time.Millisecond)
	}
	call("POST", `{"waitSeconds":0,"onTimeout":"force"}`)
	select {
	case <-drained:
	case <-time.After(time.Second):
		t.Fatal("no drain")
	}
	for _, method := range []string{"POST", "DELETE"} {
		if rec := call(method, ""); rec.Code != 409 {
			t.Fatal(method, rec.Code)
		}
	}
	if <-exited != ExitUpgrade {
		t.Fatal("wrong exit code")
	}
}

func TestSafeJSONEscapedSecretsAndOperationalEvents(t *testing.T) {
	reg := new(scrub.Registry)
	reg.Add("sk-test-0000", "private.example.test")
	s := Server{Redactor: scrub.Redactor{Registry: reg}}

	// Verify JSON-escaped secrets, nested slices, and clean timestamps all work.
	type payload struct {
		Clean     string    `json:"clean"`
		Timestamp time.Time `json:"ts"`
		Secret    string    `json:"secret"`
		Escaped   string    `json:"escaped"`
		Nested    []string  `json:"nested"`
		BigInt    uint64    `json:"bigInt"`
	}
	in := payload{
		Clean:     "/v1/chat/completions",
		Timestamp: time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC),
		Secret:    "private.example.test",
		Escaped:   "line1\nAuthorization: Bearer sk-test-0000",
		Nested:    []string{"ok", "https://u:p@example.com"},
		BigInt:    1<<60 + 7,
	}
	b, err := s.safeJSON(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := scrub.Verify(b, reg); err != nil {
		t.Fatalf("safeJSON leaked: %s (%v)", b, err)
	}
	var out payload
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Clean != in.Clean || !out.Timestamp.Equal(in.Timestamp) || out.BigInt != in.BigInt || out.Secret != "[redacted]" || out.Nested[0] != "ok" || out.Nested[1] == in.Nested[1] {
		t.Fatalf("unexpected round-trip: %+v", out)
	}

	// Verify ?exclude=request omits per-request events on the wire.
	s.Record(Request{ID: 1, Method: "POST", Path: "/v1/chat", Endpoint: "ep-1", Status: 200, Done: true})
	s.Publish(Event{Kind: "switch", Code: "switch.route", Message: "switched"})
	ctx, cancel := context.WithCancel(t.Context())
	req := httptest.NewRequest("GET", "/v1/events?exclude=request&since=0", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	s.ServeHTTP(rec, req)
	body := rec.Body.String()
	if strings.Contains(body, "request.end") || !strings.Contains(body, "switch.route") {
		t.Fatalf("exclude=request filter failed: %q", body)
	}
}
