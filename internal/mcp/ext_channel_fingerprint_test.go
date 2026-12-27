package mcp

import (
	"strings"
	"testing"
)

// TestAChannelEditIsSeenByApplyExt is bug 3 of the rc.1 report, pinned.
//
// `apply ext` compares the fingerprint recorded when the extension was brought up
// against the one the template has now — and the fingerprint described only the
// TOP-LEVEL command/url/mode, which a `[[channel]]` list leaves empty. So a live
// template whose whole channel was replaced (a different url, a different command, a
// different target) answered "nothing it can see had changed, so nothing was rebuilt"
// — the one sentence a caller reads as "the change is in place".
func TestAChannelEditIsSeenByApplyExt(t *testing.T) {
	s := newExtensionTestServer(t)
	// A pipe channel on a program this host has, so there is a live instance for the
	// edit to be out of date with — an extension that never came up has nothing to
	// compare against.
	doc := extDoc(`target = "internal"`,
		`[[channel]]`, `name = "worker"`, `kind = "stdio"`, `command = "cat"`)
	if got := termText(t, s, map[string]any{
		"cmd":  `create ext chanedit --template $F`,
		"vars": map[string]any{"F": doc},
	}); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("create answered %q", got)
	}
	if got := termText(t, s, map[string]any{"cmd": "open ext chanedit", "timeout": 20}); !strings.Contains(got, "TERM/1 200") {
		t.Skipf("this host cannot keep a `cat` channel up, so there is nothing to be stale: %s", got)
	}
	if got := termText(t, s, map[string]any{"cmd": "get ext chanedit"}); strings.Contains(got, "pending_change") {
		t.Fatalf("nothing was written yet, and the reply already claims a pending change:\n%s", got)
	}

	// THE CHANNEL'S COMMAND IS REPLACED, through the file the reconciler is never told
	// about — the same door an editor, a `write <session> file` and a git pull use.
	edited := strings.Replace(doc, `command = "cat"`, `command = "cat -n"`, 1)
	if got := termText(t, s, map[string]any{
		"cmd":  `write internal file ext:chanedit/config.toml --data $D`,
		"vars": map[string]any{"D": edited},
	}); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("the file write was refused: %s", got)
	}

	after := termText(t, s, map[string]any{"cmd": "get ext chanedit"})
	if !strings.Contains(after, "pending_change") {
		t.Fatalf("a channel's command changed and the reply does not say so:\n%s", after)
	}
	applied := termText(t, s, map[string]any{"cmd": "apply ext chanedit"})
	if strings.Contains(applied, "nothing it can see had changed") {
		t.Fatalf("apply ext could not see a channel edit:\n%s", applied)
	}
	if !strings.Contains(applied, "something had changed") {
		t.Errorf("apply ext did not say it picked up the change:\n%s", applied)
	}
}
