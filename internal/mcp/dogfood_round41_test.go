package mcp

import (
	"strings"
	"testing"
	"time"
)

// Round 41 (dogfood round 9): two wrong statements and seven gaps. Each test below
// pins one of the fixes. See docs/agents/interface-alignment.md.

// 1. The undefined-`$NAME` refusal named `vars` when the table was `args` (as an
// object) — the named table is one table under three spellings, so the refusal now
// names the rule and the three arguments, and the unused-value message names no
// table at all.
func TestTheUndefinedNameRefusalNamesNoTableItCannotSee(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{
		"cmd":     `run a1f3:1 $FOO`,
		"args":    map[string]any{"X": "1"},
		"dry_run": true,
	})
	if !statusLineIs(out, "400") {
		t.Fatalf("an undefined $FOO with an object args was accepted:\n%s", out)
	}
	if strings.Contains(out, "vars does not define") {
		t.Errorf("the refusal names `vars` when the table was `args`:\n%s", out)
	}
	if !strings.Contains(out, "no named table defines $FOO") {
		t.Errorf("the refusal no longer names the missing variable:\n%s", out)
	}
	for _, want := range []string{"`vars`", "`secrets`", "`args` as an object"} {
		if !strings.Contains(out, want) {
			t.Errorf("the remedy does not name %s:\n%s", want, out)
		}
	}

	unused := termText(t, s, map[string]any{
		"cmd":     `ls`,
		"args":    map[string]any{"a": 1},
		"dry_run": true,
	})
	if !strings.Contains(unused, "cmd never references $a") {
		t.Fatalf("the unused-value refusal no longer names the value:\n%s", unused)
	}
	if strings.Contains(unused, "vars you passed") {
		t.Errorf("the unused-value refusal names `vars` when the table was `args`:\n%s", unused)
	}
}

// 2. `&` is termcp's statement operator, so it is in neither the payload nor the
// Path, and `help cmd` names it like `;`.
func TestTheAmpersandIsTermcpsOperatorInTheReply(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{
		"cmd":     `run a1f3:1 $1 &`,
		"args":    []any{"echo hi"},
		"dry_run": true,
	})
	if !strings.Contains(out, "Expanded: echo hi") || strings.Contains(out, "echo hi &") {
		t.Errorf("the payload kept the statement operator:\n%s", out)
	}
	if strings.Contains(out, "Path: run a1f3:1 echo hi &") {
		t.Errorf("the Path kept the statement operator:\n%s", out)
	}
	plain := termText(t, s, map[string]any{"cmd": `ls host &`, "dry_run": true})
	if !strings.Contains(plain, "Path: ls host\n") {
		t.Errorf("an address verb's Path kept the operator:\n%s", plain)
	}

	page := termText(t, s, map[string]any{"cmd": "help cmd"})
	if !strings.Contains(page, "or `&`") {
		t.Errorf("`help cmd` does not name `&` among the separators:\n%s", page)
	}
}

// 3. A refusal reached from `notify` called the toast body "a shell line", and the
// misplaced-flag remedy printed for a verb that has no payload flag to move.
func TestTheGluedRefusalSpeaksOfAReferenceNotAShell(t *testing.T) {
	s := newTestServer(t)
	toast := termText(t, s, map[string]any{
		"cmd":     `notify "price is $5"`,
		"args":    []any{"a", "b", "c", "d", "e"},
		"dry_run": true,
	})
	if !statusLineIs(toast, "400") {
		t.Fatalf("the notify body with a `$` and a table was accepted:\n%s", toast)
	}
	if strings.Contains(toast, "shell") {
		t.Errorf("the refusal tells a notify caller about a shell:\n%s", toast)
	}
	if !strings.Contains(toast, "cannot sit inside a payload") {
		t.Errorf("the refusal does not name the shape:\n%s", toast)
	}

	// The misplaced-flag remedy belongs to a reference that IS the payload's first
	// word with flags after it — not to a whole word that merely ends the statement.
	word := termText(t, s, map[string]any{
		"cmd":     `notify price $1`,
		"args":    []any{"hi"},
		"dry_run": true,
	})
	if strings.Contains(word, "Put the flags before the reference") {
		t.Errorf("a whole word at the end was answered with the flag-order remedy:\n%s", word)
	}
	flags := termText(t, s, map[string]any{
		"cmd":     `run a1f3:1 $1 --until done`,
		"args":    []any{"echo done"},
		"dry_run": true,
	})
	if !strings.Contains(flags, "Put the flags before the reference") {
		t.Errorf("the misplaced-flag refusal lost its own remedy:\n%s", flags)
	}
}

// 4. `$10` was diagnosed as a glued reference (a true statement about the scan and a
// useless one for the caller), and `${10}` was quoted back as `$10`.
func TestTenIsNotAGluedReference(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{
		"cmd":     `run a1f3:1 $10`,
		"args":    []any{"a", "b"},
		"dry_run": true,
	})
	if strings.Contains(out, "mixed with other text") {
		t.Errorf("`$10` was refused as a glued reference:\n%s", out)
	}
	if !strings.Contains(out, "ONE digit") || !strings.Contains(out, "${10}") {
		t.Errorf("the refusal does not say a positional reference is one digit:\n%s", out)
	}
	braced := termText(t, s, map[string]any{
		"cmd":     `run a1f3:1 ${10}`,
		"args":    []any{"a", "b"},
		"dry_run": true,
	})
	if !strings.Contains(braced, "cmd references ${10}") {
		t.Errorf("the out-of-range refusal rewrites the caller's spelling:\n%s", braced)
	}
}

// 5. The guide's home page did not state the per-table rule for `$` — the rule that
// decides whether a `$FOO` is a reference at all.
func TestTheGuideStatesThePerTableDollarRule(t *testing.T) {
	s := newTestServer(t)
	guide := termGuideBody(t, s)
	if !strings.Contains(guide, "a $ is a reference only while its own table holds something") {
		t.Errorf("the guide does not state the table-in-use rule:\n%s", guide)
	}
}

// 6. `key` accepts a `$NAME` but its usage line showed no reference.
func TestTheKeyPageShowsTheReferenceSpelling(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help key"})
	if !strings.Contains(page, "key <channel> <key|$NAME>") {
		t.Errorf("`help key`'s usage line does not show a reference:\n%s", page)
	}
	out := termText(t, s, map[string]any{
		"cmd":     `key a1f3:1 $FOO`,
		"vars":    map[string]any{"FOO": "enter"},
		"dry_run": true,
	})
	if !strings.Contains(out, "Path: key a1f3:1 enter") {
		t.Errorf("the reference in the key slot no longer resolves:\n%s", out)
	}
}

// 7 (round 9 §8). `--no-internal` was named only in the guide; a caller re-reading
// the page it connects from never learned the flag exists.
func TestTheConnectPageNamesTheNoInternalFlag(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help connect", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "--no-internal") {
		t.Errorf("`help connect` does not name --no-internal:\n%s", page)
	}
}

// 8 (round 9 §9). A flag value is in `cmd`, so the table-in-use rule covers it — and
// the page that states the rule did not say so.
func TestAFlagValueFollowsTheSameTableRule(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help args"})
	if !strings.Contains(page, "a flag's value is in `cmd` too") {
		t.Errorf("`help args` does not extend the rule to flag values:\n%s", page)
	}
	lit := termText(t, s, map[string]any{
		"cmd":     `run a1f3:1 --grep $FOO $1`,
		"args":    []any{"x"},
		"dry_run": true,
	})
	if !strings.Contains(lit, `Path: run a1f3:1 --grep $FOO x`) {
		t.Errorf("a flag value with no named table is not the literal pattern:\n%s", lit)
	}
}

// 9 (round 9 §2/§5, measured): with an extension installed the guide was 8398 bytes
// and answered 206 over its own first page. It has to fit the default window in every
// state the instance can be in.
func TestTheGuideFitsTheDefaultWindowWithExtensionsAndState(t *testing.T) {
	s := newExtensionTestServer(t)
	if got := createExtFromDoc(t, s, "zzbox", `command = "node"`, `target = "internal"`); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("create ext: %s", got)
	}
	h := openPipe(t, s, "true")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if g := termText(t, s, map[string]any{"cmd": "get " + h}); strings.Contains(g, "exited") || strings.Contains(g, "error") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	out := termText(t, s, map[string]any{})
	if !strings.HasPrefix(out, "TERM/1 200 OK") {
		t.Errorf("the guide is over the default window:\n%s", strings.SplitN(out, "\n", 2)[0])
	}
	body := termGuideBody(t, s)
	if n := len(body); n > 8192 {
		t.Errorf("the guide body is %d bytes, over the 8192-byte window", n)
	}
	if !strings.Contains(body, "CAPABILITY HUB") {
		t.Error("the extension pointer disappeared with the size fix")
	}
}
