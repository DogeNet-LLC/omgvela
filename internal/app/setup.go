package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/cli"
	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/doctor"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
	"github.com/DogeNet-LLC/omgvela/internal/pool"
	"github.com/DogeNet-LLC/omgvela/internal/remote"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
	"github.com/DogeNet-LLC/omgvela/internal/service"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
	"github.com/DogeNet-LLC/omgvela/internal/tui"
)

func (a application) ServiceInfo() control.ServiceInfo { return a.manager.Status(a.ctx) }

func (a application) bootstrapDialer(s settings.Settings, reg *scrub.Registry) dial.Dialer {
	if a.clientDialer != nil {
		return a.clientDialer
	}
	return dial.New(dial.Options{AllowPrivate: s.AllowPrivate, UpstreamProxy: s.UpstreamProxy, Registry: reg})
}

func (a application) Doctor(ctx context.Context) control.DoctorReport {
	in := doctor.ClientInput{Local: a.version, Service: a.ServiceInfo(), UID: os.Getuid(), Windows: runtime.GOOS == "windows"}
	if h, err := a.client.Hello(ctx); err == nil {
		in.Hello = &h
		if h.Compatible() {
			if status, err := a.client.Status(ctx); err == nil {
				in.Status = &status
			}
			if report, err := a.client.Doctor(ctx); err == nil {
				return doctor.Merge(report, doctor.Client(in))
			}
		}
	}
	s, k, err := settings.Load(a.p.Data, settings.Overrides{})
	origins, _ := remote.Origins(s.ConfigURLs)
	fallback := doctor.Input{
		Version: a.version, Mode: control.ModeOffline,
		Paths: a.p, System: a.manager.System,
		Settings: s, SettingsErr: err,
		KeyState: control.KeySource(k.State()), Origins: origins,
		Dialer: a.bootstrapDialer(s, new(scrub.Registry)),
	}
	if in.Hello != nil {
		fallback.Mode, fallback.Version = in.Hello.Mode, in.Hello.Version
		if in.Status != nil {
			fallback.Listeners = in.Status.Listeners
		}
	}
	return doctor.Merge(doctor.Run(ctx, fallback), doctor.Client(in))
}

func (a application) FirstRun() bool {
	return !a.manager.System && shouldOnboard(a.p.Data, service.Container(), a.ServiceInfo)
}

func shouldOnboard(data string, container bool, describe func() control.ServiceInfo) bool {
	if container || os.Getenv("OMGVELA_NO_ONBOARDING") == "1" {
		return false
	}
	for _, k := range []string{"LISTEN", "API_KEY", "API_KEY_FILE", "CONFIG_URLS", "ENDPOINTS", "UPSTREAM_PROXY"} {
		if _, ok := os.LookupEnv("OMGVELA_" + k); ok {
			return false
		}
	}
	for _, file := range []string{"settings.json", "secrets.json"} {
		if _, e := os.Lstat(filepath.Join(data, file)); !os.IsNotExist(e) {
			return false
		}
	}
	return !describe().Installed
}

func (a application) checkPort(port int, lan bool) error { return doctor.CheckPort(port, lan) }

func (a application) verifyKey(ctx context.Context, key string) control.KeyState {
	ctx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	v := control.KeyState{Verification: control.Unverified}
	s, _, err := settings.Load(a.p.Data, settings.Overrides{})
	if err != nil {
		return v
	}
	reg := new(scrub.Registry)
	p := pool.New(a.bootstrapDialer(s, reg))
	defer p.Close()
	c, err := remote.New(p, "", s.ConfigURLs, nil, scrub.New(key), reg)
	if err != nil {
		return v
	}
	if err = c.Private(ctx); errors.Is(err, remote.ErrRejected) {
		v.Verification = control.Rejected
	} else if err == nil {
		v.Verification = control.Accepted
		for _, ep := range c.Config().Endpoints {
			if ep.Tier == core.TierPrivate {
				v.PrivateEndpoints++
			}
		}
	}
	return v
}

// Setup runs the setup wizard, then the dashboard or a foreground daemon.
func (a application) Setup(ctx context.Context) (int, error) {
	o := tui.OnboardOptions{Detected: i18n.Detect(os.Getenv), Service: a.ServiceInfo()}
	var cfg control.Config = settingsFiles(a.p.Data)
	if h, e := a.client.Hello(ctx); e == nil {
		if !h.Compatible() {
			return 4, nil
		}
		o.Hello, cfg = &h, a.client
	}
	st, err := cfg.Status(ctx)
	if err != nil {
		return 1, err
	}
	o.Current, o.Key = st.Settings, st.Key
	o.Hooks = tui.OnboardHooks{CheckPort: a.checkPort, VerifyKey: a.verifyKey, Save: func(p control.Patch, key string) error {
		if e := cfg.Apply(ctx, p); e != nil || key == "" {
			return e
		}
		return cfg.SetKey(ctx, key)
	}, Install: func(ctx context.Context) (control.Hello, error) {
		installer := a
		installer.ctx = ctx
		op := control.ServiceInstall
		if a.manager.Status(ctx).Installed {
			op = control.ServiceStart
		}
		if _, e := installer.Service(op); e != nil {
			return control.Hello{}, e
		}
		return a.client.Await(ctx, 30*time.Second)
	}}
	r, err := tui.RunOnboarding(ctx, o)
	switch {
	case r.Aborted:
		return 130, nil
	case err != nil:
		return 1, err
	case !r.Done:
		return 0, nil
	case o.Hello != nil:
		_, err = a.ui(ctx, *o.Hello, false, false)
	case r.Service:
		_, err = a.ui(ctx, r.Hello, false, true)
	default:
		return a.Start(cli.RunOptions{Welcome: true})
	}
	return 0, err
}
