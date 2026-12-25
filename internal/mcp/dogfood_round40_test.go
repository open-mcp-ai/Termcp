package mcp

import (
	"strings"
	"testing"
)

// Round 40 (dogfood round 8): the reader confirmed the round-7 fixes and raised
// contradictions that survived them. One of them was introduced by round 7 itself
// (`help cmd` claiming `&&` is not a directive operator). Each test below fails if
// the page and the reply drift apart again. See docs/agents/interface-alignment.md.

// 1. `help cmd` said a `&&`/`||`/`&` chain is "inside one shell line, not a chain of
// directives" — false, and the opposite of what the guide and `help run` say. Two
// directives joined by `&&` answer TWO slots.
func TestTwoDirectivesJoinedByAndAndAreTwoStatements(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{
		"cmd":     `run a1f3:1 $1 && run a1f3:1 $2`,
		"args":    []any{"echo one", "echo two"},
		"dry_run": true,
	})
	if strings.Count(out, "Path: run a1f3:1") != 2 {
		t.Fatalf("`&&` between two directives did not produce two statements:\n%s", out)
	}
	page := termText(t, s, map[string]any{"cmd": "help cmd"})
	if strings.Contains(page, "inside one shell line") {
		t.Errorf("`help cmd` claims `&&` is not a directive operator:\n%s", page)
	}
	if !strings.Contains(page, "conditional on the first") {
		t.Errorf("`help cmd` no longer says what `&&`/`||` do between directives:\n%s", page)
	}
}

// 2. A `$` in cmd is a reference only while its own table is in use — the rule a
// reader could not derive, because it changes when a table appears. With no table
// `run a1f3:1 $FOO` passes through; with `vars` in use the same line is refused.
func TestADollarIsAReferenceOnlyWhileItsTableIsInUse(t *testing.T) {
	s := newTestServer(t)
	pass := termText(t, s, map[string]any{
		"cmd":     `run a1f3:1 $FOO`,
		"dry_run": true,
	})
	if !strings.Contains(pass, "Expanded: $FOO") {
		t.Errorf("with no table a `$FOO` in cmd no longer reaches the shell as typed:\n%s", pass)
	}
	refused := termText(t, s, map[string]any{
		"cmd":  `run a1f3:1 $FOO`,
		"vars": map[string]any{"OTHER": "1"},
	})
	if !statusLineIs(refused, "400") {
		t.Errorf("with `vars` in use an undefined $FOO was accepted:\n%s", refused)
	}
	page := termText(t, s, map[string]any{"cmd": "help args"})
	if !strings.Contains(page, "A `$` IN `cmd` IS A REFERENCE ONLY WHILE ITS OWN TABLE IS IN USE") {
		t.Errorf("`help args` does not state the per-table rule:\n%s", page)
	}
}

// 3. The undefined-`$` refusal said "no shell expands a $ for you", a claim true
// only of the two states the message fires in — a reader with a payload position
// read it as a universal rule and found the opposite in the next dry-run.
func TestTheUndefinedVarsRefusalDoesNotOverclaimAboutShells(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{
		"cmd":  `run a1f3:1 $FOO`,
		"vars": map[string]any{"OTHER": "1"},
	})
	if strings.Contains(out, "no shell expands") {
		t.Errorf("the refusal claims no shell expands a $, which is false of a payload:\n%s", out)
	}
	if !strings.Contains(out, "no named table defines $FOO") {
		t.Errorf("the refusal no longer names the missing variable:\n%s", out)
	}
}

// 4. The no-`$` frame shorthand was stated at four different scopes, and the tables
// MERGE — `args` as an object and `vars` arrive at the peer key for key together,
// which no page said.
func TestTheFrameShorthandMergesItsNamedTables(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{
		"cmd":     `call a1f3 cdp:1`,
		"args":    map[string]any{"a": 1},
		"vars":    map[string]any{"b": 2},
		"dry_run": true,
	})
	if !strings.Contains(out, `Expanded: {"a":1,"b":2}`) {
		t.Errorf("args-as-object and vars no longer merge into one frame:\n%s", out)
	}
	for _, page := range []string{"help args", "help cdp", "help call", "help mcp"} {
		got := termText(t, s, map[string]any{"cmd": page})
		if !strings.Contains(got, "merge") {
			t.Errorf("%s states the no-$ shorthand without the merge:\n%s", page, firstLines(got, 8))
		}
	}
}

// 5. `help channel` derived its verbs from usage lines, and the three that spell a
// channel as the pair <session> <index> were missing — so the page a reader goes to
// for "how do I read a channel" did not name `read`.
func TestTheChannelNodePageNamesTheVerbsThatSpellItAsAPair(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help channel"})
	for _, want := range []string{"read <session> <index>", "reader <session> <index>", "close <session>"} {
		if !strings.Contains(page, want) {
			t.Errorf("`help channel` omits %q:\n%s", want, page)
		}
	}
}

// 6. The glued-reference refusal printed the scanner's NAME (`1` for `$1a`) — a
// token the caller never typed — and then offered a flag-order example, which is
// the remedy for the other shape that reaches this refusal.
func TestTheGluedReferenceRefusalQuotesTheWordAndItsOwnRemedy(t *testing.T) {
	s := newTestServer(t)
	glued := termText(t, s, map[string]any{"cmd": `run a1f3:1 $1a`, "args": []any{"b"}})
	if !strings.Contains(glued, `"$1a"`) {
		t.Errorf("the refusal does not quote the word the caller wrote:\n%s", glued)
	}
	if strings.Contains(glued, "Put the flags before the reference") {
		t.Errorf("a glued reference is answered with the flag-order remedy:\n%s", glued)
	}
	flags := termText(t, s, map[string]any{"cmd": `run a1f3:1 $1 --until done`, "args": []any{"echo done"}})
	if !strings.Contains(flags, `"$1"`) || !strings.Contains(flags, "Put the flags before the reference") {
		t.Errorf("the misplaced-flag refusal lost its own remedy:\n%s", flags)
	}
}
