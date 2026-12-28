package mcp

// `call … | write …` — a TOOL's bytes, written without entering the context.
//
// THE THIRD PAIRING in the table (after `read | write` and `connect | notify`) and the
// only one that is not a copy: the left side produces a tool RESULT — an MCP answer made
// of content blocks — and the right side is still the copy pipeline's own sink. That is
// the whole design: one sink, one whitelist, one review gate. `write <session> file
// <path>` means the same thing after `call` as it does after `read`.
//
// WHY IT EXISTS. A screenshot, a DOM dump, a page of JSON from an extension is bytes the
// caller almost never reads; without this pair the only way to keep them was to put them
// in the context first and write them out again. Here the context receives a summary —
// bytes, type, destination — and the answer's bytes go into the file.

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// replyCaptureKey marks a context whose `call` is the left half of a pipeline: the raw
// answer is the bytes the sink will take. It rides in the context rather than in a return
// value because the answer is produced several frames deep — inside the peer reader, the
// HTTP client and the stdio extension path — and every one of them already threads this
// context.
type replyCaptureKey struct{}

// withReplyCapture returns a context that records the tool answer into `into`.
func withReplyCapture(ctx context.Context, into *string) context.Context {
	return context.WithValue(ctx, replyCaptureKey{}, into)
}

// captureReply records one answer when this call is piped, and does nothing otherwise.
//
// IT IS CALLED BESIDE THE RENDERING, not instead of it: the rendered slot is what a
// write that does not happen falls back to, so both halves of the call have to be
// computed either way.
func captureReply(ctx context.Context, reply string) {
	if p, ok := ctx.Value(replyCaptureKey{}).(*string); ok && p != nil {
		*p = reply
	}
}

// pipeCallWrite runs `call <peer> <tool> [args…] | write <session> file <path>`.
//
// THE CALL IS ANSWERED EXACTLY AS A CALL ALONE IS, and only then does the write happen:
// a call that failed, timed out, or went to `--send` has no answer to write and returns
// its own reply. When the write does not happen — refused by the policy, or an answer
// with nothing a file can hold — what `call` alone would have answered comes back with
// the reason named, so the bytes are still one `read <peer> --frame` away instead of
// gone.
// ponytail: the write is SYNCHRONOUS, because a tool answer is one frame (the pump caps
// it at 8 MiB). If a peer ever streams answers larger than a request should hold, this
// becomes a background task the way `read … | write …` already is.
func (s *Server) pipeCallWrite(ctx context.Context, stmt directive.Statement, win termArgs) []envelope.Slot {
	if bad := pipeFileSink(stmt); bad != nil {
		return []envelope.Slot{*bad}
	}
	if boolFlag(stmt, "send") {
		return []envelope.Slot{badRequest(stmt,
			"`call … --send | write …` cannot work: --send writes the request and returns, so there is no "+
				"answer for the file to hold.\nDrop --send (the call then waits and the file gets the "+
				"answer), or drop the `| write …` and read the answer with `read <peer> --frame`.")}
	}

	var reply string
	slots := s.peerChannel(withReplyCapture(ctx, &reply), stmt, win, "call", nil)
	if len(slots) != 1 || slots[0].Code != 200 {
		return slots
	}
	// THE ANSWER TO A WRITE THAT DID NOT HAPPEN: the call's own reply, with the reason
	// on the first line. The content is not lost — that is the point — so nothing here
	// pretends the file was written.
	note := func(reason string) []envelope.Slot {
		slot := slots[0]
		slot.Body = reason + "\n" + slot.Body
		return []envelope.Slot{slot}
	}
	if strings.TrimSpace(reply) == "" {
		return note("the pipeline wrote nothing: the left side answered a frame, not a tool result — " +
			"`call <peer> <tool> [args…]` is the form that answers one.")
	}
	data, mime, reason := pipeReplyBytes(stmt, reply)
	if reason != "" {
		return note(reason)
	}

	// THE SINK IS THE ORDINARY `file_write`, through the ordinary admission path: the
	// path whitelist, the session's capabilities and the review gate all see a plain file
	// write, because that is what this is. A write a human must approve is queued WITH
	// its bytes in the payload, so approving it later lands the file — no replay code,
	// and no second permission model to keep in step with the first.
	dst := stmt.Pipe
	mode, payload := "raw", string(data)
	if !utf8.Valid(data) {
		// JSON carries text, and a Go string that is not valid UTF-8 does not survive the
		// round trip: `hex` is how the file door already transports arbitrary bytes.
		mode, payload = "hex", hex.EncodeToString(data)
	}
	res, fail := s.callTool(ctx, "file_write", argsOf(
		"session_id", dst.Target,
		"remote_path", dst.Key,
		"data", payload,
		"mode", mode,
	))
	if res != nil {
		if held := reviewPendingFrom(res); held != nil {
			return []envelope.Slot{held.slot(stmt.Path)}
		}
	}
	if fail != nil {
		return note("the write did not happen: " + fail.msg)
	}

	n := len(data)
	if doc, ok := toolResultMap(res); ok {
		if v, ok := doc["bytes_written"].(float64); ok {
			n = int(v)
		}
	}
	summary := fmt.Sprintf("wrote %d bytes to %s file %s", n, dst.Target, dst.Key)
	if mime != "" {
		summary += " (" + mime + ")"
	}
	if pv := textPreview(data, mime); pv != "" {
		summary += "\n" + pv
	}
	return []envelope.Slot{{
		Code:    200,
		Headers: map[string]string{"Path": stmt.Path, "Bytes": strconv.Itoa(n)},
		Body:    summary,
	}}
}

// pipeReplyBytes is what `call … | write …` writes: the bytes of ONE content block.
//
// ONE BLOCK, NOT THE RENDERED TEXT. The text door folds an image block into
// `[image: image/png, 812 base64 chars — …]`, and a pipeline that wrote that string into
// a .png would be a file that reports success and does not open. So a `data` block is
// base64-DECODED here, and a text block is its own text. `--json` is the caller saying
// they want the envelope on the wire instead, verbatim.
//
// MORE THAN ONE BLOCK IS NAMED, NOT GUESSED AT: which of two blocks the file was meant to
// hold is not a question the bytes can answer.
//
// `reason` is "" when `data` is what to write, and a sentence otherwise — the answer
// exists, and this says why no file got it.
func pipeReplyBytes(stmt directive.Statement, reply string) (data []byte, mime, reason string) {
	if boolFlag(stmt, "json") {
		return []byte(reply), "application/json", ""
	}
	doc, ok := parseToolResult(reply)
	if !ok {
		if msg := frameErrorMessage(reply); msg != "" {
			return nil, "", "the pipeline wrote nothing: the peer answered with an error: " + msg
		}
		return nil, "", "the pipeline wrote nothing: the answer is not a tool result, so there are no bytes " +
			"to write. Add --json to the call to write the raw frame instead."
	}
	if doc.Result.IsError {
		return nil, "", "the pipeline wrote nothing: the tool reported an error"
	}
	blocks := doc.Result.Content
	if len(blocks) == 0 {
		return nil, "", "the pipeline wrote nothing: the tool answered with no content blocks"
	}
	if len(blocks) > 1 {
		return nil, "", fmt.Sprintf("the pipeline wrote nothing: the tool answered with %d content blocks "+
			"(%s), and `| write` puts ONE block's bytes in one file — which of them the file was meant to hold "+
			"is not a question these bytes can answer. Add --json to the call to write the whole answer as "+
			"JSON: every block is in it.", len(blocks), blockKinds(blocks))
	}
	c := blocks[0]
	decode := func(b64, what string) ([]byte, bool) {
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			reason = "the pipeline wrote nothing: " + what + " is not base64 that decodes: " + err.Error()
			return nil, false
		}
		return raw, true
	}
	switch {
	case c.Type == "text" || c.Text != "":
		if c.MimeType != "" {
			return []byte(c.Text), c.MimeType, ""
		}
		return []byte(c.Text), "text/plain; charset=utf-8", ""
	case c.Data != "":
		raw, ok := decode(c.Data, "the "+orDash(c.Type)+" block")
		if !ok {
			return nil, "", reason
		}
		return raw, c.MimeType, ""
	case c.Resource != nil && c.Resource.Text != "":
		return []byte(c.Resource.Text), c.Resource.MimeType, ""
	case c.Resource != nil && c.Resource.Blob != "":
		raw, ok := decode(c.Resource.Blob, "the resource blob")
		if !ok {
			return nil, "", reason
		}
		return raw, c.Resource.MimeType, ""
	case c.Resource != nil:
		return nil, "", "the pipeline wrote nothing: the tool's one block is a resource that carries a uri (" +
			orDash(c.Resource.URI) + ") and no bytes. Ask the peer for the resource itself, or add --json to " +
			"write the answer that names it."
	}
	return nil, "", "the pipeline wrote nothing: the tool's one block carries no bytes (" +
		orDash(c.Type) + ")"
}

// blockKinds names the blocks of an answer for a refusal: "text, image/png".
func blockKinds(blocks []toolBlock) string {
	out := make([]string, 0, len(blocks))
	for _, c := range blocks {
		switch {
		case c.Type == "text" || c.Text != "":
			out = append(out, "text")
		case c.Data != "":
			out = append(out, orDash(c.Type)+" "+orDash(c.MimeType))
		case c.Resource != nil:
			out = append(out, "resource")
		default:
			out = append(out, orDash(c.Type))
		}
	}
	return strings.Join(out, ", ")
}

// textPreview is the one line of a text answer that says what was written — enough to
// tell a DOM dump from an error page, and never the whole thing.
func textPreview(data []byte, mime string) string {
	if !strings.HasPrefix(mime, "text/") {
		return ""
	}
	line := firstLineOf(string(data))
	if r := []rune(line); len(r) > 200 {
		line = string(r[:200]) + "…"
	}
	return line
}
