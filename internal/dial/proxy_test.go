package dial

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
)

func TestProxies(t *testing.T) {
	u, _ := url.Parse("https://127.0.0.1:443")
	ep := core.Endpoint{Base: u}
	for _, scheme := range []string{"http", "socks5", "socks5h"} {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		done := make(chan bool, 1)
		go func() {
			c, e := l.Accept()
			if e != nil {
				done <- false
				return
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(2 * time.Second))
			if scheme == "http" {
				r, e := http.ReadRequest(bufio.NewReader(c))
				if e != nil || r.Method != "CONNECT" || r.Host != u.Host || r.UserAgent() != "" {
					done <- false
					return
				}
				io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
			} else {
				var b [10]byte
				io.ReadFull(c, b[:3])
				c.Write([]byte{5, 0})
				io.ReadFull(c, b[:])
				if b[0] != 5 || b[3] != 1 || b[4] != 127 {
					done <- false
					return
				}
				c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
			}
			done <- true
		}()
		for _, key := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "NO_PROXY", "no_proxy"} {
			t.Setenv(key, "")
		}
		raw := scheme + "://" + l.Addr().String()
		t.Setenv("all_proxy", raw)
		target := &url.URL{Scheme: "https", Host: "aa.example.test"}
		px, e := Proxy("env", target)
		if e != nil || px == nil || px.Scheme != scheme {
			t.Fatal(px, e)
		}
		t.Setenv("NO_PROXY", "example.test")
		if px, e = Proxy("env", target); e != nil || px != nil {
			t.Fatal("NO_PROXY ignored", px, e)
		}
		t.Setenv("NO_PROXY", "")
		c, _, e := New(Options{AllowPrivate: true, UpstreamProxy: raw}).connect(t.Context(), ep)
		l.Close()
		if e != nil || !<-done {
			t.Fatal(scheme, e)
		}
		c.Close()
	}
}
