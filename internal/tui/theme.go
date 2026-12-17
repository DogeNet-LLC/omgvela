package tui

import (
	"runtime"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type theme struct {
	ascii, plain                                                               bool
	text, muted, faint, border, accent, pill, ok, warn, bad, private, selected lipgloss.Style
}

func newTheme(get func(string) string) theme {
	t := theme{ascii: get("OMGVELA_ASCII") == "1" || get("TERM") == "linux" || get("TERM") == "dumb", plain: get("NO_COLOR") != "" || get("TERM") == "dumb"}
	if runtime.GOOS != "windows" {
		for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
			if s := get(k); s != "" {
				t.ascii = t.ascii || !strings.Contains(strings.ReplaceAll(strings.ToLower(s), "-", ""), "utf8")
				break
			}
		}
	}
	color := func(a, b string) lipgloss.AdaptiveColor { return lipgloss.AdaptiveColor{Light: "#" + a, Dark: "#" + b} }
	fg := func(a, b string) lipgloss.Style {
		s := lipgloss.NewStyle()
		if !t.plain {
			s = s.Foreground(color(a, b))
		}
		return s
	}
	t.text = fg("1F2328", "E6EDF3")
	t.muted = fg("656D76", "8B949E")
	t.faint = fg("8C959F", "6E7681").Faint(true)
	t.border = fg("D0D7DE", "30363D")
	t.accent = fg("0969DA", "58C7F3").Bold(true)
	t.ok = fg("1A7F37", "3FB950")
	t.warn = fg("9A6700", "D29922")
	t.bad = fg("CF222E", "F85149")
	t.private = fg("8250DF", "BC8CFF")
	t.pill = fg("FFFFFF", "0D1117").Bold(true)
	t.selected = t.text.Bold(true)
	if !t.plain {
		t.selected = t.selected.Background(color("DDF4FF", "1F3A5F"))
		t.pill = t.pill.Background(color("0969DA", "58C7F3"))
	}
	return t
}

var asciiGlyphs = strings.NewReplacer(
	"◈", "*", "◆", "#", "★", "*", "✓", "+", "✗", "x",
	"●", "*", "◐", "~", "○", "o", "▸", ">", "◀", "<",
	"▶", ">", "█", "#", "▒", "=", "░", "-", "▁", ".",
	"╭", "+", "╮", "+", "╰", "+", "╯", "+", "─", "-",
	"│", "|", "…", "..", "→", "->", "←", "<", "↑", "^",
	"↓", "v", "·", ".", "—", "-", "–", "-", "≥", ">",
	"×", "x", "•", "*", "▏", "|", "▕", "|", "▾", "v",
)

func (t theme) g(s string) string {
	if t.ascii {
		return asciiGlyphs.Replace(s)
	}
	return s
}

func (t theme) selectLine(s string) string {
	if t.plain {
		return "\x1b[1;7m" + ansi.Strip(s) + "\x1b[0m"
	}
	// Derive the opening SGR from the active profile and palette. A cell's
	// reset must restore the row style before the next printable character.
	open, close, _ := strings.Cut(t.selected.Render("x"), "x")
	s = strings.ReplaceAll(s, "\x1b[0m", "\x1b[0m"+open)
	s = strings.ReplaceAll(s, "\x1b[m", "\x1b[m"+open)
	return open + s + close
}

func (t theme) metric(v, good, warn float64) lipgloss.Style {
	if v < good {
		return t.ok
	}
	if v < warn {
		return t.warn
	}
	return t.bad
}

func (t theme) throughput(mbps float64) lipgloss.Style {
	if mbps >= 20 {
		return t.ok
	}
	if mbps >= 5 {
		return t.warn
	}
	return t.bad
}

func (t theme) spinner(frame int) string {
	a := []rune(choose(t.ascii, "|/-\\", "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"))
	return string(a[frame%len(a)])
}
