package stats

import (
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/core"
)

func BenchmarkObserveHighLoad(b *testing.B) {
	book := New(core.Defaults().Routing)
	for range 10000 {
		book.Observe("ep-1", Served)
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if i%10 == 0 {
			book.Observe("ep-1", Lost)
		} else {
			book.Observe("ep-1", Served)
		}
	}
}

func BenchmarkSnapshotsHighLoad(b *testing.B) {
	book := New(core.Defaults().Routing)
	ids := []core.EndpointID{"ep-1", "ep-2", "ep-3", "ep-4"}
	for _, id := range ids {
		for range 10000 {
			book.Observe(id, Served)
		}
	}
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		_ = book.Snapshots()
	}
}

func BenchmarkExchange(b *testing.B) {
	book := New(core.Defaults().Routing)
	now := time.Now()
	sample := ExchangeSample{Start: now, Written: now.Add(time.Millisecond), Head: now.Add(55 * time.Millisecond), GW: 20 * time.Millisecond, Bytes: 2048}
	b.ReportAllocs()
	for b.Loop() {
		book.Exchange("ep-1", sample)
	}
}
