package mcp

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/pkg/api"
)

// Round 13 §2 W1 — `help use` says the pool's session is not one of the sessions
// opened on a profile, and `ls internal` answered 400 naming the pool's containers as
// the sessions opened on it, so the rule could not be used to filter the id list.
func TestLsOfAProfileNeverNamesAPoolContainer(t *testing.T) {
	s := newTestServer(t)
	res := s.runWithArgs("run use internal $1", "echo hi")
	if len(res.slots) != 1 || res.slots[0].Code != 200 {
		t.Fatalf("run use internal failed: %+v", res.slots)
	}
	containers := useContainers(t, s)
	if len(containers) != 1 {
		t.Fatalf("want one pool container, got %d", len(containers))
	}
	poolID := containers[0].ID

	// Only the pool container exists on that profile: the word names no session of the
	// caller's, and the refusal says where the pool's own record is addressable.
	only := termText(t, s, map[string]any{"cmd": "ls internal"})
	if !statusLineIs(only, "404") {
		t.Errorf("ls internal with only a pool container is not 404:\n%s", only)
	}
	if strings.Contains(only, poolID) {
		t.Errorf("ls internal names the pool's container as a session on the profile:\n%s", only)
	}
	if !strings.Contains(only, "ls use:internal") {
		t.Errorf("the refusal does not point at the pool's own record:\n%s", only)
	}

	// With a session of the caller's own on the profile, that one is listed and the
	// pool's container is not.
	own := createTestSession(t, s, api.ModePipe)
	got := termText(t, s, map[string]any{"cmd": "ls internal"})
	if !statusLineIs(got, "200") {
		t.Errorf("ls internal with one session of the caller's own is not 200:\n%s", got)
	}
	if !strings.Contains(got, own) {
		t.Errorf("ls internal does not list the session opened on that profile:\n%s", got)
	}
	if strings.Contains(got, poolID) {
		t.Errorf("ls internal still names the pool's container:\n%s", got)
	}
}

// Round 13 §2 W2/W3 — the pool's record outlives the container, and `ls use:<host>` /
// `get use:<host>` answered 404 "no pooled session yet" about a record `get <id>`
// printed as `name: use:internal`. They now reach the retained record, and several of
// them is the ambiguity 400 that names their ids.
func TestUseHostLocatorReachesTheRetainedRecord(t *testing.T) {
	s := newTestServer(t)
	if res := s.runWithArgs("run use internal $1", "echo one"); len(res.slots) != 1 || res.slots[0].Code != 200 {
		t.Fatalf("run use internal failed: %+v", res.slots)
	}
	first := useContainers(t, s)
	if len(first) != 1 {
		t.Fatalf("want one pool container, got %d", len(first))
	}
	firstID := first[0].ID
	if out := termText(t, s, map[string]any{"cmd": "close use:internal"}); !statusLineIs(out, "204") {
		t.Fatalf("close use:internal is not 204:\n%s", out)
	}

	ls := termText(t, s, map[string]any{"cmd": "ls use:internal"})
	if !statusLineIs(ls, "200") || !strings.Contains(ls, firstID) {
		t.Errorf("ls use:<host> does not reach the retained record:\n%s", ls)
	}
	get := termText(t, s, map[string]any{"cmd": "get use:internal", "bytes_limit": 4000})
	if !statusLineIs(get, "200") || !strings.Contains(get, "name: use:internal") || !strings.Contains(get, "status: exited") {
		t.Errorf("get use:<host> does not reach the retained record:\n%s", get)
	}

	// A second run after the close makes a fresh container; closing it leaves TWO
	// retained records under one name — the 400 that names their ids, not a 404.
	if res := s.runWithArgs("run use internal $1", "echo two"); len(res.slots) != 1 || res.slots[0].Code != 200 {
		t.Fatalf("second run use internal failed: %+v", res.slots)
	}
	second := useContainers(t, s)
	if len(second) != 1 {
		t.Fatalf("want one live pool container, got %d", len(second))
	}
	secondID := second[0].ID
	if out := termText(t, s, map[string]any{"cmd": "close use:internal"}); !statusLineIs(out, "204") {
		t.Fatalf("second close use:internal is not 204:\n%s", out)
	}
	if firstID == secondID {
		t.Fatalf("the pool reused the closed container's id")
	}
	for _, cmd := range []string{"ls use:internal", "get use:internal"} {
		out := termText(t, s, map[string]any{"cmd": cmd})
		if !statusLineIs(out, "400") {
			t.Errorf("%s with two retained records is not the 400 naming their ids:\n%s", cmd, out)
			continue
		}
		if !strings.Contains(out, firstID) || !strings.Contains(out, secondID) {
			t.Errorf("%s does not name both ids:\n%s", cmd, out)
		}
	}
}

// Round 13 §2 W4/W5 + §3 M3 — three pages put the pool's session in `ls` as "the host
// in column 3" with the "no live channel" note, and `ls --all` printed `<id>:1  exited
// pipe  ...` (column 3 is the mode) with no note. The pages now say which listing
// prints the row, which prints the channels, and where the note can appear.
func TestThePagesSayWhichListingPrintsAPooledContainer(t *testing.T) {
	s := newTestServer(t)
	read := helpPageText(t, s, "read")
	if strings.Contains(read, "the host in column 3") {
		t.Errorf("help read --all still puts the pool's session in column 3 of a table:\n%s", read)
	}
	if !strings.Contains(read, "ONE session per host") || !strings.Contains(read, "leaves no session record") {
		t.Errorf("help read --all lost the pool sentence or still denies the record:\n%s", read)
	}
	run := helpPageText(t, s, "run")
	if !strings.Contains(run, "WHILE THAT\nSESSION RUNS") && !strings.Contains(run, "WHILE THAT SESSION RUNS") {
		t.Errorf("help run --all does not say when the session row is printed:\n%s", run)
	}
	if strings.Contains(run, "always reaches the pool") {
		t.Errorf("help run --all still calls use:<host> the infallible spelling:\n%s", run)
	}
	if !strings.Contains(run, "3rd column is the host") {
		t.Errorf("help run --all no longer says which column is the host:\n%s", run)
	}
	use := helpPageText(t, s, "use")
	if strings.Contains(use, "always reaches the pool") {
		t.Errorf("help use --all still calls use:<host> the infallible spelling:\n%s", use)
	}
	if !strings.Contains(use, "retained record") {
		t.Errorf("help use --all does not say the locator reaches a retained record:\n%s", use)
	}
	ls := helpPageText(t, s, "ls")
	if !strings.Contains(ls, "the note is not there either") {
		t.Errorf("help ls --all does not say the note is only on the session row:\n%s", ls)
	}
	guide := termGuideBody(t, s)
	if strings.Contains(guide, "A pooled session still appears in `ls`") {
		t.Errorf("the guide still describes a pool row ls does not print:\n%s", guide)
	}
	if !strings.Contains(guide, "While the pool's session runs, `ls` prints its row") {
		t.Errorf("the guide does not say when the pool's row is printed:\n%s", guide)
	}
	if !strings.Contains(guide, "name: use:<host>") {
		t.Errorf("the guide lost the name get prints:\n%s", guide)
	}
}

// Round 13 §3 M1 — no page said how to get the first-run guide again, or that `{}` is
// a directive rather than the guide.
func TestTheHelpIndexSaysHowToPrintTheGuideAgain(t *testing.T) {
	s := newTestServer(t)
	index := termText(t, s, map[string]any{"cmd": "help", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(index, "Call term with no `cmd` to print the guide again") {
		t.Errorf("the help index does not say an empty call prints the guide:\n%s", index)
	}
	if !strings.Contains(index, "a `cmd` of `{}` is read as a directive") {
		t.Errorf("the help index does not say curly braces are a directive:\n%s", index)
	}
}

// Round 13 §3 M2 — `help version` classified `vX.Y.Z`, `-rc.N` and the pseudo-version,
// and had no rule for the `+dirty` an rc tag carries when the tree has changes.
func TestHelpVersionClassifiesARcTagWithDirty(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "version")
	if !strings.Contains(page, "v0.2.11-rc.1+dirty") {
		t.Errorf("help version does not name the rc+dirty form:\n%s", page)
	}
	if !strings.Contains(page, "is that rc's tag plus uncommitted changes") {
		t.Errorf("help version does not say what rc+dirty means:\n%s", page)
	}
}

// Round 13 §3 M4 — `get internal` (404 + saved-profile hint) and `ls internal` (400
// naming the sessions) answered the same ambiguous word differently, undocumented.
func TestTheGetPageSaysProfileWordsAnswer404WhereLsAnswers400(t *testing.T) {
	s := newTestServer(t)
	get := helpPageText(t, s, "get")
	if !strings.Contains(get, "SAVED PROFILE BUT NO SESSION") || !strings.Contains(get, "answers 404 session_not_found") {
		t.Errorf("help get --all does not say a profile word with no session is a 404:\n%s", get)
	}
	if !strings.Contains(get, "`ls <name>` is the call that answers the 400") {
		t.Errorf("help get --all does not name the call that answers the 400:\n%s", get)
	}
}
