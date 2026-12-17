package listen

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func addr(p int) string { return fmt.Sprintf("127.0.0.1:%d", p) }
func TestLSRebind(t *testing.T) {
	release := make(chan struct{})
	m := New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			c, rw, e := w.(http.Hijacker).Hijack()
			if e != nil {
				t.Error(e)
				return
			}
			defer c.Close()
			io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			b, _ := rw.ReadByte()
			c.Write([]byte{b})
			return
		}
		if r.URL.Path == "/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "first")
			w.(http.Flusher).Flush()
			<-release
		}
		io.WriteString(w, "last")
	}), nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	defer m.Shutdown(ctx)
	if e := m.Rebind(Target{}); e != nil {
		t.Fatal(e)
	}
	old := m.Target()
	open := func(path string) (net.Conn, *http.Response) {
		c, e := net.DialTimeout("tcp", addr(m.Target().Port), time.Second)
		if e != nil {
			t.Fatal(e)
		}
		c.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: local.example.test\r\n\r\n", path)
		res, e := http.ReadResponse(bufio.NewReader(c), nil)
		if e != nil {
			t.Fatal(e)
		}
		return c, res
	}
	ws, res := open("/ws")
	defer ws.Close()
	if res.StatusCode != 101 {
		t.Fatal(res)
	}
	stream, r := open("/stream")
	defer stream.Close()
	if e := m.Rebind(Target{}); e != nil {
		t.Fatal(e)
	}
	if c, e := net.DialTimeout("tcp", addr(old.Port), time.Second); e == nil {
		c.Close()
		t.Fatal("old port accepts")
	}
	newTarget := m.Target()
	if e := m.Rebind(Target{Port: newTarget.Port, LAN: true}); e != nil {
		t.Fatal(e)
	}
	if e := m.Rebind(newTarget); e != nil {
		t.Fatal(e)
	}
	if e := m.Apply(Target{Port: newTarget.Port, LAN: true}, func() error { return errors.New("persist failed") }); e == nil || m.Target() != newTarget {
		t.Fatal("rollback", e)
	}
	occupied, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer occupied.Close()
	if e = m.Rebind(Target{Port: occupied.Addr().(*net.TCPAddr).Port}); e == nil || m.Target() != newTarget {
		t.Fatal("bind failure")
	}
	c, answer := open("/")
	defer c.Close()
	if b, e := io.ReadAll(answer.Body); e != nil || string(b) != "last" {
		t.Fatal(string(b), e)
	}
	close(release)
	if b, e := io.ReadAll(r.Body); e != nil || string(b) != "firstlast" {
		t.Fatal(string(b), e)
	}
	ws.Write([]byte("x"))
	var b [1]byte
	if _, e = io.ReadFull(ws, b[:]); e != nil || b[0] != 'x' {
		t.Fatal(b, e)
	}
}
