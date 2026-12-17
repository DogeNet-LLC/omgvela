package service

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
	if e := m.cleanup(false); e != nil {
		t.Fatal(e)
	}
	if got := left(); !slices.Equal(got, []string{"secrets.json", "unrelated"}) {
		t.Fatal("uninstall", got)
	}
	if e := m.cleanup(true); e != nil {
		t.Fatal(e)
	}
	if got := left(); !slices.Equal(got, []string{"unrelated"}) {
		t.Fatal("purge", got)
	}
}
