// Package i18n holds the six user-interface locales of Vela: locale parsing and
// resolution, the compile-time checked message catalogs, and lookups that turn
// wire codes into localized labels.
//
// The package imports only the Go standard library so that every other
// package, including the stdlib-only core, may depend on it.
package i18n

import (
	"os"
	"strings"
)

// Locale is a canonical locale code such as "en_US".
type Locale string

const (
	EnUS Locale = "en_US"
	ZhCN Locale = "zh_CN"
	ZhTW Locale = "zh_TW"
	JaJP Locale = "ja_JP"
	KoKR Locale = "ko_KR"
	RuRU Locale = "ru_RU"
)

// Auto is the setting value that defers to the environment.
const Auto = "auto"

// all holds every catalog in carousel and wizard order.
var all = [...]*Catalog{&enUS, &zhCN, &zhTW, &jaJP, &koKR, &ruRU}

// Locales is the carousel and wizard order.
var Locales = func() (ls [len(all)]Locale) {
	for i, c := range all {
		ls[i] = c.Locale
	}
	return ls
}()

// Endonym is the locale's own name for itself, identical whichever catalog is
// shown. Unknown locales return the code unchanged.
func (l Locale) Endonym() string {
	if c := find(l); c != nil {
		return c.Endonym
	}
	return string(l)
}

// Parse maps any accepted spelling (BCP 47 tags, POSIX locale names with
// encoding and modifier, legacy codes) to a canonical Locale. "" and "auto"
// return ("", false), as does anything unsupported or malformed.
//
// After the encoding (".UTF-8") and modifier ("@euro") are cut, the tag must
// have the shape lang[-script][-region]: no empty subtags, a 1–3 letter
// language, an optional 4-letter script and an optional region (2 letters or
// 3 digits), and nothing after the region. "c" and "posix" must stand alone.
func Parse(s string) (Locale, bool) {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, ".@"); i >= 0 {
		s = s[:i]
	}
	s = strings.ReplaceAll(strings.ToLower(s), "_", "-")
	parts := strings.Split(s, "-")
	for _, p := range parts {
		if p == "" {
			return "", false
		}
	}
	lang, rest := parts[0], parts[1:]
	switch lang {
	case "c", "posix":
		if len(rest) == 0 {
			return EnUS, true
		}
		return "", false
	case "jp", "kr":
		if len(rest) != 0 {
			return "", false
		}
	}
	if len(lang) > 3 || !letters(lang) {
		return "", false
	}
	if lang == "zh" {
		return parseChinese(rest)
	}
	script, region, ok := split(rest)
	if !ok || script != "" && !letters(script) || region != "" && !isRegion(region) {
		return "", false
	}
	switch lang {
	case "en":
		return EnUS, true
	case "ja", "jp":
		return JaJP, true
	case "ko", "kr":
		return KoKR, true
	case "ru":
		return RuRU, true
	}
	return "", false
}

// split separates the subtags after the language into an optional 4-character
// script and an optional region. More than one of either is malformed.
func split(tags []string) (script, region string, ok bool) {
	if len(tags) > 0 && len(tags[0]) == 4 {
		script, tags = tags[0], tags[1:]
	}
	switch len(tags) {
	case 0:
		return script, "", true
	case 1:
		return script, tags[0], true
	}
	return "", "", false
}

// parseChinese resolves the subtags after "zh". A known script (hans, hant, or
// the legacy chs, cht) beats any region that follows it; an unknown script is
// rejected.
func parseChinese(tags []string) (Locale, bool) {
	var script string
	if len(tags) > 0 {
		switch tags[0] {
		case "hans", "hant", "chs", "cht":
			script, tags = tags[0], tags[1:]
		}
	}
	if len(tags) > 1 {
		return "", false
	}
	region := ""
	if len(tags) == 1 {
		region = tags[0]
		if !isRegion(region) {
			return "", false
		}
	}
	switch script {
	case "hans", "chs":
		return ZhCN, true
	case "hant", "cht":
		return ZhTW, true
	}
	switch region {
	case "", "cn", "sg", "my":
		return ZhCN, true
	case "tw", "hk", "mo":
		return ZhTW, true
	}
	return "", false
}

// letters reports whether s is non-empty ASCII lowercase letters.
func letters(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return s != ""
}

// isRegion reports whether s is a region subtag: 2 letters or 3 digits.
func isRegion(s string) bool {
	switch len(s) {
	case 2:
		return letters(s)
	case 3:
		for i := 0; i < 3; i++ {
			if s[i] < '0' || s[i] > '9' {
				return false
			}
		}
		return true
	}
	return false
}

func isAuto(s string) bool { return s == "" || strings.EqualFold(s, Auto) }

// Valid reports whether s is an acceptable language setting: empty, "auto" in
// any case, or any spelling Parse accepts.
func Valid(s string) bool {
	if isAuto(s) {
		return true
	}
	_, ok := Parse(s)
	return ok
}

// Canonical is the persisted form of a language setting: ""/"auto" → "auto",
// a parseable spelling → its canonical code, anything else unchanged.
func Canonical(s string) string {
	if isAuto(s) {
		return Auto
	}
	if l, ok := Parse(s); ok {
		return string(l)
	}
	return s
}

// osLocaleFn is the operating-system locale source; tests replace it so that
// results never depend on the host.
var osLocaleFn = osLocale

// Detect follows POSIX precedence: the first non-empty of LC_ALL, LC_MESSAGES
// and LANG decides, and an unparseable value yields en_US without falling
// through. When all three are empty the operating system's user locale is
// consulted (Windows only), then en_US. A nil getenv means os.Getenv.
func Detect(getenv func(string) string) Locale {
	if getenv == nil {
		getenv = os.Getenv
	}
	for _, name := range [...]string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := getenv(name); v != "" {
			if l, ok := Parse(v); ok {
				return l
			}
			return EnUS
		}
	}
	if l, ok := Parse(osLocaleFn()); ok {
		return l
	}
	return EnUS
}

// Resolve picks the display locale: OMGVELA_LANG when it parses, then the
// setting when it parses, then Detect. A nil getenv means os.Getenv.
func Resolve(setting string, getenv func(string) string) Locale {
	if getenv == nil {
		getenv = os.Getenv
	}
	if l, ok := Parse(getenv("OMGVELA_LANG")); ok {
		return l
	}
	if l, ok := Parse(setting); ok {
		return l
	}
	return Detect(getenv)
}

// For returns the catalog for l, or the en_US catalog for an unknown locale.
// It never returns nil. Catalogs are shared and must not be modified.
func For(l Locale) *Catalog {
	if c := find(l); c != nil {
		return c
	}
	return &enUS
}

func find(l Locale) *Catalog {
	for _, c := range all {
		if c.Locale == l {
			return c
		}
	}
	return nil
}
