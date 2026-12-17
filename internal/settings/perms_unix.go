//go:build !windows

package settings

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func lock(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }

func protect(string) error { return nil }
func verify(_ string, fi os.FileInfo) error {
	want := os.FileMode(0600)
	if fi.IsDir() {
		want = 0700
	}
	if fi.Mode().Perm() != want || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return ErrPermissions
	}
	return nil
}

func syncDir(dir string) error {
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
