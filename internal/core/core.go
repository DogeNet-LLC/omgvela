// Package core defines the shared, immutable configuration and identity types.
package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type EndpointID string
type Tier uint8

const (
	TierPrivate Tier = iota + 1
	TierPublic
)

type Endpoint struct {
	ID            EndpointID
	Tier          Tier
	Base          *url.URL
	Label, Region string
	Weight        int
}

type Ref struct {
	ID     EndpointID `json:"id"`
	Tier   Tier       `json:"tier"`
	Label  string     `json:"label"`
	Region string     `json:"region"`
}

func (e Endpoint) Ref() Ref                     { return Ref{e.ID, e.Tier, e.Label, e.Region} }
func (e Endpoint) String() string               { return fmt.Sprint(e.Ref()) }
func (e Endpoint) GoString() string             { return fmt.Sprintf("%#v", e.Ref()) }
func (e Endpoint) LogValue() slog.Value         { return slog.AnyValue(e.Ref()) }
func (e Endpoint) MarshalJSON() ([]byte, error) { return json.Marshal(e.Ref()) }

// SameTarget reports whether e and o name the same endpoint at the same origin.
func (e Endpoint) SameTarget(o Endpoint) bool {
	return e.ID == o.ID && e.Base.String() == o.Base.String()
}

type Config struct {
	RecommendedVersion string            `json:"recommendedVersion,omitempty"`
	MinimumVersion     string            `json:"minimumVersion,omitempty"`
	UpdateMessage      map[string]string `json:"updateMessage,omitempty"`
	Notice             map[string]string `json:"notice,omitempty"`
	Revision           uint64            `json:"revision"`
	RefreshSeconds     int               `json:"refreshSeconds"`
	Endpoints          []Endpoint        `json:"endpoints"`
	Probe              Probe             `json:"probe"`
	Routing            Routing           `json:"routing"`
}

type Probe struct {
	PingCount               int `json:"pingCount"`
	UploadBytes             int `json:"uploadBytes"`
	UploadTimeoutMs         int `json:"uploadTimeoutMs"`
	SSEFrames               int `json:"sseFrames"`
	SSEIntervalMs           int `json:"sseIntervalMs"`
	SSEPadBytes             int `json:"ssePadBytes"`
	PeriodicSeconds         int `json:"periodicSeconds"`
	PeriodicTopN            int `json:"periodicTopN"`
	DegradedCooldownSeconds int `json:"degradedCooldownSeconds"`
}

type Routing struct {
	PoolBandPercent      int  `json:"poolBandPercent"`
	SwitchConfirmations  int  `json:"switchConfirmations"`
	MinDwellSeconds      int  `json:"minDwellSeconds"`
	EjectConnectFailures int  `json:"ejectConnectFailures"`
	EjectStreamFailures  int  `json:"ejectStreamFailures"`
	FailureWindowSeconds int  `json:"failureWindowSeconds"`
	BreakerBaseSeconds   int  `json:"breakerBaseSeconds"`
	BreakerMaxSeconds    int  `json:"breakerMaxSeconds"`
	StallMultiplier      int  `json:"stallMultiplier"`
	StallAbort           bool `json:"stallAbort"`
	NominalStreamMs      int  `json:"nominalStreamMs"`
}

func Defaults() Config {
	return Config{
		RefreshSeconds: 300,
		Probe: Probe{
			PingCount: 3, UploadBytes: 1 << 20, UploadTimeoutMs: 15000,
			SSEFrames: 600, SSEIntervalMs: 50, SSEPadBytes: 96,
			PeriodicSeconds: 21600, PeriodicTopN: 3, DegradedCooldownSeconds: 600,
		},
		Routing: Routing{
			PoolBandPercent: 20, SwitchConfirmations: 3, MinDwellSeconds: 60,
			EjectConnectFailures: 2, EjectStreamFailures: 2, FailureWindowSeconds: 300,
			BreakerBaseSeconds: 30, BreakerMaxSeconds: 600,
			StallMultiplier: 3, StallAbort: true, NominalStreamMs: 20000,
		},
	}
}

var ErrOrigin = errors.New("invalid HTTPS endpoint")
var label = regexp.MustCompile(`(?i)^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var token = regexp.MustCompile(`^/[a-zA-Z0-9_-]{1,256}$`)

func ParseBase(raw string, private bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.ContainsAny(raw, "?#") || strings.HasSuffix(u.Host, ":") || len(u.Hostname()) > 253 || net.ParseIP(u.Hostname()) != nil {
		return nil, ErrOrigin
	}
	parts := strings.Split(u.Hostname(), ".")
	if len(parts) < 2 {
		return nil, ErrOrigin
	}
	for _, s := range parts {
		if !label.MatchString(s) {
			return nil, ErrOrigin
		}
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return nil, ErrOrigin
		}
	}
	if u.Path == "/" {
		u.Path = ""
	}
	if u.RawPath != "" || u.Path != "" && (!private || !token.MatchString(u.Path)) {
		return nil, ErrOrigin
	}
	return u, nil
}
