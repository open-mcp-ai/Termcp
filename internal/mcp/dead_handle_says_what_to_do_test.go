package mcp

// A DEAD HANDLE MUST SAY WHAT TO DO, NOT ONLY WHAT IS MISSING.
//
// `<kind>:<n>` is the number of ONE live connection, minted when it is opened. A caller
// that writes it down as an address keeps it after the connection behind it is gone, and
// the refusal it gets said "this session has no mcp:2. Live connections: mcp:1." — true,
// and not the next move. What a model does with "no such number" is try another tool name,
// then another, against a handle that can never come back; the report was three turns
// spent that way.
//
// So the refusal carries the recovery in the Hint header: numbers belong to live
// connections, re-open the extension, copy the new address. The header, not the body,
// because a long refusal is exactly the reply a window truncates.

import (
	"strings"
	"testing"
)

func TestADeadPeerAddressSaysHowToGetALiveOne(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	sess := h[:strings.Index(h, ":")]

	got := termText(t, s, map[string]any{"cmd": "get " + sess + " mcp:9 tools"})

	if !strings.Contains(got, "404") {
		t.Fatalf("a number that names nothing must still be a 404:\n%s", got)
	}
	if !strings.Contains(got, "Hint:") {
		t.Errorf("no Hint header, so the caller is told what is missing and not what to do:\n%s", got)
	}
	for _, want := range []string{"live connection", "close ext <name>", "open ext <name>"} {
		if !strings.Contains(got, want) {
			t.Errorf("the hint does not say %q:\n%s", want, got)
		}
	}
}

// TestAPeerKindWithNoConnectionNamesTheWayIn: the same rule where there is nothing to
// re-open — `ls ext` first, `open ext <name>` to start one.
func TestAPeerKindWithNoConnectionNamesTheWayIn(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	sess := h[:strings.Index(h, ":")]

	got := termText(t, s, map[string]any{"cmd": "get " + sess + " mcp tools"})
	if !strings.Contains(got, "Hint:") || !strings.Contains(got, "open ext <name>") {
		t.Errorf("a session with no peer of that kind does not name the way in:\n%s", got)
	}
}
