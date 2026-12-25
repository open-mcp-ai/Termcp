package mcp

import (
	"strings"
	"testing"
)

// Round 39 (dogfood round 7): the round-7 reader confirmed the round-6 fixes and
// raised two residuals. Both are TEXT defects the code contradicts. See
// docs/agents/interface-alignment.md.

// 1. The refusal for a `$NAME` with no value advised "drop the $ so the shell
// expands it" — advice that is false in BOTH states the message fires in: `vars`
// is in use (so nothing is the shell's), or the `$` sits in a region no shell
// reads (`call h1 cdp:1 $FRAME`). Following it changed the line and taught
// nothing: the shell still received the `$` as data.
func TestTheUndefinedVarsRefusalAdvisesWhatActuallyWorks(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{
		"cmd":  `run a1f3:1 $FOO`,
		"vars": map[string]any{"OTHER": "1"},
	})
	if !statusLineIs(out, "400") {
		t.Fatalf("an undefined $FOO in a value region was accepted:\n%s", out)
	}
	if !strings.Contains(out, "no named table defines $FOO") {
		t.Errorf("the refusal no longer names the missing variable:\n%s", out)
	}
	if strings.Contains(out, "drop the $") {
		t.Errorf("the refusal tells the caller to drop a $ that no shell would expand:\n%s", out)
	}
	// The frame form is the other state the message fires in, and there is no shell
	// on that door at all.
	frame := termText(t, s, map[string]any{
		"cmd":  `call a1f3 cdp:1 $FRAME`,
		"vars": map[string]any{"OTHER": "1"},
	})
	if !statusLineIs(frame, "400") || strings.Contains(frame, "drop the $") {
		t.Errorf("the frame-side refusal repeats the same impossible advice:\n%s", frame)
	}
}

// 2. `help cdp` and `help mcp` showed the dial error an unreachable endpoint
// answers; `help jrpc` said the reply carries the far end's dial error but never
// showed one, so a reader had to guess whether this door really spoke the same
// way.
func TestTheJrpcPageShowsTheDialErrorItPromises(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help jrpc"})
	if !strings.Contains(page, "500 connection_failed") {
		t.Errorf("`help jrpc` does not say what an unreachable endpoint answers:\n%s", firstLines(page, 8))
	}
	if !strings.Contains(page, "connect: connection refused") {
		t.Errorf("`help jrpc` promises a dial error without showing one:\n%s", page)
	}
	if strings.HasPrefix(page, "TERM/1 206 ") {
		t.Errorf("`help jrpc` outgrew its default window:\n%s", firstLines(page, 3))
	}
}

// 3. `help cmd` — the page sharing the name of the argument every caller types
// first — carried one sentence and no grammar. The rules (references are whole
// words, statements joined by `;`, `|` only in the copy and connect|notify pair)
// were spread over the home guide and `help run`, so the obvious page answered
// nothing.
func TestTheCmdPageStatesTheGrammarItNames(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{"cmd": "help cmd"})
	if !strings.Contains(out, "did not survive the transport") {
		t.Fatalf("`help cmd` lost its subject:\n%s", out)
	}
	for _, want := range []string{"WHOLE word", ";", "|"} {
		if !strings.Contains(out, want) {
			t.Errorf("`help cmd` says nothing about %q:\n%s", want, out)
		}
	}
}

// 4. `help args` and `help cdp` described the no-`$` shorthand at two different
// scopes ("the whole table" vs "exactly one object in args / one object in vars"),
// so a reader could not tell which one the code implements: TakeFrame takes a
// single positional object as the frame and otherwise the named table key for key.
// ROUND 8: the pages must agree on BOTH halves — one object in args, and the named
// entries merging key for key.
func TestTheArgsPageAndTheCdpPageDescribeOneShorthand(t *testing.T) {
	s := newTestServer(t)
	for _, page := range []string{"help args", "help cdp"} {
		got := termText(t, s, map[string]any{"cmd": page})
		if !strings.Contains(got, "one object in") {
			t.Errorf("%s dropped the one-object half of the shorthand:\n%s", page, firstLines(got, 8))
		}
		if !strings.Contains(got, "merge") {
			t.Errorf("%s describes the shorthand without the merge:\n%s", page, firstLines(got, 8))
		}
	}
}
