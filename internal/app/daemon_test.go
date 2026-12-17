package app

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/engine"
	"github.com/DogeNet-LLC/omgvela/internal/netsim"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

func TestSnapshotTelemetry(t *testing.T) {
	w := netsim.New()
	defer w.Close()
	origin := w.Add("cfg", &netsim.Gateway{})
	s := settings.Defaults()
	s.ConfigURLs = []string{origin.Base.String()}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.Listen.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	dir := filepath.Join(t.TempDir(), "data")
	a := application{ctx: t.Context(), p: paths.Paths{Data: dir, Cache: filepath.Join(dir, "cache")}}
	eng, e := engine.Start(t.Context(), engine.Options{Paths: a.p, Settings: s, Dialer: w.Dialer})
	if e != nil {
		t.Fatal(e)
	}
	defer eng.Shutdown(context.Background())
	eng.Handler().Stats.Ping("bootstrap-1", 38123*time.Microsecond)
	st, eps := a.snapshot(eng)
	if len(eps) != 1 || eps[0].Primary != "SML" || !eps[0].Provisional || len(eps[0].History) == 0 || st.Probe.Phase == "" || len(st.Switches) != 3 || st.Switches[0].At.IsZero() {
		t.Fatal(st, eps)
	}
	if len(eng.Origins()) != 1 || eng.Dialer() != w.Dialer {
		t.Fatal("engine accessors")
	}
}
