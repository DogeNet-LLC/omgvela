package doctor

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

func Storage(p paths.Paths, system bool) error {
	if system && os.Geteuid() == 0 {
		// The systemd state directory belongs to the service account.
		root, e := os.OpenRoot(p.Data)
		if e != nil {
			return e
		}
		defer root.Close()
		for _, name := range []string{"settings.json", "secrets.json", "cache/public.json", "cache/private.json"} {
			fi, e := root.Lstat(name)
			if os.IsNotExist(e) {
				continue
			}
			if e != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0600 || fi.Size() > 1<<20 {
				return settings.ErrPermissions
			}
			b, e := root.ReadFile(name)
			if e != nil || !json.Valid(b) {
				return settings.ErrInvalid
			}
		}
	} else {
		// An invalid override is a settings problem, reported by the settings check.
		if _, _, e := settings.Load(p.Data, settings.Overrides{}); e != nil && !errors.As(e, new(settings.OverrideError)) {
			return e
		}
		if p.Cache == "" {
			p.Cache = filepath.Join(p.Data, "cache")
		}
		for _, file := range []string{"public.json", "private.json"} {
			b, e := settings.Read(filepath.Join(p.Cache, file))
			if errors.Is(e, settings.ErrPermissions) {
				return e
			}
			if !os.IsNotExist(e) && (e != nil || !json.Valid(b)) {
				return errors.New("unreadable cache")
			}
		}
	}
	return nil
}
