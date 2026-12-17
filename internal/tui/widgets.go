package tui

import (
	"math"
	"slices"
	"strings"
)

func (t theme) card(title string, w int, body ...string) []string {
	label := ""
	if title != "" {
		label = " " + t.accent.Render(title) + " "
	}
	label = fit(label, min(w-3, width(label)))
	v := t.border.Render(t.g("│"))
	rule := func(n int) string { return strings.Repeat(t.g("─"), max(0, n)) }
	out := []string{t.border.Render(t.g("╭─")) + label + t.border.Render(rule(w-3-width(label))+t.g("╮"))}
	for _, s := range body {
		out = append(out, v+" "+fit(s, w-4)+" "+v)
	}
	return append(out, t.border.Render(t.g("╰")+rule(w-2)+t.g("╯")))
}

func (t theme) spark(a []float64) string {
	if len(a) == 0 {
		return ""
	}
	lo, hi := slices.Min(a), slices.Max(a)
	scale := []rune(choose(t.ascii, "_.-=#", "▁▂▃▄▅▆▇█"))
	var b strings.Builder
	for _, n := range a {
		b.WriteRune(scale[int(math.Round((n-lo)/max(.0001, hi-lo)*float64(len(scale)-1)))])
	}
	return b.String()
}

func (t theme) bar(v, total float64, n int, empty string) string {
	k := clamp(int(math.Round(v/max(.001, total)*float64(n))), 0, n)
	return strings.Repeat(t.g("█"), k) + strings.Repeat(t.g(empty), n-k)
}

// probeBar bounces a short highlight until the first percentage arrives.
func (m *Model) probeBar(pct, n int) string {
	if n < 2 {
		return ""
	}
	offset, filled := 0, clamp((pct*n+50)/100, 1, n)
	if pct == 0 {
		filled = min(4, n-1)
		span := n - filled
		offset = m.frameID % (2 * span)
		offset = min(offset, 2*span-offset)
	}
	empty := func(k int) string { return m.muted.Render(strings.Repeat(m.g("░"), k)) }
	full := choose(m.ascii, "=", m.g("█"))
	return empty(offset) + m.accent.Render(strings.Repeat(full, filled)) + empty(n-offset-filled)
}

func (m *Model) rowLine(s string, selected bool) string {
	if selected {
		return m.selectLine(m.g("▸ ") + s)
	}
	return "  " + s
}

type tableRow struct {
	offsets []int
	cells   []string
	y, x    int
	header  bool
}

func (m *Model) table(x, y int, header bool, widths []int, values ...string) string {
	r := tableRow{x: x, y: y, header: header}
	var b strings.Builder
	off := 0
	for i, w := range widths {
		if i > 0 {
			b.WriteByte(' ')
			off++
		}
		v := fit(m.g(values[i]), w)
		r.cells = append(r.cells, v)
		r.offsets = append(r.offsets, off)
		b.WriteString(v)
		off += w
	}
	m.tables = append(m.tables, r)
	if header {
		return m.muted.Render(b.String())
	}
	return b.String()
}
