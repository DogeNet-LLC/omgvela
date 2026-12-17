package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

func key(k string) tea.KeyMsg {
	if t, ok := map[string]tea.KeyType{"enter": tea.KeyEnter, "esc": tea.KeyEsc, "tab": tea.KeyTab, "shift+tab": tea.KeyShiftTab, "ctrl+c": tea.KeyCtrlC, "ctrl+u": tea.KeyCtrlU, "backspace": tea.KeyBackspace, " ": tea.KeySpace}[k]; ok {
		return tea.KeyMsg{Type: t}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

func press(m tea.Model, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, s := range keys {
		_, cmd = m.Update(key(s))
	}
	return cmd
}

// Run the business command in a batch without advancing animation ticks.
func deliver(m tea.Model, c tea.Cmd) tea.Cmd {
	msg := c()
	if b, ok := msg.(tea.BatchMsg); ok {
		return deliver(m, b[0])
	}
	_, next := m.Update(msg)
	return next
}

func free(int, bool) error { return nil }

func wizard80(t *testing.T, o OnboardOptions, w, h int) *wizard {
	if o.Detected == "" {
		o.Detected = i18n.EnUS
	}
	if o.Hooks.CheckPort == nil {
		o.Hooks.CheckPort = free
	}
	o.Getenv = env
	m := newWizard(t.Context(), o)
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m
}

func wizardView(m *wizard) string { return ansi.Strip(m.View()) }

func TestWizardPaths(t *testing.T) {
	for _, path := range strings.Fields("service foreground online skip saveError installError rejected accepted unverified") {
		t.Run(path, func(t *testing.T) {
			saves, installs := 0, 0
			o := OnboardOptions{Service: control.ServiceInfo{Supported: path != "foreground"}}
			if path == "online" {
				o.Hello = &control.Hello{Mode: "service"}
			}
			o.Hooks.CheckPort = func(n int, _ bool) error {
				if n == 22333 {
					return errors.New("busy")
				}
				return nil
			}
			o.Hooks.VerifyKey = func(ctx context.Context, k string) control.KeyState {
				if k != "sk-test-0000" {
					t.Fatal("key lost")
				}
				return control.KeyState{Verification: control.Verification(path)}
			}
			o.Hooks.Save = func(p control.Patch, k string) error {
				saves++
				if p.Listen.Port != choose(path == "online", 22333, 22334) || *p.Language != "auto" {
					t.Fatal("wrong defaults")
				}
				if path == "saveError" && saves == 1 {
					return errors.New("failure")
				}
				if (path == "accepted" || path == "unverified" || path == "saveError") && k != "sk-test-0000" {
					t.Fatal("key not saved")
				}
				return nil
			}
			o.Hooks.Install = func(ctx context.Context) (control.Hello, error) {
				installs++
				if path == "installError" {
					return control.Hello{}, errors.New("permission denied\x1b]0;private.example.test\x07")
				}
				return control.Hello{Version: "1.0.0"}, nil
			}
			m := wizard80(t, o, 80, 24)
			c := m.cat.Onboard
			service := o.Service.Supported && o.Hello == nil
			var cmd tea.Cmd
			if path == "skip" {
				cmd = press(m, "esc", "n", "esc", "y")
				service = false
			} else {
				press(m, "enter")
				if path == "foreground" {
					press(m, "up")
					if !strings.Contains(wizardView(m), "▸ "+c.ModeForeground) {
						t.Fatal("unsupported service selected", wizardView(m))
					}
				}
				press(m, "enter", "enter")
				if path == "rejected" || path == "accepted" || path == "unverified" || path == "saveError" {
					press(m, "sk-test-0000")
					if strings.Contains(wizardView(m), "sk-test") {
						t.Fatal("key exposed")
					}
					deliver(m, press(m, "enter"))
					if path == "rejected" {
						if saves != 0 || !strings.Contains(wizardView(m), c.KeyRejected) {
							t.Fatal(wizardView(m))
						}
						press(m, "ctrl+u")
						cmd = press(m, "enter")
					} else {
						note := choose(path == "accepted", "✓ "+fmt.Sprintf(m.cat.Settings.KeyAcceptedF, 0), c.KeyDeferred)
						if !strings.Contains(wizardView(m), note) {
							t.Fatal(wizardView(m))
						}
						// The note stays readable for a moment before saving.
						_, cmd = m.Update(commitMsg{})
					}
				} else {
					cmd = press(m, "enter")
				}
			}
			cmd = deliver(m, cmd)
			if path == "saveError" {
				if !strings.Contains(wizardView(m), c.Retry) {
					t.Fatal(wizardView(m))
				}
				cmd = deliver(m, press(m, "r"))
			}
			if m.key != "" || strings.Contains(wizardView(m), "sk-test") {
				t.Fatal("key retained")
			}
			if service {
				deliver(m, cmd)
			}
			if path == "installError" {
				if v := wizardView(m); strings.Contains(v, "private.example.test") || !strings.Contains(v, "permission denied") {
					t.Fatal("unsafe error", v)
				}
				press(m, "f")
			}
			if !m.result.Done || saves != choose(path == "saveError", 2, 1) || installs != choose(service, 1, 0) || m.result.Service != (service && path != "installError") {
				t.Fatal(m.result, saves, installs)
			}
		})
	}
}

func TestWizardInterrupt(t *testing.T) {
	m := wizard80(t, OnboardOptions{}, 80, 24)
	if press(m, "ctrl+c"); !m.result.Aborted {
		t.Fatal("nothing was saved, so ctrl+c aborts")
	}
	// Once settings are saved, ctrl+c leaves them in place.
	m = wizard80(t, OnboardOptions{Service: control.ServiceInfo{Supported: true}, Hooks: OnboardHooks{
		Save:    func(control.Patch, string) error { return nil },
		Install: func(context.Context) (control.Hello, error) { return control.Hello{}, errors.New("denied") },
	}}, 80, 24)
	deliver(m, deliver(m, press(m, "enter", "enter", "enter", "enter")))
	if press(m, "ctrl+c"); m.result.Aborted || m.result.Done {
		t.Fatal(m.result)
	}
}

func TestWizardLayoutAndNavigation(t *testing.T) {
	for _, sz := range sizes {
		m := wizard80(t, OnboardOptions{Service: control.ServiceInfo{Supported: true}}, sz[0], sz[1])
		for _, l := range i18n.Locales {
			press(m, "j")
			if v := wizardView(m); !strings.Contains(v, i18n.For(l).Onboard.Welcome) {
				t.Fatal(l, v)
			}
			for step := 1; step <= 3; step++ {
				v := m.View()
				frameCheck(t, v, sz[0], sz[1])
				if !strings.Contains(v, fmt.Sprintf(m.cat.Onboard.StepF, step, 4)) {
					t.Fatal(v)
				}
				press(m, "enter")
			}
			// Esc clears the key field, then walks back to the first step.
			press(m, "sk-test-0000", "esc", "esc", "esc")
			if !strings.Contains(m.View(), fmt.Sprintf(m.cat.Onboard.StepF, 1, 4)) || m.key != "" {
				t.Fatal(wizardView(m))
			}
		}
	}
}

func TestWelcomeSteps(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	m.welcoming = true
	c := m.cat.Onboard
	if press(m, "enter"); !strings.Contains(view(m), c.Welcome) {
		t.Fatal("dismissed before the route was ready", view(m))
	}
	m.started = fixed.Add(-21 * time.Second)
	if !strings.Contains(view(m), c.Slow) {
		t.Fatal(view(m))
	}
	if press(m, "enter"); !strings.Contains(line(m, 1), "[1 Overview]") {
		t.Fatal("a slow start can be skipped", view(m))
	}
	m.welcoming = true
	m.status.Probe.FinishedAt = fixed
	if !strings.Contains(view(m), c.ReadyTitle) {
		t.Fatal(view(m))
	}
	press(m, "s", "enter")
	if v := view(m); !strings.Contains(line(m, 1), "[1 Overview]") || !strings.Contains(v, "[s] 2/5") {
		t.Fatal(v)
	}
	// Ready needs a config revision and a medium route as well as a probe.
	m.welcoming = true
	m.status.Revision = 0
	if strings.Contains(view(m), c.ReadyTitle) {
		t.Fatal("config")
	}
	m.status.Revision = 1
	m.status.Primaries[1] = ""
	if strings.Contains(view(m), c.ReadyTitle) {
		t.Fatal("route")
	}
}

func TestWelcomeNotes(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	m.welcoming = true
	m.status.Revision = 0
	m.status.Primaries = [3]string{}
	m.status.Probe = control.ProbeState{}
	for _, state := range []string{"pending", "active", "completed", "no RTT"} {
		var want []string
		switch state {
		case "active":
			m.status.Probe = control.ProbeState{Active: true, Completed: 2, Total: 5}
			want = []string{"2/5"}
		case "completed":
			m.status.Revision = 25
			m.status.Primaries[1] = m.eps[0].ID
			m.status.Probe = control.ProbeState{Completed: 5, Total: 5, FinishedAt: fixed}
			want = []string{"r25", "5/5", "· 38 ms"}
		case "no RTT":
			m.status.Probe = control.ProbeState{FinishedAt: fixed}
			m.eps[0].RTT = 0
			want = []string{"12/12", m.eps[0].Label}
		}
		view := m.View()
		for _, s := range []string{"0/0", "r0", "· 0 ms"} {
			if strings.Contains(view, s) {
				t.Fatalf("%s placeholder %s\n%s", state, s, view)
			}
		}
		for _, s := range want {
			if !strings.Contains(view, s) {
				t.Fatalf("%s missing %s\n%s", state, s, view)
			}
		}
	}
}

func TestWizardShortLanguageAndSkip(t *testing.T) {
	for _, height := range []int{16, 17, 18, 19, 20} {
		for _, l := range i18n.Locales {
			m := wizard80(t, OnboardOptions{Detected: l}, 80, height)
			view := m.View()
			frameCheck(t, view, 80, height)
			if !strings.Contains(view, fmt.Sprintf(m.cat.Onboard.LangAutoF, l.Endonym())) {
				t.Fatal(view)
			}
			for _, other := range i18n.Locales {
				if !strings.Contains(view, other.Endonym()) {
					t.Fatalf("%s missing %s\n%s", l, other, view)
				}
			}
			press(m, "esc")
			view = m.View()
			frameCheck(t, view, 80, height)
			for _, s := range []string{m.cat.Onboard.SkipConfirm, "[y] " + m.cat.Common.Yes, "[n] " + m.cat.Common.No} {
				if !strings.Contains(view, s) {
					t.Fatalf("%s missing %s\n%s", l, s, view)
				}
			}
			press(m, "n")
			if v := m.View(); strings.Contains(v, m.cat.Onboard.SkipConfirm) || !strings.Contains(v, i18n.RuRU.Endonym()) {
				t.Fatal(v)
			}
		}
	}
}

func TestWizardSkipKeepsSuggestedPort(t *testing.T) {
	for _, allBusy := range []bool{false, true} {
		saved := 0
		m := wizard80(t, OnboardOptions{Hooks: OnboardHooks{
			CheckPort: func(n int, _ bool) error {
				if allBusy || n < 22336 {
					return errors.New("busy")
				}
				return nil
			},
			Save: func(p control.Patch, key string) error { saved = p.Listen.Port; return nil },
		}}, 80, 24)
		cmd := press(m, "esc", "y")
		if allBusy {
			// With no free default, skipping lands on the port field instead.
			if v := wizardView(m); cmd != nil || saved != 0 || !strings.Contains(v, fmt.Sprintf(m.cat.Onboard.StepF, 3, 4)) || !strings.Contains(v, "✗ "+m.cat.Settings.PortInUse) {
				t.Fatal("busy port accepted", v)
			}
			continue
		}
		deliver(m, cmd)
		if saved != 22336 || !m.result.Done {
			t.Fatal(saved, m.result)
		}
	}
}

func TestWizardFailureCause(t *testing.T) {
	for _, install := range []bool{false, true} {
		for _, cause := range []string{"permission denied\x1b]0;canary\x07\x1b[0m", "\x1b[0m"} {
			m := wizard80(t, OnboardOptions{}, 80, 16)
			press(m, "enter", "enter")
			format, fallback := m.cat.Onboard.SaveFailedF, m.cat.Err.Refused
			if install {
				format, fallback = m.cat.Onboard.InstallFailedF, m.cat.Err.Control
				m.Update(installMsg{err: errors.New(cause)})
			} else {
				m.Update(saveMsg{err: errors.New(cause)})
			}
			want := choose(strings.HasPrefix(cause, "permission"), "permission denied", fallback)
			view := m.View()
			frameCheck(t, view, 80, 16)
			if !strings.Contains(strings.Join(strings.Fields(view), " "), fmt.Sprintf(format, want)) || !strings.Contains(view, m.cat.Onboard.Retry) {
				t.Fatal(view)
			}
		}
	}
	m := wizard80(t, OnboardOptions{}, 80, 24)
	press(m, "enter", "enter", "enter", "sk-test-0000")
	m.Update(saveMsg{err: errors.New("refused sk-test-0000")})
	if strings.Contains(wizardView(m), "sk-test") {
		t.Fatal("error exposed the key")
	}
}
