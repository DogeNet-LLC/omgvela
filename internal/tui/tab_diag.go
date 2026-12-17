package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

func (m *Model) runDoctor() tea.Cmd {
	if m.checking {
		return nil
	}
	m.checking = true
	return func() tea.Msg { return m.Doctor(m.ctx) }
}

func (m *Model) diagKey(k string) tea.Cmd {
	switch k {
	case "t":
		return m.runDoctor()
	case "d":
		if !m.exporting {
			m.exporting = true
			return m.export
		}
	case "enter":
		if a := m.checks(); m.diagRow < len(a) {
			v := a[m.diagRow]
			m.modal = &modal{view: func(inner int) (string, []string) { return m.checkDetail(v, inner) }, key: m.dismiss}
		}
	}
	return nil
}

func (m *Model) export() tea.Msg {
	r := result{path: "diagnostics"}
	data, err := m.Client.Diagnostics(m.ctx)
	if r.err = err; err != nil {
		return r
	}
	name := "omgvela-diagnostics-" + m.now().Format("20060102-150405") + ".zip"
	for _, dir := range []string{".", os.TempDir()} {
		path := filepath.Join(dir, name)
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			r.err = e
			continue
		}
		_, e = f.Write(data)
		r.err = errors.Join(e, f.Close())
		if r.err != nil {
			os.Remove(path)
			return r
		}
		r.value = clean(path)
		r.size = int64(len(data))
		break
	}
	return r
}

func (m *Model) checkIcon(status string) string {
	switch status {
	case "ok":
		return m.ok.Render("✓")
	case "fail":
		return m.bad.Render("✗")
	case "warn":
		return m.warn.Render("!")
	default:
		return "○"
	}
}

func (m *Model) checkDetail(v control.DoctorCheck, w int) (string, []string) {
	body := wrap(m.checkIcon(v.Status)+" "+clean(m.cat.DoctorStatus(v.Status))+" · "+clean(m.cat.DoctorGroup(v.Group)), w)
	body = append(body, "")
	body = append(body, wrap(clean(m.cat.DoctorMessage(v.Code, v.Params)), w)...)
	if v.Fix != "" {
		label, command := m.cat.Diag.Fix+":", clean(v.Fix)
		body = append(body, "")
		if width(label+" "+command) <= w {
			body = append(body, label+" "+command)
		} else {
			body = append(body, label)
			body = append(body, wrap(command, w)...)
		}
	}
	return clean(m.cat.DoctorTitle(v.ID)), body
}

// checks sorts the report by group, failures first, and returns none while a run is in progress.
func (m *Model) checks() []control.DoctorCheck {
	if m.checking {
		return nil
	}
	a := slices.Clone(m.report.Checks)
	rank := func(v control.DoctorCheck) int {
		return 4*map[string]int{"local": 0, "network": 1, "account": 2, "service": 3}[v.Group] + map[string]int{"fail": 0, "warn": 1, "ok": 2, "skip": 3}[v.Status]
	}
	slices.SortStableFunc(a, func(x, y control.DoctorCheck) int { return rank(x) - rank(y) })
	return a
}

func (m *Model) diagnostics(w, h int) []string {
	c, r := m.cat.Diag, m.report
	left := choose(m.wide(), w*60/100, w)
	bw := w
	if m.wide() {
		bw = w - left - 1
	}
	rerun := "[t] " + m.cat.Keys.Rerun
	m.zone(left-width(rerun), m.top, width(rerun), m.pressing("t"))
	title := fmt.Sprintf("%s   ✓ %d  ! %d  ✗ %d", c.HealthTitle, r.OK, r.Warn, r.Fail)
	if !r.GeneratedAt.IsZero() {
		title += "    " + fmt.Sprintf(c.LastRunF, dur(m.now().Sub(r.GeneratedAt)))
	}
	out := []string{spread(title, rerun, left)}
	labelW := max(width(c.Includes), width(c.Excludes)) + 2
	list := func(label, text string) []string {
		lines := wrap(text, bw-4-labelW)
		for i, line := range lines {
			lines[i] = fit(label, labelW) + line
			label = ""
		}
		return lines
	}
	body := list(c.Includes, c.IncludesList)
	body = append(body, list(c.Excludes, c.ExcludesList)...)
	export := "[d] " + m.cat.Keys.Export + " ZIP"
	if m.exporting {
		export = m.spinner(m.frameID) + " " + c.Exporting
	}
	saved := ""
	if m.saved != "" {
		saved = size(m.bytes) + " · ✓ " + c.Scrubbed
	}
	body = append(body, spread(export, saved, bw-4))
	if m.saved != "" {
		body = append(body, m.saved)
	}
	card := m.card(c.BundleTitle, bw, body...)
	n := h - 1
	x, y := left+3, m.top+len(card)-2
	if !m.wide() {
		n -= len(card)
		x = 2
		y = m.top + h - 2
	}
	if m.saved != "" {
		y--
	}
	m.zone(x, y, width(export), m.pressing("d"))
	// Wrapped messages and fix commands select, highlight and click with their check.
	var lines []string
	var owner []int
	add := func(check int, s ...string) {
		for _, line := range s {
			lines, owner = append(lines, line), append(owner, check)
		}
	}
	if m.checking {
		add(-1, m.spinner(m.frameID)+" "+c.RunningChecks)
	} else if r.Mode == control.ModeOffline {
		add(-1, c.OfflineNote)
	}
	for j, v := range m.checks() {
		prefix := m.checkIcon(v.Status) + " " + fit(clean(m.cat.DoctorTitle(v.ID)), 20) + "  "
		for _, s := range wrap(clean(m.cat.DoctorMessage(v.Code, v.Params)), left-26) {
			add(j, prefix+s)
			prefix = spaces(24)
		}
		if v.Fix != "" {
			add(j, wrap("    "+c.Fix+"  "+clean(v.Fix), left-2)...)
		}
	}
	first := slices.Index(owner, m.diagRow)
	last := first
	for last+1 < len(owner) && owner[last+1] == m.diagRow {
		last++
	}
	start := clamp(last-n+2, 0, min(first, len(lines)-n))
	for i := start; i < min(start+n, len(lines)); i++ {
		line := m.rowLine(lines[i], owner[i] == m.diagRow)
		if i == start+n-1 && i < len(lines)-1 && owner[i] != m.diagRow {
			line = "▾ " + fmt.Sprintf(c.MoreF, len(lines)-i)
		} else if owner[i] >= 0 {
			m.zone(0, m.top+len(out), left, m.clickRow(owner[i]))
		}
		out = append(out, line)
	}
	if !m.wide() {
		return append(padTo(out, n+1), card...)
	}
	card = append(card, "", m.accent.Render(c.RecentErrors))
	found := false
	for _, e := range m.events {
		if e.Kind == "error" {
			found = true
			card = append(card, fit(m.eventText(e), bw))
		}
	}
	if !found {
		card = append(card, c.NoErrors)
	}
	return beside(out, card, left)
}
