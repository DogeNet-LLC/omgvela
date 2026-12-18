package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

const unitName = "omgvela.service"

// adapter drives systemd: the user's manager, or the machine's in system mode.
type adapter struct {
	m     Manager
	file  string   // the unit file
	scope []string // "--user" for the user's manager
}

func newAdapter(m Manager) (adapter, error) {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return adapter{}, ErrUnsupported
	}
	if m.System {
		if os.Geteuid() != 0 {
			return adapter{}, errSystem
		}
		return adapter{m: m, file: filepath.Join("/etc/systemd/system", unitName)}, nil
	}
	if os.Geteuid() == 0 {
		return adapter{}, errors.New("manage the system service with --system, or run as a non-root user")
	}
	conf, err := os.UserConfigDir()
	if err != nil {
		return adapter{}, err
	}
	return adapter{m: m, file: filepath.Join(conf, "systemd/user", unitName), scope: []string{"--user"}}, nil
}

func (a adapter) systemctl(ctx context.Context, args ...string) (string, error) {
	return run(ctx, "systemctl", slices.Concat(a.scope, args)...)
}

// linger reports whether the user's manager outlives the login session.
func (a adapter) linger(ctx context.Context) string {
	if a.m.System {
		return "n/a"
	}
	switch out, _ := run(ctx, "loginctl", "show-user", strconv.Itoa(os.Getuid()), "-p", "Linger"); out {
	case "Linger=yes":
		return "yes"
	case "Linger=no":
		return "no"
	}
	return "n/a"
}

func (a adapter) status(ctx context.Context) (control.ServiceInfo, error) {
	v := control.ServiceInfo{Manager: "systemd-user", Linger: a.linger(ctx)}
	if a.m.System {
		v.Manager = "systemd-system"
	}
	if _, err := os.Stat(a.file); err != nil {
		return v, nil
	}
	v.Installed = true
	state, err := a.systemctl(ctx, "is-active", unitName)
	v.Running = err == nil && state == "active"
	enabled, _ := a.systemctl(ctx, "is-enabled", unitName)
	v.AutoStart = enabled == "enabled"
	return v, nil
}

func (a adapter) install(ctx context.Context) error {
	if _, err := a.systemctl(ctx, "show-environment"); err != nil {
		return ErrUnsupported
	}
	if err := os.MkdirAll(filepath.Dir(a.file), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(a.file, []byte(a.m.unit()), 0644); err != nil {
		return err
	}
	if _, err := a.systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if _, err := a.systemctl(ctx, "enable", "--now", unitName); err != nil {
		return err
	}
	if a.linger(ctx) == "no" {
		// Without polkit consent this fails; status and doctor then show the command.
		_, _ = run(ctx, "loginctl", "enable-linger", strconv.Itoa(os.Getuid()))
	}
	return nil
}

func (a adapter) start(ctx context.Context) error   { return a.ctl(ctx, "start") }
func (a adapter) stop(ctx context.Context) error    { return a.ctl(ctx, "stop") }
func (a adapter) restart(ctx context.Context) error { return a.ctl(ctx, "restart") }

func (a adapter) ctl(ctx context.Context, verb string) error {
	_, err := a.systemctl(ctx, verb, unitName)
	return err
}

func (a adapter) uninstall(ctx context.Context) error {
	if _, err := os.Lstat(a.file); os.IsNotExist(err) {
		return nil
	}
	if _, err := a.systemctl(ctx, "disable", "--now", unitName); err != nil {
		return err
	}
	if err := os.Remove(a.file); err != nil && !os.IsNotExist(err) {
		return err
	}
	_, err := a.systemctl(ctx, "daemon-reload")
	return err
}

func (m Manager) unit() string {
	target := "default.target"
	quote := func(s string) string { return strconv.Quote(strings.ReplaceAll(s, "%", "%%")) }
	extra := "Environment=" + quote("OMGVELA_HOME="+m.Paths.Data)
	args := ""
	if m.System {
		target = "multi-user.target"
		args = " --system"
		extra = `DynamicUser=yes
StateDirectory=omgvela
StateDirectoryMode=0700
RuntimeDirectory=omgvela
RuntimeDirectoryMode=0700
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX`
	}
	return fmt.Sprintf(`[Unit]
Description=OhMyGPT Vela
After=network.target
[Service]
Type=notify
ExecStart=%s daemon --service%s
Restart=always
RestartSec=200ms
RestartPreventExitStatus=%d
SuccessExitStatus=%d
NoNewPrivileges=yes
%s
[Install]
WantedBy=%s
`, quote(m.exe()), args, control.ExitBusy, control.ExitUpgrade, extra, target)
}
