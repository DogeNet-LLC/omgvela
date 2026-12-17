// Package cli dispatches commands using only local protocol DTOs and app hooks.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

type RunOptions struct {
	Welcome           bool
	Service, NoTUI    bool
	Listen, LogFormat string
}

// Terminal is where a command reads its input and writes its output.
type Terminal struct {
	Cat      *i18n.Catalog
	In       io.Reader
	Out, Err io.Writer
	Styled   bool // stdout is a terminal
	Color    bool // Styled, NO_COLOR unset and TERM not dumb
	Width    int  // columns to lay output out for, at most 100
	TTY      bool // stdin and stdout are terminals
}

// Host does what cli cannot do over the local API: the app implements it.
type Host interface {
	FirstRun() bool // nothing is configured or installed yet
	Setup(context.Context) (int, error)
	Doctor(context.Context) control.DoctorReport
	ServiceInfo() control.ServiceInfo
	Service(control.ServiceOp) (string, error)
	Recover() (bool, error) // settles an interrupted upgrade; true when there was one
	Upgrade(force bool, r control.Restart) error
	Selftest() error
	Start(RunOptions) (int, error) // runs the daemon in this process until it exits; the caller reports an error
	Attach(control.Hello) error
}

type Env struct {
	Terminal
	Host            Host
	Client          control.Client
	Files           control.Config // the settings files, used when no daemon runs
	Version, Commit string
}

func (e Env) print(v any) { json.NewEncoder(e.Out).Encode(v) }

func (e Env) info() map[string]string {
	return map[string]string{"version": e.Version, "commit": e.Commit, "os": runtime.GOOS, "arch": runtime.GOARCH}
}

func (e Env) fail(err error) int {
	if err == nil {
		return 0
	}
	var status control.HTTPError
	var override control.OverrideError
	switch {
	case errors.As(err, &status):
		fmt.Fprintln(e.Err, e.Cat.HTTPError(int(status)))
	case errors.As(err, &override):
		fmt.Fprintln(e.Err, e.Cat.DoctorMessage("settings_override_invalid", map[string]string{"names": override.Name}))
	case errors.Is(err, control.ErrUnavailable):
		fmt.Fprintln(e.Err, e.Cat.Err.Unavailable)
	case errors.Is(err, control.ErrBusy):
		fmt.Fprintln(e.Err, e.Cat.Err.Busy)
	case errors.Is(err, control.ErrSettings):
		fmt.Fprintln(e.Err, e.Cat.Err.Settings)
	case errors.Is(err, control.ErrPermissions):
		fmt.Fprintln(e.Err, e.Cat.Err.Permissions)
	default:
		fmt.Fprintln(e.Err, safe(err.Error()))
	}
	return 1
}

func (e Env) ask(msg string) bool {
	fmt.Fprint(e.Err, msg+" [y/N] ")
	var ans string
	fmt.Fscanln(e.In, &ans)
	return strings.EqualFold(ans, "y")
}

// incompatible says that the running daemon h speaks a protocol this binary cannot.
func (e Env) incompatible(h control.Hello) int {
	fmt.Fprintln(e.Err, fmt.Sprintf(e.Cat.CLI.IncompatibleF, safe(h.Version)))
	return 4
}

// parse binds a command's flags and accepts no positional arguments.
func parse(args []string, bind func(*flag.FlagSet)) bool {
	f := flag.NewFlagSet("", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	if bind != nil {
		bind(f)
	}
	return f.Parse(args) == nil && f.NArg() == 0
}

func (o *RunOptions) bind(f *flag.FlagSet) {
	f.StringVar(&o.Listen, "listen", "", "")
	f.StringVar(&o.LogFormat, "log-format", "", "")
	f.BoolVar(&o.NoTUI, "no-tui", o.NoTUI, "")
}

func (o RunOptions) valid() bool {
	return o.LogFormat == "" || o.LogFormat == "json" || o.LogFormat == "text"
}

func (e Env) Run(ctx context.Context, args []string) int {
	command := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, args = args[0], args[1:]
	}
	switch {
	case command == "help" && len(args) > 1:
		return e.usage(command)
	case command == "help" && len(args) == 0:
		return e.help("")
	case command == "help" && args[0] != "-h" && args[0] != "--help":
		return e.help(args[0])
	case slices.Contains(args, "--help") || slices.Contains(args, "-h"):
		return e.help(command)
	case slices.Contains(strings.Fields("config key service"), command):
		return e.sub(ctx, command, args)
	}
	run, ok := map[string]func(Env, context.Context, []string) int{
		"": Env.launch, "run": Env.run, "daemon": Env.daemon, "setup": Env.setup,
		"status": Env.status, "doctor": Env.doctor, "probe": Env.probe, "diagnostics": Env.diagnostics,
		"version": Env.version, "upgrade": Env.upgrade, "selftest": Env.selftest,
	}[command]
	if !ok {
		return e.unknown(command, commands)
	}
	return run(e, ctx, args)
}

// launch is the bare command: it attaches to the running daemon, or runs one in this process.
func (e Env) launch(ctx context.Context, args []string) int {
	var o RunOptions
	var upgrade bool
	if !parse(args, func(f *flag.FlagSet) { o.bind(f); f.BoolVar(&upgrade, "upgrade", false, "") }) || !o.valid() {
		return e.usage("")
	}
	c := e.Cat.CLI
	interactive := e.TTY && !o.NoTUI
	h, err := e.Client.Hello(ctx)
	if err != nil {
		recovered, err := e.Host.Recover()
		switch {
		case err != nil:
			return e.fail(err)
		case recovered:
			if h, err = e.Client.Await(ctx, 5*time.Second); err != nil {
				return e.fail(err)
			}
		case len(args) == 0 && e.TTY && e.Host.FirstRun():
			return e.onboard(ctx)
		case interactive && e.stoppedService() && e.ask(c.AskStartService):
			return e.startService(ctx)
		default:
			return e.start(o)
		}
	}
	if !h.Compatible() {
		return e.incompatible(h)
	}
	switch control.Compare(e.Version, h.Version) {
	case 1:
		if !upgrade && !(interactive && e.ask(c.AskUpgrade)) {
			fmt.Fprintln(e.Err, c.OlderService)
			break
		}
		if err := e.Host.Upgrade(false, control.DefaultRestart); err != nil {
			return e.fail(err)
		}
		if h, err = e.Client.Hello(ctx); err != nil {
			return e.fail(err)
		}
	case -1:
		fmt.Fprintln(e.Err, fmt.Sprintf(c.NewerServiceF, safe(h.Version)))
	}
	if interactive {
		return e.fail(e.Host.Attach(h))
	}
	st, err := e.Client.Status(ctx)
	if err != nil {
		return e.fail(err)
	}
	e.report(ctx, h, st, false)
	return 0
}

func (e Env) onboard(ctx context.Context) int {
	code, err := e.Host.Setup(ctx)
	if err != nil {
		return e.fail(err)
	}
	return code
}

func (e Env) stoppedService() bool {
	v := e.Host.ServiceInfo()
	return v.Supported && v.Installed && !v.Running
}

func (e Env) startService(ctx context.Context) int {
	if _, err := e.Host.Service(control.ServiceStart); err != nil {
		return e.fail(err)
	}
	h, err := e.Client.Await(ctx, 3*time.Second)
	if err != nil {
		return e.fail(err)
	}
	return e.fail(e.Host.Attach(h))
}

func (e Env) start(o RunOptions) int {
	code, err := e.Host.Start(o)
	if err != nil {
		return e.fail(err)
	}
	return code
}

func (e Env) run(_ context.Context, args []string) int {
	var o RunOptions
	if !parse(args, o.bind) || !o.valid() {
		return e.usage("run")
	}
	return e.start(o)
}

func (e Env) daemon(_ context.Context, args []string) int {
	o := RunOptions{NoTUI: true}
	if !parse(args, func(f *flag.FlagSet) { o.bind(f); f.BoolVar(&o.Service, "service", false, "") }) || !o.valid() {
		return e.usage("daemon")
	}
	return e.start(o)
}

func (e Env) setup(ctx context.Context, args []string) int {
	if !parse(args, nil) {
		return e.usage("setup")
	}
	if !e.TTY {
		fmt.Fprintln(e.Err, e.Cat.CLI.SetupNeedsTTY)
		return 2
	}
	if h, _ := e.Client.Hello(ctx); !h.Compatible() {
		return e.incompatible(h)
	}
	return e.onboard(ctx)
}

func (e Env) status(ctx context.Context, args []string) int {
	var asJSON, quiet bool
	if !parse(args, func(f *flag.FlagSet) { f.BoolVar(&asJSON, "json", false, ""); f.BoolVar(&quiet, "quiet", false, "") }) {
		return e.usage("status")
	}
	if quiet {
		e.Out, e.Err = io.Discard, io.Discard // only the exit code answers
	}
	h, err := e.Client.Hello(ctx)
	if err != nil {
		fmt.Fprintln(e.Err, "○ "+e.Cat.CLI.NotRunning)
		return 1
	}
	if !h.Compatible() {
		return e.incompatible(h)
	}
	if control.Compare(e.Version, h.Version) < 0 {
		fmt.Fprintln(e.Err, fmt.Sprintf(e.Cat.CLI.NewerServiceF, safe(h.Version)))
	}
	st, err := e.Client.Status(ctx)
	if err != nil {
		return e.fail(err)
	}
	if !quiet {
		e.report(ctx, h, st, asJSON)
	}
	if st.Primaries == [3]string{} {
		return 1
	}
	return 0
}

func (e Env) version(_ context.Context, args []string) int {
	var asJSON bool
	if !parse(args, func(f *flag.FlagSet) { f.BoolVar(&asJSON, "json", false, "") }) {
		return e.usage("version")
	}
	if asJSON {
		e.print(e.info())
	} else {
		fmt.Fprintln(e.Out, e.Version)
	}
	return 0
}

func (e Env) selftest(_ context.Context, args []string) int {
	if !parse(args, nil) {
		return e.usage("selftest")
	}
	if err := e.Host.Selftest(); err != nil {
		return e.fail(err)
	}
	e.print(e.info())
	return 0
}

func (e Env) upgrade(ctx context.Context, args []string) int {
	var force bool
	r := control.DefaultRestart
	if !parse(args, func(f *flag.FlagSet) {
		f.BoolVar(&force, "force", false, "")
		f.IntVar(&r.Wait, "wait", r.Wait, "")
		f.Func("on-timeout", "", func(s string) error { r.Timeout = control.OnTimeout(s); return nil })
	}) || !r.Valid() {
		return e.usage("upgrade")
	}
	if h, _ := e.Client.Hello(ctx); !h.Compatible() {
		return e.incompatible(h)
	}
	return e.fail(e.Host.Upgrade(force, r))
}

func (e Env) diagnostics(ctx context.Context, args []string) int {
	output := "omgvela-diagnostics.zip"
	if !parse(args, func(f *flag.FlagSet) { f.StringVar(&output, "o", output, "") }) {
		return e.usage("diagnostics")
	}
	if h, _ := e.Client.Hello(ctx); !h.Compatible() {
		return e.incompatible(h)
	}
	b, err := e.Client.Diagnostics(ctx)
	if err != nil {
		return e.fail(err)
	}
	f, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return e.fail(err)
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err != nil {
		return e.fail(err)
	}
	if e.Styled {
		e.line(e.paint(fmt.Sprintf(e.Cat.CLI.DiagSavedF, safe(output), fileSize(len(b))), "ok"))
	} else {
		fmt.Fprintln(e.Out, output)
	}
	return 0
}

func (e Env) sub(ctx context.Context, cmd string, a []string) int {
	if len(a) == 0 {
		return e.usage(cmd)
	}
	action := a[0]
	a = a[1:]
	if !slices.Contains(subs[cmd], action) {
		return e.unknown(action, subs[cmd])
	}
	if cmd == "config" && len(a) > 0 && !slices.Contains(names, a[0]) {
		return e.unknown(a[0], names)
	}
	if cmd == "service" {
		op := control.ServiceOp(action)
		if op == control.ServiceUninstall && slices.Equal(a, []string{"--purge"}) {
			op, a = control.ServicePurge, nil
		}
		if len(a) > 0 {
			return e.usage(cmd)
		}
		msg, err := e.Host.Service(op)
		if msg != "" {
			fmt.Fprintln(e.Out, msg)
		}
		if errors.Is(err, ErrManager) {
			fmt.Fprintln(e.Err, e.Cat.Service.NoManager)
			return 3
		}
		return e.fail(err)
	}
	var cfg control.Config = e.Files
	if h, err := e.Client.Hello(ctx); err == nil {
		if !h.Compatible() {
			return e.incompatible(h)
		}
		cfg = e.Client
	}
	if cmd == "key" && action != "status" {
		if action == "clear" && len(a) == 0 {
			return e.fail(cfg.SetKey(ctx, ""))
		}
		if action != "set" || len(a) > 1 || len(a) == 1 && a[0] != "--stdin" {
			return e.usage(cmd)
		}
		var b []byte
		var err error
		if len(a) == 1 {
			b, err = io.ReadAll(io.LimitReader(e.In, 8193))
		} else if term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprint(e.Err, e.Cat.CLI.PromptKey+"  ")
			b, err = term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(e.Err)
		} else {
			return e.usage(cmd)
		}
		if err != nil || len(b) > 8192 || len(strings.TrimSpace(string(b))) == 0 {
			return 1
		}
		return e.fail(cfg.SetKey(ctx, strings.TrimSpace(string(b))))
	}
	if cmd == "config" && action == "set" {
		if len(a) != 2 {
			return e.usage(cmd)
		}
		p, err := Change(a[0], a[1])
		if err != nil {
			return e.usage(cmd)
		}
		return e.fail(cfg.Apply(ctx, p))
	}
	if cmd == "config" && (action != "get" || len(a) > 1) || cmd == "key" && len(a) > 0 {
		return e.usage(cmd)
	}
	st, err := cfg.Status(ctx)
	if err != nil {
		return e.fail(err)
	}
	if cmd == "key" {
		e.print(st.Key)
	} else if len(a) == 0 {
		e.print(st.Settings)
	} else {
		p := st.Settings
		port := 0
		if p.Listen != nil {
			port = p.Listen.Port
		}
		fields := map[string]any{"listen.port": port, "lan": p.LAN, "language": p.Language, "endpoints": p.Endpoints, "log.level": p.LogLevel, "upstream.proxy": p.UpstreamProxy}
		v, ok := fields[a[0]]
		if !ok {
			return e.usage(cmd)
		}
		e.print(v)
	}
	return 0
}

var ErrManager = errors.New("no service manager")

func Change(name, value string) (control.Patch, error) {
	var p control.Patch
	switch name {
	case "listen.port":
		n, e := strconv.Atoi(value)
		if e != nil || n < 1 || n > 65535 {
			return p, flag.ErrHelp
		}
		p.Listen = &control.Listen{Port: n}
	case "lan":
		b, e := strconv.ParseBool(value)
		if e != nil {
			return p, e
		}
		p.LAN = &b
	case "language":
		if !i18n.Valid(value) {
			return p, flag.ErrHelp
		}
		value = i18n.Canonical(value)
		p.Language = &value
	case "log.level":
		p.LogLevel = &value
	case "endpoints":
		list := []string{}
		if value != "" {
			list = strings.Split(value, ",")
		}
		p.Endpoints = &list
	case "upstream.proxy":
		p.UpstreamProxy = &value
	default:
		return p, flag.ErrHelp
	}
	return p, nil
}
