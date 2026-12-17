package service

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
)

func TestPlist(t *testing.T) {
	m := Manager{Paths: paths.Paths{Data: "/Users/example/A & B", Bin: "/Users/example/A & B/bin", Log: "/Users/example/A & B/log"}}
	plist := m.plist()
	if xml.Unmarshal([]byte(plist), new(any)) != nil || !strings.Contains(plist, "A &amp; B") || !strings.Contains(plist, "<key>KeepAlive</key><true/>") {
		t.Fatal(plist)
	}
}

func TestLaunchAgentLifecycle(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("user LaunchAgent")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	mock := `#!/bin/sh
echo "$1" >> "$HOME/actions"
case "$1" in
print) test -f "$HOME/live";;
bootstrap) test -f "$3" && echo 1 > "$HOME/live";;
kickstart) test -f "$HOME/live";;
bootout) /bin/rm "$HOME/live";;
*) exit 1;;
esac
`
	if e := os.WriteFile(filepath.Join(home, "launchctl"), []byte(mock), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("OMGVELA_HOME", filepath.Join(home, "service"))
	p, e := paths.Resolve(false)
	if e != nil {
		t.Fatal(e)
	}
	m := Manager{Paths: p}
	ctx := t.Context()
	expect := func(step string, installed, running bool) {
		t.Helper()
		if v := m.Status(ctx); !v.Supported || v.Manager != "launchd" || v.Installed != installed || v.Running != running || v.AutoStart != installed {
			t.Fatalf("%s: %+v", step, v)
		}
	}
	expect("fresh", false, false)
	if e = m.Install(ctx); e != nil {
		t.Fatal(e)
	}
	if fi, err := os.Stat(m.exe()); err != nil || fi.Mode().Perm() != 0755 {
		t.Fatal("service copy", err)
	}
	expect("install", true, true)
	for _, step := range []struct {
		name    string
		do      func() error
		running bool
	}{
		{"restart", func() error { return m.Restart(ctx) }, true},
		{"stop", func() error { return m.Stop(ctx) }, false},
		{"start", func() error { return m.Start(ctx) }, true},
	} {
		if e = step.do(); e != nil {
			t.Fatal(step.name, e)
		}
		expect(step.name, true, step.running)
	}
	if e = m.Uninstall(ctx, false); e != nil {
		t.Fatal(e)
	}
	expect("uninstall", false, false)
	if _, err := os.Stat(m.exe()); !os.IsNotExist(err) {
		t.Fatal("service copy retained", err)
	}
}

func TestLaunchAgentUninstallWaitsForDaemon(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("user LaunchAgent")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	// Simulate macOS launchctl bootout returning asynchronously before the
	// daemon finishes draining requests and releasing daemon.lock.
	mock := `#!/bin/sh
case "$1" in
print) test -f "$HOME/live";;
bootstrap) test -f "$3" && echo 1 > "$HOME/live";;
bootout) echo 1 > "$HOME/bootout";;
*) exit 1;;
esac
`
	if e := os.WriteFile(filepath.Join(home, "launchctl"), []byte(mock), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("OMGVELA_HOME", filepath.Join(home, "service"))
	p, e := paths.Resolve(false)
	if e != nil {
		t.Fatal(e)
	}
	m := Manager{Paths: p}
	ctx := t.Context()
	if e = m.Install(ctx); e != nil {
		t.Fatal(e)
	}
	srv := &control.Server{Hello: control.Hello{Protocol: 1, MinProtocol: 1, Version: "0.1.4", Mode: control.ModeService}}
	ln, e := srv.Listen(p)
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	defer srv.Close()
	go func() { _ = srv.Serve(ln) }()

	// Wait until bootout triggers, then delay both launchd teardown and the
	// final lock release after the control socket closes.
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			if _, err := os.Stat(filepath.Join(home, "bootout")); err == nil {
				time.Sleep(200 * time.Millisecond)
				_ = os.Remove(filepath.Join(home, "live"))
				srv.Close()
				time.Sleep(150 * time.Millisecond)
				_ = ln.Close()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()

	if e = m.Uninstall(ctx, false); e != nil {
		t.Fatal(e)
	}
	<-stopped
	if _, err := os.Stat(m.exe()); !os.IsNotExist(err) {
		t.Fatal("service copy retained", err)
	}
	if _, err := os.Stat(filepath.Join(p.Data, "run", "daemon.lock")); !os.IsNotExist(err) {
		t.Fatal("daemon lock retained", err)
	}
}
