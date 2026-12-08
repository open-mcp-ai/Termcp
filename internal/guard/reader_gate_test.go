package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheDeadTransitionAndReaderRegistrationShareOneToken pins the ORDERING that
// makes the session's WaitGroup legal.
//
// doneWG.Wait must not race doneWG.Add. The re-check in createChildShell and the
// Add inside startReaders are two steps, so markDead could store closing and sample
// the counter between them — an Add on the far side of a Wait that already saw
// zero. The fix is a one-slot token both sides hold across their store/Add. Remove
// either half and the race comes back; this gate reads the two functions and says
// so, rather than waiting for a loaded runner to lose the lottery.
func TestTheDeadTransitionAndReaderRegistrationShareOneToken(t *testing.T) {
	root := filepath.Join("..", "..")
	sessionPath := filepath.Join(root, "internal", "session", "session.go")
	shellsPath := filepath.Join(root, "internal", "session", "shells.go")

	sessionSrc := readSource(t, sessionPath)
	shellsSrc := readSource(t, shellsPath)

	// The DEAD transition stores closing under the token, and the Wait follows
	// AFTER the release (a Wait under the token would deadlock against the very
	// registration it is waiting for).
	markDead := between(t, sessionSrc, "func (s *Session) markDeadLocked(", "\n\ts.deadOnce.Do(")
	for _, want := range []string{"s.enterReaders()", "s.closing.Store(true)", "s.leaveReaders()"} {
		if !strings.Contains(markDead, want) {
			t.Errorf("markDeadLocked no longer orders closing against reader registration: missing %q", want)
		}
	}
	if got := strings.Index(markDead, "s.closing.Store(true)"); got < 0 ||
		got < strings.Index(markDead, "s.enterReaders()") ||
		got > strings.Index(markDead, "s.leaveReaders()") {
		t.Error("closing must be stored between enterReaders and leaveReaders")
	}

	// beginClosing is the other writer of closing (the deferred-close path).
	beginClosing := between(t, sessionSrc, "func (s *Session) beginClosing()", "\n\tif !first {")
	if !strings.Contains(beginClosing, "s.enterReaders()") || !strings.Contains(beginClosing, "s.leaveReaders()") {
		t.Error("beginClosing can set closing without the reader gate; a registration past its re-check can still Add")
	}

	// createChildShell holds the token from the re-check through startReaders.
	register := between(t, shellsSrc, "func (s *Session) createChildShell(", "\ts.notifyChildChange()")
	if !strings.Contains(register, "s.enterReaders()") {
		t.Fatal("createChildShell no longer takes the reader gate")
	}
	if got, end := strings.Index(register, "s.enterReaders()"), strings.LastIndex(register, "s.leaveReaders()"); end < got {
		t.Error("createChildShell never releases the reader gate")
	}
	if got, add := strings.Index(register, "cs.startReaders()"), strings.LastIndex(register, "s.leaveReaders()"); got < 0 || got > add {
		t.Error("startReaders must run INSIDE the token: an Add outside it is the race")
	}
}

func readSource(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// between slices out src[marker:end) and fails loudly when either end is missing,
// so a renamed function reads as "the gate cannot see what it guards" rather than
// as a passing test that checked "".
func between(t *testing.T, src, marker, end string) string {
	t.Helper()
	i := strings.Index(src, marker)
	if i < 0 {
		t.Fatalf("marker %q not found; the gate is looking at the wrong code", marker)
	}
	rest := src[i+len(marker):]
	j := strings.Index(rest, end)
	if j < 0 {
		t.Fatalf("terminator %q not found after %q", end, marker)
	}
	return rest[:j]
}
