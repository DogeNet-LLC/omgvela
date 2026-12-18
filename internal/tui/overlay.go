package tui

import (
	"cmp"
	"slices"

	tea "github.com/charmbracelet/bubbletea"
)

type button struct {
	k, label string
	do       func() tea.Cmd
}

// A modal is a popup over the dashboard. It takes every key but ctrl+c until it closes.
type modal struct {
	view    func(inner int) (title string, body []string)
	buttons []button
	key     func(tea.KeyMsg) tea.Cmd // keys other than esc and the buttons
	note    string                   // under an input: port status, or why the value was refused
	exit    bool                     // ctrl+c quits instead of asking
}

func (m *Model) close() tea.Cmd { m.modal = nil; return nil }

func (m *Model) modalKey(v tea.KeyMsg) tea.Cmd {
	p, k := m.modal, v.String()
	if k == "esc" {
		return m.close()
	}
	if i := slices.IndexFunc(p.buttons, func(b button) bool { return b.k == k }); i >= 0 {
		return p.buttons[i].do()
	}
	if p.key != nil {
		return p.key(v)
	}
	return nil
}

// dismiss closes a popup that only shows information.
func (m *Model) dismiss(v tea.KeyMsg) tea.Cmd {
	switch v.String() {
	case "?", "enter", "q":
		return m.close()
	}
	return nil
}

// ask opens a yes/no popup. Yes closes it and runs do.
func (m *Model) ask(title string, text func() string, yes string, do func() tea.Cmd) {
	c := m.cat.Common
	m.modal = &modal{
		view:    func(inner int) (string, []string) { return title, wrap(text(), inner) },
		buttons: []button{{"y", cmp.Or(yes, c.Yes), func() tea.Cmd { m.close(); return do() }}, {"n", c.Cancel, m.close}},
	}
}

// quit asks before stopping a foreground daemon, offering to install the service instead.
func (m *Model) quit() {
	c := m.cat.Modal
	stop := func(install bool) func() tea.Cmd {
		return func() tea.Cmd { m.install = install; return tea.Quit }
	}
	m.welcoming = false
	buttons := []button{{"s", c.QuitStop, stop(false)}}
	if m.info.Supported && !m.info.Installed {
		buttons = append(buttons, button{"i", c.QuitInstall, stop(true)})
	}
	buttons = append(buttons, button{"esc", c.QuitKeep, m.close})
	m.modal = &modal{
		view:    func(inner int) (string, []string) { return c.QuitTitle, wrap(c.QuitBody, inner) },
		buttons: buttons,
		exit:    true,
	}
}

// interrupt handles ctrl+c. Quitting stops a foreground daemon, so it asks first.
func (m *Model) interrupt() tea.Cmd {
	if m.Foreground && (m.modal == nil || !m.modal.exit) {
		m.quit()
		return nil
	}
	m.install = false
	m.close()
	return tea.Quit
}

func (m *Model) overlay(lines []string, w, h int) []string {
	mw := clamp(w-8, 40, 72)
	inner := mw - 4
	x := (w - mw) / 2
	title, body := m.modal.view(inner)
	var hits []zone // relative to the popup's body
	var rows []string
	if bs := m.modal.buttons; len(bs) > 0 {
		rows = []string{""}
		row := ""
		for _, b := range bs {
			v := "[" + b.k + "] " + b.label
			if width(row+v) > inner {
				rows = append(rows, row)
				row = ""
			}
			hits = append(hits, zone{width(row), len(rows), width(v), b.do})
			row += m.accent.Render(v) + "   "
		}
		rows = append(rows, row)
	}
	// Content takes priority over margins: a popup may fill the screen, and
	// on short screens it drops its blank lines before any text.
	if len(body)+len(rows) > h-2 {
		body = slices.DeleteFunc(body, func(s string) bool { return s == "" })
	}
	for i := range hits {
		hits[i].y += len(body)
	}
	body = append(body, rows...)
	box := m.card(title, mw, body[:min(h-2, len(body))]...)
	y := (h - len(box)) / 2
	m.zones = nil // the dashboard under a popup takes no clicks
	for _, b := range hits {
		m.zone(x+2+b.x, y+1+b.y, b.w, b.do)
	}
	return m.splice(lines, box, x, y, w)
}
