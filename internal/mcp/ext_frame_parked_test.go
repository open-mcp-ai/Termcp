package mcp

import (
	"strings"
	"testing"
)

// A TOOL'S TEXT OVER THE WINDOW IS PARKED, NOT EATEN (issue #407).
//
// The receipt has always said `read <handle> --frame` hands the frame out whole, but the
// wait that produced the reply had already consumed it — its cursor had moved past — so
// the reader got somebody else's frame and then 204. The receipt named a reader that
// could never find these bytes. The fix parks the frame before promising it; this test is
// the promise, kept: the very next `read --frame` is the frame the receipt named.
const bigToolStub = `
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([^,}]*\).*/\1/p')
  [ -z "$id" ] && continue
  method=$(printf '%s' "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  case "$method" in
    initialize)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"big317","version":"1"}}}\n' "$id" ;;
    tools/list)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"big317","description":"returns a long text","inputSchema":{"type":"object"}}]}}\n' "$id" ;;
    tools/call)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"%s"}]}}\n' "$id" "$(printf 'x%.0s' $(seq 1 600))" ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id" ;;
  esac
done
`

func TestAToolTextOverTheWindowIsParkedForReadFrame(t *testing.T) {
	s := newExtensionTestServer(t)
	h := stdioMCPExtension(t, s, "big317", bigToolStub)

	got := termText(t, s, map[string]any{
		"cmd": "call " + h + " big317", "timeout": 20, "bytes_limit": 200,
	})
	if !strings.HasPrefix(got, "TERM/1 200") {
		t.Fatalf("the tool call did not answer:\n%s", got)
	}
	if strings.Contains(got, "xxxxxxxxxx") {
		t.Fatalf("a reply over the window was shown anyway:\n%s", got)
	}
	for _, want := range []string{"over the 200-byte window", "read " + h + " --frame"} {
		if !strings.Contains(got, want) {
			t.Errorf("the receipt is missing %q:\n%s", want, got)
		}
	}

	// THE PROMISE IS KEPT: the next frame off the channel is this frame, whole.
	frame := termText(t, s, map[string]any{"cmd": "read " + h + " --frame", "timeout": 5})
	if !strings.HasPrefix(frame, "TERM/1 200") {
		t.Fatalf("read --frame did not hand out the parked frame:\n%s", frame)
	}
	if !strings.Contains(frame, strings.Repeat("x", 600)) {
		t.Errorf("read --frame did not return the frame the receipt named:\n%s", frame)
	}
}
