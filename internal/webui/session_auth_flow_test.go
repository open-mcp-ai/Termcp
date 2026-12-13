package webui

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charmbracelet/ssh"
	"github.com/open-mcp-ai/termcp/pkg/api"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestAuthResponsesAreNotCacheable(t *testing.T) {
	e := newHostAttributionEnv(t)
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	peer := &ssh.Server{
		HostSigners: []ssh.Signer{signer},
		Handler:     func(s ssh.Session) { <-s.Context().Done() },
		KeyboardInteractiveHandler: func(_ ssh.Context, ask gossh.KeyboardInteractiveChallenge) bool {
			for range 2 {
				if _, err := ask("login", "verify", []string{"Code?"}, []bool{false}); err != nil {
					return false
				}
			}
			return true
		},
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go peer.Serve(ln)
	t.Cleanup(func() { peer.Close() })
	t.Cleanup(e.sessMgr.StopAuthentication)
	profile := fmt.Sprintf("kind='remote'\nhost='127.0.0.1'\nport=%d\nuser='test'\nauth_method='keyboard-interactive'\nknown_hosts='%s'", ln.Addr().(*net.TCPAddr).Port, knownhosts.Line([]string{ln.Addr().String()}, signer.PublicKey()))
	if err := e.store.Save("challenge", []byte(profile)); err != nil {
		t.Fatal(err)
	}

	post := func(path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rr := httptest.NewRecorder()
		e.mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		if rr.Code != want {
			t.Fatalf("POST %s = %d, want %d: %s", path, rr.Code, want, rr.Body.String())
		}
		if got := rr.Result().Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("POST %s (%d) Cache-Control = %q, want no-store", path, want, got)
		}
		return rr
	}
	rr := post("/api/sessions", `{"ssh_config":"challenge","auth_method":"keyboard-interactive","mode":"pipe","command":"probe"}`, 202)
	for _, want := range []int{202, 200} {
		var doc struct {
			Challenge api.AuthChallenge `json:"auth_challenge"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		path := "/api/session-auth/" + doc.Challenge.FlowID
		post(path, `{}`, 400)
		post(path, `{"challenge_id":"stale","answers":[]}`, 409)
		rr = post(path, fmt.Sprintf(`{"challenge_id":%q,"answers":["example"]}`, doc.Challenge.ChallengeID), want)
	}
	plain := e.post(t, `{"ssh_config":"internal"}`)
	if plain.Code != 200 || plain.Result().Header.Get("Cache-Control") != "" {
		t.Fatalf("ordinary session creation returned %d with headers %v", plain.Code, plain.Result().Header)
	}
}
