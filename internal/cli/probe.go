package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

type probeResult struct {
	Waited    bool               `json:"waited"`
	TimedOut  bool               `json:"timedOut"`
	Probe     control.ProbeState `json:"probe"`
	Endpoints []control.Endpoint `json:"endpoints"`
}

func (e Env) probe(ctx context.Context, args []string) int {
	var o struct {
		wait, async, json bool
		timeout           int
		endpoint          string
	}
	if !parse(args, func(f *flag.FlagSet) {
		f.BoolVar(&o.wait, "wait", false, "")
		f.BoolVar(&o.async, "async", false, "")
		f.IntVar(&o.timeout, "timeout", 240, "")
		f.BoolVar(&o.json, "json", false, "")
		f.Func("endpoint", "", func(id string) error {
			o.endpoint = id
			if id == "" {
				return flag.ErrHelp
			}
			return nil
		})
	}) || o.wait && o.async || o.timeout < 1 || o.timeout > 900 {
		return e.usage("probe")
	}
	if h, _ := e.Client.Hello(ctx); !h.Compatible() {
		return e.incompatible(h)
	}
	var r probeResult
	q := control.Probe{Scope: control.ProbeAll}
	matches := func(v control.Endpoint) bool { return o.endpoint == "" || v.ID == o.endpoint }
	if o.endpoint != "" {
		rows, err := e.Client.Endpoints(ctx)
		if err != nil {
			return e.fail(err)
		}
		if !slices.ContainsFunc(rows, matches) {
			fmt.Fprintln(e.Err, fmt.Sprintf(e.Cat.CLI.ProbeUnknownF, safe(o.endpoint)))
			return 1
		}
		q = control.Probe{Scope: control.ProbeEndpoint, ID: o.endpoint}
	}
	start := time.Now()
	err := e.Client.Probe(ctx, q)
	if errors.Is(err, control.HTTPError(429)) {
		if s, err := e.Client.Status(ctx); err == nil {
			fmt.Fprintln(e.Err, fmt.Sprintf(e.Cat.Endpoints.CooldownF, s.Probe.Cooldown))
			return 1
		}
	}
	if err != nil {
		return e.fail(err)
	}
	r.Waited = o.wait || e.Styled && !o.async
	if r.Waited {
		wait, stop := context.WithDeadline(ctx, start.Add(time.Duration(o.timeout)*time.Second))
		err = e.waitProbe(wait, start, &r)
		stop()
		if errors.Is(err, context.DeadlineExceeded) {
			r.TimedOut = true
			fmt.Fprintln(e.Err, fmt.Sprintf(e.Cat.CLI.ProbeTimeoutF, o.timeout))
		} else if err != nil {
			return e.fail(err)
		}
	} else if o.json {
		s, err := e.Client.Status(ctx)
		if err != nil {
			return e.fail(err)
		}
		r.Probe = s.Probe
	}
	if r.TimedOut && !o.json {
		return 6
	}
	rows, err := e.Client.Endpoints(ctx)
	if err != nil && !r.TimedOut {
		return e.fail(err)
	}
	r.Endpoints = make([]control.Endpoint, 0, len(rows))
	for _, v := range rows {
		if matches(v) {
			r.Endpoints = append(r.Endpoints, v)
		}
	}
	switch {
	case o.json:
		e.print(r)
	case !r.Waited && !e.Styled:
		// Stable protocol for existing shell scripts.
		fmt.Fprintln(e.Out, "Probe scheduled. Current measurements")
		for _, v := range r.Endpoints {
			fmt.Fprintf(e.Out, "%-20s %6.1f ms %6.2f Mbps %s\n", safe(v.Label), v.RTT, v.Upload, safe(string(v.Breaker)))
		}
	default:
		if r.Waited {
			e.line(e.paint("✓ "+fmt.Sprintf(e.Cat.CLI.ProbeFinishedF, age(time.Since(start))), "ok"))
		} else {
			e.line(e.Cat.Endpoints.Scheduled)
		}
		e.probeTable(r.Endpoints)
	}
	if r.TimedOut {
		return 6
	}
	return 0
}

func (e Env) waitProbe(ctx context.Context, start time.Time, r *probeResult) error {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	if e.Styled {
		defer fmt.Fprint(e.Err, "\r"+strings.Repeat(" ", max(0, e.Width-1))+"\r")
	}
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		s, err := e.Client.Status(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		r.Probe = s.Probe
		p := r.Probe
		if !p.Active && !p.Pending && p.FinishedAt.After(start) {
			return nil
		}
		if e.Styled {
			fmt.Fprint(e.Err, "\r"+e.probeLine(p, i, start))
		}
	}
}

func (e Env) probeLine(p control.ProbeState, frame int, start time.Time) string {
	spin, full, empty := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"), "█", "░"
	plain := ascii()
	if plain {
		spin, full, empty = []rune("|/-\\"), "=", "-"
	}
	start = cmp.Or(p.PhaseStartedAt, p.StartedAt, start)
	phase := safe(e.Cat.Phase(p.Phase))
	if !p.Active && p.Pending {
		phase = strings.TrimSuffix(e.Cat.Endpoints.Queued, "…")
	}
	head := fmt.Sprintf("%c %s", spin[frame%len(spin)], phase)
	pct := p.PhasePercent()
	tail := fmt.Sprintf(" %3d%%", pct)
	if p.Total > 0 {
		tail += fmt.Sprintf(" %d/%d", p.Completed, p.Total)
	}
	tail += " " + age(time.Since(start))
	w := max(1, e.Width-1)
	if n := min(20, w-ansi.StringWidth(head+tail)-1); n >= 5 {
		offset, filled := 0, max(1, (pct*n+50)/100)
		if pct == 0 {
			filled = 3
			offset = frame % (n - filled + 1)
		}
		bar := strings.Repeat(empty, offset) + strings.Repeat(full, filled) + strings.Repeat(empty, n-offset-filled)
		head += " " + e.paint(bar, "accent")
	}
	line := cell(head+tail, w)
	if plain {
		line = strings.ReplaceAll(line, "…", ".")
	}
	return line
}

func (e Env) probeTable(rows []control.Endpoint) {
	c := e.Cat.Endpoints
	w := []int{max(8, e.Width-55), 9, 7, 8, 8, 10, 5}
	line := func(v ...string) string {
		for i := range v {
			v[i] = cell(v[i], w[i])
		}
		return "  " + strings.TrimRight(strings.Join(v, " "), " ")
	}
	e.line(e.paint(line(c.ColEndpoint, c.ColRTT, "Mbps", c.ColStall, c.ColFail, c.ColState, c.ColPrimary), "accent"))
	for _, v := range rows {
		primary := ""
		if v.Primary != "" {
			primary = "★ " + safe(v.Primary)
		}
		state := e.paint(safe(e.Cat.Breaker(string(v.Breaker))), map[control.Breaker]string{control.BreakerClosed: "ok", control.BreakerOpen: "fail", control.BreakerHalfOpen: "warn"}[v.Breaker])
		e.line(line(label(v), fmt.Sprintf("%.0f ms", v.RTT), fmt.Sprintf("%.1f", v.Upload), fmt.Sprintf("%.1f%%", 100*v.Stall), fmt.Sprintf("%.1f%%", 100*v.Failures), state, primary))
	}
}
