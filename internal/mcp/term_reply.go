package mcp

import (
	"fmt"
	"strings"

	"github.com/open-mcp-ai/termcp/mcp"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// The total byte cap has already been applied by Term, because it is a property
// of the reply rather than of one slot.
//
// In the structured-only mode the text content is omitted rather than sent empty:
// a JSON client reads structuredContent and one empty string is noise, while a
// client that renders text has already asked for something the caller declined to
// pay for. The tool result stays valid either way — content is allowed to be
// empty, and every field the caller needs is in structuredContent.
func toolResult(reply envelope.Reply) *mcp.CallToolResult {
	result := mcp.NewToolResultText(reply.Text())
	if reply.NoText {
		// A structured-only caller gets NO text content. `content` is allowed to be
		// empty in the tool-result schema, and leaving the rendering in would bill the
		// duplicate the caller explicitly declined.
		//
		// AN EMPTY LIST, NOT nil. The schema says `content` is an array, and a nil slice
		// marshals to `null`: a client validating the result against the schema refuses
		// the whole call with "expected array, received null", so the combination this
		// server documents as legal (content:false + structured_content:true) answered
		// nothing a client would accept. Empty is the shape that says "no text" instead
		// of "no result".
		result.Content = []mcp.Content{}
	}
	// AN IMAGE IS NOT A DUPLICATE OF THE TEXT, so it survives `content:false` too: the
	// rendered body folded it into one line, which is the only thing the caller declined.
	for _, slot := range reply.Slots {
		for _, m := range slot.Media {
			result.Content = append(result.Content, mcp.NewTypedContent(m.Type, m.MIME, m.Data))
		}
	}
	result.IsError = reply.IsError()
	/* The JSON twin is built only when it was asked for. Structured() renders every
	   slot a second time, and on a large reply that render is the cost the default
	   exists to avoid — cheaper to skip than to build and drop. */
	if reply.StructuredContent {
		structured := reply.Structured()
		if len(structured) == 1 {
			result.StructuredContent = structured[0]
		} else {
			// structuredContent must be a JSON object. A batch is several slots, so
			// it is wrapped rather than sent as a bare array, which clients reject
			// against the object-shaped result schema.
			result.StructuredContent = map[string]any{"slots": structured}
		}
	}
	return result
}

// applyTotalCap truncates the tail of the reply to the caller's total budget.
//
// A slot that crosses the cap is cut to exactly what fits and reports 206 with a
// Content-Range describing what it DID return; every slot after it is reduced to
// its headers. That is the same "fold, never drop" rule the per-slot windows use:
// the bytes are still in the log, and the range says where to continue.
func (t termReply) applyTotalCap(slots []envelope.Slot) []envelope.Slot {
	total := 0
	for i, slot := range slots {
		if total >= t.win.TotalBytesLimit {
			// AN EMPTY 206 IS NOT AN ANSWER. The statement RAN — this runs after
			// execution — and its output was withheld because the reply had already
			// spent the caller's total. The old reply was a slot with headers, code
			// 206 and no body, which is what "this statement had nothing to say" looks
			// like; the caller had no way to tell that a statement it asked for had
			// produced output it never saw.
			slot.Body = ""
			if slot.Code < 400 {
				slot.Code = 206
			}
			if slot.Headers == nil {
				slot.Headers = map[string]string{}
			}
			slot.Headers["Dropped"] = fmt.Sprintf(
				"this statement ran and its output was withheld: the reply had spent total_bytes_limit (%d). Run it alone, or raise total_bytes_limit",
				t.win.TotalBytesLimit)
			slots[i] = slot
			continue
		}
		remaining := t.win.TotalBytesLimit - total
		// MEDIA COUNTS TOWARD THE SAME BUDGET, AND GOES FIRST. base64 is context a
		// client renders, so a picture that slipped past total_bytes_limit would make
		// the cap advisory (issue #204 in the other direction). The bytes are not lost:
		// the folded line in the body names the frame they are in.
		//
		// AND GOING IS ANNOUNCED (issue #363). Dropping it was silent, so the caller saw
		// exactly what a client that cannot render image blocks sees — the same folded
		// line — and had no way to learn that the picture existed and that one number
		// would deliver it. `qq_read_image` promises a native ImageContent, and under the
		// default 32768 that promise was false for every real photograph: the tool could
		// only ever return icons.
		var withheld []envelope.Media
		if need := envelope.MediaBytes(slot.Media); need > remaining {
			withheld = slot.Media
			slot.Media = nil
		}
		total += envelope.MediaBytes(slot.Media)
		remaining = t.win.TotalBytesLimit - total
		if len(slot.Body) > remaining {
			// Cut, don't just truncate: Content-Range has to describe the bytes the
			// body still carries, or the caller's next read starts past the gap.
			slot = slot.Cut(remaining)
			if slot.Code < 400 {
				slot.Code = 206
			}
		}
		if len(withheld) > 0 {
			slot = withWithheldMedia(slot, withheld, t.win.TotalBytesLimit)
		}
		total += len(slot.Body)
		slots[i] = slot
	}
	return slots
}

// termSlotResult wraps one slot as a tool result.
func termSlotResult(slot envelope.Slot) *mcp.CallToolResult {
	return toolResult(envelope.Reply{Slots: []envelope.Slot{slot}})
}

// withWithheldMedia says that the cap took a picture, and what number would have kept it.
//
// TWO PLACES, BECAUSE THEY ANSWER DIFFERENT QUESTIONS. The header is the machine-readable
// fact — which media, how big, which limit, what to pass — and it survives whatever
// happens to the body. The body's own folded line is where a caller looks first, and its
// advice (`read … --raw --bytes N`) returns base64 TEXT: a caller that follows it still
// has no picture, so the tail is rewritten to name the budget instead (issue #363's
// second half).
//
// THE NUMBERS ARE THE ONES THE CALLER NEEDS, not a restatement of the failure: the media
// plus the body it arrived with is what has to fit, and "or more" is there because an
// earlier slot in the same reply may have spent part of the budget too.
func withWithheldMedia(slot envelope.Slot, withheld []envelope.Media, limit int) envelope.Slot {
	need := envelope.MediaBytes(withheld)
	needed := need + len(slot.Body)
	kinds := mediaKinds(withheld)
	if slot.Headers == nil {
		slot.Headers = map[string]string{}
	}
	slot.Headers["Media"] = fmt.Sprintf(
		"this reply carried %s (%d base64 chars); it did not fit total_bytes_limit (%d). Re-run with total_bytes_limit=%d or more to receive it",
		kinds, need, limit, needed)
	slot.Body = rewriteMediaAdvice(slot.Body, withheld, limit, needed)
	return slot
}

// mediaKinds names what was dropped the way a caller would say it: `an image/gif block`,
// `2 blocks (image/gif, audio/wav)`.
func mediaKinds(withheld []envelope.Media) string {
	seen := make([]string, 0, len(withheld))
	for _, m := range withheld {
		kind := m.MIME
		if strings.TrimSpace(kind) == "" {
			kind = orDash(m.Type)
		}
		dup := false
		for _, s := range seen {
			if s == kind {
				dup = true
			}
		}
		if !dup {
			seen = append(seen, kind)
		}
	}
	if len(seen) == 1 {
		return "an " + seen[0] + " block"
	}
	return fmt.Sprintf("%d blocks (%s)", len(withheld), strings.Join(seen, ", "))
}

// rewriteMediaAdvice replaces the tail of a folded media line — everything after the dash,
// which is ADVICE — with the door that actually leads to the picture.
//
// The prefix is matched exactly as `unpackToolResult` wrote it (type, mime, byte count),
// so this can only ever touch the line describing the media that was dropped.
func rewriteMediaAdvice(body string, withheld []envelope.Media, limit, needed int) string {
	lines := strings.Split(body, "\n")
	for _, m := range withheld {
		prefix := fmt.Sprintf("[%s: %s, %d base64 chars — ", orDash(m.Type), orDash(m.MIME), len(m.Data))
		for i, line := range lines {
			if strings.HasPrefix(line, prefix) {
				lines[i] = fmt.Sprintf("%swithheld: it did not fit total_bytes_limit (%d); re-run with total_bytes_limit=%d or more]",
					prefix, limit, needed)
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}
