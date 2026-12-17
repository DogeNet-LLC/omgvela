package upgrade

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/service"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

// supervisor restarts onto whatever image is installed, unless broken.
type supervisor struct {
	h                      control.Hello
	bin                    string
	broken                 bool
	starts, stops, deletes int
}

func (s *supervisor) Hello(context.Context) (control.Hello, error) { return s.h, nil }
func (s *supervisor) Stop(context.Context) error                   { s.stops++; return nil }
func (s *supervisor) Start(context.Context) error                  { s.starts++; return nil }
func (s *supervisor) CancelRestart(context.Context) error          { s.deletes++; return nil }
func (s *supervisor) RestartProgress(context.Context) (control.Progress, error) {
	return control.Progress{}, nil
}
func (s *supervisor) Restart(context.Context, control.Restart) error {
	if s.broken {
		return nil
	}
	b, e := exec.Command(s.bin, "selftest").Output()
	if e != nil {
		return e
	}
	var v struct{ Version string }
	if e = json.Unmarshal(b, &v); e != nil {
		return e
	}
	s.h.Version = v.Version
	s.h.PID++
	return nil
}

func shortVerify(t *testing.T, d time.Duration) {
	old := verifyTimeout
	verifyTimeout = d
	t.Cleanup(func() { verifyTimeout = old })
}

func TestBinaryUpgradeAndRollback(t *testing.T) {
	shortVerify(t, time.Second)
	root := t.TempDir()
	src := filepath.Join(root, "candidate")
	if runtime.GOOS == "windows" {
		src += ".exe"
	}
	cmd := exec.Command("go", "build", "-ldflags=-X main.version=1.1.0", "-o", src, "../../cmd/omgvela")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	t.Setenv("OMGVELA_HOME", filepath.Join(root, "home"))
	t.Setenv("OMGVELA_API_KEY", "sk-test-0000")
	for _, helper := range service.Executables[1:] {
		if e := service.Copy(src, filepath.Join(root, helper)); e != nil {
			t.Fatal(e)
		}
	}
	for _, fail := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), "bin")
		if e := settings.Ensure(dir); e != nil {
			t.Fatal(e)
		}
		mock := &supervisor{bin: filepath.Join(dir, service.Executables[0]), broken: fail, h: control.Hello{Version: "1.0.0", Mode: "service", PID: 123}}
		u := Upgrade{Store: Store{Dir: dir}, Daemon: mock, Supervisor: mock, Source: src, Version: "1.1.0", Restart: control.Restart{Timeout: "cancel"}}
		for _, p := range u.targets() {
			if e := os.WriteFile(p, []byte("previous"), 0755); e != nil {
				t.Fatal(e)
			}
		}
		e := u.Run(t.Context())
		if (e != nil) != fail {
			t.Fatal(fail, e)
		}
		if u.Pending() || exists(mock.bin+".old") {
			t.Fatal("incomplete transaction")
		}
		if fail {
			if b, _ := os.ReadFile(mock.bin); string(b) != "previous" || mock.starts != 0 || mock.stops != 0 || mock.deletes != 1 {
				t.Fatal("rollback")
			}
		} else if mock.h.Version != "1.1.0" {
			t.Fatal("health check")
		}
		if !fail {
			u.Force = true
			var before os.FileInfo
			if len(u.targets()) > 1 {
				helper := u.targets()[1]
				before, _ = os.Stat(helper)
				if err := os.WriteFile(helper+".old", []byte("obsolete"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := u.Run(t.Context()); err != nil {
				t.Fatal("second upgrade", err)
			}
			if len(u.targets()) > 1 {
				after, err := os.Stat(u.targets()[1])
				if err != nil || !os.SameFile(before, after) {
					t.Fatal("identical helper replaced")
				}
			}
		}
		u.Version = "0.9.0"
		u.Force = true
		if u.Run(t.Context()) == nil {
			t.Fatal("downgrade")
		}
	}
}

func TestConcurrentUpgradeRefused(t *testing.T) {
	u := Upgrade{Store: Store{Dir: filepath.Join(t.TempDir(), "bin")}}
	if err := settings.Ensure(u.Dir); err != nil {
		t.Fatal(err)
	}
	lock, e := u.lock()
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Close()
	if err := u.Run(t.Context()); err != settings.ErrLocked {
		t.Fatal(err)
	}
}
