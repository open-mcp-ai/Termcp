package mcp

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/sshclient"
)

// Round 12 §2 WRONG 1 — a per-slot refusal about a flag carried the parser's
// `Example:` while its neighbours ran, and the page said Usage/Example belong to parser
// refusals only. The page now names the other shape: a verb's OWN refusal in its own
// slot appends its Example as the last line of the BODY.
func TestTheReplyPageNamesTheVerbOwnExampleInABody(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "reply")
	if !strings.Contains(page, "A verb's OWN\n                         refusal in its own slot (help ls host --json) appends its Example:") {
		t.Errorf("help reply does not name the verb's own Example in its slot:\n%s", page)
	}
	if !strings.Contains(page, "as the LAST LINE OF THE BODY instead") {
		t.Errorf("help reply does not say where that Example sits:\n%s", page)
	}
	// Measured: the refusal is one slot among several, and the Example is in the body.
	out := termText(t, s, map[string]any{"cmd": "ls; ls host --json"})
	if !strings.Contains(out, "Example: ls ") {
		t.Errorf("the verb's own refusal lost its Example:\n%s", out)
	}
	if !strings.Contains(out, "Path: ls\n") {
		t.Errorf("the neighbour stopped answering in its own slot:\n%s", out)
	}
}

// Round 12 §2 WRONG 2 — `Target:` was described as present on every reply that names an
// address, and no refusal carried it. The page now scopes it to dry_run.
func TestTheTargetHeaderIsScopedToDryRun(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "reply")
	if !strings.Contains(page, "a dry_run answer to WHERE, and only there") {
		t.Errorf("help reply does not scope Target to dry_run:\n%s", page)
	}
	if !strings.Contains(page, "No refusal\n                         and no real reply carries it; Path names the statement there.") {
		t.Errorf("help reply does not say a refusal carries no Target:\n%s", page)
	}
	refused := termText(t, s, map[string]any{"cmd": "read a1f3:1 --bogus"})
	if strings.Contains(refused, "Target:") {
		t.Errorf("a refusal now carries Target, contradicting the page:\n%s", refused)
	}
	// And dry_run still does.
	ok := termText(t, s, map[string]any{"cmd": "key a1f3 1 enter", "dry_run": true})
	if !strings.Contains(ok, "Target: a1f3:1") {
		t.Errorf("dry_run lost Target:\n%s", ok)
	}
}

// Round 12 §2 WRONG 3 — `reader` on a DEAD session's channel answered 404
// session_not_found while `get … file` on the same session answered 409
// session_not_running, and help reply promised 409.
func TestADeadSessionsChannelIsNotRunningNotNotFound(t *testing.T) {
	s := newTestServer(t)
	sid := startTerminatedSession(t, s)
	for _, cmd := range []string{"reader " + sid + " 1", "get " + sid + " file /"} {
		out := termText(t, s, map[string]any{"cmd": cmd})
		if !statusLineIs(out, "409") {
			t.Errorf("%q is not 409:\n%s", cmd, out)
		}
		if !strings.Contains(out, "Error-Code: session_not_running") {
			t.Errorf("%q does not answer session_not_running:\n%s", cmd, out)
		}
	}
	// An id that never existed is still a 404 about the collection.
	// An address that never existed stays a 404 about the collection it named.
	missing := termText(t, s, map[string]any{"cmd": "get nosuchthing file /x"})
	if !strings.Contains(missing, "Error-Code: session_not_found") {
		t.Errorf("an unknown session stopped being session_not_found:\n%s", missing)
	}
}

// Round 12 §2 WRONG 4 — a missing peer key answered a bare `not_found`, which names no
// collection, while the page promises the collection is in Error-Code.
func TestAMissingPeerKeyNamesItsCollection(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)
	out := termText(t, s, map[string]any{"cmd": "ls " + sid + " cdp:1"})
	if !statusLineIs(out, "404") {
		t.Errorf("ls of a missing peer is not 404:\n%s", out)
	}
	if !strings.Contains(out, "Error-Code: peer_not_found") {
		t.Errorf("a missing peer does not name its collection:\n%s", out)
	}
	if strings.Contains(out, "Error-Code: not_found") {
		t.Errorf("the bare not_found came back:\n%s", out)
	}
	// The other two collections of the same shape.
	if got := termText(t, s, map[string]any{"cmd": "get task nosuch"}); !strings.Contains(got, "Error-Code: task_not_found") {
		t.Errorf("a missing task does not name its collection:\n%s", got)
	}
}

// Round 12 §3 MISSING 1 — the `{"run": …}` shortcut's dry-run carried every header but
// `Path`, which is the one a caller reads to confirm what would run.
func TestAShortcutDryRunCarriesThePathARealOneDoes(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)
	out := termText(t, s, map[string]any{
		"run": "echo hi", "shell": sid + ":1", "dry_run": true,
	})
	if !strings.Contains(out, "Path: run "+sid+":1 echo hi") {
		t.Errorf("the shortcut dry run has no Path:\n%s", out)
	}
	if !strings.Contains(out, "Dry-Run: true") || !strings.Contains(out, "Verdict: valid-syntax") {
		t.Errorf("the shortcut dry run lost its markers:\n%s", out)
	}
	// The session form names the session the same way.
	sess := termText(t, s, map[string]any{"run": "echo hi", "session": sid, "dry_run": true})
	if !strings.Contains(sess, "Path: run "+sid+" echo hi") {
		t.Errorf("the session-form shortcut dry run has no Path:\n%s", sess)
	}
	// The page says the shortcut is not a DSL statement only where it has to.
	reply := helpPageText(t, s, "reply")
	if !strings.Contains(reply, "Path                   the statement this slot belongs to") {
		t.Errorf("help reply lost the Path census entry:\n%s", reply)
	}
}

// Round 12 §3 MISSING 2 — `Count:` was a header a reply carried and no page listed it.
func TestTheReplyCensusNamesCount(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "reply")
	if !strings.Contains(page, "Batch / Count") {
		t.Errorf("help reply does not list Count in the census:\n%s", page)
	}
	if !strings.Contains(page, "Count how many objects an answer covered") {
		t.Errorf("help reply does not say what Count counts:\n%s", page)
	}
	startTerminatedSession(t, s)
	out := termText(t, s, map[string]any{"cmd": "rm --dead --dry-run"})
	if !strings.Contains(out, "Count:") {
		t.Errorf("rm --dead --dry-run stopped carrying Count:\n%s", out)
	}
}

// Round 12 §3 MISSING 3 — no page or reply printed this instance's origin, and `help ui`
// told the reader to curl `<origin>/api.md`. `help version` is the page that answers
// questions about THIS process and the one with room to print it.
func TestTheVersionPagePrintsThisInstancesAddress(t *testing.T) {
	s := newTestServer(t)
	s.baseURL = "http://termcp.lan.example:9000"
	out := termText(t, s, map[string]any{"cmd": "help version"})
	if !strings.Contains(out, "THIS INSTANCE'S ADDRESS: http://termcp.lan.example:9000") {
		t.Errorf("help version does not print the instance's address:\n%s", out)
	}
	if !strings.Contains(out, "GET /api/version") {
		t.Errorf("help version lost the /api/version pointer:\n%s", out)
	}
	// An in-process call with no address says so rather than printing nothing.
	s.baseURL = ""
	bare := termText(t, s, map[string]any{"cmd": "help version"})
	if !strings.Contains(bare, "IS NOT IN THIS REQUEST") {
		t.Errorf("help version says nothing about a missing address:\n%s", bare)
	}
	// `help ui` still has its recipe, and now names the page that fills the placeholder.
	ui := helpPageText(t, s, "ui")
	if !strings.Contains(ui, "<origin>: help version prints it") {
		t.Errorf("help ui does not say where the origin comes from:\n%s", ui)
	}
}

// Round 12 §3 MISSING 4 — the pooled `use:<host>` session was "reaped when idle" in three
// pages, no page gave the number, and nothing in the tree reaps it. The number that DOES
// exist is the transport linger, and it is the connection that closes, not the row.
func TestThePooledSessionIsNotReapedAndTheLingerHasANumber(t *testing.T) {
	s := newTestServer(t)
	limits := termText(t, s, map[string]any{"cmd": "help limits", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(limits, "Nothing reaps the 'use:<host>'") {
		t.Errorf("help limits does not say the pooled session row is never reaped:\n%s", limits)
	}
	if !pageStates(limits, int(sshclient.DefaultTransportLinger.Seconds())) {
		t.Errorf("help limits never states the %v transport linger:\n%s", sshclient.DefaultTransportLinger, limits)
	}
	// The pages that claimed a reap now say the truth.
	guide := termGuideBody(t, s)
	if strings.Contains(guide, "reaped when idle") {
		t.Errorf("the guide still claims the pooled session is reaped:\n%s", guide)
	}
	if !strings.Contains(guide, "ONE session per host, in ls until you close it") {
		t.Errorf("the guide does not say the pooled session stays:\n%s", guide)
	}
	use := helpPageText(t, s, "use")
	if strings.Contains(use, "reaped when idle") || strings.Contains(use, "reaped when\nit goes idle") {
		t.Errorf("help use still claims a reap:\n%s", use)
	}
	if !strings.Contains(use, "no timer reaps") {
		t.Errorf("help use does not say nothing reaps it:\n%s", use)
	}
}

// Round 12 §3 MISSING 5 — the bare `help` index named the topic pages and not the node
// pages it answers, so `help channel` was findable only from one sentence in `help span`.
func TestTheHelpIndexListsTheNodePagesItAnswers(t *testing.T) {
	s := newTestServer(t)
	index := termText(t, s, map[string]any{"cmd": "help", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(index, "node pages") {
		t.Errorf("the help index has no node-page block:\n%s", index)
	}
	for _, name := range []string{"channel", "host", "session", "forward", "peer", "task", "ext", "alias", "mcp", "cdp", "jrpc"} {
		if !strings.Contains(index, " "+name) {
			t.Errorf("the help index does not name the node %q:\n%s", name, index)
		}
		page := termText(t, s, map[string]any{"cmd": "help " + name, "bytes_limit": 32768, "lines_limit": 100000})
		if strings.Contains(page, "unknown directive") || len(page) < 100 {
			t.Errorf("help %s is not a page after all:\n%s", name, page)
		}
	}
	// The ui page's own aliases are named too, since they answer the same page.
	for _, alias := range []string{"daemon", "keychain", "share", "activity", "clients", "theme", "language"} {
		if !strings.Contains(index, alias) {
			t.Errorf("the help index does not name help %s:\n%s", alias, index)
		}
	}
}

// Round 12 §3 MISSING 6 — the guide's own trailer `… N more line(s): \`ls\“ was never
// explained: a reader could not tell what was cut or where the rest was.
func TestTheGuideTrailerSaysWhatWasCut(t *testing.T) {
	s := newTestServer(t)
	// Enough live sessions that the bounded block must cut.
	for i := 0; i < 4; i++ {
		startTestSession(t, s)
	}
	body := termGuideBody(t, s)
	if !strings.Contains(body, "more line(s) of this instance's `ls` did not fit: call `ls`") {
		t.Errorf("the guide's trailer does not say what the ellipsis is:\n%s", body)
	}
	if n := len(body); n > 8192 {
		t.Errorf("the guide body is %d bytes, over the 8192-byte window", n)
	}
}

// Round 12 §3 (adjacent) — `close use:<host>` answered 404 about a session `ls
// use:<host>` was listing one call earlier.
func TestCloseAndRmAddressThePooledSessionByItsPrefix(t *testing.T) {
	s := newTestServer(t)
	res := s.runWithArgs("run use internal $1", "echo hi")
	if len(res.slots) != 1 || res.slots[0].Code != 200 {
		t.Fatalf("run use internal failed: %+v", res.slots)
	}
	containers := useContainers(t, s)
	if len(containers) != 1 {
		t.Fatalf("want one pool container, got %d", len(containers))
	}
	out := termText(t, s, map[string]any{"cmd": "close use:internal"})
	if !statusLineIs(out, "204") {
		t.Errorf("close use:internal is not 204:\n%s", out)
	}
	if !strings.Contains(out, "use:internal") {
		t.Errorf("close does not name what it closed:\n%s", out)
	}
	if got := useContainers(t, s); len(got) != 0 {
		t.Errorf("the pool container survived close use:<host>: %+v", got)
	}
	// A CLOSED CONTAINER KEEPS ITS RECORD (dogfood round 13): closing again is the same
	// 204 its id answers, not a 404 about a session that is still on record.
	again := termText(t, s, map[string]any{"cmd": "close use:internal"})
	if !statusLineIs(again, "204") {
		t.Errorf("close use:<host> on a retained record is not the 204 its id answers:\n%s", again)
	}
	// A HOST THAT NEVER HAD A CONTAINER: the refusal names BOTH ways to get a session.
	absent := termText(t, s, map[string]any{"cmd": "close use:ghost"})
	if !statusLineIs(absent, "404") {
		t.Errorf("close use:<host> with no record at all is not 404:\n%s", absent)
	}
	if !strings.Contains(absent, "run use:ghost $1") || !strings.Contains(absent, "connect ghost") {
		t.Errorf("the absent-host refusal does not name both remedies:\n%s", absent)
	}
}
