// Package app is the composition root for the local service and its clients.
package app

import (
	"context"
	"errors"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/DogeNet-LLC/omgvela/internal/cli"
	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/doctor"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/service"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
	"github.com/DogeNet-LLC/omgvela/internal/tui"
	"github.com/DogeNet-LLC/omgvela/internal/upgrade"
)

type application struct {
	ctx                  context.Context
	version, commit, exe string
	p                    paths.Paths
	manager              service.Manager
	client               control.Client
	clientDialer         dial.Dialer // optional override for bootstrap connections
	tty                  bool
}

func useSystem(goos string, euid int, container bool, home string, hasSystemd bool) bool {
	return goos == "linux" && euid == 0 && !container && home == "" && hasSystemd
}

func defaultSystem() bool {
	_, err := os.Stat("/run/systemd/system")
	return useSystem(runtime.GOOS, os.Geteuid(), service.Container(), os.Getenv("OMGVELA_HOME"), err == nil)
}

func (a *application) refreshPaths() {
	if !a.manager.System {
		return
	}
	if p, err := paths.Resolve(true); err == nil {
		a.p = p
		a.manager.Paths = p
		a.client.Paths = p
	}
}

func Main(version, commit string, args []string) int {
	system := false
	for i, v := range args {
		if v == "--system" {
			system = true
			args = append(args[:i], args[i+1:]...)
			break
		}
	}
	if !system {
		system = defaultSystem()
	}
	p, err := paths.Resolve(system)
	if err != nil {
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	styled := term.IsTerminal(int(os.Stdout.Fd()))
	a := application{
		ctx: ctx, version: version, commit: commit, exe: exe, p: p,
		manager: service.Manager{Paths: p, System: system, Version: version},
		client:  control.Client{Paths: p}, tty: styled && term.IsTerminal(int(os.Stdin.Fd())),
	}
	var file settings.Settings
	if _, err := os.Lstat(filepath.Join(p.Data, "settings.json")); err == nil {
		file, _ = settings.File(p.Data)
	}
	width, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || width < 1 {
		width = 80
	}
	t := cli.Terminal{
		Cat: i18n.For(i18n.Resolve(file.Language, os.Getenv)), In: os.Stdin, Out: os.Stdout, Err: os.Stderr,
		Styled: styled, Color: styled && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb", Width: min(100, width), TTY: a.tty,
	}
	return cli.Env{Terminal: t, Host: a, Client: a.client, Files: settingsFiles(p.Data), Version: version, Commit: commit}.Run(ctx, args)
}

func (a application) Attach(h control.Hello) error {
	_, err := a.ui(a.ctx, h, false, false)
	return err
}

func (a application) Selftest() error {
	if e := doctor.Storage(a.p, a.manager.System); e != nil {
		return e
	}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return e
	}
	l.Close()
	d, e := os.MkdirTemp("", "vela-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(d)
	ctx, cancel := context.WithTimeout(a.ctx, 3*time.Second)
	defer cancel()
	return control.Selftest(ctx, paths.Paths{Data: filepath.Join(d, "data"), Run: filepath.Join(d, "run")})
}

func (a application) Recover() (bool, error) {
	u := upgrade.Upgrade{Store: upgrade.Store{Dir: a.manager.Dir(), System: a.manager.System}, Daemon: a.client, Supervisor: a.manager}
	return u.Recover(a.ctx)
}

func (a application) Upgrade(force bool, opt control.Restart) error {
	u := upgrade.Upgrade{Store: upgrade.Store{Dir: a.manager.Dir(), System: a.manager.System}, Daemon: a.client, Supervisor: a.manager,
		Source: a.exe, Version: a.version, Force: force, Restart: opt}
	return u.Run(a.ctx)
}

// manage maps the cli and tui service operations onto the supervisor, adding
// the policy every OS shares: never install over or uninstall under a
// foreground instance, and never start a second daemon.
func (a application) Service(op control.ServiceOp) (string, error) {
	if op == control.ServiceUpgrade {
		return "", a.Upgrade(false, control.DefaultRestart)
	}
	h, helloErr := a.client.Hello(a.ctx)
	var err error
	switch op {
	case control.ServiceStatus:
		v := a.ServiceInfo()
		if !v.Supported {
			err = service.ErrUnsupported
			break
		}
		msg := "not installed"
		if v.Installed {
			msg = v.Manager + " stopped"
			if v.Running {
				msg = v.Manager + " running"
			}
			if v.Linger != "n/a" {
				msg += " Linger=" + v.Linger
			}
		}
		if helloErr == nil {
			msg += " · " + h.Version
		}
		return msg, nil
	case control.ServiceInstall:
		if service.Container() {
			err = service.ErrUnsupported
			break
		}
		if helloErr == nil {
			return "", control.HTTPError(409)
		}
		if err = a.manager.Install(a.ctx); err == nil && a.ServiceInfo().Linger == "no" {
			return "Service stops at logout. Run sudo loginctl enable-linger " + strconv.Itoa(os.Getuid()), nil
		}
	case control.ServiceUninstall, control.ServicePurge:
		if helloErr == nil && h.Mode != control.ModeService {
			return "", control.HTTPError(409)
		}
		err = a.manager.Uninstall(a.ctx, op == control.ServicePurge)
	case control.ServiceStart:
		if helloErr == nil {
			return "already running", nil
		}
		err = a.manager.Start(a.ctx)
	case control.ServiceStop:
		err = a.manager.Stop(a.ctx)
	case control.ServiceRestart:
		err = a.manager.Restart(a.ctx)
	}
	if errors.Is(err, service.ErrUnsupported) {
		return "", errors.Join(cli.ErrManager, err)
	}
	return "", err
}

func (a application) ui(ctx context.Context, h control.Hello, own, welcome bool) (bool, error) {
	return tui.Run(ctx, tui.Options{
		Client: a.client, Hello: h,
		Local: a.version, Foreground: own,
		Action:  a.Service,
		Welcome: welcome, ServiceInfo: a.ServiceInfo,
		Doctor: a.Doctor, CheckPort: a.checkPort,
	})
}
