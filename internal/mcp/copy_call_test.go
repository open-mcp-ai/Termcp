package mcp

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// callPipeRaw is the image the stub answers with: base64 on the wire, and not valid UTF-8
// once decoded — which is what makes the file door's `hex` mode the path that runs.
var callPipeRaw = []byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02, 0xff}

// callPipeServer is a three-tool MCP endpoint for the `call … | write …` tests: one text
// answer, one image answer, and one answer with two content blocks.
func callPipeServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		_ = json.NewDecoder(r.Body).Decode(&env)
		var res any
		switch env["method"] {
		case "initialize":
			res = map[string]any{"protocolVersion": "2024-11-05",
				"serverInfo":   map[string]any{"name": "pipe", "version": "1"},
				"capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			res = map[string]any{"tools": []any{
				map[string]any{"name": "ping", "inputSchema": map[string]any{"type": "object"}},
				map[string]any{"name": "shot", "inputSchema": map[string]any{"type": "object"}},
				map[string]any{"name": "both", "inputSchema": map[string]any{"type": "object"}},
			}}
		case "tools/call":
			params, _ := env["params"].(map[string]any)
			switch params["name"] {
			case "ping":
				res = map[string]any{"content": []any{
					map[string]any{"type": "text", "text": "pong-from-call-pipe"}}}
			case "shot":
				res = map[string]any{"content": []any{
					map[string]any{"type": "image", "mimeType": "image/png",
						"data": base64.StdEncoding.EncodeToString(callPipeRaw)}}}
			default:
				res = map[string]any{"content": []any{
					map[string]any{"type": "text", "text": "first"},
					map[string]any{"type": "text", "text": "second"}}}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": env["id"], "result": res})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// callPipeFixture mounts that endpoint as an extension with a default http channel, which
// is the address `call ext:<name> <tool>` resolves to.
func callPipeFixture(t *testing.T, s *Server) {
	t.Helper()
	srv := callPipeServer(t)
	createExtFromDoc(t, s, "pipeext", `target = "internal"`,
		`[[channel]]`, `name = "api"`, `kind = "http"`, `url = "`+srv.URL+`"`, `default = true`)
}

// THE PAIRING IS THE POINT: a tool's bytes land in a file, and the caller reads a summary.
//
// `call … | write …` is the third pairing in the table and the only one that is not a
// copy. The sink is the copy pipeline's own — `write <session> file <path>` — so the bytes
// go through the same admission, whitelist and review gate as any other write.
func TestACallPipelineWritesTheToolResultToAFile(t *testing.T) {
	s := newExtensionTestServer(t)
	callPipeFixture(t, s)
	dest := filepath.Join(t.TempDir(), "pong.txt")

	got := termText(t, s, map[string]any{
		"cmd":     "call ext:pipeext ping | write internal file " + filepath.ToSlash(dest),
		"timeout": 25,
	})
	if !strings.Contains(got, "200") || !strings.Contains(got, "wrote 19 bytes") {
		t.Fatalf("the pipeline did not answer with a summary:\n%s", got)
	}
	body, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("the tool's bytes did not land: %v\n%s", err, got)
	}
	if string(body) != "pong-from-call-pipe" {
		t.Fatalf("the file holds %q, not the tool's text", body)
	}
}

// A `data` BLOCK IS DECODED, NOT COPIED AS ITS ENVELOPE.
//
// The text door folds an image into `[image: image/png, 12 base64 chars — …]`, and a
// pipeline that wrote that string into a .png would be a file that reports success and
// does not open. So the block is base64-decoded — and its bytes are not valid UTF-8, which
// is what makes the file door's `hex` mode the path that actually runs here.
func TestACallPipelineDecodesAnImageBlock(t *testing.T) {
	s := newExtensionTestServer(t)
	callPipeFixture(t, s)
	dest := filepath.Join(t.TempDir(), "shot.png")

	got := termText(t, s, map[string]any{
		"cmd":     "call ext:pipeext shot | write internal file " + filepath.ToSlash(dest),
		"timeout": 25,
	})
	if !strings.Contains(got, "image/png") {
		t.Fatalf("the summary does not name the type that was written:\n%s", got)
	}
	body, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("the image bytes did not land: %v\n%s", err, got)
	}
	if string(body) != string(callPipeRaw) {
		t.Fatalf("the file holds %v, not the decoded image %v", body, callPipeRaw)
	}
}

// A CALLER'S ARGUMENTS TABLE IS THE CALL'S FRAME, pipeline or not.
//
// The table route (`args: {…}` with no `$` in cmd) appends its reference to the line,
// and Appending It To The End put it after `| write … file <path>` — where it filled a
// value of the sink and the line was refused. The reference belongs to the verb that
// carries the frame, which is the call on the left.
func TestACallPipelineTakesItsArgumentsFromTheTable(t *testing.T) {
	s := newExtensionTestServer(t)
	callPipeFixture(t, s)
	dest := filepath.Join(t.TempDir(), "pong.txt")

	got := termText(t, s, map[string]any{
		"cmd":     "call ext:pipeext ping | write internal file " + filepath.ToSlash(dest),
		"args":    map[string]any{"q": "why"},
		"timeout": 25,
	})
	if !strings.Contains(got, "wrote 19 bytes") {
		t.Fatalf("the table did not become the call's frame through the pipe:\n%s", got)
	}
	if body, err := os.ReadFile(dest); err != nil || string(body) != "pong-from-call-pipe" {
		t.Fatalf("the tool's bytes did not land: %v %q", err, body)
	}
}

// AN ANSWER WITH TWO BLOCKS IS NAMED, NOT GUESSED AT.
//
// Which of two blocks the file was meant to hold is not a question the bytes can answer.
// The call still succeeded, so its answer comes back with the reason — the content is not
// lost — and nothing is written.
func TestACallPipelineRefusesTwoBlocksAndKeepsTheAnswer(t *testing.T) {
	s := newExtensionTestServer(t)
	callPipeFixture(t, s)
	dest := filepath.Join(t.TempDir(), "both.txt")

	got := termText(t, s, map[string]any{
		"cmd":     "call ext:pipeext both | write internal file " + filepath.ToSlash(dest),
		"timeout": 25,
	})
	if !strings.Contains(got, "2 content blocks") || !strings.Contains(got, "text, text") {
		t.Fatalf("the refusal does not name the blocks it got:\n%s", got)
	}
	if !strings.Contains(got, "first") {
		t.Fatalf("the answer was lost when the write did not happen:\n%s", got)
	}
	if existsLocal(dest) {
		t.Fatalf("a file was written from a two-block answer: %s exists", dest)
	}
}

// A WRITE THE POLICY REFUSES KEEPS THE ANSWER, and says why on the first line.
//
// The call succeeded; the file did not happen. Answering only the refusal would lose what
// the tool said, and answering only the tool would let the caller believe the file is
// there.
func TestACallPipelineNamesARefusedWrite(t *testing.T) {
	s := newExtensionTestServer(t)
	callPipeFixture(t, s)
	dir := t.TempDir()
	callExtension(t, s, map[string]any{
		"action": "create", "name": "readonly-call", "target": "internal",
		"paths": []any{dir}, "enabled": true,
	})
	got := useExtension(t, s, "readonly-call")
	sid, _ := got["session_id"].(string)
	if sid == "" {
		t.Fatalf("extension has no session: %v", got)
	}
	dest := filepath.Join(dir, "denied.txt")

	out := termText(t, s, map[string]any{
		"cmd":     "call ext:pipeext ping | write " + sid + " file " + filepath.ToSlash(dest),
		"timeout": 25,
	})
	if !strings.Contains(out, "the write did not happen") {
		t.Fatalf("a refused write was not named:\n%s", out)
	}
	if !strings.Contains(out, "pong-from-call-pipe") {
		t.Fatalf("the tool's answer was lost when the write was refused:\n%s", out)
	}
	if existsLocal(dest) {
		t.Fatalf("the write ran despite the refusal: %s exists", dest)
	}
}

// THE SINK IS ONE SINK, so the flags refused after `read … | write …` are refused after
// `call … | write …` too — and `--send` has no answer to write at all.
func TestACallPipelineRefusesASecondSourceAndAFireAndForgetCall(t *testing.T) {
	s := newExtensionTestServer(t)
	callPipeFixture(t, s)
	for _, tc := range []struct{ cmd, want string }{
		{"call ext:pipeext ping | write internal", "must be `write <session> file <path>`"},
		{"call ext:pipeext ping | write internal file /tmp/x --data hi", "a second source"},
		{"call ext:pipeext --send ping | write internal file /tmp/x", "--send"},
	} {
		got := termText(t, s, map[string]any{"cmd": tc.cmd, "timeout": 25})
		if !strings.Contains(got, tc.want) {
			t.Errorf("%q was not refused with %q:\n%s", tc.cmd, tc.want, got)
		}
	}
}

// DRY-RUN SAYS WHAT THE HANDLER WOULD SAY. The sink is shared, so its refusal is the
// preview's verdict rather than a green "valid-syntax" the real call contradicts.
func TestACallPipelineSinkRefusalIsAlsoTheDryRunVerdict(t *testing.T) {
	s := newExtensionTestServer(t)
	callPipeFixture(t, s)
	got := termText(t, s, map[string]any{
		"cmd":     "call ext:pipeext ping | write internal",
		"dry_run": true,
		"timeout": 10,
	})
	if !strings.Contains(got, "Verdict: invalid") || !strings.Contains(got, "must be `write <session> file <path>`") {
		t.Fatalf("dry-run blessed a sink the handler refuses:\n%s", got)
	}
}

// A PIPELINE REFUSAL CARRIES NO VERB EXAMPLE. The statement's Op is the verb on the left,
// so the copyable line came back as `read a1f3:1 --grep …` — an example with no `|` in it,
// printed under a refusal about a pipe (dogfood round 15 re-check).
func TestAPipeSinkRefusalPrintsNoVerbExample(t *testing.T) {
	s := newExtensionTestServer(t)
	callPipeFixture(t, s)
	got := termText(t, s, map[string]any{
		"cmd":     "call ext:pipeext ping | write internal file /tmp/x --mode 0644",
		"timeout": 25,
	})
	if !strings.Contains(got, "is a different operation, not a destination") {
		t.Fatalf("a chmod on a pipe sink was not refused as an operation:\n%s", got)
	}
	if strings.Contains(got, "Example:") {
		t.Errorf("a pipeline refusal printed the left verb's example:\n%s", got)
	}
}
