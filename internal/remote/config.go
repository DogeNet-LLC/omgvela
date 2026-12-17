package remote

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/DogeNet-LLC/omgvela/internal/core"
)

const (
	PublicPath  = "/v1/clients/vela/config"
	PrivatePath = "/v1/clients/vela/private-endpoints"
	maxBody     = 256 << 10
)

var ErrInvalid = errors.New("invalid endpoint configuration")
var ErrRejected = errors.New("API key rejected")
var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,30}$`)

type endpoint struct {
	ID     core.EndpointID `json:"id"`
	URL    string          `json:"url"`
	Region string          `json:"region"`
	Label  string          `json:"label,omitempty"`
	Weight int             `json:"weight"`
}

type wire struct {
	SchemaVersion   int          `json:"schemaVersion"`
	Revision        uint64       `json:"revision"`
	RefreshSeconds  int          `json:"refreshSeconds"`
	MaxStaleSeconds int          `json:"maxStaleSeconds"`
	Endpoints       []endpoint   `json:"endpoints"`
	Probe           core.Probe   `json:"probe"`
	Routing         core.Routing `json:"routing"`
}

type document struct {
	Vela *wire `json:"vela"`

	RecommendedVersion string            `json:"recommendedVersion,omitempty"`
	MinimumVersion     string            `json:"minimumVersion,omitempty"`
	UpdateMessage      map[string]string `json:"updateMessage,omitempty"`
	Notice             map[string]string `json:"notice,omitempty"`
}

func bound(v, lo, hi int) int { return min(max(v, lo), hi) }
func clamp(c *core.Config) {
	c.RefreshSeconds = bound(c.RefreshSeconds, 60, 3600)
	p := &c.Probe
	p.PingCount = bound(p.PingCount, 1, 5)
	p.UploadBytes = bound(p.UploadBytes, 65536, 4<<20)
	p.UploadTimeoutMs = bound(p.UploadTimeoutMs, 3000, 30000)
	p.SSEIntervalMs = bound(p.SSEIntervalMs, 20, 1000)
	p.SSEFrames = bound(p.SSEFrames, 20, min(1200, 60000/p.SSEIntervalMs))
	p.SSEPadBytes = bound(p.SSEPadBytes, 0, 512)
	p.PeriodicSeconds = bound(p.PeriodicSeconds, 3600, 604800)
	p.PeriodicTopN = bound(p.PeriodicTopN, 1, 8)
	p.DegradedCooldownSeconds = bound(p.DegradedCooldownSeconds, 300, 86400)
	r := &c.Routing
	r.PoolBandPercent = bound(r.PoolBandPercent, 0, 100)
	r.SwitchConfirmations = bound(r.SwitchConfirmations, 1, 20)
	r.MinDwellSeconds = bound(r.MinDwellSeconds, 0, 3600)
	r.EjectConnectFailures = bound(r.EjectConnectFailures, 1, 20)
	r.EjectStreamFailures = bound(r.EjectStreamFailures, 1, 20)
	r.FailureWindowSeconds = bound(r.FailureWindowSeconds, 10, 3600)
	r.BreakerBaseSeconds = bound(r.BreakerBaseSeconds, 5, 600)
	r.BreakerMaxSeconds = bound(r.BreakerMaxSeconds, r.BreakerBaseSeconds, 3600)
	r.StallMultiplier = bound(r.StallMultiplier, 2, 10)
	r.NominalStreamMs = bound(r.NominalStreamMs, 0, 120000)
}

func parse(data []byte, private bool) (core.Config, *wire, error) {
	c := core.Defaults()
	w := &wire{RefreshSeconds: 300, MaxStaleSeconds: 86400, Probe: c.Probe, Routing: c.Routing}
	if len(data) > maxBody {
		return c, nil, ErrInvalid
	}
	limit, tier := 32, core.TierPublic
	if private {
		limit, tier = 8, core.TierPrivate
		if json.Unmarshal(data, w) != nil {
			return c, nil, ErrInvalid
		}
	} else {
		d := document{Vela: w}
		if json.Unmarshal(data, &d) != nil || d.Vela == nil {
			return c, nil, ErrInvalid
		}
		c.RecommendedVersion, c.MinimumVersion = d.RecommendedVersion, d.MinimumVersion
		c.UpdateMessage, c.Notice = d.UpdateMessage, d.Notice
	}
	if w.SchemaVersion != 1 || w.Endpoints == nil {
		return c, nil, ErrInvalid
	}
	w.Endpoints = w.Endpoints[:min(len(w.Endpoints), limit)]
	w.MaxStaleSeconds = bound(w.MaxStaleSeconds, 0, 86400)
	seen := map[core.EndpointID]bool{}
	enabled := false
	for i, x := range w.Endpoints {
		id := string(x.ID)
		if !idPattern.MatchString(id) || seen[x.ID] || !private && strings.Contains(id, "_") || len(x.Region) > 64 || len(x.Label) > 120 {
			return c, nil, ErrInvalid
		}
		seen[x.ID] = true
		u, e := core.ParseBase(x.URL, private)
		if e != nil {
			return c, nil, ErrInvalid
		}
		if !private {
			x.Label = u.Hostname()
			w.Endpoints[i].Label = ""
		} else {
			// Metadata can be exported as a Ref. Never accept a copy of the
			// private authority or path in a display field.
			unsafe := func(s string) bool {
				return strings.Contains(strings.ToLower(s), strings.ToLower(u.Hostname())) ||
					u.Path != "" && strings.Contains(s, strings.TrimPrefix(u.Path, "/"))
			}
			if unsafe(id) {
				return c, nil, ErrInvalid
			}
			if x.Label == "" || unsafe(x.Label) {
				x.Label = "Private"
			}
			if unsafe(x.Region) {
				x.Region = ""
			}
		}
		weight := bound(x.Weight, 0, 10000)
		enabled = enabled || weight > 0
		c.Endpoints = append(c.Endpoints, core.Endpoint{ID: x.ID, Tier: tier, Base: u, Label: x.Label, Region: x.Region, Weight: weight})
	}
	if !private && !enabled {
		return c, nil, ErrInvalid
	}
	c.Revision = w.Revision
	c.RefreshSeconds = w.RefreshSeconds
	c.Probe = w.Probe
	c.Routing = w.Routing
	clamp(&c)
	return c, w, nil
}
