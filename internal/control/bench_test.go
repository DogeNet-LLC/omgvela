package control

import (
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/scrub"
)

func BenchmarkServerRecord(b *testing.B) {
	var reg scrub.Registry
	reg.Add("sk-test-secret-000011112222", "hidden.private.example.com")
	s := &Server{Redactor: scrub.Redactor{Registry: &reg}}
	now := time.Now()
	b.ReportAllocs()
	for i := uint64(1); b.Loop(); i++ {
		s.Record(Request{ID: i, Method: "POST", Path: "/v1/chat/completions", Endpoint: "ep-tokyo-01", Start: now, Bucket: "S", RouteReason: "primary"})
		s.Record(Request{ID: i, Method: "POST", Path: "/v1/chat/completions", Endpoint: "ep-tokyo-01", Start: now, Bucket: "S", RouteReason: "primary", Status: 200, Head: 45})
		s.Record(Request{ID: i, Method: "POST", Path: "/v1/chat/completions", Endpoint: "ep-tokyo-01", Start: now, Bucket: "S", RouteReason: "primary", Status: 200, Head: 45, Duration: 120, Bytes: 4096, Done: true})
	}
}

func BenchmarkSafeJSONRequests200(b *testing.B) {
	var reg scrub.Registry
	reg.Add("sk-test-secret-000011112222", "hidden.private.example.com")
	s := &Server{Redactor: scrub.Redactor{Registry: &reg}}
	now := time.Now()
	for i := uint64(1); i <= 200; i++ {
		s.Record(Request{ID: i, Method: "POST", Path: "/v1/chat/completions", Endpoint: "ep-tokyo-01", Start: now, Bucket: "S", RouteReason: "primary", Status: 200, Head: 45, Duration: 120, Bytes: 4096, Done: true})
	}
	reqs := s.ledger.requests()
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.safeJSON(reqs); err != nil {
			b.Fatal(err)
		}
	}
}
