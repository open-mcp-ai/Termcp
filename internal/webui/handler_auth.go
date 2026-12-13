package webui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// KEYBOARD-INTERACTIVE OVER REST, AND WHY THE HUMAN NEEDS IT.
//
// The MCP side of this feature lets the AI ask a person for a code; this side is
// how the person answers. A host like a JumpServer asks its question DURING the
// handshake, so the answer cannot ride in the create request the browser already
// sent — the request has to come back with the question, and the answer has to go
// back in a second call:
//
//	POST /api/sessions             create; 202 + the question, or 200 + the shell
//	POST /api/sessions/{id}/auth   answer the question it is parked on
//
// THERE IS ONE CREATE ROUTE. There used to be a second one (/api/sessions/auth)
// whose whole meaning was "this host may ask": the browser had to know in advance,
// which made the caller a second place the method list lived. The profile declares
// the method now (`keyboard_interactive = true`), so the route that dials reads the
// profile and answers 202 or 200 by itself.

// authWaitSlack bounds the wait for the FIRST observation of a pending handshake:
// the dial has its own timeout and a round has its own, so this only covers the
// gap between "connecting" and "asked something".
const authWaitSlack = 5 * time.Second

// authWait waits, briefly and boundedly, for a pending session to say something.
// ok=false means it said nothing inside the window — which is not a failure: the
// session is real and still pending, so the answer is "ask again later".
func authWait(ctx context.Context, b *session.AuthBridge) (session.AuthState, bool) {
	waitCtx, cancel := context.WithTimeout(ctx, b.Timeout()+authWaitSlack)
	defer cancel()
	st, err := b.Await(waitCtx)
	if err != nil {
		return session.AuthState{}, false
	}
	return st, true
}

// authBody is the reply for a session that is still waiting: the question in the
// host's own words, and the id to answer it under.
func authBody(sess *session.Session, st session.AuthState) map[string]any {
	out := map[string]any{
		"session_id": sess.ID,
		"status":     string(api.SessionAwaitingAuth),
	}
	if st.Questions != nil {
		out["challenge"] = map[string]any{
			"id":          st.ID,
			"round":       st.Round,
			"name":        st.Name,
			"instruction": st.Instruction,
			"questions":   st.Questions,
			"echos":       st.Echos,
		}
	}
	return out
}

// handleAuthSession answers the question a pending session is parked on.
// POST /api/sessions/{id}/auth
//
//	200  accepted: the session is running (body is the ordinary create reply)
//	202  the host asked again — including when it rejected the answer, because a
//	     server that re-asks is exactly what a wrong code looks like on the wire
//	400  nothing is waiting (already answered, or this session never asked)
//	404  no such session
func (h *Handler) handleAuthSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess := h.Sessions.Get(id)
	if sess == nil {
		http.NotFound(w, r)
		return
	}
	b := sess.AuthBridge()
	if b == nil {
		http.Error(w, "this session was not started with interactive authentication, so it has no question to answer", http.StatusBadRequest)
		return
	}
	var body struct {
		// Answer is the reply to the question. A round with several questions takes
		// a list; the single string is the ordinary case (one code) and is what the
		// Web UI sends.
		Answer  string   `json:"answer"`
		Answers []string `json:"answers"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	answers := body.Answers
	if len(answers) == 0 && body.Answer != "" {
		answers = []string{body.Answer}
	}
	if len(answers) == 0 || strings.TrimSpace(answers[0]) == "" {
		http.Error(w, "answer is required", http.StatusBadRequest)
		return
	}
	if err := b.Answer(answers); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	st, ok := authWait(r.Context(), b)
	if !ok || !st.Done {
		writeJSON(w, http.StatusAccepted, authBody(sess, st))
		return
	}
	if st.Error != "" {
		// The answer was accepted but the connection did not come up. 502 rather
		// than 400: the browser did nothing wrong, the target did.
		http.Error(w, st.Error, http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session_id": sess.ID,
		"shell_id":   sess.PrimaryShellID(),
		"ssh_config": sess.Info().SSHConfig,
		"index":      sess.PrimaryShellIndex(),
	})
}
