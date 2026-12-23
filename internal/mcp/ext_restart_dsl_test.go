package mcp

import (
	"strings"
	"testing"
)

// restart ext is the verb a resident extension wedged behind its own output needs
// (issue #406). The contract these assertions pin:
//
//   - the DSL spelling parses and reaches the reconciler
//   - the channel the caller was handed is gone, and a DIFFERENT one is in the reply
//   - close ext, which is a caller handing back its own instance, names this verb
//     instead of saying the extension has no instance — the sentence that made a
//     resident extension look like a contradiction
func TestRestartExtGivesTheCallerAnotherChannel(t *testing.T) {
	s := newExtensionTestServer(t)
	doc := extDoc(`target = "internal"`, `mode = "pty"`, `command = "cat"`, `resident = true`,
		`allow = ["shell.input", "shell.output", "session.info"]`)
	if got := termText(t, s, map[string]any{
		"cmd":  `create ext wedged --template $F`,
		"vars": map[string]any{"F": doc},
	}); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("create answered %q", got)
	}
	if got := termText(t, s, map[string]any{"cmd": "open ext wedged", "timeout": 20}); !strings.Contains(got, "TERM/1 200") {
		t.Skipf("this host cannot keep the template up, so there is no channel to restart: %s", got)
	}
	before, ok := s.extensions.Status("wedged")
	if !ok || before.ShellID == "" {
		t.Fatalf("a resident extension came up without a channel: %+v", before)
	}

	restarted := termText(t, s, map[string]any{"cmd": "restart ext wedged", "timeout": 30})
	if !strings.Contains(restarted, "TERM/1 200") {
		t.Fatalf("restart ext was refused:\n%s", restarted)
	}
	after, ok := s.extensions.Status("wedged")
	if !ok || after.ShellID == "" {
		t.Fatalf("restart left nothing running: %+v", after)
	}
	if after.ShellID == before.ShellID {
		t.Errorf("restart handed back the same channel %q: retry is the verb that does that, "+
			"and it is what left the wedged process wedged", after.ShellID)
	}

	// AND close ext SAYS SO INSTEAD OF "no instance to release": the handle belonged to
	// the reconciler, not to the caller, so the verb that drops it is this one.
	closed := termText(t, s, map[string]any{"cmd": "close ext wedged"})
	if !strings.Contains(closed, "TERM/1 409") {
		t.Fatalf("close ext of a resident extension answered %q", closed)
	}
	if !strings.Contains(closed, "restart ext wedged") {
		t.Errorf("close ext refused without naming the verb that does work:\n%s", closed)
	}
}
