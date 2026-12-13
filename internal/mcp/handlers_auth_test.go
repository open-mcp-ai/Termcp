package mcp

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/term/directive"
)

// The keyboard-interactive surface, at the layer that decides what a caller is
// TOLD. The live handshake — a real host that asks, the answer that lands, the
// re-ask a wrong code produces — is measured in internal/session, where a real
// sshd can be started; what is pinned here is the text and the refusals, because
// those are what a caller acts on when the answer does not come from a person
// sitting at this keyboard.

// TestAuthPendingBodySaysWhatTheHostAsked keeps the receipt from degrading into
// "authentication required": a caller that has to RELAY the question to a person
// cannot do it from anything less than the question itself.
func TestAuthPendingBodySaysWhatTheHostAsked(t *testing.T) {
	doc := map[string]any{
		"session_id": "abc123",
		"status":     "awaiting_auth",
		"challenge": map[string]any{
			"id":          "9f3c",
			"round":       float64(1),
			"name":        "Two-factor",
			"instruction": "Enter the code from your authenticator",
			"questions":   []any{"Verification code:"},
			"echos":       []any{false},
		},
	}
	body, pending := authPendingBody(doc)
	if !pending {
		t.Fatal("an awaiting_auth document was not recognised")
	}
	for _, want := range []string{
		"abc123",                        // the id the answer goes to
		"awaiting_auth",                 // what this state is called, spelled as `get` spells it
		"Verification code:",            // the host's own words
		"Two-factor",                    // the challenge's name
		"input hidden",                  // echos=false is the one thing a caller cannot guess
		"auth abc123 --answer $CODE",    // the call that finishes it
		"secrets: {\"CODE\"",            // and where the answer must come from — a NAME, never a position
		"connect <host> --answer $CODE", // how to do it in one call next time
		"no channel exists yet",         // why nothing can be read
		"expires in 120s",               // and how long it waits
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the receipt does not say %q:\n%s", want, body)
		}
	}
	// THE HOST'S OWN WORDS ARE TWO LINES. A smoke test against a real sshd showed
	// "Two-factorEnter the code from your authenticator": the name is a heading, so
	// joining it to the instruction makes one garbled sentence.
	if !strings.Contains(body, "Two-factor\n") {
		t.Errorf("the challenge's name and instruction are not on separate lines:\n%s", body)
	}

	// A challenge with no question text still has to render, or the caller sees
	// nothing where the question should be.
	doc["challenge"] = map[string]any{"round": float64(2)}
	if body, pending := authPendingBody(doc); !pending || !strings.Contains(body, "round 2") {
		t.Errorf("a challenge with no question text rendered as %q (pending=%v)", body, pending)
	}
}

// TestAuthPendingBodyIgnoresARunningSession: the receipt belongs to one state.
// Rendering it for a running session would tell a caller to answer a question
// nobody is asking.
func TestAuthPendingBodyIgnoresARunningSession(t *testing.T) {
	if body, pending := authPendingBody(map[string]any{"session_id": "abc", "status": "running"}); pending || body != "" {
		t.Fatalf("a running session was rendered as a challenge: %q", body)
	}
}

// TestAuthDirectiveRefusesAnAnswerThatIsNotThere keeps the flag's absence from
// being discovered by the server: `auth` without an answer has nothing to send,
// and the refusal has to teach the spelling.
func TestAuthDirectiveRefusesAnAnswerThatIsNotThere(t *testing.T) {
	s := newTestServer(t)
	res := termCall(t, s, map[string]any{"cmd": "auth abc123"})
	if !res.IsError {
		t.Fatal("`auth` without --answer was accepted")
	}
	text := toolResultText(res)
	if !strings.Contains(text, "--answer $1") || !strings.Contains(text, "secrets") {
		t.Errorf("the refusal does not show the call that works:\n%s", text)
	}
}

// TestAuthFlagsAreRefusedWhereTheyCannotWork is the other half of the feature's
// honesty: an argument that cannot do anything is refused BY NAME, because the
// caller's next move differs (edit the profile, or drop the argument) from what a
// silently-ignored one would teach.
func TestAuthFlagsAreRefusedWhereTheyCannotWork(t *testing.T) {
	s := newTestServer(t)

	// WHETHER A HOST ASKS IS NOT A FLAG. There is no per-call opt-in to refuse: the
	// profile declares the method, and `--auth` is not a flag any verb takes.
	res := termCall(t, s, map[string]any{"cmd": "connect internal --auth interactive"})
	if !res.IsError || !strings.Contains(toolResultText(res), "unknown flag for connect") {
		t.Errorf("--auth was not refused as an unknown flag: %s", toolResultText(res))
	}

	// --answer is the reply to a question. The internal profile declares no
	// keyboard_interactive, so there is no question for it to be the reply to, and
	// the refusal says what to change rather than "unexpected flag".
	res = termCall(t, s, map[string]any{"cmd": "connect internal --answer $1"})
	if !res.IsError || !strings.Contains(toolResultText(res), "keyboard_interactive = true") {
		t.Errorf("--answer on a profile that declares no keyboard-interactive was not refused for the right reason: %s", toolResultText(res))
	}

	// `open` adds a channel to a session that has already authenticated: there is no
	// handshake left to answer, and `open` does not declare the flag — the parser's
	// refusal names what it does take.
	sid, _ := startTestSession(t, s)
	res = termCall(t, s, map[string]any{"cmd": "open " + sid + " --answer $1"})
	if !res.IsError || !strings.Contains(toolResultText(res), "unknown flag for open") {
		t.Errorf("--answer on `open` was not refused for the right reason: %s", toolResultText(res))
	}

	// A session that never asked has no bridge, and `auth` says so rather than
	// reporting a missing challenge.
	res = termCall(t, s, map[string]any{"cmd": "auth " + sid + " --answer $1", "args": []any{"123456"}})
	if !res.IsError || !strings.Contains(toolResultText(res), "keyboard-interactive") {
		t.Errorf("answering a session that never asked was not refused for the right reason: %s", toolResultText(res))
	}
}

// TestAuthIsDeclaredWhereACallerLooks: the verb is in the table (so `help` and the
// error hints can name it), it carries the session target the other session verbs
// carry, and its answer is a FLAG — the shape that lets the value arrive from
// `secrets` instead of being typed into a logged command line.
func TestAuthIsDeclaredWhereACallerLooks(t *testing.T) {
	op, ok := directive.Lookup("auth")
	if !ok {
		t.Fatal("`auth` is not a declared verb")
	}
	if !op.Target || op.TargetKind != directive.TargetSession {
		t.Errorf("`auth` does not take a session target: %+v", op)
	}
	hasAnswer := false
	for _, f := range op.FlagNames() {
		if f == "answer" {
			hasAnswer = true
		}
	}
	if !hasAnswer {
		t.Error("`auth` has no --answer flag")
	}
	if strings.Contains(op.Detail, "positional") {
		t.Errorf("the page describes a positional answer, which the parser does not accept:\n%s", op.Detail)
	}
	// The page has to carry the two facts a caller cannot guess: where the value comes
	// from, and what a re-ask means.
	for _, want := range []string{"secrets", "202", "120s"} {
		if !strings.Contains(op.Detail, want) {
			t.Errorf("`help auth` does not mention %q", want)
		}
	}
}
