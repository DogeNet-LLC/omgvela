package tui

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

var update = flag.Bool("update", false, "refresh dashboard goldens")
var sizes = [][2]int{{80, 24}, {100, 30}, {140, 40}, {160, 44}}
var fixed = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func env(k string) string {
	if k == "LANG" {
		return "en_US.UTF-8"
	}
	return ""
}

func fixture(t *testing.T, l i18n.Locale, w, h int) *Model {
	t.Helper()
	m := New(t.Context(), Options{
		Hello: control.Hello{Version: "1.0.0", Mode: "service", StartedAt: fixed.Add(-time.Hour)}, Local: "1.1.0",
		Getenv:    env,
		Action:    func(control.ServiceOp) (string, error) { return "", nil },
		CheckPort: func(int, bool) error { return nil },
	})
	m.ServiceInfo = func() control.ServiceInfo { return m.info }
	m.now = func() time.Time { return fixed }
	m.started = fixed
	m.cat = i18n.For(l)
	m.width, m.height = w, h
	lang := string(l)
	lan := true
	m.status = control.Status{BaseURL: "https://local.example.test/v1", Listeners: []string{"local.example.test:22333"}, Settings: control.Patch{Language: &lang, Listen: &control.Listen{Port: 22333}, LAN: &lan}, Total: 1284, Active: 3, Tunnels: 1, Failed: 10, Revision: 128, Age: 12, MinimumVersion: "1.0.1", RecommendedVersion: "1.1.1", Pending: true, Key: control.KeyState{State: "file", Verification: "rejected", PrivateEndpoints: 3}, Notice: map[string]string{"en": "\x1b]0;canary\x07!"}, Primaries: [3]string{"a", "b", "c"}}
	for i := range 12 {
		id := string(rune('a' + i))
		name := []string{"東京", "Север", "west.example.test", strings.Repeat("X", 60), "\x1b]0;canary\x07東京"}[i%5]
		m.eps = append(m.eps, control.Endpoint{
			ID: id, Label: name,
			Region: "日本", RTT: float64(38 + i),
			Upload: 86.4, Stall: .002,
			Weight: 100, Private: i%2 == 0,
			Breaker: []control.Breaker{control.BreakerClosed, control.BreakerOpen, control.BreakerHalfOpen}[i%3], LastProbe: fixed,
			History: []float64{31, 42, 33, 55, 29, 38}, Primary: "SM",
			Estimate: [3]int{142, 388, 2100},
		})
		if i < 3 {
			m.status.Switches = append(m.status.Switches, control.RouteSwitch{At: fixed.Add(-time.Minute), Reason: "out_of_band", To: id})
		}
	}
	for i := range 200 {
		m.requests = append(m.requests, control.Request{
			ID: uint64(200 - i), Method: "POST",
			Endpoint: m.eps[i%12].ID, Path: "/" + strings.Repeat("x", 119),
			Done: i != 1, Start: fixed.Add(-time.Second),
			Stream: i%2 == 0, Status: 200,
			Connect: 12, Upload: 31,
			Head: 455, Gateway: 380,
			Duration: 2770, Bytes: 49152,
			RouteReason: "primary", Bucket: "M",
		})
	}
	for i, id := range strings.Fields("control version listener port storage settings bootstrap tls config routes proxy_env client_env key service linger") {
		m.report.Checks = append(m.report.Checks, control.DoctorCheck{ID: id, Group: "local", Code: "tls_ok", Status: []string{"fail", "warn", "ok"}[i%3]})
	}
	m.report.GeneratedAt = fixed
	report := m.report
	m.Doctor = func(context.Context) control.DoctorReport { return report }
	m.events = []control.Event{{Kind: "switch", Message: "M a → b initial"}, {Kind: "config", Message: "snapshot updated"}}
	return m
}

var sgr = regexp.MustCompile("\x1b\\[[0-9;]*m")

func frameCheck(t *testing.T, v string, w, h int) {
	t.Helper()
	if strings.Contains(v, "canary") || strings.Count(v, "\n") != h-1 || lipgloss.Width(v) > w {
		t.Fatalf("bad frame %dx%d\n%s", w, h, v)
	}
	for _, s := range strings.Split(v, "\n") {
		if width(s) != w-1 || strings.IndexFunc(sgr.ReplaceAllString(s, ""), unicode.IsControl) >= 0 {
			t.Fatalf("width %d or unsafe %q", width(s), s)
		}
	}
}

func zonesCheck(t *testing.T, m *Model) {
	t.Helper()
	for i, a := range m.zones {
		if a.x < 0 || a.y < 0 || a.w <= 0 || a.x+a.w > m.rw() || a.y >= m.height || a.do == nil {
			t.Fatal(a)
		}
		for _, b := range m.zones[:i] {
			if a.y == b.y && a.x < b.x+b.w && b.x < a.x+a.w {
				t.Fatal("overlap", a, b)
			}
		}
	}
}

// Each scene is a screen users reach: a tab with data or without, a daemon
// state that changes the chrome, or a popup.
var scenes = []struct {
	name, keys string
	set        func(*Model)
}{
	{"overview", "1", nil}, {"activity", "2", nil}, {"endpoints", "3", nil},
	{"settings", "4", nil}, {"service", "5", nil}, {"diagnostics", "6", nil},
	{"empty overview", "1", blank}, {"empty activity", "2", blank}, {"empty endpoints", "3", blank},
	{"empty settings", "4", blank}, {"empty service", "5", blank}, {"empty diagnostics", "6", blank},
	{"disconnected", "1", func(m *Model) { m.err = control.ErrUnavailable }},
	{"probing", "3", func(m *Model) {
		m.status.Probe = control.ProbeState{Active: true, Phase: "upload", Completed: 3, Total: 12}
	}},
	{"streaming", "3", func(m *Model) {
		m.status.Probe = control.ProbeState{Active: true, Phase: "sse", PhasePct: 42, Total: 5}
	}},
	{"queued", "3", func(m *Model) { m.status.Probe.Pending = true }},
	{"draining", "5", func(m *Model) { m.status.Restart = control.Progress{State: "draining"} }},
	{"endpoint detail", "3 enter", nil},
	{"request popup", "2 enter", nil},
	{"check popup", "6 enter", nil},
	{"help popup", "?", nil},
	{"quit popup", "q", func(m *Model) { m.Foreground = true }},
	{"restart popup", "5 r", func(m *Model) { m.info = control.ServiceInfo{Supported: true, Installed: true, Running: true} }},
	{"lan popup", "4 j j enter", func(m *Model) { off := false; m.status.Settings.LAN = &off }},
	{"key popup", "4 j j j enter", nil},
	{"port popup", "4 j enter", nil},
	{"welcome", "", func(m *Model) { m.welcoming = true; m.status.Probe.FinishedAt = fixed }},
}

func blank(m *Model) {
	m.eps, m.requests, m.events = nil, nil, nil
	m.report = control.DoctorReport{}
	m.status = control.Status{}
}

// The matrix renders every scene in every locale at every size. It catches
// what depends on translated widths: unsanitized daemon text, frames that
// overflow, clickable zones that leave the screen or overlap, truncated
// chrome, a footer that loses help or quit, missing settings or service
// labels, and table cells that drift from their headers.
func TestLayoutMatrix(t *testing.T) {
	for _, l := range i18n.Locales {
		for _, sz := range sizes {
			for _, sc := range scenes {
				m := fixture(t, l, sz[0], sz[1])
				if sc.set != nil {
					sc.set(m)
				}
				press(m, strings.Fields(sc.keys)...)
				v := m.View()
				name := fmt.Sprintf("%s %dx%d %s", l, sz[0], sz[1], sc.name)
				frameCheck(t, v, m.width, m.height)
				zonesCheck(t, m)
				lines := strings.Split(ansi.Strip(v), "\n")
				if strings.HasSuffix(sc.name, "popup") || sc.name == "welcome" {
					continue
				}
				for _, i := range []int{0, 1, m.height - 1} {
					if strings.Contains(lines[i], "…") && !(sc.name == "queued" && strings.Contains(lines[i], m.cat.Endpoints.Queued)) {
						t.Fatalf("%s: truncated chrome %q", name, lines[i])
					}
				}
				if !strings.Contains(lines[m.height-1], m.cat.Keys.Help) || !strings.Contains(lines[m.height-1], m.cat.Keys.Quit) {
					t.Fatalf("%s: footer %q", name, lines[m.height-1])
				}
				c, s := m.cat.Settings, m.cat.Service
				var want []string
				switch sc.name {
				case "settings":
					want = []string{c.Language, c.Port, c.LAN, c.APIKey, c.Extra, c.Proxy, c.LogLevel}
				case "empty service":
					want = []string{s.Install + " i", s.Start + " s", s.Stop + " x", s.Restart + " r", s.Upgrade + " g", s.Uninstall + " u"}
				}
				for _, w := range want {
					if !strings.Contains(v, w) {
						t.Fatalf("%s: missing %q", name, w)
					}
				}
				for _, r := range m.tables {
					for i, off := range r.offsets {
						start := r.x + off
						want := ansi.Strip(r.cells[i])
						got := ansi.Cut(lines[r.y], start, start+width(want))
						if want != got || r.header && strings.Contains(got, "…") {
							t.Fatalf("%s: row %d col %d want %q got %q\n%s", name, r.y, start, want, got, v)
						}
					}
				}
			}
		}
	}
}

func TestTooSmall(t *testing.T) {
	for _, s := range [][2]int{{59, 24}, {80, 15}} {
		m := fixture(t, i18n.EnUS, s[0], s[1])
		v := m.View()
		frameCheck(t, v, m.width, m.height)
		if strings.TrimSpace(v) != fmt.Sprintf(m.cat.Common.TooSmallF, 60, 16) {
			t.Fatal(v)
		}
	}
}

func TestNoColor(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	m.theme = newTheme(func(k string) string { return choose(k == "NO_COLOR", "1", env(k)) })
	m.tab = 2
	v := m.View()
	if !strings.Contains(v, "\x1b[1;7m") || regexp.MustCompile("\x1b\\[[0-9;]*[34][0-9]").MatchString(v) {
		t.Fatal(v)
	}
}

func TestASCIIGlyphs(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	m.theme = newTheme(func(k string) string {
		if k == "OMGVELA_ASCII" {
			return "1"
		}
		return env(k)
	})
	for i := range m.eps {
		m.eps[i].Label = "a.example.test"
		m.eps[i].Region = "JP"
	}
	for _, pct := range []int{0, 42} {
		m.status.Probe = control.ProbeState{Active: true, Phase: "sse", PhasePct: pct, Total: 5}
		for _, welcome := range []bool{true, false} {
			m.welcoming, m.tab = welcome, 2
			v := m.View()
			frameCheck(t, v, 80, 24)
			if strings.IndexFunc(v, func(r rune) bool { return r > 127 }) >= 0 || !strings.Contains(v, "===-") {
				t.Fatal(v)
			}
		}
	}
	// Exercise the pre-ready pipeline, including completed phase markers.
	m.welcoming = true
	m.eps[1].LastProbe = time.Time{}
	if pipeline := m.probePipeline(); strings.IndexFunc(pipeline, func(r rune) bool { return r > 127 }) >= 0 || !strings.Contains(pipeline, "+ ping  .  + upload") {
		t.Fatal(pipeline)
	}
	if v := m.View(); strings.IndexFunc(v, func(r rune) bool { return r > 127 }) >= 0 || !strings.Contains(v, "+ ping  .  + upload") {
		t.Fatal(v)
	}
	m.welcoming = false
	m.eps[1].LastProbe = fixed
	m.status.Probe = control.ProbeState{}
	for i := range 6 {
		m.tab = i
		v := m.View()
		frameCheck(t, v, 80, 24)
		if strings.IndexFunc(v, func(r rune) bool { return r > 127 }) >= 0 {
			t.Fatal(v)
		}
	}
}

func TestOverviewGolden(t *testing.T) {
	for _, l := range []i18n.Locale{i18n.EnUS, i18n.ZhCN, i18n.RuRU} {
		m := fixture(t, l, 80, 24)
		m.windows = false // Keep the shell in these frames stable across test hosts.
		v := ansi.Strip(m.View()) + "\n"
		path := filepath.Join("testdata", string(l)+".golden")
		if *update {
			if err := os.MkdirAll("testdata", 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(v), 0644); err != nil {
				t.Fatal(err)
			}
		}
		b, e := os.ReadFile(path)
		if e != nil || strings.ReplaceAll(string(b), "\r\n", "\n") != v {
			t.Fatalf("%s %v\n%s", l, e, v)
		}
	}
}

func TestEndpointEstimateLine(t *testing.T) {
	for _, l := range i18n.Locales {
		m := fixture(t, l, 140, 40)
		ep := m.eps[0]
		ep.Estimate = [3]int{8030, 8120, 9580}
		card := strings.Join(m.epDetail(ep, 40), "\n")
		if !strings.Contains(card, "S 8.03s  M 8.12s  L 9.58s") {
			t.Fatal(l, card)
		}
	}
}
