package i18n

import "testing"

// SetOSLocale replaces the operating-system locale source for the duration of
// a test so results never depend on the host (Windows reads the user locale).
func SetOSLocale(t testing.TB, f func() string) {
	t.Helper()
	prev := osLocaleFn
	osLocaleFn = f
	t.Cleanup(func() { osLocaleFn = prev })
}
