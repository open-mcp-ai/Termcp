//go:build windows

package tui

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetUserDefaultLocaleName = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultLocaleName")

// localeNameMax is LOCALE_NAME_MAX_LENGTH from winnt.h.
const localeNameMax = 85

// systemLocale returns the Windows display locale name (for example "zh-TW"
// or "en-US"). A failed call reports no locale, and the caller falls back to
// English.
func systemLocale() string {
	buf := make([]uint16, localeNameMax)
	n, _, _ := procGetUserDefaultLocaleName.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if n == 0 {
		return ""
	}
	// The API returns the character count including the terminating NUL.
	if int(n) > len(buf) {
		n = uintptr(len(buf))
	}
	return windows.UTF16ToString(buf[:n-1])
}
