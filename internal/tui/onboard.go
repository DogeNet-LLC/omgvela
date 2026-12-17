package tui

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

type OnboardHooks struct {
	CheckPort func(port int, lan bool) error                         // a nil error means the port is free
	VerifyKey func(ctx context.Context, key string) control.KeyState // ephemeral; nothing persisted
	Save      func(p control.Patch, key string) error                // offline: files; online: PATCH settings + PUT key
	Install   func(ctx context.Context) (control.Hello, error)       // install + start the service, wait for Hello
}

type OnboardOptions struct {
	Detected i18n.Locale
	Current  control.Patch // defaults, or live settings for `setup`
	Key      control.KeyState
	Service  control.ServiceInfo
	Hello    *control.Hello // non-nil when a daemon is already running (`setup`)
	Hooks    OnboardHooks
	Getenv   func(string) string
}

type OnboardResult struct {
	Done, Aborted bool // Aborted = ctrl+c before anything was saved
	Service       bool
	Hello         control.Hello // valid when Service
	Language      string
}

type wizard struct {
	OnboardOptions
	theme
	ctx                                       context.Context
	result                                    OnboardResult
	cat                                       *i18n.Catalog
	phase                                     phase
	step, index, w, h, seq, busyPort, frameID int
	keyFocus, service, saved, free            bool
	port, key, note, cause                    string
	suggested                                 int
}

type phase int

const (
	editing  phase = iota
	skipping       // asking whether to skip setup
	verifying
	committing // showing the key verdict before saving
	saving
	installing
	saveFailed
	installFailed
)

func (p phase) waiting() bool { return p >= verifying && p <= installing }

type saveMsg struct{ err error }

type installMsg struct {
	h   control.Hello
	err error
}

type commitMsg struct{}

func newWizard(ctx context.Context, o OnboardOptions) *wizard {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	m := &wizard{
		OnboardOptions: o, theme: newTheme(o.Getenv),
		ctx: ctx, step: 1,
		index: langIndex(val(o.Current.Language)), service: o.Service.Supported && o.Hello == nil,
		w: 80, h: 24,
	}
	m.preview()
	port := val(o.Current.Listen).Port
	if port == 0 {
		port = 22333
	}
	if o.Hello == nil {
		for i := port; i <= min(port+19, 65535); i++ {
			if o.Hooks.CheckPort(i, val(o.Current.LAN)) == nil {
				port = i
				break
			}
			m.busyPort = port
		}
	}
	m.port = strconv.Itoa(port)
	m.free = m.busyPort != port
	if m.free {
		m.suggested = port
	}
	return m
}

func RunOnboarding(ctx context.Context, o OnboardOptions) (OnboardResult, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	m := newWizard(ctx, o)
	_, e := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx)).Run()
	m.key = ""
	return m.result, e
}

func (m *wizard) preview() {
	l := m.Detected
	if m.index != 0 {
		l = i18n.Locales[m.index-1]
	}
	m.cat = i18n.For(l)
}

func (m *wizard) Init() tea.Cmd { return nil }

func (m *wizard) finish() tea.Cmd {
	m.result.Done = true
	m.result.Language = language(m.index)
	m.key = ""
	return tea.Quit
}

func (m *wizard) save() tea.Cmd {
	if m.phase == skipping {
		// Skipping keeps the defaults: no service, no key, a free port.
		m.service, m.key = false, ""
		if n, _ := strconv.Atoi(m.port); !m.free || n < 1 || n > 65535 {
			if m.suggested == 0 {
				// No free default was found. Let the user choose a port.
				m.phase, m.keyFocus, m.step = editing, false, 3
				return nil
			}
			m.port, m.free = strconv.Itoa(m.suggested), true
		}
	}
	lang := language(m.index)
	n, _ := strconv.Atoi(m.port)
	m.phase, m.cause = saving, ""
	p := control.Patch{Language: &lang, Listen: &control.Listen{Port: n}}
	key := m.key
	return func() tea.Msg { return saveMsg{m.Hooks.Save(p, key)} }
}

func (m *wizard) install() tea.Cmd {
	m.phase, m.cause = installing, ""
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
		defer cancel()
		h, e := m.Hooks.Install(ctx)
		return installMsg{h, e}
	}
}

func (m *wizard) verify() tea.Cmd {
	m.phase = verifying
	key := m.key
	return func() tea.Msg {
		ctx, stop := context.WithTimeout(m.ctx, 8*time.Second)
		defer stop()
		return m.Hooks.VerifyKey(ctx, key)
	}
}

func (m *wizard) failure(err error, fallback string) string {
	cause := strings.TrimSpace(clean(err.Error()))
	if m.key != "" {
		cause = strings.ReplaceAll(cause, m.key, "••••")
	}
	if cause == "" {
		return fallback
	}
	return cause
}

func (m *wizard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	was := m.phase.waiting()
	var cmd tea.Cmd
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = v.Width, v.Height
	case spinMsg:
		m.frameID++
		was = false
	case apply:
		v()
	case saveMsg:
		if v.err != nil {
			m.phase = saveFailed
			m.cause = m.failure(v.err, m.cat.Err.Refused)
		} else {
			m.key = ""
			m.saved = true
			if m.service && m.Hello == nil {
				cmd = m.install()
			} else {
				cmd = m.finish()
			}
		}
	case installMsg:
		if v.err != nil {
			m.phase = installFailed
			m.cause = m.failure(v.err, m.cat.Err.Control)
		} else {
			m.result.Hello = v.h
			m.result.Service = true
			cmd = m.finish()
		}
	case control.KeyState:
		m.phase = committing
		switch v.Verification {
		case control.Rejected:
			m.note = m.cat.Onboard.KeyRejected
			m.phase = editing
		case control.Accepted:
			m.note = "✓ " + fmt.Sprintf(m.cat.Settings.KeyAcceptedF, v.PrivateEndpoints)
		default:
			m.note = m.cat.Onboard.KeyDeferred
		}
		if m.phase == committing {
			cmd = tea.Tick(600*time.Millisecond, func(time.Time) tea.Msg { return commitMsg{} })
		}
	case commitMsg:
		cmd = m.save()
	case tea.KeyMsg:
		cmd = m.handleKey(v)
	}
	if !was && m.phase.waiting() && !m.result.Done {
		cmd = tea.Batch(cmd, tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return spinMsg{} }))
	}
	return m, cmd
}

func (m *wizard) handleKey(v tea.KeyMsg) tea.Cmd {
	k := v.String()
	if k == "ctrl+c" {
		m.key = ""
		m.result.Aborted = !m.saved
		return tea.Quit
	}
	if m.phase.waiting() {
		return nil
	}
	switch m.phase {
	case saveFailed, installFailed:
		switch {
		case k == "esc":
			m.phase, m.cause, m.note = editing, "", ""
		case k == "r" && m.phase == saveFailed:
			return m.save()
		case k == "r":
			return m.install()
		case k == "f" && m.phase == installFailed:
			return m.finish()
		}
		return nil
	case skipping:
		if k == "y" {
			return m.save()
		}
		if k == "n" || k == "esc" {
			m.phase = editing
		}
		return nil
	}
	if k == "esc" {
		m.note = ""
		if m.keyFocus {
			m.keyFocus = false
			m.key = ""
		} else if m.step == 1 {
			m.phase = skipping
		} else {
			m.step--
		}
		return nil
	}
	switch m.step {
	case 1:
		switch k {
		case "up", "k":
			m.index = max(0, m.index-1)
		case "down", "j":
			m.index = min(6, m.index+1)
		case "enter":
			m.step++
		}
		m.preview()
	case 2:
		if k == "enter" {
			m.step++
		} else if m.Service.Supported && m.Hello == nil && (k == "up" || k == "down" || k == "j" || k == "k") {
			m.service = !m.service
		}
	case 3:
		m.note = ""
		if k == "tab" || k == "shift+tab" {
			m.keyFocus = !m.keyFocus
			return nil
		}
		if k == "enter" {
			if !m.free {
				m.keyFocus = false
				return nil
			}
			if !m.keyFocus {
				m.keyFocus = true
				return nil
			}
			if m.key == "" {
				return m.save()
			}
			return m.verify()
		}
		if m.keyFocus {
			if m.Key.State == control.KeyEnvironment {
				return nil
			}
			if k == "backspace" {
				m.key = backspace(m.key)
			} else if k == "ctrl+u" {
				m.key = ""
			} else {
				m.key = typeText(m.key, v, 8192)
			}
			return nil
		}
		s := typeText(m.port, v, 5)
		if k == "backspace" {
			s = backspace(m.port)
		} else if k == "ctrl+u" {
			s = ""
		}
		if strings.Trim(s, "0123456789") != "" || s == m.port {
			return nil
		}
		m.port = s
		m.seq++
		m.busyPort = 0
		m.free = false
		n, _ := strconv.Atoi(s)
		if n > 0 && n <= 65535 {
			if m.Hello != nil && val(m.Current.Listen).Port == n {
				m.free = true
				return nil
			}
			seq := m.seq
			return checkPort(m.ctx, n, val(m.Current.LAN), m.Hooks.CheckPort, func(err error) {
				if seq == m.seq {
					m.free = err == nil
				}
			})
		}
	}
	return nil
}

func (t theme) stepLine(c *i18n.Catalog, n, w int) string {
	return spread(t.accent.Render(t.g("◈ Vela")), fmt.Sprintf(c.Onboard.StepF, n, 4)+"  "+t.g(strings.Repeat("●", n)+strings.Repeat("○", 4-n)), w)
}

func (m *wizard) View() string {
	w := max(20, m.w-1)
	if m.w < 60 || m.h < 16 {
		return m.tooSmall(m.cat.Common.TooSmallF, min(w, m.w), m.h)
	}
	c, s := m.cat.Onboard, m.cat.Settings
	inner := min(86, w-6)
	out := []string{m.stepLine(m.cat, m.step, inner)}
	compactLanguages := m.step == 1 && m.h <= 20
	if !compactLanguages {
		out = append(out, "")
	}
	hints := []string{c.HintContinue, c.HintChoose, c.HintBack, c.HintQuit}
	mark := func(b bool, v string) string {
		if b {
			return m.selectLine(m.g("▸ ") + v)
		}
		return "  " + v
	}
	switch m.step {
	case 1:
		out = append(out, m.accent.Render(c.Welcome))
		out = append(out, wrap(c.Tagline, inner)...)
		if m.phase == skipping {
			out = append(out, "")
			out = append(out, wrap(c.SkipConfirm, inner)...)
			hints = []string{"[y] " + m.cat.Common.Yes, "[n] " + m.cat.Common.No, c.HintQuit}
			break
		}
		if compactLanguages {
			out = append(out, c.LangPrompt)
		} else {
			out = append(out, "", c.LangPrompt, "")
		}
		for i := 0; i < 7; i++ {
			label := fmt.Sprintf(c.LangAutoF, m.Detected.Endonym())
			if i != 0 {
				label = i18n.Locales[i-1].Endonym()
			}
			out = append(out, mark(i == m.index, label))
		}
		hints[2] = c.HintSkip
	case 2:
		out = append(out, c.ModePrompt, "")
		if m.Hello != nil {
			out = append(out, choose(m.Hello.Mode == control.ModeService, c.ModeRunningService, c.ModeRunningForeground))
			break
		}
		desc := c.ModeServiceDesc
		title := spread(c.ModeService, m.cat.Common.Recommended, inner-6)
		if !m.Service.Supported {
			why := map[string]string{"root": c.WhyRoot, "container": c.WhyContainer, "no_systemd": c.WhyNoSystemd}[m.Service.Why]
			desc = fmt.Sprintf(c.ModeUnavailableF, why)
			title = m.faint.Render(c.ModeService)
		}
		out = append(out, m.card("", inner, append([]string{mark(m.service, title)}, wrap(desc, inner-4)...)...)...)
		out = append(out, m.card("", inner, append([]string{mark(!m.service, c.ModeForeground)}, wrap(c.ModeForegroundDesc, inner-4)...)...)...)
	case 3:
		hints[1] = c.HintNextField
		state := choose(m.free, "✓ "+s.PortFree, "✗ "+s.PortInUse)
		if n, _ := strconv.Atoi(m.port); n < 1 || n > 65535 {
			state = s.PortInvalid
		} else if m.Hello != nil && n == val(m.Current.Listen).Port {
			state = "✓ " + s.PortListening
		}
		out = append(out, c.PortPrompt, mark(!m.keyFocus, fit(m.port, 20)+state))
		if m.busyPort > 0 && m.free {
			n, _ := strconv.Atoi(m.port)
			out = append(out, fmt.Sprintf(c.PortBusyF, m.busyPort, n))
		}
		key := strings.Repeat(m.g("•"), min(30, utf8.RuneCountInString(m.key)))
		if m.Key.State == control.KeyEnvironment {
			key = s.KeyEnvLocked
		}
		out = append(out, "", c.KeyPrompt+"  · "+c.KeyOptional, mark(m.keyFocus, key), "")
		out = append(out, wrap(c.KeyExplain, inner)...)
		out = append(out, "", m.note)
	}
	switch m.phase {
	case verifying:
		out = append(out, m.spinner(m.frameID)+" "+s.KeyVerifying)
	case saving:
		out = append(out, m.spinner(m.frameID)+" "+c.Starting)
	case installing:
		out = append(out, m.spinner(m.frameID)+" "+c.Installing)
	case saveFailed:
		out = append(out[:1], "")
		out = append(out, wrap(fmt.Sprintf(c.SaveFailedF, m.cause), inner)...)
		hints = []string{"[r] " + c.Retry, c.HintBack}
	case installFailed:
		out = append(out[:1], "")
		out = append(out, wrap(fmt.Sprintf(c.InstallFailedF, m.cause), inner)...)
		hints = []string{"[f] " + c.UseForeground, "[r] " + c.Retry, c.HintBack}
	}
	footer := wrap(strings.Join(hints, " · "), inner)
	out = append(padTo(out, m.h-len(footer)-2), footer...)
	for i, v := range out {
		out[i] = spaces((w-inner)/2) + v
	}
	return m.frame(append([]string{""}, out...), w, m.h)
}

func (m *Model) probed() bool { return !m.status.Probe.FinishedAt.IsZero() }

func (m *Model) ready() bool {
	s := m.status
	id := s.Primaries[1]
	if s.Revision == 0 || id == "" {
		return false
	}
	ep := m.ep(id)
	return m.probed() || (!ep.LastProbe.IsZero() && ep.RTT > 0)
}

func (m *Model) slow() bool { return m.now().Sub(m.started) >= 20*time.Second }

var probePhases = []string{"ping", "upload", "sse"}

func (m *Model) probeNote(w int) string {
	p := m.status.Probe
	counts := ""
	if p.Total > 0 {
		counts = fmt.Sprintf("%d/%d", p.Completed, p.Total)
	}
	if m.probed() {
		if counts == "" && len(m.eps) > 0 {
			counts = fmt.Sprintf("%d/%d", len(m.eps), len(m.eps))
		}
		return counts
	}
	if !p.Active {
		return choose(p.Pending, m.cat.Endpoints.Queued, counts)
	}
	phase := clean(m.cat.Phase(p.Phase))
	if i := slices.Index(probePhases, p.Phase); i >= 0 {
		phase = fmt.Sprintf("%d/3 %s", i+1, phase)
	}
	start := cmp.Or(p.PhaseStartedAt, p.StartedAt, m.started)
	elapsed := max(0, int(m.now().Sub(start).Seconds()))
	pct := p.PhasePercent()
	tail := fmt.Sprintf(" %3d%%  %s · %ds", pct, counts, elapsed)
	if width(phase+tail)+21 > w {
		tail = fmt.Sprintf(" %d%% %s %ds", pct, counts, elapsed)
	}
	n := clamp(w-width(phase+tail)-1, 4, 20)
	return phase + " " + m.probeBar(pct, n) + tail
}

// Before the connection card appears, show what remains in the probe.
func (m *Model) probePipeline() string {
	p := m.status.Probe
	stage := slices.Index(probePhases, p.Phase)
	if !p.Active || stage < 0 {
		return m.probeBar(0, 20) + "  " + dur(m.now().Sub(m.started))
	}
	var labels []string
	for i, code := range probePhases {
		label := m.cat.Phase(code)
		switch {
		case i < stage:
			label = m.ok.Render(m.g("✓ ") + label)
		case i == stage:
			label = label + " " + m.probeBar(0, 12)
		default:
			label = m.muted.Render(label)
		}
		labels = append(labels, label)
	}
	return strings.Join(labels, m.g("  ·  "))
}

func (m *Model) welcome(w, h int) string {
	c, s := m.cat.Onboard, m.status
	inner := min(w, clamp(w-6, 73, 96))
	x := (w - inner) / 2
	ready, probed := m.ready(), m.probed()
	title := choose(ready, c.ReadyTitle, c.Welcome)
	out := []string{m.stepLine(m.cat, 4, inner), "", m.accent.Render(title), ""}
	if h >= 19 {
		out = append([]string{""}, out...)
	}
	labelWidth := max(width(c.StepConfig), width(c.StepProbe), width(c.StepRoute)) + 2
	step := func(label string, done bool, note string) {
		out = append(out, choose(done, m.ok.Render("✓"), m.spinner(m.frameID))+" "+fit(label, labelWidth)+note)
	}
	revision := ""
	if s.Revision > 0 {
		revision = fmt.Sprintf("r%d", s.Revision)
	}
	step(c.StepConfig, s.Revision > 0, revision)
	step(c.StepProbe, probed, m.probeNote(inner-labelWidth-2))
	route := ""
	if id := s.Primaries[1]; id != "" {
		best := m.ep(id)
		route = m.name(best)
		if best.RTT > 0 {
			route += fmt.Sprintf(" · %.0f ms", best.RTT)
		}
	}
	step(c.StepRoute, s.Primaries[1] != "", route)
	out = append(out, "")
	if ready {
		out = append(out, m.connection(inner, x, len(out), c.ReadyBody)...)
		k := m.cat.Keys
		first := c.HintOpen + " · c " + k.CopyURL
		second := "y " + k.CopySnippet + " · s " + k.NextSnippet
		hints := []string{first + " · " + second}
		if width(hints[0]) > inner {
			hints = []string{first, second}
		}
		if len(out)+len(hints) < h-1 {
			out = append(out, "")
		}
		out = append(out, hints...)
	} else {
		out = append(out, "  "+m.probePipeline(), "")
		if m.slow() {
			out = append(out, wrap(c.Slow, w-x)...)
		}
	}
	for i := range out {
		out[i] = spaces(x) + out[i]
	}
	return m.frame(append(padTo(out, h-1), spaces(x)+m.message), w, h)
}
