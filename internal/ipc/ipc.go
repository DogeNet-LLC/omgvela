// Package ipc exposes only authenticated local streams.
package ipc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"

	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

var ErrBusy = errors.New("another instance owns the local control channel")

type Listener struct {
	local  net.Listener
	lock   *os.File
	once   sync.Once
	system bool
}

func (l *Listener) Addr() net.Addr { return l.local.Addr() }
func (l *Listener) Close() error {
	var e error
	l.once.Do(func() { e = l.local.Close(); l.lock.Close() })
	return e
}

func (l *Listener) Accept() (net.Conn, error) {
	for {
		c, e := l.local.Accept()
		if e != nil {
			return nil, e
		}
		if peer(c, l.system) {
			return c, nil
		}
		c.Close()
	}
}

func Listen(p paths.Paths) (*Listener, error) { return listen(p, false) }
func listen(p paths.Paths, test bool) (*Listener, error) {
	dir := filepath.Join(p.Data, "run")
	for _, d := range []string{p.Data, dir, p.Run} {
		if e := settings.Ensure(d); e != nil {
			return nil, e
		}
	}
	name := filepath.Join(dir, "daemon.lock")
	f, e := settings.Lock(name)
	if errors.Is(e, settings.ErrLocked) {
		return nil, ErrBusy
	}
	if e != nil {
		return nil, e
	}
	l, e := bind(p, test)
	if e != nil {
		f.Close()
		return nil, e
	}
	return &Listener{local: l, lock: f, system: p.Run == "/run/omgvela"}, nil
}

func Dial(ctx context.Context, p paths.Paths) (net.Conn, error) {
	if p.Run == "" || p.Data == "" {
		return nil, settings.ErrPermissions
	}
	return dial(ctx, p, false)
}

func Selftest(ctx context.Context, p paths.Paths) error {
	l, e := listen(p, true)
	if e != nil {
		return e
	}
	defer l.Close()
	done := make(chan error, 1)
	go func() {
		c, e := l.Accept()
		if e == nil {
			c.Close()
		}
		done <- e
	}()
	c, e := dial(ctx, p, true)
	if e != nil {
		return e
	}
	defer c.Close()
	select {
	case e := <-done:
		return e
	case <-ctx.Done():
		return ctx.Err()
	}
}
