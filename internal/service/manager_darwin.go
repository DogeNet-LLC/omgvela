package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

const label = "com.ohmygpt.vela"

// adapter drives the user's launchd LaunchAgent.
type adapter struct {
	m          Manager
	file       string // the property list in ~/Library/LaunchAgents
	domain, id string // gui/<uid> and gui/<uid>/<label>
}

func newAdapter(m Manager) (adapter, error) {
	if m.System {
		return adapter{}, errSystem
	}
	if os.Geteuid() == 0 {
		return adapter{}, errors.New("manage the LaunchAgent without sudo")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return adapter{}, err
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	return adapter{m: m, file: filepath.Join(home, "Library", "LaunchAgents", label+".plist"), domain: domain, id: domain + "/" + label}, nil
}

func launchctl(ctx context.Context, args ...string) error {
	_, err := run(ctx, "launchctl", args...)
	return err
}

// loaded reports whether launchd holds the job; KeepAlive keeps a loaded job running.
func (a adapter) loaded(ctx context.Context) bool { return launchctl(ctx, "print", a.id) == nil }

func (a adapter) status(ctx context.Context) (control.ServiceInfo, error) {
	v := control.ServiceInfo{Manager: "launchd", Linger: "n/a"}
	if _, err := os.Stat(a.file); err == nil {
		v.Installed, v.AutoStart, v.Running = true, true, a.loaded(ctx)
	}
	return v, nil
}

func (a adapter) install(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(a.file), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(a.file, []byte(a.m.plist()), 0600); err != nil {
		return err
	}
	return a.start(ctx)
}

func (a adapter) start(ctx context.Context) error {
	if a.loaded(ctx) {
		return launchctl(ctx, "kickstart", a.id)
	}
	return launchctl(ctx, "bootstrap", a.domain, a.file)
}

func (a adapter) daemon() control.Client { return control.Client{Paths: a.m.Paths} }

// waitStopped waits for launchd to finish unloading the job and for any
// service daemon to finish draining and close its control socket.
func (a adapter) waitStopped(ctx context.Context) {
	waitCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	d := a.daemon()
	for {
		if waitCtx.Err() != nil {
			return
		}
		h, err := d.Hello(waitCtx)
		if !(err == nil && h.Mode == control.ModeService) && !a.loaded(waitCtx) {
			return
		}
		select {
		case <-waitCtx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (a adapter) stop(ctx context.Context) error {
	if err := launchctl(ctx, "bootout", a.id); err != nil {
		return err
	}
	a.waitStopped(ctx)
	return nil
}

func (a adapter) restart(ctx context.Context) error { return launchctl(ctx, "kickstart", "-k", a.id) }

func (a adapter) uninstall(ctx context.Context) error {
	if _, err := os.Lstat(a.file); os.IsNotExist(err) {
		return nil
	}
	if a.loaded(ctx) {
		if err := launchctl(ctx, "bootout", a.id); err != nil && a.loaded(ctx) {
			return err
		}
	}
	a.waitStopped(ctx)
	if err := os.Remove(a.file); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (m Manager) plist() string {
	escape := func(v string) string { var b bytes.Buffer; xml.EscapeText(&b, []byte(v)); return b.String() }
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>daemon</string><string>--service</string></array>
<key>EnvironmentVariables</key><dict><key>OMGVELA_HOME</key><string>%s</string></dict>
<key>RunAtLoad</key><true/><key>KeepAlive</key><true/>
<key>StandardOutPath</key><string>%s/service.log</string>
<key>StandardErrorPath</key><string>%s/service.log</string>
</dict></plist>
`, label, escape(m.exe()), escape(m.Paths.Data), escape(m.Paths.Log), escape(m.Paths.Log))
}
