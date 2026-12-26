package mcpbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/mcp"
)

const initMessage = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"bridgetest","version":"0.0.1"}}}`

// syncBuffer tolerates writes from bridge goroutines that outlive Run (the
// failure paths return while a canceled forward is still unwinding).
type syncBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// harness drives one Run call over an io.Pipe.
type harness struct {
	t      *testing.T
	in     *io.PipeWriter
	out    *syncBuffer
	errOut *syncBuffer
	result error
	dead   chan struct{}
	read   int // stdout bytes consumed by next()
}

func startBridge(t *testing.T, cfg Config) *harness {
	t.Helper()
	inR, inW := io.Pipe()
	h := &harness{t: t, in: inW, out: &syncBuffer{}, errOut: &syncBuffer{}, dead: make(chan struct{})}
	cfg.In, cfg.Out, cfg.Err = inR, h.out, h.errOut
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		h.result = Run(ctx, cfg)
		close(h.dead)
	}()
	t.Cleanup(func() {
		cancel()
		_ = inW.Close()
		select {
		case <-h.dead:
		case <-time.After(10 * time.Second):
			t.Error("bridge did not stop")
		}
	})
	return h
}

func (h *harness) send(msg string) {
	h.t.Helper()
	if _, err := io.WriteString(h.in, msg+"\n"); err != nil {
		h.t.Fatalf("send: %v", err)
	}
}

// next returns the next stdout message, failing the test if it is not valid
// JSON or does not arrive in time.
func (h *harness) next(timeout time.Duration) map[string]any {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		rest := h.out.String()[h.read:]
		if i := strings.IndexByte(rest, '\n'); i >= 0 {
			line := rest[:i]
			h.read += i + 1
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				h.t.Fatalf("stdout line is not a JSON message: %q (%v)", line, err)
			}
			return m
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for a stdout message; unconsumed output: %q", rest)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitFor consumes stdout messages until one satisfies pred.
func (h *harness) waitFor(timeout time.Duration, pred func(map[string]any) bool) map[string]any {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if msg := h.next(time.Until(deadline)); pred(msg) {
			return msg
		}
	}
}

// waitDead blocks until Run returned and reports its result.
func (h *harness) waitDead(timeout time.Duration) error {
	h.t.Helper()
	select {
	case <-h.dead:
		return h.result
	case <-time.After(timeout):
		h.t.Fatal("bridge did not finish")
		return nil
	}
}

func hasID(n float64) func(map[string]any) bool {
	return func(m map[string]any) bool { return m["id"] == n }
}

// newEchoServer returns a real MCP server with one echo tool, built from this
// project's mcp package: the bridge is a CLIENT of it, so sharing no code with the
// server side is what makes this an interoperability check rather than a mirror.
func newEchoServer(t *testing.T) *mcp.Server {
	t.Helper()
	srv := mcp.NewServer("bridgetest", "0.0.1", "", mcp.Hooks{})
	srv.AddTool(
		mcp.NewTool("echo", mcp.WithString("text"), mcp.WithRequired("text")),
		func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			text, _ := req.GetArguments()["text"].(string)
			return mcp.NewToolResultText("echo:" + text), nil
		},
	)
	return srv
}

// newMCPEndpoint serves a real streamable-HTTP server with one tool,
// and returns its /stream URL the way termcp mounts it.
func newMCPEndpoint(t *testing.T) (string, *mcp.Server) {
	t.Helper()
	srv := newEchoServer(t)
	ts := httptest.NewServer(mcp.NewStreamableHTTPServer(srv))
	t.Cleanup(ts.Close)
	return ts.URL + "/stream", srv
}

// newSSEEndpoint serves a real SSE server with one tool at the paths
// termcp mounts: GET /sse for the event stream, POST /message for JSON-RPC.
func newSSEEndpoint(t *testing.T) (string, *mcp.Server) {
	t.Helper()
	srv := newEchoServer(t)
	sse := mcp.NewSSEServer(srv)
	mux := http.NewServeMux()
	mux.Handle("GET /sse", sse.SSEHandler())
	mux.Handle("POST /message", sse.MessageHandler())
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts.URL + "/sse", srv
}

// An attached-but-silent bridge is a client presence: until it has an MCP
// session it pings the instance's version endpoint (so an idle countdown
// under it cannot fire), and stops once the session stream takes over.
func TestKeepAlivePingsUntilSessionStarts(t *testing.T) {
	srv := newEchoServer(t)
	stream := mcp.NewStreamableHTTPServer(srv)
	var hits atomic.Int64
	var unauthenticated atomic.Bool
	mux := http.NewServeMux()
	mux.Handle("/stream", stream)
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sekrit" {
			unauthenticated.Store(true)
		}
		hits.Add(1)
		_, _ = w.Write([]byte(`{"version":"test"}`))
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	h := startBridge(t, Config{URL: ts.URL + "/stream", Token: "sekrit", KeepAlive: 30 * time.Millisecond})

	// No stdin messages yet: only the pings prove the bridge is attached.
	deadline := time.Now().Add(3 * time.Second)
	for hits.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := hits.Load(); got < 2 {
		t.Fatalf("keep-alive pings never arrived (hits=%d)", got)
	}
	if unauthenticated.Load() {
		t.Error("keep-alive ping did not carry the bearer credential")
	}

	// initialize mints a session; the listening GET stream is the presence now.
	h.send(initMessage)
	h.waitFor(5*time.Second, hasID(1))
	time.Sleep(100 * time.Millisecond) // let any in-flight ping land
	before := hits.Load()
	time.Sleep(200 * time.Millisecond)
	if after := hits.Load(); after != before {
		t.Errorf("pings continued after the session started: %d -> %d", before, after)
	}
}

func TestRunRejectsEmptyURL(t *testing.T) {
	err := Run(context.Background(), Config{In: strings.NewReader(""), Out: io.Discard})
	if err == nil {
		t.Fatal("Run accepted an empty endpoint URL")
	}
}

// An instance that counts activity on a route other than /api/version — a
// /health of its own — must be pinged there: a keep-alive that names the wrong
// path is a bridge the countdown cannot see.
func TestKeepAliveHonoursPresencePath(t *testing.T) {
	srv := newEchoServer(t)
	var hits atomic.Int64
	mux := http.NewServeMux()
	mux.Handle("/stream", mcp.NewStreamableHTTPServer(srv))
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	startBridge(t, Config{
		URL:          ts.URL + "/stream",
		KeepAlive:    30 * time.Millisecond,
		PresencePath: "/health",
	})

	deadline := time.Now().Add(3 * time.Second)
	for hits.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := hits.Load(); got < 2 {
		t.Fatalf("keep-alive pings never reached /health (hits=%d)", got)
	}
}

// A BRIDGE WITH NO SESSION YET HAS NO LISTENING STREAM TO NOTICE THE INSTANCE
// GOING, so the keep-alive ping is the only thing that sees it. It must be
// terminal: sitting on a dead port holds the binary `daemon stdio` runs from.
func TestAGoneInstanceEndsTheBridgeBeforeAnySession(t *testing.T) {
	var hits atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"version":"test"}`))
	}))

	h := startBridge(t, Config{URL: ts.URL + "/stream", KeepAlive: 30 * time.Millisecond})
	deadline := time.Now().Add(3 * time.Second)
	for hits.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if hits.Load() < 1 {
		t.Fatal("the keep-alive ping never arrived")
	}

	ts.Close() // the instance is gone; the client sends nothing
	if err := h.waitDead(5 * time.Second); err == nil {
		t.Fatal("the bridge outlived the instance it fronted")
	}
	if stderr := h.errOut.String(); !strings.Contains(stderr, "/api/version") {
		t.Errorf("stderr does not name the failed ping: %q", stderr)
	}
}

// The full happy path against a real MCP peer: initialize (session id
// capture), a 202 notification with no stdout output, tools/list and a tool
// call — then stdin EOF shutting the bridge down cleanly.
func TestRoundTripOverRealStack(t *testing.T) {
	baseURL, _ := newMCPEndpoint(t)
	h := startBridge(t, Config{URL: baseURL})

	h.send(initMessage)
	initResp := h.waitFor(5*time.Second, hasID(1))
	result, _ := initResp["result"].(map[string]any)
	if result == nil {
		t.Fatalf("initialize produced no result: %v", initResp)
	}
	if name := result["serverInfo"].(map[string]any)["name"]; name != "bridgetest" {
		t.Errorf("serverInfo.name = %v, want bridgetest", name)
	}

	// notifications/initialized answers 202 and must produce no stdout line:
	// the next message read is the tools/list reply.
	h.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	h.send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	toolsResp := h.next(5 * time.Second)
	if toolsResp["id"] != float64(2) {
		t.Fatalf("message after the 202 carried the wrong id: %v", toolsResp)
	}
	tools, _ := toolsResp["result"].(map[string]any)["tools"].([]any)
	if len(tools) == 0 || tools[0].(map[string]any)["name"] != "echo" {
		t.Fatalf("tools/list did not return the echo tool: %v", toolsResp)
	}

	h.send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`)
	callResp := h.waitFor(5*time.Second, hasID(3))
	content, _ := callResp["result"].(map[string]any)["content"].([]any)
	if len(content) == 0 || content[0].(map[string]any)["text"] != "echo:hi" {
		t.Fatalf("tools/call returned %v", callResp)
	}

	// Clean shutdown on stdin EOF.
	_ = h.in.Close()
	if err := h.waitDead(5 * time.Second); err != nil {
		t.Fatalf("clean shutdown returned %v", err)
	}

	for line := range strings.SplitSeq(h.out.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Errorf("stdout carries a non-message line: %q", line)
		}
	}
}

// A pipelined batch — a script writing initialize, the initialized
// notification and a request back to back — must work end to end. The bridge
// holds the batch in order until the initialize reply has supplied the session
// id every later POST needs. (Regression: the follow-ups used to race it and
// were rejected with "Invalid session ID", and the bridge exited.)
func TestPipelinedBatchOverRealStack(t *testing.T) {
	baseURL, _ := newMCPEndpoint(t)
	h := startBridge(t, Config{URL: baseURL})

	batch := initMessage + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	if _, err := io.WriteString(h.in, batch); err != nil {
		t.Fatalf("write batch: %v", err)
	}
	_ = h.in.Close()

	initResp := h.waitFor(5*time.Second, hasID(1))
	if initResp["result"] == nil {
		t.Fatalf("initialize produced no result: %v", initResp)
	}
	toolsResp := h.waitFor(5*time.Second, hasID(2))
	tools, _ := toolsResp["result"].(map[string]any)["tools"].([]any)
	if len(tools) == 0 || tools[0].(map[string]any)["name"] != "echo" {
		t.Fatalf("tools/list did not return the echo tool: %v", toolsResp)
	}

	if err := h.waitDead(5 * time.Second); err != nil {
		t.Fatalf("clean shutdown returned %v", err)
	}
	if stderr := h.errOut.String(); stderr != "" {
		t.Errorf("a clean piped batch wrote diagnostics: %q", stderr)
	}
}

// A caller that piped its input and closed the pipe still gets the replies:
// stdin EOF must not cut off messages already in flight. (Regression: the
// bridge used to cancel pending POSTs on EOF, so `echo initialize | termcp
// stdio` printed nothing.)
func TestStdinEOFStillDeliversInFlightReplies(t *testing.T) {
	baseURL, _ := newMCPEndpoint(t)
	h := startBridge(t, Config{URL: baseURL})

	h.send(initMessage)
	_ = h.in.Close()

	msg := h.next(5 * time.Second)
	if msg["id"] != float64(1) {
		t.Fatalf("reply to the piped initialize = %v", msg)
	}
	if err := h.waitDead(5 * time.Second); err != nil {
		t.Fatalf("clean shutdown returned %v", err)
	}
}

// A server broadcast reaches the stdio client — through the listening GET
// stream, or drained into the next POST reply (which then arrives as SSE).
func TestServerNotificationsReachClient(t *testing.T) {
	baseURL, mcpSrv := newMCPEndpoint(t)
	h := startBridge(t, Config{URL: baseURL})

	h.send(initMessage)
	h.waitFor(5*time.Second, hasID(1))

	// THE NOTIFICATION NEEDS A LISTENER, NOT A CLOCK. A streamable session has nowhere to
	// put an unsolicited frame until its GET stream is open, and the bridge opens that
	// stream in its own goroutine after the initialize reply — so publishing once right
	// after the reply is a race the frame loses, silently, on a loaded runner. NotifyAll
	// reports how many sessions it reached, which is the state this test was waiting for.
	pubDeadline := time.Now().Add(10 * time.Second)
	for {
		if n := mcpSrv.NotifyAll(context.Background(), "notifications/files/updated",
			map[string]any{"uri": "test://watch"}); n > 0 {
			break
		}
		if time.Now().After(pubDeadline) {
			t.Fatal("the bridge never opened its listening stream")
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)

	var sawNotification, sawReply bool
	deadline := time.Now().Add(5 * time.Second)
	for !sawNotification || !sawReply {
		msg := h.next(time.Until(deadline))
		switch {
		case msg["method"] == "notifications/files/updated":
			sawNotification = true
		case msg["id"] == float64(2):
			sawReply = true
		}
	}

	_ = h.in.Close()
	if err := h.waitDead(5 * time.Second); err != nil {
		t.Fatalf("clean shutdown returned %v", err)
	}
}

// Once a session has been upgraded to SSE, POST replies arrive as
// text/event-stream frames; each frame must surface as one stdout message.
func TestSSEPostRepliesAreRelayed(t *testing.T) {
	reply := `{"jsonrpc":"2.0","id":7,"result":{"ok":true}}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case http.MethodDelete:
			w.WriteHeader(http.StatusOK)
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\"}\n\n")
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", reply)
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(ts.Close)

	h := startBridge(t, Config{URL: ts.URL})
	h.send(`{"jsonrpc":"2.0","id":7,"method":"tools/list"}`)

	notification := h.next(5 * time.Second)
	if notification["method"] != "notifications/message" {
		t.Fatalf("first frame relayed as %v", notification)
	}
	resp := h.next(5 * time.Second)
	if resp["id"] != float64(7) || resp["result"].(map[string]any)["ok"] != true {
		t.Fatalf("second frame relayed as %v", resp)
	}

	_ = h.in.Close()
	if err := h.waitDead(5 * time.Second); err != nil {
		t.Fatalf("clean shutdown returned %v", err)
	}
}

// A rejected request must answer the client with a JSON-RPC error carrying the
// original id, land the status on stderr, and end the bridge.
func TestHTTPErrorIsTerminal(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "missing or invalid token", http.StatusUnauthorized)
	}))
	t.Cleanup(ts.Close)

	h := startBridge(t, Config{URL: ts.URL})
	h.send(initMessage)

	resp := h.waitFor(5*time.Second, hasID(1))
	if resp["error"] == nil {
		t.Fatalf("no JSON-RPC error for the rejected request: %v", resp)
	}
	if err := h.waitDead(5 * time.Second); err == nil {
		t.Fatal("Run returned nil after a 401")
	}
	if stderr := h.errOut.String(); !strings.Contains(stderr, "401") {
		t.Errorf("stderr does not mention the status: %q", stderr)
	}

	// A notification has no id, so it must produce no stdout message at all. NO WAIT IS
	// NEEDED TO SEE IT NOT HAPPEN: Run has already returned (waitDead above), so no read
	// loop and no reply writer is left that could add a line — a fixed 100ms only asked
	// whether the machine was slow enough for a goroutine that no longer exists.
	h.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	lines := 0
	for line := range strings.SplitSeq(h.out.String(), "\n") {
		if strings.TrimSpace(line) != "" {
			lines++
		}
	}
	if lines != 1 {
		t.Errorf("stdout carries %d messages, want only the error response: %q", lines, h.out.String())
	}
}

// An endpoint that is not listening must fail on the first message.
func TestUnreachableEndpointIsTerminal(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	baseURL := ts.URL
	ts.Close()

	h := startBridge(t, Config{URL: baseURL + "/stream"})
	h.send(initMessage)

	resp := h.waitFor(5*time.Second, hasID(1))
	if resp["error"] == nil {
		t.Fatalf("no JSON-RPC error for the failed request: %v", resp)
	}
	if err := h.waitDead(5 * time.Second); err == nil {
		t.Fatal("Run returned nil for an unreachable endpoint")
	}
	if stderr := h.errOut.String(); !strings.Contains(stderr, "/stream") {
		t.Errorf("stderr does not name the failing call: %q", stderr)
	}
}

// The SSE transport happy path against a real MCP peer: the bridge opens
// GET /sse, learns the message endpoint from its `endpoint` event, relays
// initialize / tools/list / a tool call, and shuts down cleanly on stdin EOF.
func TestSSERoundTripOverRealStack(t *testing.T) {
	sseURL, _ := newSSEEndpoint(t)
	h := startBridge(t, Config{URL: sseURL, SSE: true})

	h.send(initMessage)
	initResp := h.waitFor(5*time.Second, hasID(1))
	result, _ := initResp["result"].(map[string]any)
	if result == nil {
		t.Fatalf("initialize produced no result: %v", initResp)
	}

	h.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	h.send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	toolsResp := h.waitFor(5*time.Second, hasID(2))
	tools, _ := toolsResp["result"].(map[string]any)["tools"].([]any)
	if len(tools) == 0 || tools[0].(map[string]any)["name"] != "echo" {
		t.Fatalf("tools/list did not return the echo tool: %v", toolsResp)
	}

	h.send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`)
	callResp := h.waitFor(5*time.Second, hasID(3))
	content, _ := callResp["result"].(map[string]any)["content"].([]any)
	if len(content) == 0 || content[0].(map[string]any)["text"] != "echo:hi" {
		t.Fatalf("tools/call returned %v", callResp)
	}

	// Clean shutdown on stdin EOF.
	_ = h.in.Close()
	if err := h.waitDead(5 * time.Second); err != nil {
		t.Fatalf("clean shutdown returned %v", err)
	}

	for line := range strings.SplitSeq(h.out.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Errorf("stdout carries a non-message line: %q", line)
		}
	}
}

// A pipelined batch over the SSE transport must deliver its replies even
// though stdin hits EOF while they are still on their way: SSE replies arrive
// on the event stream, decoupled from POST acceptance, so the bridge waits for
// every owed reply before tearing the stream down. (Regression: closing stdin
// used to cancel the stream immediately and the batch produced no output.)
func TestSSEPipelinedBatchOverRealStack(t *testing.T) {
	sseURL, _ := newSSEEndpoint(t)
	h := startBridge(t, Config{URL: sseURL, SSE: true})

	batch := initMessage + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	if _, err := io.WriteString(h.in, batch); err != nil {
		t.Fatalf("write batch: %v", err)
	}
	_ = h.in.Close()

	// Both requests are in flight concurrently, so their replies may land in
	// either order; collect them by id instead of assuming a sequence.
	replies := make(map[float64]map[string]any)
	deadline := time.Now().Add(5 * time.Second)
	for len(replies) < 2 {
		msg := h.next(time.Until(deadline))
		if id, ok := msg["id"].(float64); ok && (id == 1 || id == 2) {
			replies[id] = msg
		}
	}
	initResp, toolsResp := replies[1], replies[2]
	if initResp["result"] == nil {
		t.Fatalf("initialize produced no result: %v", initResp)
	}
	tools, _ := toolsResp["result"].(map[string]any)["tools"].([]any)
	if len(tools) == 0 || tools[0].(map[string]any)["name"] != "echo" {
		t.Fatalf("tools/list did not return the echo tool: %v", toolsResp)
	}

	if err := h.waitDead(5 * time.Second); err != nil {
		t.Fatalf("clean shutdown returned %v", err)
	}
	if stderr := h.errOut.String(); stderr != "" {
		t.Errorf("a clean piped batch wrote diagnostics: %q", stderr)
	}
}

// A server broadcast over the SSE transport reaches the stdio client through
// the same event stream that carries the replies.
func TestSSEServerNotificationsReachClient(t *testing.T) {
	sseURL, mcpSrv := newSSEEndpoint(t)
	h := startBridge(t, Config{URL: sseURL, SSE: true})

	h.send(initMessage)
	h.waitFor(5*time.Second, hasID(1))

	mcpSrv.NotifyAll(context.Background(), "notifications/files/updated", map[string]any{"uri": "test://watch"})
	h.waitFor(5*time.Second, func(m map[string]any) bool {
		return m["method"] == "notifications/files/updated"
	})

	_ = h.in.Close()
	if err := h.waitDead(5 * time.Second); err != nil {
		t.Fatalf("clean shutdown returned %v", err)
	}
}

// A rejected SSE stream must end the bridge with a diagnostic naming the
// status, before any stdin is read.
func TestSSEUnauthorizedIsTerminal(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "missing or invalid token", http.StatusUnauthorized)
	}))
	t.Cleanup(ts.Close)

	h := startBridge(t, Config{URL: ts.URL + "/sse", SSE: true})
	if err := h.waitDead(5 * time.Second); err == nil {
		t.Fatal("Run returned nil after a 401")
	}
	if stderr := h.errOut.String(); !strings.Contains(stderr, "401") {
		t.Errorf("stderr does not mention the status: %q", stderr)
	}
}

// An SSE endpoint that is not listening fails at startup, before any stdin.
func TestSSEUnreachableEndpointIsTerminal(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	baseURL := ts.URL
	ts.Close()

	h := startBridge(t, Config{URL: baseURL + "/sse", SSE: true})
	if err := h.waitDead(5 * time.Second); err == nil {
		t.Fatal("Run returned nil for an unreachable endpoint")
	}
	if stderr := h.errOut.String(); !strings.Contains(stderr, "GET") {
		t.Errorf("stderr does not name the failing call: %q", stderr)
	}
}

// blockingWriter never returns from Write, which is what a client that stopped
// reading its stdout pipe looks like from inside the bridge.
type blockingWriter struct {
	entered chan struct{} // closed by the first Write, so a test can wait for it
	release chan struct{}
	once    sync.Once
}

func (w *blockingWriter) Write(b []byte) (int, error) {
	w.once.Do(func() {
		if w.entered != nil {
			close(w.entered)
		}
	})
	<-w.release
	return len(b), nil
}

// TestWriteOutDoesNotQueueBehindAStalledClient pins that one stuck write to stdout
// cannot park every later writer forever (issue #220).
//
// The bridge writes replies to its client's stdout. When that client stops reading,
// the write blocks in the OS and the mutex that serialised writes was held forever —
// so every later reply, including the error reply `fail` wants to send, queued
// behind it. A bridge that cannot report its own failure is the failure mode.
func TestWriteOutDoesNotQueueBehindAStalledClient(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	w := &blockingWriter{release: release, entered: make(chan struct{})}

	b := &bridge{
		cfg:    Config{Out: w, Err: io.Discard},
		ctx:    context.Background(),
		outTok: make(chan struct{}, 1),
	}
	b.outTok <- struct{}{}

	// First write takes the token and blocks inside Write. BEING INSIDE WRITE IS A STATE
	// the writer reports itself, so the second write cannot start before the first is
	// stuck — the 50ms that used to sit here only promised that it probably was.
	go b.writeOut([]byte(`{"id":1}`))
	<-w.entered

	// The second write must give up rather than wait for the first forever.
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.writeOut([]byte(`{"id":2}`))
	}()

	select {
	case <-done:
	case <-time.After(writeOutWait + 3*time.Second):
		t.Fatal("a second write waited past writeOutWait for a stalled client")
	}
}

// THE BRIDGE ENDS WHEN ITS INSTANCE DOES. `daemon stdio` runs the same binary as
// the instance it fronts, so a bridge that stayed on after that instance went away
// would hold the file open (on Windows a running image cannot be replaced at all)
// while relaying into a port nobody listens on. The bridge reports the failure and
// exits non-zero, which is what tells the MCP host to relaunch it — and a relaunch
// starts a new instance from the binary now on disk.
//
// THE CLIENT SENDS NOTHING HERE: an instance stopping ends the listening GET
// stream, and that alone has to be enough, or a silent client would hold the
// bridge open indefinitely.
func TestTheBridgeEndsWhenItsInstanceGoesAway(t *testing.T) {
	srv := newEchoServer(t)
	stream := mcp.NewStreamableHTTPServer(srv)
	ts := httptest.NewServer(stream)
	t.Cleanup(ts.Close)

	h := startBridge(t, Config{URL: ts.URL + "/stream"})
	h.send(initMessage)
	if resp := h.waitFor(5*time.Second, hasID(1)); resp["error"] != nil {
		t.Fatalf("initialize failed: %v", resp)
	}

	// THE INSTANCE IS GONE: its sessions end, so the stream the bridge is listening
	// on closes. WAIT FOR THE STREAM TO BE ATTACHED FIRST: startServerStream is a
	// goroutine, so shutting down before it has reached the server would hand it a
	// 404 ("unknown session") instead of the closed stream this test is about —
	// the bridge would still end, but on the other path, and the stderr assertion
	// below would read the 404. The state, not a pause, is what orders the two.
	deadline := time.Now().Add(5 * time.Second)
	for !stream.HasAttachedStream() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !stream.HasAttachedStream() {
		t.Fatal("the bridge never attached its listening stream")
	}
	if err := stream.Shutdown(context.Background()); err != nil {
		t.Fatalf("closing the instance: %v", err)
	}
	if err := h.waitDead(5 * time.Second); err == nil {
		t.Fatal("the bridge outlived the instance it fronted")
	}
	if stderr := h.errOut.String(); !strings.Contains(stderr, "event stream") {
		t.Errorf("stderr does not say the stream ended: %q", stderr)
	}
}

// THE SESSION IS GONE FROM AN INSTANCE THAT STILL ANSWERS (404 unknown session,
// the protocol's "start over"): the message the client sent is answered with a
// JSON-RPC error and the bridge ends — it does not re-initialize on the client's
// behalf, which would hand the client a session it never asked for and keep the
// binary locked.
func TestASessionTheInstanceForgotEndsTheBridge(t *testing.T) {
	srv := newEchoServer(t)
	stream := mcp.NewStreamableHTTPServer(srv)
	var forgot atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
		if forgot.Load() {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"unknown session"}`))
			return
		}
		stream.ServeHTTP(w, r)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	h := startBridge(t, Config{URL: ts.URL + "/stream"})
	h.send(initMessage)
	if resp := h.waitFor(5*time.Second, hasID(1)); resp["error"] != nil {
		t.Fatalf("initialize failed: %v", resp)
	}

	// THE LISTENING STREAM IS ATTACHED BEFORE THE SESSION IS FORGOTTEN. The bridge
	// opens it in a goroutine, so flipping the instance first would answer that
	// GET with the 404 too — the bridge would fail on the stream instead of on the
	// message this test is about, and could exit before replying to id 2 at all.
	deadline := time.Now().Add(5 * time.Second)
	for !stream.HasAttachedStream() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !stream.HasAttachedStream() {
		t.Fatal("the bridge never attached its listening stream")
	}

	forgot.Store(true)
	h.send(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	resp := h.waitFor(5*time.Second, hasID(2))
	if resp["error"] == nil {
		t.Fatalf("no JSON-RPC error for the message on a forgotten session: %v", resp)
	}
	if err := h.waitDead(5 * time.Second); err == nil {
		t.Fatal("the bridge kept running after the session was gone")
	}
	// NOTHING THE BRIDGE DID ON ITS OWN REACHED THE CLIENT: one initialize reply,
	// the client's own, and nothing after the failure.
	if n := strings.Count(h.out.String(), `"id":1`); n != 1 {
		t.Errorf("the client saw %d initialize replies, want 1: %q", n, h.out.String())
	}
}
