package directive

import (
	"strings"
	"testing"
)

// TestAValueThatWasCutOffIsRefused pins the three shapes where a caller's bytes used to
// stop meaning what they wrote.
//
// They are one defect: the words after a directive are read by two grammars at once, and
// wherever the shell grammar takes over without saying so, the rest of the value is
// dropped. Every case below answered 200 before this, with no error anywhere.
func TestAValueThatWasCutOffIsRefused(t *testing.T) {
	cases := []struct{ name, src, want string }{
		// The shell reads `>b` as a redirect, so the value became "a".
		{"a redirect", `write s file /x --data a>b`, "does not take a redirect"},
		// `b` is a second word: the value is "a" and `b` became a positional nobody read.
		{"a second word", `write s file /x --data a b`, "is a separate word after it"},
		{"a second word after another flag", `read s file /x --tail 5 extra`, "is a separate word after it"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse(c.src)
			if err == nil {
				t.Fatalf("%s was accepted; the rest of the value is dropped in silence", c.src)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%s: the refusal does not name what happened:\n%v", c.src, err)
			}
			// The refusal has to carry the fix, because the caller's next attempt is
			// otherwise another guess.
			if !strings.Contains(err.Error(), "--data") && !strings.Contains(err.Error(), "--tail") {
				t.Errorf("%s: the refusal does not name the flag:\n%v", c.src, err)
			}
		})
	}
}

// TestADomainFlagIsNotToldToQuoteItsValue pins the advice, not the diagnosis.
//
// The first sentence of a cut-off refusal is true either way; the fix under it is not.
// "Quote a value that contains a space" works for `--data a b` and cannot be followed
// for a flag whose declared domain has no space in it: `read s file /x --tail 5 extra`
// was told to quote --tail, so the caller quotes, retries, and is refused again
// (dogfood round two). A file statement already names its path, so the stray word is a
// second path and the advice is the one-path refusal.
func TestADomainFlagIsNotToldToQuoteItsValue(t *testing.T) {
	_, err := Parse(`read s file /x --tail 5 extra`)
	if err == nil {
		t.Fatal("a stray word after --tail was accepted")
	}
	msg := err.Error()
	if strings.Contains(msg, "Quote a value that contains a space") {
		t.Errorf("advice the caller cannot follow: --tail takes a number:\n%s", msg)
	}
	if !strings.Contains(msg, "names ONE path") || !strings.Contains(msg, "one statement each") {
		t.Errorf("the stray word is a second path and must be refused as one:\n%s", msg)
	}

	// The free-text flag keeps the quoting advice, because for it the advice is right.
	_, err = Parse(`write s file /x --data a b`)
	if err == nil {
		t.Fatal("`--data a b` was accepted and `b` dropped")
	}
	if !strings.Contains(err.Error(), "Quote a value that contains a space") {
		t.Errorf("a free-text value can hold a space; the refusal must say so:\n%v", err)
	}
}

// TestTheLegalSpellingsStillParse is the other half: a rule that refuses a cut-off value
// must not refuse the ways of writing a value that is not cut off.
func TestTheLegalSpellingsStillParse(t *testing.T) {
	for _, src := range []string{
		`write s file /x --data 'a;b'`,            // quoted: one word, and the `;` is inside it
		`write s file /x --data "a b" --mode hex`, // quoted value, then another flag
		`write s file /x --data=a --mode hex`,     // `=` spells the value, then another flag
		`key s:1 ctrl+c --repeat 2`,               // a bare word that IS this verb's argument
		`help read`,                               // the same, for help
		`read s file /x --tail 5`,                 // a value flag with nothing after it
		`notify --for 5s the body`,                // a payload verb: the word after the flag is its payload
		`run h:1 $1`,                              // a payload that is one reference
	} {
		if _, err := Parse(src); err != nil {
			t.Errorf("%s must parse: %v", src, err)
		}
	}
}

// TestTheEqualsSpellingIsNotACutOff: `--data=a b` writes the value with `=` and leaves
// `b`, which is the same truncation by another spelling.
func TestTheEqualsSpellingIsNotACutOff(t *testing.T) {
	if _, err := Parse(`write s file /x --data=a b`); err == nil {
		t.Error("`--data=a b` was accepted and `b` dropped")
	}
}

// TestAValuelessFlagSwallowsNothing pins the false positive the cutoff rule had.
//
// `--errors` and `--all` take no value at all, so the word after one is never a value
// that was cut off — it is the next thing the caller meant. The rule still ran on them,
// and `help --errors best-practices` was refused with a message describing a value flag
// the usage line does not have ("--errors took \"\" as its value"). A refusal that names
// a shape the caller did not write sends them looking for a mistake they did not make.
func TestAValuelessFlagSwallowsNothing(t *testing.T) {
	for _, src := range []string{
		`help --errors best-practices`,
		`help --all read`,
	} {
		t.Run(src, func(t *testing.T) {
			if _, err := Parse(src); err != nil {
				t.Fatalf("%s was refused, but its flag takes no value:\n%v", src, err)
			}
		})
	}
}

// TestAPathLikeStrayWordIsNotToldToQuote: `write s file /tmp/p --data x /a` got both
// the one-path refusal and "Quote a value that contains a space" — and quoting is the one
// thing nobody meant there (dogfood round 14). A word spelled like a path drops the quote
// advice; a plain word keeps it.
func TestAPathLikeStrayWordIsNotToldToQuote(t *testing.T) {
	_, err := Parse(`write s file /tmp/p --data x /a`)
	if err == nil {
		t.Fatal("the stray path was accepted")
	}
	msg := err.Error()
	if !strings.Contains(msg, "names ONE path") {
		t.Errorf("the one-path diagnosis is missing:\n%s", msg)
	}
	if strings.Contains(msg, "Quote a value that contains a space") {
		t.Errorf("a word spelled like a path is not part of the value:\n%s", msg)
	}
	if _, err := Parse(`write s file /tmp/p --data a b`); err == nil ||
		!strings.Contains(err.Error(), "Quote a value that contains a space") {
		t.Errorf("a plain word keeps the quoting advice: %v", err)
	}
}
