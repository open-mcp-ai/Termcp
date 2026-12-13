package session

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/open-mcp-ai/termcp/pkg/api"
)

// Allow time to fetch a code, but bound the handshake even if a jump chain
// or a misconfigured peer keeps asking for another round.
const (
	authRound    = 90 * time.Second
	authLifetime = 5 * time.Minute
)

type AuthResult struct {
	Code      int
	Message   string
	Challenge *api.AuthChallenge
	Session   *Session
	Mode      string
}

func (r AuthResult) Envelope() map[string]any {
	return map[string]any{"status": "auth_challenge", "flow_id": r.Challenge.FlowID, "auth_challenge": r.Challenge}
}

type authRequest struct {
	answer *api.AuthAnswer
	cancel bool
	reply  chan AuthResult
}

type authFlow struct {
	namespace string
	requests  chan authRequest
	done      chan struct{}
}

func (m *Manager) StopAuthentication() { m.cancelAuth() }

func (m *Manager) StartAuthentication(cfg Config) AuthResult {
	return m.startAuthentication(cfg, authRound, authLifetime, m.Create)
}

func (m *Manager) startAuthentication(cfg Config, round, lifetime time.Duration, create func(Config) (*Session, error)) AuthResult {
	ctx, cancel := context.WithTimeout(m.authContext, lifetime)
	id := rand.Text()
	first := make(chan AuthResult, 1)
	f := &authFlow{namespace: cfg.Namespace, requests: make(chan authRequest), done: make(chan struct{})}
	m.authFlows.Store(id, f)
	prompts := make(chan api.AuthChallenge)
	answers := make(chan []string, 1)
	completed := make(chan AuthResult)
	cfg.Ctx = ctx
	cfg.KeyboardInteractive = func(ctx context.Context, hop, name, instruction string, questions []string, echos []bool) ([]string, error) {
		c := api.AuthChallenge{FlowID: id, ChallengeID: rand.Text(), Hop: hop, Name: name, Instruction: instruction, Questions: questions, Echos: echos}
		select {
		case prompts <- c:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case a := <-answers:
			return a, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	go func() {
		sess, err := create(cfg)
		result := AuthResult{Code: 200, Session: sess, Mode: string(cfg.Mode)}
		if err != nil {
			result = AuthResult{Code: 400, Message: "SSH authentication or session creation failed"}
		}
		select {
		case completed <- result:
		case <-f.done:
			if sess != nil {
				_ = m.Delete(sess.ID)
			}
		}
	}()
	// One owner serializes transitions. A pending reply belongs to the dialer
	// or the accepted POST. While a prompt is outstanding there is no waiter.
	go func() {
		pending := first
		var current *api.AuthChallenge
		var timeout <-chan time.Time
		var deadline time.Time
		rounds := 0
		result := AuthResult{Code: 410, Message: "authentication expired"}
		var canceled chan AuthResult
		defer func() {
			m.authFlows.Delete(id)
			cancel()
			close(f.done)
			if pending != nil {
				pending <- result
			}
			if canceled != nil {
				canceled <- AuthResult{Code: 204}
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timeout:
				return
			case result = <-completed:
				return
			case c := <-prompts:
				rounds++
				c.Round = rounds
				current = &c
				deadline = time.Now().Add(round)
				timeout = time.After(round)
				pending <- AuthResult{Code: 202, Challenge: current}
				pending = nil
			case req := <-f.requests:
				a := req.answer
				switch {
				case req.cancel:
					canceled = req.reply
					result.Message = "authentication canceled"
					return
				case current == nil || (a != nil && a.ChallengeID != current.ChallengeID):
					req.reply <- inactiveChallenge
				case ctx.Err() != nil || !time.Now().Before(deadline):
					req.reply <- result
					return
				case a == nil:
					req.reply <- AuthResult{Code: 200, Challenge: current}
				case len(a.Answers) != len(current.Questions):
					req.reply <- AuthResult{Code: 400, Message: "supply one answer per question, in order"}
				default:
					current, timeout, pending = nil, nil, req.reply
					answers <- a.Answers
				}
			}
		}
	}()
	return <-first
}

var inactiveChallenge = AuthResult{Code: 409, Message: "challenge is no longer active"}

func (m *Manager) Authentication(id, namespace string, answer *api.AuthAnswer, cancel bool) AuthResult {
	if v, ok := m.authFlows.Load(id); ok {
		f := v.(*authFlow)
		if f.namespace == namespace {
			req := authRequest{answer: answer, cancel: cancel, reply: make(chan AuthResult, 1)}
			select {
			case f.requests <- req:
				return <-req.reply
			case <-f.done:
			}
		}
	}
	if answer != nil {
		return inactiveChallenge
	}
	return AuthResult{Code: 404, Message: "authentication flow not found"}
}
