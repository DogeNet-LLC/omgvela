//go:build !windows

package settings

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

var (
	systemPrivateRoot = "/var/lib/private"
	systemStateDir    = "/var/lib/private/omgvela"
)

func lock(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }

func systemStateOwner(path string) (uid, gid uint32, ok bool) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return 0, 0, false
	}
	clean := filepath.Clean(path)
	if clean != systemStateDir && !strings.HasPrefix(clean, systemStateDir+string(os.PathSeparator)) {
		return 0, 0, false
	}
	parent, err := os.Lstat(systemPrivateRoot)
	if err != nil || parent.Mode()&os.ModeSymlink != 0 || !parent.IsDir() || parent.Mode().Perm() != 0700 || parent.Sys().(*syscall.Stat_t).Uid != 0 {
		return 0, 0, false
	}
	base, err := os.Lstat(systemStateDir)
	if err != nil || base.Mode()&os.ModeSymlink != 0 || !base.IsDir() || base.Mode().Perm() != 0700 {
		return 0, 0, false
	}
	st := base.Sys().(*syscall.Stat_t)
	return st.Uid, st.Gid, true
}

// MatchOwner aligns a newly created file or directory inside systemd's
// DynamicUser state directory with that directory's owner so the service can
// still access it across restarts.
func MatchOwner(path string) error { return protect(path) }

func protect(path string) error {
	uid, gid, ok := systemStateOwner(path)
	if !ok || uid == 0 {
		return nil
	}
	for cur := filepath.Clean(path); strings.HasPrefix(cur, systemStateDir+string(os.PathSeparator)); cur = filepath.Dir(cur) {
		fi, err := os.Lstat(cur)
		if err != nil {
			return err
		}
		if fi.Sys().(*syscall.Stat_t).Uid == 0 {
			if err := os.Lchown(cur, int(uid), int(gid)); err != nil {
				return err
			}
		}
	}
	return nil
}

func verify(path string, fi os.FileInfo) error {
	want := os.FileMode(0600)
	if fi.IsDir() {
		want = 0700
	}
	if fi.Mode().Perm() != want {
		return ErrPermissions
	}
	uid := fi.Sys().(*syscall.Stat_t).Uid
	if uid == uint32(os.Geteuid()) {
		return nil
	}
	if owner, _, ok := systemStateOwner(path); ok && uid == owner {
		return nil
	}
	return ErrPermissions
}

func syncDir(dir string) error {
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
