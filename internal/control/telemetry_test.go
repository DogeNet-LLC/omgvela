package control

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/scrub"
)

func TestTelemetryCompatibility(t *testing.T) {
	var s Server
	s.Hooks.Snapshot = func() (Snapshot, []Endpoint) { return Snapshot{}, nil }
	s.Record(Request{ID: 1, ErrorCode: "client_closed", Done: true})
	s.Record(Request{ID: 2, ErrorCode: "BAD", Bucket: "XL", RouteReason: strings.Repeat("a", 41), Done: true})
	get := func(path string, v any) {
		rr := httptest.NewRecorder()
		s.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/"+path, nil))
		if json.Unmarshal(rr.Body.Bytes(), v) != nil {
			t.Fatal(path, rr.Code)
		}
	}
	var st Status
	var history []Request
	get("status", &st)
	get("requests", &history)
	if q := history[0]; q.Bucket+q.RouteReason+q.ErrorCode != "" || st.Total != 2 || st.Failed != 1 {
		t.Fatal(q, st)
	}
	rr := httptest.NewRecorder()
	s.ServeHTTP(rr, httptest.NewRequest("PATCH", "/v1/settings", strings.NewReader(`{"unknown":true}`)))
	if rr.Code != 400 {
		t.Fatal(rr.Code)
	}
	now := time.Now().UTC()
	if b, err := json.Marshal(ProbeState{}); err != nil || strings.Contains(string(b), "phasePct") || strings.Contains(string(b), "phaseStartedAt") {
		t.Fatal(string(b), err)
	}
	st.Probe = ProbeState{Active: true, PhaseStartedAt: now, PhasePct: 42, StartedAt: now, FinishedAt: now, Phase: "ping", Cooldown: 42}
	st.Switches = []RouteSwitch{{At: now, Bucket: "M", From: "a", To: "b", Reason: "weight"}}
	st.Restart.StartedAt = now
	var old struct{ Total uint64 }
	b, _ := json.Marshal(st)
	if json.Unmarshal(b, &old) != nil || old.Total != 2 {
		t.Fatal(old)
	}
	for _, v := range []any{
		st,
		st.Probe,
		st.Switches[0],
		st.Restart,
		ServiceInfo{Manager: "launchd"},
		Endpoint{History: []float64{1.1}, Primary: "M", Provisional: true, RetryIn: 12},
		Request{Bucket: "S", Connect: 2, Upload: 5, Gateway: 6, Reused: true, ErrorCode: "stalled", RouteReason: "retry"},
		DoctorReport{GeneratedAt: now, Checks: []DoctorCheck{{ID: "key", Code: "key_unset", Params: map[string]string{"count": "1"}}}},
	} {
		b, err := json.Marshal(v)
		dst := reflect.New(reflect.TypeOf(v))
		if err != nil || json.Unmarshal(b, dst.Interface()) != nil || !reflect.DeepEqual(v, dst.Elem().Interface()) {
			t.Fatal(v, err)
		}
		var obj any
		json.Unmarshal(b, &obj)
		guardProperties(t, obj)
	}
}

func guardProperties(t *testing.T, v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, y := range x {
			switch y.(type) {
			case string, []any:
				if k == "key" || k == "token" || k == "signature" {
					t.Fatal(k)
				}
			}
			guardProperties(t, y)
		}
	case []any:
		for _, y := range x {
			guardProperties(t, y)
		}
	}
}

func TestDoctorCacheBundle(t *testing.T) {
	reg := new(scrub.Registry)
	reg.Add("sk-test-0000")
	s := Server{Redactor: scrub.Redactor{Registry: reg}, Hooks: Hooks{Snapshot: func() (Snapshot, []Endpoint) { return Snapshot{}, nil }}}
	call := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRecorder()
		s.ServeHTTP(r, httptest.NewRequest(method, "/v1/"+path, nil))
		return r
	}
	if r := call("GET", "doctor"); r.Code != 404 {
		t.Fatal(r.Code)
	}
	var calls atomic.Int32
	s.Hooks.Doctor = func(ctx context.Context) DoctorReport {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 8*time.Second {
			t.Error("deadline")
		}
		calls.Add(1)
		time.Sleep(5 * time.Millisecond)
		return DoctorReport{Mode: "service", Checks: []DoctorCheck{{ID: "key", Code: "key_unset"}}}
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if r := call("GET", "doctor"); r.Code != 200 || !strings.Contains(r.Body.String(), "key_unset") {
				t.Error(r.Code)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	s.doctor.at = time.Now().Add(-3 * time.Second)
	r := call("POST", "diagnostics")
	if calls.Load() != 2 || r.Code != 200 {
		t.Fatal(r.Code, calls.Load())
	}
	z, err := zip.NewReader(bytes.NewReader(r.Body.Bytes()), int64(r.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	f, e := z.Open("doctor.json")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	data, e := io.ReadAll(f)
	if e != nil || scrub.Verify(data, reg) != nil {
		t.Fatal("unsafe")
	}
	for k, v := range map[string]string{"comment": "hidden", "age": "-", "names": "PRIVATE_VALUE", "stage": "https://private.example.test", "mode": "/tmp/data", "class": strings.Repeat("a", 65)} {
		s.doctor.at = time.Time{}
		s.Hooks.Doctor = func(context.Context) DoctorReport {
			return DoctorReport{Checks: []DoctorCheck{{Params: map[string]string{k: v}}}}
		}
		if r = call("POST", "diagnostics"); r.Code != 422 {
			t.Fatal(k, r.Code)
		}
	}
	s.doctor.at = time.Time{}
	s.Hooks.Doctor = func(context.Context) DoctorReport { return DoctorReport{Version: "sk-test-0000"} }
	if r = call("POST", "diagnostics"); r.Code != 422 {
		t.Fatal(r.Code)
	}
	if r = call("GET", "doctor"); strings.Contains(r.Body.String(), "sk-test-0000") {
		t.Fatal("leak")
	}
}

func TestProbePhasePercent(t *testing.T) {
	var p ProbeState
	if err := json.Unmarshal([]byte(`{"active":true,"phase":"upload","completed":3,"total":5}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.PhasePercent() != 60 {
		t.Fatal(p)
	}
	p.PhasePct = 42
	if p.PhasePercent() != 42 {
		t.Fatal("explicit progress must take precedence", p)
	}
	p.PhasePct, p.Total = 0, 0
	if p.PhasePercent() != 0 {
		t.Fatal(p)
	}
}
