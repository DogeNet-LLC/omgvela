// Package pool leases exclusive HTTP/1.1 connections. Only the lease can
// enter the write path. Transport.RoundTrip is never part of an exchange.
package pool

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
)

type Pool struct {
	Dialer dial.Dialer
	mu     sync.Mutex
	groups map[core.EndpointID]*group
	closed bool
}

type group struct {
	idle    []*entry
	ttl     time.Duration
	updated time.Time
}

type entry struct {
	cc      *http.ClientConn
	wire    *dial.Conn
	id      core.EndpointID
	address string
	group   *group
	since   time.Time
	timer   *time.Timer
}

type Lease struct {
	pool     *Pool
	entry    *entry
	baseline uint64
	sent     atomic.Bool
	released atomic.Bool
	Reused   bool
	IdleAge  time.Duration
	Timings  dial.Timings
}

var http1Protocols = func() *http.Protocols {
	p := new(http.Protocols)
	p.SetHTTP1(true)
	return p
}()

func New(d dial.Dialer) *Pool { return &Pool{Dialer: d, groups: make(map[core.EndpointID]*group)} }
func (g *group) age() {
	for g.ttl < 30*time.Second && time.Since(g.updated) >= time.Hour {
		g.ttl = min(30*time.Second, g.ttl+g.ttl/10)
		g.updated = g.updated.Add(time.Hour)
	}
}

func (g *group) lower(d time.Duration) {
	g.ttl = max(5*time.Second, min(g.ttl, d))
	g.updated = time.Now()
}

func (p *Pool) TTL(id core.EndpointID) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	g := p.groups[id]
	if g == nil {
		return 30 * time.Second
	}
	g.age()
	return g.ttl
}

func (p *Pool) Acquire(ctx context.Context, ep core.Endpoint) (*Lease, error) {
	return p.acquire(ctx, ep, false)
}

func (p *Pool) Fresh(ctx context.Context, ep core.Endpoint) (*Lease, error) {
	return p.acquire(ctx, ep, true)
}

func (p *Pool) acquire(ctx context.Context, ep core.Endpoint, fresh bool) (*Lease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	addr := dial.Address(ep.Base)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, net.ErrClosed
	}
	g := p.groups[ep.ID]
	if g == nil {
		g = &group{ttl: 30 * time.Second}
		p.groups[ep.ID] = g
	}
	g.age()
	for !fresh && len(g.idle) > 0 {
		n := len(g.idle) - 1
		c := g.idle[n]
		g.idle = g.idle[:n]
		c.timer.Stop()
		age, ttl := time.Now().Round(0).Sub(c.since.Round(0)), g.ttl
		p.mu.Unlock()
		if c.address == addr && age >= 0 && age < ttl && c.cc.Err() == nil && c.cc.Reserve() == nil {
			return &Lease{pool: p, entry: c, Reused: true, IdleAge: age, baseline: c.wire.Sent()}, nil
		}
		c.cc.Close()
		p.mu.Lock()
	}
	p.mu.Unlock()
	c := &entry{id: ep.ID, address: addr, group: g}
	l := &Lease{pool: p, entry: c}
	factory := http.Transport{Protocols: http1Protocols, DisableCompression: true, MaxResponseHeaderBytes: 1 << 20,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}},
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			wire, t, err := p.Dialer.Dial(ctx, ep)
			if err != nil {
				return nil, err
			}
			c.wire = wire
			l.Timings = t
			return wire, nil
		}}
	cc, err := factory.NewClientConn(ctx, "https", addr)
	if err != nil {
		return nil, err
	}
	c.cc = cc
	cc.SetStateHook(func(cc *http.ClientConn) {
		if cc.Err() != nil {
			p.remove(c, true, time.Time{})
		}
	})
	if err = cc.Reserve(); err != nil {
		cc.Close()
		return nil, err
	}
	l.baseline = c.wire.Sent()
	return l, nil
}

func (p *Pool) remove(c *entry, learn bool, since time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	g := c.group
	i := slices.Index(g.idle, c)
	if i < 0 || !since.IsZero() && since != c.since {
		return
	}
	g.idle = slices.Delete(g.idle, i, i+1)
	c.timer.Stop()
	if learn {
		g.lower(time.Now().Round(0).Sub(c.since.Round(0)) * 7 / 10)
	}
	go c.cc.Close()
}

var ErrCommitted = errors.New("exchange already committed")
var ErrStale = errors.New("connection closed before commitment")

func (l *Lease) Sent() uint64    { return l.entry.wire.Sent() - l.baseline }
func (l *Lease) Commit() bool    { return l.sent.CompareAndSwap(false, true) }
func (l *Lease) Committed() bool { return l.sent.Load() }
func (l *Lease) Abort()          { l.entry.wire.Abort() }
func (l *Lease) Send(r *http.Request) (*http.Response, error) {
	if l.released.Load() || l.Committed() {
		return nil, ErrCommitted
	}
	if l.entry.cc.Err() != nil {
		return nil, ErrStale
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if !l.Commit() {
		return nil, ErrCommitted
	}
	l.entry.wire.Prepare(r)
	resp, err := l.entry.cc.RoundTrip(r)
	if err != nil && l.Reused && l.IdleAge >= time.Second && r.Context().Err() == nil {
		l.pool.mu.Lock()
		g := l.entry.group
		g.lower(g.ttl / 2)
		l.pool.mu.Unlock()
	}
	if err == nil {
		for _, kv := range strings.Split(resp.Header.Get("Keep-Alive"), ",") {
			k, v, _ := strings.Cut(strings.TrimSpace(kv), "=")
			if strings.EqualFold(k, "timeout") {
				if n, e := strconv.ParseUint(v, 10, 32); e == nil {
					l.pool.mu.Lock()
					l.entry.group.lower(time.Duration(n) * 800 * time.Millisecond)
					l.pool.mu.Unlock()
				}
			}
		}
	}
	return resp, err
}

// Finish consumes the reservation exactly once. eof refers to framing EOF,
// including the terminal chunk and trailers.
func (l *Lease) Finish(resp *http.Response, eof bool) {
	if !l.released.CompareAndSwap(false, true) {
		return
	}
	c, p := l.entry, l.pool
	if !l.sent.Load() {
		c.cc.Release()
	}
	reuse := resp != nil && eof && !resp.Close && resp.ProtoAtLeast(1, 1) && resp.StatusCode != 101
	if !reuse {
		c.wire.Abort()
	}
	if resp != nil && resp.Body.Close() != nil {
		reuse = false
	}
	if !reuse || c.cc.Err() != nil || c.cc.Available() == 0 {
		c.cc.Close()
		return
	}
	p.mu.Lock()
	g := c.group
	if p.closed || p.groups[c.id] != g || c.cc.Err() != nil {
		p.mu.Unlock()
		c.cc.Close()
		return
	}
	var old *entry
	if len(g.idle) >= 8 {
		old = g.idle[0]
		g.idle = g.idle[1:]
		old.timer.Stop()
	}
	since := time.Now()
	c.since = since
	c.timer = time.AfterFunc(g.ttl, func() { p.remove(c, false, since) })
	g.idle = append(g.idle, c)
	p.mu.Unlock()
	if old != nil {
		old.cc.Close()
	}
}

// Fetch performs a bounded, single-attempt discovery request without redirects.
func (p *Pool) Fetch(r *http.Request, ep core.Endpoint, limit int64) (*http.Response, []byte, error) {
	l, err := p.Acquire(r.Context(), ep)
	if err != nil {
		return nil, nil, err
	}
	resp, err := l.Send(r)
	if err != nil {
		l.Finish(nil, false)
		return nil, nil, err
	}
	// Rejection must revoke private assignments even if the server never
	// completes the response body. Discovery only consumes successful bodies.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotModified {
		l.Finish(resp, false)
		return resp, nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(data)) > limit {
		err = errors.New("response too large")
	}
	l.Finish(resp, err == nil)
	return resp, data, err
}

func (p *Pool) Forget(id core.EndpointID) {
	p.mu.Lock()
	g := p.groups[id]
	delete(p.groups, id)
	var idle []*entry
	if g != nil {
		idle = g.idle
		g.idle = nil
		for _, c := range idle {
			c.timer.Stop()
		}
	}
	p.mu.Unlock()
	for _, c := range idle {
		c.cc.Close()
	}
}

func (p *Pool) Flush() {
	p.mu.Lock()
	groups := p.groups
	p.groups = make(map[core.EndpointID]*group)
	var idle []*entry
	for _, g := range groups {
		idle = append(idle, g.idle...)
		g.idle = nil
	}
	p.mu.Unlock()
	for _, c := range idle {
		c.timer.Stop()
		c.wire.Abort()
		c.cc.Close()
	}
}

func (p *Pool) Close() {
	p.mu.Lock()
	p.closed = true
	var ids []core.EndpointID
	for id := range p.groups {
		ids = append(ids, id)
	}
	p.mu.Unlock()
	for _, id := range ids {
		p.Forget(id)
	}
}
