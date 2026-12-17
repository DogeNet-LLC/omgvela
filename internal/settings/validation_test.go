package settings

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestProxyEnvironment(t *testing.T) {
	t.Setenv("OMGVELA_UPSTREAM_PROXY", "env")
	t.Setenv("https_proxy", "")
	t.Setenv("HTTPS_PROXY", "https://proxy.example.test")
	if _, _, e := Load(filepath.Join(t.TempDir(), "data"), Overrides{}); e == nil {
		t.Fatal("unsupported scheme")
	}
}

func TestFutureSchemasReadOnly(t *testing.T) {
	d := filepath.Join(t.TempDir(), "data")
	for _, name := range []string{"settings.json", "secrets.json"} {
		if e := Write(filepath.Join(d, name), []byte(`{"schema":2,"future":true}`)); e != nil {
			t.Fatal(e)
		}
	}
	s, c, e := Load(d, Overrides{})
	if e != nil || s.Schema != 2 || Save(d, Defaults()) == nil || SaveKey(d, c.Key) == nil {
		t.Fatal(s.Schema, e)
	}
}

func TestOverrideErrorsNameTheirSource(t *testing.T) {
	for _, k := range []string{"OMGVELA_LISTEN", "OMGVELA_LOG_FORMAT", "OMGVELA_LOG_LEVEL", "OMGVELA_UPSTREAM_PROXY", "OMGVELA_CONFIG_URLS", "OMGVELA_ENDPOINTS"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	for _, tc := range []struct {
		env, value string
		flags      Overrides
		want       string
	}{
		{"OMGVELA_LISTEN", "29871", Overrides{}, "OMGVELA_LISTEN"},
		{"OMGVELA_LISTEN", "127.0.0.1:0", Overrides{}, "OMGVELA_LISTEN"},
		{"OMGVELA_LISTEN", "127.0.0.1:1", Overrides{Listen: "10.0.0.1:2"}, "--listen"},
		{"OMGVELA_LOG_LEVEL", "loud", Overrides{}, "OMGVELA_LOG_LEVEL"},
		{"OMGVELA_LOG_FORMAT", "xml", Overrides{}, "OMGVELA_LOG_FORMAT"},
		{"OMGVELA_LOG_FORMAT", "xml", Overrides{LogFormat: "json"}, ""},
		{"OMGVELA_UPSTREAM_PROXY", "ftp://proxy.example.test", Overrides{}, "OMGVELA_UPSTREAM_PROXY"},
		{"OMGVELA_ENDPOINTS", "http://a.example.test", Overrides{}, "OMGVELA_ENDPOINTS"},
	} {
		t.Setenv(tc.env, tc.value)
		_, err := Effective(Defaults(), tc.flags)
		var got OverrideError
		if errors.As(err, &got); got.Name != tc.want || (tc.want == "") != (err == nil) {
			t.Errorf("%s=%q %+v: %v, want %q", tc.env, tc.value, tc.flags, err, tc.want)
		}
		os.Unsetenv(tc.env)
	}
}

func TestEnvKeyRejectsCRLF(t *testing.T) {
	d := filepath.Join(t.TempDir(), "data")
	t.Setenv("OMGVELA_API_KEY", "sk-test\r\nX-Injected: 1")
	_, _, err := Load(d, Overrides{})
	var got OverrideError
	if !errors.As(err, &got) || got.Name != "OMGVELA_API_KEY" {
		t.Fatalf("got %v, want OverrideError(OMGVELA_API_KEY)", err)
	}
	t.Setenv("OMGVELA_API_KEY", "")
	f := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(f, []byte("sk-test\nline2"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OMGVELA_API_KEY_FILE", f)
	_, _, err = Load(d, Overrides{})
	if !errors.As(err, &got) || got.Name != "OMGVELA_API_KEY_FILE" {
		t.Fatalf("got %v, want OverrideError(OMGVELA_API_KEY_FILE)", err)
	}
}
