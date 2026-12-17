// Package upgrade replaces supervised binaries by rename, preserving a rollback image.
package upgrade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/service"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

// verifyTimeout bounds how long a restarted service may take to answer as the new version.
var verifyTimeout = 30 * time.Second

// Daemon reaches the running service over its control socket.
type Daemon interface {
	Hello(context.Context) (control.Hello, error)
	Restart(context.Context, control.Restart) error
	CancelRestart(context.Context) error
	RestartProgress(context.Context) (control.Progress, error)
}

// Supervisor is the OS service manager that runs the daemon.
type Supervisor interface {
	Stop(context.Context) error
	Start(context.Context) error
}

// Upgrade swaps Source in for the installed executables and restarts the
// service on it, rolling back when the new daemon does not come up.
type Upgrade struct {
	Store
	Daemon     Daemon
	Supervisor Supervisor
	Source     string // the new daemon executable; helpers sit beside it
	Version    string
	Force      bool // replace the running version too
	Restart    control.Restart
}

// stage records how far a swap got. Only the lock holder writes the journal,
// so a staged journal seen under the lock belongs to a swap that died.
type stage string

const (
	staged  stage = "staged"  // backups may be partly in place
	swapped stage = "swapped" // every target holds the new image, its backup at <target>.old
)

type journal struct {
	PID   int    `json:"pid,omitempty"` // the daemon that ran the previous image
	From  string `json:"from"`
	To    string `json:"to"`
	Stage stage  `json:"stage"`
}

// observation is who answers the control socket while a journal is pending.
type observation int

const (
	down     observation = iota // nothing answers
	previous                    // the daemon that ran before the swap
	upgraded                    // a service at the journal's target version
	other                       // a foreground instance or an unrelated version
)

func (j journal) observe(h control.Hello, err error) observation {
	switch {
	case err != nil:
		return down
	case h.Mode != control.ModeService:
		return other
	case h.Version == j.From && (j.PID == 0 || h.PID == j.PID):
		return previous
	case h.Version == j.To:
		return upgraded
	}
	return other
}

// action is the step that makes the installed images agree with what runs.
type action int

const (
	wait     action = iota // the previous daemon picks up the swapped image at its next restart
	finish                 // the new daemon runs: drop the backups and the journal
	rollback               // put the backups back
	conflict               // another instance or another upgrade owns the state
)

// decide is the one policy for a pending journal. Restoring files under a
// live previous daemon never interrupts it, so an interrupted swap always
// rolls back, while a finished swap waits for that daemon's next restart.
func decide(j journal, o observation) action {
	switch {
	case o == down:
		return rollback
	case o == previous && j.Stage == staged:
		return rollback
	case o == previous:
		return wait
	case o == upgraded && j.Stage == swapped:
		return finish
	}
	return conflict
}

// Store is the upgrade journal and backup images beside the installed executables.
type Store struct {
	Dir    string // the installed executables
	System bool   // the journal lives in a root-only directory the system service cannot read
}

func (s Store) state() string {
	if s.System {
		return filepath.Join(s.Dir, ".state")
	}
	return s.Dir
}

func (s Store) file() string { return filepath.Join(s.state(), "upgrade.json") }

func (s Store) lock() (*os.File, error) {
	return settings.Lock(filepath.Join(s.state(), "upgrade.lock"))
}

func (s Store) save(j journal) error {
	b, _ := json.Marshal(j)
	return settings.Write(s.file(), b)
}

func (s Store) targets() []string {
	t := make([]string, len(service.Executables))
	for i, name := range service.Executables {
		t[i] = filepath.Join(s.Dir, name)
	}
	return t
}

// Pending reports an unfinished upgrade. The system service cannot read the
// journal, so there the backup image counts too.
func (s Store) Pending() bool {
	return exists(s.file()) || s.System && exists(s.targets()[0]+".old")
}

func (s Store) read() (journal, error) {
	var j journal
	b, e := settings.Read(s.file())
	if e != nil {
		return j, e
	}
	if json.Unmarshal(b, &j) != nil || j.To == "" || j.From == "" || j.Stage != staged && j.Stage != swapped {
		return j, errors.New("invalid upgrade journal")
	}
	return j, nil
}

// restore moves every backup into place and keeps the failed image as .bad.
func (s Store) restore() error {
	for _, p := range s.targets() {
		if !exists(p + ".old") {
			continue
		}
		if exists(p) {
			if e := os.Rename(p, p+".bad"); e != nil {
				return e
			}
		}
		if e := os.Rename(p+".old", p); e != nil {
			return e
		}
	}
	return nil
}

func (s Store) cleanup() {
	for _, p := range s.targets() {
		os.Remove(p + ".new")
		_ = retire(p + ".old")
	}
	s.cleanRetired()
	os.Remove(s.file())
}

func (s Store) cleanRetired() {
	entries, _ := os.ReadDir(s.Dir)
	for _, p := range s.targets() {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasPrefix(entry.Name(), filepath.Base(p)+".old.") {
				os.Remove(filepath.Join(s.Dir, entry.Name()))
			}
		}
	}
}

func exists(path string) bool { _, e := os.Stat(path); return e == nil }

func equalFiles(a, b string) bool {
	digest := func(p string) (string, error) {
		f, e := os.Open(p)
		if e != nil {
			return "", e
		}
		defer f.Close()
		h := sha256.New()
		_, e = io.Copy(h, f)
		return string(h.Sum(nil)), e
	}
	x, e := digest(a)
	if e != nil {
		return false
	}
	y, e := digest(b)
	return e == nil && x == y
}

// retire removes a backup image. Windows can rename a running image but not
// delete it, so the image moves aside first and cleanRetired catches it later.
func retire(path string) error {
	moved := path + "." + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := os.Rename(path, moved); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	_ = os.Remove(moved)
	return nil
}

// hello asks who answers, retrying briefly: a transient loss of IPC must not
// read as a dead service, and cancelling the caller must not either.
func (u Upgrade) hello(ctx context.Context) (control.Hello, error) {
	ctx = context.WithoutCancel(ctx)
	h, err := u.Daemon.Hello(ctx)
	for attempt := 1; attempt < 3 && err != nil; attempt++ {
		time.Sleep(250 * time.Millisecond)
		h, err = u.Daemon.Hello(ctx)
	}
	return h, err
}

// Recover settles a journal that an interrupted upgrade left behind and
// reports whether there was one.
func (u Upgrade) Recover(ctx context.Context) (bool, error) {
	// Without a journal there is nothing to settle, and a user without write
	// access to a system install must not take the lock.
	if !exists(u.file()) {
		return false, nil
	}
	l, err := u.lock()
	if err != nil {
		return true, err
	}
	defer l.Close()
	j, err := u.read()
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	h, err := u.hello(ctx)
	switch decide(j, j.observe(h, err)) {
	case finish:
		u.cleanup()
	case rollback:
		return true, u.rollback(ctx, j)
	case conflict:
		return true, errors.New("another instance is running")
	}
	return true, nil
}

// rollback puts the backups back, and runs to completion once begun. A live
// previous daemon keeps running, so only its pending restart is cancelled;
// anything else is stopped around the restore.
func (u Upgrade) rollback(ctx context.Context, j journal) error {
	ctx = context.WithoutCancel(ctx)
	h, err := u.Daemon.Hello(ctx)
	live := j.observe(h, err) == previous
	if live {
		if e := u.Daemon.CancelRestart(ctx); e != nil {
			return errors.Join(errors.New("cannot cancel pending restart"), e)
		}
	} else if err := u.Supervisor.Stop(ctx); err != nil {
		if _, alive := u.Daemon.Hello(ctx); alive == nil {
			return errors.Join(errors.New("cannot stop failed upgrade"), err)
		}
	}
	if err := u.restore(); err != nil {
		return err
	}
	if !live {
		if err := u.Supervisor.Start(ctx); err != nil {
			return err
		}
	}
	u.cleanup()
	return nil
}

// RestoreFailed runs in the Windows supervisor after repeated fast crashes.
// That is the down observation, which always rolls back. A CLI still
// verifying the upgrade holds the lock and performs its own rollback.
func RestoreFailed(dir string) bool {
	s := Store{Dir: dir}
	if !s.Pending() {
		return false
	}
	l, e := s.lock()
	if e != nil {
		return false
	}
	defer l.Close()
	_, e = s.read()
	if e != nil || !exists(s.targets()[0]+".old") || s.restore() != nil {
		return false
	}
	s.cleanup()
	return true
}

// Healthy runs once the service has stayed up for a minute. It only confirms
// a finished upgrade: recovery needs a CLI that can stop and start the service.
func Healthy(dir, version string) {
	s := Store{Dir: dir}
	if !exists(dir) {
		return
	}
	l, e := s.lock()
	if e != nil {
		return
	}
	defer l.Close()
	s.cleanRetired()
	j, e := s.read()
	if os.IsNotExist(e) {
		for _, p := range s.targets() {
			_ = retire(p + ".old")
		}
		return
	}
	self := control.Hello{Mode: control.ModeService, Version: version, PID: os.Getpid()}
	if e == nil && decide(j, j.observe(self, nil)) == finish {
		s.cleanup()
	}
}

func (u Upgrade) Run(ctx context.Context) error {
	if u.System && os.Geteuid() != 0 {
		return errors.New("system upgrade requires Linux root")
	}
	if !exists(u.Dir) {
		return errors.New("installed executable missing")
	}
	l, err := u.lock()
	if err != nil {
		return err
	}
	defer l.Close()
	j, err := u.read()
	pending := !os.IsNotExist(err)
	if pending && err != nil {
		return err
	}
	h, err := u.Daemon.Hello(ctx)
	if pending && err != nil && ctx.Err() == nil {
		h, err = u.hello(ctx)
	}
	if err != nil && (!pending || ctx.Err() != nil) {
		return err
	}
	if err == nil && h.Mode != control.ModeService {
		return errors.New("upgrade requires a supervised service")
	}
	if pending {
		switch seen := j.observe(h, err); decide(j, seen) {
		case wait:
			if j.To != u.Version {
				return errors.New("different upgrade pending")
			}
			return u.restart(ctx, h, j)
		case finish:
			u.cleanup()
			if control.Compare(u.Version, h.Version) == 0 {
				return nil
			}
		case rollback:
			if err := u.rollback(ctx, j); err != nil {
				return err
			}
			if seen == down {
				return errors.New("upgrade recovery completed, retry after service startup")
			}
		case conflict:
			return errors.New("different upgrade pending")
		}
	}
	cmp := control.Compare(u.Version, h.Version)
	if cmp < 0 {
		return errors.New("running service is newer")
	}
	if cmp == 0 && !u.Force {
		return errors.New("already running this version")
	}
	targets := u.targets()
	if !exists(targets[0]) {
		return errors.New("installed executable missing")
	}
	var replaced []string
	for i, p := range targets {
		src := u.Source
		if i > 0 {
			// Helpers ship beside the daemon; an unchanged helper keeps running untouched.
			src = filepath.Join(filepath.Dir(u.Source), filepath.Base(p))
			if err := retire(p + ".old"); err != nil {
				return err
			}
			if equalFiles(src, p) {
				continue
			}
		}
		if exists(p + ".old") {
			return errors.New("previous backup still present")
		}
		if err := service.Copy(src, p+".new"); err != nil {
			return err
		}
		replaced = append(replaced, p)
		defer os.Remove(p + ".new")
	}
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	args := []string{"selftest"}
	if u.System {
		args = append(args, "--system")
	}
	cmd := exec.CommandContext(check, targets[0]+".new", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var v struct{ Version, OS, Arch string }
	if err != nil || json.Unmarshal(out, &v) != nil || v.Version != u.Version || v.OS != runtime.GOOS || v.Arch != runtime.GOARCH {
		detail, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		if r := []rune(detail); len(r) > 120 {
			detail = string(r[:120])
		}
		if detail != "" {
			return fmt.Errorf("staged executable failed selftest: %s", detail)
		}
		if err != nil {
			return fmt.Errorf("staged executable failed selftest: %w", err)
		}
		return errors.New("staged executable failed selftest")
	}
	j = journal{PID: h.PID, From: h.Version, To: u.Version, Stage: staged}
	if err := u.swap(ctx, replaced, j); err != nil {
		return err
	}
	return u.restart(ctx, h, j)
}

// swap journals first, so a swap interrupted at any rename can be rolled back.
func (u Upgrade) swap(ctx context.Context, replaced []string, j journal) error {
	if e := u.save(j); e != nil {
		return e
	}
	for _, p := range replaced {
		e := os.Rename(p, p+".old")
		if e == nil {
			e = os.Rename(p+".new", p)
		}
		if e != nil {
			return errors.Join(e, u.rollback(ctx, j))
		}
	}
	j.Stage = swapped
	if e := u.save(j); e != nil {
		return errors.Join(e, u.rollback(ctx, j))
	}
	return nil
}

// restart asks the previous daemon h to restart onto the swapped image and
// waits for the new version to answer, rolling back if it does not.
func (u Upgrade) restart(ctx context.Context, h control.Hello, j journal) error {
	if e := u.Daemon.Restart(ctx, u.Restart); e != nil {
		return errors.Join(e, errors.New("upgrade pending until next restart"))
	}
	deadline := time.Now().Add(time.Duration(u.Restart.Wait)*time.Second + verifyTimeout)
	shorten := func() { deadline = minTime(deadline, time.Now().Add(verifyTimeout)) }
	kicked := false
	failures := 0
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
		current, err := u.Daemon.Hello(ctx)
		if err != nil {
			if failures++; failures < 3 {
				continue
			}
			// launchd may hold a KeepAlive respawn back for up to ten seconds.
			if runtime.GOOS == "darwin" && !kicked {
				u.Supervisor.Start(ctx)
				kicked = true
			}
			shorten()
			continue
		}
		failures = 0
		if j.observe(current, nil) == upgraded {
			u.cleanup()
			return nil
		}
		if current.PID != h.PID {
			shorten()
		}
		if progress, err := u.Daemon.RestartProgress(ctx); err == nil && progress.State == control.RestartCancelled {
			return errors.New("restart cancelled, upgrade pending")
		}
	}
	return errors.Join(errors.New("new service failed health verification"), u.rollback(ctx, j))
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
