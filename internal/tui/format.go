package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.In(r, unicode.Cf):
			return -1
		}
		return r
	}, ansi.Strip(s))
}

func dur(d time.Duration) string {
	d = max(0, d)
	s := int(d.Seconds())
	switch {
	case s >= 86400:
		return fmt.Sprintf("%dd %dh", s/86400, s/3600%24)
	case s >= 3600:
		return fmt.Sprintf("%dh %dm", s/3600, s/60%60)
	case s >= 60:
		return fmt.Sprintf("%dm %ds", s/60, s%60)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

func ms(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d ms", n)
	}
	if n < 60000 {
		return fmt.Sprintf("%.2f s", float64(n)/1000)
	}
	return dur(time.Duration(n) * time.Millisecond)
}

func size(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1<<20 {
		return fmt.Sprintf("%.0f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

func pct(f float64) string { return fmt.Sprintf("%.1f%%", 100*f) }

func val[T any](v *T) (zero T) {
	if v != nil {
		return *v
	}
	return
}

func clamp(v, lo, hi int) int { return max(lo, min(hi, v)) }

func choose[T any](b bool, x, y T) T {
	if b {
		return x
	}
	return y
}

func next(i, n, d int) int      { return (i + d + n) % n }
func backspace(s string) string { r := []rune(s); return string(r[:max(0, len(r)-1)]) }
