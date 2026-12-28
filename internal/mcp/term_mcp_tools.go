package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// The mcp peer's TOOL surface: the half of the protocol a caller actually uses.
//
// `call <session> mcp:1 $FRAME` with args: {"FRAME": {…}} is the escape hatch and stays
// exactly as it was — a frame is a frame, and notifications, progress and sampling
// have no high-level spelling. (The frame is DATA: the spelling that wrote one INTO
// the line — `call <session> mcp:1 $1` quoted as JSON text — is refused by the parser,
// because the line is split into words before anything reads it.) But the overwhelming
// majority of what a caller sends a peer is "run this tool with these arguments", and
// making that a hand-written envelope costs tokens on every call and gets the shape
// wrong at least once (#159).
//
// So the door answers to a tool name too. The split is unambiguous by construction:
// a frame is a JSON OBJECT and therefore starts with '{', and a tool name never
// does. Nothing is guessed, and the escape hatch keeps working for every frame that
// is not a tool call.

// mcpToolCall builds the tools/call envelope for `call <session> mcp:1 <tool>` — the
// arguments being the object in args — and renders the answer as the TEXT the tool returned.
func (s *Server) mcpToolCall(ctx context.Context, stmt directive.Statement, h *jrpcHandle, payload string, win termArgs) envelope.Slot {
	name, args, bad := splitToolCall(stmt, payload)
	if bad != nil {
		return *bad
	}
	if err := s.jrpcReady(ctx, h); err != nil {
		return jrpcError(stmt, err)
	}
	// A FIRE-AND-FORGET TOOL CALL still goes through Call: the channel assigns the
	// id, and `--send` needs the frame written without waiting for its answer.
	frame := map[string]any{
		"jsonrpc": "2.0",
		"method":  "tools/call",
		"params":  map[string]any{"name": name, "arguments": args},
	}
	if boolFlag(stmt, "send") {
		if err := h.ch.Send(ctx, frame); err != nil {
			return jrpcError(stmt, err)
		}
		return envelope.Slot{Code: 202, Headers: map[string]string{"Path": stmt.Path},
			Body: "sent `" + name + "`; the answer arrives on `read " + peerAddress(h.sessionID, h.kind, h.index) + "`"}
	}
	reply, err := h.ch.Call(ctx, frame)
	if err != nil {
		return jrpcError(stmt, err)
	}
	captureReply(ctx, reply)
	if boolFlag(stmt, "json") {
		// --json is the escape hatch back to the frame: the content items, the
		// isError flag and any structuredContent the peer attached are all still
		// there, in the shape the peer sent them.
		return s.frameReply(ctx, stmt, h, reply, win)
	}
	return s.mcpResultText(ctx, stmt, h, reply, win)
}

// splitToolCall reads the tool name and its arguments out of the payload.
//
// The name is the first word and everything after it is the arguments object,
// verbatim: that is the only split that lets a JSON body containing spaces reach
// the parser intact, and it is the same "first word, then the rest" rule `create`
// and `edit` already use for their trailing value.
func splitToolCall(stmt directive.Statement, payload string) (string, map[string]any, *envelope.Slot) {
	return splitToolCallAt(stmt, payload, "call <session> mcp:<n> <tool>")
}

// splitToolCallAt is splitToolCall with the address spelling named by the caller, so a
// refusal teaches the line the caller actually has: an extension's stdio channel is
// called as `call <channel> <tool> {…}`, and answering that caller with the HTTP form's
// `mcp:<n>` address would send them looking for a peer that does not exist (issue #316).
func splitToolCallAt(stmt directive.Statement, payload, shape string) (string, map[string]any, *envelope.Slot) {
	payload = strings.TrimSpace(payload)
	name, rest := payload, ""
	if i := strings.IndexAny(payload, " \t\n"); i >= 0 {
		name, rest = payload[:i], strings.TrimSpace(payload[i+1:])
	}
	name = unquoteWord(name)
	if name == "" {
		return "", nil, ptrSlot(badRequest(stmt, "needs a tool name: "+shape))
	}
	args := map[string]any{}
	if rest != "" {
		// UseNumber for the same reason the frame path does (see parseJRPCFrame): these
		// arguments are forwarded to the peer, and a float64 round-trip rewrites an
		// 18-digit id into a different number. See also the `args`/`vars` route, which is
		// decoded by the MCP server before this code sees it.
		dec := json.NewDecoder(strings.NewReader(unquoteWord(rest)))
		dec.UseNumber()
		if err := dec.Decode(&args); err != nil {
			return "", nil, ptrSlot(badRequest(stmt, "the arguments are not a JSON object: "+err.Error()+
				"\nA tool's arguments are DATA, not text written into the line:\n"+
				"  call <session> mcp:<n> <tool>            with args: [{\"query\":\"error\"}]   the object IS the arguments\n"+
				"  call <session> mcp:<n> <tool> $ARGS      with args: {\"ARGS\": {…}}            one value, named"))
		}
	}
	return name, args, nil
}

// mcpResultText renders a tools/call answer as what the tool said.
//
// THE ENVELOPE IS NOISE HERE. A response is {"result":{"content":[{"type":"text",
// "text":"…"}],"isError":false}}, and every caller that asked for a tool's text had
// to walk that structure itself — in a shell, with no JSON parser. The text is the
// answer; the envelope is transport.
func (s *Server) mcpResultText(ctx context.Context, stmt directive.Statement, h *jrpcHandle, reply string, win termArgs) envelope.Slot {
	// A SHAPE THIS DOES NOT RECOGNISE IS SHOWN AS IT ARRIVED, not summarised. That
	// covers a peer error (frameReply turns it into a failing reply with its hints)
	// and any method whose result is not a tool result.
	where := "`read " + stmt.Target + " " + h.kind + ":" + h.index + " --frame`"
	if rec, ok := h.ch.LastAnswer(); ok {
		where = fmt.Sprintf("frame %d: `read %s %s:%s --at %d --raw --bytes %d`",
			rec.N, stmt.Target, h.kind, h.index, rec.N, len(rec.Data))
	}
	body, media, isError, ok := unpackToolResult(reply, where)
	if !ok {
		return s.frameReply(ctx, stmt, h, reply, win)
	}
	if isError {
		// A TOOL THAT REPORTED FAILURE DID NOT SUCCEED (issue #159). MCP carries that
		// in the result rather than in an error object, so a status-only caller read
		// 200 and concluded the work was done.
		//
		// THE ERROR TEXT COMES FROM THE PEER AND TERMCP DOES NOT CONTROL IT — a QQ session
		// answered `target "g" is not "group" or "user"` and stopped there, which names the
		// rule and not the values. What termcp does know is where the answer lives, so the
		// Hint is the schema of the very tool that just refused: one line, in the header,
		// before the error text a caller has already read.
		headers := map[string]string{"Path": stmt.Path, "Error-Code": "tool_error"}
		if hint := schemaHint(h.kind, h.sessionID, h.index, stmt.Args); hint != "" {
			headers["Hint"] = hint
		}
		return envelope.Slot{Code: 500, Headers: headers, Body: "ERROR: " + body}
	}
	// THE SAME THRESHOLD AS THE OTHER DOOR, and for the same reason (issue #204): this
	// was a second hardcoded 4096, so `call <peer> mcp:1 <tool> --bytes 32768` and
	// `call <peer> cdp:1 …` would have disagreed about whether the same frame fits.
	// A receipt is for "it does not fit the window the caller chose", not for "it is
	// bigger than a number this file picked".
	inlineLimit := win.BytesLimit
	if inlineLimit <= 0 {
		inlineLimit = defaultBytesLimit
	}
	if len(body) > inlineLimit {
		if rec, ok := h.ch.LastAnswer(); ok {
			return envelope.Slot{Code: 200, Headers: map[string]string{
				"Path": stmt.Path, "Frame": fmt.Sprint(rec.N),
				"Bytes": fmt.Sprint(len(rec.Data)), "Decoded-Bytes": fmt.Sprint(len(body)),
			}, Body: receiptBody(rec.N, body, len(rec.Data), inlineLimit, stmt, h)}
		}
	}
	// THE IMAGE ANSWERS TO THE CALLER'S TOTAL BUDGET, NOT THE SLOT'S TEXT WINDOW.
	// `--bytes` is documented as the window for one slot's TEXT (a frame, a page), and
	// an image block is not text: folding it into the text cost is what made a 10 KB
	// photo disappear behind the 8 KB default and put the caller back where this
	// started. Its cost is counted where every byte of the reply is counted —
	// applyTotalCap, against total_bytes_limit, which the caller can raise in one
	// argument when it does want the picture.
	return envelope.Slot{Code: 200, Headers: map[string]string{"Path": stmt.Path}, Body: body, Media: media}
}

// unpackToolResult renders a tools/call answer as the text the tool returned, plus the
// non-text blocks that text could only describe.
//
// WHAT THE MEDIA IS FOR: a picture a peer tool produced is bytes, and this function
// renders a string. Folding it into `[image: image/jpeg, 10.4 KB base64]` lost the
// picture for every caller whose client can show one; the folded line stays (a string
// door has nothing else), and the bytes travel beside it so a door that CAN deliver an
// image block does. The rule is the protocol's, not one server's: any tool result may
// carry a block whose payload is `data` instead of `text`.
//
// WHY `where` IS A PARAMETER: every string door renders text only, so the folded line
// has to carry the command that returns the bytes, or the caller is told a size and left
// with no next step. Each door knows its own escape (a peer keeps a frame log; a stdio
// extension's frames sit on the channel), so it supplies that sentence rather than this
// function guessing.
//
// ONE IMPLEMENTATION FOR EVERY PEER (issue #316): the HTTP form reaches the same server
// over a socket and the stdio form over a pipe, and a caller that switched transports
// must not find that "the text of the result" changed shape. ok is false when the frame
// is not a tool result at all — a peer error, a notification, any other method — and
// each caller then decides how to show it.
// toolBlock is one content item of a tools/call answer, as it arrives on the wire.
type toolBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
	// A RESOURCE BLOCK IS THE OTHER WAY A TOOL HANDS OUT CONTENT: inline
	// text, or a blob with a uri. Both used to fall into the `[resource]`
	// default, which named neither the file nor its bytes.
	Resource *struct {
		URI      string `json:"uri"`
		MimeType string `json:"mimeType"`
		Text     string `json:"text"`
		Blob     string `json:"blob"`
	} `json:"resource"`
}

// toolResultDoc is a tools/call answer: the content blocks and the isError flag.
type toolResultDoc struct {
	Error  json.RawMessage `json:"error"`
	Result *struct {
		IsError bool        `json:"isError"`
		Content []toolBlock `json:"content"`
	} `json:"result"`
}

// parseToolResult reads a reply as a tools/call answer, or reports that it is not one.
//
// TWO READERS ASK THIS QUESTION and they must agree about what a tool result is: the
// text door (unpackToolResult), which renders the blocks for a context, and the pipeline
// (pipeResultBytes), which writes ONE block's bytes to a file. A second JSON walk here
// would be a second definition of "a tool result", and the day the two disagreed a
// pipeline would write bytes for a frame the text door called unrecognised.
func parseToolResult(reply string) (*toolResultDoc, bool) {
	var doc toolResultDoc
	if err := json.Unmarshal([]byte(reply), &doc); err != nil || doc.Error != nil ||
		doc.Result == nil || doc.Result.Content == nil {
		return nil, false
	}
	return &doc, true
}

func unpackToolResult(reply, where string) (body string, media []envelope.Media, isError bool, ok bool) {
	doc, ok := parseToolResult(reply)
	if !ok {
		return "", nil, false, false
	}
	var parts []string
	for _, c := range doc.Result.Content {
		switch {
		case c.Type == "text" || c.Text != "":
			parts = append(parts, c.Text)
		case c.Data != "":
			// BASE64 IS NOT A PICTURE TO A STRING DOOR, so it is folded to a name rather
			// than inlined in the text — and named together with the read that returns it.
			// `[image: image/jpeg, 10.4 KB base64]` was the whole of what a caller got, and
			// `--json` (which the comment here used to offer) answers with this same folded
			// line: a size and a dead end. The bytes themselves ride in media, which is how
			// a client that renders image blocks gets the picture.
			media = append(media, envelope.Media{Type: c.Type, MIME: c.MimeType, Data: c.Data})
			parts = append(parts, fmt.Sprintf("[%s: %s, %d base64 chars — %s]",
				orDash(c.Type), orDash(c.MimeType), len(c.Data), where))
		case c.Resource != nil:
			// A RESOURCE IS NAMED, AND ITS INLINE TEXT IS KEPT. The uri is the part a
			// caller can act on (open it, ask again, cite it), and it was the part being
			// dropped: `[resource]` is true and useless. A blob stays in the frame log
			// like any other payload — this door renders text, and the pointer says where.
			res := c.Resource
			label := orDash(res.URI)
			if res.MimeType != "" {
				label += ", " + res.MimeType
			}
			if res.Text != "" {
				parts = append(parts, res.Text)
			}
			if res.Blob != "" {
				label += fmt.Sprintf(", %d base64 chars — %s", len(res.Blob), where)
			}
			parts = append(parts, "[resource: "+label+"]")
		default:
			parts = append(parts, "["+orDash(c.Type)+"]")
		}
	}
	return strings.Join(parts, "\n"), media, doc.Result.IsError, true
}

// mcpToolList answers `get <session> mcp:1 tools` — the peer's own table, read live.
//
// WHY IT IS READ RATHER THAN REMEMBERED: the same reason `cdp protocol` is. A cached
// table is a second truth, and it drifts the moment the peer is upgraded — the
// caller then fills in a parameter that no longer exists and reads the refusal as
// their own mistake. The peer publishes its own signature; this asks for it.
//
// AN ARGUMENT NAMES ONE TOOL and prints its full input schema. The list is compact
// on purpose (a name, one line, the required keys) because a full schema per tool is
// most of the context window and almost none of the decision.
func (s *Server) mcpToolList(ctx context.Context, stmt directive.Statement, h *jrpcHandle, win termArgs, tool string) envelope.Slot {
	waitCtx, cancel := context.WithTimeout(ctx, peerCallWindow(win))
	defer cancel()
	if err := s.jrpcReady(waitCtx, h); err != nil {
		return jrpcError(stmt, err)
	}
	reply, err := h.ch.Call(waitCtx, map[string]any{"jsonrpc": "2.0", "method": "tools/list"})
	if err != nil {
		return jrpcError(stmt, err)
	}
	tools, ok := parseToolList(reply)
	if !ok {
		return s.frameReply(ctx, stmt, h, reply, win)
	}
	addr := peerAddress(h.sessionID, h.kind, h.index)
	// THE FOURTH ARGUMENT IS THE SPELLING THE CALLER USED, not the resolved one.
	//
	// `stmt.Target` HAS ALREADY BEEN RESOLVED by the time this runs — `get ext:notes tools`
	// arrives here as `5b073f1a4cdd mcp:1` — so reading the spelling off the statement echoed
	// the volatile address back in every `->` line, from the very call that asked for the
	// stable one. `stableRef` reads the PATH instead, which is still what the caller typed.
	return renderToolTable(stmt, tools, addr, stableRef(stmt, addr), tool)
}

// toolEntry is one row of a peer's tools/list answer.
type toolEntry struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// parseToolList reads a tools/list answer.
//
// IT IS PARSED HERE RATHER THAN AT EACH DOOR because the answer is the same whichever
// transport carried it (issue #316): an HTTP peer and an extension's stdio channel run
// the same server, and a second parser would be a second place for the shape to drift.
func parseToolList(reply string) ([]toolEntry, bool) {
	var doc struct {
		Error  json.RawMessage `json:"error"`
		Result *struct {
			Tools []toolEntry `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(reply), &doc); err != nil || doc.Error != nil || doc.Result == nil {
		return nil, false
	}
	return doc.Result.Tools, true
}

// renderToolTable prints a peer's tool table, and one tool's full schema when a name is
// given.
//
// ref IS HOW THE CALLER ADDRESSES THE PEER, spelled the way that peer is addressed: `sid
// mcp:1` for an HTTP peer, the channel handle for an extension's stdio server. The
// "next call" lines are built from it, because a table that ends by teaching an address
// the caller cannot use is worse than no hint at all.
func renderToolTable(stmt directive.Statement, tools []toolEntry, addr, ref, tool string) envelope.Slot {
	if tool != "" {
		for _, t := range tools {
			if t.Name != tool {
				continue
			}
			var b strings.Builder
			b.WriteString(t.Name)
			if desc := firstLineOf(t.Description); desc != "" {
				b.WriteString(" — " + desc)
			}
			b.WriteString("\n\n")
			schema := strings.TrimSpace(string(t.InputSchema))
			if schema == "" || schema == "null" {
				schema = "{}"
			}
			b.WriteString(indentJSON(schema))
			b.WriteString("\n\ncall " + ref + " " + t.Name + "   with args:[{…}]")
			return envelope.Slot{Code: 200, Headers: map[string]string{"Path": stmt.Path}, Body: b.String()}
		}
		var names []string
		for _, t := range tools {
			names = append(names, t.Name)
		}
		// TOOL_NOT_FOUND names the collection: the peer's tool table (dogfood round 12,
		// wrong 4).
		return envelope.Slot{Code: 404, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": CodeToolNotFound,
		}, Body: "no tool named " + tool + " on " + addr + ". It lists: " + strings.Join(names, ", ")}
	}

	if len(tools) == 0 {
		return envelope.Slot{Code: 200, Headers: map[string]string{"Path": stmt.Path},
			Body: "0 tools. The peer answered tools/list with an empty table."}
	}
	width := 0
	for _, t := range tools {
		if n := utf8.RuneCountInString(t.Name); n > width {
			width = n
		}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("%d tool(s) on %s\n", len(tools), addr))
	for _, t := range tools {
		b.WriteString("  " + t.Name + strings.Repeat(" ", width-utf8.RuneCountInString(t.Name)))
		if desc := firstLineOf(t.Description); desc != "" {
			b.WriteString("  " + desc)
		}
		if req := requiredKeys(t.InputSchema); len(req) > 0 {
			b.WriteString("   required: " + strings.Join(req, ", "))
		}
		// THE EXPAND COMMAND BELONGS TO ITS OWN ROW. A caller that has just read a name it
		// wants must not assemble `get <peer> tools <name>` from a legend at the bottom — it
		// copies the line under the tool. One extra line per tool is the price, and the
		// alternative is the loop a real session measured: list, guess, 400, re-list.
		b.WriteString("\n      -> get " + ref + " tools " + t.Name + "\n")
	}
	// THE GUIDANCE IS A HEADER, NOT THE LAST TWO LINES OF THE BODY. Headers render above
	// the body, so they are read first — and, the case that matters here, they survive a
	// window that cuts the table off: a trailing legend disappears exactly when the list is
	// long enough to need it.
	//
	// IT NAMES THE SECOND TABLE. A peer publishes tools AND prompts, and `ls ext` can only
	// ever show the first — so a caller that stops at this page never types `prompts` and
	// never learns the server also offers text to READ. The sentence costs one clause.
	headers := map[string]string{
		"Path": stmt.Path,
		"Hint": "schema of one tool: get " + ref + " tools <name> (types, enums, required); " +
			"call one: call " + ref + " <tool> with args:[{…}]. A server may also publish a second " +
			"table to READ: get " + ref + " prompts. Descriptions below are the first line only — " +
			"a trailing … means it is longer, and the schema has the rest",
	}
	return envelope.Slot{Code: 200, Headers: headers, Body: b.String()}
}

// requiredKeys reads the `required` array out of a tool's input schema, which is the
// one part of the schema a caller needs before the first call.
func requiredKeys(schema json.RawMessage) []string {
	var doc struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(schema, &doc); err != nil {
		return nil
	}
	return doc.Required
}

// firstLine flattens a description to the sentence a list row can hold: peers often
// ship several paragraphs, and a table of them is unreadable.
func firstLineOf(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if utf8.RuneCountInString(s) > 100 {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:97])) + "…"
	}
	return s
}

// indentJSON pretty-prints a schema for a reply that a human reads. A schema that
// does not parse is passed through: showing the peer's own bytes beats showing
// nothing.
func indentJSON(raw string) string {
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(raw), "  ", "  "); err != nil {
		return "  " + raw
	}
	return "  " + buf.String()
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "?"
	}
	return s
}

// schemaHint is the "then what" for a tool that refused: the command that prints the schema
// of that tool, spelled out so it can be pasted.
//
// It is a function of the ADDRESS and the call's words, not of the failure: the peer's error
// text is not ours to parse (it may be prose in any language), while the address and the
// tool name are exactly what termcp assembled to make the call.
func schemaHint(kind, sessionID, index string, args []string) string {
	if kind != "mcp" || sessionID == "" || index == "" || len(args) == 0 || args[0] == "" {
		return ""
	}
	return "the schema of this tool (types, enums, required): get " +
		sessionID + " mcp:" + index + " tools " + args[0]
}
