package session

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/pkg/api"
	"golang.org/x/crypto/ssh"
)

// A HOST THAT AUTHENTICATES BY ASKING is the case this file exists for, and the
// in-process test server cannot reach it: that one checks a minted password. So
// these tests run a real (if tiny) sshd on a loopback port and make it ask, the
// way a bastion with a one-time code does.
//
// A REJECTED ANSWER RE-ASKS INSIDE THE SAME CALLBACK, which is what sshd does
// (PAM asks again rather than failing the method), and it is why "wrong code"
// reaches the caller as round 2 of the same question rather than as an error.

// askingSSHServer is a loopback sshd whose only authentication is a
// keyboard-interactive question.
type askingSSHServer struct {
	addr string

	mu    sync.Mutex
	code  string
	asks  int
	stale bool
}

// askingServer starts the above. code is the one accepted answer.
func askingServer(t *testing.T, code string) *askingSSHServer {
	t.Helper()
	s := &askingSSHServer{code: code}

	cfg := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, ch ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			// THREE ATTEMPTS, then the method fails: enough to show a re-ask, few
			// enough that a test which never answers cannot spin.
			for attempt := 0; attempt < 3; attempt++ {
				answers, err := ch("Two-factor", "Enter the code from your authenticator",
					[]string{"Verification code:"}, []bool{false})
				if err != nil {
					return nil, err
				}
				s.mu.Lock()
				s.asks++
				want := s.code
				s.mu.Unlock()
				if len(answers) == 1 && answers[0] == want {
					return nil, nil
				}
			}
			return nil, errAskingRejected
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
	s.addr = ln.Addr().String()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveAskingConn(c, cfg)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

var errAskingRejected = &askingError{"wrong code"}

type askingError struct{ msg string }

func (e *askingError) Error() string { return e.msg }

// serveAskingConn is a minimal sshd: it authenticates, then serves one "session"
// channel per connection by echoing stdin back, whatever command was asked for.
// ECHO INSTEAD OF EXEC keeps the test independent of what the target OS calls its
// shell — the assertion is about the handshake, not about running anything.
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
		ch, reqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range reqs {
				// every request is accepted, so the client's exec/pty setup cannot
				// be what a failure is attributed to
				_ = req.Reply(true, nil)
			}
		}()
		go func() {
			defer ch.Close()
			_, _ = io.Copy(ch, ch)
		}()
	}
}

func (s *askingSSHServer) remoteCfg(t *testing.T) *RemoteSSH {
	t.Helper()
	host, port, err := net.SplitHostPort(s.addr)
	if err != nil {
		t.Fatal(err)
	}
	// NO password and NO key: the callback is the only credential, which is the
	// shape a keyboard-interactive-only host requires.
	return &RemoteSSH{
		Host:               host,
		Port:               atoi(t, port),
		User:               "deploy",
		TrustUnknownHost:   true,
		DialTimeoutSeconds: 10,
	}
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			t.Fatalf("not a number: %q", s)
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// pendingSession builds the session-under-test: a record created without a
// connection, dialling this server, answering through bridge.
func (s *askingSSHServer) pendingSession(t *testing.T, bridge *AuthBridge, name string) *Session {
	t.Helper()
	cfg := Config{
		Command:         "ignore-me",
		Mode:            api.ModePipe,
		Name:            name,
		Remote:          s.remoteCfg(t),
		InteractiveAuth: bridge,
		Ctx:             context.Background(),
	}
	sess := NewPending(cfg, nil)
	sess.StartDial(nil, cfg)
	t.Cleanup(func() { sess.Terminate(false, 0) })
	return sess
}

// TestInteractiveAuthBecomesARunningSession is the whole feature as one
// assertion: a pending session that reports the question, takes the answer, and
// turns into the running session it always was — same id, not a replacement.
//
// IT WAITS ON STATES, NOT DURATIONS. Every wait polls until the state being
// awaited is observed, under a deadline that only bounds how long a FAILURE takes
// to report: a slow machine costs extra iterations, never extra seconds.
func TestInteractiveAuthBecomesARunningSession(t *testing.T) {
	srv := askingServer(t, "424242")
	bridge := NewAuthBridge(0)
	sess := srv.pendingSession(t, bridge, "asking")

	if got := sess.Info().Status; got != api.SessionAwaitingAuth {
		t.Fatalf("a pending session is %q, want %q", got, api.SessionAwaitingAuth)
	}
	// The shell id is minted from the config (it is what was ASKED for), but no
	// channel exists yet: that is the difference between addressable and usable.
	if sess.PrimaryShell() != nil {
		t.Fatal("a pending session has a channel: nothing can exist before the handshake")
	}
	id := sess.ID

	st := awaitRound(t, bridge, 1)
	if len(st.Questions) != 1 || !strings.Contains(st.Questions[0], "Verification code") {
		t.Fatalf("the question did not reach the caller: %+v", st)
	}
	if len(st.Echos) != 1 || st.Echos[0] {
		t.Fatalf("a code must be hidden, got echos=%v", st.Echos)
	}
	if sess.Info().Status != api.SessionAwaitingAuth {
		t.Fatalf("status changed before the answer: %q", sess.Info().Status)
	}

	if err := bridge.Answer([]string{"424242"}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if err := sess.AwaitDial(deadlineContext(t, 60*time.Second)); err != nil {
		t.Fatalf("the dial did not settle: %v", err)
	}
	if got := sess.Info().Status; got != api.SessionRunning {
		t.Fatalf("after the answer the session is %q, want %q", got, api.SessionRunning)
	}
	if sess.ID != id {
		t.Fatalf("the id changed across the answer: %q → %q", id, sess.ID)
	}
	if sess.PrimaryShell() == nil {
		t.Fatal("a running session has no channel to drive")
	}
}

// TestAWrongAnswerIsAnotherRound is the shape a rejected code has on the wire: the
// server asks again. If this became an error, a typo would read as a broken host.
func TestAWrongAnswerIsAnotherRound(t *testing.T) {
	srv := askingServer(t, "c0ffee")
	bridge := NewAuthBridge(0)
	sess := srv.pendingSession(t, bridge, "reask")

	awaitRound(t, bridge, 1)
	if err := bridge.Answer([]string{"000000"}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	st := awaitRound(t, bridge, 2)
	if len(st.Questions) != 1 {
		t.Fatalf("the re-ask did not reach the caller: %+v", st)
	}
	if got := sess.Info().Status; got != api.SessionAwaitingAuth {
		t.Fatalf("a rejected answer left the session %q, want %q", got, api.SessionAwaitingAuth)
	}

	if err := bridge.Answer([]string{"c0ffee"}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if err := sess.AwaitDial(deadlineContext(t, 60*time.Second)); err != nil {
		t.Fatalf("the second answer did not settle the dial: %v", err)
	}
	if got := sess.Info().Status; got != api.SessionRunning {
		t.Fatalf("after the right answer the session is %q", got)
	}
}

// TestCancelEndsAPendingDial pins the exit: "nobody is going to answer" has to be
// a way out, and it must not wait for the round timer to discover it.
func TestCancelEndsAPendingDial(t *testing.T) {
	srv := askingServer(t, "abcd")
	bridge := NewAuthBridge(0)
	sess := srv.pendingSession(t, bridge, "coldfeet")

	awaitRound(t, bridge, 1)
	sess.Terminate(false, 0)
	ctx := deadlineContext(t, 60*time.Second)
	if err := sess.AwaitDial(ctx); err == nil {
		t.Fatal("a cancelled pending dial reported success")
	}
	if st, err := bridge.Await(ctx); err != nil || !st.Done {
		t.Fatalf("the bridge still waits after cancel: %+v %v", st, err)
	}
	if got := sess.Info().Status; got == api.SessionRunning {
		t.Fatal("a cancelled session reports running")
	}
}

// TestAnswerWithNoQuestionIsRefused keeps "nothing is waiting" and "here is an
// answer" from being different things: a bridge that answered a round nobody asked
// would hand a credential to the next thing that asks.
func TestAnswerWithNoQuestionIsRefused(t *testing.T) {
	b := NewAuthBridge(0)
	if err := b.Answer([]string{"x"}); err == nil {
		t.Fatal("an answer with no round waiting was accepted")
	}
	if err := b.Answer(nil); err == nil {
		t.Fatal("an empty answer was accepted")
	}
	b.Finish(nil)
	if err := b.Answer([]string{"x"}); err == nil {
		t.Fatal("an answer after the handshake ended was accepted")
	}
}

// TestRoundTimeoutAbandonsTheConnection is the boundary that keeps a forgotten
// challenge from holding a connection for the process's lifetime.
func TestRoundTimeoutAbandonsTheConnection(t *testing.T) {
	srv := askingServer(t, "abcd")
	bridge := NewAuthBridge(200 * time.Millisecond)
	sess := srv.pendingSession(t, bridge, "nobody-answers")

	awaitRound(t, bridge, 1)
	if err := sess.AwaitDial(deadlineContext(t, 60*time.Second)); err == nil {
		t.Fatal("an unanswered round left the dial running")
	}
	if got := sess.Info().Status; got == api.SessionRunning {
		t.Fatal("an expired challenge produced a running session")
	}
}

// awaitRound polls until the bridge reports round n, and fails on the deadline —
// or when the handshake ends underneath it, which is a different failure and says
// so. The per-call window is small on purpose: the loop is the wait.
func awaitRound(t *testing.T, b *AuthBridge, n int) AuthState {
	t.Helper()
	ctx := deadlineContext(t, 60*time.Second)
	for {
		probe, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		st, err := b.Await(probe)
		cancel()
		if err == nil && st.Round >= n {
			return st
		}
		if st.Done {
			t.Fatalf("the handshake ended before round %d: %+v", n, st)
		}
		if ctx.Err() != nil {
			t.Fatalf("round %d never arrived", n)
		}
	}
}

// deadlineContext is a bounded context whose cancel is registered on t.Cleanup, for
// the waits whose context outlives one statement.
func deadlineContext(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}
