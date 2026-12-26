package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/pkg/api"
)

// ROUND 14. Five accidents in the code (W1, W3, W4, W7, M3) and seven sentences that
// promised more than the behaviour gives (W2, W5, W6, M1, M2, M4, M5). One pin each.

// W1 — `help reply` says a refusal about the `file` form carries no Example (its verb
// example is a channel read), and the unknown-flag refusal printed one anyway.
func TestAFileFormRefusalCarriesNoChannelExample(t *testing.T) {
	s := newTestServer(t)
	file := termText(t, s, map[string]any{"cmd": "read a1f3 file /x --bogus", "dry_run": true})
	if !statusLineIs(file, "400") {
		t.Fatalf("an unknown flag on the file form is not a 400:\n%s", file)
	}
	if strings.Contains(file, "\nExample: ") {
		t.Errorf("a file-form refusal still prints the channel Example:\n%s", file)
	}
	// The channel form is the statement that Example IS about, and it keeps it.
	chanForm := termText(t, s, map[string]any{"cmd": "read a1f3:1 --bogus", "dry_run": true})
	if !strings.Contains(chanForm, "\nExample: read a1f3:1 ") {
		t.Errorf("a channel-form refusal lost its Example:\n%s", chanForm)
	}
}

// W3 — the glued-reference refusal says there is no shell concatenation, and its Path
// showed the concatenation the expansion would have produced.
func TestAGluedReferenceRefusalShowsTheSpelledPath(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{
		"cmd": "write a1f3 file /tmp/$1", "args": []any{"/tmp/x"}, "dry_run": true,
	})
	if !strings.Contains(got, "Path: write a1f3 file /tmp/$1\n") {
		t.Errorf("the glued refusal does not show the spelled statement:\n%s", got)
	}
	if strings.Contains(got, "/tmp//tmp/x") {
		t.Errorf("the glued refusal shows a concatenation that never existed:\n%s", got)
	}
	// An ACCEPTED statement still answers the EXPANDED Path — that is what ran.
	ok := termText(t, s, map[string]any{
		"cmd": "read a1f3:1 --grep $FOO", "vars": map[string]any{"FOO": "needle"}, "dry_run": true,
	})
	if !strings.Contains(ok, "Path: read a1f3:1 --grep needle\n") {
		t.Errorf("an accepted statement no longer answers the expanded Path:\n%s", ok)
	}
}

// W4 — `help file` and `help cdp` are listed in the index's node column ("help <word>
// lists the verbs that act on it") and answered only the topic.
func TestTheTopicPagesThatAreAlsoNodesListTheirVerbs(t *testing.T) {
	s := newTestServer(t)
	for _, tc := range []struct{ name, verb string }{
		{"file", "read <session> file <path>"},
		{"cdp", "open <session> [--pty] --argv <cmd>"},
	} {
		page := termText(t, s, map[string]any{"cmd": "help " + tc.name, "bytes_limit": 32768, "lines_limit": 100000})
		if !strings.Contains(page, "These verbs act on the "+tc.name+" node:") {
			t.Errorf("help %s does not list the verbs that act on it:\n%s", tc.name, firstLines(page, 60))
			continue
		}
		if !strings.Contains(page, tc.verb) {
			t.Errorf("help %s lists no usage line naming the node:\n%s", tc.name, firstLines(page, 60))
		}
	}
}

// W5 — `path_adapted` is the JSON document key, `Path-Adapted:` the line of a plain reply
// and of a refusal. The page implied a plain success carried the line.
func TestTheFilePageSaysWhichSpellingGoesWhere(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "file")
	if !strings.Contains(page, "path_adapted") || !strings.Contains(page, "Path-Adapted:") {
		t.Fatalf("help file lost one of the two adaptation spellings:\n%s", firstLines(page, 200))
	}
	if !strings.Contains(page, "is the key a DOCUMENT reply carries") {
		t.Errorf("help file does not say path_adapted is the document key:\n%s", firstLines(page, 200))
	}
}

// W6 — a multi-slot reply with any failing slot is flagged an error by the tool result,
// and a client may print that as `Error:` in front of the FIRST slot's 200 OK.
func TestTheReplyPageExplainsTheErrorPrefixOnA200Slot(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "reply")
	if !strings.Contains(page, "FLAGGED AN ERROR WHEN ANY SLOT IS") {
		t.Errorf("help reply does not say the result flag covers every slot:\n%s", firstLines(page, 120))
	}
	if !strings.Contains(page, "Error: TERM/1 200 OK") {
		t.Errorf("help reply does not name the prefix a client may print:\n%s", firstLines(page, 120))
	}
}

// W7 — `{}` is two edits from `ls` and got "did you mean ls?"; a word no verb is close to
// stays silent, and a real typo still hints.
func TestANonWordGetsNoVerbHint(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{"cmd": "{}", "dry_run": true})
	if !strings.Contains(got, "unknown_directive") {
		t.Fatalf("{} is not an unknown directive:\n%s", got)
	}
	if strings.Contains(got, "Hint:") {
		t.Errorf("a non-word was given a verb hint:\n%s", got)
	}
	if lis := termText(t, s, map[string]any{"cmd": "lis host", "dry_run": true}); !strings.Contains(lis, "did you mean ls?") {
		t.Errorf("a real typo lost its hint:\n%s", lis)
	}
}

// W2 — `help dry_run` split refusals parser-vs-handler, and dry_run in fact answers the
// six rules a LINE alone decides while state-dependent refusals wait for a real call.
func TestTheDryRunPageNamesTheRulesTheLineDecides(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "dry_run")
	if !strings.Contains(page, "SIX RULES THE LINE ALONE DECIDES") {
		t.Errorf("help dry_run does not say which refusals the line alone decides:\n%s", page)
	}
	// Both halves, measured: an inline rule answers invalid, a state one answers valid.
	inline := termText(t, s, map[string]any{"cmd": "ls host --json", "dry_run": true})
	if !strings.Contains(inline, "Verdict: invalid") {
		t.Errorf("a rule the line decides is not answered under dry_run:\n%s", inline)
	}
	state := termText(t, s, map[string]any{"cmd": "rm --dead --force", "dry_run": true})
	if !strings.Contains(state, "Verdict: valid-syntax") {
		t.Errorf("a state-dependent refusal is answered under dry_run:\n%s", state)
	}
}

// M1 — `dry_run` covers the top-level `run` shortcut, and nothing said so.
func TestTheDryRunPageNamesTheRunShortcut(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "dry_run")
	if !strings.Contains(page, "run <target> <line>") {
		t.Errorf("help dry_run does not say what the run shortcut answers:\n%s", page)
	}
	got := termText(t, s, map[string]any{"run": "df -h", "session": "a1f3", "dry_run": true})
	if !strings.Contains(got, "Path: run a1f3 df -h") || !strings.Contains(got, "Verdict: valid-syntax") {
		t.Errorf("the shortcut preview changed shape:\n%s", got)
	}
}

// M2 — `command` is an alias for `cmd`, discoverable only from a refusal in `--errors`.
func TestTheCmdPageDocumentsTheCommandAlias(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help cmd", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "`command` is accepted as an alias for `cmd`") {
		t.Errorf("help cmd does not document the command alias:\n%s", firstLines(page, 60))
	}
}

// M3 — a listing with no live rows said only what it was hiding, and the guide points a
// new caller at `ls`.
func TestLsSaysWhenNothingLiveIsRunning(t *testing.T) {
	s := newTestServer(t)
	sid := createTestSession(t, s, api.ModePipe)
	termText(t, s, map[string]any{"cmd": "close " + sid})
	deadline := time.Now().Add(20 * time.Second)
	for {
		ls := termText(t, s, map[string]any{"cmd": "ls"})
		if !strings.Contains(ls, sid+"\t") {
			if !strings.Contains(ls, "(no live session or channel)") {
				t.Errorf("a listing with only finished sessions does not say nothing is live:\n%s", ls)
			}
			if !strings.Contains(ls, "finished session(s) not shown") {
				t.Errorf("the fold count is gone:\n%s", ls)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the session never finished:\n%s", ls)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// M4 — `ls <host>` counts only the sessions opened on that profile and never the pool's
// own `use:<host>` records.
func TestTheGetPageSaysLsCountsOnlyProfileSessions(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "get")
	if !strings.Contains(page, "COUNTS ONLY THE SESSIONS OPENED ON THAT PROFILE") {
		t.Errorf("help get --all does not say what `ls <name>` counts:\n%s", firstLines(page, 200))
	}
}

// M5 — there is no `help api` page, and the one complete route list is `GET /api.md`.
func TestTheHelpIndexSaysWhereTheRouteTableIs(t *testing.T) {
	s := newTestServer(t)
	index := termText(t, s, map[string]any{"cmd": "help", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(index, "There is no `help api` page") {
		t.Errorf("the help index does not say there is no api page:\n%s", index)
	}
	if !strings.Contains(index, "GET /api.md") {
		t.Errorf("the help index does not name the route table:\n%s", index)
	}
}
