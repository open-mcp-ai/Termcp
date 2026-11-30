package mcp

import (
	"strings"
	"testing"
)

// TestAFrameRefusesASplicedReference: the payload is sent to the peer byte for byte, so a
// `$1` written inside it is not substituted — it arrives as literal text and the call
// "succeeds". With the object form (the table IS the frame) there is no reason to splice,
// so the shape is refused and the refusal shows the short form.
func TestAFrameRefusesASplicedReference(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	out := termText(t, s, map[string]any{"cmd": `call ` + h + ` {"method":"X","params":{"e":"$1"}}`})
	if !strings.HasPrefix(out, "TERM/1 400") {
		t.Fatalf("a spliced frame was accepted:\n%s", out)
	}
	if !strings.Contains(out, "ONE value") || !strings.Contains(out, "vars:") {
		t.Errorf("the refusal does not show the short form:\n%s", out)
	}
}

// TestAReferenceInAFrameIsRefusedEvenWithArgs: with args the value WAS substituted (the
// frame arrived as {"e":"x"}) — a silent splice, and the reason the rule is textual rather
// than "was this value used". It used to answer "cmd never references $1", which is false
// on its face: the caller is looking at it.
func TestAReferenceInAFrameIsRefusedEvenWithArgs(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	out := termText(t, s, map[string]any{
		"cmd":  `call ` + h + ` {"e":"$1"}`,
		"args": []any{"x"},
	})
	if !strings.Contains(out, "ONE value") || !strings.Contains(out, "vars:") {
		t.Fatalf("a value spliced into a payload was not refused as mixing:\n%s", out)
	}
	if strings.Contains(out, "nothing names") {
		t.Fatalf("the refusal blamed an unused value while the caller can see the $1 it used:\n%s", out)
	}
}

// TestADollarThatIsPartOfTheJavaScriptPasses: jQuery, a template literal, a regex — a `$`
// that is not reference-shaped is not splicing, and the object form carries it unchanged.
func TestADollarThatIsPartOfTheJavaScriptPasses(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	out := termText(t, s, map[string]any{
		"cmd":  "call " + h,
		"vars": map[string]any{"method": "Runtime.evaluate", "params": map[string]any{"expression": `$(".x").length`}},
	})
	if strings.Contains(out, "ONE value") || strings.Contains(out, "spliced") {
		t.Fatalf("a $ that is part of the JavaScript was refused as splicing:\n%s", out)
	}
}

// TestAToolCallsArgumentsRefuseASpliceToo: the two shapes a caller can write are a frame and
// a tool's arguments, and they answer the same way when a reference is mixed into them.
func TestAToolCallsArgumentsRefuseASpliceToo(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	out := termText(t, s, map[string]any{"cmd": `call ` + h + ` {"query":$1}`})
	if !strings.HasPrefix(out, "TERM/1 400") {
		t.Fatalf("a spliced tool argument was accepted:\n%s", out)
	}
}
