//go:build !windows

package tui

import "os"

// systemLocale returns the POSIX locale the "auto" choice resolves through:
// LC_ALL first, then LC_MESSAGES, then LANG. The first non-empty one wins;
// empty means no locale is configured and the caller falls back to English.
func systemLocale() string {
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(name); v != "" {
			return v
		}
	}
	return ""
}
