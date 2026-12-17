package tui

import (
	"cmp"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type hint struct{ k, label string }

// page is one dashboard tab.
type page struct {
	view  func(w, h int) []string
	key   func(string) tea.Cmd
	hints []hint
	help  string // the tab's line in the help popup
	rows  func() (cursor, n int)
	pick  func(int)
	busy  bool // animates the spinner
	open  func() tea.Cmd
}

func (m *Model) page() page { return m.pages()[m.tab] }

func (m *Model) pages() [6]page {
	k := m.cat.Keys
	return [6]page{{
		view: m.overview, key: m.overviewKey,
		hints: []hint{{"c", k.CopyURL}, {"y", k.CopySnippet}, {"s", k.NextSnippet}},
		help:  "c " + k.CopyURL + "  y " + k.CopySnippet + "  s " + k.NextSnippet,
	}, {
		view: m.activity, key: m.activityKey,
		hints: []hint{{"↑↓", k.Move}, {"←→", k.Filter}, {"/", k.Search}, {"p", choose(m.paused, k.Resume, k.Pause)}},
		help:  "p " + k.Pause + "  / " + k.Search + "  ←→ " + k.Filter,
		rows:  func() (int, int) { a, i := m.filtered(); return i, len(a) },
		pick:  func(i int) { a, _ := m.filtered(); m.requestID = a[i].ID },
	}, {
		view: m.endpoints, key: m.endpointKey,
		hints: []hint{{"↑↓", k.Move}, {"enter", k.Details}, {"r", k.ProbeOne}, {"R", k.ProbeAll}, {"←→", k.Sort}},
		help:  "r " + k.ProbeOne + "  R " + k.ProbeAll,
		rows:  func() (int, int) { a, i := m.sorted(); return i, len(a) },
		pick:  func(i int) { a, _ := m.sorted(); m.endpointID = a[i].ID },
	}, {
		view: m.settings, key: m.settingKey,
		hints: []hint{{"↑↓", k.Move}, {"←→", k.Change}, {"enter", k.Edit}, {"space", k.Toggle}},
		rows:  func() (int, int) { return m.row, 7 },
		pick:  func(i int) { m.revert(); m.row = i },
		busy:  m.now().Before(m.verifyUntil),
	}, {
		view: m.serviceTab, key: m.serviceKey,
		hints: []hint{{"↑↓", k.Move}, {"enter", k.Run}, {"f", k.Force}, {"c", k.CancelUpgrade}},
		help:  "i s x r g u  f " + k.Force + "  c " + k.CancelUpgrade,
		rows:  func() (int, int) { return m.actionRow, 6 },
		pick:  func(i int) { m.actionRow = i },
		busy:  m.draining(),
		open:  func() tea.Cmd { return m.manager },
	}, {
		view: m.diagnostics, key: m.diagKey,
		hints: []hint{{"↑↓", k.Scroll}, {"t", k.Rerun}, {"d", k.Export}},
		help:  "t " + k.Rerun + "  d " + k.Export,
		rows:  func() (int, int) { return m.diagRow, len(m.checks()) },
		pick:  func(i int) { m.diagRow = i },
		busy:  m.checking || m.exporting,
		open: func() tea.Cmd {
			if m.report.GeneratedAt.IsZero() {
				return m.runDoctor()
			}
			return nil
		},
	}}
}

func (m *Model) footer(w int) string {
	k := m.cat.Keys
	end := []hint{{"?", k.Help}, {"q", k.Quit}}
	n := 0
	for _, v := range end {
		n += width(v.k+" "+v.label) + 2
	}
	s := " "
	for _, v := range append(append(m.page().hints, hint{"tab", k.NextTab}), end...) {
		text := m.g(v.k + " " + v.label)
		if v.k == "?" || v.k == "q" {
			n -= width(text) + 2
		}
		if width(s)+width(text)+n > w {
			continue
		}
		k := map[string]string{"↑↓": "down", "←→": "right", "space": " "}[v.k]
		m.zone(width(s), m.height-1, width(text), m.pressing(cmp.Or(k, v.k)))
		s += m.accent.Render(m.g(v.k)) + " " + v.label + "  "
	}
	return strings.TrimRight(s, " ")
}

func (m *Model) help(w int) []string {
	k, c := m.cat.Keys, m.cat
	pairs := []hint{{"1–6 tab", k.SwitchTab}, {"↑↓ j k", k.Move}, {"←→ h l", k.Change}, {"enter", k.Select}, {"space", k.Toggle}, {"esc", k.Back}, {"?", k.Help}, {"q ctrl+c", k.Quit}}
	var out []string
	for i := 0; i < len(pairs); i += 2 {
		a, b := pairs[i], pairs[i+1]
		out = append(out, fit(m.g(a.k)+"  "+a.label, w/2)+m.g(b.k)+"  "+b.label)
	}
	out = append(out, "")
	for i, p := range m.pages() {
		if p.help != "" {
			out = append(out, wrap(fit(c.Tabs[i], 15)+m.g(p.help), w)...)
		}
	}
	out = append(out, "")
	out = append(out, wrap(c.Modal.MouseHint+"  M "+k.Mouse, w)...)
	return append(out, wrap(c.Modal.SelectHint, w)...)
}
