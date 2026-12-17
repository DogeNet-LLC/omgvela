package settings

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

var ErrPermissions = errors.New("unsafe storage: require owner-only directory (0700) and files (0600)")

func check(path string, dir bool) error {
	fi, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() != dir || !dir && !fi.Mode().IsRegular() {
		return ErrPermissions
	}
	return verify(path, fi)
}

func Ensure(dir string) error {
	if _, e := os.Lstat(dir); os.IsNotExist(e) {
		if e = os.MkdirAll(dir, 0700); e != nil {
			return e
		}
		if e = protect(dir); e != nil {
			return e
		}
	}
	return check(dir, true)
}

func Read(path string) ([]byte, error) {
	if e := check(filepath.Dir(path), true); e != nil {
		return nil, e
	}
	if e := check(path, false); e != nil {
		return nil, e
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	a, e := f.Stat()
	if e != nil {
		return nil, e
	}
	b, e := os.Lstat(path)
	if e != nil || !os.SameFile(a, b) || a.Size() > 1<<20 {
		return nil, ErrPermissions
	}
	return io.ReadAll(io.LimitReader(f, 1<<20))
}

func Write(path string, b []byte) error {
	dir := filepath.Dir(path)
	if e := Ensure(dir); e != nil {
		return e
	}
	if e := check(path, false); e != nil && !os.IsNotExist(e) {
		return e
	}
	f, e := os.CreateTemp(dir, ".vela-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = protect(f.Name()); e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	return syncDir(dir)
}

var ErrLocked = errors.New("exclusive lock unavailable")

// Lock keeps the lock file in place. Closing the returned descriptor releases
// the OS lock even when the process exits unexpectedly.
func Lock(path string) (*os.File, error) {
	if e := Ensure(filepath.Dir(path)); e != nil {
		return nil, e
	}
	f, e := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(e) {
		if e = check(path, false); e != nil {
			return nil, e
		}
		f, e = os.OpenFile(path, os.O_RDWR, 0)
	} else if e == nil {
		e = protect(path)
	}
	if e != nil {
		if f != nil {
			f.Close()
		}
		return nil, e
	}
	if e = lock(f); e != nil {
		f.Close()
		return nil, ErrLocked
	}
	return f, nil
}
