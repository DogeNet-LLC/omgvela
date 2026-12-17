//go:build !windows

package service

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/scrub"
)

// Executables are the files a service install copies side by side and an
// upgrade replaces. The first runs the daemon.
var Executables = []string{"omgvela"}

// run invokes a supervisor command. A failure carries the command's own output.
func run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s failed: %w: %s", name, err, (scrub.Redactor{}).Redact(strings.TrimSpace(string(out))))
	}
	return strings.TrimSpace(string(out)), nil
}
