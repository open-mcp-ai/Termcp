package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/forward"
	"github.com/open-mcp-ai/termcp/mcp"
)

func TestHandlerArgBounds(t *testing.T) {
	s := newTestServer(t)
	type handler func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)
	// An absent session lets valid sizes reach lookup without actually creating
	// a 4096-column terminal or binding a privileged port on the runner.
	for _, tc := range []struct {
		name     string
		min, max int
		call     handler
	}{
		{"limit", 1, 10000, s.handleFileRead}, {"depth", 1, 10, s.handleFileRead},
		{"grep_limit", 1, 5000, s.handleFileRead}, {"context", 0, 20, s.handleFileRead},
		{"duration_seconds", 1, 86400, s.handleNotifyUser},
		{"rows", 1, 4096, s.handleResizePty}, {"cols", 1, 4096, s.handleResizePty},
		{"port", 1, 65535, s.handleCreateSSHConfig}, {"jump_port", 1, 65535, s.handleCreateSSHConfig},
		{"dial_timeout_seconds", 1, 600, s.handleCreateSSHConfig}, {"jump_dial_timeout_seconds", 1, 600, s.handleCreateSSHConfig},
		{"remote_port", 1, 65535, s.handleLocalForward}, {"local_port", 1, 65535, s.handleLocalForward},
		{"remote_port", 1, 65535, s.handleRemoteForward}, {"local_port", 1, 65535, s.handleRemoteForward},
		{"local_port", 1, 65535, s.handleDynamicForward},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, n := range []float64{float64(tc.min - 1), float64(tc.min), float64(tc.max), float64(tc.max + 1), 10000000, 99999, 4294967320, 1.5} {
				args := map[string]any{
					"session_id": "missing", "shell_id": "missing:1", "remote_path": ".",
					"remote_host": "localhost", "remote_port": 22, "local_port": 22,
					"name": fmt.Sprintf("test-%s-%.0f", tc.name, n), "message": "test",
					"host": "example.invalid", "user": "test", "password": "test",
					"jump_host": "jump.invalid", "jump_user": "test", "jump_password": "test",
				}
				if tc.name == "duration_seconds" {
					delete(args, "session_id")
				}
				args[tc.name] = n
				res, err := tc.call(context.Background(), makeRequest(args))
				if err != nil {
					t.Fatal(err)
				}
				valid := n >= float64(tc.min) && n <= float64(tc.max) && n != 1.5
				if valid && !res.IsError {
					continue
				}
				if !res.IsError {
					t.Fatalf("accepted %s=%v", tc.name, n)
				}
				code, msg := decodeToolError(t, res)
				if valid {
					if !strings.Contains(msg, "missing") {
						t.Errorf("%s=%v: %s %s", tc.name, n, code, msg)
					}
				} else if code != CodeInvalidArgument || !strings.Contains(msg, fmt.Sprintf("%s must be between %d and %d", tc.name, tc.min, tc.max)) {
					t.Errorf("%s=%v: %s %s", tc.name, n, code, msg)
				}
			}
		})
	}
}

func TestInvalidPortsNeverBind(t *testing.T) {
	s := newTestServer(t)
	s.forwardMgr = forward.NewForwardManager()
	s.sessMgr.AddOnDeadHook(s.forwardMgr.CloseBySession)
	sid, _ := startTestSession(t, s)
	for _, port := range []int{0, 99999} {
		for _, flags := range []string{"--dynamic --local-port", "--remote-port 22 --local-port", "--remote-port"} {
			cmd := fmt.Sprintf("open %s forward %s %d", sid, flags, port)
			got := termText(t, s, map[string]any{"cmd": cmd})
			if !statusLineIs(got, "400") || len(s.forwardMgr.List()) != 0 {
				t.Errorf("%s: %s", cmd, got)
			}
		}
	}
}

func TestArgDefaults(t *testing.T) {
	if r, c, err := boundedPtySize(nil); err != nil || r != 24 || c != 80 {
		t.Errorf("default size %dx%d: %v", r, c, err)
	}
	if d, err := parseDialArgs(nil); err != nil || d != (dialArgs{22, 30, 22, 30}) {
		t.Errorf("dial defaults %+v: %v", d, err)
	}
	if p, err := listenerPort(nil); err != nil || p != 0 {
		t.Errorf("default listener %d: %v", p, err)
	}
}
