package tui

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

var levels = []string{"info", "warn", "error", "debug"}

func langIndex(s string) int {
	return slices.Index(i18n.Locales[:], i18n.Locale(i18n.Canonical(s))) + 1
}

func language(i int) string {
	if i == 0 {
		return i18n.Auto
	}
	return string(i18n.Locales[i-1])
}

func (m *Model) language() string {
	if l, ok := i18n.Parse(m.Getenv("OMGVELA_LANG")); ok {
		return string(l)
	}
	if m.preview != "" {
		return m.preview
	}
	return i18n.Canonical(val(m.status.Settings.Language))
}

func (m *Model) logLevel() string {
	if m.level != "" {
		return m.level
	}
	return levels[max(0, slices.Index(levels, val(m.status.Settings.LogLevel)))]
}

func (m *Model) locked() bool { _, ok := i18n.Parse(m.Getenv("OMGVELA_LANG")); return ok }

// settingRow is one line of the settings tab and what its keys do.
type settingRow struct {
	label, value, note, group string
	help, cli                 string // the side card on wide screens
	locked                    string // why no key changes this row
	step                      func(dir int)
	enter                     func() tea.Cmd
	toggle                    bool // space works like enter
	clip                      bool // cut the note to one line instead of wrapping it
}

func (m *Model) settingRows() []settingRow {
	c, p, k := m.cat.Settings, m.status.Settings, m.status.Key
	lang, langNote, locked := c.LangAuto, "", ""
	if l, ok := i18n.Parse(m.language()); ok {
		lang = l.Endonym()
	}
	if m.locked() {
		locked = fmt.Sprintf(c.LangLockedF, "OMGVELA_LANG")
		langNote = locked
	} else if m.preview != "" {
		langNote = c.LangPreview
	}
	key, verification := c.KeyUnset, ""
	if k.State == control.KeyFile || k.State == control.KeyEnvironment {
		key = "•••••••• " + choose(k.State == control.KeyFile, c.KeySaved, c.KeyEnv)
		switch k.Verification {
		case control.Accepted:
			verification = "✓ " + fmt.Sprintf(c.KeyAcceptedF, k.PrivateEndpoints)
		case control.Rejected:
			verification = "✗ " + c.KeyRejected
		default:
			verification = c.KeyUnverified
		}
	}
	if m.now().Before(m.verifyUntil) {
		verification = m.spinner(m.frameID) + " " + c.KeyVerifying
	}
	port, lan, extras := strconv.Itoa(val(p.Listen).Port), val(p.LAN), val(p.Endpoints)
	proxy := c.ProxyDirect
	if val(p.UpstreamProxy) == "env" {
		proxy = c.ProxyEnv
	} else if val(p.UpstreamProxy) != "" {
		proxy = c.ProxySet
	}
	set := m.apply
	edit := func(f field, value string) func() tea.Cmd {
		return func() tea.Cmd { m.edit(f, value); return nil }
	}
	rows := []settingRow{{
		label: c.Language, value: lang, note: langNote, group: c.GroupGeneral,
		help: c.LangAuto, cli: "omgvela config set language " + m.language(), locked: locked,
		step:  func(dir int) { m.preview = language(next(langIndex(m.language()), 7, dir)); m.locale() },
		enter: func() tea.Cmd { l := m.language(); return set(control.Patch{Language: &l}) },
	}, {
		label: c.Port, value: port, note: "✓ " + c.PortListening,
		help: c.PortPrivileged, cli: "omgvela config set listen.port " + port,
		enter: edit(field{label: c.Port, port: true, save: m.savePort}, port),
	}, {
		label: c.LAN, value: choose(lan, "[● "+m.cat.Common.On+"]", "[○ "+m.cat.Common.Off+"]"), note: choose(lan, c.LANOpen, c.LANLoopback),
		help: m.cat.Modal.LANBody, cli: "omgvela config set lan " + strconv.FormatBool(!lan), toggle: true,
		enter: func() tea.Cmd {
			if lan {
				return m.setLAN(false)
			}
			d := m.cat.Modal
			m.ask(d.LANTitle, func() string { return d.LANBody }, d.LANConfirm, func() tea.Cmd { return m.setLAN(true) })
			return nil
		},
	}, {
		label: c.APIKey, value: key, note: verification, group: c.GroupAccount,
		help: c.KeyHint, cli: "omgvela key set --stdin",
		enter: func() tea.Cmd {
			if k.State == control.KeyEnvironment {
				m.toast(c.KeyEnvLocked)
				return nil
			}
			m.edit(field{label: c.APIKey, hint: c.KeyHint, masked: true, save: m.saveKey}, "")
			return nil
		},
	}, {
		label: c.Extra, value: choose(len(extras) == 0, c.ExtraNone, fmt.Sprintf(c.ExtraCountF, len(extras))), note: clean(strings.Join(extras, ", ")), group: c.GroupNetwork,
		help: c.ExtraHint, cli: "omgvela config set endpoints <https://…>", clip: true,
		enter: edit(field{label: c.Extra, hint: c.ExtraHint, save: m.saveExtras}, clean(strings.Join(extras, ","))),
	}, {
		label: c.Proxy, value: proxy, note: c.ProxyHint,
		help: c.ProxyHint, cli: "omgvela config set upstream.proxy env",
		enter: edit(field{label: c.Proxy, hint: c.ProxyHint, masked: true, save: m.saveProxy}, ""),
	}, {
		label: c.LogLevel, value: m.logLevel(),
		help: strings.Join(levels, " · "), cli: "omgvela config set log.level " + m.logLevel(),
		step:  func(dir int) { m.level = levels[next(slices.Index(levels, m.logLevel()), 4, dir)] },
		enter: func() tea.Cmd { l := m.logLevel(); return set(control.Patch{LogLevel: &l}) },
	}}
	if locked != "" {
		rows[0].step = nil
	}
	return rows
}

func (m *Model) settingKey(k string) tea.Cmd {
	r := m.settingRows()[m.row]
	switch {
	case r.locked != "":
		m.toast(r.locked)
	case k == "left" || k == "right":
		if r.step != nil {
			r.step(choose(k == "left", -1, 1))
		}
	case k == "enter" || k == " " && r.toggle:
		return r.enter()
	}
	return nil
}

func (m *Model) setLAN(on bool) tea.Cmd { return m.apply(control.Patch{LAN: &on}) }

// field is a setting edited as text in a popup.
type field struct {
	label, hint  string
	masked, port bool
	save         func(string) (tea.Cmd, string) // the command, or why the value is refused
}

func (m *Model) edit(f field, value string) {
	p := &modal{}
	seq := 0 // drops port checks for values typed over since
	check := func() tea.Cmd {
		seq++
		port, _ := strconv.Atoi(value)
		if port < 1 || port > 65535 || port == val(m.status.Settings.Listen).Port {
			p.note = m.portText(port, nil)
			return nil
		}
		mine := seq
		return checkPort(m.ctx, port, val(m.status.Settings.LAN), m.CheckPort, func(err error) {
			if mine == seq {
				p.note = m.portText(port, err)
			}
		})
	}
	p.view = func(inner int) (string, []string) {
		v := value
		if f.masked {
			v = strings.Repeat(m.g("•"), utf8.RuneCountInString(v))
		}
		v = ansi.Cut(v, max(0, width(v)-inner+2), width(v))
		body := append([]string{v + "▏", ""}, wrap(f.hint, inner)...)
		if p.note != "" {
			body = append(body, wrap(p.note, inner)...)
		}
		return f.label, append(body, "", cell(m.cat.Modal.InputHint, inner, true))
	}
	p.key = func(v tea.KeyMsg) tea.Cmd {
		switch v.String() {
		case "enter":
			seq++
			cmd, refused := f.save(strings.TrimSpace(value))
			if refused != "" {
				p.note = refused
			}
			return cmd
		case "backspace":
			value = backspace(value)
		case "ctrl+u":
			value = ""
		default:
			s := typeText(value, v, 8192)
			if f.port && (len(s) > 5 || strings.Trim(s, "0123456789") != "") {
				return nil
			}
			value = s
		}
		p.note = ""
		if f.port {
			return check()
		}
		return nil
	}
	if f.port {
		p.note = m.portText(val(m.status.Settings.Listen).Port, nil)
	}
	m.modal = p
}

func (m *Model) portText(port int, err error) string {
	c := m.cat.Settings
	switch {
	case port < 1 || port > 65535:
		return c.PortInvalid
	case port == val(m.status.Settings.Listen).Port:
		return "✓ " + c.PortListening
	case err != nil:
		return "✗ " + c.PortInUse
	case port < 1024:
		return "✓ " + c.PortFree + " · " + c.PortPrivileged
	default:
		return "✓ " + c.PortFree
	}
}

func (m *Model) savePort(s string) (tea.Cmd, string) {
	n, _ := strconv.Atoi(s)
	if n < 1 || n > 65535 {
		return nil, m.cat.Settings.PortInvalid
	}
	return m.apply(control.Patch{Listen: &control.Listen{Port: n}}), ""
}

func (m *Model) setKey(path, key string) tea.Cmd {
	return m.send(path, func(ctx context.Context, c control.Client) error { return c.SetKey(ctx, key) })
}

// saveKey closes the popup at once; an empty key asks to clear the saved one.
func (m *Model) saveKey(s string) (tea.Cmd, string) {
	m.close()
	if s == "" {
		c := m.cat.Modal
		m.ask(c.ClearKeyTitle, func() string { return c.ClearKeyBody }, "", func() tea.Cmd { return m.setKey("key.clear", "") })
		return nil, ""
	}
	return m.setKey("key", s), ""
}

func (m *Model) saveProxy(s string) (tea.Cmd, string) {
	if s != "" && s != "env" {
		u, err := url.Parse(s)
		if err != nil || !slices.Contains([]string{"http", "socks5", "socks5h"}, u.Scheme) || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
			return nil, m.cat.Settings.ProxyInvalid
		}
	}
	return m.apply(control.Patch{UpstreamProxy: &s}), ""
}

func (m *Model) saveExtras(s string) (tea.Cmd, string) {
	list := []string{}
	if s != "" {
		for i, token := range strings.Split(s, ",") {
			x := strings.TrimSpace(token)
			u, e := url.Parse(x)
			if i >= 32 || e != nil || u.Scheme != "https" || !strings.Contains(u.Hostname(), ".") || u.User != nil || u.Path != "" || strings.ContainsAny(x, "?#") {
				return nil, fmt.Sprintf(m.cat.Settings.ExtraInvalidF, fmt.Sprintf("#%d", i+1))
			}
			list = append(list, x)
		}
	}
	return m.apply(control.Patch{Endpoints: &list}), ""
}

func (m *Model) settings(w, h int) []string {
	rows := m.settingRows()
	lw := 12
	for _, r := range rows {
		lw = max(lw, width(r.label))
	}
	lw = min(lw, 24)
	left := min(96, w)
	if m.wide() {
		left = min(left, w-48)
	}
	var out []string
	for i, r := range rows {
		if r.group != "" {
			if i > 0 && w >= 72 {
				out = append(out, "")
			}
			out = append(out, m.accent.Render(" "+r.group))
		}
		y := m.top + len(out)
		x := lw + 4
		v := r.value
		row := m.clickRow(i)
		// Arrows and switches act on their row without opening it.
		send := func(k string) func() tea.Cmd {
			return func() tea.Cmd {
				if m.row != i {
					m.revert()
				}
				m.row = i
				return m.settingKey(k)
			}
		}
		if r.step != nil {
			v = "◀ " + v + " ▶"
			end := x + width(v) - 1
			m.zone(0, y, x, row)
			m.zone(x, y, 1, send("left"))
			m.zone(x+1, y, end-x-1, row)
			m.zone(end, y, 1, send("right"))
			m.zone(end+1, y, left-end-1, row)
		} else if r.toggle {
			m.zone(0, y, x, row)
			m.zone(x, y, width(v), send(" "))
			m.zone(x+width(v), y, left-x-width(v), row)
		} else {
			m.zone(0, y, left, row)
		}
		line := fit(r.label, lw) + "  " + fit(m.g(v), max(23, width(v))) + "  "
		indent := x
		if w >= 72 {
			indent = width(line) + 2
		}
		var more []string
		if r.note != "" {
			if r.clip {
				more = []string{fit(r.note, left-indent)}
			} else {
				more = wrap(r.note, left-indent)
			}
			if w >= 72 && len(more) > 0 {
				line += m.muted.Render(more[0])
				more = more[1:]
			}
		}
		out = append(out, m.rowLine(fit(line, left-2), i == m.row))
		for _, s := range more {
			m.zone(0, m.top+len(out), left, row)
			out = append(out, spaces(indent)+m.muted.Render(s))
		}
	}
	if m.wide() {
		r, rw := rows[m.row], w-left-1
		body := append(wrap(r.help, rw-4), "")
		body = append(body, wrap(r.cli, rw-4)...)
		out = beside(out, m.card(r.label, rw, body...), left)
	}
	return out
}
