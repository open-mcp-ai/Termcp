package directive

import (
	"strings"
	"testing"
)

// TestAJSONFlagArrivesAsDataAndNotInTheLine is the same rule `call`'s frame follows, one
// family of flags over.
//
// A flag whose value is a structure (--headers, --forwards, --targets, --values) has the
// identical problem: the command line is split into words before anything reads it, so
// `--headers {"A":"b"}` arrives as `{A:b}`. Single quotes repair it — and the repair is the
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
		{"create", "headers", `{"X-Api-Key":"k"}`, `{"X-Api-Key":"k"}`},
		{"create", "targets", `[{"host":"pi"}]`, `[{"host":"pi"}]`},
		{"create", "forwards", `[{"kind":"remote","local_port":1}]`, `[{"kind":"remote","local_port":1}]`},
		{"create", "values", `{"host":"pi"}`, `{"host":"pi"}`},
		{"edit", "headers", `{"X-Api-Key":"k"}`, `{"X-Api-Key":"k"}`},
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
			// THE EXAMPLE HAS TO BE THE RIGHT SHAPE. A targets list shown as an object would
			// teach `vars: {"F": {"host":"pi"}}`, and the next call gets "must be a JSON
			// array" — one refusal immediately followed by another is worse than silence.
			if tc.flag == "targets" || tc.flag == "forwards" {
				if strings.Contains(err.Error(), `vars:  {"F": {`) {
					t.Errorf("%s --%s is a list and the refusal offers an object:\n%v", tc.verb, tc.flag, err)
				}
				if !strings.Contains(err.Error(), `[{"host":"pi"}]`) {
					t.Errorf("%s --%s: the refusal does not show the list form:\n%v", tc.verb, tc.flag, err)
				}
			} else if !strings.Contains(err.Error(), `{"X-Api-Key":"..."}`) {
				t.Errorf("%s --%s: the refusal does not show the object form:\n%v", tc.verb, tc.flag, err)
			}
		}
	}
}

// TestAJSONFlagReadsAFileWhenItNamesOne: the third door has to be real at the layer that
// can read files. The parser must not touch the filesystem, so `@path` passes through it
// untouched and is read where the value is used.
func TestAJSONFlagReadsAFileWhenItNamesOne(t *testing.T) {
	f, err := ParseWithSubst(`create ext demo --headers @/tmp/h.json`, Subst{})
	if err != nil {
		t.Fatalf("--headers @/tmp/h.json was refused by the parser, which must not read files "+
			"and so must not judge this value:\n%v", err)
	}
	if got, _ := f.Statements[0].Flag("headers"); got != "@/tmp/h.json" {
		t.Errorf("the path arrived as %q; it has to reach the reader intact", got)
	}
}

// TestAJSONFlagValueIsStillCheckedWhenItArrivesAsData: refusing the literal must not make
// the value unchecked. A malformed object that arrives through $F is the caller's own
// mistake, and the refusal has to arrive at the layer that still has their text.
func TestAJSONFlagValueIsStillCheckedWhenItArrivesAsData(t *testing.T) {
	for _, cmd := range []string{
		`create ext demo --headers $F`,
		`create ext demo --targets $F`,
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
