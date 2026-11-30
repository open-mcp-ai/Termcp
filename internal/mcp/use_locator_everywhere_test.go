package mcp

import (
	"strings"
	"testing"
)

// TestConnectAcceptsTheLocatorItTaught: `run use:<host>` teaches the locator, so a caller
// types it at `connect` too. It answered 500 "invalid ssh config name" because the raw
// string went to the profile store, which refuses a colon in a name.
func TestConnectAcceptsTheLocatorItTaught(t *testing.T) {
	for _, verb := range []string{"connect use:internal", "connect connect:internal"} {
		out := termText(t, newTestServer(t), map[string]any{"cmd": verb, "timeout": 5})
		if strings.Contains(out, "invalid ssh config name") || strings.Contains(out, "operation_failed") {
			t.Errorf("%q is refused for the spelling the interface teaches:\n%s", verb, out)
		}
	}
}

// TestABadProfileNameIsTheCallersArgument: 500 operation_failed reads as an outage and
// invites a retry that cannot succeed.
func TestABadProfileNameIsTheCallersArgument(t *testing.T) {
	out := termText(t, newTestServer(t), map[string]any{"cmd": "connect use:no such host", "timeout": 5})
	if strings.Contains(out, "operation_failed") {
		t.Fatalf("a mistyped profile name answered a server fault:\n%s", out)
	}
}

// TestAUseHostAddressesTheSessionOnThatHost: `read use:prod file /x` resolves the host,
// so `open use:prod cdp …` must mean the session on prod — and when there is none, the
// refusal has to name `connect`, not a session called "use:prod".
func TestAUseHostAddressesTheSessionOnThatHost(t *testing.T) {
	out := termText(t, newTestServer(t), map[string]any{"cmd": "open use:internal cdp http://127.0.0.1:1", "timeout": 5})
	if strings.Contains(out, `session "use:internal"`) {
		t.Fatalf("the refusal invents a session named after the locator:\n%s", out)
	}
	if !strings.Contains(out, "connect") {
		t.Errorf("the refusal does not say what starts the session:\n%s", out)
	}
}
