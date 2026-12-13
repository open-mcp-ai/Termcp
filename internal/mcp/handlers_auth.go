package mcp

import (
	"context"
	"strings"
	"time"

	"github.com/open-mcp-ai/termcp/mcp"

	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// KEYBOARD-INTERACTIVE, AND WHY IT IS A THIRD REPLY SHAPE.
//
// Every other connect answers one of two ways: a running session, or an error.
// A host that authenticates by ASKING (a one-time code, a bastion's MFA prompt)
// cannot answer until a person does, and the question only exists inside the
// handshake — so the call has to come back with the question instead of an
// answer. That is the whole of the `awaiting_auth` state: the session exists and
// is addressable, the connection is half-open, and the id that answers it is the
// id that becomes the running session when somebody answers.
//
// The third shape is only reachable when the PROFILE declares the method: a
// profile with `keyboard_interactive = true` parks here, one without it dials
// synchronously and keeps the two shapes it always had. There is no per-call
// opt-in — whether a host asks is not a flag.

// authWaitSlack is how much longer than one round the reply waits for the host
// to say anything at all. The dial itself is bounded by the profile's dial
// timeout, and the question by the round timeout; this only bounds the wait for
// the FIRST observation.
const authWaitSlack = 5 * time.Second

// authReply renders the outcome of a pending connect for a caller: either the
// question the host asked, or the running session it became, or why it failed.
//
// answer, when non-empty, is the pre-supplied first answer (`--answer $1`) — the
// one-call spelling for a code the caller already has.
func (s *Server) authReply(ctx context.Context, sess *session.Session, timeout time.Duration, answer string) (*mcp.CallToolResult, error) {
	b := sess.AuthBridge()
	if b == nil {
		return toolError(CodeInternalError, "%s", "pending session has no auth bridge"), nil
	}
	// THE WAIT IS A DEADLINE, NOT A BUDGET: Await returns on the first observation,
	// so a fast host costs nothing and the deadline only bounds how long a silent
	// one occupies the call.
	waitCtx, cancel := context.WithTimeout(ctx, timeout+authWaitSlack)
	defer cancel()

	st, err := b.Await(waitCtx)
	if err != nil {
		// The host said nothing inside the window. The session is real and still
		// pending, so this is news, not a failure: the caller can look again.
		return jsonResult(s.pendingReceipt(sess, session.AuthState{})), nil
	}
	if !st.Done && answer != "" {
		// The pre-supplied answer goes in as soon as there is a question to put it
		// to — that is what makes one call enough when the caller already has it.
		if err := b.Answer([]string{answer}); err != nil {
			return toolError(CodeInvalidArgument, "%s", err.Error()), nil
		}
		if st, err = b.Await(waitCtx); err != nil {
			return jsonResult(s.pendingReceipt(sess, session.AuthState{})), nil
		}
	}
	return s.authOutcome(ctx, sess, st)
}

// authOutcome turns one bridge state into the reply it means: still asking, now
// running, or failed.
func (s *Server) authOutcome(ctx context.Context, sess *session.Session, st session.AuthState) (*mcp.CallToolResult, error) {
	if !st.Done {
		return jsonResult(s.pendingReceipt(sess, st)), nil
	}
	if st.Error != "" {
		return toolError(CodeConnectionFailed, "%s", st.Error), nil
	}
	// Authenticated: the same receipt a synchronous connect gives, so the caller
	// reads one shape for "you have a session" whichever way it got here.
	return jsonResult(map[string]any{
		"session_id": sess.ID,
		"shell_id":   sess.PrimaryShellID(),
		"index":      sess.PrimaryShellIndex(),
		"status":     string(sess.Info().Status),
	}), nil
}

// pendingReceipt describes a session whose handshake is waiting for an answer.
func (s *Server) pendingReceipt(sess *session.Session, st session.AuthState) map[string]any {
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

// handleAuthSession answers the keyboard-interactive question a pending session
// is parked on, and reports what happened next: another round, the running
// session, or the refusal.
//
// It is the second half of a connect that parked on a question, and it is an
// internal operation name like session_start — the directive `auth` is the only
// way in.
func (s *Server) handleAuthSession(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := getString(args, "session_id", "")
	sess, bad := s.requireSession(sessionID)
	if bad != nil {
		return bad, nil
	}
	b := sess.AuthBridge()
	if b == nil {
		return toolError(CodeInvalidArgument, "%s",
			"this session was not created with keyboard-interactive authentication, so it has no question to answer"), nil
	}
	answer := getString(args, "answer", "")
	if strings.TrimSpace(answer) == "" {
		return toolError(CodeInvalidArgument, "%s", "answer is required: it is the reply to the host's question"), nil
	}
	if err := b.Answer([]string{answer}); err != nil {
		return toolError(CodeInvalidArgument, "%s", err.Error()), nil
	}
	st, err := b.Await(ctx)
	if err != nil {
		return toolError(CodeOperationFailed, "%s", err.Error()), nil
	}
	return s.authOutcome(ctx, sess, st)
}
