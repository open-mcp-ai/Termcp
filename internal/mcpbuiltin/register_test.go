package mcpbuiltin

import (
	"bufio"
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/open-mcp-ai/termcp/internal/sshserver"
	"github.com/open-mcp-ai/termcp/mcp"
	"github.com/open-mcp-ai/termcp/pkg/mcpbridge"
)

const initMessage = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"builtintest","version":"0.0.1"}}}`

// newMCPEndpoint serves a real streamable-HTTP MCP server with one echo tool,
// at the /stream path termcp mounts. The relay is a client of it, so a real
// server is what makes this an interoperability check.
func newMCPEndpoint(t *testing.T) string {
	t.Helper()
	srv := mcp.NewServer("builtintest", "0.0.1", "", mcp.Hooks{})
	srv.AddTool(
		mcp.NewTool("echo", mcp.WithString("text"), mcp.WithRequired("text")),
		func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			text, _ := req.GetArguments()["text"].(string)
			return mcp.NewToolResultText("echo:" + text), nil
		},
	)
	ts := httptest.NewServer(mcp.NewStreamableHTTPServer(srv))
	t.Cleanup(ts.Close)
	return ts.URL + "/stream"
}

// The whole point of the built-in command: a session that asks for it is served
// in-process, so no program is looked up on the host and the relay's stdio is
// the SSH channel's.
func TestBuiltinCommandOverInternalSSH(t *testing.T) {
	mcpURL := newMCPEndpoint(t)

	srv := sshserver.New()
	Register(srv, nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Stop() })

	sess := startBuiltinSession(t, srv)
	defer sess.Close()

	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	// The name is not a program on this host, and that is the point: the internal
	// server intercepts it before any exec, so the only thing that can answer is
	// the handler registered above.
	if err := sess.Start(mcpbridge.BuiltinCommand + " " + mcpURL); err != nil {
		t.Fatalf("start builtin: %v", err)
	}

	replies := make(chan string, 8)
	go func() {
		br := bufio.NewReader(stdout)
		for {
			line, err := br.ReadString('\n')
			if strings.TrimSpace(line) != "" {
				replies <- strings.TrimSpace(line)
			}
			if err != nil {
				close(replies)
				return
			}
		}
	}()

	for _, msg := range []string{
		initMessage,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"text":"in-process"}}}`,
	} {
		if _, err := io.WriteString(stdin, msg+"\n"); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	var callReply string
	deadline := time.After(15 * time.Second)
	for callReply == "" {
		select {
		case line, ok := <-replies:
			if !ok {
				t.Fatal("the built-in bridge closed stdout before answering tools/call")
			}
			if strings.Contains(line, `"id":2`) {
				callReply = line
			}
		case <-deadline:
			t.Fatal("the built-in bridge produced no tools/call reply")
		}
	}
	if !strings.Contains(callReply, "echo:in-process") {
		t.Fatalf("tool result = %s", callReply)
	}
}

// A built-in that cannot make sense of its argv must say so and exit, not hold
// the channel open: the reconciler reads the process's stderr into the failure
// reason, and a session that hangs produces no reason at all.
func TestBuiltinCommandRejectsBadArgs(t *testing.T) {
	srv := sshserver.New()
	Register(srv, nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Stop() })

	sess := startBuiltinSession(t, srv)
	defer sess.Close()

	var stderr strings.Builder
	sess.Stderr = &stderr
	if err := sess.Run(mcpbridge.BuiltinCommand); err == nil {
		t.Fatal("a built-in with no endpoint should fail")
	}
	if !strings.Contains(stderr.String(), "endpoint URL is required") {
		t.Errorf("stderr = %q, want the parse error", stderr.String())
	}
}

// Registering a command is what makes it built in; a nil handler or a blank
// name must not take the name away from the host's PATH.
func TestRegisterIgnoresNil(t *testing.T) {
	srv := sshserver.New()
	Register(nil, nil)
	if h := srv.BuiltinForTest(""); h != nil {
		t.Error("an empty name must not be registered")
	}
	if h := srv.BuiltinForTest(mcpbridge.BuiltinCommand); h != nil {
		t.Error("Register(nil, nil) must register nothing")
	}
}

// startBuiltinSession dials the internal server and opens one session channel,
// the way a session manager does.
func startBuiltinSession(t *testing.T, srv *sshserver.Server) *ssh.Session {
	t.Helper()
	cfg, err := srv.MintClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := srv.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	c, chans, reqs, err := ssh.NewClientConn(conn, "inmem", cfg)
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	client := ssh.NewClient(c, chans, reqs)
	t.Cleanup(func() { client.Close() })
	sess, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	return sess
}
