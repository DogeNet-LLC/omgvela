package i18n_test

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

// field is one string in a catalog, addressed by its dotted path. Array
// elements are addressed as Path[i] and map values as Path[key]. max is the
// display budget from the struct field's max tag, or 0.
type field struct {
	path  string
	value string
	max   int
}

func fields(c *i18n.Catalog) []field {
	var out []field
	var walk func(v reflect.Value, path string, max int)
	walk = func(v reflect.Value, path string, max int) {
		switch v.Kind() {
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				f := v.Type().Field(i)
				name := f.Name
				if path != "" {
					name = path + "." + name
				}
				max, _ := strconv.Atoi(f.Tag.Get("max"))
				walk(v.Field(i), name, max)
			}
		case reflect.Array:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i), fmt.Sprintf("%s[%d]", path, i), max)
			}
		case reflect.Map:
			keys := v.MapKeys()
			sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
			for _, k := range keys {
				walk(v.MapIndex(k), fmt.Sprintf("%s[%s]", path, k.String()), max)
			}
		case reflect.String:
			out = append(out, field{path, v.String(), max})
		default:
			panic("unexpected kind in catalog: " + path)
		}
	}
	walk(reflect.ValueOf(*c), "", 0)
	return out
}

func fieldMap(c *i18n.Catalog) map[string]string {
	m := map[string]string{}
	for _, f := range fields(c) {
		m[f.path] = f.value
	}
	return m
}

// leaf is the struct field name without the array index or map key.
func leaf(path string) string {
	if i := strings.IndexByte(path, '['); i >= 0 {
		path = path[:i]
	}
	return path[strings.LastIndexByte(path, '.')+1:]
}

func TestParse(t *testing.T) {
	cases := map[string]i18n.Locale{
		// must-pass examples
		"en": i18n.EnUS, "EN_us.UTF-8": i18n.EnUS, "zh-Hans": i18n.ZhCN, "zh-Hant": i18n.ZhTW, "zh": i18n.ZhCN,
		"zh_CN.UTF-8": i18n.ZhCN, "zh-TW": i18n.ZhTW, "zh_HK.Big5-HKSCS": i18n.ZhTW, "ja": i18n.JaJP,
		"ja_JP.eucJP": i18n.JaJP, "ko": i18n.KoKR, "ru_RU.KOI8-R@euro": i18n.RuRU, "C.UTF-8": i18n.EnUS,
		// canonical codes
		"en_US": i18n.EnUS, "zh_CN": i18n.ZhCN, "zh_TW": i18n.ZhTW, "ja_JP": i18n.JaJP, "ko_KR": i18n.KoKR, "ru_RU": i18n.RuRU,
		// every row of the normalization table
		"en-GB": i18n.EnUS, "en_AU.UTF-8": i18n.EnUS, "C": i18n.EnUS, "POSIX": i18n.EnUS, " en ": i18n.EnUS,
		"zh-Hans-CN": i18n.ZhCN, "zh-CN": i18n.ZhCN, "zh_SG": i18n.ZhCN, "zh-MY": i18n.ZhCN, "zh-CHS": i18n.ZhCN, "ZH": i18n.ZhCN,
		"zh-Hant-TW": i18n.ZhTW, "zh-HK": i18n.ZhTW, "zh_MO": i18n.ZhTW, "zh-CHT": i18n.ZhTW,
		"zh-Hans-HK": i18n.ZhCN, "zh-Hant-CN": i18n.ZhTW, // script beats region
		"ja-JP": i18n.JaJP, "jp": i18n.JaJP, "ko-KR": i18n.KoKR, "kr": i18n.KoKR, "ko_KR.EUC-KR": i18n.KoKR,
		"ru": i18n.RuRU, "ru-UA": i18n.RuRU, "ru_RU@euro": i18n.RuRU,
		// remaining forms that must keep passing under the structural checks
		"en-US": i18n.EnUS, "c": i18n.EnUS, "posix": i18n.EnUS, "en-419": i18n.EnUS, "en-Latn-US": i18n.EnUS,
		"zh-SG": i18n.ZhCN, "zh-MO": i18n.ZhTW, "ru-RU": i18n.RuRU, "ja-Jpan-JP": i18n.JaJP,
	}
	for in, want := range cases {
		if got, ok := i18n.Parse(in); !ok || got != want {
			t.Errorf("Parse(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{
		"", "auto", "AUTO", "fr-FR", "fr_FR", "xx", "zh-US", "zh-Latn", "de", "c-xx", "jp-JP", "-", ".UTF-8", "  ",
		// malformed structure
		"en--US", "ja-", "-en", "en_", "zh-1234-TW", "zh-CN-junk", "zh-Latn-CN", "en-US-junk", "en-US-foo-bar",
		"zh-Hans-CN-x", "en-1234", "en-U1", "en-12", "engl", "e1", "ru-RU-RU", "kr-KR", "posix-US", "zh-Hans-1",
		"en US", "ja	JP",
	} {
		if got, ok := i18n.Parse(in); ok || got != "" {
			t.Errorf("Parse(%q) = %q, %v; want failure", in, got, ok)
		}
	}
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestResolve(t *testing.T) {
	cases := []struct {
		name    string
		setting string
		env     map[string]string
		os      string
		want    i18n.Locale
	}{
		{"OMGVELA_LANG wins", "zh-Hans", map[string]string{"OMGVELA_LANG": "ja", "LANG": "ko_KR.UTF-8"}, "ru-RU", i18n.JaJP},
		{"invalid OMGVELA_LANG skipped", "ru", map[string]string{"OMGVELA_LANG": "xx"}, "", i18n.RuRU},
		{"malformed OMGVELA_LANG skipped", "ko", map[string]string{"OMGVELA_LANG": "en--US"}, "", i18n.KoKR},
		{"auto OMGVELA_LANG skipped", "zh-Hant", map[string]string{"OMGVELA_LANG": "auto"}, "", i18n.ZhTW},
		{"setting beats LANG", "ko", map[string]string{"LANG": "ja_JP.UTF-8"}, "", i18n.KoKR},
		{"setting beats OS", "ru", map[string]string{}, "ja-JP", i18n.RuRU},
		{"auto setting defers", "auto", map[string]string{"LANG": "zh_TW.UTF-8"}, "", i18n.ZhTW},
		{"invalid setting defers", "fr_FR", map[string]string{"LANG": "ru_RU.UTF-8"}, "", i18n.RuRU},
		{"LC_ALL=C beats LANG", "", map[string]string{"LC_ALL": "C", "LANG": "zh_CN.UTF-8"}, "", i18n.EnUS},
		{"LC_MESSAGES beats LANG", "", map[string]string{"LC_MESSAGES": "ja_JP.UTF-8", "LANG": "zh_CN.UTF-8"}, "", i18n.JaJP},
		{"LC_ALL beats LC_MESSAGES", "", map[string]string{"LC_ALL": "ko_KR.UTF-8", "LC_MESSAGES": "ja_JP.UTF-8"}, "", i18n.KoKR},
		{"unparseable LC_ALL does not fall through", "", map[string]string{"LC_ALL": "fr_FR.UTF-8", "LANG": "zh_CN.UTF-8"}, "zh-CN", i18n.EnUS},
		{"env beats OS", "", map[string]string{"LANG": "zh_HK.Big5-HKSCS"}, "ko-KR", i18n.ZhTW},
		{"unparseable LANG does not reach OS", "", map[string]string{"LANG": "de_DE.UTF-8"}, "ja-JP", i18n.EnUS},
		{"all empty, no OS locale", "", map[string]string{}, "", i18n.EnUS},
		{"all empty, supported OS locale", "", map[string]string{}, "zh-TW", i18n.ZhTW},
		{"all empty, OS locale with script", "auto", map[string]string{}, "zh-Hans-CN", i18n.ZhCN},
		{"all empty, unsupported OS locale", "", map[string]string{}, "fr-FR", i18n.EnUS},
		{"all empty, malformed OS locale", "", map[string]string{}, "ja-", i18n.EnUS},
	}
	for _, c := range cases {
		i18n.SetOSLocale(t, func() string { return c.os })
		if got := i18n.Resolve(c.setting, env(c.env)); got != c.want {
			t.Errorf("%s: Resolve(%q) = %q, want %q", c.name, c.setting, got, c.want)
		}
	}
	i18n.SetOSLocale(t, func() string { return "" })
	if got := i18n.Detect(env(map[string]string{"LC_ALL": "C", "LANG": "zh_CN.UTF-8"})); got != i18n.EnUS {
		t.Errorf("Detect LC_ALL=C = %q", got)
	}
	if got := i18n.Detect(env(map[string]string{"LANG": "ru_RU.UTF-8"})); got != i18n.RuRU {
		t.Errorf("Detect LANG = %q", got)
	}
	i18n.SetOSLocale(t, func() string { return "ko-KR" })
	if got := i18n.Detect(env(nil)); got != i18n.KoKR {
		t.Errorf("Detect OS ko-KR = %q", got)
	}
}

func TestCanonical(t *testing.T) {
	for in, want := range map[string]string{
		"": "auto", "auto": "auto", "AUTO": "auto", "Auto": "auto",
		"en": "en_US", "EN": "en_US", "En": "en_US",
		"zh-hans": "zh_CN", "zh-Hans": "zh_CN", "ZH-HANS": "zh_CN",
		"zh-cn": "zh_CN", "zh-CN": "zh_CN", "ZH-CN": "zh_CN",
	} {
		if got := i18n.Canonical(in); !i18n.Valid(in) || got != want {
			t.Errorf("Valid/Canonical(%q) = %v %q, want true %q", in, i18n.Valid(in), got, want)
		}
	}
	for _, l := range i18n.Locales {
		if !i18n.Valid(string(l)) || i18n.Canonical(string(l)) != string(l) {
			t.Errorf("canonical code %q not stable", l)
		}
	}
	for _, s := range []string{"xx", "fr_FR", "fr-FR", "zh-US", "automatic"} {
		if i18n.Valid(s) || i18n.Canonical(s) != s {
			t.Errorf("Valid/Canonical(%q) = %v %q, want false and unchanged", s, i18n.Valid(s), i18n.Canonical(s))
		}
	}
}

func TestPick(t *testing.T) {
	aliases := map[string]string{
		"en": "EN", "zh-Hans": "HANS", "zh-Hant": "HANT", "zh": "ZH", "ja": "JA",
	}
	canonical := map[string]string{
		"en_US": "en_US", "zh_CN": "zh_CN", "zh_TW": "zh_TW", "ja_JP": "ja_JP", "ko_KR": "ko_KR", "ru_RU": "ru_RU",
	}
	type tc struct {
		name string
		m    map[string]string
		want map[i18n.Locale]string
	}
	cases := []tc{
		{"aliases", aliases, map[i18n.Locale]string{
			// "zh" sorts before "zh-Hans", both parse to zh_CN, neither is the exact spelling.
			i18n.EnUS: "EN", i18n.ZhCN: "ZH", i18n.ZhTW: "HANT", i18n.JaJP: "JA", i18n.KoKR: "EN", i18n.RuRU: "EN",
		}},
		{"canonical", canonical, map[i18n.Locale]string{
			i18n.EnUS: "en_US", i18n.ZhCN: "zh_CN", i18n.ZhTW: "zh_TW", i18n.JaJP: "ja_JP", i18n.KoKR: "ko_KR", i18n.RuRU: "ru_RU",
		}},
		{"exact canonical key beats alias", map[string]string{"zh": "alias", "zh-CN": "alias2", "zh_CN": "exact", "en": "e"}, map[i18n.Locale]string{
			i18n.ZhCN: "exact", i18n.ZhTW: "exact", i18n.EnUS: "e",
		}},
		{"zh chains", map[string]string{"zh-Hant": "繁", "en": "en"}, map[i18n.Locale]string{
			i18n.ZhCN: "繁", i18n.ZhTW: "繁", i18n.JaJP: "en", i18n.EnUS: "en",
		}},
		{"zh_TW falls back to zh_CN before en", map[string]string{"zh-Hans": "简", "en": "en"}, map[i18n.Locale]string{
			i18n.ZhTW: "简", i18n.ZhCN: "简", i18n.KoKR: "en",
		}},
		{"blank values skipped", map[string]string{"en": "  ", "en_US": "\t", "zh": " 中文 ", "ja": ""}, map[i18n.Locale]string{
			i18n.EnUS: "中文", i18n.JaJP: "中文", i18n.ZhTW: "中文",
		}},
		{"zh_CN before other locales when chain is empty", map[string]string{"ko": "ko", "zh-CN": "cn", "ja": "ja"}, map[i18n.Locale]string{
			i18n.EnUS: "cn", i18n.RuRU: "cn", i18n.KoKR: "ko", i18n.JaJP: "ja",
		}},
		{"first non-empty sorted key", map[string]string{"ru": "ru", "fr": "fr", "ko": "  "}, map[i18n.Locale]string{
			i18n.EnUS: "fr", i18n.RuRU: "ru", i18n.ZhCN: "fr",
		}},
		{"unknown keys only", map[string]string{"zz": "z", "aa": " "}, map[i18n.Locale]string{
			i18n.EnUS: "z", i18n.JaJP: "z",
		}},
		{"empty map", map[string]string{}, map[i18n.Locale]string{i18n.EnUS: "", i18n.ZhCN: ""}},
		{"nil map", nil, map[i18n.Locale]string{i18n.RuRU: ""}},
		{"all blank", map[string]string{"en": " ", "zh": ""}, map[i18n.Locale]string{i18n.ZhCN: ""}},
	}
	for _, c := range cases {
		for l, want := range c.want {
			if got := i18n.Pick(c.m, l); got != want {
				t.Errorf("%s: Pick(%v, %s) = %q, want %q", c.name, c.m, l, got, want)
			}
		}
	}
	// Unknown reader locales behave like en_US.
	if got := i18n.Pick(map[string]string{"en": "en", "zh": "zh"}, "xx"); got != "en" {
		t.Errorf("unknown reader = %q", got)
	}
}

func TestFor(t *testing.T) {
	for _, l := range i18n.Locales {
		c := i18n.For(l)
		if c == nil || c.Locale != l {
			t.Fatalf("For(%s) = %v", l, c)
		}
	}
	if c := i18n.For("xx"); c == nil || c.Locale != i18n.EnUS {
		t.Fatal("For(unknown) is not en_US")
	}
	if i18n.For(i18n.ZhCN) == i18n.For(i18n.EnUS) {
		t.Fatal("zh_CN shares the en_US catalog")
	}
}

func TestEndonyms(t *testing.T) {
	want := []string{"English", "简体中文", "繁體中文", "日本語", "한국어", "Русский"}
	for i, l := range i18n.Locales {
		if got := l.Endonym(); got != want[i] {
			t.Errorf("%s.Endonym() = %q, want %q", l, got, want[i])
		}
	}
	if got := i18n.Locale("xx").Endonym(); got != "xx" {
		t.Errorf("unknown endonym = %q", got)
	}
}

func TestCatalogComplete(t *testing.T) {
	en := fieldMap(i18n.For(i18n.EnUS))
	for _, l := range i18n.Locales {
		c := i18n.For(l)
		fs := fields(c)
		if len(fs) != len(en) {
			t.Errorf("%s: %d strings, en_US has %d", l, len(fs), len(en))
		}
		for _, f := range fs {
			if _, ok := en[f.path]; !ok {
				t.Errorf("%s %s does not exist in en_US", l, f.path)
			}
			if strings.TrimSpace(f.value) == "" {
				t.Errorf("%s %s is empty", l, f.path)
				continue
			}
			if f.value != strings.TrimSpace(f.value) {
				t.Errorf("%s %s has leading or trailing space: %q", l, f.path, f.value)
			}
			multiline := strings.Contains(en[f.path], "\n")
			for _, r := range f.value {
				if r == '\n' && multiline {
					continue
				}
				if unicode.IsControl(r) || r == '\u00a0' || r == '\u200b' || r == '\ufeff' {
					t.Errorf("%s %s contains control or invisible character %U", l, f.path, r)
				}
			}
			for _, line := range strings.Split(f.value, "\n") {
				if line == "" || line != strings.TrimSpace(line) {
					t.Errorf("%s %s has a blank or padded line: %q", l, f.path, f.value)
				}
			}
			if strings.Contains(f.value, "!") && !strings.Contains(en[f.path], "!") {
				t.Errorf("%s %s: no exclamation marks: %q", l, f.path, f.value)
			}
		}
	}
}

var (
	verbRe        = regexp.MustCompile(`%\[(\d+)\]([a-zA-Z])`)
	placeholderRe = regexp.MustCompile(`\{[a-z_]+\}`)
)

// isFormat reports whether a field name marks an fmt format (Common.Off is a label).
func isFormat(name string) bool { return strings.HasSuffix(name, "F") && name != "Off" }

func verbs(s string) []string {
	var out []string
	for _, m := range verbRe.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1]+m[2])
	}
	sort.Strings(out)
	return out
}

// sampleArgs builds arguments matching an indexed format string.
func sampleArgs(s string) []any {
	var args []any
	for _, m := range verbRe.FindAllStringSubmatch(s, -1) {
		var n int
		fmt.Sscan(m[1], &n)
		for len(args) < n {
			args = append(args, nil)
		}
		if m[2] == "d" {
			args[n-1] = 7
		} else {
			args[n-1] = "x"
		}
	}
	return args
}

func placeholders(s string) []string {
	out := placeholderRe.FindAllString(s, -1)
	sort.Strings(out)
	return out
}

func TestFormatParity(t *testing.T) {
	en := fieldMap(i18n.For(i18n.EnUS))
	for _, l := range i18n.Locales {
		for _, f := range fields(i18n.For(l)) {
			name := leaf(f.path)
			if !isFormat(name) {
				if strings.Contains(f.value, "%") {
					t.Errorf("%s %s is not a format but contains %%: %q", l, f.path, f.value)
				}
			} else {
				got, want := verbs(f.value), verbs(en[f.path])
				if len(want) == 0 {
					t.Errorf("en_US %s ends in F but has no indexed verb", f.path)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s %s verbs %v, en_US has %v", l, f.path, got, want)
				}
				if n := strings.Count(f.value, "%"); n != len(got) {
					t.Errorf("%s %s has %d %% but %d indexed verbs: %q", l, f.path, n, len(got), f.value)
				}
				if out := fmt.Sprintf(f.value, sampleArgs(f.value)...); strings.Contains(out, "%!") {
					t.Errorf("%s %s formats badly: %q", l, f.path, out)
				}
			}
			if strings.HasPrefix(f.path, "Doctor.Msg[") || strings.HasPrefix(f.path, "Enum.Event[") {
				if got, want := placeholders(f.value), placeholders(en[f.path]); !reflect.DeepEqual(got, want) {
					t.Errorf("%s %s placeholders %v, en_US has %v", l, f.path, got, want)
				}
			} else if p := placeholders(f.value); len(p) > 0 && !strings.Contains(en[f.path], p[0]) {
				t.Errorf("%s %s has a stray placeholder %v", l, f.path, p)
			}
		}
	}
}

// TestLiterals keeps commands, file names and environment names verbatim.
func TestLiterals(t *testing.T) {
	literals := []string{
		"omgvela help", "npx omgvela@latest", "omgvela config set", "omgvela key set", "omgvela status",
		"omgvela upgrade", "settings.json", "NO_PROXY", "127.0.0.1", "0.0.0.0", "<command>", "--stdin",
		"upstream.proxy", "OhMyGPT", "65535", "1024", "0700", "0600", "https://host[:port]", "socks5h://",
	}
	en := fieldMap(i18n.For(i18n.EnUS))
	for path, v := range en {
		for _, lit := range literals {
			n := strings.Count(v, lit)
			if n == 0 {
				continue
			}
			for _, l := range i18n.Locales[1:] {
				if got := strings.Count(fieldMap(i18n.For(l))[path], lit); got < n {
					t.Errorf("%s %s lost literal %q", l, path, lit)
				}
			}
		}
	}
}

// TestLookups checks that every lookup reads its own vocabulary and passes
// unknown codes through unchanged.
func TestLookups(t *testing.T) {
	for _, l := range i18n.Locales {
		c := i18n.For(l)
		for name, v := range map[string]struct {
			labels map[string]string
			lookup func(string) string
		}{
			"Breaker":       {c.Enum.Breaker, c.Breaker},
			"Verification":  {c.Enum.Verification, c.Verification},
			"Phase":         {c.Enum.Phase, c.Phase},
			"SwitchReason":  {c.Enum.SwitchReason, c.SwitchReason},
			"RouteReason":   {c.Enum.RouteReason, c.RouteReason},
			"EventKind":     {c.Enum.EventKind, c.EventKind},
			"Bucket":        {c.Enum.Bucket, c.Bucket},
			"Manager":       {c.Enum.Manager, c.Manager},
			"RequestError":  {c.Enum.RequestError, c.RequestError},
			"DoctorGroup":   {c.Doctor.Group, c.DoctorGroup},
			"DoctorStatus":  {c.Doctor.Status, c.DoctorStatus},
			"DoctorTitle":   {c.Doctor.Title, c.DoctorTitle},
			"DoctorMessage": {c.Doctor.Msg, func(code string) string { return c.DoctorMessage(code, nil) }},
			"Event":         {c.Enum.Event, func(code string) string { return c.Event(code, nil) }},
		} {
			for code, want := range v.labels {
				if got := v.lookup(code); got != want || got == "" {
					t.Errorf("%s %s(%q) = %q, want %q", l, name, code, got, want)
				}
			}
			for _, unknown := range []string{"bogus", "CLOSED", "x y"} {
				if got := v.lookup(unknown); got != unknown {
					t.Errorf("%s %s(%q) = %q, want input", l, name, unknown, got)
				}
			}
		}
		for status, want := range map[int]string{409: c.Err.Refused, 429: c.Err.Cooldown, 422: c.Err.Blocked, 500: c.Err.Control, 404: c.Err.Control, 0: c.Err.Control} {
			if got := c.HTTPError(status); got != want {
				t.Errorf("%s HTTPError(%d) = %q", l, status, got)
			}
		}
	}
}

func TestDoctorMessage(t *testing.T) {
	en := i18n.For(i18n.EnUS)
	cases := []struct {
		code   string
		params map[string]string
		want   string
	}{
		{"running", map[string]string{"mode": "launchd", "pid": "4242"}, "Service running · launchd · pid 4242"},
		{"partial", map[string]string{"ok": "1", "total": "3", "stage": "tls", "class": "timeout"}, "Only 1/3 OhMyGPT servers reachable (tls: timeout)"},
		{"port_free", map[string]string{"port": "{port}"}, "Port {port} is available"}, // no re-expansion
		{"port_in_use", map[string]string{"port": "{next}", "next": "9"}, "Port {next} is used by another program"},
		{"listening", nil, "Listening on 127.0.0.1:{port}"}, // missing params stay visible
		{"storage_ok", map[string]string{"port": "1"}, "Owner-only permissions"},
		{"config_fresh", map[string]string{"revision": "128", "age": "12"}, "Config r128 · updated 12s ago"},
	}
	for _, c := range cases {
		if got := en.DoctorMessage(c.code, c.params); got != c.want {
			t.Errorf("DoctorMessage(%q) = %q, want %q", c.code, got, c.want)
		}
	}
}

// longest returns the widest of the given strings.
func longest(ss ...string) string {
	best := ""
	for _, s := range ss {
		if ansi.StringWidth(s) > ansi.StringWidth(best) {
			best = s
		}
	}
	return best
}

// budgetArgs are realistic worst-case arguments for every format that has a
// display budget.
func budgetArgs(c *i18n.Catalog) map[string][]any {
	e := c.Endpoints
	return map[string][]any{
		"Common.AgoF":            {"12m 30s"},
		"Common.TooSmallF":       {60, 16},
		"Chrome.AlertMoreF":      {99},
		"Overview.KPIFailedF":    {99999},
		"Overview.PrivateCountF": {999},
		"Activity.CountF":        {999, 999},
		"Activity.HeadF":         {"12345 ms"},
		"Endpoints.ProbingF":     {longest(append(slices.Collect(maps.Values(c.Enum.Phase)), slices.Collect(maps.Values(c.Enum.Breaker))...)...), 12, 12},
		"Endpoints.SortF":        {longest(e.SortDefault, e.ColEndpoint, e.ColRTT, e.ColStall, e.ColFail, e.ColState, e.ColPrimary, e.ColRegion, e.ColWeight, e.ColProbed, c.Overview.ColEstimate)},
		"Settings.LangLockedF":   {"OMGVELA_LANG"},
		"Settings.KeyAcceptedF":  {999},
		"Settings.ExtraCountF":   {32},
		"Service.DrainStatsF":    {999, 99, "9m 59s"},
		"Diag.LastRunF":          {"12m 30s"},
		"Diag.MoreF":             {99},
		"Onboard.StepF":          {4, 4},
	}
}

// TestBudgets checks every string with a max tag against its display budget
// in every locale.
func TestBudgets(t *testing.T) {
	for _, l := range i18n.Locales {
		c := i18n.For(l)
		args := budgetArgs(c)
		used := 0
		for _, f := range fields(c) {
			if f.max == 0 {
				continue
			}
			s := f.value
			if isFormat(leaf(f.path)) {
				a, ok := args[f.path]
				if !ok {
					t.Fatalf("%s has a budget but no sample arguments", f.path)
				}
				used++
				s = fmt.Sprintf(s, a...)
			}
			if w := ansi.StringWidth(s); w > f.max {
				t.Errorf("%s %s is %d cells, budget %d: %q", l, f.path, w, f.max, s)
			}
		}
		if used != len(args) {
			t.Fatalf("%d sample arguments for %d budgeted formats", len(args), used)
		}
	}
}

// TestDistinctLabels guards against copy-paste mistakes in groups of labels
// that are shown side by side.
func TestDistinctLabels(t *testing.T) {
	for _, l := range i18n.Locales {
		c := i18n.For(l)
		groups := map[string][]string{
			"Activity.Col":   {c.Activity.ColStatus, c.Activity.ColMethod, c.Activity.ColPath, c.Activity.ColEndpoint, c.Activity.ColTime, c.Activity.ColSize, c.Activity.ColHead},
			"Endpoints.Col":  {c.Endpoints.ColEndpoint, c.Endpoints.ColRTT, c.Endpoints.ColStall, c.Endpoints.ColFail, c.Endpoints.ColState, c.Endpoints.ColPrimary, c.Endpoints.ColRegion, c.Endpoints.ColWeight, c.Endpoints.ColProbed, c.Endpoints.ColTrend},
			"Overview.Col":   {c.Overview.ColSize, c.Overview.ColPrimary, c.Overview.ColEstimate, c.Overview.ColSince, c.Overview.ColReason},
			"Overview.KPI":   {c.Overview.KPIActive, c.Overview.KPIRequests, c.Overview.KPIBestRTT, c.Overview.KPITopUpload},
			"Settings.rows":  {c.Settings.Language, c.Settings.Port, c.Settings.LAN, c.Settings.APIKey, c.Settings.Extra, c.Settings.Proxy, c.Settings.LogLevel},
			"Service.action": {c.Service.Install, c.Service.Start, c.Service.Stop, c.Service.Restart, c.Service.Upgrade, c.Service.Uninstall},
			"Chrome.status":  {c.Chrome.Connected, c.Chrome.Waiting, c.Chrome.Disconnected, c.Chrome.Draining},
			"Activity.Row":   {c.Activity.RowConnect, c.Activity.RowUpload, c.Activity.RowGateway, c.Activity.RowTotal},
			"Common.OnOff":   {c.Common.On, c.Common.Off},
		}
		for name, g := range groups {
			seen := map[string]bool{}
			for _, s := range g {
				if seen[s] {
					t.Errorf("%s %s: duplicate %q", l, name, s)
				}
				seen[s] = true
			}
		}
		// Every array or map of labels, such as one vocabulary of wire codes.
		first := map[string]string{}
		for _, f := range fields(c) {
			i := strings.IndexByte(f.path, '[')
			if i < 0 {
				continue
			}
			key := f.path[:i] + "\x00" + f.value
			if prev, dup := first[key]; dup {
				t.Errorf("%s %s duplicates %s: %q", l, f.path, prev, f.value)
			}
			first[key] = f.path
		}
	}
}

// TestTranslated catches a catalog that is (partly) a copy of en_US: only
// code-owned values such as "TLS", "CLI" or "launchd" may stay identical.
func TestTranslated(t *testing.T) {
	en := fieldMap(i18n.For(i18n.EnUS))
	for _, l := range i18n.Locales[1:] {
		var same []string
		for path, v := range fieldMap(i18n.For(l)) {
			if path != "Locale" && v == en[path] {
				same = append(same, path)
			}
		}
		sort.Strings(same)
		if limit := len(en) / 25; len(same) > limit {
			t.Errorf("%s: %d of %d fields identical to en_US (limit %d): %v", l, len(same), len(en), limit, same)
		}
	}
}

// TestPluralSafe enforces "Label: N" forms in en_US: no count verb directly
// followed by a plural noun ("%[1]d warnings"), which would read wrong for 1.
func TestPluralSafe(t *testing.T) {
	plural := regexp.MustCompile(`%\[\d+\]d\s+[a-z]{2,}s\b`)
	for _, f := range fields(i18n.For(i18n.EnUS)) {
		if m := plural.FindString(f.value); m != "" {
			t.Errorf("en_US %s is plural-sensitive (%q): %q", f.path, m, f.value)
		}
	}
}

// TestDoctorCodeParams checks that {mode} and {manager} values are wire codes
// shown by their label, and that unknown codes pass through.
func TestDoctorCodeParams(t *testing.T) {
	for _, l := range []i18n.Locale{i18n.ZhTW, i18n.EnUS} {
		c := i18n.For(l)
		for _, tc := range []struct{ code, name, value, label string }{
			{"running", "mode", "service", c.Chrome.ModeService},
			{"running", "mode", "foreground", c.Chrome.ModeForeground},
			{"running", "mode", "systemd-user", "systemd-user"},
			{"service_running", "manager", "systemd-user", c.Manager("systemd-user")},
			{"service_running", "manager", "unknown-manager", "unknown-manager"},
		} {
			params := map[string]string{tc.name: tc.value, "pid": "42"}
			want := strings.ReplaceAll(c.DoctorMessage(tc.code, nil), "{"+tc.name+"}", tc.label)
			want = strings.ReplaceAll(want, "{pid}", "42")
			if got := c.DoctorMessage(tc.code, params); got != want || params[tc.name] != tc.value {
				t.Errorf("%s %s: got %q want %q, params %v", l, tc.code, got, want, params)
			}
		}
	}
}
