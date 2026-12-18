package app

import (
	"io"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

const logLimit = 5 << 20

// tail serializes writes, including rotation, with its existing mutex.
type rotatingLog struct {
	name string
	file *os.File
	size int64
}

func openLog(name string) (*rotatingLog, error) {
	l := &rotatingLog{name: name}
	return l, l.open()
}

func (l *rotatingLog) open() error {
	if fi, e := os.Lstat(l.name); e == nil && !fi.Mode().IsRegular() {
		return settings.ErrPermissions
	}
	f, e := os.OpenFile(l.name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if e != nil {
		return e
	}
	fi, e := f.Stat()
	if e == nil {
		e = f.Chmod(0600)
	}
	if e == nil {
		e = settings.MatchOwner(l.name)
	}
	if e != nil {
		f.Close()
		return e
	}
	l.file = f
	l.size = fi.Size()
	return nil
}

func (l *rotatingLog) Close() error {
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

func (l *rotatingLog) Write(b []byte) (int, error) {
	if l.file == nil {
		if e := l.open(); e != nil {
			return 0, e
		}
	}
	if l.size != 0 && l.size+int64(len(b)) > logLimit {
		if e := l.Close(); e != nil {
			return 0, e
		}
		for i := 5; i > 0; i-- {
			src := l.name
			if i > 1 {
				src += "." + strconv.Itoa(i-1)
			}
			if err := os.Rename(src, l.name+"."+strconv.Itoa(i)); err != nil && !os.IsNotExist(err) {
				return 0, err
			}
		}
		if e := l.open(); e != nil {
			return 0, e
		}
	}
	n, e := l.file.Write(b)
	l.size += int64(n)
	return n, e
}

const tailLimit = 2000

// tail keeps the latest log lines for diagnostics bundles.
type tail struct {
	mu    sync.Mutex
	lines [tailLimit]string
	head  int
	count int
	out   io.Writer
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.count < tailLimit {
		t.lines[(t.head+t.count)%tailLimit] = string(b)
		t.count++
	} else {
		t.lines[t.head] = string(b)
		t.head = (t.head + 1) % tailLimit
	}
	return t.out.Write(b)
}

func (t *tail) read() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	total := 0
	for i := range t.count {
		total += len(t.lines[(t.head+i)%tailLimit])
	}
	var b strings.Builder
	b.Grow(total)
	for i := range t.count {
		b.WriteString(t.lines[(t.head+i)%tailLimit])
	}
	return []byte(b.String())
}
