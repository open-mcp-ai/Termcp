package mcp

import (
	"strings"
	"testing"
)

// Round 37 (dogfood round 5): the pages and the refusal the $409/$410 fixes left
// behind. Every claim was first observed by a fresh reader with only the term tool;
// the page is the side that was wrong. See docs/agents/interface-alignment.md.

// 1. The refusal on a $ spliced into the LINE said "Both are the same mistake" right
// before telling the reader to put the frame in a value — which is where a $ is data.
func TestTheSpliceRefusalSaysAValueIsSafe(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	out := termText(t, s, map[string]any{"cmd": `call ` + h + ` {"method":"$TEXT"}`})
	if !statusLineIs(out, "400") {
		t.Fatalf("a reference spliced into the line was accepted:\n%s", out)
	}
	if !strings.Contains(out, "A $ INSIDE a value is DATA") {
		t.Errorf("the refusal still lets the reader think a $ in a value is the same mistake:\n%s", out)
	}
	if !strings.Contains(out, "THIS PAYLOAD IS THE LINE") {
		t.Errorf("the refusal no longer says which side the splice was written on:\n%s", out)
	}
}

// 2. `help args` said "a string is sent verbatim" but never that a $NAME inside a
// value is not read as a reference — the reader proved it only by experiment.
func TestHelpArgsSaysADollarInAValueIsData(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{"cmd": "help args"})
	if !strings.Contains(got, "inside a value is DATA") {
		t.Errorf("`help args` does not state that a $ in a value is data:\n%s", firstLines(got, 8))
	}
}

// 3. `help mcp` promised the mount and said nothing about what an unreachable
// endpoint answers — the reader could not tell whether ssh wording would appear.
func TestTheMcpPageSaysWhatAnUnreachableEndpointAnswers(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{"cmd": "help mcp"})
	if !strings.Contains(got, "500 connection_failed") {
		t.Errorf("`help mcp` does not say what a dead endpoint answers:\n%s", firstLines(got, 8))
	}
	if !strings.Contains(got, "far end's own dial error") {
		t.Errorf("`help mcp` does not say the reply carries the dial error:\n%s", firstLines(got, 8))
	}
}

// 4. `help best-practices --errors` counted the spliced-$ failure and stopped at
// "use the object form above" — where a $ is safe — without saying so.
func TestTheErrorDigestSaysTheObjectFormIsWhereADollarIsSafe(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{"cmd": "help best-practices --errors"})
	if !strings.Contains(got, "a $ inside a value is just a character") {
		t.Errorf("the spliced-$ entry still leaves the object form unqualified:\n%s", firstLines(got, 30))
	}
}

// 5. Reader-facing prose carried internal round and ticket numbers a fresh reader
// cannot resolve (`round 35`, `#357`, `issue #177`).
func TestThePagesCarryNoInternalTicketNumbers(t *testing.T) {
	s := newTestServer(t)
	for _, page := range []string{"help read", "help get", "help write", "help open --all", "help shell"} {
		got := termText(t, s, map[string]any{"cmd": page})
		for _, internal := range []string{"round 33", "round 35", "(#357)", "issue #177"} {
			if strings.Contains(got, internal) {
				t.Errorf("%s still names %q to a reader:\n%s", page, internal, firstLines(got, 4))
			}
		}
	}
}
