package mcp

import (
	"os"
	"strings"
	"testing"
)

// TestNoAdviceTeachesAFrameInTheCommandLine pins the rule that a hint must not teach a
// spelling the parser refuses.
//
// THE FAILURE THIS CATCHES IS SILENT AND SELF-CONTRADICTING. `call` refuses JSON written
// into the line — the line is split into words first, so the quotes arrive at the peer as
// something else — and it refuses it by name, pointing at `args`. But the refusal for a
// bad `--file` path ended with "pass the frame inline when it is short", the refusal for a
// bad `@<path>` ended with `call <peer> '{"method":"…"}'`, and the jrpc/cdp pages taught
// the same thing on their front page. A caller that followed any of them was refused by
// the other message, with no way to tell which one held the rule.
//
// The check is on the SOURCE TEXT of the hints, because that is where the advice lives: a
// Go string that spells a frame into a command line is the defect, whether or not a test
// happens to execute the branch that returns it.
func TestNoAdviceTeachesAFrameInTheCommandLine(t *testing.T) {
	// The shapes a frame written into the line takes. Each is a `call` followed by a
	// quoted JSON object, or the generic placeholder that stands for one — exactly what
	// the parser refuses.
	bad := []string{
		`'{"method"`, `'{"jsonrpc"`, `'{"cmd"`, `'{"query"`,
		`'<frame>'`, `'<json-rpc frame>'`, `'<json-args>'`,
	}
	files := []string{
		"term_jrpc.go", "term_peer.go", "term_cdp.go", "term_render.go",
		"term_mcp.go", "term_mcp_tools.go", "term_mcp_prompts.go",
		"ext_stdio_tools.go",
	}
	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(raw)
		for _, shape := range bad {
			if i := strings.Index(src, shape); i >= 0 {
				line := strings.Count(src[:i], "\n") + 1
				t.Errorf("%s:%d teaches a frame written into the command line (%s), and the parser refuses "+
					"that spelling — the advice and the refusal contradict each other, so a caller that "+
					"follows one is refused by the other", name, line, shape)
			}
		}
	}
}

// TestTheRefusedSpellingIsNotTaughtByAnyHelpPage is the same rule for the pages a caller
// reads before writing anything.
func TestTheRefusedSpellingIsNotTaughtByAnyHelpPage(t *testing.T) {
	s := newTestServer(t)
	for _, page := range []string{"jrpc", "cdp", "mcp", "peer", "call"} {
		body := termText(t, s, map[string]any{
			"cmd": "help " + page, "bytes_limit": float64(32768), "lines_limit": float64(2000),
			"total_bytes_limit": float64(65536),
		})
		for _, shape := range []string{`'<frame>'`, `'{"method"`, `'<json-rpc frame>'`} {
			if strings.Contains(body, shape) {
				t.Errorf("help %s teaches %s, which the parser refuses; a frame is DATA — args, or a file",
					page, shape)
			}
		}
	}
}

// TestAFlagThatWouldChangeNothingIsRefused pins `help ls`'s own rule against the verb it
// is about.
//
// THE PAGE SAYS the word is refused rather than accepted-and-ignored ("`read --all` is
// unknown flag for read, because a flag that parses and does nothing answers a different
// question than the one asked"). But `ls --json` and `ls --tools` were declared for every
// listing and only the extension one consults them: `ls --json` answered PROSE to a caller
// waiting for JSON, and the caller had no way to tell that the flag had been dropped. A
// dogfood reader reported it as a contract the page states and the code does not keep.
func TestAFlagThatWouldChangeNothingIsRefused(t *testing.T) {
	s := newTestServer(t)
	for _, cmd := range []string{"ls --json", "ls --tools", "ls host --json"} {
		out := termText(t, s, map[string]any{"cmd": cmd})
		if !strings.HasPrefix(out, "TERM/1 400") {
			t.Errorf("%q was accepted; a flag with no effect on this listing is exactly what the page refuses:\n%s",
				cmd, out)
			continue
		}
		if !strings.Contains(out, "`ls ext`") {
			t.Errorf("the refusal for %q does not name the listing that takes the flag:\n%s", cmd, out)
		}
	}
	// THE FLAG STILL REACHES THE EXTENSION LISTING, which is the half a fix could remove by
	// accident. This server has no extensions configured, so the answer is the "nothing
	// here" reply — the point is that it is not the flag refusal.
	if out := termText(t, s, map[string]any{"cmd": "ls ext --json"}); strings.Contains(out, "is a flag of") {
		t.Errorf("`ls ext --json` is refused as a flag of the wrong listing:\n%s", out)
	}
}

// TestAZeroChannelIndexIsToldWhereTheCountingStarts is the second door the same mistake
// reaches.
//
// `<session>:0` reads as "the first channel" to anyone counting from zero, and a handle
// whose index is 0 is read as the session itself — so the lookup falls through to
// `Shell 'x:0' not found`, a 404 about a name the caller believes it copied correctly.
// Without the sentence, the next thing an agent does is blame its own quoting.
func TestAZeroChannelIndexIsToldWhereTheCountingStarts(t *testing.T) {
	s := newTestServer(t)
	h := handleFrom(t, termText(t, s, map[string]any{"cmd": "open internal"}))
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	sess := h[:strings.Index(h, ":")]
	out := termText(t, s, map[string]any{"cmd": "input " + sess + ":0 $1", "args": []any{"hi"}})
	if !strings.Contains(out, "START AT 1") {
		t.Errorf("a zero index answered a bare not-found, so the caller reads it as a typo:\n%s", out)
	}
	if !strings.Contains(out, "`"+sess+":1`") {
		t.Errorf("the reply does not name the channel that exists:\n%s", out)
	}
}
