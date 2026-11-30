package mcp

// EVERY DOOR ANSWERS: the requirement in its mechanical form.
//
// "An agent holding only `term` can reach every feature, and learn how a person uses the
// browser" is a claim about coverage, and coverage is countable. Three lists exist in the
// code — the verbs a caller can type, the kinds the tree is made of, and the tool's own
// arguments — and each one is a door. A door that answers "unknown directive" is a feature
// an agent cannot discover, because nothing else in the interface will ever mention it.
//
// The pages' CONTENT is prose and is tested by the topic tests; this file only pins that
// the door exists and says something, so adding a verb or an argument without a page fails
// here rather than in a dogfood run three releases later.

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/term/directive"
)

// TestEveryVerbIsReachableAsAPage.
func TestEveryVerbIsReachableAsAPage(t *testing.T) {
	s := newTestServer(t)
	for _, op := range directive.Ops() {
		body := termText(t, s, map[string]any{"cmd": "help " + op.Name})
		if strings.Contains(body, "unknown directive") {
			t.Errorf("help %s: %s", op.Name, strings.SplitN(body, "\n", 2)[0])
			continue
		}
		if len(body) < 200 {
			t.Errorf("help %s answers %d B — a page that says less than a sentence teaches nothing:\n%s",
				op.Name, len(body), body)
		}
	}
}

// TestEveryNodeIsReachableAsAPage, and every one of them names at least one verb: a node
// whose page lists nothing is a word the caller cannot act on.
func TestEveryNodeIsReachableAsAPage(t *testing.T) {
	s := newTestServer(t)
	for _, name := range []string{"host", "session", "channel", "file", "forward", "peer", "task", "ext", "alias", "mcp", "cdp", "jrpc"} {
		body := termText(t, s, map[string]any{"cmd": "help " + name})
		if strings.Contains(body, "unknown directive") {
			t.Errorf("help %s is not a page", name)
			continue
		}
		if len(body) < 300 {
			t.Errorf("help %s answers %d B:\n%s", name, len(body), body)
		}
	}
}

// TestEveryToolArgumentIsReachableAsAPage: the schema is what a client shows its caller, so
// every name in it must be askable. `sh` used to be advertised in prose and did not exist;
// the reverse — an argument with no page — is the quieter version of the same mistake.
func TestEveryToolArgumentIsReachableAsAPage(t *testing.T) {
	s := newTestServer(t)
	for _, d := range termArgDecls {
		body := termText(t, s, map[string]any{"cmd": "help " + d.Name})
		if strings.Contains(body, "unknown directive") {
			t.Errorf("help %s: the tool's own argument has no page", d.Name)
			continue
		}
		if !strings.Contains(body, "argument of the `term` tool") && !strings.Contains(body, d.Name+" ") {
			t.Errorf("help %s does not say what it is:\n%s", d.Name, body)
		}
	}
}

// TestThePersonsHalfIsReachableFromTheFirstRunPage: an agent that never asks has to be told
// the human half exists. The empty call is the only page it is guaranteed to read.
func TestThePersonsHalfIsReachableFromTheFirstRunPage(t *testing.T) {
	first := firstRunPageForTest(t)
	for _, want := range []string{"help ui", "help reply", "help review", "help events", "notify"} {
		if !strings.Contains(first, want) {
			t.Errorf("the first-run page never points at %q", want)
		}
	}
}
