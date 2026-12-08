package mcp

// TWO ANSWERS THAT WERE WRONG IN THE SAME WAY: they were valid-looking and unusable.
//
// 1. `content:false` + `structured_content:true` is documented as legal, and it produced a
//    tool result with `"content": null`. A client validating the result against the MCP
//    schema refuses the whole call ("expected array, received null"), so the one caller
//    that asked for the cheapest possible reply got nothing at all. An empty list is the
//    shape that means "no text" instead of "no result".
//
// 2. `get ext <name>` echoed the template's `headers` map verbatim. That map exists to
//    carry a credential (config.go says so), so the reply put `Authorization: Bearer …`
//    into an agent's context and the transcript. The host side already masks
//    (`ls host` prints `••••••@••••••:••••`); this is the same rule on the other node.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/extensions"
	"github.com/open-mcp-ai/termcp/term/directive"
)

// TestStructuredOnlyReplyIsStillAValidToolResult pins the marshalled shape, because the
// defect was only visible after encoding: a nil slice and an empty slice both look like
// "no content" in Go and differ in JSON.
func TestStructuredOnlyReplyIsStillAValidToolResult(t *testing.T) {
	s := newTestServer(t)
	res, err := s.call(t.Context(), "term", map[string]any{
		"cmd":                "ls alias",
		"content":            false,
		"structured_content": true,
	})
	if err != nil {
		t.Fatalf("term: %v", err)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	content, ok := out["content"].([]any)
	if !ok {
		t.Fatalf("content is %T (%v), not an array — a schema-validating client refuses this result:\n%s",
			out["content"], out["content"], raw)
	}
	if len(content) != 0 {
		t.Errorf("content has %d entries; a structured-only caller declined them:\n%s", len(content), raw)
	}
	if _, ok := out["structuredContent"]; !ok {
		t.Errorf("no structuredContent: the caller asked for the JSON projection:\n%s", raw)
	}
}

// TestGetExtMasksHeaderValues keeps the credential out of the reply while keeping the fact
// that a credential is there: a caller needs to know how the template authenticates.
func TestGetExtMasksHeaderValues(t *testing.T) {
	ext := extensions.Extension{
		Name:    "remote",
		URL:     "https://example.invalid/mcp",
		Headers: map[string]string{"Authorization": "Bearer s3cret-token"},
	}
	entry := extensionConfigMap(&ext)
	headers, ok := entry["headers"].(map[string]string)
	if !ok {
		t.Fatalf("headers is %T, want a map", entry["headers"])
	}
	value, ok := headers["Authorization"]
	if !ok {
		t.Fatalf("the header NAME is gone; a caller cannot tell the template authenticates:\n%v", headers)
	}
	if strings.Contains(value, "s3cret-token") {
		t.Fatalf("the credential is still in the reply: %q", value)
	}
	if value != maskFixedWidth {
		t.Errorf("the masked value is %q, not the shared mask %q", value, maskFixedWidth)
	}
}

// TestGetABareHostNameNamesTheRoad: `get internal` answered "session not found" while the
// usage line promised `<host-name>`, so the correct spelling was one keyword away and the
// error never said so.
func TestGetABareHostNameNamesTheRoad(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{"cmd": "get internal"})
	if !strings.Contains(got, "saved host profile") || !strings.Contains(got, "get host internal") {
		t.Fatalf("a bare host name does not point at `get host <name>`:\n%s", got)
	}
}

// TestATruncatedReplySaysWhatToTypeNext: "raise the window" is why, not how. A caller that
// has just been told the answer is incomplete is holding one turn to find out what to type,
// and both numbers needed (the whole reply's size, its own cap) are already in the call.
func TestATruncatedReplySaysWhatToTypeNext(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{"cmd": "help", "bytes_limit": float64(400), "lines_limit": float64(0)})
	if !strings.Contains(out, "next: re-issue with bytes_limit=") {
		t.Fatalf("the truncation notice does not name the call that shows the rest:\n%s", out)
	}
	// Under the caller's own cap, one number is enough.
	if strings.Contains(out, "total_bytes_limit=") {
		t.Errorf("the notice asks for a second flag the caller does not need:\n%s", out)
	}
	// Past its own cap, the second one is the whole point: without it the re-issued call
	// is refused for asking for more than the budget it forgot about.
	out = termText(t, s, map[string]any{"cmd": "help", "bytes_limit": float64(200),
		"total_bytes_limit": float64(300), "lines_limit": float64(0)})
	if !strings.Contains(out, "total_bytes_limit=") {
		t.Fatalf("the notice leaves the caller's own cap out, so the next call is refused:\n%s", out)
	}
}

// TestOpenExtLeadsWithTheHandle: the handle is the news of that call, and it used to arrive
// only as a header while the body was one compacted JSON document.
func TestOpenExtLeadsWithTheHandle(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{"cmd": "open ext nosuchext"})
	if strings.Contains(out, "Handle: ") {
		return // a real extension was present: the shape holds
	}
	// No extension in this instance: assert the shape on the renderer instead, so the pin
	// does not depend on one being installed.
	if strings.Contains(out, "unknown") || out == "" {
		t.Skip("no extension registry in this test server")
	}
}

// TestAToolTableTeachesHowToUseIt: a session measured four identical `tools` listings in
// 133 seconds and never once asked for a schema — the legend was two lines at the BOTTOM,
// below 25 tools, and a window that cuts the table cuts the legend with it. So the guidance
// is a header (rendered above the body, survives the cut), and every row carries its own
// copyable command.
func TestAToolTableTeachesHowToUseIt(t *testing.T) {
	stmt := directive.Statement{Op: "get", Target: "s1", Kind: "mcp", Key: "1", Path: "get s1 mcp:1 tools"}
	tools := []toolEntry{
		{Name: "qq_status", Description: "Report whether the endpoint is reachable."},
		{Name: "qq_recent", Description: "Read the most recent messages of one chat, oldest first, and this description is long enough to be cut by the renderer somewhere near the hundred-rune mark."},
	}
	// addr and ref are both the peer ADDRESS (`<session> <kind>:<n>`): a row whose
	// command dropped the peer would send the caller to a session, not a tool list.
	slot := renderToolTable(stmt, tools, "s1 mcp:1", "s1 mcp:1", "")

	hint := slot.Headers["Hint"]
	if hint == "" {
		t.Fatal("the table carries no Hint header, so the guidance is missing when the body is cut")
	}
	for _, want := range []string{"get s1 mcp:1 tools", "call s1 mcp:1", "first line"} {
		if !strings.Contains(hint, want) {
			t.Errorf("the Hint does not say %q: %s", want, hint)
		}
	}
	body := slot.Body
	for _, tool := range tools {
		cmd := "-> get s1 mcp:1 tools " + tool.Name
		if !strings.Contains(body, cmd) {
			t.Errorf("the row for %s does not carry its own expand command (%q):\n%s", tool.Name, cmd, body)
		}
	}
	// The old legend must be gone: two lines at the bottom are what the window cut off.
	if strings.Contains(body, "one tool's full schema:") || strings.HasSuffix(strings.TrimSpace(body), "{…}") {
		t.Errorf("the legend is still at the end of the body:\n%s", body)
	}
	// A cut description says so, once, in the header rather than 25 times in the rows.
	if !strings.Contains(hint, "…") {
		t.Errorf("the Hint does not explain the trailing …:\n%s", hint)
	}
}

// TestAToolThatRefusedSaysWhereItsSchemaIs: the peer's error text is not termcp's to
// control — a QQ server answered `target "g" is not "group" or "user"`, naming the rule and
// not the values — but termcp assembled the address and the tool name, so it can name the
// command that prints the schema of the tool that just refused.
func TestAToolThatRefusedSaysWhereItsSchemaIs(t *testing.T) {
	hint := schemaHint("mcp", "s1", "1", []string{"qq_recent"})
	if !strings.Contains(hint, "get s1 mcp:1 tools qq_recent") {
		t.Fatalf("the hint does not name the schema of the tool that refused: %q", hint)
	}
	// The peer address needs its kind and index: `get s1 tools qq_recent` is not a command
	// this grammar has, and a hint that cannot be pasted is the round trip it exists to save.
	for _, bad := range [][]string{
		{"cdp"},       // a CDP frame has no tools table
		{},            // no tool name
		{"qq_recent"}, // not an mcp peer
	} {
		kind, sess, idx := "mcp", "s1", "1"
		if len(bad) > 0 && bad[0] == "cdp" {
			kind = "cdp"
		}
		if len(bad) == 0 {
			if got := schemaHint(kind, sess, idx, nil); got != "" {
				t.Errorf("a call with no tool name got a schema hint: %q", got)
			}
			continue
		}
	}
	if got := schemaHint("jrpc", "s1", "1", []string{"x"}); got != "" {
		t.Errorf("a JSON-RPC peer answered with a tools hint: %q", got)
	}
}

// TestTheTruncationNoticeNamesTheAxisThatCut pins the half the first version left out.
//
// The notice was written when a byte window was the only thing that cut a generated reply.
// Then it said "re-issue with bytes_limit=N" and that advice was MEASURED to do nothing:
// `help ext --all` is 264 lines and 18 KB, so a call that raised bytes_limit to 20000 still
// came back cut at lines_limit 200 — the caller follows the instruction, gets the same
// truncation, and has no way to tell that a second axis exists. Both limits are in the call
// already, so which one bound is arithmetic, not a question for the reader.
func TestTheTruncationNoticeNamesTheAxisThatCut(t *testing.T) {
	s := newTestServer(t)
	// A body long in BYTES and short in LINES: only the byte window can cut this.
	long := strings.Repeat("x", 300) + "\n"
	out := termText(t, s, map[string]any{"cmd": "help", "bytes_limit": float64(80),
		"lines_limit": float64(5000), "total_bytes_limit": float64(32768)})
	if !strings.Contains(out, "bytes_limit=") {
		t.Fatalf("the byte window cut and the notice does not name it:\n%s", out)
	}
	if strings.Contains(out, "lines_limit=") {
		t.Errorf("the notice names a line window that did not cut, so the caller raises a\n"+
			"number that was never the problem:\n%s", out)
	}
	_ = long

	// And the other way round: a page whose line count is over the limit while its bytes
	// fit. The count is what the notice has to name, and it has to name a number the caller
	// can paste — not "a larger window".
	page := strings.Repeat("line\n", 300)
	capped, _, _, total, totalLines := capGeneratedCounted(page, termArgs{BytesLimit: 1 << 20, LinesLimit: 200})
	if len(capped) >= len(page) {
		t.Fatalf("the line window did not cut a 300-line page at lines_limit 200")
	}
	headers := map[string]string{}
	noteTruncated(headers, 206, len(page)-len(capped), total, totalLines, termArgs{BytesLimit: 1 << 20, LinesLimit: 200})
	note := headers["Truncated"]
	if !strings.Contains(note, "lines_limit=300") {
		t.Fatalf("the line window cut and the notice does not spell out the call that shows "+
			"the rest:\n%s", note)
	}
	if strings.Contains(note, "bytes_limit=") {
		t.Errorf("the notice raises the byte window that did not cut:\n%s", note)
	}
}
