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
	"strconv"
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
			"Path": stmt.Path, "Error-Code": CodeExtensionNotFound,
		}, Body: "no extension named " + name + ". `ls ext` lists the ones this instance has " +
			"(including the disabled ones, which say so); `ls ext --all` adds the details."}
		return stmt, &slot
	}
	// WHETHER A CHANNEL IS A TOOL SERVER IS A FACT IN THE DOCUMENT, not a guess: `kind` is
	// http, stdio or pty (inferKind derives it from url/mode/command), and only the first two
	// speak a tool protocol. `mode = "pty"` is the spelling that catches most of them, but it
	// is not the only one — a template may declare several channels and make a PTY the default,
	// and then `call ext:<name>` was typing a JSON-RPC frame into an interactive shell. A 200
	// with the frame echoed back is the worst answer here: it looks like a tool call.
	//
	// THE CHANNEL NAMED ON THE LINE WINS, so a multi-channel extension is reachable: without
	// it the default answers, which is what every request before channels meant.
	// WHETHER A CHANNEL IS A TOOL SERVER IS A FACT IN THE DOCUMENT, not a guess: `kind` is
	// http, stdio or pty (inferKind derives it from url/mode/command), and only the first two
	// speak a tool protocol. `mode = "pty"` catches most of them but is not the only spelling
	// — a template may declare several channels and make a PTY the default, and then this
	// call was typing a JSON-RPC frame into an interactive shell. A 200 with the frame echoed
	// back is the worst answer here, because it looks like a tool call.
	//
	// ONLY THE DEFAULT CHANNEL ANSWERS HERE. `call` hands its payload over verbatim, so a
	// `--channel` flag on it would land in the tool's arguments rather than in the grammar;
	// picking a non-default channel is `open ext <name> --channel <ch>`, which already takes
	// one and returns the handle to call. The refusal below says exactly that.
	ch, ok := ext.ChannelNamed("")
	if !ok {
		// NO CHANNEL AT ALL IS A SHAPE, NOT A FAULT: a file window, a tunnel and an expose
		// are declared without one, and they are the shapes that never had a tool surface.
		return stmt, noToolSurface(name, ch, ext)
	}
	if !channelSpeaksTools(ch) {
		return stmt, noToolSurface(name, ch, ext)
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
	if _, isEndpoint := ext.Endpoint(); isEndpoint {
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

// channelSpeaksTools reports whether a channel is a tool server.
//
// IT READS THE DECLARED KIND rather than the fields that produced it: `kind` is the
// document's own answer (inferKind fills it from url/mode/command when the author left it
// out), and a second derivation here is how the two would start disagreeing about an
// extension that declares the kind explicitly.
func channelSpeaksTools(ch extensions.Channel) bool {
	switch ch.Kind {
	case extensions.ChannelHTTP, extensions.ChannelStdio:
		return true
	}
	return false
}

// noToolSurface builds the refusal for a channel that is real but is not a tool server.
//
// EACH SHAPE GETS THE CALL THAT ACTUALLY WORKS, because "no tool surface" on its own leaves
// the reader to guess whether it is broken, disabled, or simply a different thing. The four
// sentences are the four shapes Validate accepts: a terminal, a file window, a tunnel, and
// an HTTP expose.
func noToolSurface(name string, ch extensions.Channel, ext *extensions.Extension) *envelope.Slot {
	headers := map[string]string{"Error-Code": CodeInvalidArgument}
	switch {
	case ch.Kind == extensions.ChannelPTY || strings.EqualFold(ch.Mode, "pty"):
		// A TERMINAL CAN COEXIST WITH A TOOL CHANNEL, and then the repair is to name the
		// other one: `call` takes its payload verbatim, so `--channel` belongs on `open ext`,
		// which already has the flag and returns the handle to call.
		if names := toolChannelNames(ext); len(names) > 0 {
			return &envelope.Slot{Code: 400, Headers: headers, Body: name + "'s default channel is a TERMINAL, " +
				"which has no tools. This template also declares " + strings.Join(names, ", ") + ": " +
				"`open ext " + name + " --channel " + names[0] + "` returns that handle, and `call <handle> <tool>` " +
				"calls its tools. Leave the default off a tool call unless it is the one you want."}
		}
		return &envelope.Slot{Code: 400, Headers: headers, Body: name + " is a TERMINAL, not a tool server: " +
			"there are no tools to call. `open ext " + name + "` returns the channel, `input <channel> $1` types " +
			"into it, and `read <channel> --tail 20` reads what came back. (Tool calls belong to a `command` " +
			"or a `url` extension; `ls ext` says which one each of yours is.)"}
	case len(ext.Paths) > 0:
		return &envelope.Slot{Code: 400, Headers: headers, Body: name + " is a FILE WINDOW, not a tool server: " +
			"there are no tools to call, and there never will be. Its files are read and written by path — " +
			"`read <session> file ext:" + name + "/<path>`, `write <session> file ext:" + name + "/<path> --data …` — " +
			"which is where the window's own `paths` rule applies. `get ext " + name + " --all` lists the keys it holds."}
	case len(ext.Exposes) > 0:
		return &envelope.Slot{Code: 400, Headers: headers, Body: name + " PUBLISHES AN HTTP SURFACE, not a tool " +
			"server: the thing to call is the published endpoint on the target, through a normal HTTP client or " +
			"`call <session> jrpc <url>`. `get ext " + name + " --all` shows what it exposes and where."}
	default:
		return &envelope.Slot{Code: 400, Headers: headers, Body: name + " declares a FORWARD, not a tool server: " +
			"there is nothing to call. `get ext " + name + " --all` shows the tunnels, and `ls <session> forward` " +
			"shows the live ones."}
	}
}

// toolChannelNames returns the channels that do speak a tool protocol, in declaration order,
// so a refusal can name a spelling that works instead of describing the problem.
func toolChannelNames(ext *extensions.Extension) []string {
	var out []string
	for _, ch := range ext.EffectiveChannels() {
		if channelSpeaksTools(ch) {
			out = append(out, ch.Name)
		}
	}
	return out
}

// strconvQuote is strconv.Quote under a shorter name, so the refusal above reads as prose
// rather than as a call to the standard library.
func strconvQuote(s string) string { return strconv.Quote(s) }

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

// extToolNames answers "what can this extension do" without the caller having to ask twice:
// it brings the extension up if it is lazy and returns the tool names, or a sentence saying
// why they are not available.
//
// IT EXISTS FOR ONE CALLER — `ls ext --tools` — and the reason is the shape of a real task:
// an agent usually wants ONE tool it has been told about, and does not know which of ten
// extensions publishes it. Asking one at a time costs a turn each (6-9s of model time for
// 2-10ms of work), and turns are the scarce resource. This is the same work the eventual
// `call ext:<name>` would do anyway, spent once to answer the question in a single reply.
//
// THE FAILURE IS A SENTENCE, NOT A SLOT. One extension that will not start must not take the
// whole listing down: the caller asked for a map, and a map with a hole in it is worth more
// than no map. Everything here is best-effort and bounded by the caller's own window.
func (s *Server) extToolNames(ctx context.Context, stmt directive.Statement, name string, win termArgs) (string, string) {
	ext, err := s.extensions.Store().Load(name)
	if err != nil {
		return "", ""
	}
	ch, ok := ext.ChannelNamed("")
	if !ok || !channelSpeaksTools(ch) {
		return "", ""
	}
	st, err := s.extensions.AcquireChannel(name, "", "", extensionUseBudget)
	if err != nil {
		if isExtDisabled(err) {
			return "", "disabled — a person turns it on in the WebUI"
		}
		return "", "did not start: " + firstLineOf(err.Error())
	}
	if _, isEndpoint := ext.Endpoint(); isEndpoint {
		h, _, slot, ok := s.mountExtPeer(ctx, ext, st.SessionID, name)
		if !ok || slot.Code >= 400 || h == nil {
			return "", "endpoint did not answer: " + firstLineOf(slot.Body)
		}
		waitCtx, cancel := context.WithTimeout(ctx, peerCallWindow(win))
		defer cancel()
		if err := s.jrpcReady(waitCtx, h); err != nil {
			return "", "endpoint did not finish its handshake"
		}
		reply, err := h.ch.Call(waitCtx, map[string]any{"jsonrpc": "2.0", "method": "tools/list"})
		if err != nil {
			return "", "endpoint did not answer tools/list"
		}
		return toolNamesFrom(reply)
	}
	handle := st.ShellID
	if handle == "" {
		return "", "came up without a channel"
	}
	cs, why := s.requireShell(handle)
	if why != nil {
		return "", "its channel is gone"
	}
	reply, slot := s.extStdioAsk(ctx, stmt, cs, handle, "tools/list", nil, win)
	if slot != nil {
		return "", "did not answer tools/list: " + firstLineOf(slot.Body)
	}
	return toolNamesFrom(reply)
}

// toolNamesFrom renders a tools/list answer as names, or the reason it is not one.
func toolNamesFrom(reply string) (string, string) {
	tools, ok := parseToolList(reply)
	if !ok {
		if msg := frameErrorMessage(reply); msg != "" {
			return "", "answered with an error: " + firstLineOf(msg)
		}
		return "", "answered something that is not a tool table (it may not be an MCP server)"
	}
	if len(tools) == 0 {
		return "", "publishes no tools"
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	return strings.Join(names, " · "), ""
}
