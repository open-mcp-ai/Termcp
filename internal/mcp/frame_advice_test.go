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
