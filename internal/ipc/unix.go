//go:build !windows

package ipc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

func address(p paths.Paths, test bool) (string, error) {
	file := "control.sock"
	if test {
		file = fmt.Sprintf("check-%d.sock", os.Getpid())
	}
	limit := 107
	if runtime.GOOS == "darwin" {
		limit = 103
	}
	path := filepath.Join(p.Run, file)
	if len(path) <= limit {
		return path, nil
	}
	sum := sha256.Sum256([]byte(p.Run))
	dir := fmt.Sprintf("omgvela-%d-%s", os.Geteuid(), hex.EncodeToString(sum[:4]))
	for _, base := range []string{os.TempDir(), "/tmp"} {
		candidate := filepath.Join(base, dir, file)
		if len(candidate) <= limit {
			return candidate, nil
		}
	}
	return "", unix.ENAMETOOLONG
}

func bind(p paths.Paths, test bool) (net.Listener, error) {
	name, e := address(p, test)
	if e != nil {
		return nil, e
	}
	if e = settings.Ensure(filepath.Dir(name)); e != nil {
		return nil, e
	}
	if fi, e := os.Lstat(name); e == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, settings.ErrPermissions
		}
		if c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: name, Net: "unix"}); err == nil {
			c.Close()
			return nil, ErrBusy
		}
		if e = os.Remove(name); e != nil {
			return nil, e
		}
	}
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if e != nil {
		return nil, e
	}
	if e = os.Chmod(name, 0600); e == nil && !test && (runtime.GOOS == "linux" || filepath.Dir(name) != p.Run) {
		e = settings.Write(filepath.Join(p.Data, "run", "control.path"), []byte(name))
	}
	if e != nil {
		l.Close()
		return nil, e
	}
	if dir := filepath.Dir(name); dir != p.Run {
		return fallbackListener{Listener: l, dir: dir}, nil
	}
	return l, nil
}

type fallbackListener struct {
	net.Listener
	dir string
}

func (l fallbackListener) Close() error {
	err := l.Listener.Close()
	_ = os.Remove(l.dir)
	return err
}

func dial(ctx context.Context, p paths.Paths, test bool) (net.Conn, error) {
	name, e := address(p, test)
	var fi os.FileInfo
	if e == nil {
		fi, e = os.Lstat(name)
	}
	if !test && (os.IsNotExist(e) || e == unix.ENAMETOOLONG) {
		if b, err := settings.Read(filepath.Join(p.Data, "run", "control.path")); err == nil && filepath.Base(string(b)) == "control.sock" && filepath.IsAbs(string(b)) {
			name = string(b)
			fi, e = os.Lstat(name)
		}
	}
	if e != nil {
		return nil, e
	}
	system := p.Run == "/run/omgvela" && os.Geteuid() == 0
	if fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0600 {
		return nil, settings.ErrPermissions
	}
	owner := fi.Sys().(*syscall.Stat_t).Uid
	dir, err := os.Lstat(filepath.Dir(name))
	if err != nil || !dir.IsDir() || dir.Mode().Perm() != 0700 || dir.Sys().(*syscall.Stat_t).Uid != owner || !system && owner != uint32(os.Geteuid()) {
		return nil, settings.ErrPermissions
	}
	c, e := (&net.Dialer{}).DialContext(ctx, "unix", name)
	if e != nil {
		return nil, e
	}
	if !matches(c, owner, false) {
		c.Close()
		return nil, settings.ErrPermissions
	}
	return c, nil
}

func peer(c net.Conn, system bool) bool {
	return matches(c, uint32(os.Geteuid()), system)
}

func matches(c net.Conn, owner uint32, system bool) bool {
	raw, e := c.(*net.UnixConn).SyscallConn()
	if e != nil {
		return false
	}
	ok := false
	e = raw.Control(func(fd uintptr) {
		uid, e := peerID(int(fd))
		ok = e == nil && (uid == owner || system && uid == 0)
	})
	return e == nil && ok
}
