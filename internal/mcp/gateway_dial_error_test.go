package mcp

import (
	"strings"
	"testing"
)

// A REFUSED GATEWAY PORT IS REPORTED AS A REFUSED PORT, NOT AS AN SSH FAULT (issue #410).
//
// The dial runs through the session's link, so a gateway URL whose port nothing is
// listening on came back as x/crypto/ssh's channel-open rejection —
// `ssh: rejected: connect failed ("dial tcp …: connection refused")` — which reads like
// termcp's tunnel or ssh broke. A caller followed it into the network when the answer was
// the port in the URL.
func TestAGatewayDialFailureNamesThePortNotSSH(t *testing.T) {
	s := newTestServer(t)
	internalSession(t, s)
	open := termText(t, s, map[string]any{"cmd": "open internal mcp http://127.0.0.1:1", "timeout": 10})
	h, ok := headerValue(t, open, "Handle")
	if !ok {
		t.Fatalf("open failed:\n%s", open)
	}
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	out := termText(t, s, map[string]any{"cmd": "get " + h + " tools", "timeout": 15})
	if strings.Contains(out, "ssh: rejected") {
		t.Errorf("the ssh rejection prefix is still in the reply:\n%s", out)
	}
	// THE ACTIONABLE PART SURVIVES: the URL and the far end's own dial error.
	if !strings.Contains(out, "http://127.0.0.1:1") {
		t.Errorf("the reply no longer names the address:\n%s", out)
	}
	if !strings.Contains(out, "connect") {
		t.Errorf("the refusal dropped the underlying dial error:\n%s", out)
	}
}
