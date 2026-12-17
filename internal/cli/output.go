package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/DogeNet-LLC/omgvela/internal/control"
)

func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return -1
		}
		return r
	}, ansi.Strip(s))
}

func cell(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

func (e Env) paint(s, kind string) string {
	if !e.Styled || !e.Color {
		return s
	}
	color := map[string]lipgloss.AdaptiveColor{
		"accent": {Light: "#0969DA", Dark: "#58C7F3"},
		"ok":     {Light: "#1A7F37", Dark: "#3FB950"},
		"warn":   {Light: "#9A6700", Dark: "#D29922"},
		"fail":   {Light: "#CF222E", Dark: "#F85149"},
		"skip":   {Light: "#656D76", Dark: "#8B949E"},
	}[kind]
	return lipgloss.NewStyle().Bold(kind == "accent").Foreground(color).Render(s)
}

func (e Env) line(s string) { fmt.Fprintln(e.Out, ansi.Wrap(s, e.Width, "")) }

func fileSize(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f KB", float64(n)/1024)
}

func age(d time.Duration) string {
	d = max(0, d)
	if d >= 24*time.Hour {
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	}
	if d >= time.Hour {
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	}
	if d >= time.Minute {
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

func label(v control.Endpoint) string {
	s := safe(v.Label)
	if s == "" {
		s = safe(v.ID)
	}
	if v.Private {
		return "◆ " + s
	}
	return s
}

// report prints the daemon's status as JSON, as a card on a terminal, or as one line.
func (e Env) report(ctx context.Context, h control.Hello, st control.Status, asJSON bool) {
	switch {
	case asJSON:
		e.print(st)
	case e.Styled:
		e.card(ctx, h, st)
	default:
		fmt.Fprintf(e.Out, "Vela %s  %s  %s  active=%d  endpoints=%v\n", h.Version, h.Mode, st.BaseURL, st.Active, st.Primaries)
	}
}

func (e Env) card(ctx context.Context, h control.Hello, s control.Status) {
	c := e.Cat
	eps, _ := e.Client.Endpoints(ctx)
	state := e.paint("● "+c.Chrome.Connected, "ok")
	if s.Primaries == [3]string{} {
		state = e.paint("○ "+c.Chrome.Waiting, "warn")
	}
	mode := c.Chrome.ModeService
	if h.Mode == control.ModeForeground {
		mode = c.Chrome.ModeForeground
	}
	left := e.paint("◈ Vela "+safe(h.Version), "accent") + "  " + state
	right := fmt.Sprintf("%s · PID %d · %s %s", mode, h.PID, c.Service.Uptime, age(time.Since(h.StartedAt)))
	e.line(left + strings.Repeat(" ", max(1, e.Width-ansi.StringWidth(left+right))) + right)
	row := func(k, v string) { e.line("  " + e.paint(cell(k, 12), "accent") + v) }
	row(c.CLI.LblAddress, safe(s.BaseURL))
	success := "—"
	if s.Total > 0 {
		success = fmt.Sprintf("%.1f%%", 100-100*float64(s.Failed)/float64(s.Total))
	}
	row(c.CLI.LblRequests, fmt.Sprintf(c.CLI.RequestsF, s.Active, s.Tunnels, s.Total, success))
	name := c.CLI.LblRoutes
	for i, id := range s.Primaries {
		v := safe(id)
		if id == "" {
			v = c.Overview.NoRoute
		} else {
			for _, ep := range eps {
				if ep.ID == id {
					est := ep.Estimate[i]
					t := fmt.Sprintf("%d ms", est)
					if est >= 1000 {
						t = fmt.Sprintf("%.1f s", float64(est)/1000)
					}
					v = cell(label(ep), 24) + t
					break
				}
			}
		}
		row(name, string("SML"[i])+"  "+v)
		name = ""
	}
	k := c.Verification(string(s.Key.Verification))
	if s.Key.State == control.KeyUnset {
		k = c.Settings.KeyUnset
	} else if s.Key.Verification == control.Accepted {
		k += " · " + fmt.Sprintf(c.Settings.KeyAcceptedF, s.Key.PrivateEndpoints)
	}
	row(c.CLI.LblKey, safe(k))
	row(c.CLI.LblConfig, fmt.Sprintf("r%d · %s", s.Revision, fmt.Sprintf(c.Common.AgoF, age(time.Duration(s.Age)*time.Second))))
}

func ascii() bool {
	if os.Getenv("OMGVELA_ASCII") == "1" || os.Getenv("TERM") == "dumb" || os.Getenv("TERM") == "linux" {
		return true
	}
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if s := os.Getenv(k); s != "" {
			return !strings.Contains(strings.ReplaceAll(strings.ToLower(s), "-", ""), "utf8")
		}
	}
	return false
}

func (e Env) doctor(ctx context.Context, args []string) int {
	var asJSON bool
	if !parse(args, func(f *flag.FlagSet) { f.BoolVar(&asJSON, "json", false, "") }) {
		return e.usage("doctor")
	}
	r := e.Host.Doctor(ctx)
	c := e.Cat
	if asJSON {
		e.print(r)
	} else {
		glyph := map[string]string{"ok": "✓", "warn": "!", "fail": "✗", "skip": "○", "vela": "◈"}
		if ascii() {
			glyph = map[string]string{"ok": "+", "warn": "!", "fail": "x", "skip": "o", "vela": "*"}
		}
		e.line(e.paint(fmt.Sprintf("%s Vela doctor · %s %s · %s/%s", glyph["vela"], safe(string(r.Mode)), safe(r.Version), safe(r.OS), safe(r.Arch)), "accent"))
		group := ""
		for _, v := range r.Checks {
			if group != v.Group {
				group = v.Group
				e.line("")
				e.line(e.paint(c.DoctorGroup(group), "accent"))
			}
			e.line("  " + e.paint(glyph[v.Status], v.Status) + " " + cell(safe(c.DoctorTitle(v.ID)), 20) + "  " + safe(c.DoctorMessage(v.Code, v.Params)))
			if v.Fix != "" {
				e.line("      " + c.Diag.Fix + "  " + safe(v.Fix))
			}
		}
		e.line("")
		e.line(fmt.Sprintf(c.CLI.DoctorSummaryF, r.OK, r.Warn, r.Fail))
		if r.Warn+r.Fail == 0 {
			e.line(e.paint(c.CLI.DoctorAllGood, "ok"))
		}
	}
	if r.Fail > 0 {
		return 1
	}
	return 0
}
