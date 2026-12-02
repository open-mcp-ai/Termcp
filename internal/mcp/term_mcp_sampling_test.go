package mcp

import (
	"strings"
	"testing"
	"time"
)

// A SERVER CAN ASK ITS CLIENT SOMETHING, AND THE CALLER IS THE CLIENT.
//
// MCP is not one-directional. A server sends `sampling/createMessage` (or roots/list, or
// elicitation/create) back down the same pipe and waits for an answer carrying the id it
// chose. termcp's own code claimed to answer that request "on the caller's behalf" — a
// readAgain flag that no path ever set, around a branch that did not exist. Nothing
// answered it, and with the read below refusing, nothing delivered it either.
//
// THE DIRECTION IS: THE FRAME IS DELIVERED. This surface always has a caller present, so
// the caller answers, with `call <channel> --send` — one frame, no invented policy on
// termcp's side. The extension ENDPOINT (ext_pump.go) is the opposite case and answers a
// refusal frame instead, because a subscriber on an HTTP stream is not a caller and there
// is nobody there to ask. Both are honest; they have different audiences.
const samplingStub = `
asked=0
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([^,}]*\).*/\1/p')
  method=$(printf '%s' "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  if [ -z "$id" ]; then
    # THE NOTIFICATION IS the handshake's tail (initialize carries an id, this does not),
    # so this is where a real server would start asking its client for something.
    if [ "$asked" = 0 ]; then
      asked=1
      printf '{"jsonrpc":"2.0","id":"srv-1","method":"sampling/createMessage","params":{"maxTokens":16,"messages":[{"role":"user","content":{"type":"text","text":"pick a number"}}]}}\n'
    fi
    continue
  fi
  # AN ID WITH NO METHOD IS THE CLIENT'S ANSWER, and the only way a stub can prove it
  # arrived is to speak again: what it read goes back out as a notification, so the caller
  # reads its own words returning through the server's parser.
  if [ -z "$method" ]; then
    text=$(printf '%s' "$line" | sed -n 's/.*"text":"\([^"]*\)".*/\1/p')
    printf '{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"server read: %s"}}\n' "$text"
    continue
  fi
  case "$method" in
    initialize)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"sampling-stub","version":"1"}}}\n' "$id" ;;
    tools/list)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"ping","description":"p","inputSchema":{"type":"object"}}]}}\n' "$id" ;;
    *) printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id" ;;
  esac
done
`

// TestARequestFromTheServerIsDeliveredAndTheCallerAnswersIt drives the whole round trip:
// the frame reaches the caller, the caller's answer reaches the server's parser, and the
// channel is still usable afterwards.
func TestARequestFromTheServerIsDeliveredAndTheCallerAnswersIt(t *testing.T) {
	s := newExtensionTestServer(t)
	channel := stdioMCPExtension(t, s, "samplingstub", samplingStub)

	// THE HANDSHAKE IS LAZY, and the stub asks only after it: `initialize` then
	// `notifications/initialized` is the tail of the handshake, and a server that asks its
	// client something does it from there. So the first call is what STARTS the peer; it
	// also shows what an unsolicited frame does to the call it interrupts.
	//
	// EITHER ANSWER IS ACCEPTABLE HERE, AND THAT IS THE POINT OF THE PARK: the request can
	// beat the reply to the tool list, in which case the tool list refuses rather than
	// pretending the request was a table (the run above sees `this is not a tools/list
	// answer`). What is not acceptable is losing the frame, which the next step checks.
	termText(t, s, map[string]any{"cmd": "get " + channel + " tools", "timeout": 20})

	// 1. THE FRAME THE SERVER SENT IS HANDED OUT. `read --frame` on this address used to
	//    answer "needs a tool name: call <h> <tool>" — the tool branch was entered with no
	//    tool in hand, so the one verb that returns a frame nobody asked for refused on
	//    exactly the address that is a real MCP server.
	asked := waitForFrame(t, s, channel, "sampling/createMessage")
	if !strings.Contains(asked, "pick a number") {
		t.Errorf("the server's request arrived without its params:\n%s", asked)
	}
	if strings.Contains(asked, "needs a tool name") {
		t.Fatalf("`read --frame` was routed into the tool form:\n%s", asked)
	}

	// 2. THE ANSWER IS THE CALLER'S TO WRITE. A frame with no "method" is a reply, so
	//    --send writes it and returns: waiting for an answer to a reply would spend the
	//    whole window on something no server sends.
	sent := termText(t, s, map[string]any{
		"cmd":     `call ` + channel + ` --send $1`, "args": []any{`{"jsonrpc":"2.0","id":"srv-1","result":{"role":"assistant","content":{"type":"text","text":"answer-42"}}}`},
		"timeout": 20,
	})
	if !strings.Contains(sent, "202") {
		t.Fatalf("the answer frame was not sent:\n%s", sent)
	}

	// 3. AND IT LANDED, judged by the SERVER's reading rather than by termcp's receipt:
	//    "sent" is a claim, and the point of the direction is that the two agree.
	back := waitForFrame(t, s, channel, "server read:")
	if !strings.Contains(back, "answer-42") {
		t.Errorf("the server read something else out of the answer:\n%s", back)
	}

	// 4. THE CHANNEL IS NOT WEDGED. A channel that had answered the request itself, or
	//    swallowed the frame, shows up here as a tool table that never arrives.
	if got := termText(t, s, map[string]any{"cmd": "get " + channel + " tools", "timeout": 20}); !strings.Contains(got, "ping") {
		t.Errorf("the channel stopped answering after the request:\n%s", got)
	}
}

// TestAnEmptyReadOnAStdioChannelSaysNothingRatherThanRefusing is the other half of the
// misroute: with no frame parked, `read --frame` must answer 204 (nothing yet) rather
// than 400 (a tool name is required). "Nothing yet" and "you asked wrong" are different
// facts, and only one of them is worth retrying.
func TestAnEmptyReadOnAStdioChannelSaysNothingRatherThanRefusing(t *testing.T) {
	s := newExtensionTestServer(t)
	channel := stdioMCPExtension(t, s, "emptystub", promptStdioStub)

	// The stub only speaks when spoken to, so the channel is empty once the handshake is
	// done. `get <h> tools` first, to be sure the handshake finished: an empty read has to
	// be tested against a channel that is quiet, not one that is still starting.
	termText(t, s, map[string]any{"cmd": "get " + channel + " tools", "timeout": 20})

	got := termText(t, s, map[string]any{"cmd": "read " + channel + " --frame", "timeout": 5})
	if !strings.Contains(got, "204") {
		t.Fatalf("an empty read did not say nothing:\n%s", got)
	}
}

// waitForFrame reads one frame, retrying until it arrives.
// THE DEADLINE IS A HANG DETECTOR, NOT A BUDGET: the frame is produced by the stub
// milliseconds after the handshake, and a loaded machine costs extra iterations and
// nothing else — which is the difference between this and a sleep that asserts how fast
// the machine is.
func waitForFrame(t *testing.T, s *Server, channel, want string) string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var last string
	for {
		last = termText(t, s, map[string]any{"cmd": "read " + channel + " --frame", "timeout": 5})
		if strings.Contains(last, want) {
			return last
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %q frame within the deadline; last read:\n%s", want, last)
		}
	}
}
