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

// TestTheListRowForAChannelEndpointNamesThePeer is the same rule as the stdio row's:
// the row must invite the call that address actually takes.
//
// A [[channel]] kind = "http" extension HAS a shell — termcp's relay runs on it — so
// the row took the shell address first and printed `<session>:1` with the raw-frame
// hint "a pipe: handshake first". That call answers "the frame is not JSON": the
// address is the relay's pipe, not the MCP peer mounted the moment the channel came up.
// The peer address is the one a caller can copy.
func TestTheListRowForAChannelEndpointNamesThePeer(t *testing.T) {
	srv := mockToolServer(t)
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "chanrow", `target = "internal"`,
		`[[channel]]`, `name = "api"`, `kind = "http"`, `url = "`+srv.URL+`"`, `default = true`)

	// The call brings the channel up, which is what mounts the peer.
	if got := termText(t, s, map[string]any{"cmd": "call ext:chanrow ping", "timeout": 25}); !strings.Contains(got, "pong-from-channel") {
		t.Fatalf("the tool call did not reach the endpoint:\n%s", got)
	}

	listed := termText(t, s, map[string]any{"cmd": "ls ext --all"})
	var row string
	for _, line := range strings.Split(listed, "\n") {
		if strings.HasPrefix(line, "chanrow\t") {
			row = line
		}
		if strings.HasPrefix(line, "    → ") && row != "" {
			row += "\n" + line
			break
		}
	}
	if row == "" {
		t.Fatalf("no row for the extension in `ls ext`:\n%s", listed)
	}
	if strings.Contains(row, "handshake first") || strings.Contains(row, "$FRAME") {
		t.Errorf("the row invites a raw frame on an MCP peer:\n%s", row)
	}
	if !strings.Contains(row, " mcp:") {
		t.Errorf("the row does not carry the peer address:\n%s", row)
	}
	// THE HINT IS RUN, NOT READ: take the address back out of the row and call it.
	arrow := row[strings.Index(row, "    → "):]
	fields := strings.Fields(arrow)
	if len(fields) < 4 || fields[1] != "get" || fields[2] != "ext:chanrow" || fields[3] != "tools" {
		t.Fatalf("the hint is not a `get ext:<name> tools` line:\n%s", row)
	}
	if got := termText(t, s, map[string]any{"cmd": "get ext:chanrow tools", "timeout": 25}); !strings.Contains(got, "ping") {
		t.Errorf("the advertised tool table failed:\n%s", got)
	}
}
