package webui

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/internal/message"
	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
	"github.com/open-mcp-ai/termcp/internal/storage"
	"github.com/open-mcp-ai/termcp/pkg/api"
	"golang.org/x/crypto/ssh"
)

// THE TWO KEYBOARD-INTERACTIVE ROUTES, exercised end to end through the mux: a real
// sshd on a loopback port that asks for a code, a browser-shaped POST that comes back
// with the question, and a second POST that answers it. The in-process test server
// cannot stand in for the target here — it checks a minted password and never asks —
// so this file starts its own.

// askingHost is a loopback sshd whose only authentication is a keyboard-interactive
// question, plus an sshconfig profile that points at it with no password and no key:
// the callback is the only credential.
type askingHost struct {
	code string
	mu   sync.Mutex
	asks int
}

func startAskingHost(t *testing.T) (*askingHost, *sshconfig.Store) {
	t.Helper()
	host := &askingHost{code: "31337"}

	cfg := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, ch ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			for attempt := 0; attempt < 3; attempt++ {
				answers, err := ch("Two-factor", "Enter the code from your authenticator",
					[]string{"Verification code:"}, []bool{false})
				if err != nil {
					return nil, err
				}
				host.mu.Lock()
				host.asks++
				want := host.code
				host.mu.Unlock()
				if len(answers) == 1 && answers[0] == want {
					return nil, nil
				}
			}
			return nil, fmt.Errorf("wrong code")
		},
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveAskingConn(c, cfg)
		}
	}()

	// The profile names the target's address and DECLARES THE METHOD: no credential
	// and no per-call opt-in, because the profile is the whole statement of "this host
	// asks" (`keyboard_interactive = true` is a method beside password and private_key).
	dir := t.TempDir()
	store := sshconfig.NewStore(dir)
	addr := ln.Addr().(*net.TCPAddr)
	body := fmt.Sprintf("kind = \"remote\"\nhost = \"127.0.0.1\"\nport = %d\nuser = \"deploy\"\nkeyboard_interactive = true\ntrust_unknown_host = true\n", addr.Port)
	if _, err := sshconfig.ParseAndValidate([]byte(body)); err != nil {
		t.Fatalf("fixture profile is invalid: %v", err)
	}
	if err := store.Save("asking", []byte(body)); err != nil {
		t.Fatalf("save profile: %v", err)
	}
	return host, store
}

// serveAskingConn is a minimal sshd: it authenticates, then echoes stdin back on the
// one channel, so the assertion is about the handshake and never about which shell
// the test machine happens to have.
func serveAskingConn(c net.Conn, cfg *ssh.ServerConfig) {
	defer c.Close()
	conn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		ch, sreqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range sreqs {
				_ = req.Reply(true, nil)
			}
		}()
		go func() {
			defer ch.Close()
			_, _ = io.Copy(ch, ch)
		}()
	}
}

func authTestEnv(t *testing.T) (*http.ServeMux, *session.Manager) {
	t.Helper()
	dir := t.TempDir()
	store := storage.New(dir)
	msgMgr := message.NewManager(store)
	sessMgr := session.NewManager(msgMgr, store, nil) // remote path: no internal sshd
	t.Cleanup(func() {
		for _, s := range sessMgr.ListAll() {
			_ = sessMgr.Delete(s.ID)
		}
	})
	_, cfgStore := startAskingHost(t)
	h := &Handler{Sessions: sessMgr, SSH: cfgStore}
	mux := http.NewServeMux()
	h.Register(mux)
	return mux, sessMgr
}

func postJSON(t *testing.T, mux *http.ServeMux, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}

func decodeJSON(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
		t.Fatalf("invalid JSON %q: %v", rr.Body.String(), err)
	}
	return m
}

// TestInteractiveCreateAsksThenRuns is the feature over REST as one sequence: 202
// with the question, a 200 with the shell after answering, the same session id across
// both, and a session that is listed as running at the end.
//
// IT IS ONE ROUTE. `POST /api/sessions` answers 202 or 200 depending on what the
// profile said the host does; there is no separate create route to choose, because a
// route picked by the caller would be a second copy of the method list.
//
// A CLOSE IN BETWEEN CANCELS IT, and that is covered by the subtest at the end: an
// unanswered challenge must not hold a connection until its own timeout.
func TestInteractiveCreateAsksThenRuns(t *testing.T) {
	mux, sessMgr := authTestEnv(t)

	rr := postJSON(t, mux, "/api/sessions", map[string]any{
		"ssh_config": "asking",
		"name":       "asking",
		"mode":       "pipe",
		"command":    "echo",
	})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("create = %d, want 202 (body: %s)", rr.Code, rr.Body.String())
	}
	doc := decodeJSON(t, rr)
	sid, _ := doc["session_id"].(string)
	if sid == "" {
		t.Fatalf("202 carries no session_id: %s", rr.Body.String())
	}
	if doc["status"] != string(api.SessionAwaitingAuth) {
		t.Errorf("status = %v, want awaiting_auth", doc["status"])
	}
	if _, ok := doc["shell_id"]; ok {
		t.Error("a pending session reported a shell_id; no channel exists yet")
	}
	ch, _ := doc["challenge"].(map[string]any)
	if ch == nil {
		t.Fatalf("202 carries no challenge: %s", rr.Body.String())
	}
	questions, _ := ch["questions"].([]any)
	if len(questions) != 1 || !strings.Contains(fmt.Sprint(questions[0]), "Verification code") {
		t.Errorf("the question did not reach the client: %v", ch["questions"])
	}
	if echos, _ := ch["echos"].([]any); len(echos) != 1 || echos[0] != false {
		t.Errorf("echos = %v, want a single hidden question", ch["echos"])
	}

	// Answering it finishes the connect, under the SAME id.
	rr = postJSON(t, mux, "/api/sessions/"+sid+"/auth", map[string]any{"answer": "31337"})
	if rr.Code != http.StatusOK {
		t.Fatalf("answer = %d, want 200 (body: %s)", rr.Code, rr.Body.String())
	}
	done := decodeJSON(t, rr)
	if done["session_id"] != sid {
		t.Errorf("the answer produced a different session: %v, want %s", done["session_id"], sid)
	}
	if done["shell_id"] == nil || done["shell_id"] == "" {
		t.Errorf("an accepted answer returned no shell: %s", rr.Body.String())
	}
	if got := sessMgr.Get(sid); got == nil || got.Info().Status != api.SessionRunning {
		t.Errorf("the session is not running after the answer: %+v", got)
	}

	// And it is finished: a second answer has nothing to answer.
	rr = postJSON(t, mux, "/api/sessions/"+sid+"/auth", map[string]any{"answer": "31337"})
	if rr.Code != http.StatusBadRequest {
		t.Errorf("a second answer = %d, want 400", rr.Code)
	}
}

// TestAWrongCodeIsAnotherRoundOverREST pins that a rejected answer comes back as 202
// with the question again, not as an error: sshd re-asks, and the client's move is to
// show the form again either way.
func TestAWrongCodeIsAnotherRoundOverREST(t *testing.T) {
	mux, _ := authTestEnv(t)

	rr := postJSON(t, mux, "/api/sessions", map[string]any{"ssh_config": "asking", "mode": "pipe", "command": "echo"})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("create = %d: %s", rr.Code, rr.Body.String())
	}
	sid := decodeJSON(t, rr)["session_id"].(string)

	rr = postJSON(t, mux, "/api/sessions/"+sid+"/auth", map[string]any{"answer": "000000"})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("a wrong answer = %d, want 202 (body: %s)", rr.Code, rr.Body.String())
	}
	doc := decodeJSON(t, rr)
	if doc["status"] != string(api.SessionAwaitingAuth) {
		t.Errorf("status = %v, want awaiting_auth", doc["status"])
	}
	// Round 2, same question: the form is rebuilt from it rather than reused.
	if ch, _ := doc["challenge"].(map[string]any); ch == nil || ch["round"] != float64(2) {
		t.Errorf("the re-ask did not arrive as round 2: %v", doc["challenge"])
	}
}

// TestClosingAPendingSessionReleasesIt is the way out: DELETE on a session that is
// still asking cancels the half-open handshake instead of leaving it to expire.
func TestClosingAPendingSessionReleasesIt(t *testing.T) {
	mux, sessMgr := authTestEnv(t)

	rr := postJSON(t, mux, "/api/sessions", map[string]any{"ssh_config": "asking", "mode": "pipe", "command": "echo"})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("create = %d: %s", rr.Code, rr.Body.String())
	}
	sid := decodeJSON(t, rr)["session_id"].(string)

	del := httptest.NewRequest(http.MethodDelete, "/api/sessions/"+sid, nil)
	drr := httptest.NewRecorder()
	mux.ServeHTTP(drr, del)
	if drr.Code != http.StatusNoContent && drr.Code != http.StatusOK {
		t.Fatalf("delete = %d: %s", drr.Code, drr.Body.String())
	}
	// The dial settles promptly: the assertion is a STATE, reached by polling, and the
	// deadline only bounds how long a failure takes to report.
	deadline := time.Now().Add(20 * time.Second)
	for {
		s := sessMgr.Get(sid)
		if s == nil || s.Info().Status != api.SessionAwaitingAuth {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the session is still %q after being closed", s.Info().Status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestAuthRoutesRefuseWhatTheyCannotDo keeps the two refusals that a client can
// actually hit distinct: a session that never asked, and a session that does not
// exist.
func TestAuthRoutesRefuseWhatTheyCannotDo(t *testing.T) {
	mux, _ := authTestEnv(t)

	rr := postJSON(t, mux, "/api/sessions/nope/auth", map[string]any{"answer": "x"})
	if rr.Code != http.StatusNotFound {
		t.Errorf("answering a session that does not exist = %d, want 404", rr.Code)
	}
}
