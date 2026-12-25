package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/open-mcp-ai/termcp/internal/jrpc"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// isPeerKind reports whether a kind names a frame peer rather than a file or a
// forward. Peers are the three doors that move JSON-RPC frames.
func isPeerKind(kind string) bool {
	switch kind {
	case "cdp", "mcp", "jrpc":
		return true
	}
	return false
}

// isPeerHandle reports whether target is the old bare-handle spelling of a peer.
//
// KEPT BECAUSE THE CHANNEL FORM STILL USES IT: a stdio MCP server runs ON a shell, so
// `read a1f3:1 --frame` and `call a1f3:1 '{…}'` address a channel, not a session plus
// a kind. A registry key is `<session> <kind>`, which a channel handle can never be,
// so the check stays exact.
func isPeerHandle(target string) bool {
	_, found := jrpcChannels.Load(target)
	return found
}

// peerOf resolves the peer a statement addresses: `<session> <kind>:<index>[@<target>]`.
//
// THE SESSION HALF IS RESOLVED, NOT MATCHED. A caller names a session by its id
// (what `ls` prints) or by its host (`internal`), and both mean the same link; the
// registry is keyed by the id, so the name is resolved here exactly once.
//
// THE INDEX IS THE CONNECTION, and `@<target>` is the tab inside it. The bare
// spelling (`internal cdp`) is accepted only while exactly one connection exists —
// with two, an unqualified address would have to pick one, and picking is how a
// caller ends up driving the wrong browser while the reply says it worked.
func (s *Server) peerOf(ctx context.Context, stmt directive.Statement) (*jrpcHandle, string, *envelope.Slot) {
	if !isPeerKind(stmt.Kind) {
		slot := badRequest(stmt, "not a peer: "+stmt.Kind)
		return nil, "", &slot
	}
	sess, bad := s.resolveTunnelSession(ctx, stmt.Target)
	if bad != nil {
		// THE RESOLVER ALREADY SAID WHY, and its answer is better than a generic one:
		// it distinguishes "nothing running for that host" from "three sessions are
		// named internal, pick an id" — the second is what an ambiguous name gets, and
		// overwriting it with "no running session named internal" told a caller to run
		// `connect internal` when three already existed.
		slot := s.slotFromFailure(ctx, stmt, failureFromResult(bad))
		return nil, "", &slot
	}

	// `<index>@<target>`: the index is the connection, everything after the FIRST `@` is
	// the browser's own target id — target ids may contain one, so the split is on the
	// first and the rest stays whole.
	connIndex, target := "", ""
	if stmt.Key != "" {
		if at := strings.IndexByte(stmt.Key, '@'); at >= 0 {
			connIndex, target = stmt.Key[:at], stmt.Key[at+1:]
			if target == "" {
				slot := badRequest(stmt, "`"+stmt.Target+" "+stmt.Kind+"…@` names no target. "+
					"A page address is `<session> "+stmt.Kind+":<n>@<targetId>`; `ls "+stmt.Target+" "+stmt.Kind+
					":<n>` prints the ids.")
				return nil, "", &slot
			}
		} else if idx, isIndex := directive.ChannelIndex(stmt.Key); isIndex {
			connIndex = idx
		} else if !peerSubcommand(stmt.Kind, stmt.Key) {
			if stmt.Kind == "cdp" {
				slot := cdpUnknownWord(stmt, stmt.Key)
				return nil, "", &slot
			}
			// THE WORD AFTER THE ADDRESS MAY BE A SUBCOMMAND (`protocol`, `tools`,
			// `prompts`), and it is accepted only where one exists: `@targetId` belongs
			// to a browser, so `cdp:1@x` is an address while `mcp:1@x` is a mistake
			// (refused below).
			//
			// NOT badRequest: that helper appends the verb's generic example, and the
			// generic `get` example reads a FILE — one more address to reconcile, two
			// lines below a refusal that is about an MCP peer's words.
			slot := envelope.Slot{Code: 400, Headers: map[string]string{
				"Path": stmt.Path, "Error-Code": CodeInvalidArgument}}
			if stmt.Kind == "cdp" {
				slot.Body = "`" + stmt.Key + "` is not a CDP subcommand. " +
					"`get " + stmt.Target + " cdp:<n> protocol` lists browser commands. " +
					"`ls " + stmt.Target + " cdp:<n>` lists targets."
			} else {
				slot.Body = "`" + stmt.Target + " " + stmt.Kind + " " + stmt.Key + "` names nothing. " +
					"An address is `<session> " + stmt.Kind + ":<n>` (a connection)" + pageSuffix(stmt.Kind) +
					", and the words that may follow it are: " + strings.Join(peerSubcommands(stmt.Kind), ", ") +
					".\n" +
					"Write `" + stmt.Target + " " + stmt.Kind + ":<n> " + stmt.Key + "` — the address comes first, and " +
					"`" + stmt.Kind + ":` with no number is the address too when there is exactly one connection."
			}
			return nil, "", &slot
		}
	}

	h, refusal := s.peerConn(ctx, stmt, sess.ID, stmt.Kind, connIndex)
	if refusal != nil {
		return nil, "", refusal
	}
	// ONLY A BROWSER HAS PAGES.
	if target != "" && stmt.Kind != "cdp" {
		slot := badRequest(stmt, "`"+stmt.Target+" "+stmt.Kind+":"+h.index+"@"+target+"` names nothing: only a cdp peer has "+
			"targets, and `"+stmt.Kind+"` is one connection with no children.")
		return nil, "", &slot
	}
	return h, target, nil
}

// peerConn finds one connection by index, or the only one when no index is given.
func (s *Server) peerConn(ctx context.Context, stmt directive.Statement, sessionID, kind, index string) (*jrpcHandle, *envelope.Slot) {
	if index != "" {
		if v, ok := jrpcChannels.Load(peerKey(sessionID, kind, index)); ok {
			return v.(*jrpcHandle), nil
		}
		// A REMEMBERED ADDRESS IS BROUGHT BACK HERE, WHICH IS THE WHOLE POINT: the
		// caller's next call lands on a working peer instead of spending its turn
		// reading an error and re-opening by hand (peer_revive.go).
		if h, refusal := s.revivePeer(ctx, stmt, sessionID, kind, index); h != nil {
			return h, nil
		} else if refusal != nil {
			return nil, refusal
		}
		live := liveAddrs(sessionID, kind)
		body := "this session has no " + kind + ":" + index + ", so that address names nothing."
		if len(live) > 0 {
			body += " Live connections: " + strings.Join(live, ", ") + "."
		}
		// A NUMBER IS NOT A NAME, AND SAYING SO IS THE FIX.
		//
		// `<kind>:<n>` is the number of ONE live connection, minted when it was opened. A
		// caller that writes the number down as an address keeps it after the connection
		// behind it is gone, and the reply it gets says "no mcp:2" plus the list — true,
		// and not what it needs: the next move is to re-open and copy the new number. Left
		// to guess, a model tries another tool name, then another, against a handle that
		// can never come back.
		// THE HINT NAMES THE RESOLVED SESSION, NOT THE SPELLING THE CALLER TYPED
		// (dogfood round 33): `get a1f3:1 mcp:1 tools` was accepted, then told to run
		// `ls a1f3:1` — which lists that CHANNEL, not where the peer addresses live.
		listArg := stmt.Target
		if sessionID != "" && sessionID != stmt.Target {
			listArg = sessionID
		}
		// THE EXTENSION HALF IS OFFERED, NOT ASSUMED: a pooled one-shot session holds no
		// extension at all, and a Hint that only talks about `close ext` reads as the wrong
		// advice (round 34).
		hint := "the number belongs to one live connection, not to the thing you named: `ls " +
			listArg + "` prints the addresses that exist now."
		if len(live) == 0 {
			hint += " This session has none of that kind open: `open " + listArg + " " + kind + " <url>` mounts one."
		}
		hint += " An extension that was closed and opened again comes back under a NEW number " +
			"(`close ext <name>`, then `open ext <name>`, then copy the address it answers with)."
		// PEER_NOT_FOUND, NOT NOT_FOUND (dogfood round 12, wrong 4): the page promises the
		// collection searched is in Error-Code, and a bare not_found names none — the
		// caller branching on it cannot tell a missing connection from a missing task.
		slot := envelope.Slot{Code: 404, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": CodePeerNotFound,
			"Hint": hint,
		}, Body: body}
		return nil, &slot
	}
	// No index: allowed only while the answer is unique.
	var found *jrpcHandle
	n := 0
	jrpcChannels.Range(func(_, v any) bool {
		if h := v.(*jrpcHandle); h.sessionID == sessionID && h.kind == kind {
			found, n = h, n+1
		}
		return true
	})
	switch n {
	case 1:
		return found, nil
	case 0:
		slot := envelope.Slot{Code: 404, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": CodePeerNotFound,
			"Hint": "`ls ext` prints the address of an installed extension, and `open ext <name>` starts one",
		}, Body: "this session has no " + kind + " connection, so `" + kind + "` names nothing. " +
			"Open one first: `open <session> " + kind + " <url>` (a browser's devtools endpoint is http://host:port)."}
		return nil, &slot
	default:
		live := liveAddrs(sessionID, kind)
		slot := envelope.Slot{Code: 400, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": "ambiguous",
		}, Body: "this session has " + fmt.Sprint(n) + " " + kind + " connections, so `" + kind +
			"` alone is ambiguous. Name one: " + strings.Join(live, ", ") + "  (`ls` prints them too)."}
		return nil, &slot
	}
}

// liveAddrsLocked renders a session's connections of one kind, sorted.
func liveAddrs(sessionID, kind string) []string {
	prefix := sessionID + " " + kind + ":"
	var out []string
	jrpcChannels.Range(func(k, _ any) bool {
		if key, _ := k.(string); strings.HasPrefix(key, prefix) {
			out = append(out, key)
		}
		return true
	})
	sort.Strings(out)
	return out
}

// peerAddress renders a peer's address for a reply: `<session> <kind>[:<index>]`.
func peerAddress(sessionID, kind, index string) string {
	return sessionID + " " + kind + ":" + index
}

// pageAddress renders one attached tab: the peer, then the browser's own target id.
//
// THE PAGE IS NOT A NUMBERED NODE. A cdp peer manages a whole browser instance, and
// the browser already names its tabs — `Target.getTargets` returns that id, the tab
// keeps it for its lifetime, and no other tab will ever reuse it. Numbering them here
// would be a second naming scheme for something the peer already names, and it would
// make `:N` mean both "which browser" and "which tab".
func pageAddress(h *jrpcHandle, target string) string {
	return peerAddress(h.sessionID, h.kind, h.index) + "@" + target
}

// closePeersBySession releases every peer that tunnels through sessionID.
//
// A PEER'S TRANSPORT IS THE SESSION'S SSH CHANNEL, so when the session goes dead the
// peer is a socket to nowhere: no frame can ever arrive again, but the handle stays
// addressable and keeps its frame ring — up to 2048 frames or 8 MiB each — for the
// life of the process. Forwards already cascade this way (forwardMgr.CloseBySession);
// peers did not, and the two views disagreed: `ls cdp` hid the dead peer while
// `read <handle>` still answered from it.
//
// Closing outside the lock matters: ch.Close() talks to the transport, and a dead
// transport is exactly the case that can block.
func closePeersBySession(sessionID string) {
	if sessionID == "" {
		return
	}
	var doomed []*jrpcHandle
	jrpcChannels.Range(func(k, v any) bool {
		if h := v.(*jrpcHandle); h.sessionID == sessionID {
			doomed = append(doomed, h)
			jrpcChannels.Delete(k)
		}
		return true
	})
	for _, h := range doomed {
		// A handle without a channel is one that failed before it was usable. This runs
		// on the session-death path, where a nil dereference would take the process down
		// with the session it was cleaning up after.
		if h.ch != nil {
			_ = h.ch.Close()
		}
	}
}

// closePeer ends a peer and forgets it.
func (s *Server) closePeer(stmt directive.Statement, h *jrpcHandle) envelope.Slot {
	jrpcChannels.Delete(peerKey(h.sessionID, h.kind, h.index))
	// CLOSE FORGETS THE ADDRESS. `close` is the caller saying "not now" in the only word
	// that says it; an address that came back after it would make the verb ambiguous, and
	// the tests that pin `close` are right to pin it.
	forgetPeer(h.sessionID, h.kind, h.index)
	_ = h.ch.Close()
	return noContent(stmt)
}

// peerChannel routes read/call/close at a frame peer onto the jrpc layer.
//
// TWO SHAPES ARRIVE HERE. A peer opened as `<session> <kind>` (a browser, a network
// MCP server) is resolved from the statement's own target and kind; a stdio MCP
// server running ON a shell is addressed by its channel handle (`a1f3:1`) and never
// reaches the registry at all. Both speak JSON-RPC, and the caller should not have
// to know which kind of pipe it is talking through — so the mapping happens here,
// once, and the one-time MCP handshake stays where it is (per handle).
func (s *Server) peerChannel(ctx context.Context, stmt directive.Statement, win termArgs, sub string, rest []string) []envelope.Slot {
	// `read`/`write` are this tool's general words for taking and putting bytes; on a
	// peer they are its recv and send.
	switch sub {
	case "read":
		sub = "recv"
	case "write":
		sub = "send"
	}
	frame, frameBad := s.callFrameBytes(ctx, stmt)
	if frameBad != nil {
		return []envelope.Slot{*frameBad}
	}

	var h *jrpcHandle
	index := ""
	if isPeerKind(stmt.Kind) {
		var bad *envelope.Slot
		h, index, bad = s.peerOf(ctx, stmt)
		if bad != nil {
			return []envelope.Slot{*bad}
		}
	} else {
		// A CHANNEL HANDLE. It is usually a command's output, only sometimes a
		// JSON-RPC server — and when it is not a peer, typing at the process is the
		// right thing to do: no handshake, because a handshake would consume the very
		// frames the caller is about to read.
		v, ok := jrpcChannels.Load(stmt.Target)
		if !ok {
			// AN EXTENSION'S STDIO CHANNEL IS A KNOWN MCP SERVER (issue #316), so a tool
			// name on it is a fact rather than a guess about bytes — the same tool form
			// the HTTP peer accepts, on the address `open ext` handed back. Any other
			// channel keeps the raw-frame-only rule (#271): `call <channel> <tool> {…}`
			// there would be this layer deciding what runs on someone's pipe.
			//
			// THE SUB IS PART OF THE TEST, and `call`/`send` are the only two that name a
			// tool. Without it every OTHER sub reached this branch with an empty payload
			// — `read <handle> --frame` did, since it carries no frame — and was answered
			// "needs a tool name: call <handle> <tool>" while it was asking to read. A
			// parked frame was therefore unreachable on exactly the address whose whole
			// point is being a real MCP server.
			if (sub == "call" || sub == "send") && strings.TrimSpace(frame) != "" &&
				!strings.HasPrefix(unquoteWord(strings.TrimSpace(frame)), "{") &&
				s.stdioMCPChannel(stmt.Target) != "" {
				return []envelope.Slot{s.extStdioToolCall(ctx, stmt, stmt.Target, frame, win, sub == "send" || boolFlag(stmt, "send"))}
			}
			return []envelope.Slot{s.mcpStdio(ctx, stmt, sub, stmt.Target, []string{frame}, win)}
		}
		h = v.(*jrpcHandle)
	}

	// THE WINDOW IS THIS SIDE'S OWN DEADLINE (#158). Without it the only bound on a
	// peer call is the caller's context, which belongs to a host watchdog this daemon
	// cannot see — so a peer that never answers hangs until the host kills the turn,
	// and what the caller reads is a watchdog abort rather than "the peer is not
	// answering". A waiter gets the caller's window, or 15s when none was asked for.
	callCtx, stopCall := ctx, context.CancelFunc(func() {})
	if sub == "call" || sub == "recv" {
		callCtx, stopCall = context.WithTimeout(ctx, peerCallWindow(win))
		defer stopCall()
	}

	// A BROWSER SESSION IS NOT A CHANNEL: the frame is written by the caller, and the
	// one thing this layer adds is the sessionId. Everything else (the method table,
	// the parameters) stays the caller's, which is why there is no CDP command enum
	// anywhere in this file.
	if h.kind == "cdp" && (sub == "call" || sub == "send") {
		f, bad := parseJRPCFrame(stmt, []string{frame})
		if bad != nil {
			return []envelope.Slot{*bad}
		}
		if sub == "send" || boolFlag(stmt, "send") {
			return []envelope.Slot{s.cdpSend(callCtx, stmt, h, index, f)}
		}
		return []envelope.Slot{namePeerTimeout(callCtx, s.cdpCall(callCtx, stmt, h, win, index, f))}
	}
	addr := peerKey(h.sessionID, h.kind, h.index)
	out := stmt
	out.Op = h.kind
	return []envelope.Slot{namePeerTimeout(callCtx, s.jrpcChannel(callCtx, out, win, h.kind, sub, []string{addr, frame}))}
}

// callFrameBytes is the frame this statement sends: the payload as written, or the bytes
// of the file it names with `@<path>` (#354).
//
// WHY A PATH AND NOT ONLY A PAYLOAD. A frame is sliced out of the command line, and that
// same line must also be one valid shell line — so a frame of a few KB, or one whose own
// bytes contain the shell's quoting, has no spelling that satisfies both readers. A path
// is a short word with no quotes in it, and its bytes are read AFTER the line is parsed,
// so nothing between the caller and the peer can touch them.
//
// `@` CANNOT BE MISTAKEN FOR AN ADDRESS: a peer's `@<targetId>` is part of the ADDRESS
// (`cdp:1@7D87`), which the parser has already consumed as the key by the time the
// payload starts, and a JSON frame never begins with `@`.
func (s *Server) callFrameBytes(ctx context.Context, stmt directive.Statement) (string, *envelope.Slot) {
	frame := strings.TrimSpace(stmt.Payload)
	// --file AND @<path> ARE TWO SPELLINGS OF ONE THING, so they are refused together
	// when both are present: guessing which one the caller meant is how a frame is sent
	// that nobody wrote (issue #354).
	if flagPath, ok := stmt.Flag("file"); ok {
		if frame != "" {
			slot := badRequest(stmt, "`--file` and a frame in the payload are two different frames, and this call "+
				"carries both.\nDrop one: `call <peer> --file "+flagPath+"` sends the file's bytes, or "+
				"`call <peer> $FRAME` sends the value args names.")
			return "", &slot
		}
		if strings.TrimSpace(flagPath) == "-" {
			slot := badRequest(stmt, "`--file -` would read this process's standard input, and that is not a "+
				"frame channel: under a stdio MCP transport fd 0 carries the protocol itself, and a frame read "+
				"from it would eat the next request.\nWrite the frame to a file instead — "+
				"`read <session> file <path> --raw | write internal file /tmp/frame.json` then "+
				"`call <peer> --file /tmp/frame.json` — or pass the frame as a named value when it is short.")
			return "", &slot
		}
		if bad := s.admitFrameFile(ctx, stmt, flagPath); bad != nil {
			return "", bad
		}
		body, err := readFrameFile(flagPath)
		if err != nil {
			slot := badRequest(stmt, "cannot read the frame from "+flagPath+": "+err.Error()+"\n"+
				"A --file frame is read on the host running termcp, so the path has to exist there.")
			return "", &slot
		}
		var probe any
		if err := json.Unmarshal([]byte(body), &probe); err != nil {
			slot := badRequest(stmt, "the frame in "+flagPath+" is not JSON: "+err.Error()+"\n"+frameSpelling)
			return "", &slot
		}
		return body, nil
	}
	path, isPath := frameFilePath(frame)
	if !isPath {
		return frame, nil
	}
	if path == "" {
		slot := badRequest(stmt, "an @ frame names a path: `call <peer> @/tmp/frame.json`.\n"+
			"The frame then travels as the file's bytes instead of as the line's, which is how a large "+
			"frame or one full of quotes is sent without a quoting layer touching it.")
		return "", &slot
	}
	if bad := s.admitFrameFile(ctx, stmt, path); bad != nil {
		return "", bad
	}
	body, err := readFrameFile(path)
	if err != nil {
		slot := badRequest(stmt, "cannot read the frame from "+path+": "+err.Error()+"\n"+
			"An @<path> frame is read on the host running termcp, so the path has to exist there. "+
			"Pass the frame as a named value when it is short: `call <peer> $FRAME` with "+
			"args: {\"FRAME\": {…}}.")
		return "", &slot
	}
	// THE FILE'S OWN BYTES ARE CHECKED HERE, so the refusal can name the PATH. The frame
	// parser below would say "the frame is not JSON" and the caller would go back to the
	// command line, which no longer holds those bytes.
	var probe any
	if err := json.Unmarshal([]byte(body), &probe); err != nil {
		slot := badRequest(stmt, "the frame in "+path+" is not JSON: "+err.Error()+"\n"+frameSpelling)
		return "", &slot
	}
	return body, nil
}

// frameFilePath reports the path a frame payload names with `@<path>`, and whether it
// names one at all.
//
// QUOTING IS GROUPING HERE TOO: a path with a space in it is written in quotes, and the
// one layer of them is peeled before the path is read — the same reading every other
// frame spelling gets.
func frameFilePath(frame string) (string, bool) {
	switch {
	case strings.HasPrefix(frame, "@"):
		return strings.TrimSpace(frame[1:]), true
	case strings.HasPrefix(frame, "'@"), strings.HasPrefix(frame, `"@`):
		unquoted := strings.TrimSpace(unquoteWord(frame))
		if strings.HasPrefix(unquoted, "@") {
			return strings.TrimSpace(unquoted[1:]), true
		}
	}
	return "", false
}

// maxFrameFileBytes bounds a frame read through `@<path>`.
//
// THE PATH IS THE CALLER'S AND THE BYTES LAND IN THIS PROCESS, so the read is bounded —
// but by the SAME number the transport uses for a peer's own frame, not by a second
// constant of its own. It was 8 MiB while the transport took 32, which meant termcp would
// deliver a 20 MiB frame and refuse to read one: one question (how much will this process
// hold for a frame?), two answers, and the caller discovers the disagreement only when
// the frame is already on disk. A file over the limit is refused rather than truncated:
// half a JSON document is not a smaller frame.
func maxFrameFileBytes() int64 { return jrpc.FrameCap() }

// Resolve the owner before reading. The ordinary guard leaves unknown
// sessions to the handler, but here the file is opened before peer dispatch.
func (s *Server) admitFrameFile(ctx context.Context, stmt directive.Statement, path string) *envelope.Slot {
	if bad := s.refuseLocalFile(); bad != nil {
		slot := s.slotFromFailure(ctx, stmt, failureFromResult(bad))
		return &slot
	}
	var sid string
	if isPeerKind(stmt.Kind) {
		sess, bad := s.resolveTunnelSession(ctx, stmt.Target)
		if bad != nil {
			slot := s.slotFromFailure(ctx, stmt, failureFromResult(bad))
			return &slot
		}
		sid = sess.ID
	} else if sess := s.sessionForStatement(stmt); sess != nil {
		sid = sess.ID
	} else {
		slot := badRequest(stmt, "A local frame file needs a session to check file.read. Use a live peer or channel from ls.")
		return &slot
	}
	return s.admitCopyEnd(ctx, stmt, copyEnd{tool: "file_read", args: argsOf("session_id", sid, "local_path", path)})
}

// readFrameFile reads one frame from disk, bounded and trimmed.
//
// A trailing newline is not part of a frame: an editor writes one, a JSON parser ignores
// it, and trimming keeps the echoed payload the caller's bytes rather than their editor's.
func readFrameFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.IsDir() {
		return "", fmt.Errorf("it is a directory, and a frame is one file's bytes")
	}
	var reader io.Reader = f
	limit := maxFrameFileBytes()
	if limit > 0 {
		reader = io.LimitReader(f, limit+1)
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		return "", err
	}
	if limit > 0 && int64(len(raw)) > limit {
		return "", fmt.Errorf("it is larger than the %d-byte limit for one frame (set %s to raise it, 0 = no ceiling)", limit, jrpc.FrameCapEnv())
	}
	return strings.TrimSpace(string(raw)), nil
}

// openPeer opens a peer through a session and returns the handle.
func (s *Server) openPeer(ctx context.Context, stmt directive.Statement, win termArgs, kind string) []envelope.Slot {
	out := stmt
	out.Op = kind
	return []envelope.Slot{s.jrpcOpen(ctx, out, kind, stmt.Target, stmt.Key)}
}

func peerCallWindow(win termArgs) time.Duration {
	if win.TimeoutSet && win.TimeoutSeconds > 0 {
		return time.Duration(win.TimeoutSeconds * float64(time.Second))
	}
	return defaultPeerWindow
}

// namePeerTimeout turns a deadline expiry into a 504 that names the peer.
//
// 204 IS A TIMEOUT TOO when the caller asked a request/response QUESTION: a `call` whose
// window ended is not a `call` that succeeded with an empty body, and the difference
// reached the caller as `TERM/1 200 OK` with nothing in it. `recv` never comes through
// here with a 204 — it reads through mcpRecvFrame — so the only slots this rewrites are
// calls that waited their whole budget.
func namePeerTimeout(ctx context.Context, slot envelope.Slot) envelope.Slot {
	if ctx.Err() == context.DeadlineExceeded && (slot.Code == 500 || slot.Code == 0 || slot.Code == 204) {
		if slot.Headers == nil {
			slot.Headers = map[string]string{}
		}
		slot.Code = 504
		slot.Headers["Error-Code"] = "peer_timeout"
		slot.Body = "the peer did not answer within the window. `call` waited its full budget; " +
			"give the call a larger `timeout` if this method needs longer, or use `--send` for fire-and-forget."
	}
	return slot
}

// peerSubcommands lists the words that may follow an address of this kind, before the
// address itself is resolved.
//
// IT IS A FUNCTION OF THE KIND, not one shared list: `protocol` reads a document only a
// browser publishes, and `tools` lists a table only an MCP peer has. Answering "tools"
// for `cdp` would send the caller to a subcommand that cannot exist, and the refusal it
// then reads blames the address.
//
// `tools` WAS MISSING FROM THE WHITELIST, and the cost was invisible: the word reached
// this check, was refused as part of the address, and the branch that implements it
// (term_directives.go: `mcp tools` and `mcp:1 tools` in the same two positions) could
// never be reached — while the help pages, the per-turn instructions and the repo's own
// agent docs all taught `get <session> mcp tools`. Documented, implemented, unreachable
// (#356).
func peerSubcommands(kind string) []string {
	switch kind {
	case "mcp":
		// `prompts` IS THE PEER'S OTHER PUBLISHED TABLE (the sibling of `tools`): both
		// are named entries that belong to the server, both are read with `get`, and
		// listing only one of them sends a caller that typed the other to an address
		// refusal that blames the address.
		return []string{"tools", "prompts"}
	case "cdp":
		return []string{"protocol", "url", "text", "html", "links", "table", "shot", "health"}
	default:
		// jrpc is the raw frame peer: it has no self-describing table to read, so the
		// address is the whole grammar and the list is empty rather than invented.
		return nil
	}
}

// peerSubcommand reports whether word is one of them. An empty list accepts nothing,
// which is the correct grammar for a peer whose only address is its handle.
func peerSubcommand(kind, word string) bool {
	for _, s := range peerSubcommands(kind) {
		if s == word {
			return true
		}
	}
	return false
}

// pageSuffix names the `@targetId` form where it exists. Only a browser has pages, and
// printing it for `mcp` would teach an address the next call refuses.
func pageSuffix(kind string) string {
	if kind == "cdp" {
		return " or `<session> " + kind + ":<n>@<targetId>` (a page in it)"
	}
	return ""
}
