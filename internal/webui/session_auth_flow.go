package webui

import (
	"encoding/json"
	"net/http"

	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

func (h *Handler) handleSessionAuth(w http.ResponseWriter, r *http.Request) {
	var answer *api.AuthAnswer
	if r.Method == http.MethodPost {
		answer = new(api.AuthAnswer)
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(answer); err != nil || answer.ChallengeID == "" || answer.Answers == nil {
			writeAuthResult(w, session.AuthResult{Code: 400, Message: "provide challenge_id and an answers array"})
			return
		}
	}
	writeAuthResult(w, h.Sessions.Authentication(r.PathValue("flow_id"), "", answer, r.Method == http.MethodDelete))
}

func writeAuthResult(w http.ResponseWriter, result session.AuthResult) {
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case result.Challenge != nil:
		writeJSON(w, result.Code, result.Envelope())
	case result.Session != nil:
		writeCreatedSession(w, result.Session, result.Session.Info().SSHConfig)
	case result.Code == 204:
		w.WriteHeader(result.Code)
	default:
		http.Error(w, result.Message, result.Code)
	}
}
