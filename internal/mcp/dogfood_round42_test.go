package mcp

import (
	"strings"
	"testing"
)

// 1. `help call`/`help mcp` promise that a misplaced flag is refused with "flags come
// before the payload". A caller whose misplaced flag came WITH a value in a table never
// saw that sentence: the bag appends its `$1` after the line, the tail was therefore a
// reference rather than the flag, and the splice refusal answered instead — quoting a
// `$1` the caller never typed and pointing at a mistake they had not made.
func TestAMisplacedFlagIsStillNamedWhenAValueCarriesTheFrame(t *testing.T) {
	s := newTestServer(t)
	for _, args := range []map[string]any{
		{"cmd": "call internal mcp:1 search --json", "args": []any{map[string]any{"query": "x"}}, "dry_run": true},
		{"cmd": "call internal mcp:1 search --json", "dry_run": true},
	} {
		got := termText(t, s, args)
		if !strings.Contains(got, "flags come before the payload") {
			t.Errorf("a misplaced flag lost its own refusal:\n%s", got)
		}
		if strings.Contains(got, "spliced into it") {
			t.Errorf("a misplaced flag was reported as a spliced frame:\n%s", got)
		}
	}
	for _, page := range []string{"help call", "help mcp"} {
		out := termText(t, s, map[string]any{"cmd": page})
		if !strings.Contains(out, "flags come before the payload") {
			t.Errorf("%s no longer makes the promise this test pins:\n%s", page, firstLines(out, 8))
		}
	}
}

// 2. A `$` whose OWN table is empty is text, not a reference — `help args` says so per
// table, and the refusal fired anyway for a `$` inside a payload while an unrelated
// named table happened to be in use.
func TestADollarInAPayloadIsTextWhenItsOwnTableIsEmpty(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{
		"cmd":     `notify "build $5 done"`,
		"vars":    map[string]any{"A": "1"},
		"dry_run": true,
	})
	if strings.Contains(got, "mixed with other text") {
		t.Errorf("a positional $ with no args table was treated as a reference:\n%s", got)
	}
	// And with the table in use it is still refused: the rule is per table, not per `$`.
	got = termText(t, s, map[string]any{
		"cmd":     `notify "build $1 done"`,
		"args":    []any{"hi"},
		"dry_run": true,
	})
	if !strings.Contains(got, "mixed with other text") {
		t.Errorf("a $ whose table IS in use stopped being a reference:\n%s", got)
	}
}

// 3./10. `help channel` named three verbs as the ones that spell a channel as the pair.
// The fold applies to every verb, so the page listed five verbs too few.
func TestTheChannelPageSaysEveryVerbAcceptsBothSpellings(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help channel"})
	if strings.Contains(page, "Three verbs") {
		t.Errorf("`help channel` still counts three verbs:\n%s", page)
	}
	for _, verb := range []string{"run", "input", "key", "resize", "span", "read", "reader"} {
		if !strings.Contains(page, verb+" <session> <index>") {
			t.Errorf("`help channel` does not show %q in the pair spelling:\n%s", verb, page)
		}
	}
	if !strings.Contains(page, "close <session> [<index>]") {
		t.Errorf("`help channel` dropped close's pair spelling:\n%s", page)
	}
	// The claim itself: every one of them folds.
	for _, cmd := range []string{
		`run a1f3 1 $1`, `input a1f3 1 $1`, `key a1f3 1 enter`,
		`resize a1f3 1 40 120`, `span a1f3 1`, `read a1f3 1`, `reader a1f3 1`, `close a1f3 1`,
	} {
		out := termText(t, s, map[string]any{"cmd": cmd, "dry_run": true})
		if !strings.Contains(out, "Target: a1f3:1") {
			t.Errorf("%q does not fold the pair into the handle:\n%s", cmd, out)
		}
	}
}

// 4./11. Dry run's `Expanded` carried the space the caller wrote to SEPARATE two
// directives, so `run h:1 $1 &` expanded a payload the caller never wrote and the same
// value had two lengths depending on whether `&` or `;` followed it.
func TestADryRunPayloadDoesNotKeepTheSeparatorSpace(t *testing.T) {
	s := newTestServer(t)
	for _, c := range []struct {
		cmd string
		arg string
	}{
		{`run a1f3:1 $1 &`, "echo one"},
		{`run a1f3:1 $1; ls host`, "echo hi"},
		{`run a1f3:1 $1`, "echo hi"},
	} {
		out := termText(t, s, map[string]any{"cmd": c.cmd, "args": []any{c.arg}, "dry_run": true})
		if want := "Expanded: " + c.arg + "\n"; !strings.Contains(out, want) {
			t.Errorf("%q expanded to something other than %q:\n%s", c.cmd, c.arg, out)
		}
	}
	// The conditional and the concurrency still leave no mark: one slot per statement,
	// `Verdict` the only verdict — `help dry_run` now says so, and it must be true.
	out := termText(t, s, map[string]any{
		"cmd": `run a1f3:1 $1 && run a1f3:1 $2 || ls host`, "args": []any{"a", "b"}, "dry_run": true,
	})
	if n := strings.Count(out, "Verdict: valid-syntax"); n != 3 {
		t.Errorf("a conditional dry run answered %d verdicts, want 3:\n%s", n, out)
	}
}

// 5. The no-`$` shorthand was stated as a merge of everything, but an `args` array
// holding one object IS the frame and a name beside it has nowhere to go. The pages and
// `help vars` must say which, or a caller keeps both and is refused for a value it was
// told to pass.
func TestTheShorthandPagesSayTheTwoSpellingsDoNotCombine(t *testing.T) {
	s := newTestServer(t)
	refused := termText(t, s, map[string]any{
		"cmd":     "call internal mcp:1 search",
		"args":    []any{map[string]any{"query": "x"}},
		"vars":    map[string]any{"extra": "y"},
		"dry_run": true,
	})
	if !strings.Contains(refused, "never references $extra") {
		t.Errorf("an array frame plus a named table is no longer refused:\n%s", refused)
	}
	for _, page := range []string{"help call", "help mcp", "help cdp", "help args", "help vars"} {
		out := termText(t, s, map[string]any{"cmd": page})
		if !strings.Contains(out, "do not combine") {
			t.Errorf("%s does not say the two spellings are alternatives:\n%s", page, firstLines(out, 8))
		}
		if !strings.Contains(out, "merge") {
			t.Errorf("%s lost the merge half of the shorthand:\n%s", page, firstLines(out, 8))
		}
	}
}

// 6. `help reply` promised a Hint on every unknown verb. `nearestVerb` only answers
// within a couple of edits, so a word far from any directive legitimately carries none —
// and the page has to say so instead of promising one.
func TestHelpReplyDoesnotPromiseAHintOnEveryUnknownVerb(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "Hint says the closest match") {
		t.Errorf("`help reply` still promises a Hint on every unknown verb:\n%s", page)
	}
	if !strings.Contains(page, "stays silent") {
		t.Errorf("`help reply` does not say when the Hint is absent:\n%s", page)
	}
	near := termText(t, s, map[string]any{"cmd": "conect h", "dry_run": true})
	if !strings.Contains(near, "did you mean connect") {
		t.Errorf("a near miss lost its hint:\n%s", near)
	}
	far := termText(t, s, map[string]any{"cmd": "frobnicate x", "dry_run": true})
	if !strings.Contains(far, "unknown_directive") || strings.Contains(far, "Hint:") {
		t.Errorf("a word nothing resembles got a hint, or lost its code:\n%s", far)
	}
}

// 7. Two dry-run refusals came back with neither `Dry-Run: true` nor `Verdict: invalid`,
// because the argument screen and the `$` table are read BEFORE a statement exists.
// `help dry_run` promises every statement a verdict; a caller who asked to preview must
// be told this was the preview's answer.
func TestADryRunRefusalBeforeTheParserIsStillADryRun(t *testing.T) {
	s := newTestServer(t)
	for _, args := range []map[string]any{
		{"cmd": `run a1f3:1 $1`, "args": map[string]any{"A": "1"}, "vars": map[string]any{"A": "2"}, "dry_run": true},
		{"cmd": `run a1f3:1 $1`, "args": map[string]any{"1": "x"}, "dry_run": true},
		{"cmd": `ls host`, "secrets": map[string]any{"S": "1"}, "dry_run": true},
	} {
		got := termText(t, s, args)
		if !strings.Contains(got, "Dry-Run: true") || !strings.Contains(got, "Verdict: invalid") {
			t.Errorf("a preview's refusal does not say it was a preview:\n%s", got)
		}
	}
	// A real call still carries neither: the headers are the preview's, not a 400's.
	real := termText(t, s, map[string]any{"cmd": `ls host`, "secrets": map[string]any{"S": "1"}})
	if strings.Contains(real, "Dry-Run: true") {
		t.Errorf("a real call's refusal claims to be a dry run:\n%s", real)
	}
}

// 8. No page stated what `&&`/`||` do when a branch does not run. The implementation
// answers a slot of its own (208, Error-Code: short_circuited) so slots stay positional.
func TestHelpReplySaysWhatASkippedBranchAnswers(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply --all", "bytes_limit": 32768, "lines_limit": 100000})
	for _, want := range []string{"208", "short_circuited", "below 300", "by position"} {
		if !strings.Contains(page, want) {
			t.Errorf("`help reply` does not say %q about a skipped branch:\n%s", want, page)
		}
	}
	cmdPage := termText(t, s, map[string]any{"cmd": "help cmd"})
	if !strings.Contains(cmdPage, "short_circuited") {
		t.Errorf("`help cmd` states &&/|| without naming the skip code:\n%s", cmdPage)
	}
}

// 9. Nothing said whether dry_run resolves an address. It does not, and the guide to the
// argument now says so.
func TestHelpDryRunSaysNothingIsResolved(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help dry_run"})
	if !strings.Contains(page, "NOTHING IS RESOLVED") {
		t.Errorf("`help dry_run` does not say addresses are left as written:\n%s", page)
	}
	out := termText(t, s, map[string]any{"cmd": `ls no-such-session`, "dry_run": true})
	if !strings.Contains(out, "Target: no-such-session") || !strings.Contains(out, "Verdict: valid-syntax") {
		t.Errorf("dry_run resolved an address after all:\n%s", out)
	}
}

// 12. The unreferenced-value refusal named `args and vars` whatever table was passed —
// a caller whose value came from `secrets` was told about two tables it had not sent.
func TestTheUnreferencedValueRefusalNamesNoTable(t *testing.T) {
	s := newTestServer(t)
	for _, args := range []map[string]any{
		{"cmd": `ls host`, "secrets": map[string]any{"S": "1"}},
		{"cmd": `ls host`, "args": []any{"unused"}},
		{"cmd": `ls host`, "vars": map[string]any{"V": "1"}},
	} {
		got := termText(t, s, args)
		if !strings.Contains(got, "never references") {
			t.Fatalf("no unreferenced-value refusal:\n%s", got)
		}
		if strings.Contains(got, "args and vars are substituted") {
			t.Errorf("the refusal still names tables the caller may not have sent:\n%s", got)
		}
	}
}
