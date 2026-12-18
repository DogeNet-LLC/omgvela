package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

var lockRetryWait = 5 * time.Second

// lockDaemon acquires daemon.lock before removing installed binaries, retrying
// briefly while a just-stopped daemon finishes releasing its file descriptor.
func lockDaemon(ctx context.Context, path string) (*os.File, error) {
	deadline := time.Now().Add(lockRetryWait)
	for {
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			return nil, nil
		}
		f, err := settings.Lock(path)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, settings.ErrLocked) {
			return nil, err
		}
		if !time.Now().Before(deadline) {
			return nil, control.ErrBusy
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// removeFile retries because Windows refuses to delete an image a process
// still runs, and the supervisor outlives the daemon's control socket briefly.
func removeFile(path string) error {
	for attempt := 0; ; attempt++ {
		err := os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err == nil || attempt >= 20 {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func removeEmpty(dir string) {
	if fi, e := os.Lstat(dir); e == nil && fi.IsDir() {
		_ = os.Remove(dir)
	}
}

func cleanBin(dir string) error {
	fi, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return settings.ErrPermissions
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		remove := name == "upgrade.lock" || name == "upgrade.json"
		for _, bin := range Executables {
			remove = remove || name == bin || name == bin+".new" || name == bin+".bad" || strings.HasPrefix(name, bin+".old")
		}
		if remove && !entry.IsDir() {
			if err := removeFile(filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	removeEmpty(dir)
	return nil
}

// cleanup removes only files Vela owns: a custom data directory can hold others.
func (m Manager) cleanup(ctx context.Context, purge bool) error {
	dir := m.Paths.Data
	if dir == "" {
		return settings.ErrPermissions
	}
	bin := filepath.Join(dir, "bin")
	if m.System {
		sys, e := paths.Resolve(true)
		if e != nil || os.Geteuid() != 0 || (sys.Data != dir && dir != "/var/lib/omgvela") {
			return settings.ErrPermissions
		}
		dir = sys.Data
		bin = m.Dir()
		if err := cleanBin(filepath.Join(bin, ".state")); err != nil {
			return err
		}
	} else if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		if err := settings.Ensure(dir); err != nil {
			return err
		}
	}
	lock := filepath.Join(dir, "run", "daemon.lock")
	var held *os.File
	if !m.System {
		var err error
		held, err = lockDaemon(ctx, lock)
		if err != nil {
			return err
		}
	}
	err := cleanBin(bin)
	if held != nil {
		held.Close()
	}
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}

	var fallbackDir string
	if b, e := root.ReadFile("run/control.path"); e == nil {
		if sock := strings.TrimSpace(string(b)); filepath.Base(sock) == "control.sock" && filepath.IsAbs(sock) {
			sockDir := filepath.Dir(sock)
			if strings.HasPrefix(filepath.Base(sockDir), fmt.Sprintf("omgvela-%d-", os.Geteuid())) {
				_ = os.Remove(sock)
				fallbackDir = sockDir
			}
		}
	}
	files := []string{"run/control.path", "run/daemon.lock", "run/control.sock"}
	if purge {
		files = append(files, "settings.json", "secrets.json", "cache/update-reminder", "cache/public.json", "cache/private.json", "log/omgvela.log", "log/omgvela.log.old", "log/service.log")
		for i := 1; i <= 5; i++ {
			files = append(files, "log/omgvela.log."+strconv.Itoa(i))
		}
	}
	for _, path := range files {
		if e := root.Remove(filepath.FromSlash(path)); e != nil && !os.IsNotExist(e) {
			root.Close()
			return e
		}
	}
	root.Close()
	for _, name := range []string{"run", "cache", "log"} {
		removeEmpty(filepath.Join(dir, name))
	}
	if fallbackDir != "" {
		removeEmpty(fallbackDir)
	}
	// Legacy fallback directory on macOS.
	removeEmpty(filepath.Join(os.TempDir(), fmt.Sprintf("omgvela-%d", os.Geteuid())))
	if !m.System && filepath.Base(m.Paths.Run) == "omgvela" && m.Paths.Run != "/run/omgvela" {
		removeEmpty(m.Paths.Run)
	}
	if !m.System && dir != "/data" {
		removeEmpty(dir)
	}
	return nil
}
