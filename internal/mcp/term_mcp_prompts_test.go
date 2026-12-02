package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A PROMPT IS THE PEER'S OTHER PUBLISHED TABLE (issue #316's sibling).
//
// `get <session> mcp:1 tools` and `call <session> mcp:1 <tool> {…}` covered the half of
// MCP a caller DRIVES. The other half — prompts/list and prompts/get, a template with
// arguments that the server expands into messages — had no word at all: `get … mcp:1
// prompts` fell through to a refusal that did not list it, so the only way to reach a
// prompt was to write `call … mcp:1 '{"method":"prompts/get",…}'` and read the envelope
// yourself.
//
// IT IS `get`, NOT `call`, AND THAT IS THE POINT OF THE WORD. `call` means "invoke this
// and give me what it produced"; a prompt is content the server hands back — the caller
// reads it and decides what to do. Putting it behind `call` would have said a prompt runs.

const promptStdioStub = `
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([^,}]*\).*/\1/p')
  [ -z "$id" ] && continue
  method=$(printf '%s' "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  case "$method" in
    initialize)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{},"prompts":{}},"serverInfo":{"name":"prompt-stub","version":"1"}}}\n' "$id" ;;
    tools/list)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"ping","description":"p","inputSchema":{"type":"object"}}]}}\n' "$id" ;;
    prompts/list)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"prompts":[{"name":"greet","description":"says hi","arguments":[{"name":"who","description":"who to greet","required":true}]},{"name":"plain","description":"takes nothing"},{"name":"big","description":"longer than a window"}]}}\n' "$id" ;;
    prompts/get)
      name=$(printf '%s' "$line" | sed -n 's/.*"name":"\([^"]*\)".*/\1/p')
      if [ "$name" = "big" ]; then
        # LONGER THAN ANY WINDOW A TEST PASSES: the receipt is what is on trial, and a
        # receipt is only printed when the content itself is over the window.
        printf '{"jsonrpc":"2.0","id":%s,"result":{"messages":[{"role":"user","content":{"type":"text","text":"%s"}}]}}\n' "$id" "$(printf 'looooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooong-prompt')"
      elif [ "$name" = "greet" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{"description":"greets someone","messages":[{"role":"user","content":{"type":"text","text":"say hi"}},{"role":"assistant","content":{"type":"text","text":"hi there"}}]}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"no prompt %s"}}\n' "$id" "$name"
      fi ;;
    *) printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id" ;;
  esac
done
`

// TestAPromptIsReadOnBothKindsOfMCPAddress pins the four shapes on the two addresses that
// can have them: a mounted HTTP peer (`mcp:1`) and an extension's stdio channel handle.
// They are one grammar, not two, so they are one test — a per-door test would let the
// doors drift and still pass.
func TestAPromptIsReadOnBothKindsOfMCPAddress(t *testing.T) {
	s := newExtensionTestServer(t)
	channel := stdioMCPExtension(t, s, "promptstub", promptStdioStub)

	httpPeer := newPromptHTTPPeer(t, s)

	for _, door := range []struct {
		name, addr string
		params     func() string
	}{
		{"an extension's stdio channel", channel, func() string { return "" }},
		{"a mounted HTTP peer", httpPeer.addr, httpPeer.params},
	} {
		t.Run(door.name, func(t *testing.T) {
			list := termText(t, s, map[string]any{"cmd": "get " + door.addr + " prompts", "timeout": 20})
			if !strings.HasPrefix(list, "TERM/1 200") {
				t.Fatalf("`get <addr> prompts` did not answer:\n%s", list)
			}
			// THE LISTING MUST CARRY THREE THINGS, or the caller has to guess: which
			// prompts exist, which arguments are required, and the exact line that reads
			// one. A dry mark on the required argument is the difference between one call
			// and a refusal.
			for _, want := range []string{"greet", "says hi", "who*", "plain", "takes nothing"} {
				if !strings.Contains(list, want) {
					t.Errorf("the prompt table is missing %q:\n%s", want, list)
				}
			}
			if !strings.Contains(list, "-> get "+door.addr+" prompts greet") {
				t.Errorf("the listing does not hand back the next call:\n%s", list)
			}

			// A PROMPT EXPANDS INTO MESSAGES, ROLES KEPT. The envelope is termcp's cost
			// to pay, not the caller's: jsonrpc/id/result around two messages is three
			// lines of protocol for two lines of content.
			got := termText(t, s, map[string]any{"cmd": "get " + door.addr + " prompts greet", "timeout": 20})
			for _, want := range []string{"greets someone", "user:", "say hi", "assistant:", "hi there"} {
				if !strings.Contains(got, want) {
					t.Errorf("the prompt is missing %q:\n%s", want, got)
				}
			}
			for _, unwanted := range []string{"jsonrpc", `"messages"`, "content"} {
				if strings.Contains(got, unwanted) {
					t.Errorf("the prompt leaked %q from the envelope:\n%s", unwanted, got)
				}
			}

			// THE ARGUMENTS ARE ONE OBJECT, and the peer receives them under `arguments`.
			// They arrive as a VALUE: `get` splits the words after the address, so an
			// object typed into the line loses its quotes on the way in — the refusal the
			// other test pins. Nothing here quotes anything.
			withArgs := termText(t, s, map[string]any{
				"cmd":     `get ` + door.addr + ` prompts greet $1`, "args": []any{`{"who":"world"}`},
				"timeout": 20,
			})
			if !strings.HasPrefix(withArgs, "TERM/1 200") {
				t.Fatalf("a prompt with arguments did not answer:\n%s", withArgs)
			}
			// THE ARGUMENTS REACH THE SERVER UNDER `arguments`, key for key. A prompts/get
			// that dropped them would pass every other check here and still be wrong, and
			// the peer's answer rarely says so: a missing argument is usually a default.
			if p := door.params(); p != "" && !strings.Contains(p, `"arguments":{"who":"world"}`) {
				t.Errorf("prompts/get did not carry the caller's arguments, params were %q", p)
			}

			// THE PEER'S OWN ERROR SURVIVES AS ONE. A prompt the server does not have is
			// the server's answer, not a bug in termcp: rewriting it as a 404 would say
			// termcp looked the name up, and it did not — it asked.
			missing := termText(t, s, map[string]any{"cmd": "get " + door.addr + " prompts nosuch", "timeout": 20})
			if !strings.Contains(missing, "no prompt nosuch") {
				t.Errorf("the server's error was not passed through:\n%s", missing)
			}
			if strings.Contains(missing, " 200 ") {
				t.Errorf("a prompt the server refused came back as success:\n%s", missing)
			}
		})
	}
}

// TestAnUnknownWordOnAnMCPAddressIsRefusedByName pins the refusal on both addresses.
//
// THE STDIO DOOR USED TO ANSWER 200 WITH THE CHANNEL DESCRIPTION. `get <handle>
// resources` on a channel that is a real MCP server came back as `mode: pipe …`, which
// is not a wrong answer to "list your tools" — it is an answer to a different question,
// delivered with the status code that says the question was understood. The peer door
// already refused by name; the handle door was the retrofit that did not get the rule.
func TestAnUnknownWordOnAnMCPAddressIsRefusedByName(t *testing.T) {
	s := newExtensionTestServer(t)
	channel := stdioMCPExtension(t, s, "refusestub", promptStdioStub)
	peer := newPromptHTTPPeer(t, s).addr

	for _, door := range []struct{ name, addr string }{
		{"an extension's stdio channel", channel},
		{"a mounted HTTP peer", peer},
	} {
		t.Run(door.name, func(t *testing.T) {
			got := termText(t, s, map[string]any{"cmd": "get " + door.addr + " resources", "timeout": 20})
			if !strings.Contains(got, "400") {
				t.Fatalf("an unknown word was not refused:\n%s", got)
			}
			// The refusal names the word AND the words that exist. Naming only the legal
			// ones leaves the caller to work out which of its words was the problem.
			for _, want := range []string{"`resources`", "tools, prompts", "prompts <name>"} {
				if !strings.Contains(got, want) {
					t.Errorf("the refusal is missing %q:\n%s", want, got)
				}
			}
			if strings.Contains(got, "mode:") {
				t.Errorf("an unknown word got the channel description instead of a refusal:\n%s", got)
			}
		})
	}
}

// TestTheAddressStillDescribesItselfWithNoWord guards the other side of that refusal: a
// bare `get <handle>` must keep answering the channel, and a bare `get <session> mcp:1`
// the peer. Refusing by name is about WORDS; with none typed there is nothing to refuse,
// and a handle that stopped describing itself would break every caller that inspects a
// channel before using it.
func TestTheAddressStillDescribesItselfWithNoWord(t *testing.T) {
	s := newExtensionTestServer(t)
	channel := stdioMCPExtension(t, s, "describestub", promptStdioStub)

	got := termText(t, s, map[string]any{"cmd": "get " + channel, "timeout": 20})
	if !strings.HasPrefix(got, "TERM/1 200") {
		t.Fatalf("a bare `get <handle>` stopped describing the channel:\n%s", got)
	}
	if !strings.Contains(got, channel) {
		t.Errorf("the description does not name the channel:\n%s", got)
	}
}

// newPromptHTTPPeer mounts a streamable-HTTP MCP server that publishes one prompt with a
// required argument, and answers the address a caller holds plus the params of the last
// prompts/get it saw.
type promptPeer struct {
	addr string
	last func() string
}

func (p promptPeer) params() string { return p.last() }

func newPromptHTTPPeer(t *testing.T, s *Server) promptPeer {
	t.Helper()
	params := new(string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		method, _ := req["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		enc := func(v any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": v})
		}
		switch method {
		case "initialize":
			enc(map[string]any{"protocolVersion": "2025-06-18",
				"serverInfo":   map[string]any{"name": "prompt-peer", "version": "1"},
				"capabilities": map[string]any{"tools": map[string]any{}, "prompts": map[string]any{}}})
		case "tools/list":
			enc(map[string]any{"tools": []map[string]any{
				{"name": "ping", "description": "p", "inputSchema": map[string]any{"type": "object"}}}})
		case "prompts/list":
			enc(map[string]any{"prompts": []map[string]any{
				{"name": "greet", "description": "says hi",
					"arguments": []map[string]any{{"name": "who", "description": "who to greet", "required": true}}},
				{"name": "plain", "description": "takes nothing"}}})
		case "prompts/get":
			b, _ := json.Marshal(req["params"])
			*params = string(b)
			name, _ := req["params"].(map[string]any)["name"].(string)
			if name != "greet" {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"],
					"error": map[string]any{"code": -32602, "message": "no prompt " + name}})
				return
			}
			enc(map[string]any{"description": "greets someone", "messages": []map[string]any{
				{"role": "user", "content": map[string]any{"type": "text", "text": "say hi"}},
				{"role": "assistant", "content": map[string]any{"type": "text", "text": "hi there"}},
			}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"],
				"error": map[string]any{"code": -32601, "message": "no " + method}})
		}
	}))
	t.Cleanup(srv.Close)

	shell := openPty(t, s)
	t.Cleanup(func() { termText(t, s, map[string]any{"cmd": "close " + shell}) })
	sid := strings.SplitN(shell, ":", 2)[0]
	if got := termText(t, s, map[string]any{"cmd": "open " + sid + " mcp " + srv.URL, "timeout": 20}); !strings.HasPrefix(got, "TERM/1 200") {
		t.Fatalf("mounting the stub peer failed:\n%s", got)
	}
	return promptPeer{addr: sid + " mcp:1", last: func() string { return *params }}
}

// TestAPromptArgumentMustArriveAsAValue pins the refusal every caller meets first:
// `get … prompts greet {"who":"world"}`.
//
// `get` SPLITS ITS WORDS, so the double quotes that make the object valid JSON are the
// ones the splitter eats — and the same is true one verb over, which is why `call` refuses
// a frame typed into the line as well. Both doors now name one spelling instead of two:
// the object goes in `args`, where nothing is split and nothing is quoted.
func TestAPromptArgumentMustArriveAsAValue(t *testing.T) {
	s := newExtensionTestServer(t)
	channel := stdioMCPExtension(t, s, "quotestub", promptStdioStub)
	peer := newPromptHTTPPeer(t, s).addr

	for _, addr := range []string{channel, peer} {
		got := termText(t, s, map[string]any{
			"cmd":     `get ` + addr + ` prompts greet '{"who":"world"}'`,
			"timeout": 20,
		})
		if !strings.Contains(got, "400") {
			t.Fatalf("an object typed into the line was accepted:\n%s", got)
		}
		if !strings.Contains(got, "args: [") {
			t.Errorf("the refusal does not name the spelling that works:\n%s", got)
		}
		// THE FILE EXAMPLE BELONGS TO `get <session> file`, and printing it under a prompt
		// refusal is a second address to reconcile.
		if strings.Contains(got, "file app.log") {
			t.Errorf("the refusal appended the verb's file example:\n%s", got)
		}
		// AND THE VALUE FORM WORKS, which is what makes the refusal a door.
		ok := termText(t, s, map[string]any{
			"cmd":     `get ` + addr + ` prompts greet $1`, "args": []any{`{"who":"world"}`},
			"timeout": 20,
		})
		if strings.Contains(ok, "400") || !strings.Contains(ok, "world") {
			t.Errorf("the value form did not answer:\n%s", ok)
		}
	}
}

// TestAPromptTooBigForTheWindowIsNamedNotTruncated pins the receipt: a prompt is content,
// and half of it is worse than none of it — the caller cannot tell a short prompt from a
// cut one. The same threshold the tool door uses applies, so an answer that fit as a tool
// does not change size because it is read as a prompt.
func TestAPromptTooBigForTheWindowIsNamedNotTruncated(t *testing.T) {
	s := newExtensionTestServer(t)
	channel := stdioMCPExtension(t, s, "bigstub", promptStdioStub)

	got := termText(t, s, map[string]any{
		"cmd": "get " + channel + " prompts big", "timeout": 20, "bytes_limit": 200,
	})
	if strings.Contains(got, "loooooong-prompt") || strings.Contains(got, "looooooooooo") {
		t.Fatalf("a prompt over the window was shown anyway:\n%s", got)
	}
	for _, want := range []string{"over the 200-byte window", "read " + channel + " --frame"} {
		if !strings.Contains(got, want) {
			t.Errorf("the receipt is missing %q:\n%s", want, got)
		}
	}
}
