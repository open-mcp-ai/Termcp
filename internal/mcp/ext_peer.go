package mcp

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/open-mcp-ai/termcp/internal/extensions"
	"github.com/open-mcp-ai/termcp/internal/jrpc"
	"github.com/open-mcp-ai/termcp/internal/sshclient"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// extPeers maps an extension instance to the MCP peer mounted for it (issue #271).
//
// WHY THIS EXISTS. An extension that declares `url = ...` is an MCP server, and
// termcp already knows how to be a client of one: `jrpc.Open` gives it the
// handshake, id dispatch, tool discovery and text unpacking, and `call <session>
// mcp:1 <tool> {…}` is the surface an agent should be using. Before this, the
// reconciler instead started `termcp-mcp-bridge` as a CHILD PROCESS on a pipe
// channel and handed the agent that channel — a relay that forwards bytes and
// manages nothing, so every tool call meant the caller hand-writing
// `initialize`, `tools/list` and a `tools/call` envelope, then reading frames off
// a byte stream and matching ids itself. That is the "low efficiency" this file
// removes.
//
// WHY NOT IN extensions. The reconciler owns session and channel lifecycle; it
// cannot own a peer, because `jrpcHandle` lives in this package and extensions
// must not import it. So the mount happens here, on the surface where `open ext`
// is answered, and the reconciler keeps doing what it is good at: dialling the
// session.
//
// THE KEY IS THE SESSION AND THE NAME, because that is what a second `open ext`
// on the same extension resolves to: the peer is per instance, and an instance is
// a (session, extension name) pair.
//
// THE KEY IS NOT THE WHOLE IDENTITY, so the entry also carries the template
// fingerprint it was dialled from (issue #282). `edit ext` rebuilds the session but
// the session id stays the same, so the key does not change; the mounted peer —
// dialled with the OLD headers, and unable to see new ones because `jrpc.Channel`
// snapshots them at dial — would answer every later call forever. The template is
// therefore part of what a mount is, and a mount made from another template is
// replaced on the next ask rather than reused.
//
// THE TABLE IS A sync.Map AND EACH ENTRY IS ITS OWN SINGLE-FLIGHT. One key is one
// independent entry with no invariant spanning keys, which is the shape sync.Map
// is for. The open it guards is a network handshake — a dial, an `initialize`, a
// `tools/list` — and that is exactly what must not sit under a lock: a peer that
// accepts the connection and then stalls in userspace would hold the lock forever
// and queue every other extension behind it. So the creator publishes an entry
// with an unclosed `ready` channel, dials with nothing held, and closes it; a
// concurrent ask for the same key finds that entry and waits on the channel (or
// on its own ctx), then reads the result. That is also what makes a repeated
// `open ext` return the peer already mounted instead of dialling a second one.
var extPeers sync.Map // key string -> *extPeerEntry

// extPeerEntry is one in-flight or completed mount.
//
// handle/err are written by the creator BEFORE close(ready) and are read only
// after <-ready, so the channel close is the happens-before edge and no field
// needs a lock of its own.
type extPeerEntry struct {
	ready  chan struct{}
	handle *jrpcHandle
	err    string
	// fp is the template fingerprint this mount was dialled from (issue #282).
	// Written by the creator before close(ready), like handle and err.
	fp string
	// termcp carries the verified (or refused) `termcp_tool` declaration (#274).
	// It lives with the mount because it is a fact about this peer's tool list,
	// which is only knowable after the handshake.
	termcp termcpToolCheck
	// abandoned is set by a release that arrived while this mount was still in
	// flight. The creator reads it after close(ready) and closes whatever it
	// opened, because nobody else can reach that handle any more.
	abandoned atomic.Bool
}

func extPeerKey(sessionID, name string) string { return sessionID + "\x00" + name }

// mountExtPeer opens an extension's endpoint as a real MCP peer and returns its
// address. It is idempotent: a second ask for the same instance returns the peer
// already mounted, which is what makes `open ext` safe to repeat.
//
// headers carries the template's `--headers`, which is the whole reason this path
// could not exist before `jrpc.OpenWithHeaders`: a credential had nowhere to go.
func (s *Server) mountExtPeer(ctx context.Context, ext *extensions.Extension, sessionID, name string) (*jrpcHandle, string, envelope.Slot, bool) {
	if ext == nil {
		return nil, "", envelope.Slot{}, false
	}
	// THE ENDPOINT IS THE CHANNEL'S, NOT THE TOP-LEVEL URL (#331). A template written
	// as a [[channel]] list has no ext.URL at all, and reading that empty field sent
	// every such extension down the `command` branch — so the peer was never mounted
	// and `call ext:<name>` typed JSON-RPC frames at a pipe channel instead.
	if _, ok := ext.Endpoint(); !ok {
		return nil, "", envelope.Slot{}, false
	}
	if sessionID == "" {
		return nil, "", envelope.Slot{Code: 400, Headers: map[string]string{"Error-Code": CodeSessionNotRunning},
			Body: "extension " + name + " needs a running session to reach its endpoint through"}, true
	}
	key := extPeerKey(sessionID, name)
	// The template as it is NOW. A mount carrying another fingerprint was dialled
	// from a template that no longer exists — different URL, different headers — and
	// reusing it would keep speaking with credentials the file has already replaced.
	fp := ext.Fingerprint()
	for {
		if v, ok := extPeers.Load(key); ok {
			entry := v.(*extPeerEntry)
			select {
			case <-entry.ready:
			case <-ctx.Done():
				return nil, "", envelope.Slot{Code: 504, Headers: map[string]string{"Error-Code": CodeConnectionFailed},
					Body: "still connecting to " + name + "'s endpoint when this call gave up; the mount is in flight and a retry will join it"}, true
			}
			if entry.fp != fp {
				// Settled, so the unmount cannot collide with a mount in flight: it
				// closes the stale handle and frees the key, and the loop dials afresh.
				s.unmountExtPeer(sessionID, name)
				// THE TEMPLATE CHANGED, SO THE OLD ADDRESS DIES WITH THE OLD MOUNT. It
				// carried the old credentials; reviving it — even from the new template —
				// would answer a caller that believes it is still talking to the mount it
				// opened. `open ext` again is the deliberate act.
				forgetPeersOfExtension(name)
				continue
			}
			if entry.err != "" {
				extPeers.CompareAndDelete(key, entry)
				return nil, "", envelope.Slot{Code: 502, Headers: map[string]string{"Error-Code": CodeConnectionFailed},
					Body: entry.err}, true
			}
			if entry.handle != nil {
				h := entry.handle
				// THE REGISTRY IS THE TRUTH ABOUT A MOUNT, NOT THIS TABLE. A dead session
				// (closePeersBySession) and `close <handle>` both delete the registry entry
				// and leave the pointer here, so a cached entry outlived the peer it named:
				// `open ext` kept handing back a handle that no longer existed and
				// `call ext:<name>` failed on its dead socket for good instead of dialling
				// a new one. Unmount and let the loop dial again.
				if _, live := jrpcChannels.Load(peerKey(h.sessionID, h.kind, h.index)); !live {
					s.unmountExtPeer(sessionID, name)
					continue
				}
				return h, peerKey(h.sessionID, h.kind, h.index), envelope.Slot{}, true
			}
			return nil, "", envelope.Slot{}, true
		}

		entry := &extPeerEntry{ready: make(chan struct{}), fp: fp}
		if _, loaded := extPeers.LoadOrStore(key, entry); loaded {
			continue // another caller published first; join its entry
		}
		// THIS CALLER IS THE CREATOR. Nothing is held while the endpoint is dialled:
		// the entry is already visible to joiners, and they wait on its channel.
		h, handle, slot, _ := s.dialExtPeer(ctx, ext, sessionID, name)
		entry.handle = h
		if h == nil {
			entry.err = slot.Body
		} else {
			// THE DECLARATION IS CHECKED ONCE, AT MOUNT. Doing it per call would
			// put a second round trip in front of every command, and a downstream
			// that changed its tool list mid-life is a deployment event the next
			// mount will see.
			entry.termcp = s.checkTermcpTool(ctx, ext, h)
		}
		close(entry.ready)
		if entry.abandoned.Load() {
			// A release ran while this was dialling: it could not wait without
			// capping its own latency on a network handshake, so it marked the
			// entry and left the cleanup here, where the handle is now known.
			if h != nil && h.ch != nil {
				s.closeExtPeer(h)
			}
			return nil, "", envelope.Slot{Code: 409, Headers: map[string]string{"Error-Code": CodeConflict},
				Body: name + " was released while its endpoint was being opened; nothing is mounted"}, true
		}
		if h == nil {
			extPeers.CompareAndDelete(key, entry)
			return nil, "", slot, true
		}
		return h, handle, slot, true
	}
}

// dialExtPeer performs the mount itself: the open, the handle lookup and the
// registry entry. It is called by exactly one caller per key, with no lock held.
func (s *Server) dialExtPeer(ctx context.Context, ext *extensions.Extension, sessionID, name string) (*jrpcHandle, string, envelope.Slot, bool) {
	ch, ok := ext.Endpoint()
	if !ok {
		return nil, "", envelope.Slot{}, false
	}
	// THE REQUEST LEAVES FROM THE CHANNEL'S TARGET (#233). An http channel's session is
	// the loopback one — what runs on it is termcp's own relay — so dialling the URL
	// through that session sent `127.0.0.1:20605` to THIS machine's loopback and
	// answered `connection refused` for an endpoint that was up on the far host all
	// along. The dialer is the egress machine's transport, the same one `--via` uses.
	dial, release, derr := s.extPeerDial(ctx, ch.DialHost(ext.Target))
	if derr != nil {
		return nil, "", envelope.Slot{Code: 502, Headers: map[string]string{
			"Error-Code": CodeConnectionFailed,
		}, Body: name + "'s endpoint leaves from " + ch.DialHost(ext.Target) + ": " + derr.Error()}, true
	}
	// The open itself goes through the same path a hand-written `open <session> mcp
	// <url>` does, so admission, the capability door, the handshake and the tool
	// listing are not re-implemented here — they are the peer layer's, unchanged.
	stmt := directive.Statement{Op: "mcp", Path: "open ext " + name, Target: sessionID}
	slot := s.jrpcOpenOn(ctx, stmt, "mcp", sessionID, ch.URL, ch.Headers, dial, release)
	if slot.Code >= 400 {
		if release != nil {
			release()
		}
		return nil, "", slot, true
	}
	handle := slot.Headers["Handle"]
	if handle == "" {
		if release != nil {
			release()
		}
		return nil, "", slot, true
	}
	var h *jrpcHandle
	if v, ok := jrpcChannels.Load(handle); ok {
		h, _ = v.(*jrpcHandle)
	}
	if h != nil {
		// THE TEMPLATE, NOT THE URL IT SPELLED. An extension's peer is restored from
		// the template, which is the current intent and may have been edited since
		// this mount; the URL recorded by the open path is a snapshot.
		rememberPeer(sessionID, "mcp", h.index, &peerSpec{extName: name})
	}
	return h, handle, slot, true
}

// extPeerDial returns a dialer that leaves from the extension's egress host, and the
// lease release that gives its transport back when the peer is done with it (#233).
//
// A nil dial and nil release mean "the session's own connection": target = internal
// (or no target at all) leaves from this process's network, which is exactly what the
// session dialer does. Anything else is the machine the channel names, reached through
// the same pooled transport `--via` and an ordinary session use — so a host termcp is
// already connected to is not dialled twice.
func (s *Server) extPeerDial(ctx context.Context, host string) (jrpc.DialFunc, func(), error) {
	host = strings.TrimSpace(host)
	if host == "" || sshconfig.IsInternalName(host) {
		return nil, nil, nil
	}
	cli, release, err := s.acquireSSHTransport(ctx, "use:"+host)
	if err != nil {
		return nil, nil, err
	}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, derr := cli.Dial(network, addr)
		if derr != nil {
			return nil, sshclient.UnwrapChannelError(derr)
		}
		return jrpc.NoDeadlineConn(conn), nil
	}
	return dial, release, nil
}

// unmountExtPeer closes the peer mounted for one extension instance and forgets it.
//
// IT NEVER WAITS ON THE MOUNT. A release is a lifecycle operation and the mount it
// might collide with is a network handshake: waiting there would put an unbounded
// external event on the release path, which is how a stuck peer turns "close this
// extension" into a hung request. A mount still in flight is marked abandoned and
// the creator closes what it opened.
func (s *Server) unmountExtPeer(sessionID, name string) {
	key := extPeerKey(sessionID, name)
	v, ok := extPeers.Load(key)
	if !ok {
		return
	}
	entry := v.(*extPeerEntry)
	select {
	case <-entry.ready:
	default:
		entry.abandoned.Store(true)
		extPeers.CompareAndDelete(key, entry)
		return
	}
	if !extPeers.CompareAndDelete(key, entry) {
		return
	}
	if entry.handle != nil {
		s.closeExtPeer(entry.handle)
	}
}

// closeExtPeer drops a mounted peer from the registry and closes its connection.
func (s *Server) closeExtPeer(h *jrpcHandle) {
	if h == nil || h.ch == nil {
		return
	}
	jrpcChannels.Delete(peerKey(h.sessionID, h.kind, h.index))
	h.closeChannel()
}

// extPeerHandleOf reports the peer mounted for an extension instance, if any.
func (s *Server) extPeerHandleOf(sessionID, name string) string {
	v, ok := extPeers.Load(extPeerKey(sessionID, name))
	if !ok {
		return ""
	}
	h := v.(*extPeerEntry).handle
	if h == nil {
		return ""
	}
	return peerKey(h.sessionID, h.kind, h.index)
}

// extTermcpOf reports the verified declaration for a mounted peer, so `open ext`
// and the status listing can say whether this downstream can be routed to.
func (s *Server) extTermcpOf(sessionID, name string) termcpToolCheck {
	v, ok := extPeers.Load(extPeerKey(sessionID, name))
	if !ok {
		return termcpToolCheck{}
	}
	return v.(*extPeerEntry).termcp
}

// extPeerNote renders the paragraph an `open ext` reply carries so an agent knows
// it is talking to a peer and not to a pipe, and what to type next.
func extPeerNote(handle string) string {
	var b strings.Builder
	b.WriteString("\nThis extension is a real MCP peer, not a pipe: no handshake and no frames to write.\n")
	b.WriteString("  get " + handle + " tools            list its tools and their parameters\n")
	// A PROMPT IS THE SAME SERVER'S OTHER PUBLISHED TABLE, and nothing in `ls ext` hints that
	// one exists: a caller who only ever sees `tools` never types `prompts` and never learns
	// the server also offers text to READ. One line here is the cheapest place to say so —
	// the table answers "none" when the server publishes none.
	b.WriteString("  get " + handle + " prompts          the messages it offers to be READ (a second table; 'none' if it publishes none)\n")
	// THE ARGUMENTS ARE A VALUE, so this line names the tool and stops: an object
	// written into the line is refused now, and a hint that shows a refused spelling is
	// how a caller spends a turn learning that.
	b.WriteString("  call " + handle + " <tool>         call one, the arguments in args:[{…}]\n")
	return b.String()
}

// extDocSummary is the summary view of an extension document (issue #271).
//
// The template's notes are the operating instructions, and the longest ones run to
// thirty lines of prose about a protocol the caller reads once. Printing them whole
// on every `open ext` buried the two lines that matter — the handle and the tools —
// under an essay, so a caller paid ~450 tokens to be re-told what a peer is.
//
// A notes block is written in paragraphs, and the first paragraph is the summary by
// construction: it is what the prose opens with. The rest is the detail a caller
// asks for by name with `--all`, which is the same split `ls ext` already makes.
// Empty fields are dropped: `command: ` for an endpoint extension is not
// information, it is the renderer printing a key it never checked.
func extDocSummary(doc map[string]any, peerHandle string, all bool) map[string]any {
	if all || len(doc) == 0 {
		return doc
	}
	out := make(map[string]any, len(doc))
	for k, v := range doc {
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			continue
		}
		out[k] = v
	}
	if peerHandle != "" {
		// THE PEER'S OWN NOTE REPLACES THE TEMPLATE'S (issue #271).
		//
		// A mounted endpoint extension answers below with `call <handle> <tool>`,
		// spelled with this session's real address. The template's notes say the
		// same thing in the abstract, so keeping both told the caller twice that
		// there is no handshake to write, and the second telling had no handle in
		// it. The abstract half is what `--all` is for.
		out["notes"] = "(full notes under --all; concrete peer syntax follows below)"
	} else if notes, ok := out["notes"].(string); ok {
		if idx := strings.Index(notes, "\n\n"); idx > 0 {
			out["notes"] = strings.TrimRight(notes[:idx], "\n") +
				"\n(add --all for the rest of the notes)"
		}
	}
	if allow, ok := out["allow"].([]any); ok && len(allow) > 3 {
		// The capability list is the template's permission surface, not the answer
		// to `open ext`: a caller driving the extension does not act on it, and it
		// is the widest block left after the notes fold. A count keeps the shape
		// visible; `--all` lists the entries.
		out["allow"] = fmt.Sprintf("%d capabilities (--all to list)", len(allow))
	}
	return out
}
