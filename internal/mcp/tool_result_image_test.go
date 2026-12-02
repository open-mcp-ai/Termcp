package mcp

// A PICTURE RETURNED BY A TOOL IS NOT TEXT. The fold is unavoidable at the text door
// (a status line and headers are strings), the loss is not: `[image: image/jpeg, 10.4 KB
// base64]` named a size and no way to reach the bytes, and it was the whole of what a
// client that CAN render an image block ever received.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/term/envelope"
)

func TestUnpackToolResultNamesTheFrameForNonTextContent(t *testing.T) {
	reply := `{"jsonrpc":"2.0","id":1,"result":{"content":[` +
		`{"type":"text","text":"fetched"},` +
		`{"type":"image","mimeType":"image/jpeg","data":"AAAA"},` +
		`{"type":"resource"}]}}`

	body, media, isError, ok := unpackToolResult(reply, "frame 7: `read a1 mcp:1 --at 7 --raw --bytes 900`")
	if !ok || isError {
		t.Fatalf("ok=%v isError=%v", ok, isError)
	}
	for _, want := range []string{"fetched", "image: image/jpeg", "4 base64 chars", "--at 7 --raw", "[resource]"} {
		if !contains(body, want) {
			t.Fatalf("body %q does not name %q", body, want)
		}
	}
	if contains(body, "AAAA") {
		t.Fatalf("base64 leaked into the text door: %q", body)
	}
	if len(media) != 1 || media[0].MIME != "image/jpeg" || media[0].Data != "AAAA" {
		t.Fatalf("media = %+v, want the image block carried whole", media)
	}
}

// The wire shape is the point: a client renders `content`, so an image has to arrive as
// its own block with type, mimeType and data — text alone cannot carry a picture.
func TestToolResultCarriesTheImageBlock(t *testing.T) {
	slot := envelope.Slot{
		Code: 200,
		Body: "[image: image/jpeg, 4 base64 chars — frame 7]",
		Media: []envelope.Media{{
			Type: "image",
			MIME: "image/jpeg",
			Data: "AAAA",
		}, {
			// An audio block is the same shape and a different type; relabelling it
			// `image` is what a hardcoded NewImageContent did.
			Type: "audio",
			MIME: "audio/wav",
			Data: "BBBB",
		}},
	}
	raw, err := json.Marshal(toolResult(envelope.Reply{Slots: []envelope.Slot{slot}}))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Content) != 3 {
		t.Fatalf("content = %s, want a text block and two data blocks", raw)
	}
	img := doc.Content[1]
	if img["type"] != "image" || img["mimeType"] != "image/jpeg" || img["data"] != "AAAA" {
		t.Fatalf("image block = %v", img)
	}
	if _, ok := img["text"]; ok {
		t.Fatalf("image block carries a text field: %v", img)
	}
	if audio := doc.Content[2]; audio["type"] != "audio" || audio["mimeType"] != "audio/wav" {
		t.Fatalf("audio block = %v, want its own type", audio)
	}
	// The window still owns the cost: applyTotalCap drops media that does not fit.
	over := slot
	trimmed := termReply{win: termArgs{TotalBytesLimit: 2}}.
		applyTotalCap([]envelope.Slot{over})
	if len(trimmed[0].Media) != 0 {
		t.Fatalf("media survived a 2-byte total cap: %+v", trimmed[0].Media)
	}
}

// A resource block used to render as `[resource]`: the uri, the mime and any inline
// text were all dropped, which is a name where the caller needed a file.
func TestUnpackToolResultNamesAResource(t *testing.T) {
	reply := `{"jsonrpc":"2.0","id":1,"result":{"content":[` +
		`{"type":"resource","resource":{"uri":"file:///tmp/a.txt","mimeType":"text/plain","text":"body"}},` +
		`{"type":"resource","resource":{"uri":"file:///tmp/b.bin","mimeType":"application/octet-stream","blob":"ZZZZ"}}]}}`

	body, media, _, ok := unpackToolResult(reply, "frame 9")
	if !ok {
		t.Fatal("not a tool result")
	}
	for _, want := range []string{"file:///tmp/a.txt", "text/plain", "body", "file:///tmp/b.bin", "4 base64 chars", "frame 9"} {
		if !contains(body, want) {
			t.Fatalf("body %q does not name %q", body, want)
		}
	}
	// A resource blob is not invented as a client block this package has no type for;
	// it stays in the frame log and the body points at it.
	if len(media) != 0 {
		t.Fatalf("resource blob became media: %+v", media)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// A PICTURE THE BUDGET TOOK MUST SAY SO (issue #363).
//
// Dropping the block was silent, so "the cap ate your image" and "this client does not
// render image blocks" arrived as the same folded line — and the line's own advice
// (`read … --raw --bytes N`) returns base64 TEXT, which is not a picture. The caller was
// left with a tool that promises a native ImageContent and a reply that never contains one.
func TestAMediaBlockTheBudgetTookSaysWhatToRaise(t *testing.T) {
	const base64Len = 1518832
	slot := envelope.Slot{
		Code: 200,
		Body: "[image: image/gif, 1518832 base64 chars — read 8ded mcp:1 --at 128 --raw --bytes 1519295]",
		Media: []envelope.Media{{
			Type: "image", MIME: "image/gif", Data: strings.Repeat("A", base64Len),
		}},
	}

	// THE DEFAULT PATH, which is where the report came from: 32768 is smaller than any
	// real photograph's base64, so this is what the tool returns for one.
	tight := termReply{win: termArgs{TotalBytesLimit: 32768}}.applyTotalCap([]envelope.Slot{slot})
	if len(tight[0].Media) != 0 {
		t.Fatalf("media survived a 32768-byte cap: %d blocks", len(tight[0].Media))
	}
	header := tight[0].Headers["Media"]
	if header == "" {
		t.Fatalf("the drop is still silent:\n%s", tight[0].Body)
	}
	for _, want := range []string{"image/gif", "1518832", "32768", "total_bytes_limit="} {
		if !strings.Contains(header, want) {
			t.Errorf("the header does not name %q: %s", want, header)
		}
	}
	// THE NUMBER IT NAMES IS ONE THAT WORKS, not a restatement of the failure: re-running
	// with exactly what it says has to deliver the block.
	var raise int
	if _, err := fmt.Sscanf(header[strings.Index(header, "total_bytes_limit="):], "total_bytes_limit=%d", &raise); err != nil {
		t.Fatalf("the header names no number to raise to: %s", header)
	}
	roomy := termReply{win: termArgs{TotalBytesLimit: raise}}.applyTotalCap([]envelope.Slot{slot})
	if len(roomy[0].Media) != 1 {
		t.Fatalf("re-running with the advertised total_bytes_limit=%d still withheld the image", raise)
	}
	if h := roomy[0].Headers["Media"]; h != "" {
		t.Errorf("a delivered image still carries the withheld header: %s", h)
	}

	// AND THE BODY STOPS POINTING AT THE TEXT DOOR. `read --raw` answers with base64
	// text, so a caller that followed it would still not have the picture.
	if strings.Contains(tight[0].Body, "--raw") {
		t.Errorf("the folded line still invites the text door:\n%s", tight[0].Body)
	}
	if !strings.Contains(tight[0].Body, "withheld") || !strings.Contains(tight[0].Body, "total_bytes_limit") {
		t.Errorf("the folded line does not say why it is empty:\n%s", tight[0].Body)
	}
	// The fact that was already true stays true: the bytes are in the frame log, and the
	// type, the mime and the size are still named.
	for _, want := range []string{"image/gif", "1518832 base64 chars"} {
		if !strings.Contains(tight[0].Body, want) {
			t.Errorf("the folded line lost %q:\n%s", want, tight[0].Body)
		}
	}
}

// THE WHOLE WAY, ON A REAL CHANNEL: a tool returns a picture larger than the default
// budget, and what the caller reads names the number that would have delivered it.
//
// The unit test above pins the cap; this one pins that the cap is where a picture from an
// MCP tool actually goes — `call <channel> <tool>` builds the slot, the window trims it,
// and the reply a caller sees is the one that has to explain itself.
func TestAPictureOverTheDefaultBudgetExplainsItselfOnTheWire(t *testing.T) {
	// 40 000 base64 chars: over the 32768 default, like every real photograph.
	body := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([^,}]*\).*/\1/p')
  [ -z "$id" ] && continue
  method=$(printf '%s' "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  case "$method" in
    initialize) printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"pic","version":"1"}}}\n' "$id" ;;
    tools/list) printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"read_image","inputSchema":{"type":"object"}}]}}\n' "$id" ;;
    tools/call)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"image","mimeType":"image/gif","data":"' "$id"
      i=0; while [ $i -lt 40000 ]; do printf 'A'; i=$((i+1)); done
      printf '"}]}}\n' ;;
  esac
done
`
	s := newExtensionTestServer(t)
	h := stdioMCPExtension(t, s, "pic363", body)

	got := termText(t, s, map[string]any{"cmd": "call " + h + " read_image {}", "timeout": 20})
	if !strings.HasPrefix(got, "TERM/1 200") && !strings.HasPrefix(got, "TERM/1 206") {
		t.Fatalf("the call did not answer:\n%s", got)
	}
	if !strings.Contains(got, "Media: ") {
		t.Fatalf("a withheld picture arrived with no word about it:\n%s", got)
	}
	if !strings.Contains(got, "total_bytes_limit=4") {
		t.Errorf("the header does not name a budget that fits:\n%s", got)
	}
	// THE TEXT DOOR IS NOT THE ANSWER, and the body must stop pretending it is.
	if strings.Contains(got, "--raw") {
		t.Errorf("the folded line still sends the caller to base64 text:\n%s", got)
	}
}
