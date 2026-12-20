package mcp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/internal/approval"
	"github.com/open-mcp-ai/termcp/term/directive"
)

func gateFixture(t *testing.T, data string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "input.json")
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLocalGateValues(t *testing.T) {
	const data = "first-private-line\nsecond-private-line"
	got := termText(t, newExtensionTestServer(t), map[string]any{"cmd": "edit ext sample --values $1", "args": []any{"@" + gateFixture(t, data)}})
	if !strings.Contains(got, "TERM/1 400") || !strings.Contains(got, "JSON object") {
		t.Fatalf("wrong refusal %s", got)
	}
	for _, line := range strings.Split(data, "\n") {
		if strings.Contains(got, line) {
			t.Error("400 echoed a file line")
		}
	}
	if !strings.Contains(got, fmt.Sprintf("got %d bytes", len(data))) {
		t.Error("missing byte count")
	}
}

func downloadRequest(t *testing.T, sid string) map[string]any {
	return argsOf("session_id", sid, "remote_path", "source", "mode", "file", "local_path", filepath.Join(t.TempDir(), "out"))
}

func TestLocalGateDownload(t *testing.T) {
	s := newTestServer(t)
	sid := guardTestSession(t, s, []string{"file_read"}, nil)
	dst := filepath.Join(t.TempDir(), "out")
	got := termText(t, s, map[string]any{"cmd": "read " + sid + " file source --mode file --local-path $1", "args": []any{dst}})
	if !strings.Contains(got, "TERM/1 403") || !strings.Contains(got, "file.write") {
		t.Error("directive missing file.write refusal")
	}
	bad, _ := s.checkAdmission(context.Background(), "file_read", makeRequest(downloadRequest(t, sid)))
	if bad == nil {
		t.Fatal("read-only session admitted a local write")
	}
	if code, msg := decodeToolError(t, bad); code != CodeForbidden || !strings.Contains(msg, "file.write") {
		t.Fatal(code, msg)
	}
}

func TestLocalGateReview(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startGatedSession(t, s, 1, time.Minute)
	args := downloadRequest(t, sid)
	_, held := s.checkAdmission(context.Background(), "file_read", makeRequest(args))
	q := s.sessMgr.Get(sid).ApprovalQueue().List()
	if !held || len(q) != 1 || q[0].Kind != approval.KindFileWrite || !strings.Contains(q[0].Summary, fmt.Sprintf("%q", args["local_path"])) {
		t.Fatal("download missing from file-write review")
	}
}

func TestLocalGateExt(t *testing.T) {
	s := newExtensionTestServer(t)
	for _, tail := range []string{"../../other", "/absolute"} {
		_, fail := s.callTool(context.Background(), "file_read", argsOf("session_id", "missing", "remote_path", "ext:sample/"+tail))
		if fail == nil || fail.code != CodeForbidden || !strings.Contains(fail.msg, "extension directory") {
			t.Errorf("%s escaped the extension boundary", tail)
		}
	}
	dir, err := s.extensions.Store().Dir("sample")
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := s.resolveExtPath("ext:sample/a/b/c/file"); !ok || p != filepath.Join(dir, "a/b/c/file") {
		t.Fatal("deep path refused")
	}
}

func TestLocalGateFrame(t *testing.T) {
	const body = `{"jsonrpc":"2.0","method":"ping"}`
	p := gateFixture(t, body)
	for _, tc := range []struct {
		name         string
		allow, paths []string
		want         string
	}{
		{"denied", []string{"file_write"}, nil, "file.read"},
		{"outside", []string{"file_read"}, []string{t.TempDir()}, "outside"},
		{"allowed", []string{"file_read"}, []string{filepath.Dir(p)}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t)
			sid := guardTestSession(t, s, tc.allow, tc.paths)
			for _, stmt := range []directive.Statement{
				{Target: sid, Kind: "mcp", Flags: map[string]*string{"file": &p}},
				{Target: sid, Kind: "mcp", Payload: "@" + p},
			} {
				got, bad := s.callFrameBytes(context.Background(), stmt)
				if tc.want == "" {
					if bad != nil || got != body {
						t.Errorf("allowed frame failed %v", bad)
					}
				} else if bad == nil || bad.Code != 403 || !strings.Contains(bad.Body, tc.want) || got != "" {
					t.Errorf("missing %s refusal for payload form=%t", tc.want, stmt.Payload != "")
				}
			}
		})
	}
}

func TestLocalGateDisabled(t *testing.T) {
	s := newExtensionTestServer(t)
	sid := guardTestSession(t, s, []string{"file_read", "file_write"}, nil)
	s.NoInternal = true
	if got := termText(t, s, map[string]any{"cmd": "read " + sid + " file ext:sample/data"}); !strings.Contains(got, "--no-internal") {
		t.Errorf("ext path missing --no-internal refusal %s", got)
	}
	p := gateFixture(t, "{}")
	bad, _ := s.checkAdmission(context.Background(), "file_read", makeRequest(downloadRequest(t, sid)))
	if bad == nil || !strings.Contains(bad.Content[0].Text, "--no-internal") {
		t.Error("download missing --no-internal refusal")
	}
	_, slot := s.callFrameBytes(context.Background(), directive.Statement{Target: sid, Kind: "mcp", Flags: map[string]*string{"file": &p}})
	if slot == nil || slot.Code != 403 || !strings.Contains(slot.Body, "--no-internal") {
		t.Error("frame missing --no-internal refusal")
	}
	for _, cmd := range []string{"edit ext sample --values $1", "create ext sample --template $1"} {
		got := termText(t, s, map[string]any{"cmd": cmd, "args": []any{"@" + p}})
		if !strings.Contains(got, "--no-internal") {
			t.Errorf("%s missing --no-internal refusal %s", cmd, got)
		}
	}
}
