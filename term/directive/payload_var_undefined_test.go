package directive

import (
	"strings"
	"testing"
)

// TestAValueRegionIsNotALiteralDollar pins #298.
//
// `put daily $MISSING` with NO vars table was accepted and stored the eight characters
// `$MISSING`; the same line with a table that simply lacked that name was refused with
// "no named table defines $MISSING". One behaviour depended on whether the TABLE was
// empty instead of on whether the NAME had a value — the same call, two answers.
//
// The exemption that made it possible is a real one: with no table, `grep $HOME` is
// the shell's own `$HOME` and must pass through. It applies where a shell reads the
// `$`, and a verb that declared `PayloadType: PayloadVar` said its payload is ONE
// REFERENCE and that the shell text arrives in that value — so inside that region the
// shell expands nothing, and an undefined name has one reading: a misspelling.
//
// This is not a new rule; it is the other half of one that already fired. Non-empty
// table, missing name → refused. Empty table → let it through. A rule that fires in
// one direction is the shape this parser refuses elsewhere.
func TestAValueRegionIsNotALiteralDollar(t *testing.T) {
	// `spanVerbatim` is half of the declaration and not a detail: it is what says the
	// payload is DATA, so no shell reads it. `run` uses the default mode because its
	// value IS a shell line, and there an undefined `$NAME` is still the shell's own —
	// that is why the rule cannot be about the empty table alone.
	g := NewGrammar([]Op{{
		Name: "put", Kind: KindPayload, Target: true, PayloadSpan: SpanVerbatim,
		PayloadType: PayloadVar, Usage: "put <tree> $1",
	}})
	cases := []struct {
		name string
		sub  Subst
	}{
		{"empty table", Subst{}},
		{"table that lacks the name", Subst{Named: map[string]string{"OTHER": "x"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseGrammar("put daily $MISSING", tc.sub, g)
			if err == nil {
				t.Fatalf("$MISSING was stored as the payload's literal bytes")
			}
			if !strings.Contains(err.Error(), "no named table defines $MISSING") {
				t.Errorf("the refusal must name the variable:\n%v", err)
			}
		})
	}
}

// TestAShellOwnedDollarStaysALiteral is the negative half: the exemption must keep
// applying everywhere a shell can read, or `grep $HOME` stops meaning what it says.
//
// Two shapes that must keep the old reading: a KindFlags verb (its payload is in no
// declared region), and a PayloadVar verb whose payload IS a shell line (`run`, whose
// value the terminal reads) — the probe table in this package writes `run … $cmd` on
// purpose, and it is the counterexample that keeps the strict rule from being about
// "an empty table" instead of "a region no shell reads".
func TestAShellOwnedDollarStaysALiteral(t *testing.T) {
	g := NewGrammar([]Op{{Name: "grep", Kind: KindFlags, Usage: "grep $1"}})
	f, err := ParseGrammar("grep $HOME", Subst{}, g)
	if err != nil {
		t.Fatalf("grep $HOME: %v", err)
	}
	if got := f.Statements[0].Path; got != "grep $HOME" {
		t.Errorf("$HOME did not survive as the shell's own variable, Path = %q", got)
	}

	// And the shell-line value region: `run h:1 $cmd` with no vars hands `$cmd` to the
	// terminal, which expands it. Refusing it would break a documented spelling — and it
	// is why `run` declares SpanCommandLine instead of leaving the field unset.
	run := NewGrammar([]Op{{
		Name: "run", Kind: KindPayload, Target: true, PayloadType: PayloadVar,
		PayloadSpan: SpanCommandLine,
		Usage:       "run <channel> $1",
	}})
	f, err = ParseGrammar("run h:1 $cmd", Subst{}, run)
	if err != nil {
		t.Fatalf("run h:1 $cmd with no vars: %v", err)
	}
	if got := f.Statements[0].Payload; got != "$cmd" {
		t.Errorf("payload = %q, want the shell's own $cmd", got)
	}
}

// TestADeclaredValueRegionSurvivesItsOwnValue pins that the check did not loosen the
// substitution itself: a defined name still fills the payload, which is the case every
// caller of a PayloadVar verb writes.
func TestADeclaredValueRegionSurvivesItsOwnValue(t *testing.T) {
	g := NewGrammar([]Op{{
		Name: "put", Kind: KindPayload, Target: true, PayloadSpan: SpanVerbatim,
		PayloadType: PayloadVar, Usage: "put <tree> $1",
	}})
	f, err := ParseGrammar("put daily $BODY", Subst{Named: map[string]string{"BODY": "the text"}}, g)
	if err != nil {
		t.Fatalf("put daily $BODY: %v", err)
	}
	if got := f.Statements[0].Payload; got != "the text" {
		t.Errorf("payload = %q, want the caller's value", got)
	}
}

// TestTheSpacedChannelAddressIsOneWordInBothWalks pins the second defect #298's fix
// uncovered: the span walk and the parser disagreed about how many words a target
// takes.
//
// `run x 1 $1` is the spaced spelling of the channel `x:1`. parseStatement folds the
// two words into one address; statementRawSpans did not, so the payload region started
// at `1` and the reference beside it looked like shell text glued to a literal — the
// line was refused with "a variable cannot sit inside a shell line" about a line that
// has no shell text in it at all. One fold, two walks, one rule.
func TestTheSpacedChannelAddressIsOneWordInBothWalks(t *testing.T) {
	f, err := ParseWithSubst("run x 1 $1", Subst{Pos: []string{"echo hi"}})
	if err != nil {
		t.Fatalf("the spaced channel address was not folded before the payload: %v", err)
	}
	st := f.Statements[0]
	if st.Target != "x:1" {
		t.Errorf("target = %q, want the folded address x:1", st.Target)
	}
	if st.Payload != "echo hi" {
		t.Errorf("payload = %q, want the caller's value", st.Payload)
	}
}

// TestHalfADeclarationFailsTowardRefusal pins the defect #298's own fix left behind.
//
// `PayloadType: PayloadVar` says the payload is ONE REFERENCE. Who reads the text that
// reference resolves to is a second question, and when the zero value answered it, a
// verb that declared only the first half inherited the shell's PERMISSIVE reading from a
// field nobody wrote. The result was the worst shape a data verb can have:
//
//	put daily:fact $MISSING     with no vars     →  ok, and "$MISSING" is stored
//
// — the eight literal characters, written into the database, answered 200. The same call
// with a table that merely lacked that ONE name was refused, so the rule fired in exactly
// one direction. A caller that never passed `vars` at all — the common case for a shell
// piping text in — could not hit the good direction.
//
// THE FIX IS NOT A NEW RULE, IT IS WHERE THE DEFAULT POINTS. Forgetting half a
// declaration must fail toward "refuse and name the variable", never toward "write the
// reference into the destination". So the permissive reading has to be DECLARED
// (SpanCommandLine, which is what `run` and `input` do — their value is a shell line) and
// the undeclared default is the strict one.
func TestHalfADeclarationFailsTowardRefusal(t *testing.T) {
	// The declaration exactly as an embedder writes it when it forgets the second half:
	// no PayloadSpan at all.
	g := NewGrammar([]Op{{
		Name: "put", Kind: KindPayload, Target: true, TargetOptional: true,
		PayloadType: PayloadVar,
		Flags:       []string{"session", "at"},
		Usage:       "put [<tree>] [--session <id>] $TEXT",
	}})
	for _, line := range []string{
		"put daily:fact $MISSING",
		"put --session s1 $MISSING",
		"put daily:fact --at 2026-01-01 $MISSING",
	} {
		_, err := ParseGrammar(line, Subst{}, g)
		if err == nil {
			t.Errorf("%q was accepted and stored the reference's literal bytes", line)
			continue
		}
		if !strings.Contains(err.Error(), "no named table defines $MISSING") {
			t.Errorf("%q must be refused by naming the variable:\n%v", line, err)
		}
	}

	// THE OTHER DIRECTION IS STILL OPEN, which is what keeps the default honest rather
	// than merely strict: a verb that DECLARES a shell line keeps passing an undefined
	// name through for the remote shell to expand.
	if _, err := ParseGrammar("put daily $cmd", Subst{}, NewGrammar([]Op{{
		Name: "put", Kind: KindPayload, Target: true, PayloadType: PayloadVar,
		PayloadSpan: SpanCommandLine, Usage: "put <tree> $1",
	}})); err != nil {
		t.Errorf("a declared shell-line payload was refused: %v", err)
	}

	// And the verbs this build ships that ARE shell lines must keep working with no
	// table, because that is a documented spelling and `run … $cmd` appears in the probe
	// tables on purpose.
	for _, line := range []string{"run h:1 $cmd", "run h:1 $MISSING", "input h:1 $cmd"} {
		if _, err := ParseWithSubst(line, Subst{}); err != nil {
			t.Errorf("%q is a shell line with no table and must pass through: %v", line, err)
		}
	}
}

// TestTheShippedShellLineVerbsDeclareTheirSpan is the mechanical half: the fix above is
// only correct while `run` and `input` SAY a shell reads their value. Reading it from an
// absent field is what broke the data verbs, so the two that rely on the permissive
// reading have to carry the declaration rather than inherit it.
func TestTheShippedShellLineVerbsDeclareTheirSpan(t *testing.T) {
	for _, name := range []string{"run", "input"} {
		op, ok := DefaultGrammar.Lookup(name)
		if !ok {
			t.Fatalf("%s is not in the default grammar", name)
		}
		if op.PayloadSpan != SpanCommandLine {
			t.Errorf("%s relies on the permissive reading but does not declare it: PayloadSpan = %v.\n"+
				"Its payload is a shell line, so it must say SpanCommandLine explicitly — an unset span is "+
				"read strictly for a PayloadVar verb, and that is the rule that stops `$MISSING` from being "+
				"stored as literal bytes.", name, op.PayloadSpan)
		}
	}
	// The data verbs in this build go the other way: `call` declares a verbatim frame,
	// and an unset span on a data verb is the strict default.
	if op, ok := DefaultGrammar.Lookup("call"); !ok || op.PayloadSpan != SpanVerbatim {
		t.Errorf("call must keep declaring SpanVerbatim")
	}
	for _, op := range DefaultGrammar.Ops() {
		if op.PayloadType != PayloadVar {
			continue
		}
		if op.Name != "run" && op.Name != "input" && op.PayloadSpan == SpanCommandLine {
			t.Errorf("%s declares a shell-line payload; only run and input should, because a shell "+
				"reading a value is what makes an undefined name pass through instead of being reported", op.Name)
		}
	}
}

// TestTheOtherNamespaceHasTheSameHole is the positional half of the same rule.
//
// #298 was reported as `$MISSING` being stored as eight literal characters. The
// argument namespace had the identical hole and the fix above left it open: with no
// `args` at all, `put daily $1` was accepted and stored the two characters `$1`, while
// `put daily $2` — the same mistake one index over — was refused because the list was
// shorter than the index. One rule, two answers, decided by which namespace the caller
// happened to use.
//
// The exemption that made it possible is the shell's, not the empty table's: with no
// args, `run h:1 $1` is the shell's own positional parameter, and that spelling must
// keep working. What decides is whether a shell reads the region — the same question
// `$NAME` asks — so the two namespaces now answer alike.
func TestTheOtherNamespaceHasTheSameHole(t *testing.T) {
	g := NewGrammar([]Op{{
		Name: "put", Kind: KindPayload, Target: true, TargetOptional: true,
		PayloadType: PayloadVar, Usage: "put [<tree>] $1",
	}})
	for _, line := range []string{"put daily $1", "put daily $0"} {
		_, err := ParseGrammar(line, Subst{}, g)
		if err == nil {
			t.Errorf("%q was accepted and stored the reference's literal bytes", line)
			continue
		}
		if !strings.Contains(err.Error(), "args") {
			t.Errorf("%q must be refused by naming the argument channel:\n%v", line, err)
		}
	}

	// A value that IS there still fills the payload.
	if f, err := ParseGrammar("put daily $1", Subst{Pos: []string{"the text"}}, g); err != nil {
		t.Fatalf("put daily $1 with one arg: %v", err)
	} else if got := f.Statements[0].Payload; got != "the text" {
		t.Errorf("payload = %q, want the caller's value", got)
	}

	// And the shell keeps its own `$1`, because a declared shell line is where a shell
	// reads it. This is the case that must not be dragged along by the fix.
	if f, err := ParseGrammar("put daily $1", Subst{}, NewGrammar([]Op{{
		Name: "put", Kind: KindPayload, Target: true, PayloadType: PayloadVar,
		PayloadSpan: SpanCommandLine, Usage: "put <tree> $1",
	}})); err != nil {
		t.Errorf("a declared shell-line payload lost the shell's own $1: %v", err)
	} else if got := f.Statements[0].Payload; got != "$1" {
		t.Errorf("payload = %q, want $1 untouched", got)
	}
}
