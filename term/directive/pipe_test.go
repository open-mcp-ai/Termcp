package directive

import (
	"strings"
	"testing"
)

// TestAPipeIsTheOnePipelineThisLanguageHas pins the shape and the refusals.
//
// Before this, `read a1f3 | write a2b4 file /x` parsed as ONE statement — `read` —
// and the right side was thrown away with err == nil. A caller that asked for a copy
// got a read and a 200.
func TestAPipeIsTheOnePipelineThisLanguageHas(t *testing.T) {
	f, err := Parse(`read a1f3:1 | write a2b4 file /tmp/x`)
	if err != nil {
		t.Fatalf("read | write must parse: %v", err)
	}
	if len(f.Statements) != 1 {
		t.Fatalf("a pipeline is one statement in the reply, got %d", len(f.Statements))
	}
	left := f.Statements[0]
	if left.Op != "read" || left.Target != "a1f3:1" {
		t.Fatalf("left side = %s %q", left.Op, left.Target)
	}
	if left.Pipe == nil {
		t.Fatal("the right side was dropped again")
	}
	if left.Pipe.Op != "write" || left.Pipe.Kind != "file" || left.Pipe.Key != "/tmp/x" {
		t.Fatalf("right side = %s %q %q", left.Pipe.Op, left.Pipe.Kind, left.Pipe.Key)
	}
	if left.Pipe.Target != "a2b4" {
		t.Fatalf("the destination session was lost: %q", left.Pipe.Target)
	}
	if !left.Pipe.Piped {
		t.Error("the right half does not know it is piped, so it could be run on its own")
	}
	// The echo has to be the whole line: a receipt that echoes only `read …` reads
	// like the copy was never asked for.
	if !strings.Contains(left.Path, "|") {
		t.Errorf("the reply would echo %q, which does not show the copy", left.Path)
	}
}

// TestAPipeIsRefusedWhereItIsNotThatPipeline. Every one of these used to be a silent
// drop of everything to the right of the `|`.
func TestAPipeIsRefusedWhereItIsNotThatPipeline(t *testing.T) {
	cases := []struct {
		src  string
		want string
	}{
		{`read a1f3:1 | grep x`, "must be one"},
		{`read a1f3:1 | read a2b4:1`, "only as `read"},
		{`close a1f3:1 | write a2b4 file /x`, "only as `read"},
		{`write a1f3 file /x --data hi | read a2b4:1`, "only as `read"},
		{`read a1f3:1 | notify hi`, "only as `read"},
		{`connect prod | write a2b4 file /x`, "only as `read"},
		{`read a1f3:1 |& write a2b4 file /x`, "`|&`"},
		{`read a1f3:1 | write a2b4 file /x | write a3c5 file /y`, "exactly two ends"},
	}
	for _, c := range cases {
		_, err := Parse(c.src)
		if err == nil {
			t.Errorf("%s: accepted, and the right side would be silently dropped or guessed", c.src)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error does not name the rule:\n%v", c.src, err)
		}
		// NO VERB EXAMPLE ON A PIPE REFUSAL (dogfood round 15): the statement's Op is
		// the LEFT verb, so the copyable line was `read a1f3:1 --grep …` — under a
		// refusal about a `|`, with no `|` in the example.
		if derr, ok := err.(*Error); ok && !derr.NoExample {
			t.Errorf("%s: a pipe refusal carries the left verb's example\n%v", c.src, err)
		}
	}
}

// TestConnectPipesIntoNotify pins the SECOND pairing, and the fact that it did not turn
// `|` into a general pipe.
//
// THE BUG IT ANSWERS: `connect prod | notify x` used to parse as `connect prod` with the
// right half dropped and err == nil, because the pipeline branch only admitted verbs
// with neither a payload nor a RestValue flag — and `connect` declares `--argv` as a
// RestValue flag. The session came up and the person was never told, silently. The guard
// now asks whether the caller WROTE the flag, which is the same question `--argv ls | wc
// -l` answers differently.
func TestConnectPipesIntoNotify(t *testing.T) {
	f, err := Parse(`connect prod --name web | notify --show "web is up"`)
	if err != nil {
		t.Fatalf("connect | notify must parse: %v", err)
	}
	if len(f.Statements) != 1 {
		t.Fatalf("a pairing is one statement in the reply, got %d", len(f.Statements))
	}
	left := f.Statements[0]
	if left.Op != "connect" || left.Target != "prod" {
		t.Fatalf("left side = %s %q", left.Op, left.Target)
	}
	if left.Pipe == nil || left.Pipe.Op != "notify" {
		t.Fatalf("the right side was dropped: %+v", left.Pipe)
	}
	if !left.Pipe.Piped {
		t.Error("the right half does not know it is piped, so it could be run on its own")
	}
	if got := left.Pipe.Payload; got != `"web is up"` {
		t.Errorf("payload = %q", got)
	}
	if !strings.Contains(left.Path, "|") {
		t.Errorf("the reply would echo %q, which does not show the notification", left.Path)
	}

	// --ARGV OWNS THE REST OF THE LINE, so a `|` beside it is the REMOTE shell's and the
	// statement has no right half. This is the reading the sugar must not steal: a
	// caller running `ls | wc -l` on the host is not asking for a toast.
	g, err := Parse(`connect prod --argv ls | wc -l`)
	if err != nil {
		t.Fatalf("a pipeline inside --argv must be the caller's: %v", err)
	}
	if g.Statements[0].Pipe != nil {
		t.Fatal("--argv lost its shell pipeline to the termcp `|`")
	}
	if got, _ := g.Statements[0].Flag("argv"); got != "ls | wc -l" {
		t.Errorf("argv = %q, want the whole program line", got)
	}
}

// TestAPayloadVerbKeepsItsPipe: `notify hi | connect prod` is a notification whose BODY
// says `hi | connect prod`, not a pairing in reverse. A payload verb owns the rest of the
// line, which is the rule that makes `run h:1 $1` able to carry a shell pipeline at all —
// so the reverse spelling is not a silently dropped half, it is the body.
func TestAPayloadVerbKeepsItsPipe(t *testing.T) {
	f, err := Parse(`notify hi | connect prod`)
	if err != nil {
		t.Fatalf("a payload verb owns the rest of the line: %v", err)
	}
	if f.Statements[0].Pipe != nil {
		t.Fatal("a payload verb was read as the left end of a pairing")
	}
	if got := f.Statements[0].Payload; got != "hi | connect prod" {
		t.Errorf("payload = %q", got)
	}
}

// TestAPayloadDoesNotKeepItsPipe pins the end of the two-language ambiguity.
//
// `run h:1 $1 | wc -l` used to mean "the remote shell pipes `$1` into wc", because the
// payload of a payload verb was the rest of the line and the `|` in it belonged to the
// shell. That is the same text in which a termcp `|` is an operator, so which language
// was speaking could only be decided by knowing the verb — and the mistake it invites
// is silent: `run h:1 ls | write h:2 file /x` asks the REMOTE shell for a program
// called `write`, which on Linux exists (it messages another user's terminal).
//
// A payload is now exactly one reference, so the pipe has nowhere to hide: it is
// either the value's own text (`args: ["ls | wc -l"]`) or it is refused.
func TestAPayloadDoesNotKeepItsPipe(t *testing.T) {
	if _, err := Parse(`run h:1 $1 | wc -l`); err == nil {
		t.Fatal("a shell pipeline written beside a reference was accepted")
	}

	// Inside the value it is the shell's, and nothing rescans it.
	f, err := ParseWithSubst(`run h:1 $1`, Subst{Pos: []string{"ls | wc -l"}})
	if err != nil {
		t.Fatalf("a pipeline inside the value must be the caller's: %v", err)
	}
	if got := f.Statements[0].Payload; got != "ls | wc -l" {
		t.Fatalf("payload = %q", got)
	}
	if f.Statements[0].Pipe != nil {
		t.Fatal("a pipe inside a value was read as a termcp pipeline")
	}
}

// TestAPipeOnASubstitutedTargetWaitsForTheValue: the pair is built at parse time, so
// the target check that runs after substitution has to see the RIGHT side too. A
// wrong kind there would otherwise reach the dispatcher.
func TestAPipeOnASubstitutedTargetWaitsForTheValue(t *testing.T) {
	f, err := ParseWithSubst(`read $1 | write a2b4 file /x`, Subst{Pos: []string{"a1f3:1"}})
	if err != nil {
		t.Fatalf("a substituted channel is a channel: %v", err)
	}
	if f.Statements[0].Pipe == nil {
		t.Fatal("the pipeline was lost when the target came from args")
	}
}

// TestAnUnspacedPipeIsTheOperatorToo. There is no lexical exception: every `|` between
// two verbs is the pipeline operator, spaced or not. The usage lines' `a|b`
// alternatives are documentation, and the test that parses those lines reduces them
// before handing them to the parser — the parser does not carry a special case for
// prose.
func TestAnUnspacedPipeIsTheOperatorToo(t *testing.T) {
	if _, err := Parse(`read a1f3:1|write a2b4 file /x`); err != nil {
		t.Fatalf("an unspaced pipeline must still parse: %v", err)
	}
	// And the silent drop is gone in this spelling too.
	if _, err := Parse(`read a1f3:1|grep x`); err == nil {
		t.Error("an unspaced pipe on a non-write right side is still silently dropped")
	}
}

// TestNoFreeCombinations pins the whole point of the operator: THREE FIXED PAIRS, and
// every other combination of two verbs is refused.
//
// THE TABLE IS THE ANSWER, so the assertion is exhaustive rather than a list of
// mistakes somebody thought of: every verb crossed with every verb, and only
// `read | write`, `connect | notify` and `call | write` are pairings at all. A fourth
// pair cannot arrive by accident — adding one means editing this test, which is the
// decision being asked for — and a pair cannot be freed up either, because the two
// ends must name EACH OTHER.
//
// `call | write` IS THE THIRD PAIR, and it is the one pairing that is not a copy: the
// left end is a tool call and the sink is the same `write … file <path>` the copy uses,
// so the same permission path answers both.
//
// IT ASKS isPipePair BECAUSE THAT IS WHAT parsePipeline ASKS. A test that only listed
// refusals would pass while a new `PipeEnd` silently widened the vocabulary, and the
// caller would learn the new pair from a refusal message rather than from a decision.
func TestNoFreeCombinations(t *testing.T) {
	g := DefaultGrammar
	pairs := g.PipePairs()
	want := [][2]string{{"read", "write"}, {"connect", "notify"}, {"call", "write"}}
	if len(pairs) != len(want) {
		t.Fatalf("this language has %d pairings, want %d: %v", len(pairs), len(want), pairs)
	}
	for i := range want {
		if pairs[i] != want[i] {
			t.Fatalf("pairing %d = %v, want %v (the copy pair leads)", i, pairs[i], want[i])
		}
	}

	allowed := map[[2]string]bool{
		{"read", "write"}: true, {"connect", "notify"}: true, {"call", "write"}: true,
	}
	ops := g.Ops()
	for _, l := range ops {
		for _, r := range ops {
			got := isPipePair(g, l.Name, r.Name)
			if want := allowed[[2]string{l.Name, r.Name}]; got != want {
				t.Errorf("isPipePair(%s, %s) = %v, want %v", l.Name, r.Name, got, want)
			}
		}
	}

	// Symmetry: a pairing is not one-directional. `notify | connect` is not
	// `connect | notify` backwards; it is a body that happens to contain a `|`.
	if isPipePair(g, "notify", "connect") || isPipePair(g, "write", "read") {
		t.Error("a pairing was read in reverse")
	}
}
