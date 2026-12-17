package service

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

func TestNoManagerInContainer(t *testing.T) {
	t.Setenv("OMGVELA_CONTAINER", "1")
	if err := (Manager{}).Install(t.Context()); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "docker run") {
		t.Fatal(err)
	}
	if v := (Manager{}).Status(t.Context()); v.Supported || v.Why != "container" {
		t.Fatalf("%+v", v)
	}
}

func TestCleanupRemovesOnlyOwnFiles(t *testing.T) {
	d := filepath.Join(t.TempDir(), "home")
	m := Manager{Paths: paths.Paths{Data: d, Bin: filepath.Join(d, "bin"), Run: filepath.Join(d, "run")}}
	for _, dir := range []string{d, m.Dir(), m.Paths.Run} {
		if e := settings.Ensure(dir); e != nil {
			t.Fatal(e)
		}
	}
	files := []string{"bin/upgrade.lock", "run/daemon.lock", "secrets.json", "unrelated"}
	for _, name := range Executables {
		files = append(files, "bin/"+name, "bin/"+name+".old.1", "bin/"+name+".bad")
	}
	for _, name := range files {
		if e := settings.Write(filepath.Join(d, name), []byte("{}")); e != nil {
			t.Fatal(e)
		}
	}
	left := func() []string {
		entries, err := os.ReadDir(d)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	if e := m.cleanup(t.Context(), false); e != nil {
		t.Fatal(e)
	}
	if got := left(); !slices.Equal(got, []string{"secrets.json", "unrelated"}) {
		t.Fatal("uninstall", got)
	}
	if e := m.cleanup(t.Context(), true); e != nil {
		t.Fatal(e)
	}
	if got := left(); !slices.Equal(got, []string{"unrelated"}) {
		t.Fatal("purge", got)
	}
}

func TestCleanupWaitsForDaemonLock(t *testing.T) {
	d := filepath.Join(t.TempDir(), "home")
	m := Manager{Paths: paths.Paths{Data: d, Bin: filepath.Join(d, "bin"), Run: filepath.Join(d, "run")}}
	for _, dir := range []string{d, m.Dir(), m.Paths.Run} {
		if e := settings.Ensure(dir); e != nil {
			t.Fatal(e)
		}
	}
	if e := settings.Write(filepath.Join(m.Dir(), Executables[0]), []byte("bin")); e != nil {
		t.Fatal(e)
	}
	lockPath := filepath.Join(d, "run", "daemon.lock")
	held, err := settings.Lock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(250 * time.Millisecond)
		_ = held.Close()
	}()
	if err := m.cleanup(t.Context(), false); err != nil {
		_ = held.Close()
		<-done
		t.Fatal(err)
	}
	<-done
	if _, err := os.Stat(filepath.Join(m.Dir(), Executables[0])); !os.IsNotExist(err) {
		t.Fatal("executable retained", err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatal("lock retained", err)
	}
}

func TestCleanupBusyLockReturnsErrBusy(t *testing.T) {
	prev := lockRetryWait
	lockRetryWait = 200 * time.Millisecond
	defer func() { lockRetryWait = prev }()

	d := filepath.Join(t.TempDir(), "home")
	m := Manager{Paths: paths.Paths{Data: d, Bin: filepath.Join(d, "bin"), Run: filepath.Join(d, "run")}}
	for _, dir := range []string{d, m.Dir(), m.Paths.Run} {
		if e := settings.Ensure(dir); e != nil {
			t.Fatal(e)
		}
	}
	held, err := settings.Lock(filepath.Join(d, "run", "daemon.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := m.cleanup(t.Context(), false); !errors.Is(err, control.ErrBusy) {
		t.Fatalf("got %v, want control.ErrBusy", err)
	}
}
