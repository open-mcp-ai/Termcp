package mcp

import (
	"strings"
	"testing"
)

// Dogfood round 23 found five more places where a page and a call disagreed. Each
// check reads the rendered text.

// 1. A one-shot `run` whose child exits non-zero answers 200 with Exit-Code and
// Error-Code: command_failed. `help reply`'s CODES table said 200 is "bytes, or a
// document" and put failures behind 4xx/5xx, so an agent keying on the status line
// read exit 3 as success.
func TestHelpReplySaysAFailedChildIsStillA200(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "ONE-SHOT THAT EXITED NON-ZERO STILL ANSWERS 200") {
		t.Errorf("help reply does not say a failed child rides on 200:\n%s", page)
	}
	for _, want := range []string{"Exit-Code", "command_failed", "child_exit"} {
		if !strings.Contains(page, want) {
			t.Errorf("help reply's 200 entry does not name %q", want)
		}
	}
}

// 2. The price sentence said "the default window cuts it" on any page that has an
// --all variant — `help host` is 3568 bytes and fits inside 8192/200.
func TestAPageThatFitsSaysSoInsteadOfClaimingACut(t *testing.T) {
	s := newTestServer(t)
	fits := termText(t, s, map[string]any{"cmd": "help host", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(fits, "fits the default window") {
		t.Errorf("help host does not say its page fits the default window:\n%s", tailLines(fits, 4))
	}
	if strings.Contains(fits, "the default window cuts") {
		t.Errorf("help host claims the default window cuts a 3568-byte page:\n%s", tailLines(fits, 4))
	}
	big := termText(t, s, map[string]any{"cmd": "help open", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(big, "the default window cuts") {
		t.Errorf("help open no longer warns that the default window cuts its 21 KB page:\n%s", tailLines(big, 4))
	}
}

// 3. The refusal of `--tail` on a file read printed the CHANNEL example — the very
// flag it had just ruled out — because withExample reached for the verb's example.
func TestAFileFormRefusalShowsAFileExample(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{"cmd": "read a1f3:1 file /tmp/x --tail 5"})
	if !strings.Contains(out, "Example: read a1f3:1 file app.log") {
		t.Errorf("the file-form refusal does not show a file example:\n%s", out)
	}
	if strings.Contains(out, "Example: read a1f3:1 --grep") {
		t.Errorf("the file-form refusal shows the channel example it just ruled out:\n%s", out)
	}
}

// 4. `help apply --all` returned the page it already had and said nothing, so a
// caller could not tell a no-op from a dropped flag.
func TestAllOnAVerbWithNoTableSaysItChangedNothing(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{"cmd": "help apply --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(out, "--all changed nothing here") {
		t.Errorf("help apply --all is silent about the flag:\n%s", tailLines(out, 4))
	}
	// A verb WITH a table must not get the note: there --all changes the page.
	if got := termText(t, s, map[string]any{"cmd": "help read --all", "bytes_limit": 32768, "lines_limit": 100000}); strings.Contains(got, "--all changed nothing here") {
		t.Errorf("help read --all claims the flag changed nothing")
	}
}

// 5. `help ext`'s five-shape list read as the whole schema while the key list below
// it held targets, expose, channel, termcp_tool and [alias].
func TestHelpExtSaysTheShapeListIsNotTheSchema(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "Those five are the SHAPES, not the whole schema") {
		t.Errorf("help ext still presents the shape list as the whole schema")
	}
	// The keychain's role refusal is not a capability: the vocabulary page has to say
	// so where a reader looks for the name.
	capPage := termText(t, s, map[string]any{"cmd": "help capability", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(capPage, "refuses by ROLE instead") || !strings.Contains(capPage, "X-Termcp-Role: agent") {
		t.Errorf("help capability does not say the keychain refuses by role, not by a capability name")
	}
}
