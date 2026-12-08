package extensions

import (
	"strings"
	"testing"
)

// TestAKilledProcessIsNotReportedAsAnExitCode pins the reason half of issue #364.
//
// The reason line read `exit code 4294967295: [scrcpy-mcp] Server running on stdio`. Two
// things are wrong with it and neither is the child's fault. 4294967295 is uint32(-1): the
// SSH exit-status request carries an unsigned 32-bit field, a process that was TORN DOWN
// rather than exiting sends no status at all, and what arrived at the reason line was that
// absence rendered as a number no process exits with. And the text after the colon was the
// child's own banner, so the failure read as though the banner were the cause.
//
// The reason is the only thing an author sees. It has to say what happened.
func TestAKilledProcessIsNotReportedAsAnExitCode(t *testing.T) {
	// THE SENTINEL THE WIRE PRODUCES for a status that never arrived, and the shape every
	// other "not a code" value shares: outside a byte.
	for _, code := range []int{-1, 4294967295} {
		got := endedSentence(code, "Server running on stdio")
		if strings.Contains(got, "exit code") {
			t.Errorf("code %d is reported as an exit code: %q", code, got)
		}
		if !strings.Contains(got, "ended") {
			t.Errorf("code %d does not say the process was ended: %q", code, got)
		}
	}

	// AND A REAL CODE STAYS A CODE, with the child's last words after it: that pair is what
	// sends an author to the right line of the right file.
	got := endedSentence(3, "boom")
	if !strings.HasPrefix(got, "exit code 3: ") || !strings.Contains(got, "boom") {
		t.Errorf("a real exit code must survive unchanged, got %q", got)
	}
	if got := endedSentence(0, ""); got != "exit code 0" {
		t.Errorf("a clean exit with no output = %q, want %q", got, "exit code 0")
	}
}
