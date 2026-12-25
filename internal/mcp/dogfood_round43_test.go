package mcp

import (
	"strings"
	"testing"
)

// helpPageText reads one help page with the window opened wide.
func helpPageText(t *testing.T, s *Server, name string) string {
	t.Helper()
	return termText(t, s, map[string]any{
		"cmd":         "help " + name + " --all",
		"bytes_limit": 32768,
		"lines_limit": 100000,
	})
}

// Round 11 §2 WRONG 1 — `help run`'s own worked line was refused by the parser, and the
// refusal invented a `--until done` flag the caller's line never carried.
func TestTheRunExampleIsALineTheParserAccepts(t *testing.T) {
	s := newTestServer(t)
	// The example, as the page prints it, must dry-run clean.
	out := termText(t, s, map[string]any{
		"cmd": "run a1f3:1 $1", "args": []any{"make"}, "dry_run": true,
	})
	if !strings.Contains(out, "Verdict: valid-syntax") {
		t.Errorf("help run's own example is refused:\n%s", out)
	}
	// A reference beside other words is refused with the CALLER's line, not a flag
	// nobody wrote.
	refused := termText(t, s, map[string]any{
		"cmd": "run a1f3:1 $1 make", "args": []any{"echo hi"}, "dry_run": true,
	})
	if strings.Contains(refused, "--until done") {
		t.Errorf("the splice refusal invented a flag the line never carried:\n%s", refused)
	}
	if !strings.Contains(refused, `cmd: "run a1f3:1 $1"`) {
		t.Errorf("the splice refusal does not quote the words it would keep:\n%s", refused)
	}
	// The flag remedy still belongs to a flag the caller DID write.
	flag := termText(t, s, map[string]any{
		"cmd": "run a1f3:1 $1 --until done", "args": []any{"echo done"}, "dry_run": true,
	})
	if !strings.Contains(flag, `cmd: "run a1f3:1 --until done $1"`) {
		t.Errorf("the misplaced-flag refusal lost its reordering:\n%s", flag)
	}
	notify := termText(t, s, map[string]any{
		"cmd": "notify $1 --title hi", "args": []any{"x"}, "dry_run": true,
	})
	if !strings.Contains(notify, `cmd: "notify --title hi $1"`) {
		t.Errorf("the flag reordering is not the caller's own line:\n%s", notify)
	}
}

// Round 11 §2 WRONG 2 — `help ls` called a1f3:1 and a1f3 1 the same node, and `ls`
// refuses the handle the page said it resolves.
func TestTheLsPageSaysTheHandleIsRefused(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "ls")
	if strings.Contains(page, "are the same node.") {
		t.Errorf("help ls still says the handle is listed like the pair:\n%s", page)
	}
	if !strings.Contains(page, "REFUSED HERE") || !strings.Contains(page, "use get a1f3:1") {
		t.Errorf("help ls does not say `ls <handle>` is refused:\n%s", page)
	}
	// And the refusal says the same thing.
	got := termText(t, s, map[string]any{"cmd": "ls a1f3:1"})
	if !strings.Contains(got, "use `get a1f3:1`") {
		t.Errorf("ls <handle> no longer points at get:\n%s", got)
	}
}

// Round 11 §2 WRONG 3 — `help mcp` said vars is empty on the mcp tool form; a vars-only
// call merges that table into the frame.
func TestTheMcpPageDoesNotClaimVarsIsEmpty(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "mcp")
	if strings.Contains(page, "vars is empty in that call") {
		t.Errorf("help mcp still claims vars is empty in a tool call:\n%s", page)
	}
	got := termText(t, s, map[string]any{
		"cmd": "call internal mcp:1 search", "vars": map[string]any{"extra": "y"}, "dry_run": true,
	})
	if !strings.Contains(got, `Expanded: search {"extra":"y"}`) {
		t.Errorf("a vars-only tool call no longer merges the frame:\n%s", got)
	}
}

// Round 11 §2 WRONG 4/5 — Target was documented two ways: "echoes the address as
// written" (help dry_run) and "when it differs from what was written" (help reply). It is
// the FOLDED address and it is printed either way.
func TestTheTargetHeaderIsDocumentedAsFolded(t *testing.T) {
	s := newTestServer(t)
	dry := termText(t, s, map[string]any{"cmd": "help dry_run", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(dry, "echoes the address as written") {
		t.Errorf("help dry_run still says Target echoes the address as written:\n%s", dry)
	}
	if !strings.Contains(dry, "the pair folds to the handle before `Target:` echoes it") {
		t.Errorf("help dry_run does not say the pair is folded:\n%s", dry)
	}
	reply := helpPageText(t, s, "reply")
	if strings.Contains(reply, "when it differs from what was\n                         written") {
		t.Errorf("help reply still scopes Target to a differing address:\n%s", reply)
	}
	if !strings.Contains(reply, "Present\n                         whether or not it differs from what was written.") {
		t.Errorf("help reply does not say Target is printed either way:\n%s", reply)
	}
	got := termText(t, s, map[string]any{"cmd": "key a1f3 1 enter", "dry_run": true})
	if !strings.Contains(got, "Target: a1f3:1") {
		t.Errorf("the pair is no longer folded before Target:\n%s", got)
	}
}

// Round 11 §2 WRONG 6 — `help reply` promised Usage/Example "beside it on a refusal",
// and dry-run refusals of the parser kind carry neither.
func TestTheDryRunHeaderLineDoesNotPromiseUsage(t *testing.T) {
	s := newTestServer(t)
	reply := helpPageText(t, s, "reply")
	if strings.Contains(reply, "Usage/Example beside it on a refusal") {
		t.Errorf("help reply still promises Usage/Example on every dry-run refusal:\n%s", reply)
	}
	if !strings.Contains(reply, "a refusal the HANDLER makes only a real call answers") {
		t.Errorf("help reply does not say which refusals dry-run leaves to the handler:\n%s", reply)
	}
	got := termText(t, s, map[string]any{
		"cmd": "run a1f3:1 $1a", "args": []any{"echo hi"}, "dry_run": true,
	})
	if strings.Contains(got, "Usage:") || strings.Contains(got, "Example:") {
		t.Errorf("this refusal carries a shape header it did not carry before:\n%s", got)
	}
	if !strings.Contains(got, "Dry-Run: true") || !strings.Contains(got, "Verdict: invalid") {
		t.Errorf("the dry-run markers are missing:\n%s", got)
	}
}

// Round 11 §2 WRONG 7 — `--cursor` was "end+1 of the last Content-Range" on the read
// pages and "at the range's end" on the reply pages, one byte apart.
func TestEveryPageSaysTheCursorIsEndPlusOne(t *testing.T) {
	s := newTestServer(t)
	reply := helpPageText(t, s, "reply")
	run := helpPageText(t, s, "run")
	for name, page := range map[string]string{"help reply": reply, "help run": run} {
		if strings.Contains(page, "range's end") || strings.Contains(page, "Content-Range ends on") {
			t.Errorf("%s still puts the cursor at the range's last byte:\n%s", name, page)
		}
		if !strings.Contains(page, "end+1") {
			t.Errorf("%s never says end+1:\n%s", name, page)
		}
	}
}

// Round 11 §2 WRONG 8 — `help mcp` listed `open <session> --argv my-mcp-server` under
// MOUNTING AN MCP PEER while the same page says a plain channel has no handshake.
func TestTheMcpPageDoesNotOfferArgvAsAPeerMount(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "mcp")
	if strings.Contains(page, "run a stdio MCP server") {
		t.Errorf("help mcp still lists --argv as a peer mount:\n%s", page)
	}
	if !strings.Contains(page, "A STDIO SERVER IS NOT MOUNTED THIS WAY") {
		t.Errorf("help mcp does not rule the argv form out:\n%s", page)
	}
}

// Round 11 §3 MISSING 1 — the Hint glossary named three causes; replies also use it for
// the closest verb and for a verb's whole flag list.
func TestTheHintHeaderNamesItsOtherUses(t *testing.T) {
	s := newTestServer(t)
	reply := helpPageText(t, s, "reply")
	if !strings.Contains(reply, "the closest verb on an unknown_directive") {
		t.Errorf("help reply does not say Hint names the closest verb:\n%s", reply)
	}
	if !strings.Contains(reply, "the flags a\n                         verb does take on a flag it does not") {
		t.Errorf("help reply does not say Hint lists the flags a verb takes:\n%s", reply)
	}
	if got := termText(t, s, map[string]any{"cmd": "lis host"}); !strings.Contains(got, "Hint: did you mean ls?") {
		t.Errorf("an unknown verb lost its closest-verb Hint:\n%s", got)
	}
}

// Round 11 §3 MISSING 2 — `help channel`'s enumeration of pair-accepting verbs stopped at
// eight, and get/call/ls fold too.
func TestTheChannelPageNamesGetCallAndLs(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "channel")
	for _, verb := range []string{"get <session> <index>", "call <session> <index> $FRAME", "ls <session> <index>"} {
		if !strings.Contains(page, verb) {
			t.Errorf("help channel does not name %q:\n%s", verb, page)
		}
	}
	for _, line := range []string{"get a1f3 1", "call a1f3 1 $1", "ls a1f3 1"} {
		args := []any(nil)
		if strings.Contains(line, "$1") {
			args = []any{"{}"}
		}
		out := termText(t, s, map[string]any{"cmd": line, "args": args, "dry_run": true})
		if !strings.Contains(out, "Target: a1f3:1") {
			t.Errorf("%q no longer folds the pair:\n%s", line, out)
		}
	}
}

// Round 11 §3 MISSING 3 — key, resize and span showed only `<channel>` and never the
// pair spelling.
func TestKeyResizeAndSpanNameThePairSpelling(t *testing.T) {
	s := newTestServer(t)
	for name, verb := range map[string]string{
		"key":    "key a1f3 1 enter",
		"resize": "resize a1f3 1 40 120",
		"span":   "span a1f3 1",
	} {
		page := helpPageText(t, s, name)
		if !strings.Contains(page, verb) || !strings.Contains(page, "help channel") {
			t.Errorf("help %s does not offer the pair spelling %q:\n%s", name, verb, page)
		}
		out := termText(t, s, map[string]any{"cmd": verb, "dry_run": true})
		if !strings.Contains(out, "Target: a1f3:1") {
			t.Errorf("%q does not fold:\n%s", verb, out)
		}
	}
}

// Round 11 §3 MISSING 4 — the 208 slot carries no Idempotent header, and help reply said
// Idempotent rides EVERY failure slot without saying a skipped branch is not one.
func TestThe208SectionSaysASkippedSlotCarriesNoIdempotent(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "reply")
	if !strings.Contains(page, "A SKIPPED BRANCH\n       IS NOT A FAILURE SLOT: it carries no Idempotent header.") {
		t.Errorf("help reply does not say a skipped slot carries no Idempotent:\n%s", page)
	}
	// The page still fits the default window WITH that Idempotent entry inside it.
	def := termText(t, s, map[string]any{"cmd": "help reply"})
	if !strings.Contains(def, "Idempotent") {
		t.Errorf("the default help reply window no longer reaches the Idempotent entry:\n%s", def)
	}
}

// Round 11 §3 MISSING 5 — no page said which refusals dry_run evaluates.
func TestTheDryRunPageSplitsParserFromHandlerRefusals(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help dry_run", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "NOTHING IS RESOLVED") {
		t.Errorf("help dry_run lost NOTHING IS RESOLVED:\n%s", page)
	}
	if !strings.Contains(page, "THE PARSER's refusals answer here") ||
		!strings.Contains(page, "a refusal the HANDLER makes") {
		t.Errorf("help dry_run does not split parser refusals from the handler's:\n%s", page)
	}
	// Both halves of the claim, measured.
	parser := termText(t, s, map[string]any{"cmd": "rm internal:1", "dry_run": true})
	if !strings.Contains(parser, "Verdict: invalid") {
		t.Errorf("a parser refusal is no longer answered under dry_run:\n%s", parser)
	}
	handler := termText(t, s, map[string]any{"cmd": "close a1f3:1 --all", "dry_run": true})
	if !strings.Contains(handler, "Verdict: valid-syntax") {
		t.Errorf("a handler refusal is now answered under dry_run — the page says it is not:\n%s", handler)
	}
}
