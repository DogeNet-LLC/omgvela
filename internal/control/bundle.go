package control

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

// doctorCache runs the Doctor hook at most once every three seconds.
type doctorCache struct {
	mu     sync.Mutex
	report DoctorReport
	at     time.Time
}

func (c *doctorCache) get(run func(context.Context) DoctorReport) DoctorReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) >= 3*time.Second {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		c.report = run(ctx)
		c.at = time.Now()
	}
	return c.report
}

// Redact decoded string values so escaping cannot hide a credential, and
// replacements cannot break framing, JSON syntax or integer precision.
func (s *Server) safeJSON(value any) ([]byte, error) {
	if r, ok := value.(DoctorReport); ok {
		for _, check := range r.Checks {
			for k, v := range check.Params {
				if !ValidDoctorParam(k, v) {
					return nil, errors.New("invalid doctor parameter")
				}
			}
		}
	}
	data, e := json.Marshal(value)
	if e != nil {
		return nil, e
	}
	return s.Redactor.RedactJSON(data)
}

func (s *Server) bundle() ([]byte, error) {
	a, b := s.status()
	// Local paths identify the account and can contain arbitrary path segments.
	version := s.Hello
	version.DataDir, version.Executable = "", ""
	var env []string
	for _, name := range []string{"HOME", "LISTEN", "API_KEY", "API_KEY_FILE", "CONFIG_URLS", "ENDPOINTS", "UPSTREAM_PROXY", "ALLOW_PRIVATE_ADDRESSES", "LANG", "LOG_LEVEL", "LOG_FORMAT"} {
		if _, ok := os.LookupEnv("OMGVELA_" + name); ok {
			env = append(env, "OMGVELA_"+name)
		}
	}
	proxy := false
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "HTTP_PROXY", "http_proxy"} {
		if os.Getenv(name) != "" {
			proxy = true
		}
	}
	files := map[string][]byte{"env.txt": []byte(fmt.Sprintf("OS=%s\nArch=%s\nMode=%s\nProxy=%t\n%s\n", runtime.GOOS, runtime.GOARCH, s.Hello.Mode, proxy, strings.Join(env, "\n")))}
	for name, obj := range map[string]any{"version.json": version, "settings.json": a.Settings, "status.json": a, "endpoints.json": b, "requests.json": s.ledger.requests(), "probes.json": b} {
		data, e := s.safeJSON(obj)
		if e != nil {
			return nil, e
		}
		files[name] = data
	}
	if s.Hooks.Doctor != nil {
		report := s.doctor.get(s.Hooks.Doctor)
		// Reject an unsafe hook result even if redaction could hide its leak.
		raw, err := json.Marshal(report)
		if err != nil {
			return nil, err
		}
		if err = s.Redactor.Verify(raw); err != nil {
			return nil, err
		}
		files["doctor.json"], err = s.safeJSON(report)
		if err != nil {
			return nil, err
		}
	}
	if s.Hooks.Logs != nil {
		files["log.txt"] = s.Hooks.Logs()
	}
	for _, data := range files {
		if e := s.Redactor.Verify(data); e != nil {
			return nil, e
		}
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, data := range files {
		f, e := z.Create(name)
		if e != nil {
			return nil, e
		}
		if _, e = f.Write(data); e != nil {
			return nil, e
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
