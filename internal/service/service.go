// Package service installs stable executable copies and drives the OS supervisor.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

var ErrUnsupported = errors.New("no service manager available. Use docker run --rm -v omgvela-data:/data -p 127.0.0.1:22333:22333 ghcr.io/dogenet-llc/omgvela or nohup omgvela run --no-tui &")

var errSystem = errors.New("system installation requires Linux root")

// Manager installs the executables and drives the OS supervisor through the
// adapter that manager_<os>.go implements.
type Manager struct {
	Paths   paths.Paths
	System  bool   // the Linux system unit: root manages it, a dynamic user runs it
	Version string // Install refuses to replace a newer installed copy
}

// Status never fails: an unusable supervisor reads as unsupported, with the reason in Why.
func (m Manager) Status(ctx context.Context) control.ServiceInfo {
	none := control.ServiceInfo{Manager: "none", Linger: "n/a"}
	switch {
	case Container():
		none.Why = "container"
		return none
	case !m.System && os.Geteuid() == 0:
		none.Why = "root"
		return none
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	a, err := m.adapter()
	var v control.ServiceInfo
	if err == nil {
		v, err = a.status(ctx)
	}
	if err != nil {
		none.Why = "no_systemd"
		return none
	}
	v.Supported = true
	if v.Installed {
		v.Path = m.exe()
	}
	return v
}

// Install copies this build's executables into Dir and registers them with
// the supervisor, which starts the daemon.
func (m Manager) Install(ctx context.Context) error {
	a, err := m.adapter()
	if err != nil {
		return err
	}
	if m.System && os.Geteuid() != 0 {
		return errSystem
	}
	if err := m.copyExecutables(ctx); err != nil {
		return err
	}
	return a.install(ctx)
}

func (m Manager) Start(ctx context.Context) error   { return m.do(ctx, adapter.start) }
func (m Manager) Stop(ctx context.Context) error    { return m.do(ctx, adapter.stop) }
func (m Manager) Restart(ctx context.Context) error { return m.do(ctx, adapter.restart) }

// Uninstall removes the supervisor entry and the installed files. Purge also
// removes settings, secrets, caches and logs, even where no supervisor runs.
func (m Manager) Uninstall(ctx context.Context, purge bool) error {
	if err := m.do(ctx, adapter.uninstall); err != nil && !(purge && errors.Is(err, ErrUnsupported)) {
		return err
	}
	return m.cleanup(ctx, purge)
}

func (m Manager) do(ctx context.Context, op func(adapter, context.Context) error) error {
	a, err := m.adapter()
	if err != nil {
		return err
	}
	return op(a, ctx)
}

// adapter returns the supervisor for this OS. A container has none.
func (m Manager) adapter() (adapter, error) {
	if Container() {
		return adapter{}, ErrUnsupported
	}
	return newAdapter(m)
}

func (m Manager) Dir() string {
	if m.System {
		return "/usr/local/lib/omgvela"
	}
	return m.Paths.Bin
}

// exe is the installed daemon executable.
func (m Manager) exe() string { return filepath.Join(m.Dir(), Executables[0]) }

func (m Manager) copyExecutables(ctx context.Context) error {
	if m.System {
		if err := os.MkdirAll(m.Dir(), 0755); err != nil {
			return err
		}
	} else {
		for _, d := range []string{m.Paths.Data, m.Paths.Bin, m.Paths.Log} {
			if err := settings.Ensure(d); err != nil {
				return err
			}
		}
	}
	if fi, err := os.Lstat(m.exe()); err == nil {
		if !fi.Mode().IsRegular() {
			return settings.ErrPermissions
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, m.exe(), "version", "--json").Output()
		var v struct{ Version string }
		if err != nil || json.Unmarshal(out, &v) != nil {
			return errors.New("cannot verify installed version")
		}
		if control.Compare(v.Version, m.Version) > 0 {
			return errors.New("installed service is newer, downgrade refused")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	for i, name := range Executables {
		src := exe
		if i > 0 { // Helpers ship beside the daemon.
			src = filepath.Join(filepath.Dir(exe), name)
		}
		if dst := filepath.Join(m.Dir(), name); src != dst {
			if err := Copy(src, dst); err != nil {
				return err
			}
		}
	}
	return nil
}

func Container() bool {
	for _, p := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, e := os.Stat(p); e == nil {
			return true
		}
	}
	return os.Getenv("container") != "" || os.Getenv("OMGVELA_CONTAINER") == "1"
}

// Notify tells systemd the daemon is ready. Other supervisors never set NOTIFY_SOCKET.
func Notify() error {
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		return nil
	}
	c, e := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if e != nil {
		return e
	}
	defer c.Close()
	_, e = c.Write([]byte("READY=1"))
	return e
}

func Copy(src, dst string) error {
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	defer f.Close()
	tmp, e := os.CreateTemp(filepath.Dir(dst), ".stage-*")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	if _, e = io.Copy(tmp, f); e == nil {
		e = tmp.Chmod(0755)
	}
	if e == nil {
		e = tmp.Sync()
	}
	ce := tmp.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(tmp.Name(), dst)
}
