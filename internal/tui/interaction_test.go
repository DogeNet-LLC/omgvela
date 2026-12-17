package tui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

func TestSelectedRowRestoresTrueColor(t *testing.T) {
	old := lipgloss.DefaultRenderer()
	renderer := lipgloss.NewRenderer(io.Discard)
	renderer.SetColorProfile(termenv.TrueColor)
	renderer.SetHasDarkBackground(true)
	lipgloss.SetDefaultRenderer(renderer)
	t.Cleanup(func() { lipgloss.SetDefaultRenderer(old) })
	for _, tab := range []int{1, 2} {
		m := fixture(t, i18n.EnUS, 100, 30)
		m.tab = tab
		m.requests[0].Status = 500
		var row string
		for _, s := range strings.Split(m.View(), "\n") {
			if strings.Contains(s, "▸") {
				row = s
				break
			}
		}
		verifySelection(t, row)
		verifySelection(t, m.selectLine("A\x1b[mB\x1b[0mC"))
	}
}

func verifySelection(t *testing.T, line string) {
	t.Helper()
	// Every printable run after an SGR reset needs its own background
	// and bold attributes. Ignore the final reset after the last character.
	parts := regexp.MustCompile("\x1b\\[0?m").Split(line, -1)
	if len(parts) < 3 {
		t.Fatalf("no nested styles: %q", line)
	}
	styles := regexp.MustCompile("^(" + sgr.String() + ")+")
	for _, part := range parts {
		if ansi.Strip(part) == "" {
			continue
		}
		prefix := styles.FindString(part)
		if !strings.Contains(prefix, "48;2;31;58;95") || !strings.Contains(prefix, "[1;") {
			t.Errorf("missing selection before %q in %q", ansi.Strip(part), line)
		}
	}
}

func TestSelectedRowMonochrome(t *testing.T) {
	m := newTheme(func(k string) string {
		if k == "NO_COLOR" {
			return "1"
		}
		return env(k)
	})
	if got := m.selectLine("A\x1b[0mB\x1b[mC"); got != "\x1b[1;7mABC\x1b[0m" {
		t.Fatalf("%q", got)
	}
}

// Endpoint names keep at least 20 cells at the standard size.
func TestStandardEndpointNameWidth(t *testing.T) {
	for _, locale := range i18n.Locales {
		m := fixture(t, locale, 100, 30)
		m.eps[0].Label = "Private Tokyo West"
		m.eps[1].Label = "hk.example.test"
		press(m, "3")
		if v := view(m); !strings.Contains(v, "◆ Private Tokyo West ") || !strings.Contains(v, "hk.example.test") {
			t.Fatalf("%s\n%s", locale, v)
		}
	}
}

func TestEndpointRTTUnits(t *testing.T) {
	for _, sz := range sizes {
		m := fixture(t, i18n.EnUS, sz[0], sz[1])
		m.tab = 2
		m.eps[0].RTT = 1200
		m.eps[1].RTT = 12345
		view := ansi.Strip(m.View())
		for _, want := range []string{ms(1200), ms(12345)} {
			if !strings.Contains(view, want) {
				t.Fatalf("%v missing %q\n%s", sz, want, view)
			}
		}
	}
}

func TestProbeCooldownToast(t *testing.T) {
	m := fixture(t, i18n.RuRU, 80, 24)
	for _, seconds := range []int{-1, 0, 31} {
		m.status.Probe.Cooldown = seconds
		m.Update(result{path: "probe", err: control.HTTPError(429)})
		want := m.cat.Err.Cooldown
		if seconds > 0 {
			want = fmt.Sprintf(m.cat.Endpoints.CooldownF, seconds)
		}
		if !strings.Contains(view(m), want) {
			t.Fatal(seconds, view(m))
		}
	}
}

func TestBusyErrorToast(t *testing.T) {
	m := fixture(t, i18n.ZhCN, 80, 24)
	m.Update(result{path: "service", err: control.ErrBusy})
	if !strings.Contains(view(m), m.cat.Err.Busy) {
		t.Fatal(view(m))
	}
}

func TestLingerCommandAt80Columns(t *testing.T) {
	for _, l := range i18n.Locales {
		m := fixture(t, l, 80, 24)
		m.tab = 4
		m.info = control.ServiceInfo{Manager: "systemd-user", Supported: true, Installed: true, Running: true, Linger: "no"}
		view := ansi.Strip(m.View())
		if !strings.Contains(view, fmt.Sprintf("sudo loginctl enable-linger %d", os.Getuid())) {
			t.Fatal(l, view)
		}
	}
}

func TestGeminiClipboardIndependentOfWidth(t *testing.T) {
	for _, windows := range []bool{false, true} {
		for _, sz := range sizes {
			m := fixture(t, i18n.EnUS, sz[0], sz[1])
			m.windows = windows
			m.snippet = 2
			m.Getenv = func(k string) string {
				if k == "SSH_TTY" {
					return "1"
				}
				return env(k)
			}
			var b bytes.Buffer
			m.out = &b
			view := ansi.Strip(m.View())
			if strings.Contains(view, "api_version") != (sz[0] >= 100) {
				t.Fatal(view)
			}
			press(m, "y")()
			snippet := "export GOOGLE_GEMINI_BASE_URL=https://local.example.test"
			if windows {
				snippet = "$env:GOOGLE_GEMINI_BASE_URL=\"https://local.example.test\""
			}
			snippet += "\n# api_version=\"v1\""
			if b.String() != "\x1b]52;c;"+base64.StdEncoding.EncodeToString([]byte(snippet))+"\x07" {
				t.Fatalf("%v %v: %q", windows, sz, b.String())
			}
		}
	}
}

// A wrapped check opens from the keyboard and from a click on any of its lines.
func TestDiagnosticModalFollowsWrappedCheck(t *testing.T) {
	c := control.DoctorCheck{ID: "client_env", Group: "network", Status: "warn", Code: "loopback_proxied", Params: map[string]string{"names": "HTTP_PROXY"}, Fix: "export NO_PROXY=127.0.0.1,localhost"}
	for _, locale := range i18n.Locales {
		for _, sz := range [][2]int{{60, 16}, {80, 24}} {
			m := fixture(t, locale, sz[0], sz[1])
			m.report = control.DoctorReport{Mode: "offline", GeneratedAt: fixed, Checks: []control.DoctorCheck{c, {ID: "control", Group: "local", Status: "ok", Code: "not_running"}}}
			if press(m, "6"); sz[1] == 16 {
				press(m, "end", "enter")
			} else {
				click(t, m, "export NO_PROXY")
				// Every line of the selected check is highlighted.
				if v := view(m); !strings.Contains(v, "▸ ! ") || !strings.Contains(v, "▸     "+m.cat.Diag.Fix) {
					t.Fatal(v)
				}
				click(t, m, "export NO_PROXY")
			}
			got := popup(m.View(), m.cat.DoctorTitle(c.ID))
			for _, want := range []string{"! " + m.cat.DoctorStatus(c.Status), m.cat.DoctorGroup("network"), m.cat.DoctorMessage(c.Code, c.Params), m.cat.Diag.Fix + ":", c.Fix} {
				if !strings.Contains(got, compact(want)) {
					t.Fatalf("%s %v missing %q\n%s", locale, sz, want, view(m))
				}
			}
		}
	}
}

func TestWaterfallNotesOutsideBars(t *testing.T) {
	for _, l := range i18n.Locales {
		for _, sz := range [][2]int{{80, 24}, {150, 40}} {
			m := fixture(t, l, sz[0], sz[1])
			m.tab = 1
			m.requests[0] = control.Request{ID: 1, Done: true, Reused: true, Head: 17, Duration: 17, Bytes: 63}
			view := ansi.Strip(m.View())
			axis, rows := 0, 0
			for _, line := range strings.Split(view, "\n") {
				_, rest, ok := strings.Cut(line, "▕")
				if !ok {
					continue
				}
				bar, after, ok := strings.Cut(rest, "▏")
				if rows == 0 {
					axis = width(bar)
				}
				if !ok || axis < 6 || width(bar) != axis || strings.Trim(bar, " █▒") != "" {
					t.Fatalf("%s %v bad bar %q", l, sz, line)
				}
				if rows == 0 && !strings.Contains(after, "0 ms  "+m.cat.Activity.ReusedConn) {
					t.Fatalf("%s %v misplaced note %q", l, sz, line)
				}
				rows++
			}
			if rows != 4 {
				t.Fatalf("%s %v: %d bars\n%s", l, sz, rows, view)
			}
		}
	}
}

func TestEndpointSingleLineWide(t *testing.T) {
	for _, l := range i18n.Locales {
		for _, w := range []int{140, 150, 160, 173, 174, 190} {
			m := fixture(t, l, w, 40)
			m.tab = 2
			m.eps[0].History = []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
			view := m.View()
			frameCheck(t, view, w, 40)
			zonesCheck(t, m)
			if len(m.tables) != len(m.eps)+1 {
				t.Fatalf("%s %d expected one header and one line per endpoint", l, w)
			}
			header := m.tables[0]
			if len(header.cells) != choose(w >= 174, 14, 11) || strings.TrimSpace(header.cells[10]) != m.cat.Endpoints.ColTrend {
				t.Fatal(l, w, header)
			}
			lines := strings.Split(ansi.Strip(view), "\n")
			for i, r := range m.tables[1:] {
				if r.y != header.y+i+1 || len(r.cells) != len(header.cells) {
					t.Fatal(l, w, r)
				}
				for j, x := range header.offsets {
					start := header.x + x
					if ansi.Cut(lines[r.y], start, start+width(header.cells[j])) != ansi.Strip(r.cells[j]) {
						t.Fatal(l, w, i, j)
					}
				}
				if i == 0 && (width(r.cells[10]) < 10 || !strings.HasSuffix(r.cells[10], "█")) {
					t.Fatal(l, w, r.cells[10])
				}
				if w >= 174 {
					for j, est := range m.eps[i].Estimate {
						if strings.TrimSpace(r.cells[11+j]) != ms(int64(est)) {
							t.Fatal(l, w, r)
						}
					}
				}
			}
			if !strings.Contains(ansi.Strip(view), m.cat.Endpoints.Estimate) {
				t.Fatal("missing pinned estimates", l, w)
			}
		}
	}
}

func TestLockedLanguageMatchesActiveLocale(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	m.Getenv = func(k string) string {
		if k == "OMGVELA_LANG" {
			return "ru-RU"
		}
		return env(k)
	}
	m.locale()
	press(m, "4")
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "Русский") || !strings.Contains(view, "OMGVELA_LANG") || strings.Contains(view, "English") || *m.status.Settings.Language != "en_US" {
		t.Fatal(view)
	}
}

// Wrapped bundle lists stay in one column after their label.
func TestDiagnosticBundleIndent(t *testing.T) {
	for _, l := range i18n.Locales {
		for _, sz := range [][2]int{{80, 24}, {150, 40}} {
			m := fixture(t, l, sz[0], sz[1])
			press(m, "6")
			c := m.cat.Diag
			lines := strings.Split(view(m), "\n")
			for _, item := range [][2]string{{c.Includes, c.IncludesList}, {c.Excludes, c.ExcludesList}} {
				y := slices.IndexFunc(lines, func(s string) bool { return strings.Contains(s, "│ "+item[0]+" ") })
				if y < 0 {
					t.Fatal(l, sz, item[0], view(m))
				}
				border := width(lines[y][:strings.Index(lines[y], "│ "+item[0])])
				after := lines[y][strings.Index(lines[y], item[0])+len(item[0]):]
				x := border + 2 + width(item[0]) + len(after) - len(strings.TrimLeft(after, " "))
				var got strings.Builder
				for j, s := range lines[y:] {
					if j > 0 && strings.TrimSpace(ansi.Cut(s, border+1, x)) != "" {
						break
					}
					got.WriteString(strings.TrimRight(ansi.Cut(s, x, width(s)), " │") + " ")
				}
				if compact(got.String()) != compact(item[1]) {
					t.Fatalf("%s %v %s: %q\n%s", l, sz, item[0], got.String(), view(m))
				}
			}
		}
	}
}

func TestEmptyServicePath(t *testing.T) {
	for _, l := range i18n.Locales {
		m := fixture(t, l, 80, 24)
		m.tab = 4
		m.Foreground = true
		if view := ansi.Strip(m.View()); !strings.Contains(view, m.cat.Service.Path+"  —") {
			t.Fatal(l, view)
		}
	}
}

// popup returns the text inside the card titled title, without borders and
// whitespace so wrapped lines compare as one string, or "" when no such card
// is on screen.
func popup(view, title string) string {
	var b strings.Builder
	left, right := -1, -1
	for _, line := range strings.Split(ansi.Strip(view), "\n") {
		if left < 0 {
			if i := strings.Index(line, "╭─ "+title); i >= 0 {
				left = width(line[:i])
				right = left + width(line[i:i+strings.Index(line[i:], "╮")])
			}
			continue
		}
		if strings.HasPrefix(ansi.Cut(line, left, left+1), "╰") {
			break
		}
		b.WriteString(ansi.Cut(line, left+1, right))
	}
	return compact(b.String())
}

func compact(s string) string { return strings.Join(strings.Fields(s), "") }

func TestHelpFitsSmallScreens(t *testing.T) {
	for _, l := range i18n.Locales {
		for h := 16; h <= 20; h++ {
			m := fixture(t, l, 60, h)
			press(m, "4", "?")
			got, c := popup(m.View(), m.cat.Modal.HelpTitle), m.cat
			for _, want := range []string{c.Tabs[0], c.Tabs[1], c.Tabs[2], c.Tabs[4], c.Tabs[5], c.Modal.MouseHint, "M " + c.Keys.Mouse, c.Modal.SelectHint} {
				if !strings.Contains(got, compact(want)) {
					t.Errorf("%s 60x%d: help lost %q\n%s", l, h, want, ansi.Strip(m.View()))
				}
			}
		}
	}
}
