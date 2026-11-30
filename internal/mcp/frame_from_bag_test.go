package mcp

import (
	"strings"
	"testing"
)

// TestACallTakesItsFrameFromTheBagWithoutAName: naming a value you use once is the step
// where a forgetful caller gets "cmd never references FRAME", and escaping the frame into
// the command line is the step where a quote inside a JavaScript expression breaks it.
func TestACallTakesItsFrameFromTheBagWithoutAName(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{
		"cmd":  "call use:nosuch cdp:1@abc",
		"vars": map[string]any{"method": "Runtime.evaluate", "params": map[string]any{"expression": "1+1"}},
	})
	// The frame reached the dispatcher: the refusal is about the missing session, not
	// about an unreferenced value.
	if strings.Contains(out, "nothing names") {
		t.Fatalf("the frame in `vars` was refused as an unused value:\n%s", out)
	}
	if !strings.Contains(out, "cdp") && !strings.Contains(out, "session") {
		t.Fatalf("the call did not reach the peer dispatcher:\n%s", out)
	}
}
