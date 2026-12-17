package paths

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

type Paths struct{ Data, Run, Log, Bin, Cache string }

func systemData(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if os.IsNotExist(err) {
		return path, nil
	}
	return resolved, err
}

func Resolve(system bool) (Paths, error) {
	base, run := os.Getenv("OMGVELA_HOME"), ""
	if runtime.GOOS == "linux" {
		if x := os.Getenv("XDG_RUNTIME_DIR"); x != "" {
			run = filepath.Join(x, "omgvela")
		}
	}
	if os.Getenv("OMGVELA_CONTAINER") == "1" {
		run = "/run/omgvela"
	}
	if system && runtime.GOOS == "linux" {
		var err error
		base, err = systemData("/var/lib/omgvela")
		if err != nil {
			return Paths{}, err
		}
		run = "/run/omgvela"
	}
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Paths{}, err
		}
		switch runtime.GOOS {
		case "darwin":
			base = filepath.Join(home, "Library", "Application Support", "omgvela")
		case "windows":
			local := os.Getenv("LOCALAPPDATA")
			if local == "" {
				return Paths{}, errors.New("LOCALAPPDATA is not set")
			}
			base = filepath.Join(local, "omgvela")
		default:
			root := os.Getenv("XDG_DATA_HOME")
			if root == "" {
				root = filepath.Join(home, ".local", "share")
			}
			base = filepath.Join(root, "omgvela")
		}
	}
	if run == "" {
		run = filepath.Join(base, "run")
	}
	return Paths{base, run, filepath.Join(base, "log"), filepath.Join(base, "bin"), filepath.Join(base, "cache")}, nil
}
