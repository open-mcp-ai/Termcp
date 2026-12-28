package mcp

import (
	"strings"
	"testing"
	"time"
)

// TestEmptyReadEndsOnTheQuietWindow pins issue #307: a read with nothing new returns
// as soon as the channel is quiet, not when the caller's timeout runs out.
func TestEmptyReadEndsOnTheQuietWindow(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	awaitPtyReady(t, s, h)

	// The read under test is the empty-window case, so the start-up output has to be
	// gone first — established by the server's own 204, not by a sleep.
	awaitQuiet(t, s, h)

	start := time.Now()
	got := termText(t, s, map[string]any{"cmd": "read " + h, "timeout": float64(30)})
	elapsed := time.Since(start)
	if !strings.HasPrefix(got, "TERM/1 204") {
		t.Fatalf("an empty read must answer 204:\n%s", got)
	}
	if elapsed > 5*time.Second {
		t.Errorf("an empty read spent %v of a 30s window; it must end when the stream is quiet", elapsed)
	}
	if v, ok := headerValue(t, got, "Completion"); !ok || v != "quiet" {
		t.Errorf("an empty read that ended on quiet must say so (Completion=%q present=%v):\n%s", v, ok, got)
	}
	if !strings.Contains(got, "Content-Range: bytes */") {
		t.Errorf("the 204 must still carry the cursor:\n%s", got)
	}
}

// TestReadWaitSpendsTheWholeWindow pins the escape hatch: --wait keeps the long poll.
//
// THE CHANNEL IS A PROGRAM WITH NO PROMPT, not a shell. A shell repaints its prompt in
// chunks, and the last chunk can land after awaitQuiet's settle - measured once in a
// loaded `-race` run of the whole suite: this test read 573 bytes of prompt 717ms into
// its own window and called the long poll broken. `sleep` prints nothing at all, so the
// window is empty by construction and the assertion is about --wait alone.
func TestReadWaitSpendsTheWholeWindow(t *testing.T) {
	s := newTestServer(t)
	text := termText(t, s, map[string]any{"cmd": "connect internal --argv sleep 30"})
	if !strings.HasPrefix(text, "TERM/1 200 OK") {
		t.Fatalf("connect internal --argv sleep failed:\n%s", text)
	}
	h := handleFrom(t, text)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	awaitQuiet(t, s, h)

	start := time.Now()
	got := termText(t, s, map[string]any{"cmd": "read " + h + " --wait", "timeout": float64(1.5)})
	elapsed := time.Since(start)
	if !strings.HasPrefix(got, "TERM/1 204") {
		t.Fatalf("an empty long poll must answer 204:\n%s", got)
	}
	if elapsed < time.Second {
		t.Errorf("--wait returned after %v of a 1.5s window; it must spend the window", elapsed)
	}
	if _, ok := headerValue(t, got, "Completion"); ok {
		t.Errorf("a window that ran out did not end on quiet:\n%s", got)
	}
}
