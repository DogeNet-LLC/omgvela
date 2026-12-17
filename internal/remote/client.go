// Package remote separates trusted discovery origins from traffic destinations.
package remote

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/pool"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

var bootstrap = []string{"https://apic1.ohmycdn.com", "https://c-z0-api-01.hash070.com"}

type cache struct {
	At     time.Time
	ETag   string
	Source [32]byte
	Body   json.RawMessage
}

type Client struct {
	verified     string
	mu           sync.Mutex
	pool         *pool.Pool
	dir          string
	registry     *scrub.Registry
	hosts, extra []core.Endpoint
	winner       int
	public       core.Config
	saved        cache
	private      []core.Endpoint
	expires      time.Time
	interval     int
	key          scrub.Secret
	generation   uint64
	lower        int
	Changed      chan struct{}
}

func origins(urls []string, prefix string) ([]core.Endpoint, error) {
	var out []core.Endpoint
	for i, s := range urls {
		u, e := core.ParseBase(s, false)
		if e != nil {
			return nil, e
		}
		out = append(out, core.Endpoint{ID: core.EndpointID(fmt.Sprintf("%s-%d", prefix, i+1)), Tier: core.TierPublic, Base: u, Label: u.Hostname(), Weight: 100})
	}
	return out, nil
}

func Origins(urls []string) ([]core.Endpoint, error) {
	if len(urls) == 0 {
		urls = bootstrap
	}
	return origins(urls, "bootstrap")
}
func (c *Client) Origins() []core.Endpoint {
	out := append([]core.Endpoint(nil), c.hosts...)
	for i := range out {
		u := *out[i].Base
		out[i].Base = &u
	}
	return out
}

func New(p *pool.Pool, dir string, urls, extra []string, key scrub.Secret, registry *scrub.Registry) (*Client, error) {
	hosts, e := Origins(urls)
	if e != nil {
		return nil, e
	}
	extras, e := origins(extra, "u")
	if e != nil {
		return nil, e
	}
	if registry == nil {
		registry = new(scrub.Registry)
	}
	c := &Client{pool: p, dir: dir, hosts: hosts, extra: extras, registry: registry, public: core.Defaults(), key: key, Changed: make(chan struct{}, 1)}
	c.public.Endpoints = hosts
	registry.Add(key.Reveal())
	if dir != "" {
		if e = settings.Ensure(dir); e != nil {
			return nil, e
		}
		for _, priv := range []bool{false, true} {
			if priv && key.Reveal() == "" {
				continue
			}
			data, e := settings.Read(c.path(priv))
			if os.IsNotExist(e) {
				continue
			}
			if e != nil {
				return nil, e
			}
			var a cache
			if json.Unmarshal(data, &a) != nil || a.Source != c.source(priv) || a.At.After(time.Now()) || time.Since(a.At) > 24*time.Hour {
				continue
			}
			cfg, w, e := parse(a.Body, priv)
			if e != nil {
				continue
			}
			if priv {
				c.install(cfg, w, a.At)
			} else {
				c.public = cfg
				c.saved = a
			}
		}
	}
	return c, nil
}

func (c *Client) source(private bool) [32]byte {
	var s strings.Builder
	for _, ep := range c.hosts {
		s.WriteString(ep.Base.String())
		s.WriteByte(0)
	}
	if private {
		s.WriteString(c.key.Reveal())
	}
	return sha256.Sum256([]byte(s.String()))
}

func (c *Client) path(private bool) string {
	if private {
		return filepath.Join(c.dir, "private.json")
	}
	return filepath.Join(c.dir, "public.json")
}

func (c *Client) notify() {
	select {
	case c.Changed <- struct{}{}:
	default:
	}
}

func (c *Client) clear() error {
	c.private = nil
	c.expires = time.Time{}
	c.interval = 0
	c.notify()
	if c.dir != "" {
		if e := os.Remove(c.path(true)); !os.IsNotExist(e) {
			return e
		}
	}
	return nil
}

func (c *Client) SetKey(k scrub.Secret) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.key = k
	c.verified = "unverified"
	c.registry.Add(k.Reveal())
	return c.clear()
}

func (c *Client) Config() core.Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.public
	out.UpdateMessage = maps.Clone(out.UpdateMessage)
	out.Notice = maps.Clone(out.Notice)
	out.Endpoints = nil
	seen := map[core.EndpointID]bool{}
	for _, list := range [][]core.Endpoint{c.public.Endpoints, c.extra, c.private} {
		for _, ep := range list {
			if seen[ep.ID] || ep.Tier == core.TierPrivate && !time.Now().Before(c.expires) {
				continue
			}
			seen[ep.ID] = true
			out.Endpoints = append(out.Endpoints, ep)
		}
	}
	if c.interval > 0 {
		out.RefreshSeconds = min(out.RefreshSeconds, c.interval)
	}
	return out
}

func (c *Client) Expiry() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.expires }
func (c *Client) save(private bool, w *wire, etag string, now time.Time) error {
	var obj any = w
	if !private {
		obj = document{Vela: w, RecommendedVersion: c.public.RecommendedVersion, MinimumVersion: c.public.MinimumVersion,
			UpdateMessage: c.public.UpdateMessage, Notice: c.public.Notice}
	}
	body, e := json.Marshal(obj)
	if e != nil {
		return ErrInvalid
	}
	a := cache{now, etag, c.source(private), body}
	if !private {
		c.saved = a
	}
	if c.dir == "" {
		return nil
	}
	b, e := json.Marshal(a)
	if e != nil {
		return ErrInvalid
	}
	return settings.Write(c.path(private), b)
}

func (c *Client) request(ctx context.Context, ep core.Endpoint, key scrub.Secret, etag string) (*http.Response, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	path := PublicPath
	if key.Reveal() != "" {
		path = PrivatePath
	}
	req, e := http.NewRequestWithContext(ctx, "GET", ep.Base.String()+path, nil)
	if e != nil {
		return nil, nil, ErrInvalid
	}
	req.Header["User-Agent"] = nil
	if key.Reveal() != "" {
		req.Header.Set("Authorization", "Bearer "+key.Reveal())
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	return c.pool.Fetch(req, ep, maxBody)
}

// fetchPublic returns the configuration that ep serves, or why it served none.
func (c *Client) fetchPublic(ctx context.Context, ep core.Endpoint, saved cache) (cfg core.Config, w *wire, etag string, err error) {
	resp, b, err := c.request(ctx, ep, scrub.Secret{}, saved.ETag)
	switch {
	case err != nil:
		return cfg, nil, "", err
	case resp.StatusCode == 304 && saved.ETag != "":
		b, etag = saved.Body, saved.ETag
	case resp.StatusCode == 200:
		if etag = resp.Header.Get("ETag"); len(etag) > 512 {
			etag = ""
		}
	default:
		return cfg, nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	cfg, w, err = parse(b, false)
	return cfg, w, etag, err
}

// Public installs the first valid configuration any origin serves. When none
// does, the error names each origin and its failure.
func (c *Client) Public(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.mu.Lock()
	saved := c.saved
	c.mu.Unlock()
	type result struct {
		cfg  core.Config
		w    *wire
		etag string
		i    int
		err  error
	}
	// Join losing requests so that a retired client has no pending writes.
	var workers sync.WaitGroup
	defer workers.Wait()
	results := make(chan result, len(c.hosts))
	for i, ep := range c.hosts {
		workers.Go(func() {
			x := result{i: i}
			if x.cfg, x.w, x.etag, x.err = c.fetchPublic(ctx, ep, saved); x.err != nil {
				x.err = fmt.Errorf("%s: %w", ep.Base.Host, x.err)
			}
			results <- x
		})
	}
	var errs []error
	var stale *result
	for range c.hosts {
		x := <-results
		if x.err != nil || ctx.Err() != nil {
			errs = append(errs, cmp.Or(ctx.Err(), x.err))
			continue
		}
		c.mu.Lock()
		if x.cfg.Revision < c.public.Revision && time.Since(c.saved.At) < time.Hour {
			installed := c.public.Revision
			c.mu.Unlock()
			cp := x
			stale = &cp
			errs = append(errs, fmt.Errorf("%s: revision %d is older than installed %d", c.hosts[x.i].Base.Host, x.cfg.Revision, installed))
			continue
		}
		c.lower = 0
		c.winner = x.i
		c.public = x.cfg
		c.notify()
		err := c.save(false, x.w, x.etag, time.Now())
		c.mu.Unlock()
		cancel()
		return err
	}
	if stale != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.lower++
		if c.lower >= 3 {
			c.lower = 0
			c.winner = stale.i
			c.public = stale.cfg
			c.notify()
			return c.save(false, stale.w, stale.etag, time.Now())
		}
	}
	return errors.Join(errs...)
}

func (c *Client) install(cfg core.Config, w *wire, at time.Time) {
	for _, ep := range cfg.Endpoints {
		tok := strings.TrimPrefix(ep.Base.Path, "/")
		if len(tok) >= 4 {
			c.registry.Add(ep.Base.Hostname(), tok)
		} else if tok != "" {
			c.registry.Add(ep.Base.Hostname(), ep.Base.Path)
		} else {
			c.registry.Add(ep.Base.Hostname())
		}
	}
	c.private = cfg.Endpoints
	c.expires = at.Add(time.Duration(w.MaxStaleSeconds) * time.Second)
	c.interval = cfg.RefreshSeconds
	c.notify()
}

func (c *Client) Private(ctx context.Context) error {
	c.mu.Lock()
	gen, key, first := c.generation, c.key, c.winner
	c.mu.Unlock()
	if key.Reveal() == "" {
		return nil
	}
	var errs []error
	for i := range c.hosts {
		c.mu.Lock()
		obsolete := c.generation != gen
		c.mu.Unlock()
		if obsolete || ctx.Err() != nil {
			return context.Canceled
		}
		ep := c.hosts[(first+i)%len(c.hosts)]
		resp, data, e := c.request(ctx, ep, key, "")
		if resp != nil && resp.Header.Values("X-Api-Version") != nil && (resp.StatusCode == 401 || resp.StatusCode == 403) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if gen != c.generation {
				return context.Canceled
			}
			c.verified = "rejected"
			return errors.Join(ErrRejected, c.clear())
		}
		if e == nil && resp.StatusCode != 200 {
			e = fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		var cfg core.Config
		var w *wire
		if e == nil {
			cfg, w, e = parse(data, true)
		}
		if e != nil {
			errs = append(errs, fmt.Errorf("%s: %w", ep.Base.Host, e))
			continue
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if gen != c.generation {
			return context.Canceled
		}
		now := time.Now()
		c.verified = "accepted"
		c.install(cfg, w, now)
		return c.save(true, w, "", now)
	}
	return errors.Join(errs...)
}

func (c *Client) State() (string, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.verified
	if v == "" {
		v = "unverified"
	}
	if c.saved.At.IsZero() {
		return v, 0
	}
	return v, int64(time.Since(c.saved.At).Seconds())
}
