package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/DogeNet-LLC/omgvela/internal/cli"
	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/core"
	"github.com/DogeNet-LLC/omgvela/internal/doctor"
	"github.com/DogeNet-LLC/omgvela/internal/engine"
	"github.com/DogeNet-LLC/omgvela/internal/i18n"
	"github.com/DogeNet-LLC/omgvela/internal/proxy"
	"github.com/DogeNet-LLC/omgvela/internal/scrub"
	"github.com/DogeNet-LLC/omgvela/internal/service"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
	"github.com/DogeNet-LLC/omgvela/internal/stats"
	"github.com/DogeNet-LLC/omgvela/internal/upgrade"
)

// exit is how a daemon run ends.
type exit struct {
	code    int
	grace   time.Duration // for open connections to finish
	install bool          // the dashboard asked to install the service
}

// daemon is one run of the proxy in this process.
type daemon struct {
	application
	mode    control.Mode
	over    settings.Overrides
	srv     *control.Server
	eng     *engine.Engine
	log     *logging
	end     chan exit
	changed chan struct{} // the config server sent a new snapshot
}

// Start runs the daemon until it exits. When the dashboard asked for the
// service, it then installs the service and attaches to it.
func (a application) Start(o cli.RunOptions) (int, error) {
	d := &daemon{application: a, mode: control.ModeForeground, over: settings.Overrides{Listen: o.Listen, LogFormat: o.LogFormat}}
	if o.Service {
		d.mode = control.ModeService
	}
	s, k, err := settings.Load(a.p.Data, d.over)
	if err != nil {
		return 0, err
	}
	cat := i18n.For(i18n.Resolve(s.Language, os.Getenv))
	x := d.run(o, s, k, cat)
	if !x.install {
		return x.code, nil
	}
	if _, err := a.Service(control.ServiceInstall); err != nil {
		return 0, err
	}
	a.refreshPaths()
	h, err := a.client.Await(a.ctx, 6*time.Second)
	if err != nil {
		return 0, err
	}
	a.ui(a.ctx, h, false, false)
	return 0, nil
}

func (d *daemon) run(o cli.RunOptions, s settings.Settings, k settings.Credentials, cat *i18n.Catalog) exit {
	reg := new(scrub.Registry)
	reg.Add(k.Key.Reveal())
	red := scrub.Redactor{Registry: reg}
	hello := control.Hello{Protocol: 1, MinProtocol: 1, Version: d.version, Commit: d.commit, PID: os.Getpid(), Mode: d.mode, StartedAt: time.Now(), Executable: d.exe, DataDir: d.p.Data}
	d.srv = &control.Server{Hello: hello, Redactor: red}
	listener, err := d.srv.Listen(d.p)
	if err != nil {
		switch {
		case errors.Is(err, control.ErrBusy):
			fmt.Fprintln(os.Stderr, cat.Err.Busy)
			return exit{code: control.ExitBusy}
		case errors.Is(err, control.ErrPermissions):
			fmt.Fprintln(os.Stderr, cat.Err.Permissions)
		default:
			fmt.Fprintln(os.Stderr, err)
		}
		return exit{code: 1}
	}
	defer listener.Close()
	interactive := d.tty && !o.NoTUI
	if d.log, err = d.openLogging(o.Service, interactive, s, red); err != nil {
		return exit{code: 1}
	}
	defer d.log.Close()
	d.changed = make(chan struct{}, 1)
	d.changed <- struct{}{} // Check cached metadata before the first successful refresh.
	d.eng, err = engine.Start(context.Background(), engine.Options{Paths: d.p, Settings: s, Overrides: d.over, Credentials: k, Log: d.log.tail, Registry: reg, Event: d.engineEvent, Observe: d.observe})
	if err != nil {
		fmt.Fprintln(os.Stderr, cat.Err.Refused)
		return exit{code: 1}
	}
	d.end = make(chan exit, 1)
	d.srv.Hooks = d.hooks()
	go func() {
		if e := d.srv.Serve(listener); e != nil && !errors.Is(e, http.ErrServerClosed) {
			d.exit(1, 0)
		}
	}()
	if o.Service {
		service.Notify()
		if !d.manager.System {
			time.AfterFunc(time.Minute, func() { upgrade.Healthy(d.manager.Dir(), d.version) })
		}
	}
	d.publish(control.Event{
		Kind: "startup", Code: "startup.listening",
		Params:  map[string]string{"port": strconv.Itoa(s.Listen.Port)},
		Message: fmt.Sprintf("Listening on port %d", s.Listen.Port),
	})
	ctx, cancel := context.WithCancel(d.ctx)
	defer cancel()
	if interactive {
		go func() {
			install, e := d.ui(ctx, hello, true, o.Welcome)
			code := 0
			if e != nil && ctx.Err() == nil {
				code = 1
			}
			select {
			case d.end <- exit{code, 10 * time.Second, install}:
			case <-ctx.Done():
			}
		}()
	}
	x := d.wait(ctx)
	cancel()
	drain, stop := context.WithTimeout(context.Background(), x.grace)
	defer stop()
	d.eng.Shutdown(drain)
	d.srv.Close()
	listener.Close()
	return x
}

// wait reports what the daemon notices until something ends the run.
func (d *daemon) wait(ctx context.Context) exit {
	reminder := newReminder(d.p.Cache)
	for {
		select {
		case x := <-d.end:
			return x
		case <-ctx.Done():
			return exit{grace: 10 * time.Second}
		case <-d.changed:
			cfg := d.eng.Snapshot().Config
			if control.UpdateAvailable(d.version, cfg.RecommendedVersion, cfg.MinimumVersion) && reminder.due(time.Now()) {
				d.publish(control.Event{Kind: "update", Code: "update.available", Message: "A newer version of OhMyGPT Vela is available. Run npx omgvela@latest"})
			}
		case err := <-d.eng.Errors:
			d.publish(control.Event{Kind: "error", Message: err.Error()})
		}
	}
}

// exit ends the run unless something already has.
func (d *daemon) exit(code int, grace time.Duration) {
	select {
	case d.end <- exit{code, grace, false}:
	default:
	}
}

func (d *daemon) publish(e control.Event) {
	d.srv.Publish(e)
	if e.Kind == "error" {
		d.log.Error(e.Message, "event", e.Kind)
	} else {
		d.log.Info(e.Message, "event", e.Kind)
	}
}

func (d *daemon) engineEvent(e engine.Event) {
	if e.Code == engine.ConfigUpdated {
		select {
		case d.changed <- struct{}{}:
		default:
		}
	}
	d.publish(control.Event{Kind: e.Kind, Code: string(e.Code), Params: e.Params, Message: e.Message})
}

func (d *daemon) observe(q proxy.Trace) {
	d.srv.Record(control.Request{
		Connect: q.Connect, Upload: q.Upload,
		Gateway: q.Gateway, Bucket: q.Bucket,
		ErrorCode: q.ErrorCode, RouteReason: q.RouteReason,
		Reused: q.Reused, ID: q.ID,
		Start: q.Start, Method: q.Method,
		Path: q.Path, Status: q.Status,
		Endpoint: q.Endpoint, Head: q.Head,
		Bytes: q.Bytes, Duration: q.Duration,
		Stream: q.Stream, Done: q.Done,
	})
	if q.Done {
		d.log.Info("request", "method", q.Method, "status", q.Status, "endpoint", q.Endpoint, "duration", q.Duration)
	}
}

func (d *daemon) hooks() control.Hooks {
	eng := d.eng
	var changes sync.Mutex
	return control.Hooks{
		Snapshot: func() (control.Snapshot, []control.Endpoint) { return d.snapshot(eng) },
		Doctor:   func(ctx context.Context) control.DoctorReport { return d.onlineDoctor(ctx, eng, d.mode, d.over) },
		Logs:     d.log.tail.read,
		Apply: func(p control.Patch) error {
			changes.Lock()
			defer changes.Unlock()
			if err := change(d.p.Data, p, eng.Apply); err != nil {
				return err
			}
			d.log.setLevel(eng.Snapshot().Settings.LogLevel)
			return nil
		},
		Key: func(v string) error {
			err := eng.SetKey(scrub.New(v))
			if errors.Is(err, engine.ErrKeyFromEnv) {
				return control.ErrKeyFromEnv
			}
			return err
		},
		Probe: func(q control.Probe) bool {
			switch q.Scope {
			case control.ProbeTop:
				return eng.ProbeTop()
			case control.ProbeEndpoint:
				return eng.Probe(core.EndpointID(q.ID))
			}
			return eng.Probe()
		},
		Lifecycle: control.Lifecycle{Idle: eng.Idle, Drain: eng.Drain, Exit: d.exit},
	}
}

func (a application) snapshot(e *engine.Engine) (control.Snapshot, []control.Endpoint) {
	snap := e.Snapshot()
	cfg, s := snap.Config, snap.Settings
	host := "127.0.0.1"
	if s.LAN {
		host = "0.0.0.0"
	}
	out := control.Snapshot{
		Settings: visible(s), Key: control.KeyState{State: control.KeySource(snap.Key), Verification: control.Verification(snap.Verification)},
		BaseURL: fmt.Sprintf("http://127.0.0.1:%d/v1", s.Listen.Port), Listeners: []string{fmt.Sprintf("%s:%d", host, s.Listen.Port)},
		Active: snap.Active, Tunnels: snap.Tunnels,
		Revision: cfg.Revision, Age: snap.Age,
	}
	out.Pending = upgrade.Store{Dir: a.manager.Dir(), System: a.manager.System}.Pending()
	h := e.Handler()
	t := h.Router.Load()
	ss := h.Stats.Snapshots()
	red := scrub.Redactor{Registry: e.Registry}
	state := e.ProbeState()
	out.Probe = control.ProbeState{
		Active: state.Active, Phase: state.Phase, Scope: state.Scope,
		Completed: state.Completed, Total: state.Total,
		PhasePct: state.PhasePct, PhaseStartedAt: state.PhaseStartedAt,
		StartedAt: state.StartedAt, FinishedAt: state.FinishedAt,
		Pending: state.Pending, Cooldown: int(math.Ceil(state.Cooldown.Seconds())),
	}
	primary := map[core.EndpointID]string{}
	for i, plan := range t.Plans {
		sw := t.Switches[i]
		b := string("SML"[i])
		out.Switches = append(out.Switches, control.RouteSwitch{Bucket: b, From: red.Redact(string(sw.From)), To: red.Redact(string(sw.To)), At: sw.At, Reason: sw.Reason})
		if len(plan) > 0 && ss.Get(plan[0].ID).Health == stats.Closed {
			out.Primaries[i] = red.Redact(string(plan[0].ID))
			primary[plan[0].ID] += b
		}
	}
	rows := []control.Endpoint{}
	out.RecommendedVersion = red.Redact(cfg.RecommendedVersion)
	out.MinimumVersion = red.Redact(cfg.MinimumVersion)
	out.UpdateMessage = redactMessages(red, cfg.UpdateMessage)
	out.Notice = redactMessages(red, cfg.Notice)
	for _, ep := range cfg.Endpoints {
		v := ss.Get(ep.ID)
		priv := ep.Tier == core.TierPrivate
		if priv {
			out.Key.PrivateEndpoints++
		}
		history := make([]float64, v.HistoryN)
		for i, d := range v.History[:v.HistoryN] {
			history[i] = math.Round(float64(d)/1e5) / 10
		}
		retry := 0
		if v.Health == stats.Open {
			retry = max(0, int(math.Ceil(time.Until(v.RetryAt).Seconds())))
		}
		rows = append(rows, control.Endpoint{
			History: history, RetryIn: retry,
			Primary: primary[ep.ID], Provisional: v.BaseRTT == 0 || v.Uplink == 0 || v.Unmeasured,
			ID: red.Redact(string(ep.ID)), Label: red.Redact(ep.Label),
			Region: red.Redact(ep.Region), Private: priv,
			Weight: ep.Weight, RTT: float64(v.RTT) / 1e6,
			Upload: v.Uplink / 1e6, Stall: v.Stall,
			Failures: v.FailureShare, Breaker: control.Breaker(v.Health.String()),
			Pool: t.Membership[ep.ID], Estimate: t.Estimates[ep.ID],
			LastProbe: v.LastProbe,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Private && !rows[j].Private })
	return out, rows
}

func (a application) onlineDoctor(ctx context.Context, e *engine.Engine, mode control.Mode, over settings.Overrides) control.DoctorReport {
	s, rows := a.snapshot(e)
	snap := e.Snapshot()
	cfg, opts := snap.Config, snap.Settings
	v := doctor.Online{
		Port: opts.Listen.Port, LAN: opts.LAN,
		Revision: s.Revision, AgeSeconds: s.Age,
		RefreshSeconds: cfg.RefreshSeconds, Endpoints: len(rows),
	}
	for i, id := range s.Primaries {
		v.Primaries[i] = id != ""
	}
	for _, row := range rows {
		if row.Breaker == control.BreakerClosed && row.Weight > 0 {
			v.Healthy++
		}
	}
	_, _, err := settings.Load(a.p.Data, over)
	return doctor.Run(ctx, doctor.Input{
		Version: a.version, Mode: mode,
		Paths: a.p, System: a.manager.System,
		Settings: opts, SettingsErr: err,
		KeyState: s.Key.State, Verification: s.Key.Verification,
		PrivateEndpoints: s.Key.PrivateEndpoints, Online: &v,
		Origins: e.Origins(), Dialer: e.Dialer(),
	})
}

// logging is the daemon's logger. Its tail goes into diagnostics bundles.
type logging struct {
	*slog.Logger
	tail  *tail
	level slog.LevelVar
	file  io.Closer // the service's log file
}

// openLogging logs to stderr, to nowhere while the dashboard owns the
// terminal, or to a rotating file for the service.
func (a application) openLogging(service, interactive bool, s settings.Settings, red scrub.Redactor) (*logging, error) {
	l := &logging{tail: &tail{out: os.Stderr}}
	if interactive {
		l.tail.out = io.Discard
	}
	if service {
		if err := settings.Ensure(a.p.Log); err != nil {
			return nil, err
		}
		file, err := openLog(filepath.Join(a.p.Log, "omgvela.log"))
		if err != nil {
			return nil, err
		}
		l.tail.out, l.file = file, file
	}
	l.setLevel(s.LogLevel)
	opts := &slog.HandlerOptions{Level: &l.level}
	var sink slog.Handler = slog.NewTextHandler(l.tail, opts)
	if s.LogFormat == "json" {
		sink = slog.NewJSONHandler(l.tail, opts)
	}
	l.Logger = slog.New(scrub.Handler{Next: sink, Redactor: red})
	return l, nil
}

// setLevel applies a log.level setting; an unknown level logs at info.
func (l *logging) setLevel(value string) {
	var level slog.Level
	if level.UnmarshalText([]byte(value)) != nil {
		level = slog.LevelInfo
	}
	l.level.Set(level)
}

func (l *logging) Close() {
	if l.file != nil {
		l.tail.mu.Lock()
		defer l.tail.mu.Unlock()
		l.file.Close()
		l.tail.out = io.Discard
	}
}
