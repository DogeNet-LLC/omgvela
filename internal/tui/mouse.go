package tui

import (
	"slices"

	tea "github.com/charmbracelet/bubbletea"
)

// A zone is a clickable span of one screen line.
type zone struct {
	x, y, w int
	do      func() tea.Cmd
}

func (m *Model) zone(x, y, w int, do func() tea.Cmd) {
	if x >= 0 && w > 0 && y >= 0 && x+w <= m.rw() && y < m.height {
		m.zones = append(m.zones, zone{x, y, w, do})
	}
}

// pressing is a click that does what key k does.
func (m *Model) pressing(k string) func() tea.Cmd {
	return func() tea.Cmd { return m.press(k) }
}

// clickRow selects row i of the tab, or opens it when it is already selected.
func (m *Model) clickRow(i int) func() tea.Cmd {
	return func() tea.Cmd {
		p := m.page()
		if cur, _ := p.rows(); cur == i {
			return m.press("enter")
		}
		p.pick(i)
		return nil
	}
}

func (m *Model) click(v tea.MouseMsg) tea.Cmd {
	if !m.mouse {
		return nil
	}
	if v.Button == tea.MouseButtonWheelDown || v.Button == tea.MouseButtonWheelUp {
		if m.modal != nil || m.welcoming || v.Y < m.top || v.Y >= m.height-2 {
			return nil
		}
		d := choose(v.Button == tea.MouseButtonWheelDown, 3, -3)
		if m.tab == 1 && v.Y >= m.eventY && v.X >= m.eventX {
			m.eventOffset = clamp(m.eventOffset+d, 0, len(m.eventList())-1)
		} else {
			m.move(d)
		}
		return nil
	}
	if v.Action != tea.MouseActionPress || v.Button != tea.MouseButtonLeft {
		return nil
	}
	for _, z := range slices.Backward(m.zones) {
		if v.Y == z.y && v.X >= z.x && v.X < z.x+z.w {
			// A click is a command, never typing for the search field.
			m.searching = false
			return z.do()
		}
	}
	return nil
}
