package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

func cdpReadSlot(t *testing.T, s *Server, cmd string) envelope.Slot {
	t.Helper()
	f, err := directive.Parse(cmd)
	if err != nil {
		t.Fatal(err)
	}
	slots := s.runDirective(context.Background(), f.Statements[0], termArgs{})
	if len(slots) != 1 || slots[0].Code != 200 {
		t.Fatalf("%s: %+v", cmd, slots)
	}
	return slots[0]
}

func TestCDPRead(t *testing.T) {
	s := newTestServer(t)
	internalSession(t, s)
	_, srv := fakeDevtoolsWithReply(t, func(frame map[string]any) map[string]any {
		if frame["sessionId"] != "SID-T1" {
			return nil
		}
		params, _ := frame["params"].(map[string]any)
		switch frame["method"] {
		case "Runtime.evaluate":
			if params["returnByValue"] != true {
				return nil
			}
			expr, _ := params["expression"].(string)
			var body string
			switch {
			case strings.Contains(expr, "readyState"):
				body = "URL: https://example.test/live\ntitle: New\nreadyState: complete"
			case strings.Contains(expr, "performance"):
				body = "URL: https://example.test/live\ndomContentLoaded: 7 ms\nload: 8 ms"
			case strings.Contains(expr, "document.body"):
				body = "First\n" + strings.Repeat("Second\n", 201)
			case strings.Contains(expr, "outerHTML"):
				body = "<html>\n<body>\n</body></html>"
			case strings.Contains(expr, "href"):
				body = "Go → https://example.test/\nOther\nMore"
			case strings.Contains(expr, "rows"):
				body = "Table 1: A | B\nTable 2: C\nTable 2: D"
			}
			return map[string]any{"result": map[string]any{"value": body}}
		case "Page.getLayoutMetrics":
			return map[string]any{"cssContentSize": map[string]any{"width": 200, "height": 5000}}
		case "Page.captureScreenshot":
			if params["format"] == "jpeg" {
				clip, _ := params["clip"].(map[string]any)
				if params["captureBeyondViewport"] != true || clip["height"] != float64(5000) {
					return nil
				}
			}
			return map[string]any{"data": "YWJj"}
		}
		return nil
	})
	run := func(cmd string) string { return termText(t, s, map[string]any{"cmd": cmd}) }
	h := handleFrom(t, run("open internal cdp "+srv.URL))
	defer run("close " + h)
	page := handleFrom(t, run("open "+h+" --target T1"))
	for _, tc := range []struct{ word, want string }{
		{"url", "https://example.test/live\ntitle: New\nreadyState: complete"},
		{"text --limit 1", "First\n[truncated: 201 lines remaining]"},
		{"html --limit 1", "<html>\n[truncated: 2 lines remaining]"},
		{"links --limit 1", "Go → https://example.test/\n[truncated: 2 lines remaining]"},
		{"table --limit 1", "Table 1: A | B\n[truncated: 2 rows remaining]"},
		{"health", "Network not enabled"},
		{"text", "[truncated: 2 lines remaining]"},
	} {
		t.Run(tc.word, func(t *testing.T) {
			got := run("get " + page + " " + tc.word)
			if !statusLineIs(got, "200") || !strings.Contains(got, tc.want) {
				t.Fatalf("%s", got)
			}
		})
	}
	for _, tc := range []struct{ cmd, mime string }{{"shot", "image/png"}, {"shot --full --format jpeg", "image/jpeg"}} {
		slot := cdpReadSlot(t, s, "get "+page+" "+tc.cmd)
		if len(slot.Media) != 1 || slot.Media[0] != (envelope.Media{Type: "image", MIME: tc.mime, Data: "YWJj"}) || strings.Contains(slot.Body, "YWJj") {
			t.Fatalf("%+v", slot)
		}
	}
	t.Run("invalid options", func(t *testing.T) {
		for _, cmd := range []string{"text --limit 0", "url --limit 5", "text --full", "shot --format gif"} {
			if got := run("get " + page + " " + cmd); !statusLineIs(got, "400") {
				t.Errorf("%s: %s", cmd, got)
			}
		}
	})
	t.Run("unknown", func(t *testing.T) {
		for _, addr := range []string{"internal cdp", page} {
			got := run("get " + addr + " bogus")
			if !statusLineIs(got, "400") || !strings.Contains(got, "An address") || !strings.Contains(got, "protocol, url, text, html, links, table, shot, health") {
				t.Fatal(got)
			}
		}
	})
}

func checkCDPReadLiveNavigation(t *testing.T, s *Server, page string) {
	t.Helper()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/live", 302)
		case "/missing":
			http.NotFound(w, r)
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<title>New title</title><a href="/next">Next</a><table><tr><td>A</td><td>B</td></tr></table><img src="/missing"><script>console.error("test error")</script>`))
		}
	}))
	defer site.Close()
	run := func(cmd string) string { return termText(t, s, map[string]any{"cmd": cmd}) }
	call := func(method string) {
		params := map[string]any{}
		if method == "Page.navigate" {
			params["url"] = site.URL + "/"
		}
		frame, _ := json.Marshal(map[string]any{"method": method, "params": params})
		if got := termText(t, s, map[string]any{"cmd": "call " + page + " $1", "args": []any{string(frame)}}); !statusLineIs(got, "200") {
			t.Fatal(got)
		}
	}
	for _, method := range []string{"Page.enable", "Runtime.enable", "Network.enable", "Page.navigate"} {
		call(method)
	}
	waitFor(t, "live URL and load event", func() bool {
		got := run("get " + page + " url")
		return strings.Contains(got, site.URL+"/live") && strings.Contains(got, "readyState: complete") && strings.Contains(got, "since navigation: true")
	})
	for word, want := range map[string][]string{
		"":     {site.URL + "/live", "New title", "sessionId:"},
		"text": {"Next"}, "html": {"<title>New title</title>"}, "links": {"Next → " + site.URL + "/next"}, "table": {"A | B"},
		"health": {site.URL + "/live", "/ → " + site.URL + "/live", "domContentLoaded:", "load:", "test error", "/missing HTTP 404"},
	} {
		got := run("get " + page + " " + word)
		for _, part := range want {
			if !statusLineIs(got, "200") || !strings.Contains(got, part) {
				t.Errorf("%s missing %q: %s", word, part, got)
			}
		}
	}
	call("Network.disable")
	if got := run("get " + page + " health"); !strings.Contains(got, "Network not enabled") {
		t.Fatal(got)
	}
	slot := cdpReadSlot(t, s, "get "+page+" shot --full")
	if len(slot.Media) != 1 || !strings.HasPrefix(slot.Media[0].Data, "iVBOR") {
		t.Fatal("expected PNG")
	}
}
