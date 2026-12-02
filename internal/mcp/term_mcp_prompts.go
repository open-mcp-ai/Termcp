package mcp

// THE OTHER NAMED SURFACE AN MCP SERVER PUBLISHES.
//
// tools/list is what a caller drives; prompts/list is what a server offers to be
// READ — a template with arguments that expands into messages. Both are named
// entries, both answer in the same envelope, and both are reached the same way:
// `get <addr> tools` and `get <addr> prompts`, on an HTTP peer and on an extension's
// stdio channel alike.
//
// WHY A PROMPT IS `get` AND NOT `call`. A tool does something; a prompt is content
// the caller receives and then does its own thing with. `call` already means "invoke
// and give me the text it produced", and borrowing it here would make two different
// verbs look like one. `get` is this DSL's word for "read one entry back", which is
// exactly what prompts/get is.
//
// ARGUMENTS RIDE IN THE SAME POSITION A TOOL'S DO. `get <addr> prompts greet {"name":"x"}`
// splits the third word off the payload and decodes it as one object, with the same
// refusal a tool's arguments get when a `$` is spliced into them: they are sent to the
// peer as written, so nothing here is substituted.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// promptEntry is one row of a peer's prompts/list answer.
type promptEntry struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Arguments   []promptArgument `json:"arguments"`
}

// promptArgument is what a prompt expects to be filled in, which is the whole of what
// a caller needs before asking for it: one required argument sent by guesswork is a
// round trip that ends in the peer's own error text.
type promptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

// parsePromptList reads a prompts/list answer.
//
// ONE PARSER FOR BOTH DOORS, for the reason parseToolList has one: the same server is
// reached over a socket and over a pipe, and a second parser is a second place for the
// shape to drift.
func parsePromptList(reply string) ([]promptEntry, bool) {
	var doc struct {
		Error  json.RawMessage `json:"error"`
		Result *struct {
			Prompts []promptEntry `json:"prompts"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(reply), &doc); err != nil || doc.Error != nil || doc.Result == nil {
		return nil, false
	}
	return doc.Result.Prompts, true
}

// renderPromptTable prints a peer's prompt table.
//
// ref IS HOW THE CALLER ADDRESSES THE PEER, spelled the way that peer is addressed
// (`sid mcp:1` or the channel handle), because the "next call" line is built from it:
// a table that ends by teaching an address the caller does not hold is worse than no
// line at all.
func renderPromptTable(stmt directive.Statement, prompts []promptEntry, addr, ref string) envelope.Slot {
	if len(prompts) == 0 {
		return envelope.Slot{Code: 200, Headers: map[string]string{"Path": stmt.Path},
			Body: "0 prompts. The peer answered prompts/list with an empty table."}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("%d prompt(s) on %s\n", len(prompts), addr))
	// PADDED LIKE THE TOOL TABLE, from the same reasoning: these two tables are read one
	// after the other from one server, and a column that lines up on one page and not the
	// next makes the second look like a different shape.
	width := 0
	for _, p := range prompts {
		if n := utf8.RuneCountInString(p.Name); n > width {
			width = n
		}
	}
	for _, p := range prompts {
		b.WriteString("  " + p.Name + strings.Repeat(" ", width-utf8.RuneCountInString(p.Name)))
		if desc := firstLineOf(p.Description); desc != "" {
			b.WriteString("  " + desc)
		}
		if args := promptArguments(p.Arguments); args != "" {
			b.WriteString("   arguments: " + args)
		}
		b.WriteString("\n      -> get " + ref + " prompts " + p.Name + "\n")
	}
	headers := map[string]string{
		"Path": stmt.Path,
		// THE HINT SHOWS SINGLE QUOTES, because that is the spelling that survives `get`'s
		// word splitting: a bare {"arg":"value"} arrives as {arg:value}. A hint that taught
		// the form which fails would be teaching a refusal.
		"Hint": "read one prompt: get " + ref + " prompts <name> — the peer expands it into " +
			"messages. A prompt that declares arguments takes them as one object in single quotes: get " +
			ref + " prompts <name> '{\"arg\":\"value\"}' (required ones are marked *)",
	}
	return envelope.Slot{Code: 200, Headers: headers, Body: b.String()}
}

// promptArguments renders the arguments line: which the peer wants, which it insists on.
func promptArguments(args []promptArgument) string {
	var parts []string
	for _, a := range args {
		s := a.Name
		if a.Required {
			s += "*"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

// promptGetRequest is the params of a prompts/get, assembled by both doors so the frame
// they send cannot differ in shape.
func promptGetRequest(name string, args map[string]any) map[string]any {
	params := map[string]any{"name": name}
	if len(args) > 0 {
		params["arguments"] = args
	}
	return params
}

// splitPromptGet reads the prompt name and its arguments off the words that followed
// the `prompts` subcommand, which is the same "first word, then one object" rule a tool
// call uses — the parsing is splitToolCallAt's, and only the refusal's noun differs.
//
// THE OBJECT NEEDS SINGLE QUOTES HERE, AND `call` DOES NOT. `call`'s payload is the
// verbatim rest of the line, so `call <peer> <tool> {"a":1}` arrives as written. `get`
// splits its words, and the word splitter treats `"` as grouping: a bare object arrives
// as `{a:1}`, which is not JSON. That is not a defect of the parser — the parser's job is
// to read the DSL, and the DSL's quotes are the DSL's — so the refusal names the spelling
// instead of leaving the caller to discover it.
func splitPromptGet(stmt directive.Statement, rest []string, shape string) (string, map[string]any, *envelope.Slot) {
	if len(rest) == 0 {
		return "", nil, ptrSlot(badRequest(stmt, "needs a prompt name: "+shape))
	}
	name, args, bad := splitToolCallAt(stmt, strings.Join(rest, " "), shape)
	if bad != nil {
		// splitToolCallAt's refusals say "tool", and this is not one, and badRequest has
		// appended the verb's generic example — `get a1f3:1 file app.log`, which reads a
		// FILE. Two lines below a prompt refusal, that is a second address to reconcile,
		// the same failure the peer refusal above avoids by not using badRequest. One
		// assignment each; a second parser would be a second place for the shape to drift.
		body := strings.Replace(bad.Body, "needs a tool name", "needs a prompt name", 1)
		body = strings.Replace(body, "A tool's arguments", "A prompt's arguments", 1)
		if i := strings.Index(body, "\nExample: "); i >= 0 {
			body = body[:i]
		}
		// THE BARE FORM, WHICH IS THE ONE EVERY CALLER WRITES FIRST. The example is built
		// from the shape's own address rather than from `name`, which is empty on exactly
		// this path — splitToolCallAt returned no name, which is why there is a refusal.
		if joined := strings.Join(rest, " "); strings.Contains(joined, "{") && !strings.Contains(joined, `"`) {
			body = "the arguments lost their quotes on the way here: `get` splits its words, so " + joined +
				" arrives as it is printed above. Write them in single quotes, which survive the split:\n  " +
				strings.Replace(shape, "[<json-args>]", `'{"arg":"value"}'`, 1)
		}
		return "", nil, ptrSlot(envelope.Slot{Code: bad.Code, Headers: bad.Headers, Body: body})
	}
	return name, args, nil
}

// renderPromptMessages renders a prompts/get answer as what the server wrote.
//
// THE ENVELOPE IS NOISE HERE, for the same reason it is for a tool result: a caller
// that asked for a prompt wanted the messages, not {"result":{"messages":[{"role":…,
// "content":{"type":"text","text":…}}]}}. The role is kept — a prompt's messages are a
// conversation, and an answer that dropped the speaker would be a wall of text with the
// turns silently glued together.
func renderPromptMessages(stmt directive.Statement, reply, ref string, win termArgs) (envelope.Slot, bool) {
	var doc struct {
		Error  json.RawMessage `json:"error"`
		Result *struct {
			Description string `json:"description"`
			Messages    []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(reply), &doc); err != nil || doc.Error != nil ||
		doc.Result == nil || doc.Result.Messages == nil {
		return envelope.Slot{}, false
	}

	var out []string
	if desc := strings.TrimSpace(doc.Result.Description); desc != "" {
		out = append(out, desc, "")
	}
	for _, m := range doc.Result.Messages {
		out = append(out, promptRole(m.Role)+":")
		for _, line := range promptContentText(m.Content) {
			out = append(out, "  "+line)
		}
	}
	body := strings.Join(out, "\n")

	// THE SAME RECEIPT THRESHOLD THE TOOL DOOR USES: a prompt that does not fit the
	// window the caller chose is named rather than truncated, and the frame that holds
	// it is still on the peer (HTTP) or on the channel (stdio).
	inlineLimit := win.BytesLimit
	if inlineLimit <= 0 {
		inlineLimit = defaultBytesLimit
	}
	if len(body) > inlineLimit {
		return envelope.Slot{Code: 200, Headers: map[string]string{
			"Path": stmt.Path, "Decoded-Bytes": fmt.Sprint(len(body)),
		}, Body: fmt.Sprintf("this prompt is %d bytes, over the %d-byte window this reply may carry.\n"+
			"The frame has the whole of it: %s", len(body), inlineLimit, ref)}, true
	}
	return envelope.Slot{Code: 200, Headers: map[string]string{"Path": stmt.Path}, Body: body}, true
}

// promptContentText reads one message's content, which the protocol allows as a single
// block or as an array of them.
func promptContentText(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var one struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
		Resource *struct {
			URI  string `json:"uri"`
			Text string `json:"text"`
		} `json:"resource"`
	}
	var many []json.RawMessage
	if err := json.Unmarshal(raw, &many); err == nil {
		var out []string
		for _, r := range many {
			out = append(out, promptContentText(r)...)
		}
		return out
	}
	if err := json.Unmarshal(raw, &one); err != nil {
		// A SHAPE THIS DOES NOT KNOW IS SHOWN AS IT ARRIVED, rather than dropped: the
		// caller can still read the peer's own JSON.
		return []string{strings.TrimSpace(string(raw))}
	}
	switch {
	case one.Text != "":
		return strings.Split(one.Text, "\n")
	case one.Resource != nil && one.Resource.Text != "":
		return strings.Split(one.Resource.Text, "\n")
	case one.Resource != nil:
		return []string{"[resource: " + orDash(one.Resource.URI) + "]"}
	case one.Data != "":
		return []string{fmt.Sprintf("[%s: %s, %d base64 chars]", orDash(one.Type), orDash(one.MimeType), len(one.Data))}
	default:
		return []string{"[" + orDash(one.Type) + "]"}
	}
}

// promptRole names a speaker. The protocol's two roles are spelled out rather than
// echoed, because a peer that sends an empty role would otherwise print a bare colon.
func promptRole(role string) string {
	switch strings.TrimSpace(role) {
	case "":
		return "message"
	case "assistant":
		return "assistant"
	case "user":
		return "user"
	default:
		return role
	}
}

// mcpPromptList answers `get <session> mcp:1 prompts`.
func (s *Server) mcpPromptList(ctx context.Context, stmt directive.Statement, h *jrpcHandle, win termArgs) envelope.Slot {
	waitCtx, cancel := context.WithTimeout(ctx, peerCallWindow(win))
	defer cancel()
	if err := s.jrpcReady(waitCtx, h); err != nil {
		return jrpcError(stmt, err)
	}
	reply, err := h.ch.Call(waitCtx, map[string]any{"jsonrpc": "2.0", "method": "prompts/list"})
	if err != nil {
		return jrpcError(stmt, err)
	}
	prompts, ok := parsePromptList(reply)
	if !ok {
		// A SHAPE THIS DOES NOT RECOGNISE IS SHOWN AS IT ARRIVED — the peer's own error
		// object included, which frameReply turns into a failing reply.
		return s.frameReply(ctx, stmt, h, reply, win)
	}
	return renderPromptTable(stmt, prompts, peerAddress(h.sessionID, h.kind, h.index),
		stmt.Target+" "+h.kind+":"+h.index)
}

// mcpPromptGet answers `get <session> mcp:1 prompts <name> [<json-args>]`.
func (s *Server) mcpPromptGet(ctx context.Context, stmt directive.Statement, h *jrpcHandle, win termArgs, rest []string) envelope.Slot {
	name, args, bad := splitPromptGet(stmt, rest, "get "+stmt.Target+" "+h.kind+":"+h.index+" prompts <name> [<json-args>]")
	if bad != nil {
		return *bad
	}
	waitCtx, cancel := context.WithTimeout(ctx, peerCallWindow(win))
	defer cancel()
	if err := s.jrpcReady(waitCtx, h); err != nil {
		return jrpcError(stmt, err)
	}
	reply, err := h.ch.Call(waitCtx, map[string]any{
		"jsonrpc": "2.0", "method": "prompts/get", "params": promptGetRequest(name, args),
	})
	if err != nil {
		return jrpcError(stmt, err)
	}
	ref := fmt.Sprintf("`read %s %s:%s --frame`", stmt.Target, h.kind, h.index)
	if slot, ok := renderPromptMessages(stmt, reply, ref, win); ok {
		return slot
	}
	return s.frameReply(ctx, stmt, h, reply, win)
}

// extStdioPromptList answers `get <extension stdio channel> prompts`.
func (s *Server) extStdioPromptList(ctx context.Context, stmt directive.Statement, handle string, win termArgs) envelope.Slot {
	cs, why := s.requireShell(handle)
	if why != nil {
		return s.slotFromFailure(ctx, stmt, failureFromResult(why))
	}
	reply, slot := s.extStdioAsk(ctx, stmt, cs, handle, "prompts/list", nil, win)
	if slot != nil {
		return *slot
	}
	prompts, ok := parsePromptList(reply)
	if !ok {
		if msg := frameErrorMessage(reply); msg != "" {
			return envelope.Slot{Code: 500, Headers: map[string]string{
				"Path": stmt.Path, "Error-Code": "peer_error",
			}, Body: "the extension answered with an error: " + msg}
		}
		return envelope.Slot{Code: 200, Headers: map[string]string{
			"Path": stmt.Path, "Hint": "this is not a prompts/list answer; `read " + handle + " --frame` shows the frames as they arrive",
		}, Body: reply}
	}
	return renderPromptTable(stmt, prompts, handle, handle)
}

// extStdioPromptGet answers `get <extension stdio channel> prompts <name> [<json-args>]`.
func (s *Server) extStdioPromptGet(ctx context.Context, stmt directive.Statement, handle string, win termArgs, rest []string) envelope.Slot {
	name, args, bad := splitPromptGet(stmt, rest, "get "+handle+" prompts <name> [<json-args>]")
	if bad != nil {
		return *bad
	}
	cs, why := s.requireShell(handle)
	if why != nil {
		return s.slotFromFailure(ctx, stmt, failureFromResult(why))
	}
	reply, slot := s.extStdioAsk(ctx, stmt, cs, handle, "prompts/get", promptGetRequest(name, args), win)
	if slot != nil {
		return *slot
	}
	if out, ok := renderPromptMessages(stmt, reply, "`read "+handle+" --frame`", win); ok {
		return out
	}
	if msg := frameErrorMessage(reply); msg != "" {
		return envelope.Slot{Code: 500, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": "peer_error",
		}, Body: "the extension answered with an error: " + msg}
	}
	return envelope.Slot{Code: 200, Headers: map[string]string{
		"Path": stmt.Path, "Hint": "this is not a prompts/get result; `read " + handle + " --frame` shows the frames as they arrive",
	}, Body: reply}
}
