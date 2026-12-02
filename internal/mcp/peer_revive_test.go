package mcp

// AN ADDRESS THE CALLER HOLDS KEEPS WORKING.
//
// `<kind>:<n>` is the number of one live connection, and a caller keeps the number after
// that connection is gone — an extension reaped, a process exited, a session rebuilt. The
// refusal explains the situation, but the turn is already spent: re-open, read a NEW
// number, retype the call. So the number is treated as a handle: what it pointed at is
// remembered past the close, and the next use brings it back UNDER THE SAME NUMBER.

import (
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
	if !strings.Contains(got, "404") {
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
	if !strings.Contains(got, "404") {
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
