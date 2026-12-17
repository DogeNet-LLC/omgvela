package ipc

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/paths"
)

func TestNamedPipeOwnerAndFirstInstance(t *testing.T) {
	name, sid, e := pipe(true)
	if e != nil || !strings.Contains(name, sid.String()) {
		t.Fatal("SID pipe", e)
	}
	p := paths.Paths{}
	l, e := bind(p, true)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	if other, e := bind(p, true); e == nil {
		other.Close()
		t.Fatal("duplicate pipe")
	}
	done := make(chan error, 1)
	go func() {
		c, e := l.Accept()
		if e == nil {
			defer c.Close()
			var b [1]byte
			_, e = c.Read(b[:])
		}
		done <- e
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c, e := dial(ctx, p, true)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e = c.Write([]byte{1}); e != nil {
		t.Fatal(e)
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}
