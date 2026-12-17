package tui

import (
	"io"
	"os"
	"strings"
	"sync"

	"github.com/atotto/clipboard"
	osc52 "github.com/aymanbagabas/go-osc52/v2"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"

	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

type lockedOutput struct {
	*os.File
	mu sync.Mutex
}

var _ term.File = (*lockedOutput)(nil)

func (w *lockedOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.File.Write(p)
}

func (w *lockedOutput) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

type copied string

func (m *Model) copyText(s string) tea.Cmd {
	out, get, c := m.out, m.Getenv, m.cat.Common
	return func() tea.Msg { return copied(copyPayload(s, out, get, clipboard.WriteAll, c)) }
}

func copyPayload(s string, out io.Writer, get func(string) string, native func(string) error, c i18n.Common) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = clean(line)
	}
	s = strings.Join(lines, "\n")
	s = strings.ToValidUTF8(s[:min(4096, len(s))], "")
	if s == "" {
		return c.CopyFailed
	}
	if get("SSH_TTY")+get("SSH_CONNECTION")+get("SSH_CLIENT") == "" && native(s) == nil {
		return c.Copied
	}
	if get("TERM") == "dumb" || get("OMGVELA_OSC52") == "0" {
		return c.CopyFailed
	}
	seq := osc52.New(s)
	b := seq.String()
	if get("TMUX") != "" {
		b = seq.Tmux().String() + b
	} else if get("STY") != "" {
		b = seq.Screen().String()
	}
	if n, e := out.Write([]byte(b)); e != nil || n != len(b) {
		return c.CopyFailed
	}
	return c.CopiedOSC52
}
