package app

import (
	"context"
	"net/url"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

// settingsFiles is the control.Config used when no daemon runs: it reads and
// writes the files in a data directory.
type settingsFiles string

func (dir settingsFiles) Status(context.Context) (control.Status, error) {
	s, k, err := settings.Load(string(dir), settings.Overrides{})
	if err != nil {
		return control.Status{}, err
	}
	return control.Status{Settings: visible(s), Key: control.KeyState{State: control.KeySource(k.State()), Verification: control.Unverified}}, nil
}

func (dir settingsFiles) Apply(_ context.Context, p control.Patch) error {
	return change(string(dir), p, func(s settings.Settings) error { return settings.Save(string(dir), s) })
}

func (dir settingsFiles) SetKey(_ context.Context, key string) error {
	_, k, err := settings.Load(string(dir), settings.Overrides{})
	if err != nil {
		return err
	}
	if k.Environment {
		return control.ErrKeyFromEnv
	}
	return settings.SaveKey(string(dir), scrub.New(key))
}

// change applies p to the saved settings in dir and hands the result to
// commit. It refuses a result that does not validate, as the daemon does.
func change(dir string, p control.Patch, commit func(settings.Settings) error) error {
	file, err := settings.File(dir)
	if err != nil {
		return err
	}
	next := patch(file, p)
	if next.Validate() != nil {
		return control.ErrRefused
	}
	return commit(next)
}

func patch(s settings.Settings, p control.Patch) settings.Settings {
	if p.Listen != nil {
		s.Listen.Port = p.Listen.Port
	}
	if p.LAN != nil {
		s.LAN = *p.LAN
	}
	if p.Endpoints != nil {
		s.Endpoints = *p.Endpoints
	}
	if p.Language != nil {
		s.Language = i18n.Canonical(*p.Language)
	}
	if p.LogLevel != nil {
		s.LogLevel = *p.LogLevel
	}
	if p.UpstreamProxy != nil {
		s.UpstreamProxy = *p.UpstreamProxy
	}
	return s
}

// visible is the settings as clients see them: without proxy credentials.
func visible(s settings.Settings) control.Patch {
	if u, e := url.Parse(s.UpstreamProxy); e == nil && u.User != nil {
		u.User = nil
		s.UpstreamProxy = u.String()
	}
	return control.Patch{Listen: &control.Listen{Port: s.Listen.Port}, LAN: &s.LAN, Language: &s.Language, LogLevel: &s.LogLevel, Endpoints: &s.Endpoints, UpstreamProxy: &s.UpstreamProxy}
}
