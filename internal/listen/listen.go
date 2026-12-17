// Package listen manages independently draining listener generations.
package listen

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

type Target struct {
	Port int
	LAN  bool
}

type generation struct {
	target    Target
	s         *http.Server
	listeners []net.Listener
}

type Manager struct {
	stateMu  sync.Mutex
	busy     map[net.Conn]bool
	mu       sync.Mutex
	current  *generation
	handler  http.Handler
	log      *log.Logger
	draining map[*generation]bool
	closed   bool
}

func New(h http.Handler, logs io.Writer) *Manager {
	if logs == nil {
		logs = io.Discard
	}
	return &Manager{busy: map[net.Conn]bool{}, handler: h, log: log.New(logs, "", 0), draining: map[*generation]bool{}}
}

func (m *Manager) Target() Target {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current == nil {
		return Target{}
	}
	return m.current.target
}

func (m *Manager) bind(t Target) (*generation, error) {
	v4, v6 := "127.0.0.1", "::1"
	if t.LAN {
		v4, v6 = "0.0.0.0", "::"
	}
	l, e := net.Listen("tcp4", net.JoinHostPort(v4, strconv.Itoa(t.Port)))
	if e != nil {
		return nil, e
	}
	t.Port = l.Addr().(*net.TCPAddr).Port
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	g := &generation{target: t, listeners: []net.Listener{l}, s: &http.Server{Handler: m.handler, ConnState: m.state, ReadHeaderTimeout: 30 * time.Second, IdleTimeout: 120 * time.Second, ErrorLog: m.log, Protocols: protocols, DisableGeneralOptionsHandler: true}}
	if l6, e := net.Listen("tcp6", net.JoinHostPort(v6, strconv.Itoa(t.Port))); e == nil {
		g.listeners = append(g.listeners, l6)
	}
	for _, l := range g.listeners {
		go g.s.Serve(l)
	}
	return g, nil
}

func (m *Manager) retire(g *generation) {
	for _, l := range g.listeners {
		l.Close()
	}
	g.s.SetKeepAlivesEnabled(false)
	m.draining[g] = true
	go func() { g.s.Shutdown(context.Background()); m.mu.Lock(); delete(m.draining, g); m.mu.Unlock() }()
}

func (m *Manager) Rebind(t Target) error { return m.Apply(t, nil) }
func (m *Manager) Apply(t Target, persist func() error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return net.ErrClosed
	}
	old := m.current
	if old != nil && old.target == t {
		if persist != nil {
			return persist()
		}
		return nil
	}
	swap := old != nil && old.target.Port == t.Port
	if swap {
		m.retire(old)
	}
	g, e := m.bind(t)
	if swap {
		until := time.Now().Add(200 * time.Millisecond)
		for e != nil && time.Now().Before(until) {
			time.Sleep(10 * time.Millisecond)
			g, e = m.bind(t)
		}
	}
	if e == nil && persist != nil {
		e = persist()
	}
	if e != nil {
		if g != nil {
			m.retire(g)
		}
		if swap {
			var rollback error
			m.current, rollback = m.bind(old.target)
			return errors.Join(e, rollback)
		}
		return e
	}
	m.current = g
	if old != nil && !swap {
		m.retire(old)
	}
	return nil
}

func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	if m.current != nil {
		m.retire(m.current)
		m.current = nil
	}
	var servers []*http.Server
	for g := range m.draining {
		servers = append(servers, g.s)
	}
	m.mu.Unlock()
	for _, s := range servers {
		// retire already closed the listeners, which Shutdown closes again.
		if e := s.Shutdown(ctx); e != nil && !errors.Is(e, net.ErrClosed) {
			for _, s := range servers {
				s.Close()
			}
			return e
		}
	}
	return nil
}

func (m *Manager) state(c net.Conn, s http.ConnState) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if s == http.StateNew || s == http.StateActive {
		m.busy[c] = true
	} else {
		delete(m.busy, c)
	}
}

func (m *Manager) Idle() bool { m.stateMu.Lock(); defer m.stateMu.Unlock(); return len(m.busy) == 0 }
func (m *Manager) Drain() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	if m.current != nil {
		m.retire(m.current)
		m.current = nil
	}
}
