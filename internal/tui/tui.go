// Package tui renders the interactive dashboard and setup wizard.
package tui

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

type Options struct {
	Client      control.Client
	Hello       control.Hello
	Local       string
	Foreground  bool
	Action      func(control.ServiceOp) (string, error)
	ServiceInfo func() control.ServiceInfo
	Doctor      func(context.Context) control.DoctorReport
	CheckPort   func(int, bool) error
	Welcome     bool
	Getenv      func(string) string
}

func New(ctx context.Context, o Options) *Model {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	m := &Model{
		Options: o, ctx: ctx,
		width: 80, height: 24, now: time.Now,
		started: time.Now(), mouse: o.Getenv("OMGVELA_MOUSE") != "0",
		out: &lockedOutput{File: os.Stdout}, theme: newTheme(o.Getenv),
	}
	m.windows = runtime.GOOS == "windows"
	m.welcoming = o.Welcome
	m.locale()
	return m
}

func Run(ctx context.Context, o Options) (bool, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	m := New(ctx, o)
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		return false, errors.New(m.cat.Err.TerminalRequired)
	}
	opts := []tea.ProgramOption{tea.WithContext(ctx), tea.WithAltScreen(), tea.WithOutput(m.out)}
	if m.mouse {
		opts = append(opts, tea.WithMouseCellMotion())
	}
	p := tea.NewProgram(m, opts...)
	go pump(ctx, o.Client, p.Send)
	_, err := p.Run()
	return m.install, err
}

// pump forwards daemon events, except per-request ones, which the request
// list already shows.
func pump(ctx context.Context, c control.Client, send func(tea.Msg)) {
	var seq uint64
	for ctx.Err() == nil {
		c.OperationalEvents(ctx, seq, func(e control.Event) {
			seq = e.Seq
			// Keep client-side filter for older daemons that ignore ?exclude=request.
			if !strings.HasPrefix(e.Kind, "request.") {
				send(e)
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
