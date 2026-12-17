package control

import (
	"context"
	"sync"
	"time"
)

// restarter waits for open connections to finish, then drains the daemon
// and exits with ExitUpgrade so its supervisor starts the new image.
type restarter struct {
	mu       sync.Mutex
	progress Progress
	cancel   context.CancelFunc // ends the current wait
}

// start replaces any waiting restart. It refuses once the daemon is draining.
func (r *restarter) start(opt Restart, l Lifecycle) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.progress.State == RestartDraining {
		return false
	}
	if r.cancel != nil {
		r.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	now := time.Now()
	deadline := now.Add(time.Duration(opt.Wait) * time.Second)
	r.progress = Progress{StartedAt: now, State: RestartWaiting, Deadline: deadline}
	go func() {
		defer cancel()
		r.run(ctx, deadline, opt.Timeout == Force, l)
	}()
	return true
}

func (r *restarter) run(ctx context.Context, deadline time.Time, force bool, l Lifecycle) {
	var idle bool
	for {
		if !pause(ctx) {
			return
		}
		if idle = l.Idle(); idle || !time.Now().Before(deadline) {
			break
		}
	}
	r.mu.Lock()
	if ctx.Err() != nil {
		r.mu.Unlock()
		return
	}
	if !idle && !force {
		r.progress.State = RestartCancelled
		r.mu.Unlock()
		return
	}
	r.progress.State = RestartDraining
	r.mu.Unlock()
	l.Drain()
	time.Sleep(50 * time.Millisecond)
	// A connection may have opened before the drain took hold; force exits regardless.
	for idle && !l.Idle() {
		if !pause(ctx) {
			return
		}
	}
	l.Exit(ExitUpgrade, 10*time.Second)
}

// pause waits one poll interval and reports whether ctx is still live.
func pause(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(50 * time.Millisecond):
		return true
	}
}

// abort cancels a waiting restart. It refuses once the daemon is draining.
func (r *restarter) abort() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.progress.State == RestartDraining {
		return false
	}
	if r.cancel != nil {
		r.cancel()
		r.progress.State = RestartCancelled
	}
	return true
}

func (r *restarter) state() Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.progress
}

// stop ends any wait, even a drain's, as the server closes.
func (r *restarter) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		r.cancel()
	}
}
