// Package doctor evaluates local and daemon health using only structured, non-secret results.
package doctor

import (
	"context"
	"errors"
	"net"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

// Online is the daemon-owned snapshot.
type Online struct {
	Port, RefreshSeconds int
	LAN                  bool
	Revision             uint64
	AgeSeconds           int64
	Endpoints, Healthy   int
	Primaries            [3]bool
}

type Input struct {
	Version          string
	Mode             control.Mode
	Paths            paths.Paths
	System           bool
	Settings         settings.Settings
	SettingsErr      error
	KeyState         control.KeySource
	Verification     control.Verification
	PrivateEndpoints int
	Online           *Online
	Listeners        []string        // status addresses when the daemon has no Doctor report
	Origins          []core.Endpoint // bootstrap origins
	Dialer           dial.Dialer
	Getenv           func(string) string
}

type ClientInput struct {
	Local   string
	Hello   *control.Hello  // nil = not running
	Status  *control.Status // nil when unavailable
	Service control.ServiceInfo
	UID     int
	Getenv  func(string) string
	Windows bool
}

var order = strings.Fields("control version listener port storage settings bootstrap tls config routes proxy_env client_env key service linger")
var release = regexp.MustCompile("^(dev|v?[0-9]+([.][0-9]+){0,2}(-[A-Za-z0-9.-]+)?)$")

func version(s string) string {
	s, _, _ = strings.Cut(s, "+")
	if len(s) > 64 || !release.MatchString(s) {
		return "dev"
	}
	return s
}

func mode(s string) string {
	switch s {
	case "foreground", "service", "offline", "systemd-user", "systemd-system", "launchd", "windows-run":
		return s
	}
	return "offline"
}

func check(id, status, code, fix string, pairs ...string) control.DoctorCheck {
	group := "local"
	switch id {
	case "bootstrap", "tls", "config", "routes", "proxy_env", "client_env":
		group = "network"
	case "key":
		group = "account"
	case "service", "linger":
		group = "service"
	}
	c := control.DoctorCheck{ID: id, Group: group, Status: status, Code: code, Fix: fix}
	if len(pairs) > 0 {
		c.Params = map[string]string{}
	}
	for i := 0; i < len(pairs); i += 2 {
		if control.ValidDoctorParam(pairs[i], pairs[i+1]) {
			c.Params[pairs[i]] = pairs[i+1]
		}
	}
	return c
}

func Merge(base control.DoctorReport, extra []control.DoctorCheck) control.DoctorReport {
	base.OK, base.Fail, base.Warn, base.Skip = 0, 0, 0, 0
	all := append(slices.Clone(base.Checks), extra...)
	base.Checks = nil
	for _, id := range order {
		for _, v := range all {
			if v.ID != id {
				continue
			}
			// Treat daemon responses as input, including from other client versions.
			if v.Params != nil {
				for k, value := range v.Params {
					if !control.ValidDoctorParam(k, value) {
						v.Params = nil
						break
					}
				}
			}
			base.Checks = append(base.Checks, v)
			switch v.Status {
			case "ok":
				base.OK++
			case "warn":
				base.Warn++
			case "fail":
				base.Fail++
			case "skip":
				base.Skip++
			}
			break
		}
	}
	return base
}

func names(get func(string) string, keys string) string {
	var list []string
	for _, k := range strings.Fields(keys) {
		if get(k) != "" && len(strings.Join(append(list, k), ",")) <= 64 {
			list = append(list, k)
		}
	}
	return strings.Join(list, ",")
}

func CheckPort(port int, lan bool) error {
	host := "127.0.0.1"
	if lan {
		host = "0.0.0.0"
	}
	l, e := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if e != nil {
		return e
	}
	return l.Close()
}

func listening(port int, lan bool) control.DoctorCheck {
	if lan {
		return check("listener", "warn", "lan_open", "omgvela config set lan false", "port", strconv.Itoa(port))
	}
	return check("listener", "ok", "listening", "", "port", strconv.Itoa(port))
}

func listener(in Input, bind func(int, bool) error) control.DoctorCheck {
	if v := in.Online; v != nil {
		return listening(v.Port, v.LAN)
	}
	// A successful hello rules out an offline bind test, even if the
	// daemon cannot supply a report or a compatible status response.
	if in.Mode == control.ModeService || in.Mode == control.ModeForeground {
		var local control.DoctorCheck
		for _, addr := range in.Listeners {
			host, raw, err := net.SplitHostPort(addr)
			port, parseErr := strconv.Atoi(raw)
			ip := net.ParseIP(host)
			if err != nil || parseErr != nil || port < 1 || port > 65535 || ip == nil {
				continue
			}
			if !ip.IsLoopback() {
				return listening(port, true)
			}
			local = listening(port, false)
		}
		return local
	}
	n := in.Settings.Listen.Port
	p := strconv.Itoa(n)
	err := bind(n, in.Settings.LAN)
	if err == nil {
		return check("port", "ok", "port_free", "", "port", p)
	}
	const fix = "omgvela config set listen.port "
	if os.IsPermission(err) {
		return check("port", "fail", "port_denied", fix+"22333", "port", p)
	}
	for i := n + 1; i <= min(65535, n+20); i++ {
		if bind(i, in.Settings.LAN) == nil {
			next := strconv.Itoa(i)
			return check("port", "fail", "port_in_use", fix+next, "port", p, "next", next)
		}
	}
	return check("port", "fail", "port_in_use", "", "port", p)
}

func Run(ctx context.Context, in Input) control.DoctorReport {
	if in.Getenv == nil {
		in.Getenv = os.Getenv
	}
	r := control.DoctorReport{GeneratedAt: time.Now(), Version: version(in.Version), Mode: control.Mode(mode(string(in.Mode))), OS: runtime.GOOS, Arch: runtime.GOARCH}
	add := func(v control.DoctorCheck) { r.Checks = append(r.Checks, v) }
	if c := listener(in, CheckPort); c.ID != "" {
		add(c)
	}
	err := Storage(in.Paths, in.System)
	switch {
	case errors.Is(err, settings.ErrPermissions):
		add(check("storage", "fail", "storage_unsafe", "omgvela selftest"))
	case err != nil && !errors.Is(err, settings.ErrInvalid):
		add(check("storage", "fail", "storage_unreadable", "omgvela selftest"))
	default:
		add(check("storage", "ok", "storage_ok", ""))
	}
	env := names(in.Getenv, "OMGVELA_LISTEN OMGVELA_LANG OMGVELA_ENDPOINTS OMGVELA_CONFIG_URLS OMGVELA_UPSTREAM_PROXY OMGVELA_LOG_LEVEL OMGVELA_LOG_FORMAT OMGVELA_ALLOW_PRIVATE_ADDRESSES OMGVELA_API_KEY OMGVELA_API_KEY_FILE")
	var override settings.OverrideError
	switch {
	case errors.As(in.SettingsErr, &override):
		add(check("settings", "fail", "settings_override_invalid", "", "names", override.Name))
	case in.SettingsErr != nil || errors.Is(err, settings.ErrInvalid):
		add(check("settings", "fail", "settings_invalid", "omgvela config set language auto"))
	case env != "":
		add(check("settings", "ok", "settings_env", "", "names", env))
	default:
		add(check("settings", "ok", "settings_ok", ""))
	}
	b, t := network(ctx, in)
	add(b)
	add(t)
	if v := in.Online; v != nil {
		status, code := "ok", "config_fresh"
		if v.AgeSeconds == 0 && v.Revision == 0 {
			status, code = "fail", "config_missing"
		} else if v.AgeSeconds > int64(v.RefreshSeconds)*3 {
			status, code = "warn", "config_stale"
		}
		add(check("config", status, code, "", "revision", strconv.FormatUint(v.Revision, 10), "age", strconv.FormatInt(v.AgeSeconds, 10)))
		status, code, fix := "ok", "routes_ok", ""
		if v.Primaries == [3]bool{} {
			status, code, fix = "fail", "routes_none", "omgvela probe"
		} else if v.Healthy < v.Endpoints {
			status, code, fix = "warn", "routes_degraded", "omgvela probe"
		}
		add(check("routes", status, code, fix, "healthy", strconv.Itoa(v.Healthy), "total", strconv.Itoa(v.Endpoints)))
	}
	env = names(in.Getenv, "HTTPS_PROXY https_proxy ALL_PROXY all_proxy")
	switch p := in.Settings.UpstreamProxy; {
	case p == "env" && env == "":
		add(check("proxy_env", "warn", "proxy_env_empty", "omgvela config set upstream.proxy \"\""))
	case p == "env":
		add(check("proxy_env", "ok", "proxy_env_used", "", "names", env))
	case p == "" && env != "":
		add(check("proxy_env", "warn", "proxy_env_ignored", "omgvela config set upstream.proxy env", "names", env))
	default:
		add(check("proxy_env", "ok", "proxy_env_none", ""))
	}
	switch {
	case in.KeyState == "" || in.KeyState == control.KeyUnset:
		add(check("key", "skip", "key_unset", ""))
	case in.Verification == control.Accepted:
		add(check("key", "ok", "key_accepted", "", "count", strconv.Itoa(in.PrivateEndpoints)))
	case in.Verification == control.Rejected:
		add(check("key", "fail", "key_rejected", "omgvela key set"))
	default:
		status := "warn"
		if in.Online == nil {
			status = "skip"
		}
		add(check("key", status, "key_unverified", ""))
	}
	return Merge(r, nil)
}

func network(ctx context.Context, in Input) (control.DoctorCheck, control.DoctorCheck) {
	type result struct {
		ms    int64
		stage dial.Stage
		class string
	}
	results := make([]result, len(in.Origins))
	var wg sync.WaitGroup
	for i, ep := range in.Origins {
		wg.Go(func() {
			ctx, stop := context.WithTimeout(ctx, 5*time.Second)
			defer stop()
			v := result{stage: dial.StageTCP, class: "unreachable"}
			if in.Dialer != nil {
				conn, t, e := in.Dialer.Dial(ctx, ep)
				if conn != nil && conn.Conn != nil {
					conn.Abort()
				}
				var de *dial.Error
				if e == nil {
					v = result{ms: (t.DNS + t.TCP + t.Proxy + t.TLS).Milliseconds()}
				} else if errors.As(e, &de) {
					switch de.Stage {
					case dial.StageTLS, dial.StageDNS, dial.StageTCP, dial.StageProxy:
						v.stage = de.Stage
					}
					switch de.Class {
					case "guard", "cert_invalid", "timeout", "no_such_host", "handshake", "refused", "invalid_origin", "unreachable":
						v.class = de.Class
					}
				}
			}
			results[i] = v
		})
	}
	wg.Wait()
	var ok, tls int
	fastest := int64(1 << 62)
	bad := result{stage: dial.StageTCP, class: "unreachable"}
	var tlsClass string
	for _, v := range results {
		if v.stage == "" {
			ok++
			fastest = min(fastest, v.ms)
			continue
		}
		if v.stage == dial.StageTLS {
			tls++
			if tlsClass != "cert_invalid" {
				tlsClass = v.class
			}
		}
		if v.stage != dial.StageTLS || tls == len(results) {
			bad = v
		}
	}
	total := strconv.Itoa(len(results))
	t := check("tls", "skip", "tls_skipped", "")
	if ok > 0 {
		t = check("tls", "ok", "tls_ok", "")
		if ok == len(results) {
			return check("bootstrap", "ok", "reachable", "", "ok", total, "total", total, "ms", strconv.FormatInt(fastest, 10)), t
		}
		for _, v := range results {
			if v.stage != "" {
				bad = v
				break
			}
		}
		return check("bootstrap", "warn", "partial", "", "ok", strconv.Itoa(ok), "total", total, "stage", string(bad.stage), "class", bad.class), t
	}
	if tls > 0 {
		t = check("tls", "fail", "tls_handshake", "", "class", tlsClass)
		if tlsClass == "cert_invalid" {
			t = check("tls", "fail", "tls_cert_invalid", "")
		}
		if tls == len(results) {
			return check("bootstrap", "ok", "reachable", "", "ok", total, "total", total, "ms", "0"), t
		}
		return check("bootstrap", "warn", "partial", "", "ok", strconv.Itoa(tls), "total", total, "stage", string(bad.stage), "class", bad.class), t
	}
	code, fix := "tcp_failed", ""
	switch bad.stage {
	case dial.StageDNS:
		code = "dns_failed"
		if bad.class == "guard" {
			code = "dns_guard"
		}
	case dial.StageProxy:
		code = "proxy_failed"
		fix = "omgvela config set upstream.proxy \"\""
	}
	return check("bootstrap", "fail", code, fix, "class", bad.class), t
}
