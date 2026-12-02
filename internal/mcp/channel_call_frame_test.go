package mcp

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/term/directive"
)

// TestChannelCallTakesOnlyRawFrames pins the rule from issue #271:
// `call <channel>` is an unmanaged byte pipe, not a peer. It accepts only raw
// JSON-RPC frames — never a tool-name form.
//
// EXCEPT ON THE ONE KIND OF CHANNEL THAT DECLARED ITSELF A PEER. Issue #316 gave an
// extension's stdio MCP channel the tool form, because the template says what runs on
// it; an unmanaged pipe stays raw-only, because anything at all may be running. So the
// contract this test holds is TWO-SIDED: neither half may be dropped, and neither may
// bleed into the other. It used to pin "no tool form for a channel" flat, which was true
// until #316 and would now forbid the feature rather than the mistake.
//
// This test pins both halves:
//  1. The help must state which channel takes what — a raw-frames-only pipe, and the
//     declared exception, with neither presented as the general rule.
//  2. A tool-name form against an UNMANAGED channel is refused with 400 rather than
//     silently sent or misrouted.
//  3. A raw JSON-RPC frame round-trips normally.
func TestChannelCallTakesOnlyRawFrames(t *testing.T) {
	// 1. HELP TEXT CONTRACT: call's usage line and open's help must not promise
	//    a tool-name form for a channel.
	op, ok := directive.Lookup("call")
	if !ok {
		t.Fatal("no directive `call`")
	}
	if strings.Contains(op.Usage, "<tool|frame>") {
		t.Errorf("call usage advertises <tool|frame> for a channel; a channel takes one or the other per its kind:\n%s", op.Usage)
	}
	openOp, ok := directive.Lookup("open")
	if !ok {
		t.Fatal("no directive `open`")
	}
	// BOTH SIDES MUST BE ON THE PAGE. The old rule was one sentence ("a channel is not a
	// peer"); the real rule is a pipe that carries frames and a declared MCP channel that
	// also answers tool names. Help that states only the first sends a caller to write
	// hand-rolled JSON against a server that already had a table, and help that states only
	// the second makes `call <pipe> <word>` look legal.
	for _, want := range []string{
		"A PLAIN CHANNEL CARRIES RAW FRAMES ONLY",
		"AN EXTENSION'S STDIO CHANNEL IS THE ONE EXCEPTION",
	} {
		if !strings.Contains(openOp.Detail, want) {
			t.Errorf("open help is missing %q, so it presents one channel kind as the general rule:\n%s", want, openOp.Detail)
		}
	}

	// 2. RUNTIME CONTRACT: tool-name form is refused.
	s := newTestServer(t)
	script := writeScript(t, `read line; printf '%s\n' '{"jsonrpc":"2.0","id":3,"result":{"ok":true}}'`)
	h := openPipe(t, s, "sh "+script)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	bad := termText(t, s, map[string]any{
		"cmd":     `call ` + h + ` team $1`, "args": []any{`{"cmd":"help"}`},
		"timeout": 5,
	})
	if !strings.HasPrefix(bad, "TERM/1 400") {
		t.Fatalf("tool-name form against a channel must be refused with 400:\n%s", bad)
	}
	if !strings.Contains(bad, "the frame is not JSON") {
		t.Errorf("refusal should explain the frame is not JSON:\n%s", bad)
	}

	// 3. RUNTIME CONTRACT: raw JSON-RPC frame round-trips.
	okReply := termText(t, s, map[string]any{
		"cmd":     `call ` + h + ` $1`, "args": []any{`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"team","arguments":{"cmd":"help"}}}`},
		"timeout": 5,
	})
	if !strings.HasPrefix(okReply, "TERM/1 200") {
		t.Fatalf("raw JSON-RPC frame must succeed:\n%s", okReply)
	}
	if !strings.Contains(okReply, `"result"`) {
		t.Errorf("reply missing result payload:\n%s", okReply)
	}
}
