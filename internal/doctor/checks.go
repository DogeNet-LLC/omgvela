package doctor

import (
	"os"
	"strconv"
	"strings"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

func Client(in ClientInput) []control.DoctorCheck {
	if in.Getenv == nil {
		in.Getenv = os.Getenv
	}
	var list []control.DoctorCheck
	add := func(c control.DoctorCheck) { list = append(list, c) }
	if h := in.Hello; h != nil {
		add(check("control", "ok", "running", "", "mode", mode(string(h.Mode)), "pid", strconv.Itoa(h.PID)))
		const latest = "npx omgvela@latest"
		s := in.Status
		code, status, fix, v := "match", "ok", "", ""
		switch {
		case !h.Compatible():
			code, status, fix = "incompatible", "fail", latest
		case s != nil && control.UpdateAvailable(h.Version, "", s.MinimumVersion):
			code, status, fix, v = "update_required", "fail", latest, version(s.MinimumVersion)
		case s != nil && control.UpdateAvailable(h.Version, s.RecommendedVersion, ""):
			code, status, fix, v = "update_available", "warn", latest, version(s.RecommendedVersion)
		case control.Compare(in.Local, h.Version) > 0:
			code, status, fix = "cli_newer", "warn", "omgvela upgrade"
		case control.Compare(in.Local, h.Version) < 0:
			code, fix = "service_newer", latest
		}
		add(check("version", status, code, fix, "cli", version(in.Local), "service", version(h.Version), "version", v))
	} else {
		add(check("control", "warn", "not_running", "omgvela"))
	}

	env := names(in.Getenv, "HTTP_PROXY http_proxy ALL_PROXY all_proxy")
	for _, v := range strings.Split(in.Getenv("NO_PROXY")+","+in.Getenv("no_proxy"), ",") {
		switch strings.TrimSpace(strings.ToLower(v)) {
		case "127.0.0.1", "localhost", "*":
			env = ""
		}
	}
	if env != "" {
		fix := "export NO_PROXY=127.0.0.1,localhost"
		if in.Windows {
			fix = "$env:NO_PROXY=\"127.0.0.1,localhost\""
		}
		add(check("client_env", "warn", "loopback_proxied", fix, "names", env))
	} else {
		add(check("client_env", "ok", "loopback_ok", ""))
	}
	s := in.Service
	switch {
	case !s.Supported:
		add(check("service", "skip", "service_unsupported", ""))
	case s.Running:
		add(check("service", "ok", "service_running", "", "manager", mode(s.Manager)))
	case s.Installed:
		add(check("service", "warn", "service_stopped", "omgvela service start"))
	default:
		add(check("service", "skip", "service_not_installed", "omgvela service install"))
	}
	switch s.Linger {
	case "yes":
		add(check("linger", "ok", "linger_on", ""))
	case "no":
		uid := strconv.Itoa(in.UID)
		add(check("linger", "warn", "linger_off", "sudo loginctl enable-linger "+uid, "uid", uid))
	default:
		add(check("linger", "skip", "linger_na", ""))
	}
	return list
}
