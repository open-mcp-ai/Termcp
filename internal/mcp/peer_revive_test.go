package mcp

// AN ADDRESS THE CALLER HOLDS KEEPS WORKING.
//
// `<kind>:<n>` is the number of one live connection, and a caller keeps the number after
// that connection is gone — an extension reaped, a process exited, a session rebuilt. The
// refusal explains the situation, but the turn is already spent: re-open, read a NEW
// number, retype the call. So the number is treated as a handle: what it pointed at is
// remembered past the close, and the next use brings it back UNDER THE SAME NUMBER.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// dieTheConnection simulates the case this exists for: the peer stopped being what the
// address pointed at, WITHOUT the caller having said `close`. An extension that was
// reaped, a process that exited, a pump that lost its socket — the registry entry goes,
// the memory of what the address meant does not.
func dieTheConnection(addr string) {
	if v, ok := jrpcChannels.LoadAndDelete(addr); ok {
		if h, isHandle := v.(*jrpcHandle); isHandle && h.ch != nil {
			_ = h.ch.Close()
		}
	}
}

// dieTheExtensionProcess is the reap, not the decision: the mounted peer's connection is
// gone while the template still exists and the caller said nothing. `close ext` would be
// the other case, and it must forget the address instead of reviving it.
func dieTheExtensionProcess(s *Server, sessionID, name string) {
	if v, ok := extPeers.LoadAndDelete(extPeerKey(sessionID, name)); ok {
		if entry, isEntry := v.(*extPeerEntry); isEntry && entry.handle != nil {
			s.closeExtPeer(entry.handle)
		}
	}
}

func TestAnAddressWhoseConnectionDiedComesBackWithTheSameNumber(t *testing.T) {
	srv := toolListPeer(t)
	s := newTestServer(t)
	internalSession(t, s)

	out := termText(t, s, map[string]any{"cmd": "open internal mcp ws" + strings.TrimPrefix(srv.URL, "http")})
	addr := handleFrom(t, out)
	if !strings.Contains(addr, "mcp:") {
		t.Fatalf("open did not answer an mcp address: %q", addr)
	}

	dieTheConnection(addr)

	got := termText(t, s, map[string]any{"cmd": "get " + addr + " tools"})
	// THE STATUS, NOT A SUBSTRING OF THE BODY. `404` also appears inside a port number in
	// the Revived line (ws://127.0.0.1:1404), so a body search reported "the address was
	// not brought back" for a reply that brought it back perfectly — the test failed on
	// which port the fixture happened to get. `names nothing` stays as a body check
	// because it is a phrase this refusal owns.
	if strings.HasPrefix(got, "TERM/1 404") || strings.Contains(got, "names nothing") {
		t.Fatalf("the remembered address was not brought back:\n%s", got)
	}
	if !strings.Contains(got, "read_file") {
		t.Errorf("the revived peer did not answer the call it was asked:\n%s", got)
	}
	// SAME NUMBER, not a new one: a fresh number would leave the caller exactly where it
	// started, which is the whole cost this removes.
	if !strings.Contains(got, addr) {
		t.Errorf("the answer should name the address the caller used (%s):\n%s", addr, got)
	}
	// AND IT SAYS IT HAPPENED. A process that was not running started answering; silence
	// reads as "nothing happened", and a caller that is not told trusts state a new
	// process does not have.
	if !strings.Contains(got, "Revived:") || !strings.Contains(got, "same number") {
		t.Errorf("a brought-back peer must say so in the reply that caused it:\n%s", got)
	}
}

// TestCloseForgetsTheAddress is the other half, and it is not an accident: `close` is the
// caller saying "not now", and an address that came back afterwards would make the verb
// ambiguous.
func TestCloseForgetsTheAddress(t *testing.T) {
	srv := toolListPeer(t)
	s := newTestServer(t)
	internalSession(t, s)

	out := termText(t, s, map[string]any{"cmd": "open internal mcp ws" + strings.TrimPrefix(srv.URL, "http")})
	addr := handleFrom(t, out)
	termText(t, s, map[string]any{"cmd": "close " + addr})

	got := termText(t, s, map[string]any{"cmd": "get " + addr + " tools"})
	if !statusLineIs(got, "404") {
		t.Fatalf("a closed address must stay closed:\n%s", got)
	}
	if !strings.Contains(got, "Hint:") {
		t.Errorf("and the refusal still says what to do:\n%s", got)
	}
}

// TestAnAddressWithNothingRememberedStillRefuses: a server that never saw the peer (a
// restart, another instance, a number typed by hand) must not invent one.
func TestAnAddressWithNothingRememberedStillRefuses(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	sess := h[:strings.Index(h, ":")]

	got := termText(t, s, map[string]any{"cmd": "get " + sess + " mcp:7 tools"})
	if !statusLineIs(got, "404") {
		t.Fatalf("an unknown number must be a 404:\n%s", got)
	}
	if !strings.Contains(got, "Hint:") {
		t.Errorf("the refusal still has to say what to do:\n%s", got)
	}
}

// TestARevivedAddressSurvivesAnotherDeath: the memory is not consumed by one revival.
func TestARevivedAddressSurvivesAnotherDeath(t *testing.T) {
	srv := toolListPeer(t)
	s := newTestServer(t)
	internalSession(t, s)

	out := termText(t, s, map[string]any{"cmd": "open internal mcp ws" + strings.TrimPrefix(srv.URL, "http")})
	addr := handleFrom(t, out)

	for i := 0; i < 2; i++ {
		dieTheConnection(addr)
		if got := termText(t, s, map[string]any{"cmd": "get " + addr + " tools"}); !strings.Contains(got, "read_file") {
			t.Fatalf("revival %d failed:\n%s", i+1, got)
		}
	}
}

// toolEndpointFixture is a minimal streamable-HTTP MCP server, which is the only shape
// `mountExtPeer` accepts: an extension's peer comes from `url`, so a `command` template
// has a channel handle rather than an `mcp:N` address.
func toolEndpointFixture(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		_ = json.NewDecoder(r.Body).Decode(&env)
		var res any
		switch env["method"] {
		case "initialize":
			res = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]any{"name": "n", "version": "1"},
				"capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			res = map[string]any{"tools": []any{map[string]any{"name": "read_file", "description": "reads",
				"inputSchema": map[string]any{"type": "object"}}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": env["id"], "result": res})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestAnExtensionAddressSurvivesItsProcess is #362's extension half.
//
// `<kind>:<n>` outlives the connection behind it, and for an extension the thing that
// dies is a process: an idle reap, a crash, a `close ext`. The remembered address has
// to start it again under the SAME number, and it has to say that the new process has
// nothing the old one held.
func TestAnExtensionAddressSurvivesItsProcess(t *testing.T) {
	endpoint := toolEndpointFixture(t)
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "notes", `target = "internal"`, `url = "`+endpoint.URL+`"`)

	opened := termText(t, s, map[string]any{"cmd": "open ext notes", "timeout": 20})
	addr, ok := headerValue(t, opened, "Handle")
	if !ok || !strings.Contains(addr, "mcp:") {
		t.Fatalf("open ext did not hand back a peer handle:\n\n%s", opened)
	}

	// THE PROCESS GOES AWAY without the address being closed by the caller: this is the
	// reap, not a decision.
	sessionID, _, _ := strings.Cut(addr, " ")
	dieTheExtensionProcess(s, sessionID, "notes")

	got := termText(t, s, map[string]any{"cmd": "get " + addr + " tools"})
	if statusLineIs(got, "404") {
		t.Fatalf("the remembered extension address was not brought back:\n\n%s", got)
	}
	if !strings.Contains(got, "read_file") {
		t.Errorf("the revived peer did not answer the call it was asked:\n\n%s", got)
	}
	if !strings.Contains(got, addr) {
		t.Errorf("the answer should name the address the caller used (%s):\n\n%s", addr, got)
	}
	// THE COST HAS TO BE NAMED. A template is a process, and a process that was not
	// running has none of what the last one held: a caller that is not told walks into an
	// empty session and reads it as the extension having lost its data.
	if !strings.Contains(got, "Revived:") || !strings.Contains(got, "NEW process") {
		t.Errorf("a restarted extension must say the process is new:\n\n%s", got)
	}
}

// TestADeletedTemplateCannotBeBroughtBack is the refusal that must not invent a peer.
//
// The address still names what it named, so the answer is a 404 that says the TEMPLATE is
// the missing thing -- not "no such address", which would send the caller looking for a
// spelling mistake in a number it copied correctly.
func TestADeletedTemplateCannotBeBroughtBack(t *testing.T) {
	endpoint := toolEndpointFixture(t)
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "notes", `target = "internal"`, `url = "`+endpoint.URL+`"`)

	opened := termText(t, s, map[string]any{"cmd": "open ext notes", "timeout": 20})
	addr, ok := headerValue(t, opened, "Handle")
	if !ok || !strings.Contains(addr, "mcp:") {
		t.Fatalf("open ext did not hand back a peer handle:\n\n%s", opened)
	}

	// THE PROCESS DIES FIRST, so the address is still remembered when the template goes:
	// what the caller then asks is "bring it back", and the answer is about the template.
	sessionID, _, _ := strings.Cut(addr, " ")
	dieTheExtensionProcess(s, sessionID, "notes")
	callExtension(t, s, map[string]any{"action": "delete", "name": "notes"})
	got := termText(t, s, map[string]any{"cmd": "get " + addr + " tools"})
	if !statusLineIs(got, "404") {
		t.Fatalf("an address whose template is gone must be a 404:\n\n%s", got)
	}
	if !strings.Contains(got, "template is gone") {
		t.Errorf("the refusal does not say the template is what is missing:\n\n%s", got)
	}
	if !strings.Contains(got, "ls ext") {
		t.Errorf("the refusal does not say where to see what does exist:\n\n%s", got)
	}
}
