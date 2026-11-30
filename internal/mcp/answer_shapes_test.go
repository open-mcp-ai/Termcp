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
