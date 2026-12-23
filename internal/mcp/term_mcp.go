package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// The mcp directive's stdio form: an MCP server running ON a shell channel.
//
// This is the half of `mcp` that is not a transport. A handle that names a shell
// is a process the server already started (`pipe mac --argv npx -y …`), and
// driving it is typing a frame at it and reading the answer back — no socket, no
// HTTP, and nothing to open. The URL forms live in term_jrpc.go, where the three
// frame-channel doors share one implementation.
//
// Keeping this here is what lets `mcp` stay one directive after gaining a
// registry: the handle decides which half runs, and a caller does not have to
// know which kind it holds.

// mcpStdio speaks to the process running on a shell channel.
//
// A stdio peer is just a line-oriented pipe: `run` writes the frame, `read` gets the
// reply. That is the whole implementation, and it is why an MCP server needs no
// registration ceremony — `pipe --argv` starts it, and this types at it.
// channelStateKey maps any spelling of a live channel (`sid:1`, `name:1`, short prefix,
// or the shell's own id) to the child shell's immutable id, so cursor/reader/pending
// state stays unified across callers and between tool-name wrappers and raw frames.
func (s *Server) channelStateKey(handle string) string {
	if cs, bad := s.requireShell(handle); bad == nil && cs != nil {
		return cs.ID
	}
	return handle
}

func (s *Server) mcpStdio(ctx context.Context, stmt directive.Statement, sub string, handle string, rest []string, win termArgs) envelope.Slot {
	headers := map[string]string{"Path": stmt.Path}
	stateKey := s.channelStateKey(handle)
	switch sub {
	case "tools", "send", "call":
		rawPayload := strings.TrimSpace(strings.Join(rest, " "))
		// A PIPE-MODE MCP EXTENSION IS A REAL MCP PEER (issue #316). An unmanaged pipe
		// stays raw-frame only (#271), because anything could be running on it; an
		// extension channel whose template declared a stdio MCP server accepts
		// `call <channel> <tool> [<json-args>]` just like the HTTP form accepts
		// `call <session> mcp:<n> <tool> [<json-args>]`.
		if (sub == "call" || sub == "send") && rawPayload != "" &&
			!strings.HasPrefix(unquoteWord(rawPayload), "{") &&
			s.stdioMCPChannel(handle) != "" {
			return s.extStdioToolCall(ctx, stmt, handle, rawPayload, win, sub == "send" || boolFlag(stmt, "send"))
		}
		var frame string
		switch sub {
		case "tools":
			frame = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
		default:
			payload := unquoteWord(rawPayload)
			if payload == "" {
				return badRequest(stmt, "mcp "+sub+" needs a JSON-RPC frame")
			}
			// VALIDATE BEFORE WRITING, the same way the URL forms already do.
			//
			// A stdio peer reads one frame per line, so anything unparseable is either
			// ignored or answered with a parse error — and the caller saw 202 "sent"
			// either way, which says the frame landed when in fact it was never a frame.
			// `cdp send 'not json'` already answered 400; the two used to disagree about
			// what "sent" means.
			if !json.Valid([]byte(payload)) {
				return badRequest(stmt, "the frame is not JSON\n"+frameSpelling)
			}
			frame = payload
		}
		// One frame, one line, under the channel's line token so a bare frame and the
		// tool-name wrapper cannot interleave on the same process (#212).
		tok := s.lineToken(stateKey)
		select {
		case <-tok:
		case <-ctx.Done():
			return s.slotFromFailure(ctx, stmt, &toolFailure{code: CodeInvalidArgument,
				msg: "timed out waiting for a prior command line on this channel to finish submitting"})
		}
		_, failIn := s.callTool(ctx, "shell_input", argsOf("shell_id", handle, "text", frame))
		var failKey *toolFailure
		if failIn == nil {
			_, failKey = s.callTool(ctx, "shell_key", argsOf("shell_id", handle, "key", "enter"))
		}
		tok <- struct{}{}
		if failIn != nil {
			return s.slotFromFailure(ctx, stmt, failIn)
		}
		if failKey != nil {
			return s.slotFromFailure(ctx, stmt, failKey)
		}
		// `call` WAITS FOR THE REPLY IT CAUSED; `send` DOES NOT.
		//
		// A URL peer's `call` already waits (peerChannel sets a deadline for it), while
		// this stdio branch wrote the frame and returned at once — so the same verb
		// behaved differently depending on how the peer had been started, and the caller
		// could not see which it had. Every MCP round trip against a stdio server cost
		// two calls, and the second one needed the caller to correlate replies by hand:
		// replies arrive in completion order, so the second recv may answer the second
		// request (issue #175).
		//
		// The correlation is here rather than in the caller's head because the id is
		// already in the frame this function just wrote. A frame whose id does NOT match
		// is not returned as the answer: mcpAwaitReply keeps reading until its own id
		// arrives or the window ends, and parks every frame it passed on recvPending so
		// `read --frame` still hands them out. Returning the foreign frame was a wrong
		// 200 — the caller got an answer to a question it had not asked, and the real
		// reply was left to be found by hand (#301).
		if sub == "send" || boolFlag(stmt, "send") {
			return envelope.Slot{Code: 202, Headers: headers, Body: "sent; read the reply with `read " + handle + " --frame`"}
		}
		if id := frameID(frame); id != "" {
			return s.mcpAwaitReply(ctx, stmt, stateKey, id, win, headers)
		}
		// A notification has no answer to wait for, so waiting would be a lie.
		return envelope.Slot{Code: 202, Headers: headers, Body: "sent (a notification has no reply); read frames with `read " + handle + " --frame`"}
	case "recv":
		return s.mcpRecvFrame(ctx, stmt, stateKey, win)
	case "close":
		// The cursor has to go with the handle: handles are minted monotonically
		// (jrpcHandleSeq), so a reopened channel never reuses this key and the map
		// would grow by one entry per channel the process ever opened.
		s.dropRecvCursor(stateKey)
		s.dropRecvCursor(handle)
		s.stdioPeers.Delete(stateKey)
		return envelope.Slot{Code: 204, Headers: headers}
	}
	return badRequest(stmt, "unknown mcp subcommand: "+sub)
}

// mcpRecvFrame reads exactly one JSON-RPC frame and advances this handle's cursor
// past it.
//
// The "exactly one" part is the contract: a frame is complete when the bytes parsed
// as JSON, and a partial one must be held rather than acted on. The read is
// therefore retried while the buffer does not yet parse — never a blocking read
// that may return half a message.
//
// The cursor is the whole point, and it is kept HERE rather than left to
// shell_output. shell_output has two modes and neither is a queue consumer: with
// an offset it is a stateless positional read, and without one it mints a NEW
// reader at the current end of the stream. A recv that passed neither therefore
// read from "now" on every call, so a first call that ended mid-frame reported
// 204 — and the next call started at the new end, skipping the frames that had
// been waiting behind it. Measured on three queued replies: recv delivered one and
// silently dropped the other two.
//
// With an explicit offset read the position is unambiguous and stateless on the
// server side, so the map below is the only state and it advances by exactly the
// frame that was returned. Bytes between frames (the newlines a line-delimited
// peer writes) are skipped by the trim in firstMCPMessage, and the offset advances
// over them too, so a resumed read starts at the next '{'.
func (s *Server) mcpRecvFrame(ctx context.Context, stmt directive.Statement, handle string, win termArgs) envelope.Slot {
	// ONE READER AT A TIME, FOR THE WHOLE READ (#183). The gate spans the poll loop
	// because that is where the duplication happens: two readers that both start
	// before the frame arrives both find it. It is held across the recursive call's
	// setup but NOT across the recursion itself, which re-enters here.
	//
	// ACQUIRED WITH A DOOR (issue #224). A mutex here meant a second recv on the same
	// handle could not leave when its own window expired: it waited out the first
	// caller's whole poll loop. The token is a one-slot channel so the waiter can
	// select against ctx.Done() and report its own deadline instead.
	reader := s.recvReader(handle)
	select {
	case <-reader:
	case <-ctx.Done():
		return noContentSaying(map[string]string{"Path": stmt.Path},
			"another reader on this channel is still inside its own window; this call gave up waiting for it")
	}
	defer func() { reader <- struct{}{} }()
	// PARKED FRAMES COME FIRST (issue #301). A `call` waiting for a different id read
	// them off the stream and the cursor has already moved past them; reading the
	// stream again would return the NEXT frame and lose these. Oldest first, which is
	// the order they arrived in.
	if slot, ok := s.popPendingFrame(handle); ok {
		return slot
	}
	// ONE BUDGET FOR THE WHOLE READ. The deadline is set once here and carried into the
	// poll loop below, so a slow peer costs extra iterations and nothing else.
	deadline := time.Now().Add(recvWindow(win))
	return s.mcpRecvFrameOnce(ctx, stmt, handle, win, deadline)
}

// mcpRecvFrameOnce is one frame, with the caller holding this handle's reader lock.
//
// EVERY FRAME IS DELIVERED, INCLUDING ONE THE PEER ADDRESSED TO US. A server-initiated
// request (sampling/createMessage, roots/list, elicitation/create) arrives here as an
// ordinary frame with an id, and the caller is the one who answers it — `call <addr>
// --send {"jsonrpc":"2.0","id":…,"result":…}` writes the answer back down the same
// channel. That is the difference between this surface and an extension ENDPOINT, which
// has no caller present to ask and therefore answers such a request with an error
// (ext_pump.go route); both are honest, and they are different audiences.
//
// IT USED TO RETURN A readAgain FLAG that no path ever set, with a comment saying a
// sub-MCP's sampling request had been "answered underneath". Nothing answered it, so
// the flag was always false and the loop that read it always stopped after one frame —
// the same behaviour this has now, described by a mechanism that did not exist.
func (s *Server) mcpRecvFrameOnce(ctx context.Context, stmt directive.Statement, handle string, win termArgs, deadline time.Time) envelope.Slot {
	from := s.recvCursor(handle)
	// A whole frame has to fit the window, or a single large reply could never be
	// delivered: the window is a cap on what one recv will consider, not a
	// statement about how long a frame may be.
	//
	// THE CALLER'S bytes_limit IS THE WINDOW (issue #229). This used to be the
	// constant defaultBytesLimit raised to minRecvWindow — a hard 1 MiB wall with no
	// knob — so an MCP server returning a base64 screenshot answered 413 forever: no
	// cursor could page inside a frame, and both `read --frame` and `call` went
	// through here. `minRecvWindow` is now a FLOOR, not the answer, and bytes_limit
	// is documented as having no upper bound because the caller is the party that
	// pays for what lands in its context.
	window := win.BytesLimit
	if !win.BytesLimitSet || window < minRecvWindow {
		window = minRecvWindow
	}
	// POLL, BECAUSE THE READ ITSELF DOES NOT WAIT FOR AN OFFSETTED WINDOW.
	//
	// shell_output's timeout is honoured only by its live-cursor mode; the
	// offset-addressed mode returns what is buffered right now, and nothing else. A
	// recv that asked once therefore answered "no complete frame yet" while the peer's
	// bytes were still in flight — and a caller had to guess how long to keep asking.
	// The retry loop is here, with a bound, so one recv means one frame rather than
	// one sample.
	//
	// THE BOUND IS THE CALLER'S WINDOW, not this file's constant.
	//
	// It used to be a hardcoded 2s, which made 204 unreadable: "nothing has arrived
	// yet" and "the peer is slow" were the same answer, and an MCP server over stdio
	// routinely takes longer than 2s for a tools/call that does real work. The caller
	// was told "no complete frame yet" while the reply was in flight, so the only way
	// to get it was to poll — and every poll is a whole assistant turn, which costs
	// ~1000× what the call does (issue #174).
	//
	// The peer-call path right next door already answers to the caller
	// (peerCallWindow); two waits in one file answering to different clocks was the
	// bug. Only the fallback differs from a peer call, and only because the verbs
	// differ: a caller that names no window gets the READ default (recvWindow), not
	// the peer default — fifteen seconds of silence is not what reading a channel
	// means, and it is not what this directive did before.
	//
	// DEADLINE ARRIVES AS A VALUE because a `call` may take several reads on ONE
	// window (every frame it skips is another read). Computing it here would give each
	// skipped frame a fresh window, so a peer that never answers the id would hold the
	// call open for frames × window.
	var doc map[string]any
	var body string
	// A LABELLED LOOP, because the deadline below ends the WAIT and not merely the
	// select: an unlabelled `break` there leaves the loop running, which reads the
	// channel one more time after the window has already run out.
polls:
	for {
		// THE WAKE IS TAKEN BEFORE THE READ, for the reason buffer.Wake states: a read
		// cannot see bytes written after it, and a wake captured after a write has
		// already closed the channel this loop would wait on. Before the capture the
		// bytes are in the read; after it they close the captured channel.
		//
		// IT USED TO SLEEP AND RE-READ instead, 40 times a second for the caller's whole
		// window — the same defect the `--until` wait had (term_until.go), on the other
		// path that answers with timeout=0. The signal already existed: the shell's output
		// buffer closes a channel on every write, which is what the cursor read has always
		// waited on.
		wake, _ := s.outputWake(handle)
		res, fail := s.callTool(ctx, "shell_output", argsOf(
			"shell_id", handle, "offset", float64(from),
			"max_bytes", float64(window), "timeout", float64(0), "strip_ansi", false))
		if fail != nil {
			return s.slotFromFailure(ctx, stmt, fail)
		}
		var ok bool
		doc, ok = toolResultMap(res)
		if !ok {
			return s.slotFromFailure(ctx, stmt, &toolFailure{code: CodeOperationFailed, msg: toolResultText(res)})
		}
		body = getString(doc, "output", "")
		if _, complete := firstMCPMessage(body); complete {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return s.slotFromFailure(ctx, stmt, &toolFailure{code: CodeOperationFailed, msg: ctx.Err().Error()})
		case <-wake:
		case <-time.After(time.Until(deadline)):
			break polls
		}
	}
	// rawLen, not len(body): the window's byte span is what the next read's offset
	// is measured in. len(body) counts the RENDERED string, which differs whenever
	// the reply was ANSI-stripped or escaped, so advancing by it lands mid-frame.
	// windowResult names this quantity raw_bytes for exactly this reason.
	rawLen := int64(getFloatAny(doc, "raw_bytes", 0))
	frame, complete := firstMCPMessage(body)
	total := int64(getFloatAny(doc, "total_bytes", 0))
	if !complete {
		// `has_more` says the channel holds bytes this window did not return, which
		// means a frame is longer than the window rather than absent. Reporting 204
		// there would be a lie the caller cannot act on; a 413 names the problem.
		if getBool(doc, "has_more", false) && total > from {
			return envelope.Slot{Code: 413, Headers: map[string]string{
				"Path": stmt.Path, "Error-Code": "frame_too_large",
				"Content-Range": envelope.UnsatisfiedRange(total),
			}, Body: fmt.Sprintf("a frame at offset %d is longer than the %d-byte window that this call asked "+
				"for.\nThe default window is %d bytes (the transport's own frame limit), so a frame above it "+
				"has to be requested: pass a larger `bytes_limit` on the call — there is no cursor that can page "+
				"inside one frame, and MCP has no chunking to retry with.",
				from, window, minRecvWindow)}
		}
		// THE EXPLANATION IS A HEADER, NOT A BODY (see noContentSaying). "no complete
		// frame yet" is true of a slow peer and of a peer whose bytes will never parse,
		// and only one of those is worth waiting on — so the quote of what was actually
		// in front of the scan is the load-bearing half of this reply, and it has to
		// reach the caller. A 204 body would have carried it while contradicting the
		// status line above it; Hint carries it with the status line intact.
		return noContentSaying(map[string]string{
			"Path":          stmt.Path,
			"Content-Range": envelope.ContentRange(from, from+rawLen-1, total),
		}, "no complete frame yet"+recvHint(win)+notAFrame(body))
	}
	start := from + int64(strings.Index(body, frame))
	end := start + int64(len(frame))
	// Advance past the frame, and past the whitespace that separated it from the
	// next one, so a resumed read starts on a value rather than on a newline.
	next := end
	for next < from+rawLen && int(next-from) < len(body) && strings.IndexByte(" \t\r\n", body[next-from]) >= 0 {
		next++
	}
	s.setRecvCursor(handle, next)
	// A NOTIFICATION READ HERE IS A NOTIFICATION DELIVERED, not only handed to the caller.
	//
	// THE PUMP IS NOT THE ONLY READER OF AN EXTENSION'S CHANNEL. A `call` waiting for an id
	// reads the same bytes through its own cursor, and so does `read --frame`; whichever one
	// consumes a notification is the only party that will ever see it, because the read
	// advanced past it. Until this, the pump's route() was the single caller of
	// publishExtEvent, so a peer that spoke while a call was in flight was heard by exactly
	// one caller and by no subscriber — the frame was parked for `read --frame` and dropped
	// from the event stream. Making the pump exist earlier would not have closed it: this
	// path does not go through the pump at all.
	s.publishReadNotification(ctx, handle, frame)

	return envelope.Slot{
		Code:    200,
		Headers: map[string]string{"Path": stmt.Path, "Content-Range": envelope.ContentRange(start, end-1, end)},
		Body:    frame,
	}
}

// publishReadNotification hands a frame this reader consumed to the main endpoint's
// subscribers, when it is a notification and the pump did not already do it.
//
// WHO PUBLISHES IS DECIDED BY WHO READ IT, and exactly one of them publishes:
//
//	a pump exists   its reader has its own cursor over the same buffer and sees every
//	                frame, so it publishes — publishing here as well would deliver the same
//	                notification twice, and a subscriber cannot tell a duplicate from the
//	                peer having said it again
//	no pump         nobody else is reading this channel, so this reader is the only party
//	                that saw the frame, and the frame is already behind the cursor
//
// The check is a moment rather than a transaction, and the race is bounded on one side: a
// pump that starts between the check and the publish registers its reader at the CURRENT
// end of the buffer, so it cannot see the frame this read already consumed. The worst case
// is a duplicate, never a second reader of the same bytes.
//
// A REPLY IS NOT AN EVENT. Only a frame with a method and no id is a notification; the
// same reader handles replies and server-initiated requests, and neither belongs on the
// subscriber's stream.
func (s *Server) publishReadNotification(ctx context.Context, handle, frame string) {
	if s.extEvents == nil || frame == "" {
		return
	}
	var env struct {
		ID     *json.RawMessage `json:"id"`
		Method string           `json:"method"`
		Params json.RawMessage  `json:"params"`
	}
	if err := json.Unmarshal([]byte(frame), &env); err != nil {
		return // a banner or a log line, not a message
	}
	if env.Method == "" || env.ID != nil {
		return
	}
	// THE PUMP, IF THERE IS ONE, OWNS THIS CHANNEL'S STREAM.
	if _, hasPump := s.extPumps.Load(handle); hasPump {
		return
	}
	// A CHANNEL NO EXTENSION OWNS IS NOT AN EXTENSION'S: a plain stdio peer started with
	// `open --argv` reads through the same path, and its frames have no extension to be
	// attributed to. NameOfShell answers "" for it, and publishing would invent a name.
	name := s.extNameOfShell(handle)
	if name == "" {
		return
	}
	s.publishExtEvent(ctx, name, env.Method, env.Params, nil)
}

// mcpAwaitReply waits for the frame that answers ONE id, and parks what it passes.
//
// THE WAIT IS FOR THE ID, NOT FOR THE NEXT FRAME (issue #301). It used to stop at the
// first frame, label it, and return it — so one stale reply in the channel made the
// next `call` answer the previous question with a 200. A 200 whose body is not what
// the caller asked about is worse than an error: the correct reply is still on the
// channel, and nothing tells the caller to go back for it. Replies arriving in
// completion order is correct JSON-RPC (issue #175); the answer is to keep reading.
//
// NOTHING IS DROPPED ON THE WAY. A skipped frame is a notification or another
// request's reply, and the cursor has already moved past it, so it is parked on
// recvPending for `read <channel> --frame`. The queue is also how a concurrent
// waiter gets its reply back: a frame can be skipped by a waiter that is after a
// later id, so every wait checks the queue for its own id before reading the stream.
//
// AND THE WINDOW IS ONE BUDGET for the whole wait, not one per skipped frame: a
// caller that named two seconds gets two seconds, however many foreign frames land.
func (s *Server) mcpAwaitReply(ctx context.Context, stmt directive.Statement, handle, id string, win termArgs, headers map[string]string) envelope.Slot {
	reader := s.recvReader(handle)
	select {
	case <-reader:
	case <-ctx.Done():
		return noContentSaying(headers,
			"another reader on this channel is still inside its own window; this call gave up waiting for the reply to id "+id)
	}
	defer func() { reader <- struct{}{} }()
	if slot, ok := s.takePendingFrame(handle, id); ok {
		return slot
	}
	deadline := time.Now().Add(peerCallWindow(win))
	skipped := 0
	for {
		slot := s.mcpRecvFrameOnce(ctx, stmt, handle, win, deadline)
		if slot.Code >= 400 || slot.Code == 204 {
			if skipped > 0 {
				// The recv's own reason (a banner, say) describes bytes the caller will
				// never see; what it needs to know is that the frames it passed are not
				// lost, and where they are.
				return noContentSaying(headers, fmt.Sprintf(
					"no frame for id %s within %s; %d parked frame(s) answer other ids, and `read %s --frame` hands them out",
					id, peerCallWindow(win), skipped, handle))
			}
			// A CALL THAT RAN OUT OF WINDOW IS NOT A CALL THAT SUCCEEDED WITH NOTHING IN IT.
			// Every one of these three callers is a `call` (the `recv` directive reads
			// through mcpRecvFrame, which keeps its own two-second default), so the answer
			// to "no reply arrived" is the one the peer door already gives: a 504 that
			// names the timeout. It used to be the read path's 204, which reaches the
			// caller as `TERM/1 200 OK` with an empty body — indistinguishable from a peer
			// that answered with nothing.
			callCtx, stopCall := context.WithDeadline(ctx, deadline)
			slot = namePeerTimeout(callCtx, slot)
			stopCall()
			return slot
		}
		if frameID(slot.Body) == id {
			return slot
		}
		s.enqueuePendingFrame(handle, slot)
		skipped++
	}
}

// frameID returns the id of a JSON-RPC frame as its own spelling, or "" when the frame
// carries none (a notification) or cannot be read.
//
// The raw text is compared rather than a decoded value on purpose: an id may be a
// string or a number, and `"1"` and `1` are different spellings of different ids. A
// comparison that normalised them would report a match for two frames the peer itself
// considers distinct.
func frameID(frame string) string {
	var env struct {
		ID *json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal([]byte(frame), &env); err != nil || env.ID == nil {
		return ""
	}
	return strings.TrimSpace(string(*env.ID))
}

// defaultRecvWindow is how long a recv waits when the caller named no window.
//
// TWO SECONDS: the read default, and what this directive has always used. Not the
// fifteen a peer call falls back to — the two verbs answer different questions. A peer
// call is a request/response, while a recv that finds nothing is a read that found
// nothing, and a silent channel is not a peer that is thinking.
const defaultRecvWindow = 2 * time.Second

// recvWindow is how long one recv waits for a frame.
//
// IT ASKS WHETHER THE CALLER SPOKE, for the reason peerCallWindow does: `timeout` has a
// default, so the value alone cannot tell "the caller asked for two seconds" from
// "nobody asked". A window the caller named is used as given, including one longer than
// any default here — capping it would be this server deciding how long the caller may
// wait, which is the decision the bug was made of (#174).
func recvWindow(win termArgs) time.Duration {
	if win.TimeoutSet && win.TimeoutSeconds > 0 {
		return time.Duration(win.TimeoutSeconds * float64(time.Second))
	}
	return defaultRecvWindow
}

// minRecvWindow is the smallest window a recv will read with.
//
// defaultBytesLimit is the tool's default for a READ, where a caller usually wants
// a screenful. A JSON-RPC frame is a different unit: an initialize result with
// instructions is routinely larger than that, and a window smaller than one frame
// makes it undeliverable.
//
// IT IS THE TRANSPORT'S FRAME LIMIT, NOT A NUMBER OF ITS OWN (issue #327). 1 MiB used
// to be the floor, and it was reachable: an MCP server returning a base64 screenshot
// or a large JSON document (4 MB happens on real servers) answered 413
// frame_too_large, and MCP has no chunking to retry with — the result was simply
// undeliverable. The transport already accepts an 8 MiB frame inbound (mcp/sse.go's
// readLimitedBody), so anything under that is a frame this instance can carry; a
// window smaller than the transport's own limit was this file disagreeing with it.
//
// IT IS STILL A BOUND. A peer that answers with something larger than 8 MiB is
// misbehaving, and 413 with the ceiling named is the right answer for it — silence
// would be worse, and there is no cursor that can page inside one frame.
const minRecvWindow = 8 << 20

// recvCursor and setRecvCursor keep one read position per channel.
//
// Keyed by handle without the server's own offset bookkeeping: two callers reading
// the same channel is a race the protocol does not describe, and serialising here
// means neither silently loses a frame to the other's window.
//
// recvReader returns the one-token gate that gives a handle one reader at a time,
// creating it on first use. The token is in the channel when the gate is free.
func (s *Server) recvReader(handle string) chan struct{} {
	if v, ok := s.recvReaders.Load(handle); ok {
		return v.(chan struct{})
	}
	tok := make(chan struct{}, 1)
	tok <- struct{}{}
	actual, _ := s.recvReaders.LoadOrStore(handle, tok)
	return actual.(chan struct{})
}

// lineToken returns the one-slot channel token that makes one channel's writes land as
// whole lines, creating it on first use.
//
// THE UNIT IS A LINE, not a write: `run` sends the text and the enter that ends it as
// two calls, and two runs interleaving there produce a stream no line reader can
// parse (issue #212). Callers hold this across both writes and release it before
// waiting for output.
//
// A TOKEN RATHER THAN A MUTEX: acquiring it can listen on the caller's ctx, and
// releasing it is a send, so there is no path that can return while holding it
// (AGENTS.md).
func (s *Server) lineToken(handle string) chan struct{} {
	if v, ok := s.lineTokens.Load(handle); ok {
		return v.(chan struct{})
	}
	tok := make(chan struct{}, 1)
	tok <- struct{}{}
	actual, _ := s.lineTokens.LoadOrStore(handle, tok)
	return actual.(chan struct{})
}

func (s *Server) recvCursor(handle string) int64 {
	v, ok := s.recvCursors.Load(handle)
	if !ok {
		return 0
	}
	n, _ := v.(int64)
	return n
}

// dropRecvCursor forgets a closed handle's read position and parked frames.
func (s *Server) dropRecvCursor(handle string) {
	s.recvCursors.Delete(handle)
	s.recvPending.Delete(handle)
	// The reader gate goes too: handles are minted monotonically, so a reopened
	// channel never reuses this key and the map would grow by one entry per channel
	// the process ever opened.
	s.recvReaders.Delete(handle)
}

func (s *Server) setRecvCursor(handle string, at int64) {
	s.recvCursors.Store(handle, at)
}

// frameQueue is the frames one handle has read past but not delivered.
//
// THE CURSOR AND THIS QUEUE ARE TWO HALVES OF ONE READ POSITION: the cursor says
// which byte the stream has been consumed to, and the queue says which frames that
// consumption passed over without giving to anyone. They are therefore touched under
// the same single-reader token (recvReaders), which is why a plain slice is enough
// and this type needs no lock of its own.
//
// Nothing is lost by skipping a frame: `read --frame` drains the queue oldest first,
// and a `call` looks here for its own id, which is how a reply skipped by a waiter
// after a later id finds its way back.
type frameQueue struct{ frames []envelope.Slot }

func (s *Server) pendingQueue(handle string) *frameQueue {
	if v, ok := s.recvPending.Load(handle); ok {
		return v.(*frameQueue)
	}
	q := &frameQueue{}
	actual, _ := s.recvPending.LoadOrStore(handle, q)
	return actual.(*frameQueue)
}

// enqueuePendingFrame parks a frame a `call` read while waiting for a different id.
func (s *Server) enqueuePendingFrame(handle string, slot envelope.Slot) {
	q := s.pendingQueue(handle)
	q.frames = append(q.frames, slot)
}

// parkFrame puts a frame the CALLER HAS ALREADY SEEN back on the handle's queue, so a
// receipt that points at `read <handle> --frame` points at something (issue #407).
//
// The wait consumed the frame and moved the cursor past it; parking it is the only way
// that sentence can be true. The reader gate is taken because the queue is half of one
// read position (see frameQueue) — and it is taken with the caller's ctx, never blocked on.
func (s *Server) parkFrame(ctx context.Context, handle string, slot envelope.Slot) {
	reader := s.recvReader(handle)
	select {
	case <-reader:
	case <-ctx.Done():
		return
	}
	defer func() { reader <- struct{}{} }()
	s.enqueuePendingFrame(handle, slot)
}

// popPendingFrame hands back the oldest parked frame, for `read --frame`.
func (s *Server) popPendingFrame(handle string) (envelope.Slot, bool) {
	v, ok := s.recvPending.Load(handle)
	if !ok {
		return envelope.Slot{}, false
	}
	q := v.(*frameQueue)
	if len(q.frames) == 0 {
		return envelope.Slot{}, false
	}
	slot := q.frames[0]
	q.frames = q.frames[1:]
	return slot, true
}

// takePendingFrame hands back the parked frame for ONE id, leaving the rest queued.
func (s *Server) takePendingFrame(handle, id string) (envelope.Slot, bool) {
	v, ok := s.recvPending.Load(handle)
	if !ok {
		return envelope.Slot{}, false
	}
	q := v.(*frameQueue)
	for i := range q.frames {
		if frameID(q.frames[i].Body) == id {
			slot := q.frames[i]
			q.frames = append(q.frames[:i], q.frames[i+1:]...)
			return slot, true
		}
	}
	return envelope.Slot{}, false
}

// notAFrame says what the buffer holds when nothing in it parsed as a value, so a
// caller can tell a peer that writes a banner from a peer that is merely slow.
//
// recvHint names the knob, because a caller told "not yet" has no way to learn that the
// wait was this server's choice rather than its own. Silent when the caller already
// named a window: it then knows how long it asked for, and repeating the number back
// adds nothing.
func recvHint(win termArgs) string {
	if win.TimeoutSet {
		return ""
	}
	return " (this recv waited " + recvWindow(win).String() + "; name `timeout` to wait longer)"
}

// "no complete frame yet" is the same sentence for both, and only one of them is
// worth waiting on. A caller that retries a banner retries for ever.
// notAFrame is the tail of the Hint on a 204 recv: what the scan saw instead of a
// frame. It is a header VALUE, so every branch below is one line by construction.
func notAFrame(body string) string {
	s := strings.TrimSpace(body)
	if s == "" {
		return ""
	}
	if s[0] == '{' || s[0] == '[' {
		// THE START OF A VALUE. If it is a complete value that simply is not a message,
		// saying so is the difference between "wait" and "this will never become a
		// frame": `[0]` is legal JSON, so a caller left with "not yet" would wait out
		// its whole window for bytes that already arrived (#184).
		if json.Valid([]byte(s)) && !isMCPMessage(s) {
			return " — these bytes are JSON, but not a JSON-RPC message (no `id` or `method`), so no frame was taken"
		}
		// Empty, or the start of a value that is simply not finished: the honest
		// "not yet", and nothing to explain.
		return ""
	}
	line := s
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	const limit = 160
	if len(line) > limit {
		line = line[:limit]
		// Never end the quote on half a character.
		for len(line) > 0 && !utf8.ValidString(line) {
			line = line[:len(line)-1]
		}
		line += "\u2026"
	}
	return " — the bytes in front are not a frame: " + strconv.Quote(line)
}

// firstMCPMessage returns the first complete JSON-RPC message in raw.
//
// It scans for a complete object or array rather than trusting a newline: a frame
// may be pretty-printed, and a line-delimited peer may still emit a value with
// embedded newlines inside a string.
//
// A STDIO PEER WRITES ITS OWN NOISE ONTO THE SAME STREAM, AND THAT NOISE CAN START
// WITH THE BYTE A FRAME STARTS WITH. Measured twice, on two unrelated servers:
// chrome-devtools-mcp announces itself with "[chrome-devtools-mcp] The connecting
// client did not negotiate the MCP roots capability…", and
// @modelcontextprotocol/server-filesystem with "…using allowed directories set from
// server args: [ 'C:\\tc' ]". A scan that trusted the first '[' in the buffer was
// then parsing the banner — for ever. The bytes were never missing; the parse
// started in the wrong place, and the caller was told "not yet" about a frame that
// had already arrived, with no way to act on it.
//
// SO EVERY CANDIDATE IS TRIED, in the order the buffer holds them, and the first one
// that is a MESSAGE wins. A candidate that is not JSON fails within its first byte or
// two, which is what keeps the scan cheap.
//
// IN BUFFER ORDER, NOT GROUPED BY OPENER. Trying every '{' before any '[' looks
// equivalent and is not: a batch array `[{...}]` starts with '[', so scanning '{'
// first would return the object INSIDE the batch as if it were the frame.
//
// AND A CANDIDATE HAS TO BE A MESSAGE, NOT MERELY JSON (#184). The criterion used to
// be "it parses", which is a different question and has an everyday wrong answer: a
// PowerShell error line reads `InputObject[0]: some text`, `[0]` is legal JSON, and a
// caller waiting for a reply was handed `[0]` with a 200 — a plausible wrong answer,
// which is worse than "not yet". The caller's own contract is the message: this verb
// parses ONE JSON-RPC FRAME, and `[0]` is not one.
func firstMCPMessage(raw string) (string, bool) {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '{' && raw[i] != '[' {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(raw[i:]))
		var value json.RawMessage
		err := dec.Decode(&value)
		if err == nil {
			if isMCPMessage(string(value)) {
				return strings.TrimSpace(string(value)), true
			}
			// A COMPLETE VALUE THAT IS NOT A MESSAGE IS SKIPPED, NOT RETURNED: the
			// caller asked for a frame, and ordinary output is allowed to hold JSON.
			continue
		}
		// THE ONE FAILURE THAT MEANS "WAIT" RATHER THAN "WRONG PLACE". The input
		// ending inside a value is a frame still arriving; anything else is a
		// candidate that was never a frame, so the scan moves on.
		//
		// Stopping here is also what bounds the cost. A partial 30 KB frame holds
		// hundreds of '{', and the poll loop would rescan the whole buffer for each
		// of them, every 25 ms, for the whole budget.
		if errors.Is(err, io.ErrUnexpectedEOF) || isSyntaxEOF(err) {
			return "", false
		}
	}
	return "", false
}

// isMCPMessage reports whether value has the shape of a JSON-RPC message: an object
// carrying `id` or `method`, or an array of such objects (the batch form the spec
// allows).
//
// THE SHAPE IS THE WHOLE TEST, and it is deliberately not "it parses": a caller that
// is handed a value it did not ask for cannot tell it from an answer. `id` OR `method`
// rather than both, because a notification carries only `method` and a reply only
// `id`. A missing `jsonrpc` field is NOT checked: JSON-RPC 1.0 has no such field, and
// refusing a peer over it would turn a working channel into an unreadable one.
func isMCPMessage(value string) bool {
	if isMessageObject(value) {
		return true
	}
	var batch []json.RawMessage
	if err := json.Unmarshal([]byte(value), &batch); err != nil {
		return false
	}
	for _, item := range batch {
		if !isMessageObject(string(item)) {
			return false
		}
	}
	return len(batch) > 0
}

// isMessageObject is isMCPMessage for the object form, which a batch is a list of.
func isMessageObject(value string) bool {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(value), &obj); err != nil || obj == nil {
		return false
	}
	if _, ok := obj["id"]; ok {
		return true
	}
	_, ok := obj["method"]
	return ok
}

// isSyntaxEOF reports whether a JSON decode failed only because the input ended.
func isSyntaxEOF(err error) bool {
	var syn *json.SyntaxError
	if errors.As(err, &syn) {
		return false
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// closedReadCursor and setClosedReadCursor keep one read position per CLOSED
// channel, which is where the default `read` of a persisted stream starts.
//
// A live channel's position lives in its ring-buffer reader; a closed one has no
// such reader, and a position that is not kept anywhere is a default read that
// replays the same bytes forever (#159 C1).
func (s *Server) closedReadCursor(key string) int64 {
	v, ok := s.closedReads.Load(key)
	if !ok {
		return 0
	}
	n, _ := v.(int64)
	return n
}

func (s *Server) setClosedReadCursor(key string, at int64) {
	s.closedReads.Store(key, at)
}
