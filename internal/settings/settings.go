package settings

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
)

type Listen struct {
	Port int `json:"port"`
}

type Settings struct {
	Schema        int      `json:"schema"`
	Listen        Listen   `json:"listen"`
	LAN           bool     `json:"lan"`
	Language      string   `json:"language"`
	Endpoints     []string `json:"endpoints,omitempty"`
	ConfigURLs    []string `json:"configUrls,omitempty"`
	UpstreamProxy string   `json:"upstreamProxy,omitempty"`
	AllowPrivate  bool     `json:"-"`
	LogLevel      string   `json:"logLevel,omitempty"`
	LogFormat     string   `json:"logFormat,omitempty"`
}

type Credentials struct {
	Key         scrub.Secret
	Environment bool
}

// State names the key source: unset, environment or file.
func (c Credentials) State() string {
	switch {
	case c.Environment:
		return "environment"
	case c.Key.Reveal() != "":
		return "file"
	}
	return "unset"
}

type secrets struct {
	Schema int    `json:"schema"`
	APIKey string `json:"apiKey"`
}

var ErrInvalid = errors.New("invalid schema or settings")

func Defaults() Settings { return Settings{Schema: 1, Listen: Listen{22333}, Language: "auto"} }
func (s Settings) Validate() error {
	if s.Schema < 1 || s.Listen.Port < 1 || s.Listen.Port > 65535 || len(s.ConfigURLs) > 8 || len(s.Endpoints) > 32 {
		return ErrInvalid
	}
	if s.Schema == 1 {
		switch strings.ToLower(s.LogLevel) {
		case "", "info", "warn", "error", "debug":
		default:
			return ErrInvalid
		}
		switch s.LogFormat {
		case "", "text", "json":
		default:
			return ErrInvalid
		}
		if !i18n.Valid(s.Language) {
			return ErrInvalid
		}
	}
	if _, err := dial.Proxy(s.UpstreamProxy, nil); err != nil {
		return err
	}
	for _, list := range [][]string{s.ConfigURLs, s.Endpoints} {
		for _, v := range list {
			if _, e := core.ParseBase(v, false); e != nil {
				return e
			}
		}
	}
	return nil
}

func writable(dir, name string) error {
	b, err := Read(filepath.Join(dir, name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var h struct{ Schema int }
	if json.Unmarshal(b, &h) != nil || h.Schema != 1 {
		return ErrInvalid
	}
	return nil
}

func Save(dir string, s Settings) error {
	if s.Schema != 1 {
		return ErrInvalid
	}
	if err := writable(dir, "settings.json"); err != nil {
		return err
	}
	if e := s.Validate(); e != nil {
		return e
	}
	b, e := json.MarshalIndent(s, "", "  ")
	if e != nil {
		return e
	}
	return Write(filepath.Join(dir, "settings.json"), b)
}

func SaveKey(dir string, key scrub.Secret) error {
	if err := writable(dir, "secrets.json"); err != nil {
		return err
	}
	if strings.ContainsAny(key.Reveal(), "\r\n") {
		return ErrInvalid
	}
	b, e := json.Marshal(secrets{1, key.Reveal()})
	if e != nil {
		return e
	}
	return Write(filepath.Join(dir, "secrets.json"), b)
}

// File returns the persisted settings without process overrides.
func File(dir string) (Settings, error) {
	s := Defaults()

	if e := Ensure(dir); e != nil {
		return s, e
	}
	b, e := Read(filepath.Join(dir, "settings.json"))
	if e == nil {
		s.Schema = 0
		if json.Unmarshal(b, &s) != nil {
			return s, ErrInvalid
		}
	} else if !os.IsNotExist(e) {
		return s, e
	}
	return s, nil
}

// Overrides are the run command's flags. Each replaces its environment
// variable, which in turn beats the file.
type Overrides struct {
	Listen    string // as OMGVELA_LISTEN
	LogFormat string // as OMGVELA_LOG_FORMAT
}

// OverrideError names the flag or environment variable whose value is invalid.
type OverrideError struct{ Name string }

func (e OverrideError) Error() string { return e.Name + " has an invalid value" }

// Effective applies the overrides to s. When s is valid and an override makes
// it invalid, the error is an OverrideError naming that override.
func Effective(s Settings, o Overrides) (Settings, error) {
	if e := s.Validate(); e != nil {
		return s, e
	}
	listen, name := o.Listen, "--listen"
	if listen == "" {
		listen, name = os.Getenv("OMGVELA_LISTEN"), "OMGVELA_LISTEN"
	}
	if listen != "" {
		host, port, e := net.SplitHostPort(listen)
		s.Listen.Port, _ = strconv.Atoi(port)
		s.LAN = host == "0.0.0.0"
		if e != nil || host != "127.0.0.1" && !s.LAN || s.Validate() != nil {
			return s, OverrideError{name}
		}
	}
	// OMGVELA_LANG overrides the saved language only when it names a supported
	// locale; empty, "auto" and unsupported values keep the saved setting.
	if v := os.Getenv("OMGVELA_LANG"); v != "" {
		if _, ok := i18n.Parse(v); ok {
			s.Language = v
		}
	}
	format, formatSet := os.LookupEnv("OMGVELA_LOG_FORMAT")
	name = "OMGVELA_LOG_FORMAT"
	if o.LogFormat != "" {
		format, formatSet, name = o.LogFormat, true, "--log-format"
	}
	if formatSet {
		if s.LogFormat = format; s.Validate() != nil {
			return s, OverrideError{name}
		}
	}
	for _, item := range []struct {
		name string
		dest *string
	}{
		{"OMGVELA_LOG_LEVEL", &s.LogLevel},
		{"OMGVELA_UPSTREAM_PROXY", &s.UpstreamProxy},
	} {
		if v, ok := os.LookupEnv(item.name); ok {
			if *item.dest = v; s.Validate() != nil {
				return s, OverrideError{item.name}
			}
		}
	}
	for _, item := range []struct {
		name string
		dest *[]string
	}{
		{"OMGVELA_CONFIG_URLS", &s.ConfigURLs},
		{"OMGVELA_ENDPOINTS", &s.Endpoints},
	} {
		if v := os.Getenv(item.name); v != "" {
			if *item.dest = strings.Split(v, ","); s.Validate() != nil {
				return s, OverrideError{item.name}
			}
		}
	}
	s.AllowPrivate = os.Getenv("OMGVELA_ALLOW_PRIVATE_ADDRESSES") == "1"
	return s, nil
}

// Load reads the settings and the API key, then applies the overrides, so an
// OverrideError still comes with the stored files read.
func Load(dir string, o Overrides) (Settings, Credentials, error) {
	s, e := File(dir)
	if e != nil {
		return s, Credentials{}, e
	}
	c, e := credentials(dir)
	if e != nil {
		return s, c, e
	}
	s, e = Effective(s, o)
	return s, c, e
}

func credentials(dir string) (Credentials, error) {
	if v := os.Getenv("OMGVELA_API_KEY"); v != "" {
		if strings.ContainsAny(v, "\r\n") {
			return Credentials{}, OverrideError{"OMGVELA_API_KEY"}
		}
		return Credentials{scrub.New(v), true}, nil
	}
	if f := os.Getenv("OMGVELA_API_KEY_FILE"); f != "" {
		fh, e := os.Open(f)
		if e != nil {
			return Credentials{}, e
		}
		defer fh.Close()
		b, e := io.ReadAll(io.LimitReader(fh, 1<<20+1))
		if e != nil {
			return Credentials{}, e
		}
		v := strings.TrimSpace(string(b))
		if len(b) > 1<<20 || strings.ContainsAny(v, "\r\n") {
			return Credentials{}, OverrideError{"OMGVELA_API_KEY_FILE"}
		}
		return Credentials{scrub.New(v), true}, nil
	}
	b, e := Read(filepath.Join(dir, "secrets.json"))
	if os.IsNotExist(e) {
		return Credentials{}, nil
	}
	if e != nil {
		return Credentials{}, e
	}
	var k secrets
	if json.Unmarshal(b, &k) != nil || k.Schema < 1 {
		return Credentials{}, ErrInvalid
	}
	return Credentials{Key: scrub.New(k.APIKey)}, nil
}
