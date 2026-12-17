package upgrade

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

// scriptedPeer answers as the previous daemon until the third restart
// request, then as 1.1.0 after optional misses and delays. It records the
// supervisor operations and cancelled restarts in ops.
type scriptedPeer struct {
	h                       control.Hello
	posts, misses, delays   int
	offline, cancel, refuse bool
	ops                     []string
}

func (p *scriptedPeer) Stop(ctx context.Context) error {
	p.ops = append(p.ops, "stop")
	return ctx.Err()
}

func (p *scriptedPeer) Start(ctx context.Context) error {
	p.ops = append(p.ops, "start")
	return ctx.Err()
}

func (p *scriptedPeer) Hello(ctx context.Context) (control.Hello, error) {
	if ctx.Err() != nil {
		return control.Hello{}, ctx.Err()
	}
	if p.offline {
		return control.Hello{}, control.ErrUnavailable
	}
	if p.posts == 3 && !p.cancel && !p.refuse {
		if p.misses > 0 {
			p.misses--
			return control.Hello{}, control.ErrUnavailable
		}
		if p.delays > 0 {
			p.delays--
			return p.h, nil
		}
		p.h.PID++
		p.h.Version = "1.1.0"
	}
	return p.h, nil
}

func (p *scriptedPeer) Restart(context.Context, control.Restart) error {
	p.posts++
	if p.refuse {
		return errors.New("refused")
	}
	return nil
}

func (p *scriptedPeer) CancelRestart(context.Context) error {
	p.ops = append(p.ops, "cancel")
	return nil
}

func (p *scriptedPeer) RestartProgress(context.Context) (v control.Progress, _ error) {
	if p.cancel {
		v.State = "cancelled"
	}
	return v, nil
}

// pending leaves a 1.0.0 -> 1.1.0 journal at stage s, with the installed
// image "image" and its backup "image.old".
func pending(t *testing.T, s stage) (Upgrade, *scriptedPeer) {
	t.Helper()
	shortVerify(t, 200*time.Millisecond)
	peer := &scriptedPeer{h: control.Hello{Mode: "service", Version: "1.0.0", PID: 123}}
	u := Upgrade{Store: Store{Dir: filepath.Join(t.TempDir(), "bin")}, Daemon: peer, Supervisor: peer,
		Version: "1.1.0", Restart: control.Restart{Wait: 3, Timeout: "cancel"}}
	if err := u.save(journal{From: "1.0.0", To: u.Version, Stage: s, PID: 123}); err != nil {
		t.Fatal(err)
	}
	bin := u.targets()[0]
	for _, suffix := range []string{"", ".old"} {
		if e := os.WriteFile(bin+suffix, []byte("image"+suffix), 0700); e != nil {
			t.Fatal(e)
		}
	}
	return u, peer
}

func installed(t *testing.T, u Upgrade) string {
	t.Helper()
	b, e := os.ReadFile(u.targets()[0])
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}

func TestDecide(t *testing.T) {
	prev := control.Hello{Mode: "service", Version: "1.0.0", PID: 123}
	next := control.Hello{Mode: "service", Version: "1.1.0", PID: 456}
	foreground := control.Hello{Mode: "foreground", Version: "1.1.0", PID: 456}
	respawned := control.Hello{Mode: "service", Version: "1.0.0", PID: 456}
	for _, c := range []struct {
		stage stage
		hello control.Hello
		err   error
		want  action
	}{
		{staged, control.Hello{}, control.ErrUnavailable, rollback},
		{swapped, control.Hello{}, control.ErrUnavailable, rollback},
		{staged, prev, nil, rollback},
		{swapped, prev, nil, wait},
		{staged, next, nil, conflict},
		{swapped, next, nil, finish},
		{staged, foreground, nil, conflict},
		{swapped, foreground, nil, conflict},
		{swapped, respawned, nil, conflict},
	} {
		j := journal{PID: 123, From: "1.0.0", To: "1.1.0", Stage: c.stage}
		if got := decide(j, j.observe(c.hello, c.err)); got != c.want {
			t.Errorf("%s with %+v %v: got %d, want %d", c.stage, c.hello, c.err, got, c.want)
		}
	}
}

func TestRecover(t *testing.T) {
	for _, c := range []struct {
		name    string
		stage   stage
		peer    func(*scriptedPeer)
		ops     []string
		image   string
		pending bool
		err     bool
	}{
		// A swap died mid-rename: restore the files under the live daemon without stopping it.
		{"interrupted swap, previous daemon live", staged, func(*scriptedPeer) {}, []string{"cancel"}, "image.old", false, false},
		{"interrupted swap, service down", staged, func(p *scriptedPeer) { p.offline = true }, []string{"stop", "start"}, "image.old", false, false},
		{"swap done, previous daemon live", swapped, func(*scriptedPeer) {}, nil, "image", true, false},
		{"swap done, service down", swapped, func(p *scriptedPeer) { p.offline = true }, []string{"stop", "start"}, "image.old", false, false},
		{"swap done, new daemon live", swapped, func(p *scriptedPeer) { p.h = control.Hello{Mode: "service", Version: "1.1.0", PID: 456} }, nil, "image", false, false},
		{"foreground instance", swapped, func(p *scriptedPeer) { p.h.Mode = "foreground" }, nil, "image", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, p := pending(t, c.stage)
			c.peer(p)
			// An interrupt must neither read as a dead service nor stop a rollback halfway.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			found, err := u.Recover(ctx)
			if !found || (err != nil) != c.err {
				t.Fatal(found, err)
			}
			if !slices.Equal(p.ops, c.ops) || installed(t, u) != c.image || u.Pending() != c.pending {
				t.Fatal(p.ops, installed(t, u), u.Pending())
			}
			if !c.pending && exists(u.targets()[0]+".old") {
				t.Fatal("backup retained")
			}
		})
	}
}

func TestSystemPending(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "bin"), System: true}
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if s.Pending() {
		t.Fatal("pending without journal or backup")
	}
	if err := os.WriteFile(s.targets()[0]+".old", nil, 0600); err != nil {
		t.Fatal(err)
	}
	// The service cannot read the journal, so the backup alone reports pending,
	// while a lone backup gives recovery nothing to do and takes no lock.
	u := Upgrade{Store: s}
	if found, err := u.Recover(t.Context()); !s.Pending() || found || err != nil || exists(filepath.Join(s.state(), "upgrade.lock")) {
		t.Fatal(found, err)
	}
}

func TestResumeRestart(t *testing.T) {
	u, p := pending(t, swapped)
	p.refuse = true
	if u.Run(t.Context()) == nil || !u.Pending() {
		t.Fatal("refused restart discarded journal")
	}
	p.refuse = false
	p.cancel = true
	if u.Run(t.Context()) == nil || !u.Pending() {
		t.Fatal("cancelled restart discarded journal")
	}
	p.cancel = false
	p.misses = 2
	p.delays = 3
	if err := u.Run(t.Context()); err != nil || u.Pending() || p.posts != 3 {
		t.Fatal(err, p.posts)
	}
}

func TestOrphanRecovery(t *testing.T) {
	u, p := pending(t, swapped)
	p.offline = true
	if u.Run(t.Context()) == nil || u.Pending() {
		t.Fatal("offline upgrade must recover and report")
	}
	if !slices.Equal(p.ops, []string{"stop", "start"}) || installed(t, u) != "image.old" {
		t.Fatal(p.ops, installed(t, u))
	}
}

func TestHealthyAndFastCrashes(t *testing.T) {
	u, _ := pending(t, swapped)
	Healthy(u.Dir, "1.0.0")
	if !u.Pending() {
		t.Fatal("old daemon removed pending swap")
	}
	Healthy(u.Dir, u.Version)
	if u.Pending() || exists(u.targets()[0]+".old") {
		t.Fatal("healthy backup retained")
	}
	for _, s := range []stage{swapped, staged} {
		u, _ = pending(t, s)
		if !RestoreFailed(u.Dir) || RestoreFailed(u.Dir) || u.Pending() || installed(t, u) != "image.old" {
			t.Fatal("crash recovery", s)
		}
	}
}

func TestFailedSwapKeepsLiveDaemon(t *testing.T) {
	u, p := pending(t, swapped)
	bin := u.targets()[0]
	if err := os.Remove(bin + ".old"); err != nil {
		t.Fatal(err)
	}
	j := journal{PID: p.h.PID, From: p.h.Version, To: u.Version, Stage: staged}
	// Simulate loss of the staged image between validation and rename.
	if u.swap(t.Context(), []string{bin}, j) == nil || u.Pending() {
		t.Fatal("swap was not rolled back")
	}
	if !slices.Equal(p.ops, []string{"cancel"}) || installed(t, u) != "image" {
		t.Fatal(p.ops, installed(t, u))
	}
}
