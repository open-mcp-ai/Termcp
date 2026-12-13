package session

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/open-mcp-ai/termcp/pkg/api"
)

func testAuthFlow(t *testing.T, m *Manager, round, total time.Duration) *api.AuthChallenge {
	t.Helper()
	first := m.startAuthentication(Config{}, round, total, func(cfg Config) (*Session, error) {
		for range 2 {
			answers, err := cfg.KeyboardInteractive(cfg.Ctx, "target.example:22", "login", "verify", []string{"code"}, []bool{false})
			if err != nil {
				return nil, err
			}
			if len(answers) != 1 || answers[0] != "example" {
				t.Error("incorrect answer delivered")
			}
		}
		return &Session{}, nil
	})
	if first.Code != 202 || first.Challenge.Round != 1 {
		t.Fatal("missing first challenge")
	}
	return first.Challenge
}

func TestAuthFlowRounds(t *testing.T) {
	m := NewManager(nil, nil, nil)
	defer m.StopAuthentication()
	c := testAuthFlow(t, m, authRound, authLifetime)
	a := &api.AuthAnswer{ChallengeID: c.ChallengeID}
	submit := func() AuthResult { return m.Authentication(c.FlowID, "", a, false) }
	if submit().Code != 400 || m.Authentication(c.FlowID, "", nil, false).Challenge.ChallengeID != c.ChallengeID {
		t.Fatal("wrong count consumed challenge")
	}
	a.Answers = []string{"example"}
	if m.Authentication(c.FlowID, "other", a, false).Code != 409 {
		t.Fatal("cross namespace submission")
	}
	second := submit()
	if second.Code != 202 || second.Challenge.Round != 2 || second.Challenge.ChallengeID == a.ChallengeID || submit().Code != 409 {
		t.Fatal("round was reused")
	}
	a.ChallengeID = second.Challenge.ChallengeID
	if submit().Code != 200 || submit().Code != 409 {
		t.Fatal("final answer was not single use")
	}
}

func TestAuthFlowCleanup(t *testing.T) {
	for _, kind := range []string{"cancel", "round", "total", "shutdown"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := NewManager(nil, nil, nil)
				defer m.StopAuthentication()
				round := authRound
				if kind == "total" {
					round = time.Hour
				}
				id := testAuthFlow(t, m, round, authLifetime).FlowID
				switch kind {
				case "cancel":
					if m.Authentication(id, "", nil, true).Code != 204 {
						t.Fatal("cancel failed")
					}
				case "shutdown":
					m.StopAuthentication()
				default:
					deadline := min(round, authLifetime)
					<-time.After(deadline - time.Second)
					if m.Authentication(id, "", nil, false).Code != 200 {
						t.Fatal("expired early")
					}
					<-time.After(time.Second)
				}
				synctest.Wait()
				if m.Authentication(id, "", nil, false).Code != 404 {
					t.Fatal("flow still registered")
				}
			})
		})
	}
}

func TestAuthFlowConcurrentSubmit(t *testing.T) {
	m := NewManager(nil, nil, nil)
	defer m.StopAuthentication()
	c := testAuthFlow(t, m, authRound, authLifetime)
	a := &api.AuthAnswer{ChallengeID: c.ChallengeID, Answers: []string{"example"}}
	replies := make(chan int, 2)
	for range 2 {
		go func() { replies <- m.Authentication(c.FlowID, "", a, false).Code }()
	}
	x, y := <-replies, <-replies
	if min(x, y) != 202 || max(x, y) != 409 {
		t.Fatalf("concurrent submissions got %d and %d", x, y)
	}
}
