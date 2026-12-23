package mcp

import (
	"strings"
	"testing"
)

// Dogfood round 21 left three disagreements between a page and a call. Each check
// here is one of them, read the way a caller reads: the rendered text.

// 1. `help reply` promises `Idempotent: no` "rides every failure slot". A 404 from
// notFoundSlot and a 400 the parser raised carried none, so an agent deciding whether
// a failure is retryable had to notice the absence.
func TestEveryFailureSlotCarriesIdempotentNo(t *testing.T) {
	s := newTestServer(t)
	for _, cmd := range []string{"get task nosuch", "get alias nosuch", "ls nosuchsess", "help --errors"} {
		out := termText(t, s, map[string]any{"cmd": cmd})
		if v, _ := headerValue(t, out, "Idempotent"); v != "no" {
			t.Errorf("`%s` is a failure without `Idempotent: no`:\n%s", cmd, out)
		}
	}
	// The header is a warning about retrying after a failure, not a property of a reply.
	if out := termText(t, s, map[string]any{"cmd": "ls"}); strings.Contains(out, "Idempotent") {
		t.Errorf("a success reply carries Idempotent:\n%s", out)
	}
}

// 2. `get alias nosuch` answered `404 session_not_found` / "Session 'alias' not found"
// — a collection the caller never asked about, about a node the grammar documents.
// `get` has no alias/forward/peer form, so the refusal names the verb that does.
func TestGetOnANodeItHasNoFormForNamesTheVerbThatReadsIt(t *testing.T) {
	s := newTestServer(t)
	for _, tc := range []struct{ cmd, verb string }{
		{"get alias nosuch", "ls alias"},
		{"get forward nosuch", "ls <session> forward"},
		{"get peer nosuch", "ls <session>"},
	} {
		out := termText(t, s, map[string]any{"cmd": tc.cmd})
		if strings.Contains(out, "Error-Code: session_not_found") {
			t.Errorf("`%s` still answers session_not_found:\n%s", tc.cmd, out)
		}
		if v, _ := headerValue(t, out, "Error-Code"); v != "invalid_argument" {
			t.Errorf("`%s` Error-Code = %q, want invalid_argument", tc.cmd, v)
		}
		if !strings.Contains(out, tc.verb) {
			t.Errorf("`%s` does not name `%s`:\n%s", tc.cmd, tc.verb, out)
		}
	}
	// A 400 has no pre-filled example: it would be an example of another verb.
	if out := termText(t, s, map[string]any{"cmd": "get alias nosuch"}); strings.Contains(out, "Example:") {
		t.Errorf("the node refusal carries a generic get example:\n%s", out)
	}
}

// 3. `read <sess>:0` said only `Shell 'x:0' not found`, while `get <sess>:0` said where
// the counting starts. `read` is the verb a caller reaches for first.
func TestReadOfAZeroChannelIndexSaysWhereTheCountingStarts(t *testing.T) {
	s := newTestServer(t)
	h := openPipe(t, s, "echo hi")
	sess, _, _ := strings.Cut(h, ":")
	out := termText(t, s, map[string]any{"cmd": "read " + sess + ":0"})
	if !strings.Contains(out, "START AT 1") {
		t.Errorf("read of `:0` answered a bare not-found:\n%s", out)
	}
	if !strings.Contains(out, "`"+sess+":1`") {
		t.Errorf("read of `:0` does not name the channel that exists:\n%s", out)
	}
}
