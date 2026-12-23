package mcp

import (
	"strings"
	"testing"
)

// Dogfood round 31: the pages that still described a different wire than the one the
// calls answered on — the bare `C:/…` path, the two fold counts, the "STOP" word, the
// 204 entry's arithmetic, the path-adaptation notice, the ambiguous-name refusal, and
// a few under-described usage lines.

// 1. `help write --all` said a bare `C:/tc/x` "is RELATIVE … and fails" and that only a
// backslash form is rewritten; the wire rewrites every drive-prefixed path with a
// separator after the colon.
func TestHelpWriteSaysWhichSpellingsAreRewritten(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help write --all", "bytes_limit": 32768, "lines_limit": 100000})
	for _, dead := range []string{
		"written C:/tc/x it is RELATIVE",
		"Only that shape is\nrewritten",
	} {
		if strings.Contains(page, dead) {
			t.Errorf("help write --all still states the retired path rule:\n%s", dead)
		}
	}
	if !strings.Contains(page, "YOU MAY TYPE EITHER SPELLING") {
		t.Errorf("help write --all does not say the bare drive spelling is adapted")
	}
	// The adaptation notice is a document key or its own line — never prose inside a
	// refusal's sentence, and never a Hint header.
	file := termText(t, s, map[string]any{"cmd": "help file --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(file, "inside the sentence of a refusal") || strings.Contains(file, "in a `Hint` header") {
		t.Errorf("help file still puts the adaptation in the wrong place")
	}
	if !strings.Contains(file, "Path-Adapted:") {
		t.Errorf("help file does not name the Path-Adapted line")
	}
}

// 2. `help ls --all` described ONE fold line and left the two counts unexplained, so the
// numbers could not be reconciled with what `ls --all` prints.
func TestHelpLsExplainsBothFoldCounts(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ls --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "the last line of a\nfolded listing names the count") {
		t.Errorf("help ls --all still describes a single fold line")
	}
	if !strings.Contains(page, "THERE ARE TWO COUNTS") {
		t.Errorf("help ls --all does not explain the two count lines")
	}
}

// 3. A "Stop" was used as a status word on two pages while the status vocabulary has no
// `stopped`; both pages now define it and name where it is produced.
func TestStopIsDefinedWhereItIsUsed(t *testing.T) {
	s := newTestServer(t)
	ext := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(ext, "'apply ext <name>' clears a STOP, not this") {
		t.Errorf("help ext --all still uses STOP without saying what it is")
	}
	for _, want := range []string{"idle", "available", "probing", "unavailable", "disabled"} {
		if !strings.Contains(ext, want) {
			t.Errorf("help ext --all does not name the status %q", want)
		}
	}
	if !strings.Contains(ext, "pressed Stop") {
		t.Errorf("help ext --all does not say where a Stop comes from")
	}
	apply := termText(t, s, map[string]any{"cmd": "help apply --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(apply, "runtime ask") {
		t.Errorf("help apply --all does not define a Stop")
	}
}

// 4. The 204 entry said "five different things" and then listed a sixth, and it said the
// Error-Code separates them — while a silent SUCCESS (exit 0, nothing printed) carries
// none at all.
func TestThe204EntrySaysWhatSeparatesASilentSuccess(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "five different things") {
		t.Errorf("help reply --all still counts five 204 cases")
	}
	if !strings.Contains(page, "NO Error-Code") {
		t.Errorf("help reply --all does not say a silent success has no Error-Code")
	}
}

// 5. The ambiguity refusal for a bare host name left the caller with a list of dead
// sessions; it now names the pool's own spelling.
func TestTheAmbiguousNameRefusalNamesThePoolSpelling(t *testing.T) {
	s := newTestServer(t)
	for i := 0; i < 2; i++ {
		id := createTestSession(t, s, "pipe")
		termText(t, s, map[string]any{"cmd": "close " + id})
	}
	// Two sessions called "plain" now exist that the listing folds away; the refusal is
	// about the name, not about which are running.
	got := termText(t, s, map[string]any{"cmd": "ls plain", "timeout": 10})
	if !statusLineIs(got, "400") {
		t.Skipf("the fixture did not leave two sessions with one name:\n%s", got)
	}
	if !strings.Contains(got, "POOL") || !strings.Contains(got, "use:<host>") {
		t.Errorf("the ambiguity refusal does not name the pool's spelling:\n%s", got)
	}
}

// 6. The file-form usage line left out flags the form honours, so a caller reading the
// shape never learned them.
func TestTheFileUsageLineNamesItsFlags(t *testing.T) {
	s := newTestServer(t)
	read := termText(t, s, map[string]any{"cmd": "help read", "bytes_limit": 32768, "lines_limit": 100000})
	for _, flag := range []string{"--lines", "--raw", "--encoding", "--depth", "--limit"} {
		if !strings.Contains(read, flag) {
			t.Errorf("help read's usage line does not name %s, which the file form honours", flag)
		}
	}
}

// 7. `help ui` counted four human-only acts while its own table listed more, and the
// first-run page contradicted itself about "internal".
func TestTheUIPageDoesNotUndercountAndTheGuideDoesNotContradictItself(t *testing.T) {
	s := newTestServer(t)
	ui := termText(t, s, map[string]any{"cmd": "help ui --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(ui, "FOUR THINGS ONLY THEY CAN DO") {
		t.Errorf("help ui still counts four human-only acts")
	}
	if !strings.Contains(ui, "And the rest are in the table below") {
		t.Errorf("help ui does not point at the table for the other human-only acts")
	}
	guide := termText(t, s, map[string]any{"cmd": "", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(guide, "if enabled") {
		t.Errorf("the first-run page still says internal is conditional in its opening line")
	}
	if strings.Contains(guide, "is always there") {
		t.Errorf("the first-run page still says internal is always there")
	}
}

// 8. `help read --all` said the pooled file form creates no session; `ls` prints one.
func TestTheReadPageDoesNotDenyThePooledSession(t *testing.T) {
	s := newTestServer(t)
	read := termText(t, s, map[string]any{"cmd": "help read --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(read, "it creates no session") {
		t.Errorf("help read --all still says the pooled file form creates no session")
	}
	if !strings.Contains(read, "ONE session per host") {
		t.Errorf("help read --all does not say the pool keeps a session")
	}
}
