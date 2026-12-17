package tui

import (
	"context"
	"net"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/config"
	"github.com/open-mcp-ai/termcp/core"
)

// freePort asks the OS for a port nothing is listening on, then gives it back:
// the point is an endpoint where nothing answers, which is what a "no instance
// here" refusal is about.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

// TestRunRefusesWhenNothingAnswers pins --no-start: the client reports the
// endpoint and the command that would start one, and refuses to launch.
func TestRunRefusesWhenNothingAnswers(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Host, cfg.Port = "127.0.0.1", freePort(t)

	err := Run(context.Background(), Options{Config: cfg, NoStart: true})
	if err == nil {
		t.Fatal("Run started an instance despite --no-start")
	}
	msg := err.Error()
	for _, want := range []string{"没有 Termcp 实例", "termcp daemon start", "--no-start"} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal misses %q:\n%s", want, msg)
		}
	}
	if !strings.Contains(msg, "127.0.0.1") {
		t.Errorf("refusal does not name the endpoint it probed:\n%s", msg)
	}
}

// TestRunExplainsAMissingUISocket pins the headless case: an instance that
// answers but has no /api/ui/ws is reported as such — with the reason and the
// alternative — rather than retried over REST.
func TestRunExplainsAMissingUISocket(t *testing.T) {
	if testing.Short() {
		t.Skip("starts an SSH server and a listener")
	}
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Headless = true // no browser UI, so no UI WebSocket
	srv, err := core.New(core.Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("core.Start: %v", err)
	}
	t.Cleanup(func() { srv.Close("test done") })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// Point Run at that listener by host/port: it probes over HTTP, which is
	// the path a user's --host/--port takes.
	host, port, err := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Host = host
	cfg.Port, err = strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}

	err = Run(context.Background(), Options{Config: cfg, NoStart: true})
	if err == nil {
		t.Fatal("Run attached to an instance that has no UI WebSocket")
	}
	msg := err.Error()
	for _, want := range []string{"没有 UI WebSocket", "--headless", "termcp daemon start"} {
		if !strings.Contains(msg, want) {
			t.Errorf("headless refusal misses %q:\n%s", want, msg)
		}
	}
}
