package directive

import (
	"strings"
	"testing"
)

// TestAJSONFlagArrivesAsDataAndNotInTheLine is the same rule `call`'s frame follows, one
// family of flags over.
//
// A flag whose value is a structure has the identical problem: the command line is split
// into words before anything reads it, so `--values {"A":"b"}` arrives as `{A:b}`.
// --values is the last of its family (an extension's other field flags were removed with
// the document rewrite), so it is also the one that has to keep the rule alive. Single quotes repair it — and the repair is the
// trap, because it has to be right twice, in the line and in the JSON, and every miss is a
// turn. The measured failure behind `call` was 53 retries of one frame; these flags were
// simply not exercised enough to be counted.
//
// EVERY SPELLING OF THE LITERAL IS REFUSED, and every door the refusal names is verified to
// work — a refusal that advertises a route that does not exist is worse than no refusal.
func TestAJSONFlagArrivesAsDataAndNotInTheLine(t *testing.T) {
	for _, tc := range []struct {
		verb string
		flag string
		body string
		door string // the value form that must work
	}{
		// --values IS THE ONLY JSON FLAG LEFT. --headers, --targets and --forwards went
		// with the rest of the extension's field flags: an extension is a document, so a
		// structure in the line is no longer a shape the language offers there. The rule still
		// needs a home, because --values is how a package's holes get filled.
		{"create", "values", `{"host":"pi"}`, `{"host":"pi"}`},
		{"edit", "values", `{"host":"pi"}`, `{"host":"pi"}`},
	} {
		// The verbs differ in what they need before the flag, so the probe is built from
		// the verb's own first form rather than from a hand-written line per case.
		prefix := tc.verb + " ext demo "
		for _, spelling := range []string{
			tc.body,             // bare: the splitter eats the quotes
			"'" + tc.body + "'", // single quotes: the spelling that used to be taught
			`"` + tc.body + `"`, // double quotes: the same trap, escaped differently
			"$" + "F",           // the door: one named value
		} {
			cmd := prefix + "--" + tc.flag + " " + spelling
			sub := Subst{}
			if spelling == "$F" {
				sub = Subst{Named: map[string]string{"F": tc.door}}
			}
			f, err := ParseWithSubst(cmd, sub)
			if spelling == "$F" {
				if err != nil {
					t.Errorf("%s --%s through $F was refused, so the refusal above names a door that "+
						"does not open:\n  cmd: %s\n  err: %v", tc.verb, tc.flag, cmd, err)
					continue
				}
				if got, ok := f.Statements[0].Flag(tc.flag); !ok || got != tc.door {
					t.Errorf("%s --%s through $F arrived as %q, want %q", tc.verb, tc.flag, got, tc.door)
				}
				continue
			}
			if err == nil {
				t.Errorf("%s --%s %s was accepted; the line is split into words, so this is the "+
					"spelling that has to be right twice and is wrong once", tc.verb, tc.flag, spelling)
				continue
			}
			// The refusal has to name all three doors, or the caller learns one and
			// discovers the others by failing again.
			for _, want := range []string{"$F", "$1", "@/tmp/"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s --%s refusal does not name %q, so a caller with a big value is "+
						"left to guess:\n%v", tc.verb, tc.flag, want, err)
				}
			}
			if strings.Contains(err.Error(), "__hole_") {
				t.Errorf("%s --%s refusal quotes the substitution marker:\n%v", tc.verb, tc.flag, err)
			}
			// THE EXAMPLE HAS TO BE THE RIGHT SHAPE. --values fills a hole, and a hole is any
			// TOML value, so the smallest one is an object. A refusal that showed a list would
			// teach a shape the next call may reject.
			if !strings.Contains(err.Error(), `{"X-Api-Key":"..."}`) {
				t.Errorf("%s --%s: the refusal does not show the object form:\n%v", tc.verb, tc.flag, err)
			}
		}
	}
}

// TestAJSONFlagReadsAFileWhenItNamesOne: the third door has to be real at the layer that
// can read files. The parser must not touch the filesystem, so `@path` passes through it
// untouched and is read where the value is used.
func TestAJSONFlagReadsAFileWhenItNamesOne(t *testing.T) {
	f, err := ParseWithSubst(`create ext demo --values @/tmp/h.json`, Subst{})
	if err != nil {
		t.Fatalf("--values @/tmp/h.json was refused by the parser, which must not read files "+
			"and so must not judge this value:\n%v", err)
	}
	if got, _ := f.Statements[0].Flag("values"); got != "@/tmp/h.json" {
		t.Errorf("the path arrived as %q; it has to reach the reader intact", got)
	}
}

// TestAJSONFlagValueIsStillCheckedWhenItArrivesAsData: refusing the literal must not make
// the value unchecked. A malformed object that arrives through $F is the caller's own
// mistake, and the refusal has to arrive at the layer that still has their text.
func TestAJSONFlagValueIsStillCheckedWhenItArrivesAsData(t *testing.T) {
	for _, cmd := range []string{
		`create ext demo --values $F`,
		`create ext demo --values $F`,
	} {
		_, err := ParseWithSubst(cmd, Subst{Named: map[string]string{"F": "{not json}"}})
		if err == nil {
			t.Errorf("%s with F={not json} was accepted", cmd)
			continue
		}
		if !strings.Contains(err.Error(), "not JSON") {
			t.Errorf("%s: the refusal does not say the value is not JSON:\n%v", cmd, err)
		}
		// It has to quote what it received: a refusal that pastes the caller's bytes back
		// reads as "here is a value to retry", and an invalid fragment is the one thing not
		// to retry.
		if !strings.Contains(err.Error(), `"{not json}"`) {
			t.Errorf("%s: the refusal does not quote what it received:\n%v", cmd, err)
		}
		if strings.Contains(err.Error(), "__hole_") {
			t.Errorf("%s: the refusal quotes the substitution marker:\n%v", cmd, err)
		}
	}
}
