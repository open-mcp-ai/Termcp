package mcp

import (
	"strings"
	"testing"
)

// An extension is a process, and a process holds the script it started with:
// updating that script on the target changes nothing until the session is torn down.
//
// The reconciler could already do that — the MCP tool and the admin API both reach
// it — but the DSL could not, and the DSL is the only entrance an agent gets. So an
// agent that had just updated an extension had no way to say "rebuild it", which is
// the one thing it needed to say.
func TestTermExtApplyRebuildsTheSession(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "wire", `target = "internal"`, `mode = "pipe"`, `command = "node"`, `args = ["/srv/mcp.js"]`)

	// A configuration edit answers with the stored template. It is the DOCUMENT that
	// changed: an extension has no field flags, so "edit one field" is "send the file".
	if updated := termText(t, s, map[string]any{
		"cmd":  `edit ext wire --template $F`,
		"vars": map[string]any{"F": extDoc(`target = "internal"`, `mode = "pipe"`, `command = "node"`, `args = ["/srv/mcp.js"]`, `description = "hello"`)},
	}); !strings.Contains(updated, "hello") {
		t.Fatalf("edit ext should answer with the template, got %q", updated)
	}

	// --apply answers with the reconciler's acknowledgement instead: it stored
	// nothing, it rebuilt the session. If it were an update in disguise the body
	// would carry the template again.
	restarted := termText(t, s, map[string]any{"cmd": `edit ext wire --apply`})
	if !strings.Contains(restarted, "success") {
		t.Errorf("edit ext --apply should reach the retry action, got %q", restarted)
	}
}

// A rebuild and a configuration change are two operations. This refuses the
// combination by name, because the alternative — doing one and reporting success —
// leaves the caller believing it did both.
func TestTermExtApplyRefusesACombination(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "wire", `target = "internal"`, `mode = "pipe"`, `command = "node"`, `args = ["/srv/mcp.js"]`)

	body := termText(t, s, map[string]any{"cmd": `edit ext wire --apply --description hello`})
	for _, want := range []string{"--apply", "--description"} {
		if !strings.Contains(body, want) {
			t.Errorf("the refusal must name %s, got %q", want, body)
		}
	}
}

// The flag is in the table the parser and the help page both read, so `help edit`
// lists it without a second list to keep in step.
func TestHelpEditListsRestart(t *testing.T) {
	s := newTestServer(t)
	if got := termText(t, s, map[string]any{"cmd": "help edit"}); !strings.Contains(got, "--apply") {
		t.Errorf("help edit does not mention --apply: %q", got)
	}
}

// `help ext` listed five verbs, none of which could rebuild an extension, so an
// agent that had just updated one had nothing to ask. The verbs stay derived; the
// capability they cannot express is the one line this adds.
func TestHelpExtSaysAnExtensionCanBeRebuilt(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{"cmd": "help ext"})

	// "torn down" WAS THE WORD for what --apply does to the session. The page now says
	// what the CALLER gets — the new code running — because "torn down" described the
	// mechanism to a reader who wanted the outcome. The three things that must survive are
	// the grammar hint, the flag, and the reason the flag exists.
	for _, want := range []string{"is a node, not a verb", "edit ext <name> --apply", "git pull"} {
		if !strings.Contains(got, want) {
			t.Errorf("help ext is missing %q:\n%s", want, got)
		}
	}
	// The derived half must still be there: the note is an addition, not a
	// replacement for the lines that come from the table.
	if !strings.Contains(got, "edit host|ext|alias <name>") {
		t.Errorf("help ext lost its derived verb lines:\n%s", got)
	}
}
