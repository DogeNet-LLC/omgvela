package tui

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

func (m *Model) activityKey(k string) tea.Cmd {
	switch k {
	case "left", "right":
		m.filter = next(m.filter, 3, choose(k == "left", -1, 1))
		m.requestID = 0
	case "/":
		m.searching = true
	case "p":
		m.paused = !m.paused
		if m.paused {
			m.frozen = slices.Clone(m.requests)
			m.frozenEvents = slices.Clone(m.events)
		} else {
			m.frozen = nil
			m.frozenEvents = nil
		}
	case "enter", " ":
		if a, i := m.filtered(); len(a) > 0 {
			m.requestID = a[i].ID
			m.modal = &modal{view: func(inner int) (string, []string) {
				if a, i := m.filtered(); len(a) > 0 {
					return m.water(a[i], inner+4)
				}
				return "", nil
			}, key: m.dismiss}
		}
	}
	return nil
}

func (m *Model) filtered() ([]control.Request, int) {
	a := choose(m.paused, m.frozen, m.requests)
	if m.filter == 0 && m.query == "" {
		for i, q := range a {
			if q.ID == m.requestID {
				return a, i
			}
		}
		return a, 0
	}
	var out []control.Request
	pos := 0
	for _, q := range a {
		if m.filter == 1 && !(q.Status >= 400 || q.Status == 0 && q.Done || q.ErrorCode != "") || m.filter == 2 && !q.Stream {
			continue
		}
		if m.query != "" && !strings.Contains(strings.ToLower(clean(q.Path+" "+q.Endpoint+" "+q.Method+" "+strconv.Itoa(q.Status)+" "+m.ep(q.Endpoint).Label)), strings.ToLower(m.query)) {
			continue
		}
		if m.requestID == q.ID {
			pos = len(out)
		}
		out = append(out, q)
	}
	return out, pos
}

func (m *Model) eventList() []control.Event { return choose(m.paused, m.frozenEvents, m.events) }

// eventText words e in the dashboard's language, or shows its message when
// the code is unknown.
func (m *Model) eventText(e control.Event) string {
	p := e.Params
	switch _, known := m.cat.Enum.Event[e.Code]; {
	case known:
		return clean(m.cat.Event(e.Code, p))
	case e.Code == "switch.route":
		return clean(p["bucket"] + " " + p["from"] + " → " + p["to"] + "  " + m.cat.SwitchReason(p["reason"]))
	case e.Code == "update.available":
		return m.cat.Chrome.AlertUpdate
	}
	return clean(e.Message)
}

func (m *Model) eventLines(a []control.Event, w, n int) []string {
	out := []string{m.accent.Render(" " + m.cat.Activity.Events)}
	for _, e := range a {
		if len(out) > n {
			break
		}
		out = append(out, fit("  "+e.Time.Local().Format("15:04:05")+"  "+fit(clean(m.cat.EventKind(e.Kind)), 8)+"  "+m.eventText(e), w))
	}
	if len(out) == 1 && n > 0 {
		out = append(out, " "+m.cat.Activity.NoEvents)
	}
	return out
}

func stream(q control.Request) string {
	if q.Status == 101 {
		return "WS"
	}
	if q.Stream {
		return "SSE"
	}
	return ""
}

func (m *Model) elapsed(q control.Request) int64 {
	if q.Done || q.Start.IsZero() {
		return q.Duration
	}
	return max(q.Head, m.now().Sub(q.Start).Milliseconds())
}

func waterfall(n int, q control.Request) [4]int {
	at := func(v int64) int {
		return clamp(int(math.Round(float64(n)*float64(v)/float64(max(1, q.Duration)))), 0, n)
	}
	a := at(q.Connect)
	b := max(a, at(q.Connect+q.Upload))
	c := max(b, at(q.Head))
	d := clamp(at(q.Head-q.Gateway), b, c)
	return [4]int{a, b - a, c - d, d - b}
}

// water returns the title and rows of the waterfall card for one request.
func (m *Model) water(q control.Request, w int) (string, []string) {
	c := m.cat.Activity
	prefix := fmt.Sprintf("#%d %s ", q.ID, clean(q.Method))
	suffix := fmt.Sprintf(" · %d %s %s %s", q.Status, stream(q), clean(q.Bucket), clean(m.cat.RouteReason(q.RouteReason)))
	if q.ErrorCode != "" {
		suffix += " " + m.bad.Render(clean(m.cat.RequestError(q.ErrorCode)))
	}
	path := clean(q.Path)
	title := prefix + fit(path, min(width(path), w-5-width(prefix+suffix))) + suffix
	q.Duration = m.elapsed(q)
	notes := []string{choose(q.Reused, c.ReusedConn, c.NewConn), "", fmt.Sprintf(c.HeadF, ms(q.Head)), size(q.Bytes)}
	noteW := 0
	for _, note := range notes {
		noteW = max(noteW, width(note))
	}
	noteW = min(noteW, max(12, (w-24)/2))
	// Card edges, label, bar delimiters, time and spacing cost 25 cells.
	axis := max(6, w-25-noteW)
	a := waterfall(axis, q)
	bars := func(start, n, light int) string {
		return m.g("▕") + fit(spaces(start)+m.accent.Render(strings.Repeat(m.g("█"), n))+m.muted.Render(strings.Repeat(m.g("▒"), light)), axis) + m.g("▏")
	}
	labels := []string{c.RowConnect, c.RowUpload, c.RowGateway, c.RowTotal}
	times := []int64{q.Connect, q.Upload, max(0, q.Head-q.Connect-q.Upload), q.Duration}
	lines := []string{}
	for i, bar := range []string{bars(0, a[0], 0), bars(a[0], a[1], 0), bars(a[0]+a[1], a[2], a[3]), bars(0, axis, 0)} {
		line := fit(labels[i], 8) + " " + bar + " " + cell(ms(times[i]), 7, true)
		line += "  " + fit(notes[i], noteW)
		lines = append(lines, line)
	}
	if m.wide() {
		lines = append(lines, "", m.name(m.ep(q.Endpoint)), clean(m.cat.RouteReason(q.RouteReason)), m.bad.Render(clean(m.cat.RequestError(q.ErrorCode))))
	}
	return title, lines
}

func (m *Model) activity(w, h int) []string {
	c := m.cat.Activity
	a, pos := m.filtered()
	left := w
	if m.wide() {
		left = w * 58 / 100
	}
	tools := ""
	for i, name := range []string{c.FilterAll, c.FilterErrors, c.FilterStream} {
		v := " " + name + " "
		if m.filter == i {
			v = m.pill.Render("[" + name + "]")
		}
		m.zone(width(tools), m.top, width(v), func() tea.Cmd { m.filter, m.requestID = i, 0; return nil })
		tools += v + " "
	}
	search := "/ " + c.Search
	if m.query != "" || m.searching {
		search = "/ " + m.query + choose(m.searching, "▏", "")
	}
	m.zone(width(tools), m.top, min(width(search), w-width(tools)), func() tea.Cmd { m.searching = true; return nil })
	tools += search
	count := len(choose(m.paused, m.frozen, m.requests))
	out := []string{spread(tools, fmt.Sprintf(c.CountF, len(a), count)+"  "+choose(m.paused, "◐ "+c.Paused, "● "+c.Live), left)}
	cols := []int{3, 8, left - 53, 3, 15, 8, 8}
	if m.standard() {
		cols[2] -= 11
		cols = append(cols, 8, 1)
	}
	out = append(out, "  "+m.table(2, m.top+1, true, cols, c.ColStatus, c.ColMethod, c.ColPath, "", c.ColEndpoint, c.ColTime, c.ColSize, c.ColHead, ""))
	eventH := 0
	if m.height >= 22 {
		eventH = choose(m.standard(), 6, 4)
	}
	var detail []string
	if len(a) > 0 && m.height >= 19 {
		dw := choose(m.wide(), w-left-1, w)
		title, lines := m.water(a[pos], dw)
		detail = m.card(title, dw, lines...)
	}
	rows := h - 2
	if !m.wide() {
		rows -= len(detail) + eventH
	}
	start := max(0, pos-rows+1)
	for i := start; i < min(start+rows, len(a)); i++ {
		q := a[i]
		st := strconv.Itoa(q.Status)
		d := ms(m.elapsed(q))
		if !q.Done {
			st = "···"
			d += "…"
		} else if q.Status >= 400 || q.ErrorCode != "" {
			st = m.bad.Render(st)
		}
		y := m.top + len(out)
		line := m.table(2, y, false, cols, st, clean(q.Method), clean(q.Path), stream(q), m.name(m.ep(q.Endpoint)), d, size(q.Bytes), ms(q.Head), clean(q.Bucket))
		out = append(out, m.rowLine(line, i == pos))
		m.zone(0, y, left, m.clickRow(i))
	}
	if len(a) == 0 {
		out = append(out, " "+choose(count == 0, c.Empty, c.EmptyFiltered))
	}
	out = padTo(out, rows+2)
	m.eventX, m.eventY = 0, m.top+len(out)+len(detail)
	events := m.eventList()
	events = events[min(len(events), m.eventOffset):]
	if m.wide() {
		m.eventX, m.eventY = left+1, m.top+len(detail)
		return beside(out, append(detail, m.eventLines(events, w-left-1, h-len(detail)-1)...), left)
	}
	out = append(out, detail...)
	if eventH > 0 {
		out = append(out, m.eventLines(events, w, eventH-1)...)
	}
	return out
}
