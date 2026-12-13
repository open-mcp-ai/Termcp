package mcp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/internal/message"
	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
	"github.com/open-mcp-ai/termcp/internal/storage"
	"github.com/open-mcp-ai/termcp/internal/webui"
	"github.com/open-mcp-ai/termcp/pkg/api"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestAuthRejectsWholeBatch(t *testing.T) {
	s := newTestServer(t)
	for _, cmd := range []string{"help; auth FLOW", "help&&auth FLOW", "auth FLOW & help"} {
		secret := rand.Text()
		r, err := s.handleTerm(t.Context(), makeRequest(argsOf("cmd", cmd, "args", []any{map[string]any{"answers": []string{secret}}})))
		if err != nil {
			t.Fatal(err)
		}
		text := toolResultText(r)
		if !r.IsError || strings.Count(text, "TERM/1 ") != 1 || !strings.Contains(text, "auth must be the only statement") || strings.Contains(text, secret) {
			t.Errorf("%q did not return a single private batch refusal", cmd)
		}
	}
}

// A real peer with two prompts and a pipe that emits one line on exec.
func authPeer(t *testing.T, store *sshconfig.Store, secret string) string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
		for range 2 {
			a, err := ask("login", "verify", []string{"Code?"}, []bool{false})
			if err != nil || len(a) != 1 || a[0] != secret {
				return nil, errors.New("incorrect response")
			}
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	profile := fmt.Sprintf("kind='remote'\nhost='127.0.0.1'\nport=%d\nuser='test'\nauth_method='keyboard-interactive'\nknown_hosts='%s'", listener.Addr().(*net.TCPAddr).Port, knownhosts.Line([]string{listener.Addr().String()}, signer.PublicKey()))
	if err := store.Save("challenge", []byte(profile)); err != nil {
		t.Fatal(err)
	}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		peer, chans, requests, err := ssh.NewServerConn(conn, cfg)
		if err != nil {
			return
		}
		defer peer.Close()
		go ssh.DiscardRequests(requests)
		for ch := range chans {
			stream, reqs, err := ch.Accept()
			if err != nil {
				return
			}
			for req := range reqs {
				req.Reply(true, nil)
				if req.Type == "exec" {
					fmt.Fprintln(stream, "ready")
				}
			}
		}
	}()
	return listener.Addr().String()
}

func TestInteractiveAuthSurfaces(t *testing.T) {
	for _, surface := range []string{"http", "term", "cancel"} {
		t.Run(surface, func(t *testing.T) {
			dir := t.TempDir()
			log, err := os.Create(filepath.Join(dir, "log.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(log, nil)))
			defer slog.SetDefault(old)
			secret := rand.Text()
			store := storage.New(dir)
			messages := message.NewManager(store)
			manager := session.NewManager(messages, store, nil)
			defer func() {
				manager.StopAuthentication()
				for _, s := range manager.ListAll() {
					_ = manager.Delete(s.ID)
				}
			}()
			profiles := sshconfig.NewStore(dir)
			hop := authPeer(t, profiles, secret)
			server := New(manager, messages, profiles, nil, "test")
			mux := http.NewServeMux()
			(&webui.Handler{Sessions: manager, SSH: profiles, MsgMgr: messages}).Register(mux)
			request := func(method, path, body string, want int) string {
				t.Helper()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body)))
				if strings.Contains(w.Body.String(), secret) {
					t.Fatal("HTTP answer leak")
				}
				if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
				}
				return w.Body.String()
			}
			call := func(args map[string]any, want int) string {
				t.Helper()
				result, err := withLogging("term", server.handleTerm, server)(t.Context(), makeRequest(args))
				if err != nil {
					t.Fatal(err)
				}
				text := toolResultText(result)
				if strings.Contains(text, secret) {
					t.Fatal("term answer leak")
				}
				if !strings.Contains(text, fmt.Sprintf(" %d ", want)) {
					t.Fatalf("unexpected term reply: %s", text)
				}
				return text
			}
			var text string
			if surface == "term" {
				text = call(argsOf("cmd", "connect challenge --auth keyboard-interactive --argv probe"), 202)
			} else {
				text = request("POST", "/api/sessions", `{"ssh_config":"challenge","auth_method":"keyboard-interactive","mode":"pipe","command":"probe"}`, 202)
			}
			for round := 1; round <= 2; round++ {
				var doc struct {
					Challenge api.AuthChallenge `json:"auth_challenge"`
				}
				start := strings.IndexByte(text, '{')
				if start < 0 || json.NewDecoder(strings.NewReader(text[start:])).Decode(&doc) != nil || doc.Challenge.Round != round {
					t.Fatalf("missing challenge: %s", text)
				}
				c := doc.Challenge
				if c.Hop != hop {
					t.Fatalf("got hop %q, want %q", c.Hop, hop)
				}
				path := "/api/session-auth/" + c.FlowID
				if !strings.Contains(request("GET", path, "", 200), c.ChallengeID) {
					t.Fatal("lost round")
				}
				if surface == "cancel" {
					request("DELETE", path, "", 204)
					request("GET", path, "", 404)
					return
				}
				answer := argsOf("challenge_id", c.ChallengeID, "answers", []any{secret})
				want := 202
				if round == 2 {
					want = 200
				}
				if surface == "term" {
					call(argsOf("cmd", "auth "+c.FlowID+" $1", "args", []any{answer}), 400)
					text = call(argsOf("cmd", "auth "+c.FlowID, "args", []any{answer}), want)
				} else {
					request("POST", path, `{"challenge_id":"`+c.ChallengeID+`","answers":[]}`, 400)
					body, _ := json.Marshal(answer)
					text = request("POST", path, string(body), want)
					request("POST", path, string(body), 409)
				}
			}
			sessions := manager.ListAll()
			if len(sessions) != 1 || !strings.Contains(text, sessions[0].ID) {
				t.Fatalf("missing session: %s", text)
			}
			handle := sessions[0].ID + ":1"
			if surface == "term" && !strings.Contains(text, handle) {
				t.Fatal("missing handle")
			}
			if !server.awaitShellReady(t.Context(), handle, 10*time.Second) {
				t.Fatal("pipe did not produce output")
			}
			manager.Shutdown(sessions[0].ID, true)
			var sawOutput, sawLog bool
			if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
				// Only the logs are stable while exit watchers replace manifests.
				if err != nil || entry.IsDir() || (entry.Name() != "log.bin" && entry.Name() != "log.jsonl") {
					return err
				}
				data, err := os.ReadFile(path)
				if entry.Name() == "log.bin" && bytes.Contains(data, []byte("ready")) {
					sawOutput = true
				}
				if path == log.Name() && bytes.Contains(data, []byte("not logged: the call declared secrets")) {
					sawLog = true
				}
				if bytes.Contains(data, []byte(secret)) {
					t.Errorf("answer leaked in %s", entry.Name())
				}
				if bytes.Contains(data, []byte("Code?")) {
					t.Errorf("prompt leaked in %s", entry.Name())
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if !sawOutput || (surface == "term" && !sawLog) {
				t.Fatalf("missing session output or protected call log: %v %v", sawOutput, sawLog)
			}
		})
	}
}
