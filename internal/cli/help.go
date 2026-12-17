package cli

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

var commands = strings.Fields("run setup status doctor probe diagnostics version service upgrade config key selftest daemon help")
var names = strings.Fields("listen.port lan language endpoints log.level upstream.proxy")
var subs = map[string][]string{
	"service": strings.Fields("install uninstall start stop restart status"), "config": {"get", "set"},
	"key": {"set", "clear", "status"},
}

func distance(a, b string) int {
	x, y := []rune(a), []rune(b)
	if len(x) > len(y)+2 || len(y) > len(x)+2 {
		return 3
	}
	d := make([][]int, len(x)+1)
	for i := range d {
		d[i] = make([]int, len(y)+1)
		d[i][0] = i
		for j := 1; j <= len(y); j++ {
			if i == 0 {
				d[i][j] = j
				continue
			}
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(x)][len(y)]
}

func (e Env) unknown(word string, options []string) int {
	c := e.Cat.CLI
	best, n := "", min(3, utf8.RuneCountInString(word))
	for _, v := range options {
		if d := distance(word, v); d < n || d == n && v < best {
			best, n = v, d
		}
	}
	msg := fmt.Sprintf(c.UnknownCommandF, safe(word))
	if best != "" {
		msg += " " + fmt.Sprintf(c.DidYouMeanF, best)
	}
	fmt.Fprintln(e.Err, msg+"\n"+c.SeeHelp)
	return 2
}

func (e Env) usage(cmd string) int {
	msg := e.Cat.CLI.SeeHelp
	if cmd != "" {
		msg = fmt.Sprintf(e.Cat.CLI.UsageErrorF, cmd)
	}
	fmt.Fprintln(e.Err, msg)
	return 2
}

func (e Env) help(cmd string) int {
	c := e.Cat.CLI
	summaries := []string{
		c.CmdRun, c.CmdSetup,
		c.CmdStatus, c.CmdDoctor,
		c.CmdProbe, c.CmdDiagnostics,
		c.CmdVersion, c.CmdService,
		c.CmdUpgrade, c.CmdConfig,
		c.CmdKey, c.CmdSelftest,
		c.CmdDaemon, c.CmdHelp,
	}
	row := func(a, b string) { e.line("  " + e.paint(cell(a, 15), "accent") + b) }
	section := func(s string) { e.line(""); e.line(e.paint(s, "accent")) }
	if cmd == "" {
		e.line(e.paint("◈ Vela "+safe(e.Version), "accent") + " — " + c.Tagline)
		section(c.Usage)
		e.line("  omgvela [command] [flags]")
		for i, name := range commands[:11] {
			switch i {
			case 0:
				section(c.GroupRun)
				row("omgvela", c.CmdRoot)
			case 2:
				section(c.GroupInspect)
			case 7:
				section(c.GroupManage)
			case 9:
				section(c.GroupConfigure)
			}
			row(name, summaries[i])
		}
		e.line("")
		e.line(c.HelpMore)
		return 0
	}
	i := slices.Index(commands, cmd)
	if i < 0 {
		return e.unknown(cmd, commands)
	}
	e.line(e.paint("◈ Vela "+safe(e.Version), "accent") + " — " + summaries[i])
	section(c.Usage)
	usage := map[string]string{
		"config": "get [name] | set <name> <value>", "service": strings.Join(subs["service"], " | "),
		"key": "set [--stdin] | clear | status", "help": "[command]",
	}
	e.line(strings.TrimSpace("omgvela " + cmd + " " + usage[cmd]))
	if cmd == "config" {
		e.line("  " + strings.Join(names, "  "))
	}
	section(c.Flags)
	switch cmd {
	case "run", "daemon":
		row("--listen", c.FlagListen)
		row("--log-format", c.FlagLogFormat)
		row("--no-tui", c.FlagNoTUI)
		if cmd == "daemon" {
			row("--service", c.CmdDaemon)
		}
	case "status", "version", "doctor":
		row("--json", c.FlagJSON)
		if cmd == "status" {
			row("--quiet", c.FlagQuiet)
		}
	case "probe":
		row("--wait", c.FlagWait)
		row("--async", c.FlagAsync)
		row("--endpoint", c.FlagEndpoint)
		row("--timeout", c.FlagTimeout)
		row("--json", c.FlagJSON)
	case "diagnostics":
		row("-o", c.FlagOutput)
	case "service":
		row("--purge", c.FlagPurge)
	case "upgrade":
		row("--force", c.FlagForce)
		row("--wait", c.FlagWaitSeconds)
		row("--on-timeout", c.FlagOnTimeout)
	case "key":
		row("--stdin", c.FlagStdin)
	}
	row("--system", c.FlagSystem)
	row("-h, --help", c.CmdHelp)
	return 0
}
