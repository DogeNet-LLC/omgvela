package proxy_test

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/netsim"
)

func socket(t *testing.T, script func(net.Conn)) (net.Conn, *netsim.Gateway) {
	t.Helper()
	w := netsim.New()
	t.Cleanup(w.Close)
	a := &netsim.Gateway{Script: script}
	b := new(netsim.Gateway)
	h := setup(w, w.Add("aa", a), w.Add("bb", b))
	t.Cleanup(h.Pool.Close)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, e := net.Dial("tcp", srv.Listener.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(3 * time.Second))
	return c, b
}

func TestZREarlyAndInformational(t *testing.T) {
	c, b := socket(t, func(c net.Conn) {
		r, e := http.ReadRequest(bufio.NewReader(c))
		if e != nil {
			t.Error(e)
			return
		}
		if r.Header.Get("Expect") != "" {
			t.Error("forwarded expect")
		}
		io.WriteString(c, "HTTP/1.1 103 Early Hints\r\nLink: </asset>\r\n\r\nHTTP/1.1 401 Unauthorized\r\nContent-Length: 4\r\nConnection: close\r\n\r\ndeny")
		// Keep the response readable while the proxy stops the pending upload.
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		io.Copy(io.Discard, r.Body)
	})
	fmt.Fprint(c, "POST /upload HTTP/1.1\r\nHost: local.example.test\r\nExpect: 100-continue\r\nContent-Length: 1048576\r\n\r\n")
	br := bufio.NewReader(c)
	r, e := http.ReadResponse(br, nil)
	if e != nil || r.StatusCode != 100 {
		t.Fatal(r, e)
	}
	io.WriteString(c, strings.Repeat("a", 65536))
	r, e = http.ReadResponse(br, nil)
	if e != nil || r.StatusCode != 103 || r.Header.Get("Link") == "" {
		t.Fatal(r, e)
	}
	r, e = http.ReadResponse(br, nil)
	if e != nil || r.StatusCode != 401 || r.Header.Get("Link") != "" {
		t.Fatal(r, e)
	}
	data, e := io.ReadAll(r.Body)
	if e != nil || string(data) != "deny" || b.Ledger().Connections != 0 {
		t.Fatal(string(data), e)
	}
}

func TestZRTornStreamSocket(t *testing.T) {
	for _, chunked := range []bool{true, false} {
		next := make(chan struct{})
		c, b := socket(t, func(c net.Conn) {
			http.ReadRequest(bufio.NewReader(c))
			framing := "Content-Length: 20\r\n\r\nabc"
			if chunked {
				framing = "Transfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n"
			}
			io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n"+framing)
			select {
			case <-next:
			case <-time.After(5 * time.Second):
			}
		})
		fmt.Fprint(c, "GET /stream HTTP/1.1\r\nHost: local.example.test\r\n\r\n")
		r, e := http.ReadResponse(bufio.NewReader(c), nil)
		if e != nil {
			t.Fatal(e)
		}
		var bytes [3]byte
		_, e = io.ReadFull(r.Body, bytes[:])
		close(next)
		if e != nil || string(bytes[:]) != "abc" {
			t.Fatal(bytes, e)
		}
		data, e := io.ReadAll(r.Body)
		if !errors.Is(e, io.ErrUnexpectedEOF) || len(data) != 0 || b.Ledger().Connections != 0 {
			t.Fatal(string(data), e)
		}
	}
}

func TestWSRejectedAndReset(t *testing.T) {
	for _, reply := range []string{"HTTP/1.1 403 Forbidden\r\nContent-Length: 2\r\n\r\nno", ""} {
		c, b := socket(t, func(c net.Conn) {
			http.ReadRequest(bufio.NewReader(c))
			io.WriteString(c, reply)
		})
		fmt.Fprint(c, "GET /custom HTTP/1.1\r\nHost: local.example.test\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		r, e := http.ReadResponse(bufio.NewReader(c), nil)
		if e != nil {
			t.Fatal(e)
		}
		data, e := io.ReadAll(r.Body)
		if e != nil || b.Ledger().Connections != 0 || reply != "" && (r.StatusCode != 403 || string(data) != "no") || reply == "" && r.StatusCode != 502 {
			t.Fatal(r.StatusCode, e)
		}
	}
}
