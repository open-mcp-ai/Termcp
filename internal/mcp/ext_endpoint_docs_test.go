package mcp

import (
	"os"
	"strings"
	"testing"
)

// THE ROUTE HAS TO BE DISCOVERABLE FROM THE THREE PLACES A SOURCE-NAIVE CALLER READS.
// /ext/{name}/stream shipped in #234 and was named in none of them: the guide (the reply
// to an empty call), `help ext`, and docs/api.md's transport table. An agent that had not
// read the source could not find it at all, which is the same as the route not existing.
func TestTheExtEndpointIsNamedWhereACallerLooks(t *testing.T) {
	s := newTestServer(t)

	guide := termGuideBody(t, s)
	if !strings.Contains(guide, "/ext/<name>/stream") {
		t.Errorf("the guide never names /ext/<name>/stream:\n%s", guide)
	}

	ext := helpPageText(t, s, "ext")
	for _, want := range []string{
		"/ext/<name>/stream",
		"POST /ext/<name>/stream",
		"GET  /ext/<name>/stream",
		"Mcp-Session-Id",
		"[[channel]]",
		"kind = \"http\"",
		"top-level url",
	} {
		if !strings.Contains(ext, want) {
			t.Errorf("help ext does not say %q about the endpoint route", want)
		}
	}

	doc, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatalf("read docs/api.md: %v", err)
	}
	if !strings.Contains(string(doc), "One extension as an MCP endpoint: `/ext/{name}/stream`") {
		t.Error("docs/api.md has no section for /ext/{name}/stream")
	}
	if !strings.Contains(string(doc), "| Streamable HTTP, one extension | `/ext/{name}/stream` |") {
		t.Error("docs/api.md's transport table does not list the per-extension endpoint")
	}
}

// The other two doc gaps the same round found: the overflow switches were missing from
// the limits page, and "a generated reply has no cursor to continue from" was a sentence
// in a header that nothing explained.
func TestTheLimitsAndReplyPagesExplainTheWindowSwitches(t *testing.T) {
	s := newTestServer(t)

	limits := termText(t, s, map[string]any{"cmd": "help limits"})
	for _, want := range []string{"on_bytes_overflow", "on_lines_overflow", "truncate", "fold"} {
		if !strings.Contains(limits, want) {
			t.Errorf("help limits does not mention %q", want)
		}
	}

	reply := termText(t, s, map[string]any{"cmd": "help reply", "bytes_limit": 32768, "lines_limit": 100000})
	for _, want := range []string{"a generated reply has no cursor to continue from", "--offset 8192", "--at 24"} {
		if !strings.Contains(reply, want) {
			t.Errorf("help reply does not explain %q", want)
		}
	}
}
