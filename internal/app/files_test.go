package app

import (
	"path/filepath"
	"testing"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

func TestLegacyLanguage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s := settings.Defaults()
	s.Language = "zh-Hans"
	if e := settings.Save(dir, s); e != nil {
		t.Fatal(e)
	}
	v, e := settings.File(dir)
	if e != nil || v.Language != "zh-Hans" {
		t.Fatal(e)
	}
	language := "zh-Hant"
	if patch(v, control.Patch{Language: &language}).Language != "zh_TW" || patch(v, control.Patch{}).Language != "zh-Hans" {
		t.Fatal("canonical")
	}
}
