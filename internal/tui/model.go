package tui

import (
	"context"
	"io"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

type Model struct {
	Options
	theme
	ctx                                          context.Context
	out                                          io.Writer
	now                                          func() time.Time
	started, verifyUntil, toastUntil             time.Time
	cat                                          *i18n.Catalog
	width, height, tab, top, frameID             int
	mouse, install, spinning, windows, welcoming bool
	zones                                        []zone
	tables                                       []tableRow

	status               control.Status
	eps                  []control.Endpoint
	requests, frozen     []control.Request
	events, frozenEvents []control.Event
	err                  error

	snippet, filter, sortBy     int
	row, actionRow, diagRow     int
	eventOffset, eventX, eventY int
	detail, paused, searching   bool
	requestID                   uint64
	endpointID, query           string

	modal                   *modal
	message, preview, level string

	info                control.ServiceInfo
	report              control.DoctorReport
	checking, exporting bool
	saved               string
	bytes               int64
}

func (m *Model) Init() tea.Cmd { return tea.Batch(m.fetch(), m.manager, m.spin()) }

func (m *Model) locale() {
	l := val(m.status.Settings.Language)
	if m.preview != "" {
		l = m.preview
	}
	m.cat = i18n.For(i18n.Resolve(l, m.Getenv))
}

func (m *Model) revert()        { m.preview = ""; m.level = ""; m.locale() }
func (m *Model) toast(s string) { m.message = s; m.toastUntil = m.now().Add(4 * time.Second) }

func (m *Model) fast() bool {
	p := m.status.Probe
	return m.welcoming || p.Active || p.Pending || m.draining() || m.now().Before(m.verifyUntil)
}

func (m *Model) spin() tea.Cmd {
	visible := m.status.Probe.Active || m.status.Probe.Pending || (m.welcoming && (!m.probed() || !m.ready())) || m.page().busy
	if m.spinning || !visible {
		return nil
	}
	m.spinning = true
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return spinMsg{} })
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
	case tea.MouseMsg:
		cmd = m.click(v)
	case tea.KeyMsg:
		cmd = m.key(v)
	case tickMsg:
		cmd = m.fetch()
	case spinMsg:
		m.spinning = false
		m.frameID++
	case snapshot:
		recovering := m.err != nil
		m.err = v.err
		if v.err == nil {
			if v.hello != nil {
				m.Hello = *v.hello
			}
			m.status, m.eps, m.requests = v.status, v.eps, v.requests[:min(200, len(v.requests))]
			if m.endpointID == "" && len(m.eps) > 0 {
				m.endpointID = m.eps[0].ID
			}
			if m.status.Key.Verification == control.Accepted || m.status.Key.Verification == control.Rejected {
				m.verifyUntil = time.Time{}
			}
			m.locale()
		}
		if !m.now().Before(m.toastUntil) {
			m.message = ""
		}
		delay := time.Second
		if m.err == nil && m.fast() {
			delay /= 4
		}
		cmd = tea.Tick(delay, func(time.Time) tea.Msg { return tickMsg{} })
		if recovering && v.err == nil {
			cmd = tea.Batch(cmd, m.manager)
		}
	case control.Event:
		if len(m.events) < 200 {
			m.events = append(m.events, control.Event{})
		}
		copy(m.events[1:], m.events)
		m.events[0] = v
	case control.ServiceInfo:
		m.info = v
	case result:
		cmd = m.handle(v)
	case apply:
		v()
	case control.DoctorReport:
		m.report = v
		m.checking = false
		m.diagRow = 0
	case copied:
		m.toast(string(v))
	}
	return m, tea.Batch(cmd, m.spin())
}

func (m *Model) goTab(i int) tea.Cmd {
	m.revert()
	m.tab = i
	m.searching = false
	m.eventOffset = 0
	if open := m.page().open; open != nil {
		return open()
	}
	return nil
}

func (m *Model) key(v tea.KeyMsg) tea.Cmd {
	k := v.String()
	switch {
	case k == "ctrl+c":
		return m.interrupt()
	case m.modal != nil:
		return m.modalKey(v)
	case m.searching:
		switch k {
		case "esc":
			m.query = ""
			m.searching = false
		case "enter":
			m.searching = false
		case "backspace":
			m.query = backspace(m.query)
		default:
			m.query = typeText(m.query, v, 128)
		}
		m.requestID = 0
		return nil
	}
	return m.press(k)
}

// press runs a dashboard key, typed or clicked.
func (m *Model) press(k string) tea.Cmd {
	if k == "q" {
		if !m.Foreground {
			return tea.Quit
		}
		m.quit()
		return nil
	}
	if m.welcoming {
		if k == "enter" && (m.ready() || m.slow()) {
			m.welcoming = false
		}
		if !m.ready() {
			return nil
		}
		return m.overviewKey(k)
	}
	switch k {
	case "1", "2", "3", "4", "5", "6":
		return m.goTab(int(k[0] - '1'))
	case "tab", "shift+tab":
		return m.goTab(next(m.tab, 6, choose(k == "tab", 1, -1)))
	case "M":
		m.mouse = !m.mouse
		if m.mouse {
			return tea.EnableMouseCellMotion
		}
		return tea.DisableMouse
	case "?":
		m.modal = &modal{view: func(inner int) (string, []string) { return m.cat.Modal.HelpTitle, m.help(inner) }, key: m.dismiss}
		return nil
	case "esc":
		m.revert()
		if m.query != "" {
			m.query = ""
		} else {
			m.detail = false
		}
		return nil
	case "up", "k", "down", "j", "pgup", "pgdown", "home", "end":
		d := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1, "pgup": -max(3, m.height-14), "pgdown": max(3, m.height-14), "home": -1000000, "end": 1000000}[k]
		m.move(d)
		return nil
	case "h":
		k = "left"
	case "l":
		k = "right"
	}
	return m.page().key(k)
}

func typeText(s string, v tea.KeyMsg, n int) string {
	var input string
	switch v.Type {
	case tea.KeySpace:
		input = " "
	case tea.KeyRunes:
		input = clean(string(v.Runes))
	default:
		return s
	}
	r := []rune(s + input)
	return string(r[:min(len(r), n)])
}

func (m *Model) move(d int) {
	if p := m.page(); p.rows != nil {
		if cur, n := p.rows(); n > 0 {
			p.pick(clamp(cur+d, 0, n-1))
		}
	}
}
