package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/service"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

// The test executable doubles as the supervised daemon in an isolated bin directory.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "daemon" && os.Args[2] == "--service" {
		os.Exit(testDaemon())
	}
	os.Exit(m.Run())
}

func testDaemon() int {
	if _, e := os.Stat("upgrade.json"); e == nil {
		return 1
	}
	if _, e := os.Stat("omgvela.exe.bad"); e == nil {
		if os.WriteFile("restored", nil, 0600) != nil {
			return 1
		}
		return 0
	}
	for i := 0; i <= 2; i++ {
		suffix := strconv.Itoa(i)
		marker := "parent-" + suffix
		if _, e := os.Stat(marker); e == nil {
			continue
		}
		if i != 2 {
			const name = "omgvelad.exe"
			backup := name + ".old." + suffix
			if os.Rename(name, backup) != nil || service.Copy(backup, name) != nil {
				return 1
			}
		}
		if os.WriteFile(marker, []byte(strconv.Itoa(os.Getppid())), 0600) != nil {
			return 1
		}
		if i == 2 {
			return 0
		}
		return control.ExitUpgrade
	}
	return 0
}

func TestSupervisorHandoffAndCrashRecovery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bin")
	if e := settings.Ensure(dir); e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	helper := filepath.Join(dir, "omgvelad.exe")
	daemon := filepath.Join(dir, "omgvela.exe")
	if e = service.Copy(exe, daemon); e != nil {
		t.Fatal(e)
	}
	if b, e := exec.Command("go", "build", "-ldflags=-H=windowsgui", "-o", helper, ".").CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	run := func(marker string) {
		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, helper)
		c.Dir = dir
		if e := c.Run(); e != nil {
			t.Fatal(e)
		}
		for ctx.Err() == nil {
			if _, e := os.Stat(filepath.Join(dir, marker)); e == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("supervisor timed out", marker)
	}
	run("parent-2")
	seen := map[string]bool{}
	for i := 0; i <= 2; i++ {
		b, e := os.ReadFile(filepath.Join(dir, "parent-"+strconv.Itoa(i)))
		id := strings.TrimSpace(string(b))
		if e != nil || id == "" || seen[id] {
			t.Fatal("missing handoff", e, id)
		}
		seen[id] = true
	}
	if e := service.Copy(daemon, daemon+".old"); e != nil {
		t.Fatal(e)
	}
	if e := settings.Write(filepath.Join(dir, "upgrade.json"), []byte(`{"stage":"swapped","from":"1.0.0","to":"1.1.0"}`)); e != nil {
		t.Fatal(e)
	}
	run("restored")
}
