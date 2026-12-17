package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

func view(m *Model) string { return ansi.Strip(m.View()) }

func line(m *Model, i int) string { return strings.Split(view(m), "\n")[i] }

// click presses the left button on the first cell of text in the current frame.
func click(t *testing.T, m *Model, text string) tea.Cmd {
	t.Helper()
	for y, s := range strings.Split(view(m), "\n") {
		if i := strings.Index(s, text); i >= 0 {
			return clickAt(m, width(s[:i]), y)
		}
	}
	t.Fatalf("no %q on screen\n%s", text, view(m))
	return nil
}

func clickAt(m *Model, x, y int) tea.Cmd {
	m.View()
	_, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	return cmd
}

func wheel(m *Model, x, y int, down bool) {
	m.View()
	m.Update(tea.MouseMsg{X: x, Y: y, Button: choose(down, tea.MouseButtonWheelDown, tea.MouseButtonWheelUp)})
}

func TestClipboard(t *testing.T) {
	c := i18n.For(i18n.EnUS).Common
	const plain = "\x1b]52;c;dmVsYQ==\x07"
	for _, tc := range []struct {
		key, seq, want string
		native         bool
	}{
		{"SSH_TTY", plain, c.CopiedOSC52, true},
		{"SSH_CONNECTION", plain, c.CopiedOSC52, true},
		{"SSH_CLIENT", plain, c.CopiedOSC52, true},
		{"TERM", "", c.CopyFailed, false},
		{"OMGVELA_OSC52", "", c.CopyFailed, false},
		{"TMUX", "\x1bPtmux;\x1b" + plain + "\x1b\\" + plain, c.CopiedOSC52, false},
		{"STY", "\x1bP" + plain + "\x1b\\", c.CopiedOSC52, false},
		{"", plain, c.CopiedOSC52, false},
		{"", "", c.Copied, true}} {
		var b bytes.Buffer
		get := func(k string) string {
			if k == tc.key {
				if k == "TERM" {
					return "dumb"
				}
				if k == "OMGVELA_OSC52" {
					return "0"
				}
				return "1"
			}
			return ""
		}
		got := copyPayload("\x1b]0;canary\x07vela", &b, get, func(s string) error {
			if tc.native {
				return nil
			}
			return errors.New("clipboard")
		}, c)
		if got != tc.want || b.String() != tc.seq {
			t.Fatalf("%s %q %s", tc.key, b.String(), got)
		}
	}
	copyPayload(strings.Repeat("x", 5000), nil, env, func(s string) error {
		if len(s) != 4096 {
			t.Fatal(len(s))
		}
		return nil
	}, c)
}

func TestSnippets(t *testing.T) {
	for i := range 5 {
		for _, win := range []bool{true, false} {
			_, s := snippet(i, "https://local.example.test/v1", win, true)
			if strings.Contains(s, "/v1") != (i == 0 || i == 4) || i == 2 && !strings.Contains(s, "api_version=\"v1\"") || i == 4 && (!strings.Contains(s, "OHMYGPT_API_KEY") || !strings.Contains(s, "wire_api = \"responses\"")) {
				t.Fatal(s)
			}
		}
	}
}

func TestTabsByKeyAndClick(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	for i, name := range m.cat.Tabs {
		click(t, m, name)
		if want := fmt.Sprintf("[%d %s]", i+1, name); !strings.Contains(line(m, 1), want) {
			t.Fatalf("clicked %s: %s", name, line(m, 1))
		}
	}
	press(m, "tab")
	if !strings.Contains(line(m, 1), "[1 Overview]") {
		t.Fatal(line(m, 1))
	}
	press(m, "shift+tab")
	if !strings.Contains(line(m, 1), "[6 Diagnostics]") {
		t.Fatal(line(m, 1))
	}
	press(m, "3")
	if !strings.Contains(line(m, 1), "[3 Endpoints]") {
		t.Fatal(line(m, 1))
	}
}

func TestOverviewSnippetsAndCopy(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	press(m, "h")
	if v := view(m); !strings.Contains(v, "[s] 5/5") || !strings.Contains(v, "Codex ▸") {
		t.Fatal(v)
	}
	click(t, m, "[s]")
	if v := view(m); !strings.Contains(v, "[s] 1/5") || !strings.Contains(v, "OpenAI ▸") {
		t.Fatal(v)
	}
	if click(t, m, "[c] "+m.cat.Keys.CopyURL) == nil || click(t, m, "OpenAI ▸") == nil {
		t.Fatal("copy did not start")
	}
}

func TestActivityFilterSearchAndPause(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	m.requests[0].Status = 0
	m.requests[1].ErrorCode = "stalled"
	m.requests[2].Status = 503
	press(m, "2", "l")
	if !strings.Contains(line(m, 3), "[Errors]") || !strings.Contains(line(m, 3), "3 of 200") {
		t.Fatal(line(m, 3))
	}
	click(t, m, "Stream")
	if !strings.Contains(line(m, 3), "[Stream]") || !strings.Contains(line(m, 3), "100 of 200") {
		t.Fatal(line(m, 3))
	}
	// Typing into the search box consumes command keys.
	press(m, "/", "q", "M", "?")
	if !strings.Contains(line(m, 3), "/ qM?▏") || !m.mouse || strings.Contains(view(m), m.cat.Modal.HelpTitle) {
		t.Fatal(line(m, 3))
	}
	press(m, "esc")
	if !strings.Contains(line(m, 3), "/ search") {
		t.Fatal(line(m, 3))
	}
	// Clicking anywhere ends the search, keeps the query, and runs the click.
	press(m, "/", "x")
	click(t, m, "All")
	if !strings.Contains(line(m, 3), "[All]") || !strings.Contains(line(m, 3), "/ x ") {
		t.Fatal(line(m, 3))
	}
	// A footer click runs its command instead of typing into the search box.
	click(t, m, "/ x")
	click(t, m, "p pause")
	if !strings.Contains(line(m, 3), m.cat.Activity.Paused) || !strings.Contains(line(m, 3), "/ x ") {
		t.Fatal(line(m, 3))
	}
	click(t, m, "/ x")
	press(m, "backspace", "esc", "p")
	// A paused list keeps its rows and selection while requests arrive.
	press(m, "j", "p")
	m.requests = append([]control.Request{{ID: 501, Method: "GET"}}, m.requests...)
	if v := view(m); !strings.Contains(line(m, 3), "200 of 200") || !strings.Contains(line(m, 3), m.cat.Activity.Paused) || !strings.Contains(v, "#199 POST") {
		t.Fatal(v)
	}
	press(m, "p")
	if v := view(m); !strings.Contains(line(m, 3), "201 of 201") || !strings.Contains(v, "#199 POST") {
		t.Fatal(v)
	}
}

// Below 19 rows the activity tab has no inline detail card, so the only card is the popup.
func TestActivityRowsByClick(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 18)
	press(m, "2")
	clickAt(m, 2, 6)
	if strings.Contains(view(m), "╭─ #") || !strings.Contains(line(m, 6), "▸") {
		t.Fatal(view(m))
	}
	clickAt(m, 2, 6)
	if !strings.Contains(view(m), "╭─ #199 POST") {
		t.Fatal(view(m))
	}
	press(m, "esc")
	wheel(m, 40, 8, true)
	press(m, "enter")
	if !strings.Contains(view(m), "╭─ #196 POST") {
		t.Fatal(view(m))
	}
}

// Opening the detail popup pins the request even when new requests arrive.
func TestActivityDetailKeepsRequest(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 18)
	press(m, "2", "enter")
	m.requests = append([]control.Request{{ID: 99999, Method: "GET"}}, m.requests...)
	if v := view(m); !strings.Contains(v, "╭─ #200 POST") || strings.Contains(v, "#99999") {
		t.Fatalf("detail lost request #200\n%s", v)
	}
}

func TestEndpointSelectionSortAndProbe(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	press(m, "3")
	clickAt(m, 2, 6)
	clickAt(m, 2, 6)
	if v := view(m); !strings.Contains(v, "╭─ b ") {
		t.Fatalf("second click opens the selected row\n%s", v)
	}
	press(m, "enter")
	wheel(m, 40, 1, true)
	if v := view(m); !strings.Contains(v, "▸ Север") {
		t.Fatalf("wheel over the tab bar moved the selection\n%s", v)
	}
	wheel(m, 40, 6, true)
	press(m, "enter")
	if v := view(m); !strings.Contains(v, "╭─ e ") {
		t.Fatal(v)
	}
	press(m, "enter", "end", "j", "enter")
	if v := view(m); !strings.Contains(v, "╭─ l ") {
		t.Fatal(v)
	}
	press(m, "enter", "home", "k", "l", "l")
	if v := view(m); !strings.Contains(line(m, 3), "sort: Mbps") {
		t.Fatal(v)
	}
	if press(m, "r") == nil || press(m, "R") == nil {
		t.Fatal("probe did not start")
	}
}

func TestSettingsLanguagePreview(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	press(m, "4")
	click(t, m, "▶")
	if v := view(m); !strings.Contains(v, "◀ 简体中文 ▶") || m.cat.Locale != i18n.ZhCN {
		t.Fatal(v)
	}
	click(t, m, "▶")
	if v := view(m); !strings.Contains(v, "◀ 繁體中文 ▶") {
		t.Fatal(v)
	}
	press(m, "esc")
	if v := view(m); !strings.Contains(v, "◀ English ▶") {
		t.Fatal(v)
	}
	// Moving away from the row drops the preview.
	press(m, "l", "j")
	if v := view(m); !strings.Contains(v, "◀ English ▶") {
		t.Fatal(v)
	}
	// The environment wins over the saved language.
	m.Getenv = func(k string) string { return choose(k == "OMGVELA_LANG", "en", env(k)) }
	press(m, "home", "l")
	if v := view(m); !strings.Contains(line(m, 4), "English") || strings.Contains(line(m, 4), "◀") || !strings.Contains(line(m, 4), fmt.Sprintf(m.cat.Settings.LangLockedF, "OMGVELA_LANG")) {
		t.Fatal(v)
	}
}

func TestSettingsPopups(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	off := false
	m.status.Settings.LAN = &off
	press(m, "4")
	lan := m.cat.Modal.LANTitle
	click(t, m, "[○ OFF]")
	if got := popup(m.View(), lan); !strings.Contains(got, compact(m.cat.Modal.LANBody)) {
		t.Fatal(view(m))
	}
	click(t, m, "[n] "+m.cat.Common.Cancel)
	if popup(m.View(), lan) != "" {
		t.Fatal("cancel kept the popup")
	}
	press(m, "enter")
	if popup(m.View(), lan) == "" {
		t.Fatal(view(m))
	}
	if cmd := press(m, "y"); cmd == nil || popup(m.View(), lan) != "" {
		t.Fatal("LAN confirm")
	}
	// A key from the environment cannot be edited here.
	m.status.Key.State = "environment"
	press(m, "j", "enter")
	if strings.Contains(view(m), "╭─ "+m.cat.Settings.APIKey) || !strings.Contains(view(m), m.cat.Settings.KeyEnvLocked) {
		t.Fatal(view(m))
	}
	// An empty key asks before clearing the saved one.
	m.status.Key.State = "file"
	press(m, "enter", "enter")
	if got := popup(m.View(), m.cat.Modal.ClearKeyTitle); !strings.Contains(got, compact(m.cat.Modal.ClearKeyBody)) {
		t.Fatal(view(m))
	}
	if press(m, "y") == nil {
		t.Fatal("clear did not start")
	}
}

func TestSettingValidation(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	press(m, "4", "end")
	for _, want := range []string{m.cat.Settings.ProxyInvalid, fmt.Sprintf(m.cat.Settings.ExtraInvalidF, "#1")} {
		press(m, "k", "enter", "httpx://bad.example.test")
		if cmd := press(m, "enter"); cmd != nil || !strings.Contains(view(m), want) {
			t.Fatal(view(m))
		}
		press(m, "esc")
	}
	// The port popup checks each new value against what is listening.
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	m.CheckPort = func(n int, lan bool) error {
		ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", n))
		if err == nil {
			ln.Close()
		}
		return err
	}
	port := m.cat.Settings.Port
	press(m, "home", "j", "enter")
	if got := popup(m.View(), port); !strings.Contains(got, compact("✓ "+m.cat.Settings.PortListening)) {
		t.Fatal(view(m))
	}
	press(m, "ctrl+u", "x")
	if got := popup(m.View(), port); !strings.Contains(got, compact(m.cat.Settings.PortInvalid)) {
		t.Fatal(view(m))
	}
	deliver(m, press(m, fmt.Sprint(l.Addr().(*net.TCPAddr).Port)))
	if got := popup(m.View(), port); !strings.Contains(got, compact("✗ "+m.cat.Settings.PortInUse)) {
		t.Fatal(view(m))
	}
	press(m, "esc")
	// Saving a key shows a spinner until the daemon reports a verdict.
	m.Update(result{path: "key"})
	if !strings.Contains(view(m), m.cat.Settings.KeyVerifying) {
		t.Fatal(view(m))
	}
	m.status.Key.Verification, m.status.Key.PrivateEndpoints = "accepted", 3
	m.Update(snapshot{status: m.status, eps: m.eps, requests: m.requests})
	if v := view(m); strings.Contains(v, m.cat.Settings.KeyVerifying) || !strings.Contains(v, fmt.Sprintf(m.cat.Settings.KeyAcceptedF, 3)) {
		t.Fatal(v)
	}
}

func TestServiceActions(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	m.info = control.ServiceInfo{Supported: true, Installed: true, Running: true}
	var ran control.ServiceOp
	m.Action = func(op control.ServiceOp) (string, error) { ran = op; return "", nil }
	press(m, "5")
	if v := view(m); !strings.Contains(v, m.cat.Service.OffRunning) || !strings.Contains(v, m.cat.Service.OffInstalled) {
		t.Fatal(v)
	}
	press(m, "s")
	if strings.Contains(view(m), "╭─ "+m.cat.Service.Start) {
		t.Fatal("a disabled action asked for confirmation")
	}
	press(m, "r")
	if got := popup(m.View(), m.cat.Service.Restart); !strings.Contains(got, compact(m.cat.Service.ConfirmRestart)) {
		t.Fatal(view(m))
	}
	deliver(m, click(t, m, "[y] "+m.cat.Common.Yes))
	if ran != control.ServiceRestart || !strings.Contains(view(m), fmt.Sprintf(m.cat.Service.DoneF, m.cat.Service.Restart)) {
		t.Fatal(ran, view(m))
	}
	// Force and cancel act only while a restart waits for requests to drain.
	press(m, "f")
	if strings.Contains(view(m), "╭─ "+m.cat.Keys.Force) || press(m, "c") != nil {
		t.Fatal("idle restart")
	}
	m.status.Restart = control.Progress{State: "waiting", StartedAt: fixed.Add(-time.Second), Deadline: fixed.Add(time.Second)}
	if drainRatio(fixed, m.status.Restart) != .5 {
		t.Fatal("drain")
	}
	press(m, "f")
	if got := popup(m.View(), m.cat.Keys.Force); !strings.Contains(got, compact(fmt.Sprintf(m.cat.Service.ConfirmForceF, 3))) {
		t.Fatal(view(m))
	}
	if press(m, "y") == nil || press(m, "c") == nil {
		t.Fatal("force cancel")
	}
}

func TestDiagnosticsOrderAndRerun(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	m.report = control.DoctorReport{}
	runs := 0
	m.Doctor = func(context.Context) control.DoctorReport {
		runs++
		return control.DoctorReport{Fail: 1, GeneratedAt: fixed, Checks: []control.DoctorCheck{{ID: "version", Group: "local", Status: "ok", Code: "tls_ok"}, {ID: "key", Group: "local", Status: "fail", Code: "key_rejected"}}}
	}
	deliver(m, press(m, "6"))
	cmd := press(m, "t")
	if !strings.Contains(view(m), m.cat.Diag.RunningChecks) {
		t.Fatal(view(m))
	}
	deliver(m, cmd)
	// Failures sort first.
	if runs != 2 || !strings.Contains(line(m, 4), "▸ ✗ "+m.cat.DoctorTitle("key")) || !strings.Contains(line(m, 5), "✓ "+m.cat.DoctorTitle("version")) {
		t.Fatal(runs, view(m))
	}
}

func TestPopupsByKeyAndClick(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	m.Foreground = true
	click(t, m, "? "+m.cat.Keys.Help)
	if !strings.Contains(view(m), m.cat.Modal.HelpTitle) {
		t.Fatal(view(m))
	}
	// The dashboard under a popup ignores clicks.
	click(t, m, "Endpoints")
	press(m, "?")
	if !strings.Contains(line(m, 1), "[1 Overview]") || strings.Contains(view(m), m.cat.Modal.HelpTitle) {
		t.Fatal(view(m))
	}
	press(m, "q")
	if !strings.Contains(view(m), m.cat.Modal.QuitTitle) {
		t.Fatal(view(m))
	}
	click(t, m, "[esc] "+m.cat.Modal.QuitKeep)
	if strings.Contains(view(m), m.cat.Modal.QuitTitle) {
		t.Fatal("keep running did not close the popup")
	}
	press(m, "M")
	click(t, m, "Endpoints")
	if !strings.Contains(line(m, 1), "[1 Overview]") {
		t.Fatal("clicks with the mouse off")
	}
}

// Pin the daemon's event codes independently of how the dashboard words
// them. Uncoded and unknown events must remain readable and safe.
func TestEventMessages(t *testing.T) {
	for _, locale := range i18n.Locales {
		m := fixture(t, locale, 80, 24)
		c := m.cat
		for _, tc := range []struct {
			code   string
			params map[string]string
			want   string
		}{
			{"config.updated", nil, c.Enum.Event["config.updated"]},
			{"probe.measured", nil, c.Enum.Event["probe.measured"]},
			{"probe.scheduled", nil, c.Enum.Event["probe.scheduled"]},
			{"settings.updated", nil, c.Enum.Event["settings.updated"]},
			{"key.updated", nil, c.Enum.Event["key.updated"]},
			{"startup.listening", map[string]string{"port": "22333"}, strings.ReplaceAll(c.Enum.Event["startup.listening"], "{port}", "22333")},
			{"switch.route", map[string]string{"bucket": "M", "from": "a", "to": "b", "reason": "initial"}, "M a → b  " + c.SwitchReason("initial")},
			{"update.available", nil, c.Chrome.AlertUpdate},
			{"", nil, "hello"},
			{"config.someday", nil, "hello"},
		} {
			e := control.Event{Code: tc.code, Params: tc.params, Message: "hello\x1b]0;canary\x07"}
			if got := m.eventText(e); got != tc.want || strings.Contains(got, "{") {
				t.Errorf("%s %s = %q, want %q", locale, tc.code, got, tc.want)
			}
		}
		if got := m.eventText(control.Event{Message: "a.test: HTTP 404\nb.test: HTTP 404"}); got != "a.test: HTTP 404 b.test: HTTP 404" {
			t.Errorf("%s multi-line message = %q", locale, got)
		}
	}
}

func TestWaterfallSpansTheAxis(t *testing.T) {
	q := control.Request{Connect: 12, Upload: 31, Head: 2770, Gateway: 380, Duration: 2770}
	for _, n := range []int{10, 45, 80} {
		if a := waterfall(n, q); a[0]+a[1]+a[2]+a[3] != n {
			t.Fatal(n, a)
		}
	}
}
