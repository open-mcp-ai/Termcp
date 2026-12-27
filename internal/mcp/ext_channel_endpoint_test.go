package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// mockToolServer is a one-tool MCP endpoint: enough of the protocol for a peer
// mount and one tool call, and nothing else.
func mockToolServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		_ = json.NewDecoder(r.Body).Decode(&env)
		var res any
		switch env["method"] {
		case "initialize":
			res = map[string]any{"protocolVersion": "2024-11-05",
				"serverInfo":   map[string]any{"name": "mock", "version": "1"},
				"capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			res = map[string]any{"tools": []any{map[string]any{"name": "ping", "description": "pings",
				"inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			res = map[string]any{"content": []any{map[string]any{"type": "text", "text": "pong-from-channel"}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": env["id"], "result": res})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestAnEndpointWrittenAsAChannelIsMountedAsAPeer is bug 2 of the rc.1 report, pinned.
//
// THE SAME ENDPOINT, WRITTEN AS A [[channel]] ENTRY. Every "is this an endpoint" test
// read only the TOP-LEVEL `url`, which a channel list leaves empty by construction, so
// the template fell into the `command` branch: the peer was never mounted and
// `call ext:<name> <tool>` typed a JSON-RPC frame at a pipe channel and answered
// `the frame is not JSON`. The question is now asked of the default channel, which is
// the same one channel a top-level url derives.
func TestAnEndpointWrittenAsAChannelIsMountedAsAPeer(t *testing.T) {
	srv := mockToolServer(t)
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "chanapi", `target = "internal"`,
		`[[channel]]`, `name = "api"`, `kind = "http"`, `url = "`+srv.URL+`"`, `default = true`)

	got := termText(t, s, map[string]any{"cmd": "call ext:chanapi ping", "timeout": 25})
	if strings.Contains(got, "not JSON") {
		t.Fatalf("a channel-written endpoint was sent a raw frame instead of being mounted:\n%s", got)
	}
	if strings.Contains(got, "needs a running session") {
		t.Fatalf("the channel-written endpoint never came up:\n%s", got)
	}
	if !strings.Contains(got, "pong-from-channel") {
		t.Fatalf("the tool call did not reach the endpoint:\n%s", got)
	}

	// `open ext` hands over the peer handle, not a shell channel: the shape of the
	// answer is the same one a top-level `url` template gives.
	open := termText(t, s, map[string]any{"cmd": "open ext chanapi", "timeout": 25})
	if !strings.Contains(open, "mcp:") {
		t.Errorf("`open ext` did not hand back a peer handle for a channel-written endpoint:\n%s", open)
	}
}
