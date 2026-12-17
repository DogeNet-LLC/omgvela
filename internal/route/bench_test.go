package route

import (
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
)

func BenchmarkRouterBuild32(b *testing.B) {
	cfg := core.Defaults()
	book := stats.New(cfg.Routing)
	for i := range 32 {
		id := core.EndpointID(fmt.Sprintf("ep-%02d", i))
		u, _ := url.Parse(fmt.Sprintf("https://ep-%02d.example.com", i))
		cfg.Endpoints = append(cfg.Endpoints, core.Endpoint{ID: id, Tier: core.TierPublic, Base: u, Label: u.Hostname(), Weight: 100})
		book.Ping(id, time.Duration(20+i*5)*time.Millisecond)
		book.Upload(id, float64(50-i)*1e6)
	}
	ss := book.Snapshots()
	r := New()
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		r.Build(cfg, ss)
	}
}
