package mcp

import (
	"testing"
	"time"
)

// TestExtAnswerWindowOutlastsAPlausibleToolCall pins acceptance 3 of issue #328: a
// `tools/call` that legitimately takes 90 seconds must come back with its result, not with
// a protocol error. The window is a backstop for a peer that never answers — if it were
// shorter than a real tool call it would be a tool timeout wearing a protocol hat, and the
// client's own deadline is the authority on "too long".
func TestExtAnswerWindowOutlastsAPlausibleToolCall(t *testing.T) {
	if extPumpAnswerWindow <= 90*time.Second {
		t.Fatalf("the answer window is %s: a 90s tools/call would fail with a protocol error instead of returning its result", extPumpAnswerWindow)
	}
}

// TestSplitFramesCarriesThePartialLine pins the scanner: a read may stop mid-line, and the
// leftover must ride to the next read instead of being parsed as a frame of its own.
func TestSplitFramesCarriesThePartialLine(t *testing.T) {
	frames, rest := splitFrames(nil, []byte("{\"a\":1}\n{\"b\":2"))
	if len(frames) != 1 || string(frames[0]) != `{"a":1}` {
		t.Fatalf("frames = %q", frames)
	}
	if string(rest) != `{"b":2` {
		t.Fatalf("rest = %q", rest)
	}
	frames, rest = splitFrames(rest, []byte("}\n"))
	if len(frames) != 1 || string(frames[0]) != `{"b":2}` || len(rest) != 0 {
		t.Fatalf("frames = %q rest = %q", frames, rest)
	}
}

// TestSplitFramesReassemblesPrettyPrintedJSON pins the fix for the /ext freeze (2026-12-28):
// tieba-mcp and bilibili-mcp write their answers pretty-printed — one JSON-RPC message
// across many lines — and the line-based split handed every fragment to route() alone, where
// each failed to parse and was dropped as "a banner". The reply reached the channel and
// never the waiter, so initialize hung until the answer window. A frame is a JSON value,
// not a line.
func TestSplitFramesReassemblesPrettyPrintedJSON(t *testing.T) {
	pretty := "{\n  \"jsonrpc\": \"2.0\",\n  \"id\": \"tc1\",\n  \"result\": {\n    \"a\": \"}not a brace\"\n  }\n}\n"
	want := "{\n  \"jsonrpc\": \"2.0\",\n  \"id\": \"tc1\",\n  \"result\": {\n    \"a\": \"}not a brace\"\n  }\n}"
	frames, rest := splitFrames(nil, []byte(pretty))
	if len(frames) != 1 || string(frames[0]) != want {
		t.Fatalf("frames = %q", frames)
	}
	if len(rest) != 0 {
		t.Fatalf("rest = %q", rest)
	}
}

// TestSplitFramesCarriesAPartialPrettyPrintedValue pins the carry half of the same fix: a
// read may stop in the middle of a pretty-printed message, and the half value must ride to
// the next read instead of being dropped or emitted twice.
func TestSplitFramesCarriesAPartialPrettyPrintedValue(t *testing.T) {
	frames, rest := splitFrames(nil, []byte("{\n  \"jsonrpc\": \"2.0\",\n  \"id\":"))
	if len(frames) != 0 {
		t.Fatalf("frames = %q", frames)
	}
	frames, rest = splitFrames(rest, []byte(" \"tc1\",\n  \"result\": {}\n}"))
	if len(frames) != 1 || string(frames[0]) != "{\n  \"jsonrpc\": \"2.0\",\n  \"id\": \"tc1\",\n  \"result\": {}\n}" {
		t.Fatalf("frames = %q", frames)
	}
	if len(rest) != 0 {
		t.Fatalf("rest = %q", rest)
	}
}

// TestSplitFramesSkipsNonJSONNoise pins that banners and log lines still do not become
// frames, and that noise between values does not stall the values after it.
func TestSplitFramesSkipsNonJSONNoise(t *testing.T) {
	raw := []byte("server starting up\n{\"jsonrpc\":\"2.0\",\"id\":1}\nwarning: slow peer\n{\"jsonrpc\":\"2.0\",\"id\":2}\n")
	frames, rest := splitFrames(nil, raw)
	if len(frames) != 2 || string(frames[0]) != `{"jsonrpc":"2.0","id":1}` || string(frames[1]) != `{"jsonrpc":"2.0","id":2}` {
		t.Fatalf("frames = %q", frames)
	}
	if len(rest) != 0 {
		t.Fatalf("rest = %q", rest)
	}
}

// TestRewriteFrameIDChangesOnlyTheID pins the promise that a reply is the peer's bytes with
// one field swapped: a client compares answers by id, and re-encoding the rest would make a
// number the peer wrote come back spelled differently.
func TestRewriteFrameIDChangesOnlyTheID(t *testing.T) {
	got := rewriteFrameIDRaw(`{"jsonrpc":"2.0","id":"tc7","result":{"n":1.50}}`, `9`)
	want := `{"jsonrpc":"2.0","id":9,"result":{"n":1.50}}`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if v := initializeVersion([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}`)); v != "2024-11-05" {
		t.Fatalf("initializeVersion = %q", v)
	}
}
