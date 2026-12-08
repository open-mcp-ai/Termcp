package directive

import (
	"strings"
	"testing"
)

// A FRAME IS DATA, SO NOTHING IS SPLICED INTO IT.
//
// This file used to pin the opposite rule: a frame payload ignored the quote state so a
// `$1` inside JSON was substituted (and inserted bare, because a JSON value must not
// arrive shell-quoted). Both halves were fixes for real bugs, and both are obsolete now
// that the interface has a short form: the table IS the frame (`call <peer>` with vars,
// or args), so a value never has to be woven into JSON text at all.
//
// What the old rule could not fix is why it is now refused: the region is not read by the
// grammar, so the same splice was substituted on one path and left literal on another, and
// the caller got either a broken frame or a peer that received the text "$1" — with a
// success in both cases.

func TestAFrameRefusesASplicedReference(t *testing.T) {
	for _, src := range []string{
		`call h '{"expression":"$1"}'`,
		`call h '{"name":"$1"}'`,
		`call h {"id":1,"v":"$1"}`,
		`call h cdp '{"id":$1}'`,
	} {
		t.Run(src, func(t *testing.T) {
			_, err := ParseWithSubst(src, Subst{Pos: []string{"x"}})
			if err == nil {
				t.Fatalf("%q must be refused: a frame is one value", src)
			}
			if !strings.Contains(err.Error(), "ONE value") || !strings.Contains(err.Error(), "vars:") {
				t.Errorf("the refusal must name the rule and the short form: %v", err)
			}
		})
	}
}

// TestAFrameAsOneValueStillWorks: the whole-value forms are what replaced the splice.
func TestAFrameAsOneValueStillWorks(t *testing.T) {
	// Named: the value is the frame.
	f, err := ParseWithSubst(`call h $F`, Subst{Named: map[string]string{"F": `{"method":"ping"}`}})
	if err != nil {
		t.Fatalf("a named frame must parse: %v", err)
	}
	if got := f.Statements[0].Payload; !strings.Contains(got, `"method":"ping"`) {
		t.Errorf("payload = %q, want the frame", got)
	}

	// Positional: same, spelled $1.
	f, err = ParseWithSubst(`call h $1`, Subst{Pos: []string{`{"method":"ping"}`}})
	if err != nil {
		t.Fatalf("a positional frame must parse: %v", err)
	}
	if got := f.Statements[0].Payload; !strings.Contains(got, `"method":"ping"`) {
		t.Errorf("payload = %q, want the frame", got)
	}
}

// TestADollarInsideAFrameIsSafeBecauseTheFrameIsAValue: a `$` that is part of the
// JavaScript is not splicing — jQuery's `$(`, a bare `$` sign — and the way that is
// guaranteed is that the frame no longer travels as line text at all. It is a value, and
// a value is never rescanned for references.
func TestADollarInsideAFrameIsSafeBecauseTheFrameIsAValue(t *testing.T) {
	for _, frame := range []string{
		`{"expression":"$(\".x\").length"}`,
		`{"expression":"a $ sign"}`,
	} {
		if _, err := ParseWithSubst(`call h `+frame, Subst{}); err == nil {
			t.Errorf("the frame %q was accepted as line text", frame)
		}
		f, err := ParseWithSubst(`call h $1`, Subst{Pos: []string{frame}})
		if err != nil {
			t.Errorf("the frame %q was refused as a value: %v", frame, err)
			continue
		}
		if got := f.Statements[0].Payload; got != frame {
			t.Errorf("payload = %q, want the frame unchanged", got)
		}
	}
}

// TestShellQuotingIsUnchangedOutsideFrames pins that none of this leaked into shell text.
func TestShellQuotingIsUnchangedOutsideFrames(t *testing.T) {
	// Inside single quotes a shell expands nothing, so the value the caller passed is
	// never referenced — its own refusal ("never references $1") rather than a silent drop.
	_, err := ParseWithSubst(`run h:1 '$1'`, Subst{Pos: []string{"x"}})
	if err == nil {
		t.Fatal("a value nothing references must be refused, quoted payload or not")
	}
	if !strings.Contains(err.Error(), "never references $1") {
		t.Errorf("the refusal should name the unused value: %v", err)
	}

	// A named value in a shell line is the whole line or it is refused.
	f, err := ParseWithSubst(`run h:1 $V`, Subst{Named: map[string]string{"V": "a b"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := f.Statements[0].Payload, "a b"; got != want {
		t.Errorf("vars payload = %q, want %q", got, want)
	}
}

// TestFrameArgsStillRejectBadIndexes: the splice rule did not weaken the guards — an
// out-of-range reference is still reported.
func TestFrameArgsStillRejectBadIndexes(t *testing.T) {
	_, err := ParseWithSubst(`call h '{"e":"$2"}'`, Subst{Pos: []string{"only"}})
	if err == nil {
		t.Fatal("an out-of-range reference in a frame must be refused")
	}
}
