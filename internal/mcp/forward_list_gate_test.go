package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/forward"
)

// THE GRANT A TEMPLATE HAS MUST BE THE ONE THE DOOR ASKS FOR (issue #408).
//
// A template that declares a tunnel derives forward.list and forward.close. Both used
// to be judged by the forward tool's own row, forward.open: the listing was refused for
// not holding the permission to open a port, and so was the close that is the only way
// out of a tunnel nobody can reach through.
func TestATunnelGrantSpendsItsListAndCloseButNotItsOpen(t *testing.T) {
	s := newTestServer(t)
	s.forwardMgr = forward.NewForwardManager()
	sid := guardTestSession(t, s, []string{"forward.list", "forward.close"}, nil)
	fw, err := s.forwardMgr.CreateDynamic(sid, "restricted", "", 0, nil, true)
	if err != nil {
		t.Fatalf("CreateDynamic: %v", err)
	}

	guard := toolGuard{server: s}
	listArgs := map[string]any{"action": "list", "session_id": sid}
	if bad := guard.check(context.Background(), "forward", lookupGate("forward", listArgs), makeRequest(listArgs)); bad != nil {
		_, msg := decodeToolError(t, bad)
		t.Errorf("a template holding forward.list was refused its own listing: %s", msg)
	}
	closeArgs := map[string]any{"action": "close", "forward_id": fw.ForwardID}
	if bad := guard.check(context.Background(), "forward", lookupGate("forward", closeArgs), makeRequest(closeArgs)); bad != nil {
		_, msg := decodeToolError(t, bad)
		t.Errorf("a template holding forward.close was refused the close: %s", msg)
	}
	// OPENING STAYS REFUSED: derived, never granted.
	openArgs := map[string]any{"action": "local", "session_id": sid, "remote_host": "localhost", "remote_port": float64(22)}
	if bad := guard.check(context.Background(), "forward", lookupGate("forward", openArgs), makeRequest(openArgs)); bad == nil {
		t.Error("a template holding only list and close was allowed to open a port")
	}
}

// AND THE DSL AGREES WITH THE GUARD, because the answer has to be the same at both
// doors: `ls <session> forward` is what a caller types, and it was the listing that
// was refused for holding only forward.list.
func TestLsForwardWorksOnATemplateThatGrantedItsList(t *testing.T) {
	s := newTestServer(t)
	s.forwardMgr = forward.NewForwardManager()
	sid := guardTestSession(t, s, []string{"forward.list"}, nil)
	if _, err := s.forwardMgr.CreateDynamic(sid, "restricted", "", 0, nil, true); err != nil {
		t.Fatalf("CreateDynamic: %v", err)
	}
	got := termText(t, s, map[string]any{"cmd": "ls " + sid + " forward"})
	if !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("a template holding forward.list was refused its own listing:\n%s", got)
	}
	if !strings.Contains(got, "forward_id") {
		t.Errorf("the listing answered without naming the forwards:\n%s", got)
	}
}
