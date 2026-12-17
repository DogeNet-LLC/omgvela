//go:build windows

package i18n

import (
	"syscall"
	"unsafe"
)

// muiLanguageName is MUI_LANGUAGE_NAME from winnls.h.
const muiLanguageName = 0x8

var procGetUserPreferredUILanguages = syscall.NewLazyDLL("kernel32.dll").NewProc("GetUserPreferredUILanguages")

// osLocale returns the user's first display language (for example "zh-TW"),
// or "" when it cannot be determined. The regional-format locale is a
// different setting and does not choose the interface language.
func osLocale() string {
	if procGetUserPreferredUILanguages.Find() != nil {
		return ""
	}
	var count, size uint32
	if r, _, _ := procGetUserPreferredUILanguages.Call(muiLanguageName, uintptr(unsafe.Pointer(&count)), 0, uintptr(unsafe.Pointer(&size))); r == 0 || size == 0 {
		return ""
	}
	buf := make([]uint16, size)
	if r, _, _ := procGetUserPreferredUILanguages.Call(muiLanguageName, uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}
