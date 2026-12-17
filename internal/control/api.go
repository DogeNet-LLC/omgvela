// Package control is the local protocol shared by foreground and service clients.
package control

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/DogeNet-LLC/omgvela/internal/ipc"
	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

const Protocol = 1

// Exit codes the daemon shares with its supervisors (systemd, omgvelad).
const (
	ExitBusy    = 5  // another instance owns the control socket, so restarting cannot help
	ExitUpgrade = 75 // a restart was requested: start the installed image again
)

type ProbeState struct {
	Active         bool      `json:"active"`
	Phase          string    `json:"phase"`           // idle | ping | upload | sse
	Scope          string    `json:"scope,omitempty"` // startup | periodic | degraded | added | network | manual
	Completed      int       `json:"completed"`
	Total          int       `json:"total"`
	PhasePct       int       `json:"phasePct,omitempty"`
	PhaseStartedAt time.Time `json:"phaseStartedAt,omitzero"`
	StartedAt      time.Time `json:"startedAt,omitzero"`
	FinishedAt     time.Time `json:"finishedAt,omitzero"`       // last completed non-recovery run
	Pending        bool      `json:"pending,omitempty"`         // a non-recovery run is queued
	Cooldown       int       `json:"cooldownSeconds,omitempty"` // manual-probe cooldown remaining
}

// PhasePercent falls back to endpoint counts for older protocol 1 daemons.
func (p ProbeState) PhasePercent() int {
	pct := p.PhasePct
	if pct == 0 && p.Completed > 0 && p.Total > 0 {
		pct = p.Completed * 100 / p.Total
	}
	return min(100, max(0, pct))
}

type RouteSwitch struct {
	Bucket string    `json:"bucket"` // S | M | L
	From   string    `json:"from"`   // endpoint id, "" on the first choice
	To     string    `json:"to"`
	Reason string    `json:"reason"` // initial | ineligible | out_of_band | weight | unavailable
	At     time.Time `json:"at"`
}

// ServiceOp is an operation on the background service.
type ServiceOp string

const (
	ServiceStatus    ServiceOp = "status"
	ServiceInstall   ServiceOp = "install"
	ServiceUninstall ServiceOp = "uninstall"
	ServicePurge     ServiceOp = "purge" // uninstall and delete the data directory
	ServiceStart     ServiceOp = "start"
	ServiceStop      ServiceOp = "stop"
	ServiceRestart   ServiceOp = "restart"
	ServiceUpgrade   ServiceOp = "upgrade" // restart the service on this executable
)

type ServiceInfo struct {
	Manager   string `json:"manager"` // systemd-user | systemd-system | launchd | windows-run | none
	Supported bool   `json:"supported"`
	Why       string `json:"why,omitempty"` // container | no_systemd | root   (when !Supported)
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	AutoStart bool   `json:"autoStart"`
	Linger    string `json:"linger"` // yes | no | n/a
	Path      string `json:"path"`   // installed binary; shown only in the user's own terminal, never in the bundle
}

type DoctorCheck struct {
	ID       string            `json:"id"`               // stable check identifier
	Group    string            `json:"group"`            // local | network | account | service
	Status   string            `json:"status"`           // ok | warn | fail | skip
	Code     string            `json:"code"`             // stable machine reason
	Params   map[string]string `json:"params,omitempty"` // allowlisted names and values only
	Fix      string            `json:"fix,omitempty"`    // literal command, never localized
	Duration int64             `json:"durationMs,omitempty"`
}

var doctorValue = regexp.MustCompile("^[A-Za-z0-9_.,:/ -]{0,64}$")

// ValidDoctorParam checks the public wire vocabulary at both collection
// and export. No parameter needs a path, an address or free-form prose.
func ValidDoctorParam(name, value string) bool {
	if !doctorValue.MatchString(value) || strings.ContainsAny(value, "/: ") {
		return false
	}
	switch name {
	case "port", "next", "pid", "ok", "total", "ms", "revision", "age", "count", "healthy", "uid":
		return value != "" && strings.Trim(value, "0123456789") == ""
	case "mode", "manager", "stage", "class", "cli", "service", "version":
		return true
	case "names":
		for _, field := range strings.Split(value, ",") {
			switch field {
			case "HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy",
				"OMGVELA_LISTEN", "OMGVELA_LANG", "OMGVELA_ENDPOINTS", "OMGVELA_CONFIG_URLS",
				"OMGVELA_UPSTREAM_PROXY", "OMGVELA_LOG_LEVEL", "OMGVELA_LOG_FORMAT",
				"OMGVELA_ALLOW_PRIVATE_ADDRESSES", "OMGVELA_API_KEY", "OMGVELA_API_KEY_FILE":
			default:
				return false
			}
		}
		return true
	}
	return false
}

type DoctorReport struct {
	GeneratedAt time.Time     `json:"generatedAt"`
	Version     string        `json:"version"`
	Mode        Mode          `json:"mode"`
	OS          string        `json:"os"`
	Arch        string        `json:"arch"`
	Checks      []DoctorCheck `json:"checks"` // fixed display order
	OK          int           `json:"ok"`
	Warn        int           `json:"warn"`
	Fail        int           `json:"fail"`
	Skip        int           `json:"skip"`
}

var ErrBusy = ipc.ErrBusy

func Selftest(ctx context.Context, p paths.Paths) error { return ipc.Selftest(ctx, p) }

// Mode is how a daemon runs. A doctor report made with no daemon running says ModeOffline.
type Mode string

const (
	ModeService    Mode = "service"
	ModeForeground Mode = "foreground"
	ModeOffline    Mode = "offline"
)

type Hello struct {
	Protocol    int       `json:"protocol"`
	MinProtocol int       `json:"minProtocol"`
	Version     string    `json:"version"`
	Commit      string    `json:"commit"`
	PID         int       `json:"pid"`
	Mode        Mode      `json:"mode"`
	StartedAt   time.Time `json:"startedAt"`
	Executable  string    `json:"executable"`
	DataDir     string    `json:"dataDir"`
}

func Compare(local, remote string) int {
	return semver.Compare("v"+strings.TrimPrefix(local, "v"), "v"+strings.TrimPrefix(remote, "v"))
}

func UpdateAvailable(running, recommended, minimum string) bool {
	return semver.IsValid("v"+strings.TrimPrefix(running, "v")) && (Compare(recommended, running) > 0 || Compare(minimum, running) > 0)
}

// Compatible reports whether this client speaks a protocol h accepts.
func (h Hello) Compatible() bool { return h.MinProtocol <= Protocol }

type Listen struct {
	Port int `json:"port"`
}

type Patch struct {
	Listen        *Listen   `json:"listen,omitempty"`
	LAN           *bool     `json:"lan,omitempty"`
	Language      *string   `json:"language,omitempty"`
	LogLevel      *string   `json:"logLevel,omitempty"`
	Endpoints     *[]string `json:"endpoints,omitempty"`
	UpstreamProxy *string   `json:"upstreamProxy,omitempty"`
}

// KeySource is where the API key comes from: settings.Credentials.State names it.
type KeySource string

const (
	KeyUnset       KeySource = "unset"
	KeyFile        KeySource = "file"
	KeyEnvironment KeySource = "environment"
)

// Verification is what the config server last said about the API key.
type Verification string

const (
	Unverified Verification = "unverified"
	Accepted   Verification = "accepted"
	Rejected   Verification = "rejected"
)

type KeyState struct {
	State            KeySource    `json:"state"`
	Verification     Verification `json:"verification"`
	PrivateEndpoints int          `json:"privateEndpoints"`
}

// Breaker is an endpoint's circuit breaker state: stats.Health names it.
type Breaker string

const (
	BreakerClosed   Breaker = "closed"
	BreakerOpen     Breaker = "open"
	BreakerHalfOpen Breaker = "half-open"
)

type Endpoint struct {
	History     []float64 `json:"rttHistoryMs,omitempty"` // oldest → newest, ≤16, one decimal
	Primary     string    `json:"primary,omitempty"`      // subset of "SML" where this endpoint is plan[0] and closed
	Provisional bool      `json:"provisional,omitempty"`  // estimate rests on defaults, not measurements
	RetryIn     int       `json:"retrySeconds,omitempty"` // open breaker: seconds until half-open

	ID        string    `json:"id"`
	Label     string    `json:"label"`
	Region    string    `json:"region"`
	Private   bool      `json:"private"`
	Weight    int       `json:"weight"`
	RTT       float64   `json:"rttMs"`
	Upload    float64   `json:"uploadMbps"`
	Stall     float64   `json:"stall"`
	Failures  float64   `json:"failureShare"`
	Breaker   Breaker   `json:"breaker"`
	Pool      string    `json:"pool"`
	Estimate  [3]int    `json:"estimateMs"`
	LastProbe time.Time `json:"lastProbe"`
}

// OnTimeout is what a restart does when connections outlive its wait.
type OnTimeout string

const (
	Cancel OnTimeout = "cancel"
	Force  OnTimeout = "force"
)

type Restart struct {
	Wait    int       `json:"waitSeconds"`
	Timeout OnTimeout `json:"onTimeout"`
}

// DefaultRestart waits up to ten minutes for open requests and WebSockets,
// then leaves the update for the next restart.
var DefaultRestart = Restart{Wait: 600, Timeout: Cancel}

func (r Restart) Valid() bool {
	return r.Wait >= 0 && r.Wait <= 86400 && (r.Timeout == Cancel || r.Timeout == Force)
}

// RestartState is where a requested restart stands; empty when none was requested.
type RestartState string

const (
	RestartWaiting   RestartState = "waiting"  // for open connections to finish
	RestartDraining  RestartState = "draining" // the daemon is exiting
	RestartCancelled RestartState = "cancelled"
)

type Progress struct {
	StartedAt time.Time    `json:"startedAt,omitzero"` // drives the drain bar
	State     RestartState `json:"state"`
	Deadline  time.Time    `json:"deadline"`
}

// Status is the daemon's state as GET /v1/status reports it.
type Status struct {
	Snapshot
	Total   uint64   `json:"total"`
	Failed  uint64   `json:"failed"`
	Restart Progress `json:"restart"`
}

// Snapshot is the part of Status that Hooks.Snapshot supplies.
type Snapshot struct {
	Probe    ProbeState    `json:"probe"`
	Switches []RouteSwitch `json:"switches,omitempty"` // 0 or 3 entries, index = bucket; zero At = never switched

	RecommendedVersion string            `json:"recommendedVersion,omitempty"`
	MinimumVersion     string            `json:"minimumVersion,omitempty"`
	UpdateMessage      map[string]string `json:"updateMessage,omitempty"`
	Notice             map[string]string `json:"notice,omitempty"`
	BaseURL            string            `json:"baseUrl"`
	Listeners          []string          `json:"listeners"`
	Key                KeyState          `json:"key"`
	Revision           uint64            `json:"revision"`
	Age                int64             `json:"ageSeconds"`
	Primaries          [3]string         `json:"primaries"`
	Active             int64             `json:"active"`
	Tunnels            int               `json:"tunnels"`
	Pending            bool              `json:"upgradePending"`
	Settings           Patch             `json:"settings"`
}

type Request struct {
	Connect     int64  `json:"connectMs,omitempty"`
	Upload      int64  `json:"uploadMs,omitempty"`
	Gateway     int64  `json:"gatewayMs,omitempty"`   // upstream Server-Timing gw;dur — 0 when absent
	Bucket      string `json:"bucket,omitempty"`      // S | M | L
	ErrorCode   string `json:"errorCode,omitempty"`   // machine-readable failure reason
	RouteReason string `json:"routeReason,omitempty"` // primary | fallback | retry
	Reused      bool   `json:"connReused,omitempty"`

	ID       uint64    `json:"id"`
	Method   string    `json:"method"`
	Path     string    `json:"path"`
	Endpoint string    `json:"endpoint"`
	Start    time.Time `json:"start"`
	Status   int       `json:"status"`
	Bytes    int64     `json:"bytes"`
	Duration int64     `json:"durationMs"`
	Head     int64     `json:"headMs"`
	Stream   bool      `json:"stream"`
	Done     bool      `json:"done"`
}

// Event is one entry of the activity log. Code and Params say what happened
// for a client to word; Message says it in English for the log and for clients
// that predate codes. Errors and requests have no code.
type Event struct {
	Seq     uint64            `json:"seq"`
	Time    time.Time         `json:"time"`
	Kind    string            `json:"kind"`
	Code    string            `json:"code,omitempty"`
	Params  map[string]string `json:"params,omitempty"`
	Message string            `json:"message"`
}

// ProbeScope is which endpoints a requested probe measures.
type ProbeScope string

const (
	ProbeAll      ProbeScope = "all"
	ProbeTop      ProbeScope = "top" // the endpoints routes would use
	ProbeEndpoint ProbeScope = "endpoint"
)

type Probe struct {
	Scope ProbeScope `json:"scope"`
	ID    string     `json:"id,omitempty"`
}

// Hooks are what the daemon supplies to the local API.
type Hooks struct {
	Snapshot func() (Snapshot, []Endpoint)
	Doctor   func(context.Context) DoctorReport // nil: GET /v1/doctor answers 404
	Logs     func() []byte                      // nil: the diagnostics bundle has no log

	Apply func(Patch) error
	Key   func(string) error // an empty key clears it
	Probe func(Probe) bool   // false while manual probes cool down

	Lifecycle
}

// Lifecycle is how restart and shutdown stop the daemon.
type Lifecycle struct {
	Idle  func() bool // no request or tunnel is open
	Drain func()      // stop taking connections
	Exit  func(code int, grace time.Duration)
}

var ErrUnavailable = errors.New("local service unavailable")

// Storage errors a command may report, shared with the settings files.
var (
	ErrSettings    = settings.ErrInvalid
	ErrPermissions = settings.ErrPermissions
)

// OverrideError names the flag or environment variable whose value is invalid.
type OverrideError = settings.OverrideError

// Config reads and changes the settings and the API key: through the daemon
// when it runs (Client), or in the files when it does not.
type Config interface {
	Status(context.Context) (Status, error)
	Apply(context.Context, Patch) error
	SetKey(ctx context.Context, key string) error // an empty key clears it
}

// HTTPError is a local API call the daemon refused, by HTTP status. Config
// adapters refuse with the same values, so a refusal reads the same either way.
type HTTPError int

const (
	ErrKeyFromEnv HTTPError = 403 // OMGVELA_API_KEY or OMGVELA_API_KEY_FILE supplies the key
	ErrRefused    HTTPError = 409 // an invalid value, a busy port, or shutting down
)

func (e HTTPError) Error() string {
	switch e {
	case 403:
		return "API key supplied by the environment"
	case 409:
		return "change refused or port unavailable"
	case 429:
		return "probe cooldown active"
	case 422:
		return "diagnostic export blocked"
	default:
		return "control request failed"
	}
}
