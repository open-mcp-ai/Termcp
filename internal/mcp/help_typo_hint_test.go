package mcp

// A CALLER THAT IS UNSURE OF A SPELLING TYPES `help <word>`, SO THAT IS WHERE THE
// SUGGESTION HAS TO BE.
//
// `conect` answered `Hint: did you mean connect?` while `help conect` answered
// "unknown directive: conect" and nothing else — the exact caller who needs the
// suggestion got less than the one who did not ask. The two now read the parser's own
// answer, so they cannot drift into disagreeing.

import (
	"strings"
	"testing"
)

func TestHelpOnAMisspeltVerbSuggestsTheOneMeant(t *testing.T) {
	s := newTestServer(t)

	got := termText(t, s, map[string]any{"cmd": "help conect"})
	if !strings.Contains(got, "did you mean connect?") {
		t.Fatalf("`help conect` did not name the verb that was meant:\n%s", got)
	}
	// THE STATUS STAYS WHAT THE BARE WORD ANSWERS: the caller named a directive this
	// build does not have, and that is a bad request rather than a missing resource.
	if !strings.Contains(got, "400") {
		t.Errorf("a misspelt help topic is a 400, not a missing resource:\n%s", got)
	}

	// A WORD NOTHING IS CLOSE TO GETS NO GUESS: a suggestion that is always present is a
	// suggestion nobody reads.
	far := termText(t, s, map[string]any{"cmd": "help zzzzqqq"})
	if strings.Contains(far, "did you mean") {
		t.Errorf("an unmatchable word got a guess:\n%s", far)
	}
}
