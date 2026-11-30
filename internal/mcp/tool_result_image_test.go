package mcp

// A PICTURE RETURNED BY A TOOL IS NOT TEXT. The fold is unavoidable at the text door
// (a status line and headers are strings), the loss is not: `[image: image/jpeg, 10.4 KB
// base64]` named a size and no way to reach the bytes, and it was the whole of what a
// client that CAN render an image block ever received.

import (
	"encoding/json"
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
