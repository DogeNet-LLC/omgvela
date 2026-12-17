package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

// host records what the commands asked of it. Zero fields do nothing.
type host struct {
	calls     []string
	firstRun  bool
	setup     int
	report    control.DoctorReport
	info      control.ServiceInfo
	service   func(control.ServiceOp) (string, error)
	recover   func() (bool, error)
	upgrade   func(bool, control.Restart) error
	selftest  error
	start     func(RunOptions) (int, error)
	restarted control.Restart
}

func (h *host) FirstRun() bool { return h.firstRun }
func (h *host) Setup(context.Context) (int, error) {
	h.calls = append(h.calls, "setup")
	return h.setup, nil
}
func (h *host) Doctor(context.Context) control.DoctorReport { return h.report }
func (h *host) ServiceInfo() control.ServiceInfo            { return h.info }
func (h *host) Service(op control.ServiceOp) (string, error) {
	h.calls = append(h.calls, "service "+string(op))
	if h.service == nil {
		return "", nil
	}
	return h.service(op)
}
func (h *host) Recover() (bool, error) {
	if h.recover == nil {
		return false, nil
	}
	return h.recover()
}
func (h *host) Upgrade(force bool, r control.Restart) error {
	h.calls = append(h.calls, "upgrade")
	h.restarted = r
	if h.upgrade == nil {
		return nil
	}
	return h.upgrade(force, r)
}
func (h *host) Selftest() error { return h.selftest }
func (h *host) Start(o RunOptions) (int, error) {
	h.calls = append(h.calls, "start")
	if h.start == nil {
		return 0, nil
	}
	return h.start(o)
}
func (h *host) Attach(control.Hello) error {
	h.calls = append(h.calls, "attach")
	return nil
}

// files stands in for the settings files when no daemon runs.
type files struct{ patches []control.Patch }

func (f *files) Status(context.Context) (control.Status, error) { return control.Status{}, nil }
func (f *files) Apply(_ context.Context, p control.Patch) error {
	f.patches = append(f.patches, p)
	return nil
}
func (f *files) SetKey(context.Context, string) error { return nil }

func env(h *host) Env {
	return Env{Terminal: Terminal{Cat: i18n.For(i18n.EnUS), In: strings.NewReader(""), Width: 80}, Host: h, Files: new(files), Version: "1.0.0"}
}

// server serves the local API from a short directory, as a daemon would.
func server(t *testing.T, h control.Hello, hooks control.Hooks) (control.Client, func()) {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS != "windows" {
		var e error
		dir, e = os.MkdirTemp("/tmp", "vela-")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
	var client control.Client
	client.Paths.Data = filepath.Join(dir, "data")
	client.Paths.Run = filepath.Join(dir, "run")
	return client, serve(t, client, h, hooks)
}

func serve(t *testing.T, client control.Client, h control.Hello, hooks control.Hooks) func() {
	t.Helper()
	s := &control.Server{Hello: h, Hooks: hooks}
	l, e := s.Listen(client.Paths)
	if e != nil {
		t.Fatal(e)
	}
	go s.Serve(l)
	closed := false
	stop := func() {
		if !closed {
			closed = true
			s.Close()
			l.Close()
		}
	}
	t.Cleanup(stop)
	return stop
}

func invoke(t *testing.T, e Env, want int, line string) (string, string) {
	t.Helper()
	var out, err bytes.Buffer
	e.Out = &out
	e.Err = &err
	if got := e.Run(t.Context(), strings.Fields(line)); got != want {
		t.Fatalf("%s exit %d want %d %s %s", line, got, want, out.String(), err.String())
	}
	return out.String(), err.String()
}

func checkWidth(t *testing.T, v string, w int) {
	t.Helper()
	for _, s := range strings.Split(v, "\n") {
		if ansi.StringWidth(s) > w {
			t.Fatalf("width %d: %q", ansi.StringWidth(s), s)
		}
	}
}

func TestExitCodes(t *testing.T) {
	h := &host{
		service:  func(control.ServiceOp) (string, error) { return "", ErrManager },
		selftest: errors.New("failure"),
		start: func(o RunOptions) (int, error) {
			if o.Service {
				return 75, nil
			}
			return 5, nil
		},
	}
	for cmd, want := range map[string]int{"service install": 3, "version --json": 0, "status --quiet": 1, "selftest": 1, "key set --value": 2, "daemon --service": 75, "run": 5, "invalid": 2, "upgrade --wait -1": 2, "config set listen.port 0": 2} {
		invoke(t, env(h), want, cmd)
	}
}

func TestIncompatibleDaemon(t *testing.T) {
	h := &host{}
	e := env(h)
	e.TTY = true
	e.Client, _ = server(t, control.Hello{Version: "2.0.0", Protocol: 2, MinProtocol: 2}, control.Hooks{})
	for _, command := range []string{"", "status", "config get", "key clear", "probe", "upgrade", "diagnostics", "setup"} {
		if _, msg := invoke(t, e, 4, command); !strings.Contains(msg, "npx omgvela@latest") || len(h.calls) > 0 {
			t.Fatal(command, msg, h.calls)
		}
	}
}

// The bare command recovers an interrupted upgrade, sets up a first run,
// offers to start an installed service, and otherwise runs in the foreground.
func TestLaunch(t *testing.T) {
	t.Run("recovery error", func(t *testing.T) {
		h := &host{recover: func() (bool, error) { return true, errors.New("pending recovery") }}
		if _, msg := invoke(t, env(h), 1, ""); !strings.Contains(msg, "pending recovery") || len(h.calls) != 0 {
			t.Fatal(msg, h.calls)
		}
	})
	t.Run("recovered daemon", func(t *testing.T) {
		h := &host{}
		e := env(h)
		e.TTY = true
		var stop func()
		e.Client, stop = server(t, control.Hello{Version: "1.0.0"}, control.Hooks{})
		stop()
		h.recover = func() (bool, error) {
			serve(t, e.Client, control.Hello{Version: "1.0.0"}, control.Hooks{})
			return true, nil
		}
		invoke(t, e, 0, "")
		if strings.Join(h.calls, ",") != "attach" {
			t.Fatal(h.calls)
		}
	})
	t.Run("foreground", func(t *testing.T) {
		h := &host{firstRun: true, setup: 130, start: func(RunOptions) (int, error) { return 5, nil }}
		e := env(h)
		e.TTY = true
		invoke(t, e, 130, "")
		invoke(t, e, 130, "setup")
		for _, v := range []string{"--no-tui", "--listen local.example.test", "--log-format text", "run", "--upgrade"} {
			invoke(t, e, 5, v)
		}
		h.firstRun = false
		invoke(t, e, 5, "")
		e.TTY = false
		h.firstRun = true
		invoke(t, e, 2, "setup")
		invoke(t, e, 5, "")
	})
	t.Run("installed service", func(t *testing.T) {
		for answer, want := range map[string]string{"y\n": "service start,attach", "n\n": "start"} {
			h := &host{info: control.ServiceInfo{Supported: true, Installed: true}}
			e := env(h)
			e.TTY = true
			e.In = strings.NewReader(answer)
			var stop func()
			e.Client, stop = server(t, control.Hello{Version: "1.0.0"}, control.Hooks{})
			stop()
			h.service = func(control.ServiceOp) (string, error) {
				serve(t, e.Client, control.Hello{Version: "1.0.0"}, control.Hooks{})
				return "", nil
			}
			_, msg := invoke(t, e, 0, "")
			if got := strings.Join(h.calls, ","); got != want || !strings.Contains(msg, e.Cat.CLI.AskStartService) {
				t.Fatal(answer, got, msg)
			}
		}
	})
	t.Run("running daemon", func(t *testing.T) {
		h := &host{}
		e := env(h)
		e.TTY = true
		status := control.Hooks{Snapshot: func() (control.Snapshot, []control.Endpoint) {
			return control.Snapshot{BaseURL: "http://127.0.0.1:22333/v1", Primaries: [3]string{"a", "a", "a"}}, nil
		}}
		e.Client, _ = server(t, control.Hello{Version: "1.0.0", Mode: "service"}, status)
		invoke(t, e, 0, "")
		if strings.Join(h.calls, ",") != "attach" {
			t.Fatal(h.calls)
		}
		// An older daemon is upgraded on request, or reported.
		e.TTY = false
		e.Client, _ = server(t, control.Hello{Version: "0.9.0", Mode: "service"}, status)
		h.calls = nil
		out, _ := invoke(t, e, 0, "--upgrade")
		if strings.Join(h.calls, ",") != "upgrade" || h.restarted != (control.Restart{Wait: 600, Timeout: "cancel"}) || !strings.HasPrefix(out, "Vela 0.9.0  service") {
			t.Fatal(h.calls, h.restarted, out)
		}
		if _, msg := invoke(t, e, 0, ""); msg != e.Cat.CLI.OlderService+"\n" {
			t.Fatal(msg)
		}
		// A newer daemon is reported unless the caller asked for quiet.
		e.Client, _ = server(t, control.Hello{Version: "1.1.0", Mode: "service"}, status)
		if _, msg := invoke(t, e, 0, "status"); !strings.Contains(msg, "1.1.0") {
			t.Fatal(msg)
		}
		if out, msg := invoke(t, e, 0, "status --quiet"); out+msg != "" {
			t.Fatal(out, msg)
		}
	})
}

func TestServiceBusyError(t *testing.T) {
	h := &host{service: func(control.ServiceOp) (string, error) { return "", control.ErrBusy }}
	e := env(h)
	_, msg := invoke(t, e, 1, "service uninstall")
	if msg != e.Cat.Err.Busy+"\n" {
		t.Fatalf("got %q, want %q", msg, e.Cat.Err.Busy+"\n")
	}
}
