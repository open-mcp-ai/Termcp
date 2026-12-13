package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/config"
	"github.com/open-mcp-ai/termcp/internal/extensions"
	"github.com/open-mcp-ai/termcp/internal/ns"
	"github.com/open-mcp-ai/termcp/mcp"
	"github.com/open-mcp-ai/termcp/pkg/api"
	"github.com/open-mcp-ai/termcp/term"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/server"
)

// newInstance builds a headless instance rooted in a temp dir, and — this is the
// part that used to need a flag — never calls Listen.
//
// Not listening is the absence of a call rather than an option, which is why this
// helper looks like an embedder that simply does not ask for a port. Headless is a
// separate axis: it drops the browser UI, not the socket.
func newInstance(t *testing.T) *Server {
	t.Helper()
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.NoInternal = false
	// Headless and the asset dirs are Config fields, not Options: they describe
	// the instance, so an embedder sets them where every other setting lives and
	// core.New applies them. No Options field to keep in sync.
	cfg.Headless = true
	srv, err := New(Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Start is not a goroutine any more: it returns once the surfaces are up, so
	// the sequence is straight-line and there is no WaitReady to win a race with.
	// WaitReady still has to answer immediately, which is asserted separately.
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { srv.Close("test done") })
	return srv
}

// TestAnEmbedderRunsACommandWithNoPort is the acceptance criterion from #273
// that is not about import paths: an external program can start an instance,
// run one command line and read the TERM/1 envelope, without a listener and
// without touching ~/.termcp.
//
// It asserts on the envelope rather than on the text, because the envelope is
// what the protocol promises: a status line, a Path header, and a body. If this
// test has to change because Term's shape changed, the protocol changed.
func TestAnEmbedderRunsACommandWithNoPort(t *testing.T) {
	srv := newInstance(t)

	reply := srv.Term(context.Background(), "ls", nil)
	if len(reply.Slots) != 1 {
		t.Fatalf("one command line produced %d slots, want 1", len(reply.Slots))
	}
	slot := reply.Slots[0]
	if got := slot.StatusLine(); !strings.HasPrefix(got, "TERM/1 200") {
		t.Fatalf("status line = %q, want a 200", got)
	}
	if got := slot.Headers["Path"]; got != "ls" {
		t.Errorf("Path header = %q, want the command echo %q", got, "ls")
	}
	// `ls` with nothing running is a legal, non-empty answer — the instance is
	// usable and says so, which is different from an empty body.
	if !strings.Contains(slot.Text(), "TERM/1 200") {
		t.Errorf("the rendered slot lost its status line:\n%s", slot.Text())
	}

	// And it is genuinely not listening: the address is reported but unbound.
	if srv.Addr() == "" {
		t.Error("Addr is empty; an embedder cannot tell what it would have bound")
	}
}

// TestAnInstanceWithoutAListenerBindsNothing pins the difference between "does not
// serve" and "does not work". The HTTP surface still exists — an embedder mounts it
// on its own listener — so Handler must answer, while the port stays closed.
func TestAnInstanceWithoutAListenerBindsNothing(t *testing.T) {
	srv := newInstance(t)

	req := httptest.NewRequest(http.MethodPost, "/api/term", strings.NewReader(`{"cmd":"ls"}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/term on the embedder's own listener = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the REST answer is not JSON: %v\n%s", err, rec.Body.String())
	}
	if body["protocol"] != "TERM/1" {
		t.Errorf("REST answer protocol = %v, want TERM/1", body["protocol"])
	}
}

// TestAnInstanceThatNeverListensStillAdvertisesItsDocs is the regression for what
// the boolean actually broke. mcp.Start registers the documentation prompt and
// resolves the base URL that prompt advertises, and it used to sit inside the
// listening branch — so the form of the instance that most needs to describe
// itself (no port, no UI, driven in-process) was the one form that could not.
//
// It asks the TRANSPORT rather than the registry, for the same reason the tool test
// does: the claim is that a client can see the prompt, not that a map has a key.
func TestAnInstanceThatNeverListensStillAdvertisesItsDocs(t *testing.T) {
	srv := newInstance(t)
	if names := listPrompts(t, srv); len(names) == 0 {
		t.Fatal("an instance that never bound a port advertises no prompts at all; " +
			"the surfaces have to come up whether or not a socket does")
	}
}

// listPrompts asks a running instance's MCP endpoint what prompts it offers.
func listPrompts(t *testing.T, srv *Server) []string {
	t.Helper()
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	sessionID := initializeMCP(t, ts.URL)
	body := rpc(t, ts.URL, sessionID, `{"jsonrpc":"2.0","id":2,"method":"prompts/list","params":{}}`)

	var out struct {
		Result struct {
			Prompts []struct {
				Name string `json:"name"`
			} `json:"prompts"`
		} `json:"result"`
	}
	// The streamable transport answers either JSON or event-stream framing; strip
	// the framing rather than pinning the test to one of them.
	idx := strings.Index(body, `{"jsonrpc"`)
	if idx < 0 {
		t.Fatalf("prompts/list returned no JSON-RPC object: %s", body)
	}
	if err := json.Unmarshal([]byte(body[idx:]), &out); err != nil {
		t.Fatalf("prompts/list is not the JSON this test expects: %v\n%s", err, body)
	}
	names := make([]string, len(out.Result.Prompts))
	for i, p := range out.Result.Prompts {
		names[i] = p.Name
	}
	return names
}

// initializeMCP opens a session on an MCP endpoint and returns its id.
func initializeMCP(t *testing.T, url string) string {
	t.Helper()
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"c","version":"1"}}}`
	resp, err := http.Post(url+"/stream", "application/json", strings.NewReader(init))
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	sessionID := resp.Header.Get("Mcp-Session-Id")
	if sessionID == "" {
		t.Fatal("initialize handed out no session id")
	}
	return sessionID
}

// rpc sends one request to a session and returns the raw response body.
func rpc(t *testing.T, url, sessionID, body string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url+"/stream", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Session-Id", sessionID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", body, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return string(raw)
}

// TestListenRequiresStart pins the order, because the two calls are now separate
// and a caller that reverses them would otherwise get an instance that binds a port
// onto half a runtime — a failure that shows up much later as an unanswered route.
func TestListenRequiresStart(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Headless = true
	srv, err := New(Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Close("test done")

	if err := srv.Listen(); err == nil {
		t.Fatal("Listen succeeded before Start; the surfaces it serves were never brought up")
	}
}

// TestAnInstanceNeedsNoValidPortUntilItListens is the acceptance criterion for
// removing the flag: a port is a constraint on a call, not on an object, so an
// embedder must not have to invent a free one. Port 0 is the clearest case — it is
// what a test reaches for to mean "anything", and it is exactly what the old
// validation rejected.
func TestAnInstanceNeedsNoValidPortUntilItListens(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Headless = true
	cfg.Port = 0
	srv, err := New(Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatalf("New with Port 0: %v — an instance that is never bound should not be rejected for its port", err)
	}
	defer srv.Close("test done")

	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	reply := srv.Term(context.Background(), "ls", nil)
	if len(reply.Slots) == 0 || reply.Slots[0].Code >= 400 {
		t.Fatalf("an instance built with Port 0 cannot answer: %v", reply.Slots)
	}

	// And Listen is where the port becomes a real requirement.
	if err := srv.Listen(); err == nil {
		t.Error("Listen with Port 0 reported no error; it cannot bind a port it was not given")
	}
}

// TestHeadlessDropsTheUIButKeepsTheDocs pins what headless means, because the
// two halves are easy to get wrong in opposite directions: dropping /api.md with
// the UI takes away the only reference for the transport an embedder is still
// serving, and keeping the UI defeats the point of asking.
func TestHeadlessDropsTheUIButKeepsTheDocs(t *testing.T) {
	srv := newInstance(t)
	if srv.Embedded() {
		t.Fatal("a headless instance reports the browser UI as embedded")
	}
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET / = %d, want 404: a headless instance serves no browser UI", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api.md", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("GET /api.md = %d, want 200: the transport reference stays, because the REST surface it describes stays", rec.Code)
	}
}

// TestCloseIsIdempotent pins that the one exit path tolerates being asked twice.
// It will be: a signal and a daemon countdown can both fire, and an embedder's
// defer runs after whichever came first.
func TestCloseIsIdempotent(t *testing.T) {
	srv := newInstance(t)
	srv.Close("first")
	srv.Close("second") // must not panic on a closed channel
}

// TestAnEmbedderAddsAToolToTheSameEndpoint is what MCP() is for: an integration
// registers its own tool on the instance's protocol endpoint, and a client of
// that endpoint can then call it.
//
// It goes over HTTP rather than calling the registry directly, because the
// claim is not "the map has an entry" — it is that a tool registered through
// the public surface is reachable on the transport termcp already serves.
func TestAnEmbedderAddsAToolToTheSameEndpoint(t *testing.T) {
	srv := newInstance(t)

	srv.MCP().AddTool(
		mcp.NewTool("embedder_ping", mcp.WithDescription("registered by the embedder")),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return mcp.NewToolResultText("pong from the embedder"), nil
		},
	)

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"c","version":"1"}}}`
	resp, err := http.Post(ts.URL+"/stream", "application/json", strings.NewReader(init))
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	sessionID := resp.Header.Get("Mcp-Session-Id")
	if sessionID == "" {
		t.Fatal("initialize handed out no session id")
	}

	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"embedder_ping","arguments":{}}}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/stream", strings.NewReader(call))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Mcp-Session-Id", sessionID)
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("tools/call: %v", err)
	}
	defer resp2.Body.Close()
	body, _ := io.ReadAll(resp2.Body)

	if !strings.Contains(string(body), "pong from the embedder") {
		t.Fatalf("a tool registered through MCP() was not reachable on /stream: %s", body)
	}
}

// TestCloseReleasesThePort pins what a graceful stop is for. ListenAndServe owns a
// socket, and nothing shut it down: the binary never noticed because exiting the
// process closes file descriptors, but an embedder that Calls Close and keeps
// running leaves the port claimed — and then cannot explain why its own next bind
// fails.
func TestCloseReleasesThePort(t *testing.T) {
	// PROBE-THEN-BIND IS A RACE, so the whole handshake is retried rather than
	// trusted. The port is free when it is probed, and the OS may hand it to another
	// process before the instance asks for it — on a shared runner that is a
	// spurious red, not a defect. A handful of attempts turns it into a slower
	// green; the assertion itself is untouched.
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		if err := closeReleasesThePort(t); err != nil {
			lastErr = err
			continue
		}
		return
	}
	t.Fatalf("5 attempts could not keep a probed port long enough to test with: %v", lastErr)
}

// TestAnOpenSSEStreamDoesNotDelayShutdown separates a graceful stop from one that
// pays the drain deadline.
//
// An SSE stream is a response body that never ends on its own, and
// http.Server.Shutdown waits for every active request. The only thing that ends one
// is the transport's own Shutdown — so when the transports closed after the drain
// (inside finish), every Ctrl+C with an MCP client attached waited out the whole
// five-second deadline before reaching the call that could end the request. The
// assertion is the separation, not a duration: a graceful stop is milliseconds, and
// three seconds is still nowhere near the deadline it must not pay.
func TestAnOpenSSEStreamDoesNotDelayShutdown(t *testing.T) {
	// PROBE-THEN-BIND IS A RACE, so the attempt is repeated rather than trusted,
	// for the reason closeReleasesThePort spells out.
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		if err := anOpenSSEStreamDoesNotDelayShutdown(t); err != nil {
			lastErr = err
			continue
		}
		return
	}
	t.Fatalf("5 attempts could not keep a probed port long enough to test with: %v", lastErr)
}

func anOpenSSEStreamDoesNotDelayShutdown(t *testing.T) error {
	t.Helper()
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("probing for a free port: %w", err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	probe.Close()

	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.Headless = true
	srv, err := New(Options{Config: cfg, Version: "test"})
	if err != nil {
		return fmt.Errorf("New: %w", err)
	}
	defer srv.Close("test done")
	if err := srv.Start(); err != nil {
		return fmt.Errorf("Start: %w", err)
	}

	done := make(chan error, 1)
	go func() { done <- srv.Listen() }()

	// WAIT FOR THE SOCKET, not for a duration: the state is "connections are
	// accepted", and the deadline only bounds how long a failure takes to report.
	deadline := time.Now().Add(30 * time.Second)
	for {
		conn, derr := net.Dial("tcp", srv.Addr())
		if derr == nil {
			conn.Close()
			break
		}
		select {
		case lerr := <-done:
			return fmt.Errorf("Listen never bound %s: %w", srv.Addr(), lerr)
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("Listen never bound %s: %w", srv.Addr(), derr)
		}
		time.Sleep(5 * time.Millisecond)
	}

	// The stream has to be ATTACHED, not merely requested: the endpoint event is
	// what the transport emits once the session exists, and that session is the
	// thing whose done channel ends the handler.
	req, err := http.NewRequest(http.MethodGet, "http://"+srv.Addr()+"/sse", nil)
	if err != nil {
		return fmt.Errorf("building the SSE request: %w", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("opening the SSE stream: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("SSE stream answered %s, want 200", resp.Status)
	}

	attached := make(chan error, 1)
	go func() {
		br := bufio.NewReader(resp.Body)
		for {
			line, rerr := br.ReadString('\n')
			if rerr != nil {
				attached <- fmt.Errorf("reading the SSE stream: %w", rerr)
				return
			}
			if strings.HasPrefix(line, "event: endpoint") {
				attached <- nil
				return
			}
		}
	}()
	select {
	case aerr := <-attached:
		if aerr != nil {
			return aerr
		}
	case <-time.After(30 * time.Second):
		return fmt.Errorf("the SSE stream never announced its endpoint")
	}

	started := time.Now()
	srv.Close("test done")
	select {
	case lerr := <-done:
		if lerr != nil {
			return fmt.Errorf("Listen returned %v, want nil after Close", lerr)
		}
	case <-time.After(30 * time.Second):
		return fmt.Errorf("Close did not make Listen return")
	}
	if took := time.Since(started); took > 3*time.Second {
		return fmt.Errorf("shutdown took %s with an SSE stream open; the transports have to close before the socket is drained, or every stop pays the drain deadline", took.Round(time.Millisecond))
	}
	return nil
}

// closeReleasesThePort is one attempt: bind a free port through an instance, close,
// and prove the port is claimable again.
func closeReleasesThePort(t *testing.T) error {
	t.Helper()
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("probing for a free port: %w", err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	probe.Close()

	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.Headless = true
	srv, err := New(Options{Config: cfg, Version: "test"})
	if err != nil {
		return fmt.Errorf("New: %w", err)
	}
	if err := srv.Start(); err != nil {
		return fmt.Errorf("Start: %w", err)
	}
	defer srv.Close("test done")

	done := make(chan error, 1)
	go func() { done <- srv.Listen() }()

	// WAIT FOR THE SOCKET, not for a duration: the state is "connections are
	// accepted", and the deadline only bounds how long a failure takes to report. An
	// error from Listen arrives on the same loop, so a lost port fails fast instead
	// of burning the deadline.
	deadline := time.Now().Add(30 * time.Second)
	for {
		conn, derr := net.Dial("tcp", srv.Addr())
		if derr == nil {
			conn.Close()
			break
		}
		select {
		case lerr := <-done:
			return fmt.Errorf("Listen never bound %s: %w", srv.Addr(), lerr)
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("Listen never bound %s: %w", srv.Addr(), derr)
		}
		time.Sleep(5 * time.Millisecond)
	}

	srv.Close("test done")
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("Listen returned %v, want nil after Close", err)
		}
	case <-time.After(30 * time.Second):
		return fmt.Errorf("Close did not make Listen return")
	}

	// The claim: the port is free again, immediately.
	ln, err := net.Listen("tcp", srv.Addr())
	if err != nil {
		return fmt.Errorf("the port is still claimed after Close: %w", err)
	}
	ln.Close()
	return nil
}

// TestCloseFinishesAnInstanceThatNeverListened covers the other half of who owns
// the release. Listen waits for stopCh and finishes on its way out; an instance
// that never got that far has nobody waiting, so Close has to do it. Without that
// branch the reconciler keeps probing and the store stays open after Close returns
// — a shutdown that looks complete and is not.
func TestCloseFinishesAnInstanceThatNeverListened(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Headless = true
	srv, err := New(Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	srv.Close("test done")
	if !srv.finished.Load() {
		t.Error("Close on an instance that never listened released nothing: no Listen is coming to do it")
	}
	// And asking twice still must not panic or double-release.
	srv.Close("again")
}

// TestListenAfterCloseIsRefused closes the window between the two release paths.
// Close finishes an instance that is not serving, on the assumption that Listen is
// not about to start; if it does anyway, the caller gets a server bound on a
// released store and every request hits a stopped reconciler. The check lives in
// Listen after the flag is claimed, so it does not depend on which side ran first.
func TestListenAfterCloseIsRefused(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Headless = true
	srv, err := New(Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	srv.Close("test done")

	if err := srv.Listen(); err == nil {
		t.Fatal("Listen succeeded on a released instance; it would serve requests against a stopped reconciler and a closed store")
	}
}

// TestTheEntranceRulesAreIdenticalAcrossTheTwoFaces is the cut-surface check the
// extraction promised and never proved.
//
// The two faces answered a syntax error differently: the embedder's carried
// `syntax_error`, termcp's own REST entrance carried `invalid_argument` — two names
// for one situation, with twelve tests pinning the product's and none comparing
// them. A caller switching on the error code had to know which server it was
// talking to, which is the "two descriptions of one protocol" failure the split
// existed to remove.
//
// So: one input, both faces, and the answers must match wherever the PROTOCOL owns
// the reply rather than the capability layer. The inputs below never reach a
// Handler, which is what makes the comparison legitimate — the two faces have
// different handlers on purpose and agree by contract on refusals this early.
//
// THE GUIDE IS DELIBERATELY NOT COMPARED. Both must answer 200 to an empty call;
// the text is the product's on one face and the embedder's generated list on the
// other.
func TestTheEntranceRulesAreIdenticalAcrossTheTwoFaces(t *testing.T) {
	var caps stubCaps
	embedder := httptest.NewServer(server.New(server.Options{
		Term: term.New(directive.NewGrammar([]directive.Op{
			{Name: "greet", Usage: "greet <name>"},
		}), term.WithHandler(&caps)),
	}))
	t.Cleanup(embedder.Close)

	product := newInstance(t)
	productFace := httptest.NewServer(product.Handler())
	t.Cleanup(productFace.Close)

	cases := []struct{ name, body string }{
		{"malformed JSON body", `{"cmd":`},
		{"cmd of the wrong type", `{"cmd":42}`},
		{"syntax error", `{"cmd":"x &&"}`},
		{"unknown directive", `{"cmd":"nosuchdirective x"}`},
	}
	for _, tc := range cases {
		statuses := map[string]int{}
		codes := map[string]string{}
		for _, entry := range []struct{ face, url string }{
			{"embedder", embedder.URL},
			{"product", productFace.URL + "/api/term"},
		} {
			resp, err := http.Post(entry.url, "application/json", strings.NewReader(tc.body))
			if err != nil {
				t.Fatalf("%s/%s: post: %v", tc.name, entry.face, err)
			}
			var slot struct {
				Code    int    `json:"code"`
				ErrorCD string `json:"Error-Code"`
				Usage   string `json:"Usage"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&slot)
			resp.Body.Close()
			statuses[entry.face] = resp.StatusCode
			codes[entry.face] = slot.ErrorCD
			if slot.Code < 400 {
				t.Errorf("%s/%s: %q is not a refusal, got code %d", tc.name, entry.face, tc.body, slot.Code)
			}
			// An unknown verb answers with a list of verbs on BOTH faces. The lists
			// differ — each names its own vocabulary — so the assertion is that the
			// help exists, not that it matches. A face that names the problem without
			// the remedy is the half-answer this compares.
			if tc.name == "unknown directive" && slot.Usage == "" {
				t.Errorf("%s/%s: an unknown directive carries no verb list", tc.name, entry.face)
			}
		}
		if statuses["embedder"] != statuses["product"] {
			t.Errorf("%s: HTTP status differs — embedder %d, product %d",
				tc.name, statuses["embedder"], statuses["product"])
		}
		if codes["embedder"] != codes["product"] {
			t.Errorf("%s: Error-Code differs — embedder %q, product %q. One situation must not have two names; a caller cannot tell which server it reached.",
				tc.name, codes["embedder"], codes["product"])
		}
	}
	if n := caps.reached.Load(); n != 0 {
		t.Errorf("the embedder's handler was consulted %d times for inputs that must be refused at the entrance", n)
	}
}

// stubCaps is a capability layer that must never be consulted by the refusals
// above. It counts the calls it did get: asserting on the code alone would pass if
// a request slid past the entrance and came back a 500, which is exactly the
// failure being ruled out — a refusal that is not refused at the entrance is a
// different answer from the protocol's.
type stubCaps struct {
	reached atomic.Int64
}

func (c *stubCaps) Handle(_ context.Context, st term.Statement) []term.Slot {
	c.reached.Add(1)
	return []term.Slot{{Code: 500, Body: "the entrance should have refused this before it reached a handler: " + st.Op + "\n"}}
}

// Issue dogfooding check: an alias created via /api/term MUST persist to disk in
// cfg.DataDir/aliases/<name>.toml so it outlives the process.
func TestCoreWiresDataDirToMCPAliasStore(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dataDir
	cfg.Headless = true
	srv, err := New(Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/term", strings.NewReader(`{"cmd":"create alias foo 'ls'"}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create alias returned %d: %s", rec.Code, rec.Body.String())
	}

	savedFile := filepath.Join(dataDir, "aliases", "foo.toml")
	data, err := os.ReadFile(savedFile)
	if err != nil {
		t.Fatalf("expected alias file at %s, but read failed: %v", savedFile, err)
	}
	if !strings.Contains(string(data), "ls") {
		t.Fatalf("alias file does not contain expansion: %s", string(data))
	}
}

// DOGFOOD: created through one instance, invoked through another.
//
// The store is only reachable if core hands the MCP server its data directory —
// a save that answers 204 and writes nothing is the failure this test exists for —
// and the invocation path reads the store through a different door than `ls alias`
// does, so "it is listed" is not the same question as "it runs".
func TestASavedAliasOutlivesTheInstance(t *testing.T) {
	dataDir := t.TempDir()

	post := func(srv *Server, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/term", strings.NewReader(body))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	instance := func() *Server {
		cfg := config.Default()
		cfg.DataDir = dataDir
		cfg.Headless = true
		srv, err := New(Options{Config: cfg, Version: "test"})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		return srv
	}

	first := instance()
	if code, body := post(first, `{"cmd":"create alias saved 'ls'"}`); code != http.StatusOK {
		t.Fatalf("create alias: %d %s", code, body)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "aliases", "saved.toml")); err != nil {
		t.Fatalf("the alias was not written to the data dir: %v", err)
	}

	// A SECOND instance is the restart: same data dir, nothing shared in memory.
	second := instance()
	if code, body := post(second, `{"cmd":"saved"}`); code != http.StatusOK {
		t.Fatalf("a saved alias did not run on a fresh instance: %d %s", code, body)
	}
}

/* The listener does not wait for yesterday's sessions (issue #353).
 *
 * Restoring the registry from disk is one manifest read and one fsync per session,
 * so a data dir with a few dozen archived sessions kept the socket closed for
 * seconds — and an MCP client whose handshake times out in 8s reported "0 tools"
 * against an instance that was only still reading. The order is now: bind, answer,
 * restore. This test holds the restore open and asserts the instance is serving and
 * reporting `restoring` while it is still in progress — a state, not a sleep.
 */
func TestServingStartsBeforeTheHistoryIsRestored(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	// The web UI is what publishes the state, so this test keeps it: the probe a
	// client reads is GET /api/daemon.
	srv, err := New(Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { srv.Close("test done") })

	release := make(chan struct{})
	var releaseOnce sync.Once
	open := func() { releaseOnce.Do(func() { close(release) }) }
	// A failure below must not leave the restore blocked, or the cleanup's Close
	// would wait out its bound for a reason the test created.
	t.Cleanup(open)
	restored := make(chan struct{})
	srv.restoreSessions = func() (map[string]bool, error) {
		defer close(restored)
		/* Bounded, not open-ended: a Start that waits for this (the bug this test is
		   about) must fail the assertions below rather than hang the run. */
		select {
		case <-release:
		case <-time.After(3 * time.Second):
		}
		return nil, nil
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Start returned while the restore is still blocked: the door is open.
	if !srv.Restoring() {
		t.Fatal("the instance reports itself fully loaded while the restore is still running")
	}
	// It answers, which is the property the issue is about — a client handshake
	// must not depend on the restore.
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/daemon", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/daemon while restoring = %d; want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"restoring":true`) {
		t.Errorf("the probe does not publish the restoring state: %s", rec.Body.String())
	}

	open()
	select {
	case <-restored:
	case <-time.After(5 * time.Second):
		t.Fatal("the restore never finished after it was released")
	}
	// The flag clears on its own once the work is done.
	for srv.Restoring() {
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRestoreKeepsResidentExtension(t *testing.T) {
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Headless = true
	srv, err := New(Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close("test done") })
	old := api.Session{ID: "old", Namespace: ns.ForExtensions("internal"), Status: api.SessionExited}
	if err := srv.store.SaveSession(old); err != nil {
		t.Fatal(err)
	}
	ext := &extensions.Extension{Name: "docs", Target: "internal", Resident: true, Paths: []string{cfg.DataDir}}
	if err := srv.extensions.Store().Save(ext); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	open := sync.OnceFunc(func() { close(release) })
	t.Cleanup(open)
	restore := srv.restoreSessions
	var restored map[string]bool
	srv.restoreSessions = func() (map[string]bool, error) {
		<-release
		ids, err := restore()
		restored = ids
		return ids, err
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	var liveID string
	deadline := time.Now().Add(15 * time.Second)
	for {
		st, _ := srv.extensions.Status(ext.Name)
		if st.Status == extensions.StatusAvailable && st.SessionID != "" {
			liveID = st.SessionID
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("resident unavailable: %+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
	open()
	select {
	case <-srv.restoreDone:
	case <-time.After(10 * time.Second):
		t.Fatal("restore hung")
	}
	if !restored[old.ID] || srv.sessMgr.Get(old.ID) != nil {
		t.Fatal("legacy extension was not restored and swept")
	}
	if s := srv.sessMgr.Get(liveID); restored[liveID] || s == nil || s.Info().Status != api.SessionRunning {
		t.Fatal("resident session lost during restore")
	}
}
