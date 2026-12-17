package scrub_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
)

func TestSECGate(t *testing.T) {
	var g scrub.Registry
	r := scrub.Redactor{Registry: &g}
	const host = "hidden.example.test"
	const token = "synthetic/test?canary"
	key := scrub.New("sk-test-0000")
	u, _ := url.Parse("https://" + host + "/synthetic")
	ep := core.Endpoint{ID: "p_aa", Tier: core.TierPrivate, Base: u, Label: "Private"}
	b, _ := json.Marshal([]any{ep, key})
	text := fmt.Sprintf("%v %#v %s", key, ep, b)
	if strings.Contains(text, host) || strings.Contains(text, key.Reveal()) {
		t.Fatal("format")
	}
	g.Add(host, token, key.Reveal())
	var log bytes.Buffer
	logger := slog.New(scrub.Handler{Next: slog.NewJSONHandler(&log, nil), Redactor: r})
	for _, s := range []string{host, token, url.QueryEscape(token), base64.StdEncoding.EncodeToString([]byte(token)), key.Reveal(), "Authorization: Bearer canary", "X-API-Key: canary", "X-Goog-Api-Key: canary", "?key=canary", "key=canary", "api-key: canary", `RawQuery:"key=canary&alt=sse"`, `url.Values{"key":[]string{"canary"}}`, "%253Fkey%253Dcanary", "Sec-WebSocket-Protocol: openai-insecure-api-key.canary", "https://user:canary@aa.example.test", "/abcdefghijklmnopqrstuvwxyz1234/x", "\x1b[31mcanary\x1b[0m", "\x1b]0;canary\x07"} {
		if r.Verify([]byte(s)) == nil {
			t.Errorf("missed %q", s)
		}
		out := r.Redact(s)
		if r.Verify([]byte(out)) != nil {
			t.Error(out)
		}
		logger.With("endpoint", ep).WithGroup("group").Error(s, "error", fmt.Errorf("wrapped %s", s), "header", s)
	}
	if r.Verify(log.Bytes()) != nil || strings.Contains(log.String(), host) {
		t.Fatal("log leaked")
	}
}

func TestFastPathAndEdgeCases(t *testing.T) {
	var g scrub.Registry
	g.Add("sk-test-secret-000011112222", "hidden.private.example.com")
	r := scrub.Redactor{Registry: &g}
	clean := []string{
		"", "POST", "/v1/chat/completions", "ep-tokyo-01",
		"2026-12-17T13:12:00.123456789+09:00",
		"http://127.0.0.1:22333/v1", "https://apic1.ohmycdn.com:443/v1/models",
		"::1", "POST /v1/responses ep-01 200",
		"/short_segment_21chars",
	}
	for _, s := range clean {
		if got := r.Redact(s); got != s {
			t.Errorf("clean string mutated: %q -> %q", s, got)
		}
		raw, _ := json.Marshal(map[string]string{"v": s})
		out, err := r.RedactJSON(raw)
		if err != nil || string(out) != string(raw) {
			t.Errorf("clean JSON mutated: %s -> %s (%v)", raw, out, err)
		}
	}
	dirty := []string{
		"Authorization: Bearer tok",
		"authorization : secret",
		`{"key": "secret"}`,
		`{"key": ["secret"]}`,
		"Cookie: session=abc",
		"Set-Cookie: a=b",
		"X-Api-Key=12345",
		"sk-abcdefgh",
		"omg-ab-v1-abcdefgh",
		"oa-ab-v2-abcdefgh",
		"AIza012345678901234567890123456789",
		"https://user:pass@example.com",
		"/0123456789012345678901",
		"hidden.private.example.com",
		"HIDDEN.PRIVATE.EXAMPLE.COM",
		"prefix %73k-test-secret-000011112222",
		"ctrl\x00byte",
		"c1\u0085ctrl",
		"openai-insecure-api-key.xyz",
		"Bearer abcdef",
	}
	for _, s := range dirty {
		got := r.Redact(s)
		if got == s {
			t.Errorf("dirty string not redacted: %q", s)
		}
		if r.Verify([]byte(got)) != nil {
			t.Errorf("dirty string leaked after redact: %q -> %q", s, got)
		}
		raw, _ := json.Marshal(map[string]string{"v": s})
		out, err := r.RedactJSON(raw)
		if err != nil || r.Verify(out) != nil {
			t.Errorf("dirty JSON leaked: %s -> %s (%v)", raw, out, err)
		}
	}

	// Control characters or ANSI escapes splitting a carrier or registered secret
	// must not bypass redaction after controls are stripped.
	splitByControl := []string{
		"api-key\x00: super-secret",
		"api-key\r: super-secret",
		"sk\x00-1234567890",
		"sk\x1b[31m-1234567890",
		"h\x00idden.private.example.com",
		"hidden\x1b[0m.private.example.com",
		"sk%00-1234567890",
		"h%00idden.private.example.com",
	}
	for _, s := range splitByControl {
		got := r.Redact(s)
		if r.Verify([]byte(got)) != nil || strings.Contains(got, "super-secret") || strings.Contains(got, "1234567890") || strings.Contains(got, "private.example.com") {
			t.Errorf("control-split secret leaked: %q -> %q", s, got)
		}
		raw, _ := json.Marshal(map[string]string{"v": s})
		out, err := r.RedactJSON(raw)
		if err != nil || r.Verify(out) != nil || strings.Contains(string(out), "super-secret") || strings.Contains(string(out), "1234567890") || strings.Contains(string(out), "private.example.com") {
			t.Errorf("control-split JSON secret leaked: %s -> %s (%v)", raw, out, err)
		}
	}
}
