package app

import (
	"path/filepath"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/scrub"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

func redactMessages(red scrub.Redactor, messages map[string]string) map[string]string {
	if len(messages) == 0 {
		return nil
	}
	out := make(map[string]string, len(messages))
	for lang, msg := range messages {
		out[red.Redact(lang)] = red.Redact(msg)
	}
	return out
}

// The daemon loop owns the reminder. Keep the cooldown across service restarts.
type reminder struct {
	path string
	last time.Time
}

func newReminder(dir string) reminder {
	r := reminder{path: filepath.Join(dir, "update-reminder")}
	if data, err := settings.Read(r.path); err == nil {
		r.last, _ = time.Parse(time.RFC3339Nano, string(data))
	}
	return r
}

func (r *reminder) due(now time.Time) bool {
	if now.Sub(r.last) < 24*time.Hour {
		return false
	}
	r.last = now
	_ = settings.Write(r.path, []byte(now.UTC().Format(time.RFC3339Nano)))
	return true
}
