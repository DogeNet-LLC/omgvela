package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/DogeNet-LLC/omgvela/internal/cli"
	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
	"github.com/DogeNet-LLC/omgvela/internal/netsim"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/remote"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

func clientFixture(t *testing.T) (application, *netsim.World) {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS != "windows" {
		// Leave space for the Unix socket name on macOS.
		short, err := os.MkdirTemp("/tmp", "vela-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(short) })
		dir = short
	}
	p := paths.Paths{Data: filepath.Join(dir, "data"), Run: filepath.Join(dir, "run")}
	for _, k := range []string{"LISTEN", "CONFIG_URLS", "API_KEY", "API_KEY_FILE", "UPSTREAM_PROXY", "ENDPOINTS", "LANG"} {
		t.Setenv("OMGVELA_"+k, "")
	}
	world := netsim.New()
	t.Cleanup(world.Close)
	return application{ctx: t.Context(), p: p, client: control.Client{Paths: p}, version: "1.0.0", clientDialer: world.Dialer}, world
}

// Use the real control transport with an incompatible or partially failing server.
func serveClientFixture(t *testing.T, a application, h control.Hello, status *control.Status, doctorCode int) {
	t.Helper()
	l, err := new(control.Server).Listen(a.p)
	if err != nil {
		t.Fatal(err)
	}
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/hello":
			json.NewEncoder(w).Encode(h)
		case "/v1/status":
			if h.MinProtocol > control.Protocol {
				t.Error("status requested from incompatible daemon")
			}
			if status == nil {
				w.WriteHeader(500)
				return
			}
			json.NewEncoder(w).Encode(status)
		case "/v1/doctor":
			if h.MinProtocol > control.Protocol {
				t.Error("unsupported doctor request")
			}
			w.WriteHeader(doctorCode)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close(); l.Close() })
}

func TestFirstRun(t *testing.T) {
	dir := t.TempDir()
	keys := []string{"LISTEN", "API_KEY", "API_KEY_FILE", "CONFIG_URLS", "ENDPOINTS", "UPSTREAM_PROXY", "NO_ONBOARDING"}
	for _, k := range keys {
		t.Setenv("OMGVELA_"+k, "")
		os.Unsetenv("OMGVELA_" + k)
	}
	absent := func() control.ServiceInfo { return control.ServiceInfo{} }
	if !shouldOnboard(dir, false, absent) || shouldOnboard(dir, true, absent) || shouldOnboard(dir, false, func() control.ServiceInfo { return control.ServiceInfo{Installed: true} }) {
		t.Fatal("manager or container")
	}
	for _, k := range keys {
		t.Run(k, func(t *testing.T) {
			t.Setenv("OMGVELA_"+k, "1")
			if shouldOnboard(dir, false, absent) {
				t.Fatal(k)
			}
		})
	}
	for _, file := range []string{"settings.json", "secrets.json"} {
		d := t.TempDir()
		if e := os.WriteFile(filepath.Join(d, file), nil, 0600); e != nil {
			t.Fatal(e)
		}
		if shouldOnboard(d, false, absent) {
			t.Fatal(file)
		}
	}
}

func TestUseSystem(t *testing.T) {
	for _, tc := range []struct {
		name       string
		goos       string
		euid       int
		container  bool
		home       string
		hasSystemd bool
		want       bool
	}{
		{"linux root systemd", "linux", 0, false, "", true, true},
		{"linux non-root", "linux", 1000, false, "", true, false},
		{"linux root container", "linux", 0, true, "", true, false},
		{"linux root custom home", "linux", 0, false, "/tmp/custom", true, false},
		{"linux root no systemd", "linux", 0, false, "", false, false},
		{"darwin root", "darwin", 0, false, "", true, false},
		{"windows", "windows", 0, false, "", true, false},
	} {
		if got := useSystem(tc.goos, tc.euid, tc.container, tc.home, tc.hasSystemd); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDoctorWithRunningDaemonWithoutReport(t *testing.T) {
	port, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer port.Close()
	for _, tc := range []struct {
		name           string
		mode           control.Mode
		protocol, code int
	}{
		{"incompatible", control.ModeForeground, 2, 404},
		{"missing", control.ModeForeground, 1, 404},
		{"failed", control.ModeService, 1, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, world := clientFixture(t)
			origin := world.Add("config", &netsim.Gateway{})
			t.Setenv("OMGVELA_CONFIG_URLS", origin.Base.String())
			t.Setenv("OMGVELA_LISTEN", port.Addr().String())
			h := control.Hello{Mode: tc.mode, Version: a.version, MinProtocol: tc.protocol}
			serveClientFixture(t, a, h, &control.Status{Listeners: []string{port.Addr().String()}}, tc.code)
			r := a.Doctor(t.Context())
			listener := false
			for _, c := range r.Checks {
				if c.ID == "port" || c.Code == "not_running" || c.ID == "config" || c.ID == "routes" {
					t.Fatal(c)
				}
				if c.ID == "listener" {
					listener = c.Code == "listening"
				}
				if c.Status == "fail" && c.Code != "incompatible" {
					t.Fatal(c)
				}
			}
			incompatible := tc.protocol > control.Protocol
			if r.Mode != tc.mode || listener == incompatible || (r.Fail > 0) != incompatible {
				t.Fatal(r)
			}
		})
	}
}

func TestVerifyKeyUsesConfiguredOrigin(t *testing.T) {
	for _, source := range []string{"settings", "environment"} {
		t.Run(source, func(t *testing.T) {
			a, world := clientFixture(t)
			gateway := &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != remote.PrivatePath || r.Header.Get("Authorization") != "Bearer sk-test-0000" {
					t.Error("unexpected private verification request")
				}
				w.Header().Set("X-Api-Version", "1")
				w.WriteHeader(http.StatusUnauthorized)
			})}
			origin := world.Add("custom", gateway)
			s := settings.Defaults()
			s.ConfigURLs = []string{origin.Base.String()}
			if source == "environment" {
				s.ConfigURLs = []string{"https://unused.example.test"}
				t.Setenv("OMGVELA_CONFIG_URLS", origin.Base.String())
			}
			if err := settings.Save(a.p.Data, s); err != nil {
				t.Fatal(err)
			}
			got := a.verifyKey(t.Context(), "sk-test-0000")
			if got.Verification != "rejected" || gateway.Ledger().CompleteRequests != 1 {
				t.Fatal(got, gateway.Ledger())
			}
			if _, err := os.Stat(filepath.Join(a.p.Data, "secrets.json")); !os.IsNotExist(err) {
				t.Fatal("verification persisted a key")
			}
		})
	}
}

func TestSetupReportsLoadFailure(t *testing.T) {
	for _, online := range []bool{false, true} {
		t.Run(map[bool]string{false: "settings", true: "status"}[online], func(t *testing.T) {
			a, _ := clientFixture(t)
			t.Setenv("OMGVELA_LANG", "ru_RU")
			cat := i18n.For(i18n.RuRU)
			want := "Недопустимое значение OMGVELA_LISTEN"
			if online {
				serveClientFixture(t, a, control.Hello{Mode: "service"}, nil, 404)
				want = cat.Err.Control
			} else {
				t.Setenv("OMGVELA_LISTEN", "invalid")
			}
			var stderr bytes.Buffer
			env := cli.Env{Terminal: cli.Terminal{Cat: cat, Out: io.Discard, Err: &stderr, Width: 80, TTY: true}, Host: a, Client: a.client, Files: settingsFiles(a.p.Data)}
			if exit := env.Run(t.Context(), []string{"setup"}); exit != 1 || strings.TrimSpace(stderr.String()) != want {
				t.Fatal(exit, stderr.String())
			}
		})
	}
}
