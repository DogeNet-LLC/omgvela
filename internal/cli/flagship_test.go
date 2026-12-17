package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

func TestHelpAndTypos(t *testing.T) {
	for _, l := range i18n.Locales {
		e := env(&host{})
		e.Cat, e.Styled = i18n.For(l), true
		s, _ := invoke(t, e, 0, "help")
		checkWidth(t, s, 80)
		for i, cmd := range commands {
			if i < 11 && !strings.Contains(s, cmd) {
				t.Fatal(l, cmd)
			}
			a, _ := invoke(t, e, 0, "help "+cmd)
			for _, flag := range []string{"-h", "--help"} {
				b, _ := invoke(t, e, 0, cmd+" "+flag)
				if a != b {
					t.Fatal(cmd, flag)
				}
				checkWidth(t, b, 80)
			}
		}
		if _, msg := invoke(t, e, 2, "--bogus"); strings.TrimSpace(msg) != e.Cat.CLI.SeeHelp {
			t.Fatal(l, msg)
		}
		for in, want := range map[string]string{"stauts": "status", "prob": "probe", "docter": "doctor", "service instal": "install", "key clearr": "clear", "config get languag": "language", "config set listen.prot 42": "listen.port", "xyzzy": ""} {
			_, msg := invoke(t, e, 2, in)
			if !strings.Contains(msg, "omgvela help") || want != "" && !strings.Contains(msg, fmt.Sprintf(e.Cat.CLI.DidYouMeanF, want)) || want == "" && strings.Contains(msg, fmt.Sprintf(e.Cat.CLI.DidYouMeanF, "")) {
				t.Fatal(l, in, msg)
			}
		}
	}
}

func TestStatusAndProbe(t *testing.T) {
	invoke(t, env(&host{}), 2, "probe --endpoint=")
	var poll atomic.Int32
	var cooldown, hang atomic.Bool
	h := control.Hello{Version: "1.0.0", Mode: "service", Protocol: 1, StartedAt: time.Now()}
	hooks := control.Hooks{Probe: func(q control.Probe) bool { poll.Store(0); return !cooldown.Load() }, Snapshot: func() (control.Snapshot, []control.Endpoint) {
		n := poll.Add(1)
		p := control.ProbeState{Active: n == 2 || hang.Load(), Pending: n == 1, Phase: "ping", Cooldown: 37}
		if n > 2 {
			p.FinishedAt = time.Now()
		}
		return control.Snapshot{BaseURL: "https://local.example.test/v1", Active: 2, Primaries: [3]string{"a", "a", "a"}, Probe: p}, []control.Endpoint{{ID: "a", Label: "a.example.test", RTT: 42, Upload: 12.5, Breaker: "closed", Primary: "SML"}}
	}}
	client, _ := server(t, h, hooks)
	e := env(&host{})
	e.Client = client
	v, _ := invoke(t, e, 0, "status")
	if v != "Vela 1.0.0  service  https://local.example.test/v1  active=2  endpoints=[a a a]\n" {
		t.Fatal(v)
	}
	v, _ = invoke(t, e, 0, "status --json")
	var old struct{ Active int }
	if json.Unmarshal([]byte(v), &old) != nil || old.Active != 2 {
		t.Fatal(v)
	}
	if a, b := invoke(t, e, 0, "status --quiet"); a+b != "" {
		t.Fatal(a, b)
	}
	for _, l := range i18n.Locales {
		e.Styled = true
		e.Width = 72
		e.Cat = i18n.For(l)
		v, _ = invoke(t, e, 0, "status")
		checkWidth(t, v, 72)
		if !strings.Contains(v, "a.example.test") {
			t.Fatal(v)
		}
	}
	e.Cat = i18n.For(i18n.EnUS)
	v, progress := invoke(t, e, 0, "probe --json --endpoint a")
	var r probeResult
	if json.Unmarshal([]byte(v), &r) != nil || !r.Waited || r.TimedOut || r.Probe.FinishedAt.IsZero() || !strings.Contains(progress, "ping") {
		t.Fatal(v, progress)
	}
	e.Styled = false
	v, _ = invoke(t, e, 0, "probe --async")
	if v != "Probe scheduled. Current measurements\na.example.test         42.0 ms  12.50 Mbps closed\n" {
		t.Fatalf("%q", v)
	}
	invoke(t, e, 2, "probe --async --wait")
	invoke(t, e, 2, "probe --timeout 901")
	invoke(t, e, 1, "probe --endpoint missing")
	hang.Store(true)
	v, _ = invoke(t, e, 6, "probe --wait --json --timeout 1")
	if json.Unmarshal([]byte(v), &r) != nil || !r.TimedOut {
		t.Fatal(v)
	}
	cooldown.Store(true)
	_, v = invoke(t, e, 1, "probe")
	if !strings.Contains(v, "37") {
		t.Fatal(v)
	}
}

func TestDoctorAndLanguage(t *testing.T) {
	r := control.DoctorReport{Mode: "offline", Warn: 1, Checks: []control.DoctorCheck{{ID: "control", Group: "local", Code: "not_running", Status: "warn"}}}
	h := &host{report: r}
	f := new(files)
	e := env(h)
	e.Files = f
	invoke(t, e, 0, "doctor")
	v, _ := invoke(t, e, 0, "doctor --json")
	var got control.DoctorReport
	if json.Unmarshal([]byte(v), &got) != nil || got.Warn != 1 {
		t.Fatal(v)
	}
	invoke(t, e, 0, "config set language zh-Hant")
	invoke(t, e, 2, "config set language xx")
	if len(f.patches) != 1 || *f.patches[0].Language != "zh_TW" {
		t.Fatal(f.patches)
	}
	h.report.Fail = 1
	h.report.Checks = []control.DoctorCheck{{ID: "version", Group: "local", Status: "fail", Code: "incompatible", Params: map[string]string{"service": "2.0.0"}}}
	invoke(t, e, 1, "doctor")
}

func TestProbeLine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := env(&host{})
		p := control.ProbeState{Active: true, Phase: "sse", PhasePct: 42, Total: 5, StartedAt: time.Now().Add(-time.Minute), PhaseStartedAt: time.Now().Add(-13 * time.Second)}
		t.Setenv("TERM", "xterm")
		t.Setenv("LC_ALL", "en_US.UTF-8")
		t.Setenv("OMGVELA_ASCII", "0")
		for _, l := range i18n.Locales {
			e.Cat = i18n.For(l)
			for _, w := range []int{12, 32, 72} {
				e.Width = w
				line := e.probeLine(p, 0, time.Now())
				checkWidth(t, line, w-1)
				if w >= 32 {
					for _, want := range []string{e.Cat.Phase("sse"), "42%", "13s", "0/5", "█", "░"} {
						if !strings.Contains(line, want) {
							t.Fatal(l, w, line)
						}
					}
				}
			}
		}
		e.Cat = i18n.For(i18n.EnUS)
		t.Setenv("OMGVELA_ASCII", "1")
		p.PhasePct = 0
		p.Completed = 3
		if line := e.probeLine(p, 0, time.Now()); !strings.Contains(line, "60% 3/5") || !strings.Contains(line, "============--------") {
			t.Fatal(line)
		}
		p.Completed = 0
		a, b := e.probeLine(p, 0, time.Now()), e.probeLine(p, 1, time.Now())
		if a[1:] == b[1:] || !strings.Contains(a, "===-") || strings.IndexFunc(a+b, func(r rune) bool { return r > 127 }) >= 0 {
			t.Fatal(a, b)
		}
	})
}
