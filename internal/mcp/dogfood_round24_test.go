package mcp

import (
	"strings"
	"testing"
)

// Dogfood round 24: places where a page and a call still disagreed. Each test reads
// the rendered text.

// 1. `help reply` said a non-zero one-shot still answers 200 and that 204 is never
// "it failed" — while a one-shot that printed nothing answers 204 with Error-Code:
// command_failed and Exit-Code: 3. Both entries have to name that case.
func TestHelpReplySaysASilentOneShotIsA204(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply --all", "bytes_limit": 32768, "lines_limit": 100000})
	// DOGFOOD ROUND 31: the 204 entry no longer counts an exact number of cases (it
	// named five and then listed a sixth), and it now says out loud that a silent
	// SUCCESS carries no Error-Code at all, which is the fact an agent keys on.
	if !strings.Contains(page, "NO CONTENT, and it means several different things") {
		t.Errorf("the 204 entry does not say what it means:\n%s", page[:min(len(page), 2000)])
	}
	if !strings.Contains(page, "an Error-Code only") || !strings.Contains(page, "NO Error-Code") {
		t.Errorf("the 204 entry does not separate a silent success from a failed one by Error-Code")
	}
	// The 400 entry has to name the third kind: an unknown verb is unknown_directive,
	// not invalid_argument.
	if !strings.Contains(page, "UNKNOWN VERB is the third kind") || !strings.Contains(page, "unknown_directive") {
		t.Errorf("the 400 entry does not name the unknown-verb code")
	}
	// 409's refinements belong on the page that claims to define what a code means.
	for _, want := range []string{"session_not_running", "host_locked", "conflict for the rest"} {
		if !strings.Contains(page, want) {
			t.Errorf("the 409 entry does not name %q", want)
		}
	}
}

// 2. `help ext --all` taught `forwards = [...]` in its example while the key list —
// and the TOML decoder — spell it `forward`. A template copied from the example got
// no tunnel and no refusal.
func TestHelpExtNamesTheForwardKeyItReads(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "forwards = [") {
		t.Errorf("help ext --all still shows the JSON spelling `forwards = [` as a TOML key")
	}
	if !strings.Contains(page, "forward = [{") {
		t.Errorf("help ext --all does not show the `forward` key any more")
	}
}

// 3. The derived allow set was described as "type/read/key" — words that are not in
// `help capability`. A reader building an explicit allow list from them has nothing
// to paste.
func TestTheDerivedAllowSetIsNamedInRealCapabilities(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "type/read/key") || strings.Contains(page, "type, key, read") {
		t.Errorf("help ext --all still names the derived set in the short vocabulary")
	}
	for _, want := range []string{"shell.input", "shell.key", "shell.output", "forward.list"} {
		if !strings.Contains(page, want) {
			t.Errorf("help ext --all does not name the capability %q in the derived set", want)
		}
	}
}

// 4. `help ls` said a verb with no --all refuses the word, and `help apply --all`
// answered 200 "changed nothing" — one rule, two outcomes, with nothing saying whose
// flag --all was.
func TestHelpSaysWhoseFlagAllIsOnANodePage(t *testing.T) {
	s := newTestServer(t)
	lsPage := termText(t, s, map[string]any{"cmd": "help ls --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(lsPage, "IS HELP'S OWN FLAG") {
		t.Errorf("help ls does not say --all on a node page is help's own flag")
	}
	apply := termText(t, s, map[string]any{"cmd": "help apply --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(apply, "it is help's own flag") {
		t.Errorf("help apply --all does not say whose flag it is:\n%s", tailLines(apply, 3))
	}
}

// 5. A file-statement refusal printed the CHANNEL example underneath it — a read of
// `a1f3:1` with the very flag the file form had just been told it does not take.
func TestNoChannelExampleUnderAFileRefusal(t *testing.T) {
	s := newTestServer(t)
	for _, src := range []string{
		"read a1f3:1 file /tmp/x --grep a extra",
		"read a1f3:1 file --grep a /tmp/x",
	} {
		out := termText(t, s, map[string]any{"cmd": src})
		if !statusLineIs(out, "400") {
			t.Fatalf("%s: want a 400, got:\n%s", src, out)
		}
		if strings.Contains(out, "Example: read a1f3:1 --grep") {
			t.Errorf("%s: the refusal prints a channel example:\n%s", src, out)
		}
	}
}
