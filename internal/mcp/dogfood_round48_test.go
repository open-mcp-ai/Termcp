package mcp

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/pkg/api"
	"github.com/open-mcp-ai/termcp/term/directive"
)

// Round 16 §2 W1 — `help edit` quoted "the full page is 1988 bytes: `help edit --all`"
// while the page in hand was 3158 and held the per-flag table the quoted page had none
// of: the table and the example were appended only on the summary branch, so for a verb
// whose Detail is shorter than its table `--all` was the SMALLER page. The tail now
// rides both, and the quoted size is the whole of what `--all` returns.
func TestTheQuotedFullPageCarriesTheFlagTable(t *testing.T) {
	s := newTestServer(t)
	var checked int
	for _, op := range directive.Ops() {
		if !directive.HasSummaries(op.Name) {
			continue
		}
		short := termText(t, s, map[string]any{"cmd": "help " + op.Name, "bytes_limit": 32768, "lines_limit": 100000})
		all := termText(t, s, map[string]any{"cmd": "help " + op.Name + " --all", "bytes_limit": 32768, "lines_limit": 100000})
		// `apply` declares no flags at all, so it has no table by construction.
		if strings.Contains(short, "Flags: ") && !strings.Contains(all, "\n  --") {
			t.Errorf("help %s --all carries no per-flag rows:\n%s", op.Name, firstLines(all, 20))
		}
		if len(all) < len(short) {
			t.Errorf("help %s --all (%d) is SMALLER than the page quoting it (%d)", op.Name, len(all), len(short))
		}
		// The quoted number must be the whole page --all returns, not a body without
		// its table — the same assertion TestSummaryQuotesTheRealPageSize makes, done
		// here for every verb so a shorter Detail cannot bring the defect back.
		i := strings.Index(short, "The full page is ")
		if i < 0 {
			continue
		}
		rest := short[i+len("The full page is "):]
		quoted := rest[:strings.Index(rest, " bytes")]
		body := all[strings.Index(all, "\n\n")+2:]
		if quoted != itoa(len(body)) {
			t.Errorf("help %s quotes %s bytes for --all, which delivered %d", op.Name, quoted, len(body))
		}
		checked++
	}
	if checked < 4 {
		t.Errorf("only %d verbs were checked", checked)
	}
	// The verb the round-16 report used: edit's Detail is the short half.
	edit := termText(t, s, map[string]any{"cmd": "help edit", "bytes_limit": 32768, "lines_limit": 100000})
	editAll := termText(t, s, map[string]any{"cmd": "help edit --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(editAll, "\n  --old-text") {
		t.Errorf("help edit --all does not print its per-flag rows:\n%s", firstLines(editAll, 20))
	}
	if len(editAll) <= len(edit) {
		t.Errorf("help edit --all (%d) is not longer than help edit (%d)", len(editAll), len(edit))
	}
}

// Round 16 §2 W2 — the `--all` bullet still said the shapes that never read the word
// "parsed and changed nothing on them" after round 15 made them refuse it by name.
func TestTheLsPageSaysThoseShapesRefuseAll(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "ls")
	if strings.Contains(page, "parsed and changed nothing") {
		t.Errorf("help ls --all still says the flag was accepted and ignored:\n%s", page)
	}
	if !strings.Contains(page, "refuse it by name") || !strings.Contains(page, "does not read it says so (400)") {
		t.Errorf("help ls --all does not say those shapes refuse the flag:\n%s", page)
	}
	// The instance answers what the page now promises.
	for _, cmd := range []string{"ls host --all", "ls alias --all", "ls task --all"} {
		if out := termText(t, s, map[string]any{"cmd": cmd}); !statusLineIs(out, "400") {
			t.Errorf("%s is not the 400 the page promises:\n%s", cmd, out)
		}
	}
}

// Round 16 §2 W3 — `help reply` cited `help ls host --json` as the example of a verb's
// OWN refusal in its own slot; that line is a `help` parser refusal with a Usage header,
// not the body-appended Example shape. `ls host --json` is the shape the page describes.
func TestTheReplyPageCitesARealVerbOwnRefusal(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "help ls host --json") {
		t.Errorf("help reply still cites the help parser refusal as the verb-own example:\n%s", page)
	}
	if !strings.Contains(page, "refusal in its own slot (ls host --json) appends its Example:") {
		t.Errorf("help reply does not name the verb-own Example with a real one:\n%s", page)
	}
	// And the cited line answers the shape the page describes.
	out := termText(t, s, map[string]any{"cmd": "ls host --json"})
	if !statusLineIs(out, "400") || !strings.Contains(out, "Example: ls ") {
		t.Errorf("ls host --json is not the verb-own refusal the page cites:\n%s", out)
	}
	if strings.Contains(out, "Usage: ") {
		t.Errorf("ls host --json carries a Usage header, so it is not the shape the page describes:\n%s", out)
	}
}

// Round 16 §2 W4 — the 409 map said `session_not_running` was for a DEAD session's
// CHANNEL; a dead session's file call answers the same code.
func TestTheReplyPageSaysADeadSessionsFileCallIsTheSameCode(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "session_not_running for a DEAD session's channel") {
		t.Errorf("help reply still limits session_not_running to a channel:\n%s", page)
	}
	if !strings.Contains(page, "or a file call on it") {
		t.Errorf("help reply does not say a file call on a dead session answers session_not_running:\n%s", page)
	}
}

// Round 16 §2 W5 — `help reply` said the tool's `dry_run:true` on `rm --dead --dry-run`
// answers "Verdict/Target"; observed it carries Verdict and no Target.
func TestTheReplyPageSaysNoTargetOnADeadRmDryRun(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "answers Verdict/Target") {
		t.Errorf("help reply still promises a Target header:\n%s", page)
	}
	if !strings.Contains(page, "answers Verdict (and no Target) and never Count") {
		t.Errorf("help reply does not say the answer has no Target:\n%s", page)
	}
	out := termText(t, s, map[string]any{"cmd": "rm --dead --dry-run", "dry_run": true})
	if !strings.Contains(out, "Verdict: valid-syntax") {
		t.Errorf("rm --dead --dry-run is not valid-syntax:\n%s", out)
	}
	if strings.Contains(out, "Target: ") {
		t.Errorf("rm --dead --dry-run carries a Target header:\n%s", out)
	}
}

// Round 16 §2 W6 — the usage line wrote `ls <session> [forward] [--all]`, which parses
// as "forward and/or --all", while `ls <session> forward --all` is refused. The two
// forms are separate alternatives now.
func TestTheLsUsageLineSeparatesForwardFromAll(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "ls")
	if strings.Contains(page, "[forward] [--all]") {
		t.Errorf("help ls still offers --all beside forward:\n%s", page)
	}
	if !strings.Contains(page, "ls <session> [--all]   |   ls <session> forward|cdp|mcp|jrpc[:N]") {
		t.Errorf("help ls usage line does not separate the two forms:\n%s", firstLines(page, 5))
	}
	// The other pages print the same usage line.
	for _, name := range []string{"get", "ext", "host", "file"} {
		p := helpPageText(t, s, name)
		if strings.Contains(p, "[forward] [--all]") {
			t.Errorf("help %s still prints the old ls usage line:\n%s", name, firstLines(p, 5))
		}
	}
}

// Round 16 §3 M1 — no page said where `--level`'s enum is checked, and a dry_run
// blessed a word the handler refuses.
func TestDryRunRefusesALevelOutsideTheFourWords(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{"cmd": "notify --level bogus hi", "dry_run": true})
	if !strings.Contains(out, "Verdict: invalid") {
		t.Errorf("notify --level bogus breezes through a dry run:\n%s", out)
	}
	if !strings.Contains(out, "info, success, warn, or error") {
		t.Errorf("the refusal does not name the four words:\n%s", out)
	}
	for _, good := range []string{"info", "success", "warn", "error"} {
		ok := termText(t, s, map[string]any{"cmd": "notify --level " + good + " hi", "dry_run": true})
		if !strings.Contains(ok, "Verdict: valid-syntax") {
			t.Errorf("notify --level %s is refused by the preview:\n%s", good, ok)
		}
	}
	// The real call refuses the same word, which is what the preview now agrees with.
	real := termText(t, s, map[string]any{"cmd": "notify --level bogus hi"})
	if !statusLineIs(real, "400") {
		t.Errorf("notify --level bogus is not the 400 the preview promises:\n%s", real)
	}
	// The page that lists what a dry run decides names it as a line-decidable rule.
	note := termText(t, s, map[string]any{"cmd": "help dry_run --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(note, "a `--level` outside its four words") {
		t.Errorf("help dry_run does not list --level among the rules it decides:\n%s", firstLines(note, 60))
	}
}

// Round 16 §3 M2 — `ls ext --json --tools` was accepted and answered the JSON body
// alone, silently dropping `--tools` while the usage line wrote them as alternatives.
func TestLsExtRefusesJsonAndToolsTogether(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{"cmd": "ls ext --json --tools"})
	if !statusLineIs(out, "400") {
		t.Errorf("ls ext --json --tools is accepted:\n%s", out)
	}
	if !strings.Contains(out, "`--json` and `--tools`") || !strings.Contains(out, "would be dropped") {
		t.Errorf("the refusal does not name the pair and why:\n%s", out)
	}
	// Each alone is not refused: this test server has no extensions configured, so the
	// handler answers 422, which is past the pair's refusal and that is the point.
	for _, cmd := range []string{"ls ext --json", "ls ext --tools"} {
		got := termText(t, s, map[string]any{"cmd": cmd})
		if strings.Contains(got, "would be dropped") {
			t.Errorf("%s is refused as a pair:\n%s", cmd, got)
		}
	}
	// The preview agrees with the call.
	dr := termText(t, s, map[string]any{"cmd": "ls ext --json --tools", "dry_run": true})
	if !strings.Contains(dr, "Verdict: invalid") {
		t.Errorf("the preview blesses the pair:\n%s", dr)
	}
}

// Round 16 §3 M3 — the "flag belongs to another node" refusals named the node as a
// blank (`get ` has no document) or as "the session" on a channel address.
func TestTheFlagOwnerRefusalsNameTheNode(t *testing.T) {
	s := newTestServer(t)
	sid := createTestSession(t, s, api.ModePipe)
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{"get " + sid + ":1 --template", "`get the channel` has no document"},
		{"get " + sid + " --template", "`get the session` has no document"},
	} {
		out := termText(t, s, map[string]any{"cmd": tc.cmd})
		if !statusLineIs(out, "400") {
			t.Errorf("%s is not a 400:\n%s", tc.cmd, out)
			continue
		}
		if strings.Contains(out, "`get ` has no document") {
			t.Errorf("%s leaves the node name blank:\n%s", tc.cmd, out)
		}
		if !strings.Contains(out, tc.want) {
			t.Errorf("%s does not say %q:\n%s", tc.cmd, tc.want, out)
		}
	}
	// The other refusal loop calls a channel what it is too.
	out := termText(t, s, map[string]any{"cmd": "get " + sid + ":1 --op stat"})
	if !strings.Contains(out, "`get the channel` answers the fields the node holds") {
		t.Errorf("get <channel> --op does not name the channel:\n%s", out)
	}
	// A host address still names the host, unchanged.
	host := termText(t, s, map[string]any{"cmd": "get host internal --template"})
	if !strings.Contains(host, "`get host` has no document") {
		t.Errorf("get host --template lost its node name:\n%s", host)
	}
}

// Round 16 §3 M4 — `get <session>` printed `shell_family_note`, a field no page named.
func TestTheGetPageNamesShellFamilyNote(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "get")
	if !strings.Contains(page, "shell_family_note") {
		t.Errorf("help get --all does not name shell_family_note:\n%s", firstLines(page, 40))
	}
	if !strings.Contains(page, "the PTY shell") && !strings.Contains(page, "POSIX sh") {
		t.Errorf("help get --all does not say what the note means:\n%s", firstLines(page, 40))
	}
}

// Round 16 §3 M5 — which `help <page> --all` acknowledges the flag was inconsistent and
// no page said the note is per-page.
func TestTheHelpPageSaysWhichPagesNoteAll(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "help")
	if !strings.Contains(page, "--all on a page with nothing longer returns the same bytes") {
		t.Errorf("help help --all does not say which pages answer a note:\n%s", firstLines(page, 30))
	}
	for _, want := range []string{"topic page", "help version", "help limits"} {
		if !strings.Contains(page, want) {
			t.Errorf("help help --all does not name %q as a page with no note:\n%s", want, firstLines(page, 30))
		}
	}
	// The three shapes the sentence promises still answer their note.
	if got := termText(t, s, map[string]any{"cmd": "help host --all", "bytes_limit": 32768, "lines_limit": 100000}); !strings.Contains(got, "--all answered this node's reference") {
		t.Errorf("help host --all lost its note:\n%s", firstLines(got, 10))
	}
	if got := termText(t, s, map[string]any{"cmd": "help apply --all", "bytes_limit": 32768, "lines_limit": 100000}); !strings.Contains(got, "--all changed nothing here") {
		t.Errorf("help apply --all lost its note:\n%s", firstLines(got, 10))
	}
	if got := termText(t, s, map[string]any{"cmd": "help version --all", "bytes_limit": 32768, "lines_limit": 100000}); strings.Contains(got, "--all changed nothing here") {
		t.Errorf("help version --all answers a note the page says it does not:\n%s", firstLines(got, 10))
	}
}

// Round 16 §3 M6 — the `use:internal` 400 offered `run use:internal $1` as an
// alternative to picking an id without saying it makes a NEW record, or that nothing
// marks which of the named ones is newest.
func TestTheUseAmbiguitySaysTheFreshContainerIsNotOneOfThem(t *testing.T) {
	s := newTestServer(t)
	if res := s.runWithArgs("run use internal $1", "echo one"); len(res.slots) != 1 || res.slots[0].Code != 200 {
		t.Fatalf("run use internal failed: %+v", res.slots)
	}
	if out := termText(t, s, map[string]any{"cmd": "close use:internal"}); !statusLineIs(out, "204") {
		t.Fatalf("close use:internal is not 204:\n%s", out)
	}
	if res := s.runWithArgs("run use internal $1", "echo two"); len(res.slots) != 1 || res.slots[0].Code != 200 {
		t.Fatalf("second run use internal failed: %+v", res.slots)
	}
	if out := termText(t, s, map[string]any{"cmd": "close use:internal"}); !statusLineIs(out, "204") {
		t.Fatalf("second close use:internal is not 204:\n%s", out)
	}
	out := termText(t, s, map[string]any{"cmd": "get use:internal"})
	if !statusLineIs(out, "400") {
		t.Fatalf("get use:internal with two retained records is not the 400 naming ids:\n%s", out)
	}
	if strings.Contains(out, "starts a fresh container") {
		t.Errorf("the 400 still offers a fresh container without saying it is a new record:\n%s", out)
	}
	if !strings.Contains(out, "not one of these records") {
		t.Errorf("the 400 does not say the new container is not one of the named records:\n%s", out)
	}
	if !strings.Contains(out, "nothing marks which record is the newest") || !strings.Contains(out, "created") {
		t.Errorf("the 400 does not say how to compare the records:\n%s", out)
	}
}
