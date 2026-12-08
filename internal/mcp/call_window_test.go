package mcp

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// A peer that answers ONLY WHEN ASKED, and not before: the reply is the test's own clock.
const slowPeerStub = `
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([^,}]*\).*/\1/p')
  case "$line" in
    *initialize*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"slow","version":"1"}}}\n' "$id" ;;
    *tools/call*)
      sleep 3
      printf '{"jsonrpc":"2.0","id":%s,"result":{"ok":true}}\n' "$id" ;;
  esac
done
`

// TestACallToAStdioExtensionWaitsThePeerWindow pins the second clock.
//
// `call` had two defaults depending on how the peer had been STARTED: an HTTP peer waited
// peerCallWindow (15s), and a stdio extension waited recvWindow (2s) — the read default,
// which answers a different question. The comment next door already says why that is a
// bug: "two waits in one file answering to different clocks was the bug", and the fix had
// been applied to only one of the two doors.
//
// THE PEER HERE TAKES THREE SECONDS, which is over the old two and under the new fifteen:
// a wait that is right for a request silently failed for every peer slower than a read.
func TestACallToAStdioExtensionWaitsThePeerWindow(t *testing.T) {
	s := newExtensionTestServer(t)
	script := writeScript(t, slowPeerStub)
	callExtension(t, s, map[string]any{
		"action": "create", "name": "slow", "target": "internal",
		"command": "sh", "args": []any{script}, "enabled": true,
	})
	info := useExtension(t, s, "slow")
	addr := stdioCallAddress(t, s, info)

	got := termText(t, s, map[string]any{
		"cmd":  "call " + addr + ` $1`,
		"args": []any{`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"job"}}`},
	})
	if strings.Contains(got, "504") || strings.Contains(got, "peer_timeout") {
		t.Fatalf("a three-second peer was not waited for: the call timed out, which is what "+
			"the two-second read default does:\n%s", got)
	}
	if !strings.Contains(got, `"ok":true`) {
		t.Fatalf("the call did not answer:\n%s", got)
	}
}

// TestACallThatRunsOutOfWindowIsNotASuccess pins the other half: the answer to "no reply
// arrived" is the one the peer door already gives, not the read path's empty 200.
//
// A CALLER CANNOT TELL `TERM/1 200 OK` WITH AN EMPTY BODY from a peer that answered with
// nothing, and that is the shape a timeout used to take on this door.
func TestACallThatRunsOutOfWindowIsNotASuccess(t *testing.T) {
	s := newExtensionTestServer(t)
	script := writeScript(t, speakingPeerStub) // answers tools/call, but never this method
	callExtension(t, s, map[string]any{
		"action": "create", "name": "quiet", "target": "internal",
		"command": "sh", "args": []any{script}, "enabled": true,
	})
	info := useExtension(t, s, "quiet")
	addr := stdioCallAddress(t, s, info)

	started := time.Now()
	got := termText(t, s, map[string]any{
		// A method the stub does not answer, so the window is the only thing that ends it.
		"cmd":     "call " + addr + ` $1`,
		"args":    []any{`{"jsonrpc":"2.0","id":8,"method":"tools/list"}`},
		"timeout": 3,
	})
	if elapsed := time.Since(started); elapsed < 2*time.Second {
		t.Fatalf("the call answered in %s without asking the caller's window", elapsed)
	}
	if strings.HasPrefix(got, "TERM/1 200") && strings.TrimSpace(strings.SplitN(got, "\n", 2)[0]) == "TERM/1 200 OK" {
		t.Fatalf("a call that ran out of window answered 200 with an empty body, which is "+
			"indistinguishable from a peer that answered with nothing:\n%q", got)
	}
	if !strings.Contains(got, "504") && !strings.Contains(got, "peer_timeout") {
		t.Fatalf("the timeout did not name itself:\n%s", got)
	}
}

// stdioCallAddress derives the address a raw-frame `call` takes, the way the fixture's
// own test does: the channel's index against the session handle.
func stdioCallAddress(t *testing.T, s *Server, info map[string]any) string {
	t.Helper()
	handle, _ := info["session_id"].(string)
	shell, _ := info["shell_id"].(string)
	addr := handle + ":1"
	if h, ok := info["index"].(float64); ok {
		addr = handle + ":" + fmt.Sprint(int(h))
	}
	if shell != "" {
		if a := s.addressOf(handle, shell); a != "" {
			addr = a
		}
	}
	return addr
}
