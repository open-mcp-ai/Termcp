package mcp

import (
	"strings"
	"testing"
)

// TestAWholeTableFrameKeepsItsJSONTypes pins the defect the frame route had.
//
// `framesFromTheBag` turns a `call` with no reference into the frame its table describes.
// It used to rebuild that frame from `Vars`, which holds each value as TEXT — and text
// cannot tell the string "2.0" from the number 2.0. So every `{"jsonrpc":"2.0",…}` a
// caller sent as a table arrived at the peer as `{"jsonrpc":2.0,…}`: valid JSON, wrong
// type, and the peer answered a parse error about a frame the caller never wrote.
//
// The rule is that a value goes back out as the type it came in as, because the caller
// wrote a JSON document and this layer's only job is to stop it having to be escaped.
func TestAWholeTableFrameKeepsItsJSONTypes(t *testing.T) {
	win, derr := parseTermArgs(map[string]any{
		"cmd": "call s1:0",
		"args": map[string]any{
			"jsonrpc": "2.0",
			"id":      float64(1),
			"method":  "tools/list",
		},
	})
	if derr != nil {
		t.Fatalf("parse args: %v", derr)
	}
	cmd, out := framesFromTheBag("call s1:0", win)
	if !strings.HasSuffix(cmd, " $"+frameSlotName) {
		t.Fatalf("the table was not taken as the frame: cmd = %q", cmd)
	}
	got := out.Vars[frameSlotName]
	if !strings.Contains(got, `"jsonrpc":"2.0"`) {
		t.Errorf("the string \"2.0\" came back as something else, so the frame was rewritten:\n  %s", got)
	}
	if !strings.Contains(got, `"id":1`) {
		t.Errorf("the number 1 did not survive the round trip:\n  %s", got)
	}
}
