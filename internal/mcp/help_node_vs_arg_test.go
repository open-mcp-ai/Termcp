package mcp

import (
	"strings"
	"testing"
)

// TestAToolArgumentIsNotAnsweredAsANode pins the word a caller is most likely to ask
// about — `cmd` — and the rest of the tool's arguments with it.
//
// The verb list on a node's page is DERIVED from the usage lines, and `open <session>
// --argv <cmd>` puts `cmd` in one. So `help cmd` answered "cmd is a node, not a verb.
// These act on it: open …" while `help shell` said, correctly, that it is an argument of
// the tool. A caller holding `cmd` from its own tool schema was told it had reached a
// part of the tree that does not exist, and the page for the DSL itself was unreachable.
func TestAToolArgumentIsNotAnsweredAsANode(t *testing.T) {
	for _, name := range []string{"cmd", "shell", "args", "vars", "timeout", "secrets"} {
		body := helpBody(t, name)
		if strings.Contains(body, "is a node, not a verb") {
			t.Errorf("help %s answered as a node:\n%s", name, firstLines(body, 3))
		}
		if !strings.Contains(body, "argument of the `term` tool") {
			t.Errorf("help %s did not say it is a tool argument:\n%s", name, firstLines(body, 3))
		}
	}
}

// TestANodeStillAnswersAsANode is the other half: the words the tree is made of keep
// their page, and it still lists verbs derived from the usage lines.
func TestANodeStillAnswersAsANode(t *testing.T) {
	for _, name := range []string{"host", "session", "channel", "file", "forward", "peer", "task", "ext", "alias"} {
		body := helpBody(t, name)
		if !strings.Contains(body, "is a node") && !strings.Contains(body, "moving bytes") {
			t.Errorf("help %s lost its node page:\n%s", name, firstLines(body, 3))
		}
	}
	if body := helpBody(t, "peer"); !strings.Contains(body, "mcp") || !strings.Contains(body, "cdp") {
		t.Errorf("help peer does not say what a peer can be:\n%s", body)
	}
}

// TestNoPageAdvertisesAnArgumentThatDoesNotExist: `sh` was named as an argument in two
// places (the server instructions and the first-run page) and does not exist. An argument
// list is the one thing a caller reads as a schema.
func TestNoPageAdvertisesAnArgumentThatDoesNotExist(t *testing.T) {
	if _, ok := termArgDeclFor("sh"); ok {
		t.Fatal("sh exists again; drop this test and the wording")
	}
	for _, page := range []string{instructionsBodyForTest(), firstRunPageForTest(t)} {
		if strings.Contains(page, "sh = a shell") {
			t.Errorf("a page names an argument that does not exist:\n%s", firstLines(page, 4))
		}
	}
}

func helpBody(t *testing.T, word string) string {
	t.Helper()
	return termText(t, newTestServer(t), map[string]any{"cmd": "help " + word})
}

func firstLines(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

func instructionsBodyForTest() string { return mcpServerInstructions }

func firstRunPageForTest(t *testing.T) string {
	t.Helper()
	return termText(t, newTestServer(t), map[string]any{})
}
