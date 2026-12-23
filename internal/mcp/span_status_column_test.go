package mcp

import (
	"strings"
	"testing"
)

// TestSpanPrintsTheStatusColumn pins the status letter in `span`'s first column.
//
// The renderer read "s" and "t" while the handler writes "status" and "time", so every
// row came back with an empty status and a 0 — and `help span` says the status column IS
// the answer to "who typed this" (dogfood round 10).
func TestSpanPrintsTheStatusColumn(t *testing.T) {
	s := newTestServer(t)
	text := termText(t, s, map[string]any{
		"cmd": "connect internal --argv printf 'HELLO\\n'",
	})
	h := handleFrom(t, text)
	waitForShellToExit(t, s, shellIDFromHandle(t, s, h))

	got := termText(t, s, map[string]any{"cmd": "span " + h})
	sawStatus := false
	for _, line := range strings.Split(got, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 2 {
			continue
		}
		if strings.TrimSpace(f[0]) != "" {
			sawStatus = true
		}
		if f[1] == "0" {
			t.Errorf("span row has no time: %q", line)
		}
	}
	if !sawStatus {
		t.Errorf("no span row carries a status letter:\n%s", got)
	}
}
