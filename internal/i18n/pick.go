package i18n

import (
	"sort"
	"strings"
)

// Pick chooses the best message for a reader in locale l from a map keyed by
// any locale spelling (remote update messages and notices).
//
// For each locale in the reader's chain it takes the first key, in sorted
// order with the exact canonical spelling winning a tie, whose Parse equals
// that locale and whose trimmed value is non-empty:
//
//	zh_CN  → zh_CN, zh_TW, en_US
//	zh_TW  → zh_TW, zh_CN, en_US
//	others → self, en_US (an unknown locale reads as en_US)
//
// When the chain yields nothing it tries zh_CN, then the first non-empty value
// in sorted-key order. The result is trimmed; terminal sanitization is the
// caller's job. An empty map yields "".
func Pick(messages map[string]string, l Locale) string {
	if len(messages) == 0 {
		return ""
	}
	keys := make([]string, 0, len(messages))
	for k := range messages {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	find := func(target Locale) string {
		best := ""
		for _, k := range keys {
			v := strings.TrimSpace(messages[k])
			if v == "" {
				continue
			}
			if p, ok := Parse(k); !ok || p != target {
				continue
			}
			if k == string(target) {
				return v
			}
			if best == "" {
				best = v
			}
		}
		return best
	}

	var chain []Locale
	switch l {
	case ZhCN:
		chain = []Locale{ZhCN, ZhTW}
	case ZhTW:
		chain = []Locale{ZhTW, ZhCN}
	default:
		chain = []Locale{For(l).Locale}
	}
	chain = append(chain, EnUS, ZhCN)
	for _, c := range chain {
		if v := find(c); v != "" {
			return v
		}
	}
	for _, k := range keys {
		if v := strings.TrimSpace(messages[k]); v != "" {
			return v
		}
	}
	return ""
}
