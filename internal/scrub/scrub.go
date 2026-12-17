// Package scrub provides safe values, a redacting sink and a final export gate.
package scrub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

const mask = "[redacted]"

type Secret struct{ value string }

func New(s string) Secret                   { return Secret{s} }
func (s Secret) Reveal() string             { return s.value }
func (Secret) String() string               { return mask }
func (Secret) GoString() string             { return mask }
func (Secret) MarshalJSON() ([]byte, error) { return json.Marshal(mask) }
func (Secret) LogValue() slog.Value         { return slog.StringValue(mask) }

// pairSet is an 8 KiB bitset indexed by adjacent ASCII-lowercased byte pairs.
type pairSet [1024]uint64

func (p *pairSet) add(a, b byte) {
	idx := uint16(asciiLower(a))<<8 | uint16(asciiLower(b))
	p[idx>>6] |= 1 << (idx & 63)
}

func (p *pairSet) has(a, b byte) bool {
	idx := uint16(a)<<8 | uint16(b)
	return p[idx>>6]&(1<<(idx&63)) != 0
}

type regState struct {
	pattern     *regexp.Regexp
	minLen      int
	hasShort    bool
	hasNonASCII bool
	pairs       pairSet
}

type Registry struct {
	mu       sync.Mutex
	literals map[string]bool
	state    atomic.Pointer[regState]
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func (r *Registry) Add(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.literals == nil {
		r.literals = map[string]bool{}
	}
	changed := false
	for _, s := range values {
		if s == "" || r.literals[s] {
			continue
		}
		changed = true
		for _, v := range []string{s, url.PathEscape(s), url.QueryEscape(s), base64.RawStdEncoding.EncodeToString([]byte(s)), base64.RawURLEncoding.EncodeToString([]byte(s))} {
			if v != "" {
				r.literals[v] = true
			}
		}
	}
	if !changed {
		return
	}
	list := make([]string, 0, len(r.literals))
	st := &regState{minLen: int(^uint(0) >> 1)}
	for s := range r.literals {
		list = append(list, regexp.QuoteMeta(s))
		if len(s) < st.minLen {
			st.minLen = len(s)
		}
		if len(s) < 2 {
			st.hasShort = true
			continue
		}
		if s[0] >= 0x80 || s[1] >= 0x80 {
			st.hasNonASCII = true
			continue
		}
		st.pairs.add(s[0], s[1])
	}
	sort.Slice(list, func(i, j int) bool { return len(list[i]) > len(list[j]) })
	st.pattern = regexp.MustCompile("(?i)" + strings.Join(list, "|"))
	r.state.Store(st)
}

type Redactor struct{ Registry *Registry }

// Single source of truth for credential carriers: both the RE2 expression and
// the fast-path pre-filter derive from these tables so they cannot drift.
var (
	carrierHeaders = []string{
		"proxy-authorization", "authorization", "api-key", "x-api-key",
		"x-goog-api-key", "sec-websocket-protocol", "cookie", "set-cookie",
	}
	carrierParams = []string{"key", "api[_-]?key", "access_token", "token", "signature"}
	carrierTokens = []struct {
		prefix  string // ASCII lowercase literal prefix that begins every match
		pattern string // RE2 clause (case-insensitive)
	}{
		{"bearer", `\bbearer\s+[^\s"']+`},
		{"openai-insecure-api-key.", `openai-insecure-api-key\.[^\s,"']+`},
		{"sk-", `\bsk-[a-z0-9_-]{8,}`},
		{"omg-", `\bomg-[a-z]{2,6}-v[0-9]+-[a-z0-9._-]{8,}`},
		{"oa-", `\boa-[a-z]{2,6}-v[0-9]+-[a-z0-9._-]{8,}`},
		{"aiza", `\bAIza[0-9a-z_-]{30,}`},
	}
)

var controls = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?|\x1b\[[0-?]*[ -/]*[@-\x7e]|[\x00-\x08\x0b-\x1f\x7f-\x9f]`)
var carriers = func() *regexp.Regexp {
	parts := []string{
		`\b(?:` + strings.Join(carrierHeaders, "|") + `)["']?\s*[:=].*$`,
		`["']key["']\s*:\s*["'\[].*$`,
		`(?:^|[?&"\s'])(?:` + strings.Join(carrierParams, "|") + `)=[^&\s"']+`,
		`//[^/\s@]+@`,
		`/[a-z0-9_-]{22,}`,
	}
	for _, tok := range carrierTokens {
		parts = append(parts, tok.pattern)
	}
	return regexp.MustCompile(`(?im)` + strings.Join(parts, "|"))
}()

var (
	colonEnd     [256]bool
	carrierPairs pairSet
)

const (
	clsControl = 1 << iota
	clsToken
	clsTrigger // %, =, @, :, /
	clsNonASCII
)

var byteClass = func() (t [256]uint8) {
	colonEnd['y'] = true // ["']key["']\s*:
	for _, h := range carrierHeaders {
		colonEnd[asciiLower(h[len(h)-1])] = true
	}
	for _, tok := range carrierTokens {
		carrierPairs.add(tok.prefix[0], tok.prefix[1])
	}
	for i := range 256 {
		b := byte(i)
		var c uint8
		if (b < 0x20 && b != '\t' && b != '\n') || b == 0x7f || b == 0xc2 {
			c |= clsControl
		}
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-' {
			c |= clsToken
		}
		if b == '%' || b == '=' || b == '@' || b == ':' || b == '/' {
			c |= clsTrigger
		}
		if b >= 0x80 {
			c |= clsNonASCII
		}
		t[i] = c
	}
	return t
}()

func hasPrefixFold[S ~string | ~[]byte](s S, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		if asciiLower(s[i]) != prefix[i] {
			return false
		}
	}
	return true
}

func colonMayCarrier[S ~string | ~[]byte](s S, i int) bool {
	k := i - 1
	for k >= 0 && (s[k] == ' ' || s[k] == '\t' || s[k] == '\n' || s[k] == '"' || s[k] == '\'') {
		k--
	}
	return k >= 0 && colonEnd[asciiLower(s[k])]
}

// scan performs a single zero-allocation pass over s to determine whether any
// control sequence, percent-escape, carrier pattern, or registered literal
// could possibly match. A false result guarantees Redact(s) == s.
func scan[S ~string | ~[]byte](s S, st *regState) (hasControl, hasPercent, mayCarrier, mayReg bool) {
	checkReg := st != nil && len(s) >= st.minLen
	if checkReg && (st.hasShort || st.hasNonASCII) {
		mayReg = true
		checkReg = false
	}
	slashRun := -1
	var prev byte
	n := len(s)
	for i := 0; i < n; i++ {
		b := s[i]
		cls := byteClass[b]
		if cls&clsControl != 0 {
			hasControl = true
		}
		if slashRun >= 0 {
			if cls&clsToken != 0 {
				slashRun++
				if slashRun >= 22 {
					mayCarrier = true
				}
			} else {
				slashRun = -1
			}
		}
		if cls&clsTrigger != 0 {
			switch b {
			case '%':
				hasPercent = true
			case '=', '@':
				mayCarrier = true
			case ':':
				if !mayCarrier && colonMayCarrier(s, i) {
					mayCarrier = true
				}
			case '/':
				slashRun = 0
			}
		}
		c := asciiLower(b)
		if i > 0 {
			if !mayCarrier && carrierPairs.has(prev, c) {
				for _, tok := range carrierTokens {
					if hasPrefixFold(s[i-1:], tok.prefix) {
						mayCarrier = true
						break
					}
				}
			}
			if checkReg {
				if cls&clsNonASCII != 0 {
					mayReg = true
					checkReg = false
				} else if st.pairs.has(prev, c) {
					mayReg = true
					checkReg = false
				}
			}
		} else if checkReg && cls&clsNonASCII != 0 {
			mayReg = true
			checkReg = false
		}
		prev = c
	}
	return
}

func (r Redactor) loadState() *regState {
	if r.Registry == nil {
		return nil
	}
	return r.Registry.state.Load()
}

func (r Redactor) Redact(s string) string {
	if s == "" {
		return s
	}
	st := r.loadState()
	hasControl, hasPercent, mayCarrier, mayReg := scan(s, st)
	if !hasControl && !hasPercent && !mayCarrier && !mayReg {
		return s
	}
	clean := s
	if hasControl {
		clean = controls.ReplaceAllString(clean, "")
		_, hasPercent, mayCarrier, mayReg = scan(clean, st)
	}
	if mayReg && st != nil && st.pattern != nil {
		clean = st.pattern.ReplaceAllString(clean, mask)
	}
	if mayCarrier {
		clean = carriers.ReplaceAllString(clean, mask)
	}
	if !hasPercent {
		return clean
	}
	// A wrapped URL may encode the carrier as well as its value. Suppress
	// the whole string if decoding reveals an additional secret.
	decoded := clean
	for range 3 {
		next, err := url.PathUnescape(decoded)
		if err != nil || next == decoded {
			break
		}
		if r.plain(next, st) != next {
			return mask
		}
		decoded = next
	}
	return clean
}

// RedactJSON redacts every JSON string value in data while preserving framing,
// key names and integer precision. Unescaped clean strings pass through without
// decoding; strings containing escapes are unquoted before redaction so JSON
// escaping cannot hide a credential.
func (r Redactor) RedactJSON(data []byte) ([]byte, error) {
	st := r.loadState()
	var out []byte
	copied := 0
	for i := 0; i < len(data); {
		rel := bytes.IndexByte(data[i:], '"')
		if rel < 0 {
			break
		}
		start := i + rel
		hasEscape := false
		end := start + 1
		for end < len(data) {
			b := data[end]
			if b == '\\' {
				hasEscape = true
				end += 2
				continue
			}
			if b == '"' {
				break
			}
			end++
		}
		if end >= len(data) {
			break
		}
		i = end + 1
		// Skip object keys: the first non-whitespace byte after a key is ':'.
		j := i
		for j < len(data) && (data[j] == ' ' || data[j] == '\t' || data[j] == '\r' || data[j] == '\n') {
			j++
		}
		if j < len(data) && data[j] == ':' {
			continue
		}
		if !hasEscape {
			hasControl, hasPercent, mayCarrier, mayReg := scan(data[start+1:end], st)
			if !hasControl && !hasPercent && !mayCarrier && !mayReg {
				continue
			}
		}
		var decoded string
		if e := json.Unmarshal(data[start:end+1], &decoded); e != nil {
			return nil, e
		}
		redacted := r.Redact(decoded)
		if redacted == decoded {
			continue
		}
		encoded, e := json.Marshal(redacted)
		if e != nil {
			return nil, e
		}
		if out == nil {
			out = make([]byte, 0, len(data))
		}
		out = append(out, data[copied:start]...)
		out = append(out, encoded...)
		copied = end + 1
	}
	if out == nil {
		return data, nil
	}
	out = append(out, data[copied:]...)
	return out, nil
}

func (r Redactor) plain(s string, st *regState) string {
	hasControl, _, mayCarrier, mayReg := scan(s, st)
	if hasControl {
		s = controls.ReplaceAllString(s, "")
		_, _, mayCarrier, mayReg = scan(s, st)
	}
	if mayReg && st != nil && st.pattern != nil {
		s = st.pattern.ReplaceAllString(s, mask)
	}
	if mayCarrier {
		s = carriers.ReplaceAllString(s, mask)
	}
	return s
}

func Verify(b []byte, registry ...*Registry) error {
	r := Redactor{}
	if len(registry) > 0 {
		r.Registry = registry[0]
	}
	s := string(b)
	if r.Redact(s) != s {
		return errors.New("sensitive diagnostic content")
	}
	return nil
}

func (r Redactor) Verify(b []byte) error { return Verify(b, r.Registry) }

type writer struct {
	r Redactor
	w io.Writer
}

func (r Redactor) Writer(w io.Writer) io.Writer { return writer{r, w} }
func (w writer) Write(b []byte) (int, error) {
	_, e := io.WriteString(w.w, w.r.Redact(string(b)))
	if e != nil {
		return 0, e
	}
	return len(b), nil
}

type Handler struct {
	Next     slog.Handler
	Redactor Redactor
}

func allowedKey(k string) bool {
	switch k {
	case "method", "path", "status", "bytes", "duration", "endpoint", "id", "tier", "label", "region", "code", "error", "reason", "bucket", "from", "to", "stage", "class", "revision", "event", "message":
		return true
	}
	return false
}

func (h Handler) Enabled(ctx context.Context, l slog.Level) bool { return h.Next.Enabled(ctx, l) }
func (h Handler) attr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		return slog.GroupAttrs(h.Redactor.Redact(a.Key), h.attrs(v.Group())...)
	}
	key := a.Key
	if !allowedKey(key) {
		key = h.Redactor.Redact(key)
		if !allowedKey(strings.ToLower(key)) {
			return slog.Attr{}
		}
	}
	if key == "path" || strings.EqualFold(key, "path") {
		s, _, _ := strings.Cut(v.String(), "?")
		v = slog.StringValue(s[:min(len(s), 120)])
	}
	switch v.Kind() {
	case slog.KindString:
		v = slog.StringValue(h.Redactor.Redact(v.String()))
	case slog.KindAny:
		v = slog.StringValue(h.Redactor.Redact(fmt.Sprint(v.Any())))
	}
	return slog.Attr{Key: key, Value: v}
}

func (h Handler) attrs(a []slog.Attr) []slog.Attr {
	out := make([]slog.Attr, len(a))
	for i, x := range a {
		out[i] = h.attr(x)
	}
	return out
}

func (h Handler) WithAttrs(a []slog.Attr) slog.Handler {
	h.Next = h.Next.WithAttrs(h.attrs(a))
	return h
}

func (h Handler) WithGroup(s string) slog.Handler {
	h.Next = h.Next.WithGroup(h.Redactor.Redact(s))
	return h
}

func (h Handler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, h.Redactor.Redact(r.Message), 0)
	r.Attrs(func(a slog.Attr) bool { out.AddAttrs(h.attr(a)); return true })
	return h.Next.Handle(ctx, out)
}
