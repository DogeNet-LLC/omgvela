package ipc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/paths"
)

func TestPrivateTransport(t *testing.T) {
	d := filepath.Join(t.TempDir(), "data")
	if runtime.GOOS == "darwin" {
		tmp, e := os.MkdirTemp("", "v")
		if e != nil {
			t.Fatal(e)
		}
		defer os.RemoveAll(tmp)
		t.Setenv("TMPDIR", tmp)
		d = filepath.Join(d, strings.Repeat("x", 105))
	}
	p := paths.Paths{Data: d, Run: filepath.Join(d, "run")}
	l, e := Listen(p)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	if second, e := Listen(p); !errors.Is(e, ErrBusy) {
		if second != nil {
			second.Close()
		}
		t.Fatal("duplicate instance", e)
	}
	if runtime.GOOS != "windows" {
		path := l.Addr().String()
		if runtime.GOOS == "darwin" {
			b, e := os.ReadFile(filepath.Join(p.Run, "control.path"))
			if e != nil || string(b) != path {
				t.Fatal(e)
			}
		}
		fi, e := os.Lstat(path)
		if e != nil || fi.Mode().Perm() != 0600 {
			t.Fatal(fi, e)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		c, e := l.Accept()
		if e == nil {
			_, e = c.Write([]byte{1})
			c.Close()
		}
		done <- e
	}()
	c, e := Dial(ctx, p)
	if e != nil {
		t.Fatal(e)
	}
	c.SetDeadline(time.Now().Add(time.Second))
	var b [1]byte
	_, e = c.Read(b[:])
	c.Close()
	if e != nil || b[0] != 1 || <-done != nil {
		t.Fatal(e)
	}
	l.Close()
}

func TestSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket")
	}
	d := t.TempDir()
	p := paths.Paths{Data: filepath.Join(d, "data"), Run: filepath.Join(d, "bad")}
	if e := os.Symlink(d, p.Run); e != nil {
		t.Fatal(e)
	}
	if l, e := Listen(p); e == nil {
		l.Close()
		t.Fatal("followed symlink")
	}
}

func TestLongUnixSocketPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket")
	}
	root := filepath.Join(t.TempDir(), strings.Repeat("a", 60), strings.Repeat("b", 60))
	p := paths.Paths{Data: root, Run: filepath.Join(root, "run")}
	if err := Selftest(t.Context(), p); err != nil {
		t.Fatal("selftest:", err)
	}
	l, err := Listen(p)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan error, 1)
	go func() {
		c, e := l.Accept()
		if e == nil {
			c.Close()
		}
		done <- e
	}()
	c, err := Dial(t.Context(), p)
	if err != nil {
		t.Fatal("dial:", err)
	}
	c.Close()
	if err := <-done; err != nil {
		t.Fatal("accept:", err)
	}
}
