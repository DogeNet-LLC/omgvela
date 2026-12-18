package tui

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

// serve runs s on a fresh control socket and returns a client for it.
func serve(t *testing.T, s *control.Server) control.Client {
	c := client(t)
	listen(t, s, c)
	return c
}

// client returns a client for a control socket nobody listens on yet.
func client(t *testing.T) control.Client {
	t.Helper()
	d := t.TempDir()
	if runtime.GOOS != "windows" {
		// Unix socket paths must stay short.
		var err error
		if d, err = os.MkdirTemp("/tmp", "tui-"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) })
	}
	var c control.Client
	c.Paths.Data = filepath.Join(d, "data")
	c.Paths.Run = filepath.Join(d, "run")
	return c
}

func listen(t *testing.T, s *control.Server, c control.Client) {
	t.Helper()
	l, err := s.Listen(c.Paths)
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve(l)
	t.Cleanup(func() { s.Close(); l.Close() })
}

func empty() (control.Snapshot, []control.Endpoint) { return control.Snapshot{}, nil }

// quits reports whether cmd ends the program.
func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	msg := cmd()
	if b, ok := msg.(tea.BatchMsg); ok {
		return quits(b[0])
	}
	_, ok := msg.(tea.QuitMsg)
	return ok
}

func TestRemoteBanners(t *testing.T) {
	m := New(t.Context(), Options{Local: "1.0.0", Hello: control.Hello{Version: "1.0.0"}})
	m.width, m.height = 100, 30
	m.status.RecommendedVersion = "1.1.0"
	m.status.UpdateMessage = map[string]string{"en": "Update with npx omgvela@latest", "zh-Hans": "请更新"}
	m.status.Notice = map[string]string{"en": "Scheduled maintenance", "zh-Hans": "维护公告\x1b]0;unsafe\x07"}
	for _, zh := range []bool{false, true} {
		m.cat = i18n.For(choose(zh, i18n.ZhCN, i18n.EnUS))
		view := m.View()
		if !strings.Contains(view, choose(zh, "请更新", "Update with")) || !strings.Contains(view, choose(zh, "维护公告", "Scheduled maintenance")) || strings.Contains(view, "unsafe") || strings.Count(view, "npx omgvela@latest") != 1 {
			t.Fatal(view)
		}
	}
	m.status.RecommendedVersion = "1.0.0"
	if strings.Contains(m.View(), "npx") || !strings.Contains(m.View(), "维护公告") {
		t.Fatal(m.View())
	}
	m.status.MinimumVersion = "1.0.1"
	m.status.UpdateMessage = nil
	if !strings.Contains(m.View(), "npx omgvela@latest") {
		t.Fatal(m.View())
	}
}

func TestRefreshShowsDaemonData(t *testing.T) {
	hello := control.Hello{Protocol: 1, MinProtocol: 1, Version: "0.1.0"}
	s := &control.Server{Hello: hello, Hooks: control.Hooks{
		Snapshot: func() (control.Snapshot, []control.Endpoint) {
			return control.Snapshot{BaseURL: "http://127.0.0.1:22333/v1", Revision: 1, Primaries: [3]string{"ep-1", "ep-1", "ep-1"}}, []control.Endpoint{{ID: "ep-1", Label: "asia.example.test", Region: "asia", Weight: 100, RTT: 25, Upload: 80, Breaker: "closed", Pool: "SML"}}
		},
	}}
	s.Record(control.Request{ID: 1, Method: "POST", Path: "/v1/chat/completions", Endpoint: "asia.example.test", Status: 200, Done: true})
	m := New(t.Context(), Options{Client: serve(t, s), Hello: hello, Getenv: env})
	m.Update(m.fetch()())
	if press(m, "3"); !strings.Contains(view(m), "asia.example.test") {
		t.Fatal(view(m))
	}
	if press(m, "2"); !strings.Contains(view(m), "/v1/chat/completions") {
		t.Fatal(view(m))
	}
}

func TestSettingsReachTheDaemon(t *testing.T) {
	got := make(chan string, 1)
	m := fixture(t, i18n.EnUS, 80, 24)
	m.Client = serve(t, &control.Server{Hooks: control.Hooks{
		Snapshot: empty,
		Key:      func(k string) error { got <- k; return nil },
		Apply:    func(control.Patch) error { return control.HTTPError(409) },
	}})
	key := m.cat.Settings.APIKey
	press(m, "4", "j", "j", "j", "enter", "sk-test-0000")
	if v := view(m); strings.Contains(v, "sk-test") || popup(v, key) == "" {
		t.Fatal("unmasked input", v)
	}
	deliver(m, press(m, "enter"))
	select {
	case k := <-got:
		if k != "sk-test-0000" {
			t.Fatal("wrong key", k)
		}
	default:
		t.Fatal("no key")
	}
	if v := view(m); strings.Contains(v, "sk-test") || popup(v, key) != "" {
		t.Fatal("retained input", v)
	}
	// A refused change keeps the popup open and says why.
	press(m, "home", "j", "enter")
	deliver(m, press(m, "enter"))
	if got := popup(m.View(), m.cat.Settings.Port); !strings.Contains(got, compact(m.cat.Err.Refused)) {
		t.Fatal(view(m))
	}
}

func TestReconnectAndRestart(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	m.Client = client(t)
	m.Update(m.fetch()())
	if !strings.Contains(view(m), m.cat.Chrome.Disconnected) {
		t.Fatal(view(m))
	}
	patch := make(chan string, 2)
	exited := make(chan int, 1)
	s := &control.Server{Hello: control.Hello{Version: "2.0.0"}, Hooks: control.Hooks{
		Lifecycle: control.Lifecycle{Idle: func() bool { return false }, Drain: func() {}, Exit: func(code int, _ time.Duration) { exited <- code }},
		Snapshot:  empty,
		Apply:     func(v control.Patch) error { patch <- *v.Language; return nil },
	}}
	listen(t, s, m.Client)
	m.Update(m.fetch()())
	if !strings.Contains(line(m, 0), "2.0.0") || !strings.Contains(line(m, 0), m.cat.Chrome.Waiting) {
		t.Fatal(view(m))
	}
	// The daemon stores languages in canonical form.
	press(m, "4", "home", "l")
	deliver(m, press(m, "enter"))
	if l := <-patch; l != "en_US" {
		t.Fatal(l)
	}
	// Cancel and force a restart that waits for requests to drain.
	if err := m.Client.Restart(t.Context(), control.Restart{Wait: 60, Timeout: "cancel"}); err != nil {
		t.Fatal(err)
	}
	press(m, "5")
	m.status.Restart.State = "waiting"
	deliver(m, press(m, "c"))
	if progress, err := m.Client.RestartProgress(t.Context()); err != nil || progress.State != "cancelled" {
		t.Fatal(err, progress)
	}
	deliver(m, press(m, "f", "y"))
	select {
	case code := <-exited:
		if code != 75 {
			t.Fatal(code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("force restart did not run")
	}
}

func TestExport(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		t.Chdir(t.TempDir())
		m := fixture(t, i18n.EnUS, 80, 24)
		doctor := func(context.Context) control.DoctorReport { return control.DoctorReport{} }
		if blocked {
			// A secret in the bundle fails the privacy check.
			doctor = func(context.Context) control.DoctorReport { return control.DoctorReport{Version: "sk-test-0000"} }
		}
		m.Client = serve(t, &control.Server{Hooks: control.Hooks{Snapshot: empty, Doctor: doctor}})
		deliver(m, press(m, "6", "d"))
		paths, _ := filepath.Glob("*.zip")
		if blocked {
			if len(paths) != 0 || !strings.Contains(view(m), m.cat.Diag.Blocked) {
				t.Fatal(paths, view(m))
			}
			continue
		}
		if len(paths) != 1 || !strings.Contains(view(m), paths[0]) {
			t.Fatal(paths, view(m))
		}
		z, err := zip.OpenReader(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		z.Close()
		if fi, err := os.Stat(paths[0]); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0600 {
			t.Fatal("export permissions", err)
		}
	}
}

func TestInterrupt(t *testing.T) {
	m := fixture(t, i18n.EnUS, 80, 24)
	if !quits(press(m, "ctrl+c")) || m.install {
		t.Fatal("a dashboard attached to a service quits at once")
	}
	// A foreground daemon asks first, and a second ctrl+c stops it.
	m = fixture(t, i18n.EnUS, 80, 24)
	m.Foreground = true
	press(m, "?")
	if quits(press(m, "ctrl+c")) || !strings.Contains(view(m), m.cat.Modal.QuitTitle) {
		t.Fatal(view(m))
	}
	if !quits(press(m, "ctrl+c")) || m.install {
		t.Fatal("second interrupt")
	}
	// Installing hands the running daemon over to the service when supported.
	m = fixture(t, i18n.EnUS, 80, 24)
	m.Foreground = true
	m.info = control.ServiceInfo{Supported: true}
	press(m, "q")
	if !strings.Contains(view(m), m.cat.Modal.QuitInstall) {
		t.Fatal(view(m))
	}
	if !quits(press(m, "i")) || !m.install {
		t.Fatal("handoff")
	}
	// When no service manager is available or a service is already installed,
	// the quit prompt omits the install option and ignores i.
	for _, info := range []control.ServiceInfo{{Supported: false, Why: "container"}, {Supported: true, Installed: true}} {
		m = fixture(t, i18n.EnUS, 80, 24)
		m.Foreground = true
		m.info = info
		press(m, "q")
		if strings.Contains(view(m), m.cat.Modal.QuitInstall) {
			t.Fatalf("%+v unexpectedly offered install:\n%s", info, view(m))
		}
		if quits(press(m, "i")) || m.install {
			t.Fatalf("%+v accepted i", info)
		}
	}
}

func TestPumpSkipsRequestEvents(t *testing.T) {
	s := &control.Server{}
	c := serve(t, s)
	s.Publish(control.Event{Kind: "request.done", Message: "#1 200"})
	s.Publish(control.Event{Kind: "config", Code: "config.updated", Message: "snapshot updated"})
	got := make(chan tea.Msg, 4)
	go pump(t.Context(), c, func(m tea.Msg) { got <- m })
	select {
	case m := <-got:
		if e, ok := m.(control.Event); !ok || e.Kind != "config" {
			t.Fatalf("got %#v, want the config event", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
}
