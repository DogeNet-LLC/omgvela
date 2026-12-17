package settings

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/DogeNet-LLC/omgvela/internal/scrub"
)

func TestSECStorage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	key := scrub.New("sk-test-0000")
	s := Defaults()
	s.Endpoints = []string{"https://one.example.test"}
	if e := Save(dir, s); e != nil {
		t.Fatal(e)
	}
	if e := SaveKey(dir, key); e != nil {
		t.Fatal(e)
	}
	t.Setenv("OMGVELA_API_KEY", "")
	t.Setenv("OMGVELA_API_KEY_FILE", "")
	t.Setenv("OMGVELA_LISTEN", "0.0.0.0:22334")
	t.Setenv("OMGVELA_CONFIG_URLS", "https://config.example.test")
	s, c, e := Load(dir, Overrides{})
	if e != nil || c.Key != key || s.Listen.Port != 22334 || !s.LAN || len(s.ConfigURLs) != 1 {
		t.Fatal(s, c, e)
	}
	t.Setenv("OMGVELA_LOG_FORMAT", "text")
	if s, _, e = Load(dir, Overrides{Listen: "127.0.0.1:22335", LogFormat: "json"}); e != nil || s.Listen.Port != 22335 || s.LAN || s.LogFormat != "json" {
		t.Fatal("run flags lose to the environment", s, e)
	}
	path := filepath.Join(dir, "secrets.json")
	if runtime.GOOS != "windows" {
		for name, mode := range map[string]os.FileMode{dir: 0700, path: 0600, filepath.Join(dir, "settings.json"): 0600} {
			st, e := os.Stat(name)
			if e != nil || st.Mode().Perm() != mode {
				t.Fatal(st, e)
			}
		}
		if e = os.Chmod(path, 0640); e != nil {
			t.Fatal(e)
		}
		if _, _, e = Load(dir, Overrides{}); !errors.Is(e, ErrPermissions) {
			t.Fatal(e)
		}
		if e = os.Chmod(path, 0600); e != nil {
			t.Fatal(e)
		}
	}
	external := filepath.Join(dir, "key")
	if e = Write(external, []byte("sk-test-1111\n")); e != nil {
		t.Fatal(e)
	}
	t.Setenv("OMGVELA_API_KEY_FILE", external)
	if _, c, e = Load(dir, Overrides{}); e != nil || !c.Environment || c.Key.Reveal() != "sk-test-1111" {
		t.Fatal(c, e)
	}
	t.Setenv("OMGVELA_API_KEY", "sk-test-2222")
	if _, c, e = Load(dir, Overrides{}); e != nil || !c.Environment || c.Key.Reveal() != "sk-test-2222" {
		t.Fatal(c, e)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link")
		if e = os.Symlink(path, link); e != nil {
			t.Fatal(e)
		}
		if _, e = Read(link); !errors.Is(e, ErrPermissions) {
			t.Fatal("read symlink", e)
		}
		if e = Write(link, nil); !errors.Is(e, ErrPermissions) {
			t.Fatal("write symlink", e)
		}
	}
}

func TestLanguageValidation(t *testing.T) {
	valid := []string{
		// canonical codes
		"en_US", "zh_CN", "zh_TW", "ja_JP", "ko_KR", "ru_RU",
		// legacy and alias spellings, including everything the old validator accepted
		"en", "EN", "zh-Hans", "zh-hans", "zh-Hant", "zh", "zh-CN", "zh-cn", "zh-TW", "ja", "ko", "ru",
		"auto", "AUTO", "Auto", "",
	}
	for _, lang := range valid {
		s := Defaults()
		s.Language = lang
		if e := s.Validate(); e != nil {
			t.Errorf("Language %q rejected: %v", lang, e)
		}
	}
	for _, lang := range []string{"xx", "fr_FR", "fr-FR", "de", "zh-US", "automatic"} {
		s := Defaults()
		s.Language = lang
		if e := s.Validate(); !errors.Is(e, ErrInvalid) {
			t.Errorf("Language %q accepted: %v", lang, e)
		}
	}
	// A file written with a new locale round-trips through Save and Load.
	dir := filepath.Join(t.TempDir(), "app")
	t.Setenv("OMGVELA_LANG", "")
	t.Setenv("OMGVELA_API_KEY", "")
	t.Setenv("OMGVELA_API_KEY_FILE", "")
	s := Defaults()
	s.Language = "ja_JP"
	if e := Save(dir, s); e != nil {
		t.Fatal(e)
	}
	if got, e := File(dir); e != nil || got.Language != "ja_JP" {
		t.Fatal(got.Language, e)
	}
	// OMGVELA_LANG never fails startup and never erases the saved language:
	// empty, auto and unsupported values are skipped; a supported locale wins.
	for _, v := range []string{"fr_FR", "", "auto", "AUTO", "xx", "en--US"} {
		t.Setenv("OMGVELA_LANG", v)
		got, _, e := Load(dir, Overrides{})
		if e != nil || got.Language != "ja_JP" {
			t.Errorf("OMGVELA_LANG=%q: Language %q, err %v; want saved ja_JP", v, got.Language, e)
		}
	}
	for v, want := range map[string]string{"ko_KR": "ko_KR", "ru": "ru"} {
		t.Setenv("OMGVELA_LANG", v)
		got, _, e := Load(dir, Overrides{})
		if e != nil || got.Language != want {
			t.Errorf("OMGVELA_LANG=%q: Language %q, err %v; want %q", v, got.Language, e, want)
		}
	}
}
