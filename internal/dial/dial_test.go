package dial

import (
	"net"
	"net/netip"
	"net/url"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
)

type deadlineConn struct {
	net.Conn
	deadlines int
	last      time.Time
}

func (d *deadlineConn) Write(b []byte) (int, error) { return len(b), nil }
func (d *deadlineConn) SetWriteDeadline(t time.Time) error {
	d.deadlines++
	d.last = t
	return nil
}

func TestCounterWriteRefreshesOnClockRollback(t *testing.T) {
	dc := &deadlineConn{}
	c := &counter{Conn: dc}
	c.ready.Store(true)
	// Simulate a recorded wall-clock timestamp ahead of time.Now() (e.g., NTP step back).
	c.deadlineAt.Store(time.Now().Add(time.Minute).UnixNano())
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	if dc.deadlines != 1 || dc.last.IsZero() {
		t.Fatalf("expected write deadline refresh on clock rollback, got %d (%v)", dc.deadlines, dc.last)
	}
}

func TestSECGuard(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "::1", "::", "0.0.0.0", "169.254.1.1", "10.0.0.1", "172.16.0.1", "192.168.0.1", "fe80::1", "fd00::1", "ff02::1", "224.0.0.1", "::ffff:127.0.0.1",
		"64:ff9b::1", "2002::1", "2001::1", "::a00:1", "fec0::1"} {
		if Allowed(netip.MustParseAddr(s)) {
			t.Error(s)
		}
	}
	for _, s := range []string{"198.18.0.1", "198.19.255.254", "100.64.0.1", "100.127.255.254"} {
		if !Allowed(netip.MustParseAddr(s)) {
			t.Error(s)
		}
	}
	u, _ := url.Parse("https://127.0.0.1:443")
	if _, _, e := New(Options{}).connect(t.Context(), core.Endpoint{Base: u}); e == nil || e.Error() != "dns: guard" {
		t.Fatal(e)
	}
}
