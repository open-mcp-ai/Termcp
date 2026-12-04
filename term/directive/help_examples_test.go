package directive

import (
	"regexp"
	"strings"
	"testing"
)

// TestEveryCopyableExampleParses pins the finding that a fresh reader kept tripping on: a
// help page teaching a call the parser refuses.
//
// THE FAILURE MODE IS SPECIFIC. `help create` printed
// `create ext myserver --command npx --args …` and `help edit` printed
// `edit ext myserver --restart`, both after those flags were deleted — so an agent that
// copied the page's own example got `unknown flag`, and the refusal's hint listed host
// flags, which reads as "extensions cannot be created this way". A page is not a
// description of the grammar; for a reader with nothing else, it IS the grammar.
//
// THIS IS A TEST AND NOT A GENERATOR on purpose (docs/agents/interface-alignment.md):
// generated prose is unreadable, and what has to ring is only "this line would be
// refused". Prose lines, usage templates with `<placeholders>` and alternatives with `|`
// are skipped — they are not copyable, so refusing them says nothing about the page.
//
// The pin is one-directional: an example must PARSE. It need not be runnable here (a
// missing host is a runtime fact), so only the grammar's own refusals count.
func TestEveryCopyableExampleParses(t *testing.T) {
	verbs := map[string]bool{}
	for _, op := range Ops() {
		verbs[op.Name] = true
	}
	// A line is an example when its first word is a verb and the rest is spelled out.
	// Everything after three spaces is the page's own annotation, not part of the call.
	annotation := regexp.MustCompile(`\s{3,}`)
	// The grammar's refusals, as opposed to a handler's (a missing file, a dead host).
	grammarRefusal := regexp.MustCompile(`unknown (flag|directive|action|subcommand)|is not a directive|no such flag`)

	var checked, failed int
	for _, op := range Ops() {
		for _, raw := range strings.Split(op.Detail, "\n") {
			line := strings.TrimSpace(raw)
			call := strings.TrimSpace(annotation.Split(line, 2)[0])
			first, _, _ := strings.Cut(call, " ")
			if !verbs[first] || call == line && first == call {
				continue // prose, or a bare verb with no example after it
			}
			// NOT COPYABLE, so not an example: a template with a placeholder, an
			// alternative, or two statements joined by a semicolon.
			if strings.ContainsAny(call, "<>") || strings.Contains(call, "|") ||
				strings.Contains(call, "…") || strings.Contains(call, ";") {
				continue
			}
			checked++
			if _, err := Parse(call); err != nil {
				msg := err.Error()
				if grammarRefusal.MatchString(msg) {
					failed++
					t.Errorf("help %s teaches a call the parser refuses:\n  %s\n  -> %s", op.Name, call, msg)
				}
			}
		}
	}
	if checked < 50 {
		// A guard on the guard: if the extraction stops finding examples, this test
		// passes for the wrong reason and the drift it exists to catch goes unnoticed.
		t.Fatalf("only %d example calls were extracted from the help pages, which is too few "+
			"to be the real surface — the extraction has drifted, not the pages", checked)
	}
	t.Logf("checked %d copyable examples, %d refused", checked, failed)
}
