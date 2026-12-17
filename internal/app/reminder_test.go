package app

import (
	"path/filepath"
	"testing"
	"time"
)

func TestReminderCooldown(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	now := time.Now()
	r := newReminder(dir)
	if !r.due(now) || r.due(now.Add(time.Hour)) {
		t.Fatal("first reminder")
	}
	r = newReminder(dir)
	if r.due(now.Add(23*time.Hour)) || !r.due(now.Add(24*time.Hour)) {
		t.Fatal("restart cooldown")
	}
}
