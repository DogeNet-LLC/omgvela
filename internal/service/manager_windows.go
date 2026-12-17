package service

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

// Executables are the files a service install copies side by side and an
// upgrade replaces. The first runs the daemon; omgvelad.exe supervises it
// from the Run key.
var Executables = []string{"omgvela.exe", "omgvelad.exe"}

const (
	runKey  = `Software\Microsoft\Windows\CurrentVersion\Run`
	runName = "OhMyGPT Vela"
)

// adapter starts omgvelad.exe from the user's Run key. No process manager
// owns the supervisor, so the daemon itself is asked to stop.
type adapter struct{ m Manager }

func newAdapter(m Manager) (adapter, error) {
	if m.System {
		return adapter{}, errSystem
	}
	return adapter{m}, nil
}

func (a adapter) supervisor() string { return filepath.Join(a.m.Dir(), Executables[1]) }

// daemon reaches the service over the same control socket that its paths name.
func (a adapter) daemon() control.Client { return control.Client{Paths: a.m.Paths} }

func (a adapter) status(ctx context.Context) (control.ServiceInfo, error) {
	v := control.ServiceInfo{Manager: "windows-run", Linger: "n/a"}
	h, err := a.daemon().Hello(ctx)
	v.Running = err == nil && h.Mode == control.ModeService
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runName)
	v.Installed, v.AutoStart = err == nil, err == nil
	return v, nil
}

func (a adapter) install(ctx context.Context) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.SetStringValue(runName, `"`+a.supervisor()+`"`); err != nil {
		return err
	}
	return a.start(ctx)
}

// start launches the supervisor detached so that it outlives this process.
func (a adapter) start(context.Context) error {
	cmd := exec.Command(a.supervisor())
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// stop shuts a running service daemon down and waits until it is gone; its
// supervisor then exits on the clean status.
func (a adapter) stop(ctx context.Context) error {
	d := a.daemon()
	if h, err := d.Hello(ctx); err != nil || h.Mode != control.ModeService {
		return nil
	}
	if err := d.Shutdown(ctx, 10*time.Second); err != nil {
		return err
	}
	d.AwaitGone(ctx, 12*time.Second)
	return nil
}

func (a adapter) restart(ctx context.Context) error {
	if err := a.stop(ctx); err != nil {
		return err
	}
	return a.start(ctx)
}

func (a adapter) uninstall(ctx context.Context) error {
	if err := a.stop(ctx); err != nil {
		return err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(runName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
