package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

func (m *Model) draining() bool {
	return m.status.Restart.State == control.RestartWaiting || m.status.Restart.State == control.RestartDraining
}

func (m *Model) header(w int) string {
	c, s := m.cat.Chrome, m.status
	status := m.ok.Render(m.g("● ") + c.Connected)
	switch {
	case m.err != nil:
		status = m.bad.Render(m.g("○ ") + c.Disconnected)
	case m.draining():
		status = m.warn.Render(m.g("◐ ") + c.Draining)
	case s.Primaries == [3]string{}:
		status = m.warn.Render(m.g("◐ ") + c.Waiting)
	}
	brand := m.accent.Render(m.g(" ◈ Vela"))
	tag := string(m.cat.Locale) + " "
	left := w - width(brand+tag+status) - 5
	p := s.Probe
	probe := ""
	if p.Active {
		progress := fmt.Sprintf("%d/%d", p.Completed, p.Total)
		if pct := p.PhasePercent(); pct > 0 {
			progress = fmt.Sprintf("%d%%", pct)
		}
		probe = m.spinner(m.frameID) + " " + clean(m.cat.Phase(p.Phase)) + " " + progress
	} else if p.Pending {
		probe = m.cat.Endpoints.Queued
	}
	part := func(s string) string {
		if s == "" || width(s)+2 > left {
			return ""
		}
		left -= width(s) + 2
		return "  " + s
	}
	probe = part(probe)
	ver := part(clean(m.Hello.Version))
	age := part(m.age())
	mode := part(choose(m.Hello.Mode == control.ModeService, c.ModeService, c.ModeForeground))
	return spread(brand+ver+"  "+status+probe+age+mode, tag, w)
}

func (m *Model) age() string {
	s := m.status
	color := m.muted
	if s.Age >= 3600 {
		color = m.bad
	} else if s.Age >= 900 {
		color = m.warn
	}
	return color.Render(fmt.Sprintf("r%d · %s", s.Revision, dur(time.Duration(s.Age)*time.Second)))
}

func (m *Model) tabs(w int) string {
	for pass := 0; pass < 3; pass++ {
		var tabs [6]string
		n := 0
		for i, label := range m.cat.Tabs {
			v := fmt.Sprint(i + 1)
			if pass == 0 || pass == 1 && i == m.tab {
				v += " " + label
			}
			tabs[i] = choose(i == m.tab, "["+v+"]", " "+v+" ")
			n += width(tabs[i])
		}
		if n > w {
			continue
		}
		gap := min(3, (w-n)/5)
		s := ""
		for i, v := range tabs {
			if i > 0 {
				s += spaces(gap)
			}
			m.zone(width(s), 1, width(v), func() tea.Cmd { return m.goTab(i) })
			if i == m.tab {
				v = m.pill.Render(v)
			} else {
				v = m.muted.Render(v)
			}
			s += v
		}
		return s
	}
	return ""
}

func (m *Model) alerts(w int) []string {
	c, s := m.cat.Chrome, m.status
	var list []string
	add := func(b bool, text string) {
		if b {
			list = append(list, text)
		}
	}
	add(m.err != nil, c.AlertDisconnected)
	const cmd = "npx omgvela@latest"
	req := control.UpdateAvailable(m.Hello.Version, "", s.MinimumVersion)
	msg := clean(i18n.Pick(s.UpdateMessage, m.cat.Locale))
	if msg == "" {
		msg = choose(req, c.AlertUpdateRequired, c.AlertUpdate)
	}
	msg = strings.TrimSpace(strings.ReplaceAll(msg, cmd, ""))
	add(req, msg+" "+cmd)
	add(s.Key.Verification == control.Rejected, c.AlertKeyRejected+" (4)")
	add(s.Pending, c.AlertUpgradePending)
	add(val(s.Settings.LAN), c.AlertLAN)
	add(!req && control.UpdateAvailable(m.Hello.Version, s.RecommendedVersion, ""), msg+" "+cmd)
	add(control.Compare(m.Local, m.Hello.Version) > 0, c.AlertNewerCLI)
	notice := strings.TrimSpace(strings.ReplaceAll(clean(i18n.Pick(s.Notice, m.cat.Locale)), cmd, ""))
	add(notice != "", c.AlertNotice+" · "+notice)
	if len(list) == 0 {
		return []string{m.border.Render(strings.Repeat(m.g("─"), w))}
	}
	n := min(len(list), choose(m.standard(), 3, 1))
	for i, v := range list[:n] {
		suffix := ""
		if i == n-1 && len(list) > n {
			suffix = "  " + fmt.Sprintf(c.AlertMoreF, len(list)-n)
		}
		if strings.HasSuffix(v, cmd) {
			suffix = " " + cmd + suffix
			v = strings.TrimSuffix(v, cmd)
		}
		list[i] = m.warn.Render(spread(" ! "+strings.TrimSpace(v), suffix, w))
	}
	return list[:n]
}
