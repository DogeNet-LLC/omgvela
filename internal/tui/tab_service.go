package tui

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

// serviceOp is an action on the background service. off says why it is unavailable.
type serviceOp struct {
	op                      control.ServiceOp
	key, name, confirm, off string
}

func (m *Model) serviceOps() []serviceOp {
	c, s := m.cat.Service, m.info
	manager := choose(!s.Supported, c.NoManager, "")
	missing := cmp.Or(manager, choose(!s.Installed, c.OffNotInstalled, ""))
	stopped := cmp.Or(missing, choose(!s.Running, c.OffStopped, ""))
	return []serviceOp{
		{control.ServiceInstall, "i", c.Install, c.ConfirmInstall, cmp.Or(manager, choose(s.Installed, c.OffInstalled, ""))},
		{control.ServiceStart, "s", c.Start, c.ConfirmStart, cmp.Or(missing, choose(s.Running, c.OffRunning, ""))},
		{control.ServiceStop, "x", c.Stop, c.ConfirmStop, stopped},
		{control.ServiceRestart, "r", c.Restart, c.ConfirmRestart, stopped},
		{control.ServiceUpgrade, "g", c.Upgrade, fmt.Sprintf(c.ConfirmUpgradeF, clean(m.Local)), cmp.Or(stopped, choose(control.Compare(m.Local, m.Hello.Version) <= 0, c.UpToDate, ""))},
		{control.ServiceUninstall, "u", c.Uninstall, c.ConfirmUninstall, missing},
	}
}

func (m *Model) serviceKey(k string) tea.Cmd {
	ops := m.serviceOps()
	switch k {
	case "f", "c":
		if m.status.Restart.State != control.RestartWaiting {
			return nil
		}
		if k == "c" {
			return m.send("restart", func(ctx context.Context, c control.Client) error { return c.CancelRestart(ctx) })
		}
		m.ask(m.cat.Keys.Force, func() string { return fmt.Sprintf(m.cat.Service.ConfirmForceF, m.status.Active) }, "", func() tea.Cmd {
			if m.status.Restart.State != control.RestartWaiting {
				return nil
			}
			return m.send("restart", func(ctx context.Context, c control.Client) error {
				return c.Restart(ctx, control.Restart{Timeout: control.Force})
			})
		})
		return nil
	case "enter":
	default:
		i := slices.IndexFunc(ops, func(o serviceOp) bool { return o.key == k })
		if i < 0 {
			return nil
		}
		m.actionRow = i
	}
	switch o := ops[m.actionRow]; {
	case o.off != "":
		m.toast(o.off)
	case o.op == control.ServiceInstall && m.Foreground:
		m.quit()
	default:
		m.ask(o.name, func() string { return o.confirm }, "", func() tea.Cmd { return m.action(o) })
	}
	return nil
}

func (m *Model) action(o serviceOp) tea.Cmd {
	f := m.Action
	return func() tea.Msg { _, e := f(o.op); return result{path: "service", value: o.name, err: e} }
}

func drainRatio(now time.Time, p control.Progress) float64 {
	if p.StartedAt.IsZero() || !p.Deadline.After(p.StartedAt) || p.State == control.RestartDraining {
		return -1
	}
	return min(1, max(0, float64(now.Sub(p.StartedAt))/float64(p.Deadline.Sub(p.StartedAt))))
}

func (m *Model) serviceTab(w, h int) []string {
	c, v := m.cat.Service, m.info
	state := c.NotInstalled
	if !v.Supported {
		state = c.NoManager
	} else if v.Running {
		state = "● " + c.Running
	} else if v.Installed {
		state = "○ " + c.Stopped
	}
	if v.Supported {
		state += " · " + clean(m.cat.Manager(v.Manager))
	}
	if m.Hello.Mode == control.ModeForeground || m.Foreground {
		state = c.Foreground
	}
	path := v.Path
	if path == "" {
		path = m.g("—")
	}
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(path, home+string(filepath.Separator)) {
		path = "~" + strings.TrimPrefix(path, home)
	}
	automatic := c.AutoStart + " " + choose(v.AutoStart, "✓", "○")
	if v.Linger != "n/a" && v.Linger != "" {
		automatic += " · " + c.Linger + " " + choose(v.Linger == "yes", "✓", "!")
	}
	version := c.VersionCLI + " " + clean(m.Local) + " · " + c.VersionService + " " + clean(m.Hello.Version)
	upgrade := choose(control.Compare(m.Local, m.Hello.Version) > 0, c.UpgradeAvailable, c.UpToDate)
	rows := []string{state, fmt.Sprintf("PID %d · %s %s", m.Hello.PID, c.Uptime, dur(m.now().Sub(m.Hello.StartedAt))), c.Path + "  " + clean(path), automatic, version, upgrade}
	left := w
	if m.wide() {
		left = w * 2 / 3
	}
	ops := m.serviceOps()
	aw := min(39, left/2)
	for _, o := range ops {
		if o.off != "" {
			aw = max(aw, width(o.name)+width(o.off)+9)
		}
	}
	sw := left - aw - 1
	ax, ay := sw+3, m.top+1
	if w < 72 {
		aw, sw = w, w
		ax = 2
		ay += 8
	}
	var menu []string
	for i, o := range ops {
		name := o.name + " " + o.key
		if o.off != "" {
			name = m.faint.Render(spread(name, o.off, aw-6))
		}
		menu = append(menu, m.rowLine(fit(name, aw-6), i == m.actionRow))
		m.zone(ax, ay+i, aw-4, m.clickRow(i))
	}
	var info []string
	for i, row := range rows {
		if i == 2 { // The path may be arbitrarily long.
			info = append(info, fit(row, sw-4))
		} else {
			info = append(info, wrap(row, sw-4)...)
		}
	}
	out, actions := m.card(c.CardStatus, sw, info...), m.card(c.CardActions, aw, menu...)
	if w < 72 {
		out = append(out, actions...)
	} else {
		out = beside(out, actions, sw)
	}
	if v.Linger == "no" {
		command := "sudo loginctl enable-linger " + strconv.Itoa(os.Getuid())
		hint := fmt.Sprintf(c.LingerOffF, command)
		if width(hint) > left {
			hint = fmt.Sprintf(c.LingerOffF, "\n"+command)
		}
		out = append(out, wrap(hint, left)...)
	}
	s := m.status
	p := s.Restart
	if m.draining() {
		now := m.now()
		ratio := drainRatio(now, p)
		bar := m.bar(ratio, 1, 32, "░")
		if ratio < 0 {
			n := m.frameID % 29
			bar = m.g(strings.Repeat("░", n) + "████" + strings.Repeat("░", 28-n))
		}
		oldest := time.Duration(0)
		for _, q := range m.requests {
			if !q.Done {
				oldest = max(oldest, now.Sub(q.Start))
			}
		}
		out = append(out, "", choose(p.State == control.RestartWaiting, c.DrainWaiting, c.DrainRestarting), m.accent.Render(bar)+" "+fmt.Sprintf(c.DrainStatsF, s.Active, s.Tunnels, dur(p.Deadline.Sub(now))), fmt.Sprintf(c.DrainOldestF, dur(oldest)))
	} else if p.State == control.RestartCancelled {
		out = append(out, c.DrainCancelled)
	}
	if m.wide() {
		var ev []control.Event
		for _, e := range m.events {
			if e.Kind == "startup" || e.Kind == "update" || e.Kind == "error" {
				ev = append(ev, e)
			}
		}
		out = beside(out, m.eventLines(ev, w-left-1, h-1), left)
	}
	return out
}
