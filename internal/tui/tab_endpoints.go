package tui

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

func (m *Model) sorted() ([]control.Endpoint, int) {
	a := m.eps
	if m.sortBy != 0 {
		a = slices.Clone(a)
		slices.SortStableFunc(a, func(x, y control.Endpoint) int {
			switch m.sortBy {
			case 1:
				return cmp.Compare(choose(x.RTT == 0, 1e12, x.RTT), choose(y.RTT == 0, 1e12, y.RTT))
			case 2:
				return cmp.Compare(y.Upload, x.Upload)
			}
			return cmp.Compare(x.Failures, y.Failures)
		})
	}
	for i, v := range a {
		if v.ID == m.endpointID {
			return a, i
		}
	}
	return a, 0
}

func (m *Model) endpointKey(k string) tea.Cmd {
	a, i := m.sorted()
	if len(a) > 0 {
		m.endpointID = a[i].ID
	}
	switch k {
	case "left", "right":
		m.sortBy = next(m.sortBy, 4, choose(k == "left", -1, 1))
	case "enter", " ":
		m.detail = !m.detail
	case "r":
		if len(a) > 0 {
			return m.probe(control.Probe{Scope: control.ProbeEndpoint, ID: a[i].ID})
		}
	case "R":
		return m.probe(control.Probe{Scope: control.ProbeAll})
	}
	return nil
}

func (m *Model) epDetail(e control.Endpoint, w int) []string {
	c := m.cat.Endpoints
	meta := fmt.Sprintf("%s · %s ×%d · %s", clean(e.Region), c.Weight, e.Weight, choose(e.Private, c.Private, c.Public))
	probed := c.NotProbed
	if !e.LastProbe.IsZero() {
		probed = c.Probed + " " + e.LastProbe.Local().Format("15:04:05")
	}
	var estimates [3]string
	for i, t := range e.Estimate {
		estimates[i] = string("SML"[i]) + " " + strings.ReplaceAll(ms(int64(t)), " ", "")
	}
	body := wrap(meta+" · "+probed, w-4)
	if len(e.History) > 0 {
		a := e.History
		s := c.Trend + " " + m.accent.Render(m.spark(a)) + "  " + fmt.Sprintf(c.TrendRangeF, fmt.Sprintf("%.0f", slices.Min(a)), fmt.Sprintf("%.0f ms", slices.Max(a)), len(a))
		body = append(body, wrap(s, w-4)...)
	}
	est := strings.Join(estimates[:], "  ")
	if width(c.Estimate+"  "+est) <= w-4 {
		est = c.Estimate + "  " + est
	} else {
		body = append(body, c.Estimate)
	}
	body = append(body, est)
	body = append(body, wrap(c.Formula, w-4)...)
	if e.Breaker == control.BreakerOpen {
		body = append(body, m.warn.Render(fmt.Sprintf(c.RetryInF, fmt.Sprint(e.RetryIn)+"s")))
	}
	return m.card(clean(e.ID), w, body...)
}

func (m *Model) endpoints(w, h int) []string {
	a, pos := m.sorted()
	c, p := m.cat.Endpoints, m.status.Probe
	sort := fmt.Sprintf(c.SortF, []string{c.SortDefault, c.ColRTT, "Mbps", c.ColFail}[m.sortBy])
	left := w
	if m.wide() {
		left -= 41
	}
	banner := ""
	if p.Active {
		phase := clean(m.cat.Phase(p.Phase))
		label := fmt.Sprintf(c.ProbingF, phase, p.Completed, p.Total)
		pct := p.PhasePercent()
		percent := fmt.Sprintf("%3d%%", pct)
		// Leave space for the sort control even on the smallest dashboard.
		available := left - width(sort) - width(percent) - 7
		if width(label)+14 > available {
			label = fmt.Sprintf("%s %d/%d", phase, p.Completed, p.Total)
		}
		n := clamp(available-width(label), 4, 14)
		banner = m.spinner(m.frameID) + " " + label + " " + m.probeBar(pct, n) + " " + percent
	} else if p.Pending {
		banner = c.Queued
	}
	out := []string{spread(" "+banner, sort, left)}
	headers := []string{c.ColEndpoint, c.ColRTT, "Mbps", c.ColStall, c.ColFail, c.ColState, c.ColPrimary}
	cols := []int{0, 7, 7, max(5, width(c.ColStall)), max(5, width(c.ColFail)), 10, 5}
	if m.standard() {
		headers = append(headers, c.ColRegion, c.ColWeight, c.ColProbed)
		cols = append(cols, 10, max(6, width(c.ColWeight)), 8)
	}
	cols[0] = left - len(cols) - 1
	for _, v := range cols[1:] {
		cols[0] -= v
	}
	// Keep estimates in the pinned detail pane until they fit inline.
	inlineEstimates := m.wide() && left >= 132
	trendWidth := 0
	if m.wide() {
		if inlineEstimates {
			cols[0] -= 3 * (7 + 1)
		}
		trendWidth = clamp(cols[0]-21, 10, 16)
		cols[0] -= trendWidth + 1
		headers = append(headers, c.ColTrend)
		cols = append(cols, trendWidth)
		if inlineEstimates {
			headers = append(headers, "S", "M", "L")
			cols = append(cols, 7, 7, 7)
		}
	}
	// Reserve 20 cells for names before spending 12 cells on metric bars.
	bar := !m.wide() && left >= 78 && (!m.standard() || cols[0] >= 32)
	if bar {
		cols[0] -= 12
		cols[1] += 6
		cols[2] += 6
	}
	out = append(out, "  "+m.table(2, m.top+1, true, cols, headers...))
	if len(a) == 0 {
		return append(out, " "+c.Empty)
	}
	var detail []string
	if m.detail || m.wide() {
		detail = m.epDetail(a[pos], choose(m.wide(), 40, w))
	}
	n := h - len(out)
	if !m.wide() {
		n = max(1, n-len(detail))
	}
	start := max(0, pos-n+1)
	end := min(len(a), start+n)
	var rmax, umax float64
	for _, ep := range a[start:end] {
		rmax = max(rmax, ep.RTT)
		umax = max(umax, ep.Upload)
	}
	for i := start; i < end; i++ {
		ep := a[i]
		rtt, up, primary := "—", "—", ""
		if ep.RTT > 0 {
			rtt = ms(int64(math.Round(ep.RTT)))
			if bar && width(rtt) < cols[1]-1 {
				labelWidth := max(6, width(rtt))
				rtt = fit(rtt, labelWidth) + " " + m.bar(ep.RTT, rmax, cols[1]-labelWidth-1, "▁")
			}
			rtt = m.metric(ep.RTT, 100, 250).Render(rtt)
		}
		if ep.Upload > 0 {
			up = fmt.Sprintf("%.1f", ep.Upload)
			if bar {
				up = fit(up, 6) + " " + m.bar(ep.Upload, umax, 6, "▁")
			}
			up = m.throughput(ep.Upload).Render(up)
		}
		if ep.Primary != "" {
			primary = m.accent.Render(m.g("★ ") + clean(ep.Primary))
		}
		state := clean(m.cat.Breaker(string(ep.Breaker)))
		switch ep.Breaker {
		case control.BreakerClosed:
			state = m.ok.Render(m.g("● ") + state)
		case control.BreakerOpen:
			state = m.bad.Render(m.g("○ ") + state)
		default:
			state = m.warn.Render(m.g("◐ ") + state)
		}
		values := []string{m.name(ep), rtt, up, m.metric(ep.Stall, .01, .05).Render(pct(ep.Stall)), m.metric(ep.Failures, 1e-10, .05).Render(pct(ep.Failures)), state, primary}
		if m.standard() {
			probed := "—"
			if !ep.LastProbe.IsZero() {
				probed = ep.LastProbe.Local().Format("15:04:05")
			}
			values = append(values, clean(ep.Region), fmt.Sprint(ep.Weight), probed)
		}
		if trendWidth > 0 {
			history := ep.History
			values = append(values, m.spark(history[max(0, len(history)-trendWidth):]))
		}
		if inlineEstimates {
			for _, estimate := range ep.Estimate {
				values = append(values, ms(int64(estimate)))
			}
		}
		y := m.top + len(out)
		line := m.table(2, y, false, cols, values...)
		out = append(out, m.rowLine(line, i == pos))
		m.zone(0, y, left, m.clickRow(i))
		if i == pos && !m.wide() {
			out = append(out, detail...)
		}
	}
	if m.wide() {
		return beside(out, detail, left)
	}
	return out
}
