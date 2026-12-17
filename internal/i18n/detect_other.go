//go:build !windows

package i18n

// osLocale is empty outside Windows: Unix systems express the user locale
// through LC_ALL, LC_MESSAGES and LANG, which Detect reads first.
func osLocale() string { return "" }
