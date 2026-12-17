package engine

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/netsim"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/remote"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
)

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestLiveSettings(t *testing.T) {
	oldLog := log.Writer()
	defer log.SetOutput(oldLog)
	world := netsim.New()
	defer world.Close()
	cfg := world.Add("config", &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case remote.PublicPath:
			fmt.Fprint(w, `{"vela":{"schemaVersion":1,"endpoints":[{"id":"aa","url":"https://pub.example.test","weight":1}]}}`)
		case remote.PrivatePath:
			if r.Header.Get("Authorization") != "Bearer sk-test-0000" {
				t.Error("discovery credential")
			}
			fmt.Fprint(w, `{"schemaVersion":1,"maxStaleSeconds":300,"endpoints":[{"id":"p_aa","url":"https://hidden.example.test/synthetic","weight":1}]}`)
		default:
			t.Error("unexpected request")
		}
	})})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	for _, name := range []string{"pub", "hidden"} {
		world.Add(name, &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				t.Error("credential forwarded")
			}
			if strings.HasSuffix(r.URL.Path, "/probe") {
				w.WriteHeader(404)
				return
			}
			if r.URL.Path == "/v1/slow" {
				<-release
			}
			if name == "hidden" && r.URL.Path != "/synthetic/v1/call" {
				t.Error("prefix")
			}
			io.WriteString(w, name)
		})})
	}
	dir := filepath.Join(t.TempDir(), "app")
	if err := settings.Ensure(dir); err != nil {
		t.Fatal(err)
	}
	s := settings.Defaults()
	s.Listen.Port = freePort(t)
	s.ConfigURLs = []string{cfg.Base.String()}
	e, err := Start(t.Context(), Options{Paths: paths.Paths{Data: dir}, Settings: s, Dialer: world.Dialer})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		done := make(chan error)
		go func() { done <- e.Shutdown(ctx) }()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("shutdown waits on a drained plane")
		}
	}()
	eventually := func(ok func() bool) {
		t.Helper()
		for until := time.Now().Add(3 * time.Second); !ok(); time.Sleep(time.Millisecond) {
			if time.Now().After(until) {
				t.Fatal("timed out")
			}
		}
	}
	expect := func(id core.EndpointID, body string) {
		t.Helper()
		eventually(func() bool { return e.Handler().Router.Load().Plans[0][0].ID == id })
		rec := httptest.NewRecorder()
		e.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/call", nil))
		if rec.Body.String() != body {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	expect("aa", "pub")
	if err = e.SetKey(scrub.New("sk-test-0000")); err != nil {
		t.Fatal(err)
	}
	expect("p_aa", "hidden")
	s.Listen.Port = freePort(t)
	if err = e.Apply(s); err != nil || e.Listener.Target().Port != s.Listen.Port {
		t.Fatal(err)
	}
	if err = e.SetKey(scrub.Secret{}); err != nil {
		t.Fatal(err)
	}
	expect("aa", "pub")
	if !e.Probe() || e.Probe() {
		t.Fatal("manual throttle")
	}

	// A request in flight when Apply replaces the data plane completes, and
	// the engine counts it until it does.
	slow := make(chan string, 1)
	go func() {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/v1/slow", s.Listen.Port))
		if err != nil {
			slow <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		slow <- string(b)
	}()
	eventually(func() bool { return e.Snapshot().Active == 1 })
	s.Endpoints = []string{"https://extra.example.test"}
	if err = e.Apply(s); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(e.Snapshot().Config.Endpoints, func(ep core.Endpoint) bool { return ep.Base.Host == "extra.example.test" }) {
		t.Fatal("endpoint setting not applied")
	}
	if e.Snapshot().Active != 1 || e.Idle() {
		t.Fatal("request on the replaced plane not counted")
	}
	unblock()
	if body := <-slow; body != "pub" {
		t.Fatal(body)
	}
	eventually(func() bool { return e.Snapshot().Active == 0 })
}

func TestWatchDegradationAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		world := netsim.New()
		defer world.Close()
		g := &netsim.Gateway{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(521) })}
		ep := world.Add("cfg", g)
		e := Engine{ctx: t.Context(), opts: Options{Dialer: world.Dialer}}
		s := settings.Defaults()
		s.ConfigURLs = []string{ep.Base.String()}
		p, err := e.newPlane(s)
		if err != nil {
			t.Fatal(err)
		}
		defer p.stop()
		p.wg.Go(func() { p.watch(p.ctx) })
		p.wg.Go(func() { p.scheduler.Serve(p.ctx) })
		id := p.top(0)[0]
		p.Stats.Ping(id, time.Millisecond)
		p.Stats.Connected(id, dial.Timings{Local: "family-a", TCP: time.Second})
		synctest.Wait()
		time.Sleep(16 * time.Second)
		synctest.Wait()
		if g.Ledger().RequestStarts == 0 {
			t.Fatal("degradation ignored")
		}
		for range 5 {
			p.Stats.Observe(id, stats.Unanswered)
		}
		synctest.Wait()
		if p.Stats.Snapshots()[id].Health != stats.Open {
			t.Fatal("no breaker")
		}
		before := g.Ledger().RequestStarts
		time.Sleep(36 * time.Second)
		synctest.Wait()
		snap := p.Stats.Snapshots()[id]
		if snap.Health != stats.Open || g.Ledger().RequestStarts != before+1 || time.Until(snap.RetryAt) < 50*time.Second {
			t.Fatal("recovery did not back off", snap)
		}
		p.Stats.Connected(id, dial.Timings{Local: "family-b"})
		synctest.Wait()
	})
}

func TestWakeDrift(t *testing.T) {
	w := netsim.New()
	defer w.Close()
	e := Engine{ctx: t.Context(), opts: Options{Dialer: w.Dialer}}
	s := settings.Defaults()
	s.ConfigURLs = []string{"https://cfg.example.test"}
	p, err := e.newPlane(s)
	if err != nil {
		t.Fatal(err)
	}
	defer p.stop()
	p.checkWake(time.Minute, time.Minute)
	if len(p.Stats.Events) != 0 {
		t.Fatal("false wake")
	}
	for _, wall := range []time.Duration{time.Second, 5 * time.Minute} {
		p.checkWake(wall, 2*time.Minute)
		if len(p.Stats.Events) != 1 || (<-p.Stats.Events).Signal != stats.Network {
			t.Fatal("wake ignored")
		}
	}
}

func TestRefreshFullBeatsPrivateOnly(t *testing.T) {
	w := netsim.New()
	defer w.Close()
	e := Engine{ctx: t.Context(), opts: Options{Dialer: w.Dialer}}
	s := settings.Defaults()
	s.ConfigURLs = []string{"https://cfg.example.test"}
	p, err := e.newPlane(s)
	if err != nil {
		t.Fatal(err)
	}
	defer p.stop()
	p.requestRefresh(true)
	if p.refreshKind != refreshPrivate {
		t.Fatalf("refreshKind = %d, want refreshPrivate", p.refreshKind)
	}
	p.requestRefresh(false)
	if p.refreshKind != refreshFull {
		t.Fatalf("refreshKind = %d, want refreshFull", p.refreshKind)
	}
	// A subsequent private-only request must not downgrade a pending full refresh.
	p.requestRefresh(true)
	if p.refreshKind != refreshFull {
		t.Fatalf("refreshKind downgraded to %d, want refreshFull", p.refreshKind)
	}
}
