package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

var allowed = strings.Fields("port next mode manager pid cli service version stage class ok total ms revision age count healthy names uid")
var safeValue = regexp.MustCompile("^[A-Za-z0-9_.,:/ -]{0,64}$")

type fake map[core.EndpointID]error

func (f fake) Dial(ctx context.Context, ep core.Endpoint) (*dial.Conn, dial.Timings, error) {
	d, ok := ctx.Deadline()
	if !ok || time.Until(d) > 5*time.Second {
		panic("missing deadline")
	}
	return nil, dial.Timings{DNS: time.Millisecond, TCP: 2 * time.Millisecond, TLS: 3 * time.Millisecond}, f[ep.ID]
}

func input(t *testing.T) Input {
	dir := filepath.Join(t.TempDir(), "distinctive-account")
	s := settings.Defaults()
	return Input{Paths: paths.Paths{Data: dir, Cache: filepath.Join(dir, "cache")}, Version: "1.0.0", Mode: "offline", Settings: s, Dialer: fake{}, Origins: []core.Endpoint{{ID: "a"}, {ID: "b"}}, Getenv: func(string) string { return "" }}
}

func TestDoctorChecks(t *testing.T) {
	want := map[string]string{}
	for status, codes := range map[string]string{
		"ok":   "running match service_newer listening port_free storage_ok settings_ok settings_env reachable tls_ok config_fresh routes_ok proxy_env_none proxy_env_used loopback_ok key_accepted service_running linger_on",
		"warn": "not_running cli_newer update_available lan_open partial config_stale routes_degraded proxy_env_ignored proxy_env_empty loopback_proxied service_stopped linger_off",
		"fail": "incompatible update_required port_in_use port_denied storage_unsafe storage_unreadable settings_invalid settings_override_invalid dns_failed dns_guard tcp_failed proxy_failed tls_cert_invalid tls_handshake config_missing routes_none key_rejected",
		"skip": "tls_skipped key_unset key_unverified service_not_installed service_unsupported linger_na",
	} {
		for _, code := range strings.Fields(codes) {
			want[code] = status
		}
	}
	fixes := map[string]string{
		"not_running":           "omgvela",
		"cli_newer":             "omgvela upgrade",
		"service_newer":         "npx omgvela@latest",
		"incompatible":          "npx omgvela@latest",
		"update_available":      "npx omgvela@latest",
		"update_required":       "npx omgvela@latest",
		"lan_open":              "omgvela config set lan false",
		"port_denied":           "omgvela config set listen.port 22333",
		"storage_unsafe":        "omgvela selftest",
		"storage_unreadable":    "omgvela selftest",
		"settings_invalid":      "omgvela config set language auto",
		"proxy_failed":          "omgvela config set upstream.proxy \"\"",
		"routes_none":           "omgvela probe",
		"routes_degraded":       "omgvela probe",
		"proxy_env_ignored":     "omgvela config set upstream.proxy env",
		"proxy_env_empty":       "omgvela config set upstream.proxy \"\"",
		"loopback_proxied":      "export NO_PROXY=127.0.0.1,localhost",
		"key_rejected":          "omgvela key set",
		"service_stopped":       "omgvela service start",
		"service_not_installed": "omgvela service install",
		"linger_off":            "sudo loginctl enable-linger 42",
	}
	seen := map[string]bool{}
	expect := func(list []control.DoctorCheck, codes string) {
		t.Helper()
		for _, code := range strings.Fields(codes) {
			i := slices.IndexFunc(list, func(v control.DoctorCheck) bool { return v.Code == code })
			if i < 0 {
				t.Fatalf("missing %s in %+v", code, list)
			}
			v := list[i]
			seen[code] = true
			if v.Status != want[code] || v.Fix != fixes[code] || v.Group == "" || v.ID == "" {
				t.Fatal(v)
			}
			for _, l := range i18n.Locales {
				s := i18n.For(l).DoctorMessage(code, v.Params)
				if strings.ContainsAny(s, "{}") || scrub.Verify([]byte(s)) != nil {
					t.Fatal(l, code, s)
				}
			}
		}
	}
	in := input(t)
	run := func(codes string) { expect(Run(t.Context(), in).Checks, codes) }
	run("settings_ok storage_ok reachable tls_ok key_unset proxy_env_none")
	for _, v := range []struct {
		s           dial.Stage
		class, code string
	}{
		{dial.StageDNS, "guard", "dns_guard tls_skipped"},
		{dial.StageDNS, "no_such_host", "dns_failed"},
		{dial.StageProxy, "refused", "proxy_failed"},
		{dial.StageTCP, "timeout", "tcp_failed"},
		{dial.StageTLS, "cert_invalid", "tls_cert_invalid"},
		{dial.StageTLS, "handshake", "tls_handshake"}} {
		e := &dial.Error{Stage: v.s, Class: v.class}
		in.Dialer = fake{"a": e, "b": e}
		run(v.code)
		in.Dialer = fake{"b": e}
		run("partial tls_ok")
	}
	in.Settings.UpstreamProxy = "env"
	run("proxy_env_empty")
	in.Getenv = func(k string) string {
		return map[string]string{"HTTPS_PROXY": "http://user:pass@proxy.example.test:8080", "OMGVELA_LANG": "ja"}[k]
	}
	run("proxy_env_used settings_env")
	in.Settings.UpstreamProxy = ""
	in.SettingsErr = settings.ErrInvalid
	run("proxy_env_ignored settings_invalid")
	in.SettingsErr = settings.OverrideError{Name: "OMGVELA_LISTEN"}
	run("proxy_env_ignored settings_override_invalid")
	in.SettingsErr = nil
	in.KeyState = "file"
	run("key_unverified")
	in.Verification = "accepted"
	in.PrivateEndpoints = 3
	v := &Online{Port: 22333, RefreshSeconds: 60}
	in.Online = v
	in.Verification = "unverified"
	want["key_unverified"] = "warn"
	run("key_unverified")
	in.Verification = "accepted"
	run("listening config_missing routes_none key_accepted")
	v.LAN = true
	v.Revision = 2
	v.Endpoints = 2
	v.Healthy = 1
	v.Primaries[0] = true
	v.AgeSeconds = 181
	in.Verification = "rejected"
	run("lan_open config_stale routes_degraded key_rejected")
	v.Healthy = 2
	v.AgeSeconds = 180
	run("routes_ok config_fresh")
	// A directory in place of a settings file is unsafe on every OS,
	// including Windows where chmod does not set a Unix permission mask.
	if err := os.Mkdir(filepath.Join(in.Paths.Data, "settings.json"), 0700); err != nil {
		t.Fatal(err)
	}
	run("storage_unsafe")
	if err := os.Remove(filepath.Join(in.Paths.Data, "settings.json")); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if e := os.Chmod(in.Paths.Data, 0755); e != nil {
			t.Fatal(e)
		}
		run("storage_unsafe")
	}
	in.Paths.Data = filepath.Join(in.Paths.Data, "obstacle", "d")
	if err := os.WriteFile(filepath.Dir(in.Paths.Data), nil, 0600); err != nil {
		t.Fatal(err)
	}
	run("storage_unreadable")
	in.Online = nil
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	in.Settings.Listen.Port = l.Addr().(*net.TCPAddr).Port
	denied := listener(in, func(int, bool) error { return os.ErrPermission })
	if denied.Fix != "omgvela config set listen.port 22333" || denied.Status != "fail" {
		t.Fatal(denied)
	}
	expect([]control.DoctorCheck{denied}, "port_denied")
	wantPort := listener(in, CheckPort)
	if next := wantPort.Params["next"]; next != "" {
		fixes["port_in_use"] = "omgvela config set listen.port " + next
	}
	expect([]control.DoctorCheck{wantPort}, "port_in_use")
	l.Close()
	run("port_free")
	ci := ClientInput{UID: 42, Local: "1.0.0", Getenv: func(string) string { return "" }}
	client := func(codes string) { expect(Client(ci), codes) }
	client("not_running loopback_ok service_unsupported linger_na")
	ci.Hello = &control.Hello{Mode: "foreground", Version: "1.0.0", PID: 42}
	ci.Service.Supported = true
	client("running match service_not_installed")
	ci.Hello.Version = "0.9.0"
	ci.Service.Installed = true
	ci.Service.Linger = "yes"
	client("cli_newer service_stopped linger_on")
	ci.Hello.Version = "1.1.0"
	ci.Service.Running = true
	ci.Service.Linger = "no"
	ci.Service.Manager = "systemd-user"
	client("service_newer service_running linger_off")
	ci.Status = &control.Status{RecommendedVersion: "2.0.0"}
	client("update_available")
	ci.Status.MinimumVersion = "1.5.0"
	client("update_required")
	ci.Hello.MinProtocol = 2
	ci.Getenv = func(k string) string {
		if k == "HTTP_PROXY" {
			return "http://proxy.example.test"
		}
		return ""
	}
	client("incompatible loopback_proxied")
	ci.Windows = true
	fixes["loopback_proxied"] = "$env:NO_PROXY=\"127.0.0.1,localhost\""
	client("loopback_proxied")
	ci.Getenv = func(k string) string {
		switch k {
		case "HTTP_PROXY":
			return "http://proxy.example.test"
		case "NO_PROXY":
			return "localhost"
		}
		return ""
	}
	client("loopback_ok")
	// Every result code and check id has en_US text, and nothing else does.
	en := i18n.For(i18n.EnUS).Doctor
	if len(en.Msg) != len(want) || len(en.Title) != len(order) {
		t.Errorf("en_US has %d messages and %d titles for %d codes and %d checks", len(en.Msg), len(en.Title), len(want), len(order))
	}
	for code := range want {
		if !seen[code] || en.Msg[code] == "" {
			t.Error(code)
		}
	}
	for _, id := range order {
		if en.Title[id] == "" {
			t.Error(id)
		}
	}
}

func TestNoLeaks(t *testing.T) {
	in := input(t)
	const proxy = "http://user:pass@proxy.example.test:8080"
	const path = "privatepathprivatepathprivatepath"
	reg := new(scrub.Registry)
	reg.Add("sk-test-0000", "private.example.test", path)
	in.Settings.UpstreamProxy = proxy
	in.Getenv = func(k string) string {
		if strings.Contains(k, "PROXY") && k != "NO_PROXY" && k != "no_proxy" {
			return proxy
		}
		if k == "OMGVELA_API_KEY" {
			return "sk-test-0000"
		}
		return ""
	}
	in.Dialer = fake{"a": &dial.Error{Stage: "private.example.test", Class: proxy}, "b": errors.New(path)}
	in.Origins[0].Label = "private.example.test"
	for _, o := range []*Online{nil, {LAN: true, Port: 22333}} {
		in.Online = o
		r := Merge(Run(t.Context(), in), Client(ClientInput{Getenv: in.Getenv, Hello: &control.Hello{Version: "1.0.0", Mode: "service"}, Service: control.ServiceInfo{Path: in.Paths.Data}}))
		if r.OK+r.Fail+r.Warn+r.Skip != len(r.Checks) {
			t.Fatal(r)
		}
		last := -1
		for _, v := range r.Checks {
			i := slices.Index(order, v.ID)
			if i <= last {
				t.Fatal(v)
			}
			last = i
			for k, s := range v.Params {
				if !slices.Contains(allowed, k) || !safeValue.MatchString(s) {
					t.Fatal(k)
				}
			}
		}
		b, e := json.Marshal(r)
		if e != nil || scrub.Verify(b, reg) != nil {
			t.Fatal("unsafe report")
		}
		for _, s := range []string{"sk-test-0000", "user", "pass", "proxy.example.test", "private.example.test", path, in.Paths.Data, "distinctive-account"} {
			if strings.Contains(string(b), s) {
				t.Fatal("leak")
			}
		}
	}
}

func TestAttachedWithoutDoctorNeverBinds(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	in := input(t)
	in.Settings.Listen.Port = l.Addr().(*net.TCPAddr).Port
	_, port, _ := net.SplitHostPort(l.Addr().String())
	for _, mode := range []control.Mode{control.ModeService, control.ModeForeground} {
		in.Mode = mode
		for _, tc := range []struct {
			addresses []string
			code      string
		}{
			{nil, ""}, {[]string{"invalid.example.test:123"}, ""},
			{[]string{l.Addr().String()}, "listening"},
			{[]string{l.Addr().String(), "0.0.0.0:" + port}, "lan_open"},
		} {
			in.Listeners = tc.addresses
			c := listener(in, func(int, bool) error { t.Fatal("tried to bind a live port"); return nil })
			if c.Code != tc.code || c.ID != "" && c.Params["port"] != port {
				t.Fatal(c)
			}
			r := Run(t.Context(), in)
			if r.Mode != mode || r.Fail != 0 {
				t.Fatal(r)
			}
			for _, check := range r.Checks {
				if check.ID == "port" {
					t.Fatal(check)
				}
			}
		}
	}
}
