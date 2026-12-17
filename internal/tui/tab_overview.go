package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

func (m *Model) overviewKey(k string) tea.Cmd {
	switch k {
	case "s", "right", "left":
		m.snippet = next(m.snippet, 5, choose(k == "left", -1, 1))
	case "c":
		return m.copyText(clean(m.status.BaseURL))
	case "y":
		_, s := m.snippetText()
		return m.copyText(s)
	}
	return nil
}

func (m *Model) connection(w, x, y int, title string) []string {
	name, text := m.snippetText()
	items := strings.Split(text, "\n")
	if !m.standard() {
		items = items[:1]
	}
	label := fmt.Sprintf("[s] %d/5", m.snippet+1)
	copy := "[c] " + m.cat.Keys.CopyURL
	url := clean(m.status.BaseURL)
	if width(url+copy+label)+3 > w-4 {
		copy = "[c]"
	}
	hints := copy + "  " + label
	start := x + w - 2 - width(hints)
	m.zone(start, y+1, width(copy), m.pressing("c"))
	m.zone(start+width(copy)+2, y+1, width(label), m.pressing("s"))
	body := []string{spread(m.accent.Render(url), hints, w-4)}
	if m.snippet == 4 && m.standard() {
		name += " ~/.codex/config.toml"
	}
	for i, v := range items {
		if i == 0 {
			v = name + m.g(" ▸ ") + v
		}
		body = append(body, v)
		m.zone(x+2, y+2+i, w-4, m.pressing("y"))
	}
	return m.card(title, w, body...)
}

func (m *Model) ep(id string) control.Endpoint {
	for _, e := range m.eps {
		if e.ID == id {
			return e
		}
	}
	return control.Endpoint{Label: id}
}

func (m *Model) name(e control.Endpoint) string {
	s := clean(e.Label)
	if s == "" {
		s = clean(e.ID)
	}
	if e.Private {
		return m.private.Render(m.g("◆ ")) + s
	}
	return s
}

func (m *Model) overview(w, h int) []string {
	c, s := m.cat.Overview, m.status
	full := w
	if m.wide() {
		w = w * 60 / 100
	}
	out := m.connection(w, 0, m.top, c.CardConnection)
	best, top := control.Endpoint{}, control.Endpoint{}
	for _, ep := range m.eps {
		if ep.Breaker == control.BreakerClosed && ep.RTT > 0 && (best.RTT == 0 || ep.RTT < best.RTT) {
			best = ep
		}
		if ep.Upload > top.Upload {
			top = ep
		}
	}
	success := "—"
	if s.Total > 0 {
		success = pct(1 - float64(s.Failed)/float64(s.Total))
	}
	rtt, up := "—", "—"
	if best.RTT > 0 {
		rtt = m.metric(best.RTT, 100, 250).Render(fmt.Sprintf("%.0f ms", best.RTT))
		a := best.History
		rtt += " " + m.spark(a[max(0, len(a)-8):])
	}
	if top.Upload > 0 {
		up = m.throughput(top.Upload).Render(fmt.Sprintf("%.1f Mbps", top.Upload))
	}
	labels := []string{c.KPIActive, c.KPIRequests, c.KPIBestRTT, c.KPITopUpload}
	values := []string{fmt.Sprintf("%d HTTP · %d WS", s.Active-int64(s.Tunnels), s.Tunnels), fmt.Sprintf("%d · %s", s.Total, success), rtt, up}
	notes := []string{"", fmt.Sprintf(c.KPIFailedF, s.Failed), m.name(best), m.name(top)}
	cols := choose(w < 72, 2, 4)
	for i := 0; i < 4; i += cols {
		var cards []string
		for j := 0; j < cols; j++ {
			k := i + j
			cw := (w+1)/cols - 1
			if j == cols-1 {
				cw = w - j*(cw+1)
			}
			lines := []string{values[k]}
			if m.standard() {
				lines = append(lines, m.muted.Render(notes[k]))
			}
			v := m.card(labels[k], cw, lines...)
			if j == 0 {
				cards = v
			} else {
				cards = beside(cards, v, width(cards[0]))
			}
		}
		out = append(out, cards...)
	}
	// Reserve space for the provisional badge only while a primary needs it.
	estW := 8
	for _, id := range s.Primaries {
		if id != "" && m.ep(id).Provisional {
			estW = 8 + width(c.Provisional)
		}
	}
	colsW := []int{14, w - 4 - 14 - estW - 8 - 16 - 4, estW, 8, 16}
	if w < 72 {
		colsW = []int{12, w - 29, 11}
	}
	tableY := m.top + len(out) + 1
	table := func(head bool, v ...string) string {
		line := m.table(2, tableY, head, colsW, v...)
		tableY++
		return line
	}
	rows := []string{table(true, c.ColSize, c.ColPrimary, c.ColEstimate, c.ColSince, c.ColReason)}
	for i, id := range s.Primaries {
		label, est, age, reason := m.bad.Render(c.NoRoute), "—", "—", "—"
		if id != "" {
			e := m.ep(id)
			label = m.name(e)
			est = ms(int64(e.Estimate[i]))
			if e.Provisional {
				est += " " + m.muted.Render(c.Provisional)
			}
			if m.standard() {
				n := 0
				for _, ep := range m.eps {
					if strings.Contains(ep.Pool, string("SML"[i])) {
						n++
					}
				}
				label += fmt.Sprintf(" (%d)", n)
			}
		}
		if i < len(s.Switches) && !s.Switches[i].At.IsZero() {
			sw := s.Switches[i]
			age = dur(m.now().Sub(sw.At))
			reason = clean(m.cat.SwitchReason(sw.Reason))
		}
		rows = append(rows, table(false, string("SML"[i])+" "+m.cat.Bucket(string("SML"[i])), label, est, age, reason))
	}
	out = append(out, m.card(c.CardRouting, w, rows...)...)
	key := clean(m.cat.Verification(string(s.Key.Verification)))
	if s.Key.State == control.KeyUnset || key == "" {
		key = m.cat.Settings.KeyUnset
	}
	foot := " " + c.FootKey + " " + key + " · " + fmt.Sprintf(c.PrivateCountF, s.Key.PrivateEndpoints) + "   " + c.FootListening + " " + clean(strings.Join(s.Listeners, ", ")) + "   " + c.FootConfig + " " + m.age()
	out = append(out, "")
	if width(foot) > w {
		config := "   " + c.FootConfig + " " + m.age()
		foot = strings.TrimSuffix(foot, config) + "\n " + strings.TrimSpace(config)
	}
	out = append(out, wrap(foot, w)...)
	if m.standard() && len(out)+2 <= h {
		out = append(out, m.muted.Render(" "+c.HintBaseURL), m.muted.Render(" "+c.HintKey))
	}
	if !m.wide() {
		return out
	}
	right := full - w - 1
	a := slices.Clone(m.eps)
	slices.SortStableFunc(a, func(x, y control.Endpoint) int { return cmp.Compare(x.Estimate[1], y.Estimate[1]) })
	var small []string
	for _, e := range a[:min(len(a), 5)] {
		small = append(small, spread(m.name(e), fmt.Sprintf("%.0f ms   %.1f Mbps", e.RTT, e.Upload), right-4))
	}
	pane := m.card(m.cat.Tabs[2], right, small...)
	pane = append(pane, m.eventLines(m.events, right, 8)...)
	return beside(out, pane, w)
}
