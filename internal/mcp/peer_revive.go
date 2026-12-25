package mcp

// A DEAD ADDRESS IS BROUGHT BACK ON USE, NOT RE-ISSUED TO THE CALLER.
//
// `<kind>:<n>` is the number of one live connection, and a caller keeps it after the
// connection behind it is gone — an extension that was idle-reaped, a process that exited,
// a session that was rebuilt. The refusal says so (and it now says what to type), but the
// turn is already spent: the caller has to re-open, read a NEW number out of the reply and
// retype its call.
//
// So the number is treated as a HANDLE rather than as a pointer into a live table. What it
// pointed at is remembered when the peer is mounted, the memory outlives the close, and the
// first use after the connection dies re-establishes it under the SAME number. Reuse here
// is not the thing `help open` forbids ("the number is given here and never reused, so an
// address you wrote down keeps meaning what it meant"): reusing it for the same peer is
// exactly that sentence keeping true, where a fresh number would make a written address
// point at nothing.
//
// IT CANNOT ALWAYS WORK, AND THE REFUSALS SAY WHICH CASE THIS IS: a template that was
// deleted, a session that is gone, an endpoint that no longer answers. What it must never
// do is invent one.

import (
	"context"
	"strings"
	"sync"

	"github.com/open-mcp-ai/termcp/internal/jrpc"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// peerSpec is what it takes to bring one address back.
//
// ONE OF url / extName IS SET, and the extension is preferred when both could be: a
// template is the caller's CURRENT intent (it may have been edited since the mount),
// while the URL is a snapshot of what it said at the time.
type peerSpec struct {
	sessionID string
	kind      string
	index     string
	url       string
	headers   map[string]string
	extName   string
}

// peerSpecs is the memory of what each address meant. Keyed by the same
// `<session> <kind>:<n>` string the live table uses, and it deliberately OUTLIVES
// `close`: a close is the caller saying "not now", not "forget the name".
var peerSpecs sync.Map // address string -> *peerSpec

// rememberPeer records what an address pointed at, so a later use can restore it.
func rememberPeer(sessionID, kind, index string, spec *peerSpec) {
	if sessionID == "" || kind == "" || index == "" || spec == nil {
		return
	}
	spec.sessionID, spec.kind, spec.index = sessionID, kind, index
	peerSpecs.Store(peerKey(sessionID, kind, index), spec)
}

// forgetPeersOfSession drops every remembered address of one session: the session is
// gone, so nothing it addressed can be brought back through it.
func forgetPeersOfSession(sessionID string) {
	peerSpecs.Range(func(k, v any) bool {
		if spec, ok := v.(*peerSpec); ok && spec.sessionID == sessionID {
			peerSpecs.Delete(k)
		}
		return true
	})
}

// forgetPeer drops the memory of one address: the caller said "not now" in the only way
// that is unambiguous — `close`. A close that left the address revivable would make
// `close` a lie, and the tests that pin it ("closing an already-closed channel is a 404",
// "no peer answers after close ext") are right to pin it.
func forgetPeer(sessionID, kind, index string) {
	peerSpecs.Delete(peerKey(sessionID, kind, index))
}

// forgetPeersOfExtension drops every address one extension was mounted under, for the
// caller that closed the extension itself.
func forgetPeersOfExtension(name string) {
	peerSpecs.Range(func(k, v any) bool {
		if spec, ok := v.(*peerSpec); ok && spec.extName == name {
			peerSpecs.Delete(k)
		}
		return true
	})
}

// A REVIVE THE CALLER DID NOT ASK FOR IS REPORTED IN THE REPLY THAT CAUSED IT.
//
// The caller wrote `get internal mcp:2 tools` and a process that was not running started
// answering. Silence here reads as "nothing happened", which is its own confusion: a
// revived extension is a NEW process, so anything it held in memory is gone, and a
// caller that is not told will trust state that no longer exists. The line is the
// `Path-Adapted` shape — one sentence appended to the reply, only when it happened.
//
// It travels in the CONTEXT because the revive happens deep inside peerConn while the
// reply is assembled per statement in capabilityHandler.Handle; one place writes, one
// place reads.
type reviveNoteKey struct{}

type reviveNote struct{ lines []string }

func withReviveNote(ctx context.Context) (context.Context, *reviveNote) {
	n := &reviveNote{}
	return context.WithValue(ctx, reviveNoteKey{}, n), n
}

func noteRevived(ctx context.Context, line string) {
	if n, ok := ctx.Value(reviveNoteKey{}).(*reviveNote); ok {
		n.lines = append(n.lines, line)
	}
}

// apply hangs the account on the first slot: a statement has one subject, so a comma
// batch of revived peers would repeat the sentence per row.
func (n *reviveNote) apply(slots []envelope.Slot) []envelope.Slot {
	if n == nil || len(n.lines) == 0 || len(slots) == 0 {
		return slots
	}
	for _, line := range n.lines {
		slots[0].Body = strings.TrimRight(slots[0].Body, "\n") + "\nRevived: " + line
	}
	return slots
}

// revivePeer re-establishes a remembered address under the same number, or explains why
// it cannot. A nil slot with a nil handle means "nothing is remembered" — the caller then
// answers with the ordinary not-found page.
func (s *Server) revivePeer(ctx context.Context, stmt directive.Statement, sessionID, kind, index string) (*jrpcHandle, *envelope.Slot) {
	v, ok := peerSpecs.Load(peerKey(sessionID, kind, index))
	if !ok {
		return nil, nil
	}
	spec := v.(*peerSpec)
	addr := kind + ":" + index
	if spec.extName != "" {
		return s.reviveExtPeer(ctx, stmt, spec, addr)
	}
	if spec.url == "" {
		return nil, nil
	}
	dial, bad := s.dialerForSession(ctx, sessionID)
	if bad != nil {
		if f := failureFromResult(bad); f != nil {
			slot := s.slotFromFailure(ctx, stmt, f)
			return nil, &slot
		}
		return nil, &envelope.Slot{Code: 400, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": CodeSessionNotRunning,
			"Hint": addr + " cannot be brought back: the session it tunnels through is not running",
		}, Body: "session " + sessionID + " is not running, so " + addr + " (" + spec.url + ") cannot be reached again"}
	}
	ch, err := jrpc.OpenWithHeaders(ctx, spec.url, dial, spec.headers)
	if err != nil {
		return nil, &envelope.Slot{Code: 400, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": CodeConnectionFailed,
			"Hint": "the address is remembered but the endpoint did not answer; `ls " + sessionID + " " + kind +
				"` lists what is live now, and re-opening by hand costs one command",
		}, Body: "cannot bring back " + addr + " (" + spec.url + "): " + err.Error()}
	}
	h := &jrpcHandle{ch: ch, kind: kind, sessionID: sessionID, index: index, dial: dial}
	jrpcChannels.Store(peerKey(sessionID, kind, index), h)
	noteRevived(ctx, peerAddress(sessionID, kind, index)+" was not connected; reopened to "+spec.url+
		" under the same number.")
	return h, nil
}

// reviveExtPeer restores an extension's peer from its template, which is the current
// intent and may have been edited since the mount.
func (s *Server) reviveExtPeer(ctx context.Context, stmt directive.Statement, spec *peerSpec, addr string) (*jrpcHandle, *envelope.Slot) {
	ext, err := s.extensions.Store().Load(spec.extName)
	if err != nil || ext == nil {
		// EXTENSION_NOT_FOUND names the collection that is empty: the template this address
		// was mounted from (dogfood round 12, wrong 4 — a bare not_found named nothing).
		return nil, &envelope.Slot{Code: 404, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": CodeExtensionNotFound,
			"Hint": "`ls ext` lists the templates that exist; an address is not a way to keep a deleted one alive",
		}, Body: addr + " was " + spec.extName + "'s endpoint, and that template is gone, so the address cannot be brought back"}
	}
	h, _, slot, ok := s.mountExtPeer(ctx, ext, spec.sessionID, spec.extName)
	if !ok {
		return nil, nil
	}
	if slot.Code >= 400 {
		return nil, &slot
	}
	if h == nil {
		return nil, nil
	}
	// THE OLD NUMBER POINTS AT THE NEW MOUNT. The mount allocated its own number, and
	// that one is in `ls` too; what the caller holds is this alias.
	jrpcChannels.Store(peerKey(spec.sessionID, spec.kind, spec.index), h)
	noteRevived(ctx, peerAddress(spec.sessionID, spec.kind, spec.index)+" was not connected; the "+spec.extName+
		" template was started again as a NEW process and re-mounted under the same number, so anything it "+
		"held in memory is gone.")
	return h, nil
}
