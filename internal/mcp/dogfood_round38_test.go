package mcp

import (
	"strings"
	"testing"
)

// Round 38 (dogfood round 6): four findings the reader raised after the round-5
// text fixes. Each was observed with only the term tool; the page (or the reply's
// Path header) is the side that was wrong. See docs/agents/interface-alignment.md.

// 1. The refusal for a `$` spliced into a shell LINE carried the DATA sentence for
// the frame form only, so a reader could still conclude that a `$` anywhere near a
// shell line is the same mistake.
func TestTheRunSpliceRefusalSaysAValueIsSafe(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{"cmd": "run a1f3:1 echo $1", "args": []any{"hi"}})
	if !statusLineIs(out, "400") {
		t.Fatalf("a variable spliced into a shell line was accepted:\n%s", out)
	}
	if !strings.Contains(out, "a variable cannot sit inside a payload") {
		t.Errorf("the run-side refusal no longer names the mistake:\n%s", out)
	}
	if !strings.Contains(out, "A $ INSIDE a value is DATA") {
		t.Errorf("the run refusal leaves the value side unqualified:\n%s", out)
	}
}

// 2. The entry page is the only page a fresh caller is guaranteed to read, and it
// said where shell text goes without saying that a `$` inside a value is a character.
func TestTheGuideSaysADollarInAValueIsData(t *testing.T) {
	s := newTestServer(t)
	got := termGuideBody(t, s)
	if !strings.Contains(got, "INSIDE a value is DATA") {
		t.Errorf("the entry page never states the one rule a caller cannot derive:\n%s", firstLines(got, 60))
	}
}

// 3. `Path:` on a refusal raised BEFORE substitution echoed the sentinel table's
// placeholder (`{"text":__hole_7706…_0__}`) — a string the caller never typed, while
// `help reply` promises Path is shown as EXPANDED.
func TestARefusalPathShowsTheExpandedLine(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{
		"cmd":  `call a1f3 cdp:1 {"text":$1}`,
		"args": []any{"hi"},
	})
	if !statusLineIs(out, "400") {
		t.Fatalf("a splice into the line was accepted:\n%s", out)
	}
	if strings.Contains(out, "__hole_") {
		t.Errorf("the refusal echoed the substitution placeholder:\n%s", firstLines(out, 6))
	}
	if !strings.Contains(out, `Path: call a1f3 cdp:1 {"text":hi}`) {
		t.Errorf("the refusal's Path is not the line as it read after substitution:\n%s", firstLines(out, 6))
	}
}

// 4. `help mcp` documented what an unreachable endpoint answers; `help jrpc` and
// `help cdp` said nothing, so a reader had to guess whether the ssh wording would
// appear on those doors.
func TestTheOtherPeerPagesSayWhatADeadEndpointAnswers(t *testing.T) {
	s := newTestServer(t)
	for _, page := range []string{"help jrpc", "help cdp"} {
		got := termText(t, s, map[string]any{"cmd": page})
		if !strings.Contains(got, "500 connection_failed") {
			t.Errorf("%s does not say what an unreachable endpoint answers:\n%s", page, firstLines(got, 8))
		}
		if !strings.Contains(got, "far end's own dial error") {
			t.Errorf("%s does not say the reply carries the dial error:\n%s", page, firstLines(got, 8))
		}
	}
}
