package tui

import (
	"context"
	"errors"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

type tickMsg struct{}
type spinMsg struct{}

type result struct {
	path, value string
	err         error
	size        int64
	status      *control.Status
}

type snapshot struct {
	hello    *control.Hello
	status   control.Status
	eps      []control.Endpoint
	requests []control.Request
	err      error
}

func (m *Model) fetch() tea.Cmd {
	c, ctx, reload := m.Client, m.ctx, m.err != nil
	return func() tea.Msg {
		var s snapshot
		if reload {
			var h control.Hello
			if h, s.err = c.Hello(ctx); s.err != nil {
				return s
			}
			s.hello = &h
		}
		if s.status, s.err = c.Status(ctx); s.err != nil {
			return s
		}
		if s.eps, s.err = c.Endpoints(ctx); s.err != nil {
			return s
		}
		s.requests, s.err = c.Requests(ctx)
		return s
	}
}

func (m *Model) manager() tea.Msg { return m.ServiceInfo() }

// send runs call against the daemon; path tells handle what it was.
func (m *Model) send(path string, call func(context.Context, control.Client) error) tea.Cmd {
	ctx, c := m.ctx, m.Client
	return func() tea.Msg { return result{path: path, err: call(ctx, c)} }
}

func (m *Model) probe(q control.Probe) tea.Cmd {
	return m.send("probe", func(ctx context.Context, c control.Client) error { return c.Probe(ctx, q) })
}

// apply changes settings and shows the settings the daemon then reports.
func (m *Model) apply(p control.Patch) tea.Cmd {
	ctx, c := m.ctx, m.Client
	return func() tea.Msg {
		r := result{path: "settings"}
		if r.err = c.Apply(ctx, p); r.err == nil {
			if st, err := c.Status(ctx); err == nil {
				r.status = &st
			}
		}
		return r
	}
}

func (m *Model) handle(r result) tea.Cmd {
	if r.path == "diagnostics" {
		m.exporting = false
	}
	if r.err != nil {
		var code control.HTTPError
		errors.As(r.err, &code)
		text := m.cat.HTTPError(int(code))
		if errors.Is(r.err, control.ErrUnavailable) {
			text = m.cat.Err.Unavailable
		} else if errors.Is(r.err, control.ErrBusy) {
			text = m.cat.Err.Busy
		}
		switch code {
		case 404:
			text = m.cat.Common.Unsupported
		case 422:
			text = m.cat.Diag.Blocked
		case 429:
			text = m.cat.Err.Cooldown
			if seconds := m.status.Probe.Cooldown; seconds > 0 {
				text = fmt.Sprintf(m.cat.Endpoints.CooldownF, seconds)
			}
		}
		if m.modal != nil {
			m.modal.note = text
		}
		m.toast(text)
		return nil
	}
	m.toast(m.cat.Common.Applied)
	switch r.path {
	case "settings":
		if r.status != nil {
			m.status = *r.status
		}
		m.close()
		m.revert()
	case "key":
		m.verifyUntil = m.now().Add(10 * time.Second)
		m.status.Key = control.KeyState{State: control.KeyFile, Verification: control.Unverified}
	case "probe":
		m.toast(m.cat.Endpoints.Scheduled)
	case "diagnostics":
		m.saved, m.bytes = r.value, r.size
		m.toast(r.value)
	case "service":
		m.toast(fmt.Sprintf(m.cat.Service.DoneF, r.value))
		return m.manager
	}
	return nil
}

// apply carries a command's result back to the update loop, which runs it.
type apply func()

// checkPort waits for typing to pause, then reports whether port is free.
func checkPort(ctx context.Context, port int, lan bool, f func(int, bool) error, then func(error)) tea.Cmd {
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
		err := f(port, lan)
		return apply(func() { then(err) })
	}
}
