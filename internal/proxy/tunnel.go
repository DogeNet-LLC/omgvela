package proxy

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"sync"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/dial"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
)

type TunnelRegistry struct {
	mu     sync.Mutex
	active map[net.Conn]*dial.Conn
	closed bool
}

func (t *TunnelRegistry) Count() int { t.mu.Lock(); defer t.mu.Unlock(); return len(t.active) }
func (t *TunnelRegistry) add(c net.Conn, u *dial.Conn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	if t.active == nil {
		t.active = map[net.Conn]*dial.Conn{}
	}
	t.active[c] = u
	return true
}

func (t *TunnelRegistry) remove(c net.Conn) { t.mu.Lock(); defer t.mu.Unlock(); delete(t.active, c) }
func (t *TunnelRegistry) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	for c, u := range t.active {
		c.Close()
		u.Abort()
	}
}

func (h *Handler) handshake(w http.ResponseWriter, r *http.Request, c *dial.Conn, ep core.Endpoint, up string, cfg core.Routing) {
	defer c.Abort()
	stop := context.AfterFunc(r.Context(), c.Abort)
	defer stop()
	out, _ := outgoing(r, ep, up)
	br := bufio.NewReader(c)
	sample := stats.ExchangeSample{Start: time.Now(), SkipTiming: true}
	// Entry here is terminal for endpoint selection, even on a zero-byte write.
	if r.Context().Err() != nil {
		return
	}
	c.Prepare(out)
	if out.Write(c) != nil {
		if r.Context().Err() == nil {
			h.Stats.Observe(ep.ID, stats.Lost)
		}
		lost(w)
		return
	}
	var resp *http.Response
	for {
		var err error
		resp, err = http.ReadResponse(br, out)
		if err != nil {
			if r.Context().Err() == nil {
				h.Stats.Observe(ep.ID, stats.Lost)
				lost(w)
			}
			return
		}
		if resp.StatusCode >= 200 || resp.StatusCode == 101 {
			break
		}
		informational(w, resp.StatusCode, textproto.MIMEHeader(resp.Header))
	}
	if resp.StatusCode != 101 {
		sample.Head = time.Now()
		defer resp.Body.Close()
		defer c.Abort()
		h.relay(w, r, ep, resp, cfg, c.Abort, sample)
		return
	}
	if x, ok := w.(*tracking); ok {
		x.head(101)
	}
	downstream, rw, e := http.NewResponseController(w).Hijack()
	if e != nil {
		abort(w, "client_closed")
	}
	defer downstream.Close()
	if !h.Traffic.Tunnels.add(downstream, c) {
		return
	}
	defer h.Traffic.Tunnels.remove(downstream)
	if _, e = fmt.Fprintf(rw, "HTTP/1.1 %s\r\n", resp.Status); e != nil {
		return
	}
	if resp.Header.Write(rw) != nil {
		return
	}
	if _, e = rw.WriteString("\r\n"); e != nil || rw.Flush() != nil {
		return
	}
	done := make(chan error, 2)
	copyOne := func(dst net.Conn, src io.Reader) {
		_, e := io.Copy(dst, src)
		if closer, ok := dst.(interface{ CloseWrite() error }); ok && e == nil {
			e = closer.CloseWrite()
		}
		done <- e
	}
	go copyOne(c, rw.Reader)
	go copyOne(downstream, br)
	if <-done == nil {
		select {
		case <-done:
			return
		case <-time.After(10 * time.Second):
		case <-r.Context().Done():
		}
	}
	downstream.Close()
	c.Abort()
	<-done
}
