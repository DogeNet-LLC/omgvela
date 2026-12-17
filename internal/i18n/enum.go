package i18n

import "strings"

// label returns the label of code, or code itself when it has none.
func label(labels map[string]string, code string) string {
	if s, ok := labels[code]; ok {
		return s
	}
	return code
}

// Each lookup labels a wire code from its map in Enum or Doctor.
func (c *Catalog) Breaker(code string) string        { return label(c.Enum.Breaker, code) }
func (c *Catalog) Verification(code string) string   { return label(c.Enum.Verification, code) }
func (c *Catalog) Phase(code string) string          { return label(c.Enum.Phase, code) }
func (c *Catalog) SwitchReason(code string) string   { return label(c.Enum.SwitchReason, code) }
func (c *Catalog) RouteReason(code string) string    { return label(c.Enum.RouteReason, code) }
func (c *Catalog) EventKind(code string) string      { return label(c.Enum.EventKind, code) }
func (c *Catalog) Bucket(code string) string         { return label(c.Enum.Bucket, code) }
func (c *Catalog) Manager(code string) string        { return label(c.Enum.Manager, code) }
func (c *Catalog) RequestError(code string) string   { return label(c.Enum.RequestError, code) }
func (c *Catalog) DoctorGroup(group string) string   { return label(c.Doctor.Group, group) }
func (c *Catalog) DoctorStatus(status string) string { return label(c.Doctor.Status, status) }
func (c *Catalog) DoctorTitle(id string) string      { return label(c.Doctor.Title, id) }

// HTTPError describes a failed control call by its HTTP status.
func (c *Catalog) HTTPError(status int) string {
	switch status {
	case 403: // Forbidden
		return c.Err.KeyFromEnv
	case 409: // Conflict
		return c.Err.Refused
	case 429: // Too Many Requests
		return c.Err.Cooldown
	case 422: // Unprocessable Entity
		return c.Err.Blocked
	}
	return c.Err.Control
}

// DoctorMessage renders the message for a doctor result code; see fill.
func (c *Catalog) DoctorMessage(code string, params map[string]string) string {
	return c.fill(c.Doctor.Msg, code, params)
}

// Event renders the activity log entry for an event code; see fill.
func (c *Catalog) Event(code string, params map[string]string) string {
	return c.fill(c.Enum.Event, code, params)
}

// fill renders the template for code, replacing each {name} with
// params[name] in a single pass (substituted values are never re-expanded).
// Placeholders without a param are left as written, and {mode} and
// {manager} show the label of their wire code. An unknown code is returned
// unchanged.
func (c *Catalog) fill(templates map[string]string, code string, params map[string]string) string {
	tmpl, ok := templates[code]
	if !ok {
		return code
	}
	var b strings.Builder
	b.Grow(len(tmpl))
	for {
		open := strings.IndexByte(tmpl, '{')
		if open < 0 {
			break
		}
		end := strings.IndexByte(tmpl[open+1:], '}')
		if end < 0 {
			break
		}
		name := tmpl[open+1 : open+1+end]
		b.WriteString(tmpl[:open])
		if v, ok := params[name]; ok && placeholderName(name) {
			b.WriteString(c.param(name, v))
		} else {
			b.WriteString(tmpl[open : open+end+2])
		}
		tmpl = tmpl[open+end+2:]
	}
	b.WriteString(tmpl)
	return b.String()
}

// param labels a placeholder value that is itself a wire code.
func (c *Catalog) param(name, v string) string {
	switch {
	case name == "manager":
		return c.Manager(v)
	case name == "mode" && v == "service":
		return c.Chrome.ModeService
	case name == "mode" && v == "foreground":
		return c.Chrome.ModeForeground
	}
	return v
}

// placeholderName reports whether s is a valid {name}: lowercase ASCII letters,
// digits and underscores.
func placeholderName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') && ch != '_' {
			return false
		}
	}
	return true
}
