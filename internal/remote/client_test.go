package remote

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/netsim"
	"github.com/DogeNet-LLC/omgvela/internal/pool"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

const good = `{"vela":{"schemaVersion":1,"revision":3,"endpoints":[{"id":"aa","url":"https://aa.example.test","weight":100}],"probe":{"sseFrames":30000,"sseIntervalMs":1,"pingCount":999,"uploadBytes":999999999},"routing":{"breakerBaseSeconds":-1}}}`

func TestCFGValidation(t *testing.T) {
	c, _, e := parse([]byte(good), false)
	if e != nil || c.Probe.SSEFrames != 1200 || c.Probe.SSEIntervalMs != 20 || c.Probe.PingCount != 5 || c.Probe.UploadBytes != 4<<20 || c.Routing.BreakerBaseSeconds != 5 {
		t.Fatal(c, e)
	}
	for _, v := range []string{"http://aa.example.test", "https://x@aa.example.test", "https://127.0.0.1", "https://aa.example.test:99999", "https://aa.example.test/abc", "https://aa.example.test?", "https://aa.example.test/#"} {
		if _, _, e := parse([]byte(strings.Replace(good, "https://aa.example.test", v, 1)), false); e == nil {
			t.Error(v)
		}
	}
	for _, v := range []string{strings.Repeat(" ", maxBody) + good, strings.Replace(good, "100}", "0}", 1), strings.Replace(good, `"schemaVersion":1`, `"schemaVersion":2`, 1)} {
		if _, _, e := parse([]byte(v), false); e == nil {
			t.Fatal("invalid config accepted")
		}
	}
}

func TestCFGCacheRacePrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	if e := settings.Ensure(dir); e != nil {
		t.Fatal(e)
	}
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		p := pool.New(w.Dialer)
		defer p.Close()
		var mode atomic.Int32
		var etags atomic.Int32
		origin := w.Add("cfg", &netsim.Gateway{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			status := int(mode.Load())
			if r.URL.Path == PrivatePath {
				if r.Header.Get("Authorization") != "Bearer sk-test-0000" {
					t.Error("missing key")
				}
				rw.Header().Set("X-Api-Version", "1")
				if status >= 400 {
					rw.WriteHeader(status)
					return
				}
				io.WriteString(rw, `{"schemaVersion":1,"maxStaleSeconds":90,"endpoints":[{"id":"p_aa","url":"https://secret.example.test/synthetic","weight":10}]}`)
				return
			}
			if r.Header.Get("Authorization") != "" || r.URL.Path != PublicPath {
				t.Error("wrong authority or path")
			}
			if r.Header.Get("If-None-Match") == `"e1"` {
				etags.Add(1)
			}
			switch status {
			case 304:
				rw.WriteHeader(status)
			case 302:
				rw.Header().Set("Location", "https://aa.example.test")
				rw.WriteHeader(302)
			case 2:
				io.WriteString(rw, strings.Replace(good, `"revision":3`, `"revision":2`, 1))
			default:
				rw.Header().Set("ETag", `"e1"`)
				io.WriteString(rw, good)
			}
		})})
		other := w.Add("other", &netsim.Gateway{Link: netsim.Link{DNS: 6 * time.Second}})
		untrusted := new(netsim.Gateway)
		w.Add("aa", untrusted)
		urls := []string{other.Base.String(), origin.Base.String()}
		key := scrub.New("sk-test-0000")
		newClient := func() *Client {
			c, e := New(p, dir, urls, nil, key, nil)
			if e != nil {
				t.Fatal(e)
			}
			return c
		}
		c := newClient()
		ctx := t.Context()
		if len(c.Config().Endpoints) != 2 || c.Public(ctx) != nil || c.Private(ctx) != nil || len(c.Config().Endpoints) != 2 {
			t.Fatal(c.Config())
		}
		if b, e := os.ReadFile(c.path(false)); e != nil || strings.Contains(string(b), "secret.example.test") {
			t.Fatal("public cache")
		}
		c = newClient()
		if len(c.Config().Endpoints) != 2 || c.Config().Revision != 3 {
			t.Fatal(c.Config())
		}
		mode.Store(304)
		if c.Public(ctx) != nil || etags.Load() == 0 {
			t.Fatal("etag")
		}
		mode.Store(302)
		if c.Public(ctx) == nil || untrusted.Ledger().Connections != 0 {
			t.Fatal("redirect followed")
		}
		mode.Store(2)
		for i := range 3 {
			e := c.Public(ctx)
			if (i < 2) != (e != nil) {
				t.Fatal(i, e)
			}
		}
		if c.Config().Revision != 2 {
			t.Fatal("rollback")
		}
		for _, status := range []int32{429, 500, 503} {
			mode.Store(status)
			if c.Private(ctx) == nil || len(c.Config().Endpoints) != 2 {
				t.Fatal(status)
			}
		}
		time.Sleep(91 * time.Second)
		if len(c.Config().Endpoints) != 1 {
			t.Fatal("stale private")
		}
		for _, status := range []int32{401, 403} {
			mode.Store(0)
			if e := c.Private(ctx); e != nil {
				t.Fatal(e)
			}
			mode.Store(status)
			if !errors.Is(c.Private(ctx), ErrRejected) || len(c.Config().Endpoints) != 1 {
				t.Fatal(fmt.Sprint(status))
			}
			if _, e := os.Stat(c.path(true)); !os.IsNotExist(e) {
				t.Fatal("retained cache")
			}
		}
		if untrusted.Ledger().Connections != 0 {
			t.Fatal("authority crossed")
		}
	})
}

func TestEdgeRefusalDoesNotRevokeKey(t *testing.T) {
	w := netsim.New()
	defer w.Close()
	p := pool.New(w.Dialer)
	defer p.Close()
	edge := &netsim.Gateway{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(403) })}
	backup := &netsim.Gateway{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		io.WriteString(rw, `{"schemaVersion":1,"maxStaleSeconds":90,"endpoints":[{"id":"p_aa","url":"https://hidden.example.test/synthetic","weight":1}]}`)
	})}
	hosts := []string{w.Add("edge", edge).Base.String(), w.Add("backup", backup).Base.String()}
	c, e := New(p, filepath.Join(t.TempDir(), "cache"), hosts, nil, scrub.New("sk-test-0000"), nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = c.Private(t.Context()); e != nil {
		t.Fatal(e)
	}
	if v, _ := c.State(); v != "accepted" || edge.Ledger().RequestStarts != 1 || backup.Ledger().RequestStarts != 1 {
		t.Fatal(v)
	}
}

func TestPublicUpdateCache(t *testing.T) {
	data := strings.Replace(good, "{", `{"recommendedVersion":"1.2.0","minimumVersion":"1.1.0","updateMessage":{"en":"Update now","zh-Hans":"请更新"},"notice":{"en":"Maintenance"},`, 1)
	check := func(recommended, minimum, msg, notice string) {
		if recommended != "1.2.0" || minimum != "1.1.0" || msg != "请更新" || notice != "Maintenance" {
			t.Fatal("missing update metadata")
		}
	}
	cfg, _, err := parse([]byte(data), false)
	if err != nil {
		t.Fatal(err)
	}
	check(cfg.RecommendedVersion, cfg.MinimumVersion, cfg.UpdateMessage["zh-Hans"], cfg.Notice["en"])
	w := netsim.New()
	defer w.Close()
	p := pool.New(w.Dialer)
	defer p.Close()
	origin := w.Add("config", &netsim.Gateway{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			rw.WriteHeader(304)
			return
		}
		rw.Header().Set("ETag", `"update"`)
		io.WriteString(rw, data)
	})})
	dir := filepath.Join(t.TempDir(), "cache")
	for range 2 {
		c, e := New(p, dir, []string{origin.Base.String()}, nil, scrub.Secret{}, nil)
		if e != nil {
			t.Fatal(e)
		}
		if e = c.Public(t.Context()); e != nil {
			t.Fatal(e)
		}
		got := c.Config()
		check(got.RecommendedVersion, got.MinimumVersion, got.UpdateMessage["zh-Hans"], got.Notice["en"])
	}
}

func TestFetchErrorsNameHostAndCause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		p := pool.New(w.Dialer)
		defer p.Close()
		missing := w.Add("missing", &netsim.Gateway{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			rw.Header().Set("X-Api-Version", "1")
			rw.WriteHeader(404)
		})})
		broken := w.Add("broken", &netsim.Gateway{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			io.WriteString(rw, `{"vela":null}`)
		})})
		c, e := New(p, "", []string{missing.Base.String(), broken.Base.String()}, nil, scrub.New("sk-test-0000"), nil)
		if e != nil {
			t.Fatal(e)
		}
		pub := c.Public(t.Context())
		for _, want := range []string{missing.Base.Host + ": HTTP 404", broken.Base.Host + ": " + ErrInvalid.Error()} {
			if pub == nil || !strings.Contains(pub.Error(), want) {
				t.Errorf("public error %q lacks %q", pub, want)
			}
		}
		if priv := c.Private(t.Context()); priv == nil || !strings.Contains(priv.Error(), missing.Base.Host+": HTTP 404") || errors.Is(priv, ErrRejected) {
			t.Errorf("private error %q", priv)
		}
	})
}

func TestStaleOriginDoesNotCancelFresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := netsim.New()
		defer w.Close()
		p := pool.New(w.Dialer)
		defer p.Close()
		rev := 5
		stale := w.Add("stale", &netsim.Gateway{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			io.WriteString(rw, strings.Replace(good, `"revision":3`, fmt.Sprintf(`"revision":%d`, rev), 1))
		})})
		fresh := w.Add("fresh", &netsim.Gateway{
			Link: netsim.Link{Latency: 50 * time.Millisecond},
			Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				io.WriteString(rw, strings.Replace(good, `"revision":3`, `"revision":6`, 1))
			}),
		})
		c, e := New(p, "", []string{stale.Base.String(), fresh.Base.String()}, nil, scrub.Secret{}, nil)
		if e != nil {
			t.Fatal(e)
		}
		if e = c.Public(t.Context()); e != nil || c.Config().Revision != 5 {
			t.Fatal(e, c.Config().Revision)
		}
		// Now stale drops behind (rev 4) and responds faster than fresh (rev 6).
		rev = 4
		if e = c.Public(t.Context()); e != nil {
			t.Fatalf("stale origin prevented fresh origin from winning: %v", e)
		}
		if got := c.Config().Revision; got != 6 {
			t.Fatalf("revision = %d, want 6", got)
		}
	})
}
