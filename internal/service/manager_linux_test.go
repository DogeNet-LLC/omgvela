package service

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
)

func TestNotify(t *testing.T) {
	d, err := os.MkdirTemp("/tmp", "notify")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(d)
	name := filepath.Join(d, "socket")
	t.Setenv("NOTIFY_SOCKET", name)
	c, e := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: name, Net: "unixgram"})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if e = Notify(); e != nil {
		t.Fatal(e)
	}
	c.SetReadDeadline(time.Now().Add(time.Second))
	var b [64]byte
	if n, e := c.Read(b[:]); e != nil || string(b[:n]) != "READY=1" {
		t.Fatal(n, e)
	}
}

func TestUnit(t *testing.T) {
	m := Manager{Paths: paths.Paths{Data: "/home/example/A % B", Bin: "/home/example/A % B/bin"}}
	for _, system := range []bool{true, false} {
		m.System = system
		s := m.unit()
		for _, line := range []string{"Type=notify", "Restart=always", "NoNewPrivileges=yes",
			fmt.Sprintf("SuccessExitStatus=%d", control.ExitUpgrade), fmt.Sprintf("RestartPreventExitStatus=%d", control.ExitBusy)} {
			if !strings.Contains(s, "\n"+line+"\n") {
				t.Fatal(line, s)
			}
		}
		if strings.Contains(s, "DynamicUser=yes") != system || strings.Contains(s, "--system") != system {
			t.Fatal(s)
		}
		if !system && !strings.Contains(s, `"OMGVELA_HOME=/home/example/A %% B"`) {
			t.Fatal("systemd specifier not escaped", s)
		}
	}
}

// fakeSystemd puts systemctl and loginctl stand-ins first on PATH. They keep
// unit state in files and fail like systemd for a unit that is not installed.
func fakeSystemd(t *testing.T) Manager {
	t.Helper()
	if os.Geteuid() == 0 || Container() {
		t.Skip("needs a user systemd host")
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		t.Skip("needs a user systemd host")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
	scripts := map[string]string{"systemctl": `#!/bin/sh
[ "$1" = --user ] && shift
unit="$XDG_CONFIG_HOME/systemd/user/$2"
case "$1" in
show-environment|daemon-reload) ;;
enable) touch "$HOME/enabled" "$HOME/active" ;;
disable) rm -f "$HOME/enabled" "$HOME/active" ;;
start|restart) [ -f "$unit" ] || { echo "Failed to $1 $2: Unit $2 not found." >&2; exit 5; }; touch "$HOME/active" ;;
stop) rm -f "$HOME/active" ;;
is-active) [ -f "$HOME/active" ] && echo active || { echo inactive; exit 3; } ;;
is-enabled) [ -f "$HOME/enabled" ] && echo enabled || { echo disabled; exit 1; } ;;
*) exit 1 ;;
esac
`, "loginctl": `#!/bin/sh
case "$1" in
show-user) [ -f "$HOME/linger" ] && echo Linger=yes || echo Linger=no ;;
enable-linger) touch "$HOME/linger" ;;
*) exit 1 ;;
esac
`}
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(home, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("OMGVELA_HOME", filepath.Join(home, "data"))
	p, err := paths.Resolve(false)
	if err != nil {
		t.Fatal(err)
	}
	return Manager{Paths: p, Version: "1.0.0"}
}

func TestSystemdUserLifecycle(t *testing.T) {
	m := fakeSystemd(t)
	ctx := t.Context()
	expect := func(step string, installed, running bool, linger string) {
		t.Helper()
		v := m.Status(ctx)
		path := ""
		if installed {
			path = m.exe()
		}
		if !v.Supported || v.Manager != "systemd-user" || v.Installed != installed || v.Running != running || v.AutoStart != installed || v.Linger != linger || v.Path != path {
			t.Fatalf("%s: %+v", step, v)
		}
	}
	expect("fresh", false, false, "no")
	if err := m.Install(ctx); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(m.exe()); err != nil || fi.Mode().Perm() != 0755 {
		t.Fatal("service copy", err)
	}
	expect("install", true, true, "yes")
	for _, step := range []struct {
		name    string
		do      func() error
		running bool
	}{
		{"stop", func() error { return m.Stop(ctx) }, false},
		{"start", func() error { return m.Start(ctx) }, true},
		{"restart", func() error { return m.Restart(ctx) }, true},
	} {
		if err := step.do(); err != nil {
			t.Fatal(step.name, err)
		}
		expect(step.name, true, step.running, "yes")
	}
	if err := m.Uninstall(ctx, false); err != nil {
		t.Fatal(err)
	}
	expect("uninstall", false, false, "yes")
	if _, err := os.Stat(m.exe()); !os.IsNotExist(err) {
		t.Fatal("service copy retained", err)
	}
	if err := m.Uninstall(ctx, false); err != nil {
		t.Fatal("repeated uninstall", err)
	}
	if err := m.Start(ctx); err == nil || !strings.Contains(err.Error(), "Unit omgvela.service not found") {
		t.Fatal("supervisor error lost", err)
	}
}

func TestInstallKeepsNewerCopy(t *testing.T) {
	m := fakeSystemd(t)
	if err := os.MkdirAll(m.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	newer := "#!/bin/sh\necho '{\"version\":\"2.0.0\"}'\n"
	if err := os.WriteFile(m.exe(), []byte(newer), 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.Install(t.Context()); err == nil || !strings.Contains(err.Error(), "downgrade refused") {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(m.exe()); err != nil || string(b) != newer {
		t.Fatal("newer copy replaced", err)
	}
	m.Version = "2.0.0"
	if err := m.Install(t.Context()); err != nil {
		t.Fatal("same version", err)
	}
}
