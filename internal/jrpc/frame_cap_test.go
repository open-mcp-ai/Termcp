package jrpc

// ONE FRAME MUST FIT, AND "DOES NOT FIT" HAS TO BE SAID OUT LOUD.
//
// The ceiling was 1 MiB and the read was io.LimitReader: a larger reply was cut in half
// and reached the caller as "the frame is not JSON: unexpected end of JSON input" — a
// complaint about the peer's syntax when the peer had answered perfectly. Raising the
// ceiling is only half the fix; the other half is that the refusal names it.

import (
	"strings"
	"testing"
)

func TestReadReplyBodyRefusesAReplyOverTheCeiling(t *testing.T) {
	c := &Channel{cap: 8}

	got, err := c.readReplyBody(strings.NewReader("12345678"))
	if err != nil || got != "12345678" {
		t.Fatalf("a reply of exactly the ceiling must pass: %q, %v", got, err)
	}

	_, err = c.readReplyBody(strings.NewReader("123456789"))
	if err == nil {
		t.Fatal("a reply over the ceiling must be refused, not truncated")
	}
	// The caller cannot fix what the message does not name: the limit, and the knob.
	if msg := err.Error(); !strings.Contains(msg, "8 bytes") || !strings.Contains(msg, frameCapEnv) {
		t.Fatalf("the refusal must name the limit and %s: %s", frameCapEnv, msg)
	}
}

func TestFrameCapReadsTheEnvironmentAndIgnoresNonsense(t *testing.T) {
	t.Setenv(frameCapEnv, "1048576")
	if got := frameCap(); got != 1<<20 {
		t.Fatalf("environment value ignored: got %d", got)
	}
	for _, bad := range []string{"", "  ", "nope", "-5"} {
		t.Setenv(frameCapEnv, bad)
		if got := frameCap(); got != defaultFrameCap {
			t.Fatalf("%q must fall back to the default, got %d", bad, got)
		}
	}
	// ZERO MEANS NO CEILING, and it has to be distinguishable from "unset" all the way
	// down: a zero treated as the default would silently ignore the one value a caller
	// who does not want a refusal would write.
	t.Setenv(frameCapEnv, "0")
	if got := frameCap(); got >= 0 {
		t.Fatalf("0 must mean no ceiling, got %d", got)
	}
	unbounded := &Channel{cap: frameCap()}
	big := strings.Repeat("x", 4096)
	got, err := unbounded.readReplyBody(strings.NewReader(big))
	if err != nil || len(got) != len(big) {
		t.Fatalf("with no ceiling a large reply must pass whole: %d bytes, %v", len(got), err)
	}
	// A channel without an override still answers with a ceiling, never with 0 (which
	// would mean "read nothing").
	var c Channel
	if c.frameLimit() != defaultFrameCap {
		t.Fatalf("zero channel cap = %d", c.frameLimit())
	}
}
