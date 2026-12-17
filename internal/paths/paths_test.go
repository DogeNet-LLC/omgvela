package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestContainerHome(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	d := t.TempDir()
	t.Setenv("OMGVELA_HOME", d)
	p, e := Resolve(false)
	if e != nil || p.Run != filepath.Join(d, "run") || p.Data != d || p.Cache != filepath.Join(d, "cache") {
		t.Fatal(p, e)
	}
}

func TestSystemStateDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("systemd paths")
	}
	dir := t.TempDir()
	link := filepath.Join(dir, "state")
	if got, e := systemData(link); e != nil || got != link {
		t.Fatal(got, e)
	}
	target := filepath.Join(dir, "private")
	if e := os.Mkdir(target, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink("private", link); e != nil {
		t.Fatal(e)
	}
	want, e := filepath.EvalSymlinks(target)
	if e != nil {
		t.Fatal(e)
	}
	if got, e := systemData(link); e != nil || got != want {
		t.Fatal(got, e)
	}
}

func TestWindowsNeedsLocalAppData(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("LOCALAPPDATA")
	}
	t.Setenv("OMGVELA_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	if p, e := Resolve(false); e == nil {
		t.Fatal("relative data directory", p.Data)
	}
}
