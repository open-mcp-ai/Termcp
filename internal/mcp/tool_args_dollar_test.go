package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// A `$NAME` INSIDE TOOL ARGUMENTS IS DATA, NOT SUBSTITUTION (issue #409).
//
// The refusal that belongs to the grammar layer is textual: `call h tool {"x":"$1"}` is
// refused on the caller's own line, before any value is filled in. What the mcp layer
// saw was the POST-substitution text, where a `$` can only be bytes a value carried — a
// message quoting shell syntax, a JS template literal. Reading it as syntax there shut
// the whole args route out of any string that looked like a variable.
func TestADollarInToolArgumentsIsData(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch env.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{
				"protocolVersion": "2024-11-05",
				"serverInfo":      map[string]any{"name": "mock", "version": "1.0"},
				"capabilities":    map[string]any{"tools": map[string]any{}},
			}})
		case "notifications/initialized":
			w.WriteHeader(http.StatusOK)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{
				"tools": []any{map[string]any{"name": "echo_tool", "inputSchema": map[string]any{"type": "object"}}},
			}})
		default:
			raw, _ := json.Marshal(env.Params["arguments"])
			mu.Lock()
			seen = append(seen, string(raw))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{
				"content": []any{map[string]any{"type": "text", "text": "echoed"}},
			}})
		}
	}))
	defer srv.Close()

	s := newTestServer(t)
	internalSession(t, s)
	open := termText(t, s, map[string]any{"cmd": "open internal mcp " + srv.URL, "timeout": 10})
	h, ok := headerValue(t, open, "Handle")
	if !ok {
		t.Fatalf("open failed:\n%s", open)
	}
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	// THE args ROUTE, the form the issue was filed on: `$TEXT` is the value.
	out := termText(t, s, map[string]any{
		"cmd":  "call " + h + " echo_tool",
		"args": []any{map[string]any{"x": "$TEXT"}},
	})
	if !strings.Contains(out, "200 OK") {
		t.Errorf("args carrying $TEXT was refused:\n%s", out)
	}
	// AND THE NAMED FORM, which is the same data through vars.
	named := termText(t, s, map[string]any{
		"cmd":  "call " + h + " echo_tool $ARGS",
		"args": map[string]any{"ARGS": map[string]any{"x": "${A}"}},
	})
	if !strings.Contains(named, "200 OK") {
		t.Errorf("vars carrying ${A} was refused:\n%s", named)
	}
	// THE PEER GETS THE BYTES, UNCHANGED — not `` or the expanded nothing.
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0] != `{"x":"$TEXT"}` || seen[1] != `{"x":"${A}"}` {
		t.Errorf("the peer received %v; a $ in args/vars must arrive literally", seen)
	}

	// THE TEXTUAL SPLICE IS STILL REFUSED, by the layer that can see it: the caller's own
	// line, before substitution. The mcp layer is no longer the one answering.
	inline := termText(t, s, map[string]any{"cmd": `call ` + h + ` echo_tool {"x":"$TEXT"}`})
	if !statusLineIs(inline, "400") || !strings.Contains(inline, "ONE value") {
		t.Errorf("a reference spliced into the line was not refused:\n%s", inline)
	}
	if strings.Contains(inline, "spliced into them") {
		t.Errorf("the post-substitution refusal is back:\n%s", inline)
	}
}
