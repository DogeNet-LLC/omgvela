package scrub_test

import (
	"io"
	"log/slog"
	"testing"

	"github.com/DogeNet-LLC/omgvela/internal/scrub"
)

func BenchmarkRedactClean(b *testing.B) {
	r := scrub.Redactor{}
	b.ReportAllocs()
	for b.Loop() {
		_ = r.Redact("/v1/chat/completions")
	}
}

func BenchmarkRedactWithRegistry(b *testing.B) {
	var g scrub.Registry
	g.Add("sk-test-secret-000011112222", "hidden.private.example.com", "secretPathToken1234567890")
	r := scrub.Redactor{Registry: &g}
	b.ReportAllocs()
	for b.Loop() {
		_ = r.Redact("POST /v1/chat/completions ep-tokyo-01 200")
	}
}

func BenchmarkRedactSecret(b *testing.B) {
	var g scrub.Registry
	g.Add("sk-test-secret-000011112222", "hidden.private.example.com")
	r := scrub.Redactor{Registry: &g}
	b.ReportAllocs()
	for b.Loop() {
		_ = r.Redact("Authorization: Bearer sk-test-secret-000011112222")
	}
}

func BenchmarkSlogHandler(b *testing.B) {
	var g scrub.Registry
	g.Add("sk-test-secret-000011112222", "hidden.private.example.com")
	logger := slog.New(scrub.Handler{Next: slog.NewTextHandler(io.Discard, nil), Redactor: scrub.Redactor{Registry: &g}})
	b.ReportAllocs()
	for b.Loop() {
		logger.Info("request", "method", "POST", "status", 200, "endpoint", "ep-tokyo-01", "duration", int64(42))
	}
}
