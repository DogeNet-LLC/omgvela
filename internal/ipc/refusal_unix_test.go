//go:build !windows

package ipc

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

func TestUnixRefusals(t *testing.T) {
	d, e := os.MkdirTemp("/tmp", "vela")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(d)
	p := paths.Paths{Data: d, Run: filepath.Join(d, "runtime")}
	if err := settings.Ensure(p.Run); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(p.Run, "control.sock")
	if e = os.WriteFile(name, nil, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = Listen(p); !errors.Is(e, settings.ErrPermissions) {
		t.Fatal("non-socket", e)
	}
	if e = os.Remove(name); e != nil {
		t.Fatal(e)
	}
	old, e := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	old.SetUnlinkOnClose(false)
	if _, e = Listen(p); !errors.Is(e, ErrBusy) {
		t.Fatal("live socket replaced", e)
	}
	old.Close()
	l, e := Listen(p)
	if e != nil {
		t.Fatal("stale socket", e)
	}
	defer l.Close()
	refuse := func() {
		t.Helper()
		if c, e := Dial(t.Context(), p); !errors.Is(e, settings.ErrPermissions) {
			if c != nil {
				c.Close()
			}
			t.Fatal("unsafe socket accepted", e)
		}
	}
	for path, mode := range map[string]os.FileMode{p.Run: 0700, name: 0600} {
		if e = os.Chmod(path, mode|0040); e != nil {
			t.Fatal(e)
		}
		refuse()
		if e = os.Chmod(path, mode); e != nil {
			t.Fatal(e)
		}
	}
	if os.Geteuid() == 0 {
		if e = os.Chown(name, 1, -1); e != nil {
			t.Fatal(e)
		}
		refuse()
		if e = os.Chown(name, 0, -1); e != nil {
			t.Fatal(e)
		}
	}
	if runtime.GOOS == "linux" {
		p.Run = filepath.Join(d, "run")
	}
	c, e := Dial(t.Context(), p)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	accepted, e := l.Accept()
	if e != nil {
		t.Fatal(e)
	}
	defer accepted.Close()
	for _, side := range []net.Conn{c, accepted} {
		if matches(side, uint32(os.Geteuid()+1), false) || !peer(side, false) {
			t.Fatal("peer UID not enforced")
		}
	}
}
