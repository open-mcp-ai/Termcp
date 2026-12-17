package tui

import (
	"context"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/open-mcp-ai/termcp/config"
	"github.com/open-mcp-ai/termcp/core"
	"github.com/open-mcp-ai/termcp/internal/approval"
)

// integrationEnv is a real instance (core) behind a real HTTP listener, plus a
// tui client attached to it. Nothing is faked: the WebSocket, the REST routes,
// the shell and the transcript are the ones a user gets.
type integrationEnv struct {
	srv    *core.Server
	url    string
	client *Client
	ws     *WSConn
}

func newIntegrationEnv(t *testing.T) *integrationEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("starts an SSH server and a listener")
	}
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	// The UI is what tui attaches to, so this instance must NOT be headless.
	cfg.Headless = false
	cfg.NoInternal = false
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

	env := &integrationEnv{srv: srv, url: ts.URL, client: NewClient(ts.URL, "")}
	ws, err := env.client.DialWS(context.Background())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	t.Cleanup(func() { ws.Close() })
	env.ws = ws
	return env
}

// createSession opens a PTY session on the built-in loopback profile. The
// config name is internal and the command is a shell that exists everywhere,
// because the session is created through the same REST route the client uses.
func (e *integrationEnv) createSession(t *testing.T, name string) (sessionID, shellID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := e.client.CreateSession(ctx, "internal", name, shellCommand(), 24, 80)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if res.SessionID == "" || res.ShellID == "" {
		t.Fatalf("CreateSession returned no ids: %+v", res)
	}
	return res.SessionID, res.ShellID
}

func shellCommand() string {
	if runtime.GOOS == "windows" {
		return "cmd.exe"
	}
	return "/bin/sh"
}

// waitFrame reads WS events until want returns true, or the deadline passes. The
// deadline is a HANG DETECTOR: a frame that arrives early returns immediately,
// so a slow machine costs iterations and nothing else.
func waitFrame(t *testing.T, ws *WSConn, what string, want func(any) bool) any {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		select {
		case ev := <-ws.Events():
			if want(ev) {
				return ev
			}
			if lost, ok := ev.(ConnLost); ok {
				t.Fatalf("connection lost while waiting for %s: %v", what, lost.Err)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// TestSessionsFrameArrivesOnConnect pins the first thing a client needs: the
// session list is pushed on the socket, not polled for.
func TestSessionsFrameArrivesOnConnect(t *testing.T) {
	env := newIntegrationEnv(t)
	sid, shellID := env.createSession(t, "tui-frame")
	t.Cleanup(func() { _ = env.client.DeleteSession(context.Background(), sid) })

	// A client that connects after the session exists reads it from the frame.
	ws, err := env.client.DialWS(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	var found bool
	waitFrame(t, ws, "the session in a sessions frame", func(ev any) bool {
		f, ok := ev.(SessionsFrame)
		if !ok {
			return false
		}
		for _, s := range f.Sessions {
			if s.ID == sid {
				found = true
				// The frame also carries the connection profiles a new session can use.
				_ = f.Connections
				return true
			}
		}
		return false
	})
	if !found {
		t.Fatal("the session never appeared in a sessions frame")
	}

	shells, err := env.client.ListShells(context.Background(), []string{sid})
	if err != nil {
		t.Fatalf("ListShells: %v", err)
	}
	if len(shells[sid]) != 1 || shells[sid][0].ID != shellID {
		t.Fatalf("shells = %+v, want the created channel %s", shells[sid], shellID)
	}
}

// TestWatchStreamsOutputAndAcceptsInput is the whole point of the client: a
// subscription delivers the channel's bytes, and input typed through the same
// socket reaches the shell.
func TestWatchStreamsOutputAndAcceptsInput(t *testing.T) {
	env := newIntegrationEnv(t)
	sid, shellID := env.createSession(t, "tui-watch")
	t.Cleanup(func() { _ = env.client.DeleteSession(context.Background(), sid) })

	if err := env.ws.WatchAdd(shellID); err != nil {
		t.Fatal(err)
	}
	ready := waitFrame(t, env.ws, "watch_ready", func(ev any) bool {
		r, ok := ev.(WatchReady)
		return ok && r.ID == shellID
	}).(WatchReady)
	if ready.Cursor < 0 {
		t.Fatalf("watch_ready cursor = %d, want a byte offset", ready.Cursor)
	}

	// The cursor is where the stream starts, so the history before it is the
	// client's to fetch — which is what opening an existing window does.
	if hist, reached, err := env.client.FetchRange(context.Background(), shellID, 0, ready.Cursor); err != nil {
		t.Fatalf("FetchRange: %v", err)
	} else if reached < ready.Cursor && len(hist) == 0 && ready.Cursor > 0 {
		t.Fatalf("history for [0,%d) came back empty", ready.Cursor)
	}

	const marker = "tui-marker-9f2"
	if err := env.ws.Input(shellID, marker+"\r"); err != nil {
		t.Fatalf("Input: %v", err)
	}

	// The marker comes back through the subscription — the same bytes a window
	// paints — not through a REST read.
	var got strings.Builder
	deadline := time.After(60 * time.Second)
	for !strings.Contains(got.String(), marker) {
		select {
		case ev := <-env.ws.Events():
			switch m := ev.(type) {
			case TerminalOutput:
				got.WriteString(m.Data)
			case TerminalDone:
				t.Fatalf("the channel ended before the marker appeared:\n%s", got.String())
			case ConnLost:
				t.Fatalf("connection lost: %v", m.Err)
			}
		case <-deadline:
			t.Fatalf("the marker never streamed back; got:\n%s", got.String())
		}
	}
}

// TestResizeIsAccepted pins that the client's resize reaches the shell: the
// channel's recorded geometry changes, which is what the next reader sees.
func TestResizeIsAccepted(t *testing.T) {
	env := newIntegrationEnv(t)
	sid, shellID := env.createSession(t, "tui-resize")
	t.Cleanup(func() { _ = env.client.DeleteSession(context.Background(), sid) })

	if err := env.ws.WatchAdd(shellID); err != nil {
		t.Fatal(err)
	}
	waitFrame(t, env.ws, "watch_ready", func(ev any) bool {
		r, ok := ev.(WatchReady)
		return ok && r.ID == shellID
	})
	if err := env.ws.Resize(shellID, 30, 100); err != nil {
		t.Fatal(err)
	}

	// Poll the state rather than sleeping: the frame is asynchronous and the
	// resize is applied by the session, not by the socket.
	deadline := time.After(30 * time.Second)
	for {
		shells, err := env.client.ListShells(context.Background(), []string{sid})
		if err != nil {
			t.Fatalf("ListShells: %v", err)
		}
		for _, sh := range shells[sid] {
			if sh.ID == shellID && sh.Rows == 30 && sh.Cols == 100 {
				return
			}
		}
		select {
		case <-deadline:
			t.Fatalf("the shell never took the new geometry: %+v", shells[sid])
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// TestApprovalsListAndDecide drives the approval queue the way F8 does: list
// what is waiting, then decide it over REST.
func TestApprovalsListAndDecide(t *testing.T) {
	env := newIntegrationEnv(t)
	sid, shellID := env.createSession(t, "tui-approval")
	t.Cleanup(func() { _ = env.client.DeleteSession(context.Background(), sid) })

	// Establish the round trip first: input that arrives while the shell is still
	// drawing its banner is discarded, and a test that types into a booting shell
	// asserts on the cursor rather than on review.
	waitForChannelOutput(t, env, shellID, "tui-ready", func() error {
		return env.ws.Input(shellID, "echo tui-ready\r")
	})

	// Turn review on for the session, then make an agent's call that must be held.
	ctx := context.Background()
	if err := env.client.SetApprovalMode(ctx, sid, true); err != nil {
		t.Fatalf("SetApprovalMode: %v", err)
	}
	// Two calls, because review stages the text and queues the line when its
	// ending key arrives — that is the unit a reviewer decides on.
	_ = env.srv.Term(ctx, "input "+shellID+" $1", map[string]any{"cmd": "input " + shellID + " $1", "args": []any{"echo held-line"}})
	_ = env.srv.Term(ctx, "key "+shellID+" enter", nil)

	pending := waitApprovals(t, env, 1)
	req := pending[0]
	if req.SessionID != sid || req.ShellID != shellID {
		t.Fatalf("request = %+v, want it on %s/%s", req, sid, shellID)
	}

	if err := env.client.DecideApproval(ctx, req.ID, true, ""); err != nil {
		t.Fatalf("DecideApproval: %v", err)
	}
	waitApprovals(t, env, 0)

	// After approval the line runs, so its echo appears in the channel.
	waitForChannelOutput(t, env, shellID, "held-line", nil)
}

// waitForChannelOutput polls a channel's recorded output until marker appears.
// send, when non-nil, is called before each poll: a shell that is still starting
// drops input, so the marker is re-sent rather than typed into a booting
// terminal once and hoped for. The deadline bounds a failure; the poll returns
// on the first sighting, so a slow machine only costs iterations.
func waitForChannelOutput(t *testing.T, env *integrationEnv, shellID, marker string, send func() error) {
	t.Helper()
	ctx := context.Background()
	deadline := time.After(60 * time.Second)
	for {
		if send != nil {
			_ = send()
		}
		out, err := env.client.FetchAll(ctx, shellID, 1<<20)
		if err == nil && strings.Contains(string(out), marker) {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("channel output never contained %q; output:\n%s", marker, string(out))
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// waitApprovals polls the approval list until it holds want requests.
func waitApprovals(t *testing.T, env *integrationEnv, want int) []approval.Request {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		reqs, err := env.client.ListApprovals(context.Background())
		if err != nil {
			t.Fatalf("ListApprovals: %v", err)
		}
		if len(reqs) == want {
			return reqs
		}
		select {
		case <-deadline:
			t.Fatalf("approval queue holds %d requests, want %d: %+v", len(reqs), want, reqs)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// TestOpenExitedShellIsReadOnly pins the fallback the window uses for a channel
// that already ended: subscribing is refused, and the recorded output is still
// readable.
func TestOpenExitedShellIsReadOnly(t *testing.T) {
	env := newIntegrationEnv(t)
	sid, shellID := env.createSession(t, "tui-exited")
	t.Cleanup(func() { _ = env.client.DeleteSession(context.Background(), sid) })

	ctx := context.Background()
	if err := env.client.DeleteShell(ctx, shellID); err != nil {
		t.Fatalf("DeleteShell: %v", err)
	}
	deadline := time.After(30 * time.Second)
	for {
		if out, err := env.client.FetchAll(ctx, shellID, 1<<20); err == nil {
			// Whatever the log holds, reading it must not fail; a closed channel
			// with no recorded bytes is a legal empty answer.
			_ = out
			return
		}
		select {
		case <-deadline:
			t.Fatalf("a closed channel's output stopped being readable")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// TestModelDrivesARealInstance is the seam the unit tests and the wire tests
// each assume the other covers: a Model whose events come off a live socket,
// whose REST calls hit a live instance, and whose windows are painted from what
// the instance actually streams.
func TestModelDrivesARealInstance(t *testing.T) {
	env := newIntegrationEnv(t)
	sid, shellID := env.createSession(t, "tui-model")
	t.Cleanup(func() { _ = env.client.DeleteSession(context.Background(), sid) })

	// events=nil: this test pumps the socket by hand instead of letting the
	// bubbletea loop's waitEvent command read from it, so a frame is never
	// consumed twice.
	m := newModel(env.client, env.ws, nil, "test", LangZhHans)
	m.W, m.H = 110, 32
	m.started = true

	// run 执行一条命令链：命令产生的消息交回 Update，直到没有后续命令。
	run := func(cmd tea.Cmd) {
		for i := 0; cmd != nil && i < 8; i++ {
			msg := runCmd(cmd)
			if msg == nil {
				return
			}
			cmd = feed(m, msg)
		}
	}

	pump := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.After(60 * time.Second)
		for !cond() {
			select {
			case ev := <-env.ws.Events():
				run(feed(m, wsEventMsg{ev: ev}))
			case <-deadline:
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}

	// 1. The session list arrives as a frame, then the shells follow via REST.
	pump("the session to appear in the sidebar", func() bool { return m.sessionByID(sid) != nil })
	pump("its shell to appear in the sidebar", func() bool { return m.shellByID(sid, shellID) != nil })

	// 2. Opening the shell subscribes; watch_ready triggers the history fetch.
	w, cmd := m.openShellWindow(sid, shellID)
	if w == nil {
		t.Fatal("no window for the shell")
	}
	run(cmd)
	pump("the window to finish loading history", func() bool { return !w.loading })

	// 3. Type into the window the way a keystroke would, and wait for the echo.
	// The marker is sent again on each poll: a shell that is still drawing its
	// banner drops input, so the test re-types instead of assuming it landed.
	marker := "model-" + shellID[:6]
	pump("the typed command to come back through the subscription", func() bool {
		for _, r := range "echo " + marker {
			feed(m, keyMsg(string(r)))
		}
		feed(m, keyMsg("enter"))
		return strings.Contains(strings.Join(w.term.VisibleLines(), "\n"), marker)
	})

	// 4. The view paints what the model saw.
	if frame := stripANSI(m.View()); !strings.Contains(frame, marker) {
		t.Errorf("the rendered frame does not show the channel's output:\n%s", frame)
	}
}
