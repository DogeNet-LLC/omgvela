package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

var width = ansi.StringWidth

func spaces(n int) string { return strings.Repeat(" ", max(0, n)) }

func cell(s string, w int, right bool) string {
	if w <= 0 {
		return ""
	}
	if width(s) > w {
		s = ansi.Truncate(s, w, "…")
	}
	p := spaces(w - width(s))
	if right {
		return p + s
	}
	return s + p
}

func fit(s string, w int) string       { return cell(s, w, false) }
func spread(a, b string, w int) string { return fit(a, w-width(b)) + b }
func center(s string, w int) string    { return fit(spaces((w-width(s))/2)+s, w) }

func padTo(lines []string, h int) []string {
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines[:max(0, h)]
}

func beside(a, b []string, w int) []string {
	h := max(len(a), len(b))
	a = padTo(a, h)
	b = padTo(b, h)
	for i := range a {
		a[i] = fit(a[i], w) + " " + b[i]
	}
	return a
}

func wrap(s string, w int) []string { return strings.Split(ansi.Wrap(s, max(w, 1), ""), "\n") }
func (m *Model) rw() int            { return max(20, m.width-1) }
func (m *Model) wide() bool         { return m.width >= 140 && m.height >= 40 }
func (m *Model) standard() bool     { return m.width >= 100 && m.height >= 30 }

func (t theme) frame(lines []string, w, h int) string {
	lines = padTo(lines, h)
	for i, line := range lines {
		if t.ascii {
			line = t.g(line)
			if width(line) > w {
				line = ansi.Truncate(line, w, "..")
			}
		}
		lines[i] = fit(line, w)
	}
	return strings.Join(lines, "\n")
}

func (t theme) tooSmall(msg string, w, h int) string {
	return t.frame(append(make([]string, max(0, (h-1)/2)), center(fmt.Sprintf(msg, 60, 16), w)), w, h)
}

func (m *Model) View() string {
	m.zones = nil
	m.tables = nil
	w, h := m.rw(), m.height
	if m.width < 60 || h < 16 {
		return m.tooSmall(m.cat.Common.TooSmallF, min(w, m.width), h)
	}
	if m.welcoming {
		return m.welcome(w, h)
	}
	top := []string{m.header(w), m.tabs(w)}
	top = append(top, m.alerts(w)...)
	m.top = len(top)
	bh := h - len(top) - 2
	body := m.page().view(w, bh)
	body = padTo(body, bh)
	if m.err != nil {
		for i, s := range body {
			body[i] = m.faint.Render(ansi.Strip(s))
		}
	}
	lines := append(top, body...)
	lines = append(lines, " "+m.message, m.footer(w))
	if m.modal != nil {
		lines = m.overlay(lines, w, h)
	}
	return m.frame(lines, w, h)
}

func (t theme) splice(lines, box []string, x, y, w int) []string {
	for i, s := range lines {
		s = fit(ansi.Strip(s), w)
		if i < y || i >= y+len(box) {
			lines[i] = t.faint.Render(s)
			continue
		}
		b := box[i-y]
		end := x + width(b)
		left := fit(ansi.Cut(s, 0, x), x)
		right := cell(ansi.Cut(s, end, w), w-end, true)
		lines[i] = t.faint.Render(left) + b + t.faint.Render(right)
	}
	return lines
}
