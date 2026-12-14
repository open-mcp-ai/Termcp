package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-mcp-ai/termcp/internal/sshclient"
)

// DefaultAuthTimeoutSeconds bounds ONE round of a keyboard-interactive
// challenge: how long the server waits for an answer before the handshake is
// abandoned. It is the same order as RecommendedDialTimeoutSeconds because it
// bounds the same kind of thing — a connection being established — and the wait
// is a person reading a code off a phone, not a machine.
const DefaultAuthTimeoutSeconds = 120

// errAuthCancelled is why a challenge stops waiting when the session is closed
// under it. It is a sentence because it ends up in a session's exit reason.
var errAuthCancelled = errors.New("the keyboard-interactive challenge was cancelled")

// AuthState is one round of a keyboard-interactive challenge, or the end of the
// handshake.
//
// It is the whole of what leaves this package about a challenge: the questions
// the server asked and whether anything is still waiting for an answer. The
// answers travel the other way and are never stored here.
type AuthState struct {
	Round       int      `json:"round"`
	ID          string   `json:"id,omitempty"`
	Name        string   `json:"name,omitempty"`
	Instruction string   `json:"instruction,omitempty"`
	Questions   []string `json:"questions,omitempty"`
	// Echos is per question, not per round: one question may be a password (hidden)
	// while the next is a code the server echoes back.
	Echos []bool `json:"echos,omitempty"`
	// Done means the handshake is over and nothing can be answered any more.
	Done bool `json:"done"`
	// Error is why it ended, when it did not end in a running session.
	Error string `json:"error,omitempty"`
}

// Prompt is the round as one line, for an error message: `round 2 "Verification code:"`.
func (s AuthState) Prompt() string {
	return describeRound(s.Round, s.Questions)
}

// describeRound names a round by its number and its question(s). It never
// includes an answer: this text goes into errors and logs.
func describeRound(round int, questions []string) string {
	quoted := make([]string, 0, len(questions))
	for _, q := range questions {
		quoted = append(quoted, fmt.Sprintf("%q", q))
	}
	if len(quoted) == 0 {
		return fmt.Sprintf("round %d (no question text)", round)
	}
	if len(quoted) == 1 {
		return fmt.Sprintf("round %d %s", round, quoted[0])
	}
	return fmt.Sprintf("round %d (%s)", round, strings.Join(quoted, ", "))
}

// authRound is one question set and the slot its answer arrives in.
type authRound struct {
	state   AuthState
	answers chan []string
}

// authState is the bridge's published state, replaced as a whole.
type authState struct {
	round *authRound
	// waiting is true while the round above has not been answered. It is what makes
	// a second answer to the same challenge a refusal instead of a queue.
	waiting bool
	done    bool
	err     error
}

// AuthBridge carries a keyboard-interactive challenge out of the handshake and
// the answers back in.
//
// WHY IT IS NOT A LOCK. The dial goroutine blocks inside ssh.NewClientConn until
// somebody answers, and that somebody is a person — so the wait is unbounded in
// principle and must be cancellable, time-bounded and observable from outside.
// A mutex would have made every reader of "is a challenge pending?" wait behind
// the answer, which is the shape AGENTS.md forbids: the coordination primitive
// has to be one whose correctness is visible at the line. Here the state is a
// single atomic pointer replaced as a whole, every waiter parks on a channel that
// is closed and replaced on each transition (so a wake-up is a broadcast, not a
// token somebody can steal), and the two blocking sides — the callback and the
// answerer — are separated by one buffered channel.
//
// The lock that does exist is held for two memory writes and never across a wait.
type AuthBridge struct {
	timeout time.Duration
	rounds  atomic.Int64
	prompt  atomic.Pointer[string]

	state atomic.Pointer[authState]
	// change is the current wake-up channel, replaced on every transition. Waiters
	// read it, then read the state; a publisher stores the state FIRST and then swaps
	// and closes the channel, so a waiter can never see a transition it did not get
	// woken for.
	change atomic.Pointer[chan struct{}]

	stop     chan struct{}
	stopOnce sync.Once
}

// NewAuthBridge returns a bridge that gives each round timeout to be answered.
// A non-positive timeout takes DefaultAuthTimeoutSeconds.
func NewAuthBridge(timeout time.Duration) *AuthBridge {
	if timeout <= 0 {
		timeout = time.Duration(DefaultAuthTimeoutSeconds) * time.Second
	}
	b := &AuthBridge{stop: make(chan struct{})}
	b.timeout = timeout
	b.state.Store(&authState{})
	ch := make(chan struct{})
	b.change.Store(&ch)
	return b
}

// Timeout is how long one round waits for an answer.
func (b *AuthBridge) Timeout() time.Duration { return b.timeout }

// Callback is what goes into DialAuth.KeyboardInteractive: x/crypto calls it
// once per round, from the dial goroutine, and it returns only when the round is
// answered, the round times out, or the session is closed.
func (b *AuthBridge) Callback(name, instruction string, questions []string, echos []bool) ([]string, error) {
	r := &authRound{
		state: AuthState{
			ID:          newResourceID(),
			Round:       int(b.rounds.Add(1)),
			Name:        name,
			Instruction: instruction,
			Questions:   append([]string(nil), questions...),
			Echos:       append([]bool(nil), echos...),
		},
		answers: make(chan []string, 1),
	}
	prompt := r.state.Prompt()
	b.prompt.Store(&prompt)
	b.publish(&authState{round: r, waiting: true})

	timer := time.NewTimer(b.timeout)
	defer timer.Stop()
	select {
	case ans := <-r.answers:
		return ans, nil
	case <-timer.C:
		return nil, fmt.Errorf("%s was not answered within %s: the host is still waiting, and the connection was abandoned",
			r.state.Prompt(), b.timeout)
	case <-b.stop:
		return nil, errAuthCancelled
	}
}

// Await blocks until there is something to act on — a challenge waiting for an
// answer, or the end of the handshake — and returns it.
//
// It returns on the first observation, so a caller that is slow costs nothing:
// this is a state, not a duration.
func (b *AuthBridge) Await(ctx context.Context) (AuthState, error) {
	for {
		ch := b.watch()
		st := b.state.Load()
		switch {
		case st.done:
			return b.finished(st), nil
		case st.round != nil && st.waiting:
			return st.round.state, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return AuthState{}, ctx.Err()
		}
	}
}

// State reports what the bridge holds right now, without waiting: the last
// question the host asked, or the outcome once the handshake is over. An empty
// state means the host has not asked yet.
//
// Await is the blocking version, and this is what makes a parked session
// describable: the question used to live only in the reply that first reported it,
// so a caller that lost that reply had no way to read it back.
func (b *AuthBridge) State() AuthState {
	st := b.state.Load()
	if st.done {
		return b.finished(st)
	}
	if st.round != nil {
		return st.round.state
	}
	return AuthState{}
}

// Answer delivers the answers for the pending round. The count must match the
// round's questions, because the library refuses a mismatch with a message about
// the library rather than about the host.
//
// It returns as soon as the answer is handed over: what the server does with it
// shows up as the next Await (another round, or the end of the handshake).
func (b *AuthBridge) Answer(answers []string) error {
	st := b.state.Load()
	switch {
	case st.done:
		return fmt.Errorf("this host's handshake is over (%s); nothing is waiting for an answer", b.finished(st).Error)
	case st.round == nil || !st.waiting:
		return errors.New("no challenge is waiting for an answer right now")
	}
	if len(answers) != len(st.round.state.Questions) {
		return fmt.Errorf("%s asks %d question(s); %d answer(s) were given",
			st.round.state.Prompt(), len(st.round.state.Questions), len(answers))
	}
	// CLAIM BEFORE DELIVERING. The compare-and-swap is what makes two concurrent
	// answers to one round a refusal for the loser instead of two sends into a
	// one-slot channel, the second of which would park forever.
	if !b.state.CompareAndSwap(st, &authState{round: st.round}) {
		return errors.New("another answer for this challenge is already being checked")
	}
	b.poke()
	st.round.answers <- answers
	return nil
}

// Cancel ends the handshake early: the callback returns errAuthCancelled, which
// makes the dial fail and the session settle. Used when the session is closed
// while a question is still open — otherwise the connection would sit there
// until the round timed out.
func (b *AuthBridge) Cancel(err error) {
	if err == nil {
		err = errAuthCancelled
	}
	b.stopOnce.Do(func() { close(b.stop) })
	b.publish(&authState{done: true, err: err})
}

// Finish records how the handshake ended. The dial goroutine calls it exactly
// once, after start() returned — so a successful Finish means the session is
// running and a failed one carries the reason the transport never came up.
func (b *AuthBridge) Finish(err error) { b.publish(&authState{done: true, err: err}) }

// Describe names the last question the host asked, for a dial-failure summary:
// "password rejected" and "nobody answered the code" are different problems and
// the transport error alone cannot tell them apart.
func (b *AuthBridge) Describe() string {
	if p := b.prompt.Load(); p != nil {
		return *p
	}
	return ""
}

// finished renders the terminal state. A done state with no error is a handshake
// that succeeded; Done is set either way, because either way there is nothing
// left to answer.
func (b *AuthBridge) finished(st *authState) AuthState {
	out := AuthState{Done: true}
	if st.round != nil {
		out = st.round.state
		out.Done = true
	}
	if st.err != nil {
		out.Error = st.err.Error()
	}
	return out
}

// publish replaces the state and wakes every waiter.
//
// THE ORDER IS THE CORRECTNESS ARGUMENT, and it is why there is no lock here: the
// state is stored first, then the wake-up channel is swapped out and the old one
// closed. A waiter that read the OLD channel is woken by its close; a waiter that
// reads the NEW one is guaranteed to find the state already published. Closing
// rather than sending is what makes the wake-up a broadcast — N waiters all see
// the transition instead of one of them consuming it.
func (b *AuthBridge) publish(st *authState) {
	b.state.Store(st)
	b.wake()
}

// poke is publish's wake-up half, for a state that was already stored by a
// compare-and-swap.
func (b *AuthBridge) poke() { b.wake() }

func (b *AuthBridge) wake() {
	next := make(chan struct{})
	prev := b.change.Swap(&next)
	if prev != nil {
		close(*prev)
	}
}

// watch returns the channel that closes on the next transition. Reading it
// BEFORE reading the state is what makes a transition impossible to miss.
func (b *AuthBridge) watch() chan struct{} {
	ch := b.change.Load()
	if ch == nil {
		// Only before NewAuthBridge finished initialising, which no caller can reach.
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return *ch
}

// The compiler checks the one thing that must never drift: the callback is the
// signature x/crypto calls.
var _ sshclient.KeyboardInteractive = (*AuthBridge)(nil).Callback
