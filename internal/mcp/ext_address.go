package mcp

// ext:<name> IS THE STABLE ADDRESS OF AN EXTENSION'S TOOL SURFACE.
//
// `open ext <name>` hands back a handle — `a1f3:1`, or `a1f3:1 mcp:1` for one that speaks
// over HTTP — and that handle is a tuple of facts about THIS moment: which session the
// reconciler happened to put the extension on, which channel index it took, which peer
// number was free. Every one of them changes when the extension restarts (measured: a
// resident extension whose peer died came back as `:2` a second later), so a caller that
// writes the handle down is holding an address that expires.
//
// THE CALLER SHOULD HOLD A NAME. The name is what the document is stored under, it is what
// `ls ext` prints, and it is the one part of the address that survives a restart, a
// reconnect, or an edit that rebuilds the container. So `call ext:<name> <tool>` resolves
// the current instance on EVERY CALL and never caches the translation — which is the whole
// difference between this and writing the handle down, and the reason the resolution lives
// here rather than in a field somewhere.
//
// IT REUSES THE EXISTING ROAD. Resolution produces the very address `open ext` would have
// returned and then lets the ordinary `call` path run: the peer mount, the stdio handshake,
// the tool-call framing and their refusals are not re-implemented, because a second
// implementation of "call a tool on this extension" is how the two start disagreeing about
// what a failure means.

import (
	"context"
	"errors"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/capability"
	"github.com/open-mcp-ai/termcp/internal/extensions"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// extNameFromTarget reports the extension name in an `ext:<name>` target.
//
// THE COLON IS THE ADDRESS FORM THE LANGUAGE ALREADY USES: `read <s> file ext:k8s/config.toml`
// names a file inside an extension's directory (pathspell.go). One word, two uses, and the
// rule is one line: `ext <name>` is the SAVED extension (config.toml, `get ext k8s`), while
// `ext:<name>` is the one that is RUNNING (its peer, its channel, its tools).
func extNameFromTarget(target string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(target), ExtPrefix)
	if !ok {
		return "", false
	}
	name := strings.TrimSpace(strings.SplitN(rest, "/", 2)[0])
	if name == "" {
		return "", false
	}
	return name, true
}

// resolveExtAddress turns `ext:<name>` into the concrete address of that extension's current
// instance, bringing it up if it is lazy and not running.
//
// THE COST IS ONE LOOKUP AND, WHEN IT IS DOWN, ONE START. The start is bounded by the same
// budget `open ext` uses (`extensionUseBudget`), so a cold dial that takes longer than that
// answers with `probing` and what to poll rather than a timeout that looks like a bad tool
// name. Once the instance exists the address is read out of the status that was just
// returned — no cache, so nothing here can go stale.
//
// THE SHAPE DECIDES THE ADDRESS, and that is not a caller's business: a `url` extension is a
// real MCP peer and answers on `<session>:<idx> mcp:<n>`, a `command` extension speaks over
// its own channel as a peer with tools, and a `pty` one has no tool surface at all — the
// last is refused by name, because the honest repair is `open ext` (and then typing), not a
// tool call that can never work.
func (s *Server) resolveExtAddress(ctx context.Context, stmt directive.Statement, name string) (directive.Statement, *envelope.Slot) {
	ext, err := s.extensions.Store().Load(name)
	if err != nil {
		slot := envelope.Slot{Code: 404, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": CodeRuleNotFound,
		}, Body: "no extension named " + name + ". `ls ext` lists the ones this instance has " +
			"(including the disabled ones, which say so); `ls ext --all` adds the details."}
		return stmt, &slot
	}
	// A PTY EXTENSION IS A TERMINAL, NOT A TOOL SERVER: the repair is a channel to type
	// into, and saying so is cheaper than letting the mount fail deeper down with a
	// protocol error about a process that was never speaking JSON-RPC.
	if ext.Mode == "pty" && strings.TrimSpace(ext.URL) == "" {
		slot := envelope.Slot{Code: 400, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": CodeInvalidArgument,
		}, Body: name + " is a pty extension: it has no tool surface to call, it has a terminal. " +
			"`open ext " + name + "` returns the channel, then `input " + name + ":1 $1` types into it " +
			"and `read " + name + ":1 --tail 20` reads what came back. Tool calls (`call <peer> <tool>`) " +
			"belong to a `command` or `url` extension."}
		return stmt, &slot
	}

	st, err := s.extensions.AcquireChannel(name, "", "", extensionUseBudget)
	if err != nil {
		// A PARKED EXTENSION IS THE ONE FAILURE THAT IS NOT A FAILURE: nothing is broken,
		// and only a person can change it. 409 with the sentence intact, so the caller can
		// relay it instead of diagnosing it.
		if isExtDisabled(err) {
			slot := envelope.Slot{Code: 409, Headers: map[string]string{
				"Path": stmt.Path, "Error-Code": CodeConflict,
			}, Body: err.Error()}
			return stmt, &slot
		}
		slot := envelope.Slot{Code: 500, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": CodeOperationFailed,
		}, Body: "starting extension " + name + ": " + err.Error()}
		return stmt, &slot
	}
	out := stmt
	if strings.TrimSpace(ext.URL) != "" {
		// A URL EXTENSION IS MOUNTED AS A REAL MCP PEER, exactly as `open ext` does it. The
		// mount is idempotent and fingerprint-checked, so a second call joins the peer that
		// exists instead of dialling a second one.
		_, handle, slot, ok := s.mountExtPeer(ctx, ext, st.SessionID, name)
		if ok && slot.Code >= 400 {
			return stmt, &slot
		}
		if handle == "" {
			bad := envelope.Slot{Code: 502, Headers: map[string]string{
				"Path": stmt.Path, "Error-Code": CodeConnectionFailed,
			}, Body: name + " is up but its endpoint could not be mounted as a peer, so there is nothing " +
				"to call. `open ext " + name + "` reports the same problem with the mount's own message."}
			return stmt, &bad
		}
		// `a1f3:1 mcp:1` -> target `a1f3:1`, kind `mcp`, key `1`: the parser's own spelling,
		// rebuilt, so the ordinary path needs no special case.
		fields := strings.Fields(handle)
		out.Target = fields[0]
		if len(fields) > 1 {
			kind, key, _ := strings.Cut(fields[1], ":")
			out.Kind, out.Key = kind, key
		}
		return out, nil
	}
	// A COMMAND EXTENSION: its own channel is the peer, and the address is the handle.
	if st.ShellID == "" {
		bad := envelope.Slot{Code: 503, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": CodeOperationFailed,
		}, Body: name + " is up but has no channel to call through yet. `open ext " + name + "` " +
			"returns the handles it has, and `get ext " + name + "` says what it is doing."}
		return stmt, &bad
	}
	out.Target, out.Kind, out.Key = st.ShellID, "", ""
	return out, nil
}

// extAddressRefusal is the capability check for `call ext:<name> <tool>`.
//
// IT IS A DOOR OF ITS OWN (`ext.call`) rather than `mcp.open`, because the two reach
// different things: `mcp.open` is "open a conversation with an endpoint I name", while this
// is "use the tool surface of an extension the install already declared" — the URL, the
// headers and the whitelist belong to the document, and the caller only names a tool.
func (s *Server) extAddressRefusal(ctx context.Context, stmt directive.Statement) *envelope.Slot {
	if slot, refused := s.refuseAction(ctx, stmt, capability.ExtCall); refused {
		return &slot
	}
	return nil
}

// stableRef is the address a HINT should teach: the `ext:<name>` form the caller itself used,
// when it used one, and the concrete handle otherwise.
//
// THE REPLY MUST NOT TEACH WHAT THE REQUEST JUST AVOIDED. `get ext:notes tools` resolves to a
// session id and a peer number, and the table it returns used to end with `-> get
// eeec9b6265b0 mcp:1 tools list_notes` — the volatile spelling, printed by the very call that
// asked for the stable one. A witness run reported it as the way a reader ends up writing
// down an address that expires. Echoing the caller's own spelling costs a word split and
// cannot go stale.
func stableRef(stmt directive.Statement, resolved string) string {
	fields := strings.Fields(stmt.Path)
	if len(fields) >= 2 {
		if name, ok := extNameFromTarget(fields[1]); ok {
			return ExtPrefix + name
		}
	}
	return resolved
}

// extDisabledReason is the human-facing sentence for a parked extension, kept in one place
// so the three doors that can meet it (`open ext`, `call ext:<name>`, `retry`) say the same
// thing.
func isExtDisabled(err error) bool {
	return errors.Is(err, extensions.ErrDisabled)
}
