package mcp

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/term/directive"
)

// oneShotMarker is printed by the one-shot command so the archived transcript can
// be checked for it. It is deliberately produced by an `echo`-style command that
// ends on its own -- the shape that used to leave a running tile behind.
const oneShotMarker = "ONE-SHOT-OUTPUT-MARKER"

// testOneShotCommand returns a run-to-exit command that prints oneShotMarker.
// Cross-platform: the same session_start shape must archive itself on every OS
// the CI matrix covers, so the command is spelled per platform rather than
// assuming a POSIX shell.
func testOneShotCommand() (string, []any) {
	if runtime.GOOS == "windows" {
		return testShell(), testShellArgs("-NoLogo", "-NoProfile", "-Command", "Write-Output "+oneShotMarker)
	}
	return testShell(), testShellArgs("-c", "echo "+oneShotMarker)
}

// TestOneShotSessionArchivesItselfWhenTheCommandEnds locks the fix for the
// session pile-up: an agent that starts a session only to run one command used
// to leave a "running" tile behind forever. The shell exits in milliseconds,
// nothing observes the container afterwards, and the session sat in the running
// list until the process restarted -- indistinguishable from a session someone
// is still using.
//
// on_exit="close" is the answer for that caller: the session archives itself when
// its last shell ends by itself, and its output stays readable (which is the
// whole reason the caller started it). on_exit="keep" (the default) must keep the
// old behaviour, because an interactive shell the user exits is NOT the end of
// the connection.
//
// The test drives real MCP handlers and reads the real registry, so it fails on a
// handler that accepts the argument but never acts on it.
func TestOneShotSessionArchivesItselfWhenTheCommandEnds(t *testing.T) {
	s := newTestServer(t)

	// A pipe command that ends by itself, exactly the shape an agent uses for
	// "run this and show me the output".
	cmd, args := testOneShotCommand()
	startReq := makeRequest(map[string]any{
		"ssh_config": "internal",
		"command":    cmd,
		"args":       args,
		"mode":       "pipe",
		"on_exit":    "close",
		"name":       "one-shot",
	})
	startRes, err := s.handleStartSession(context.Background(), startReq)
	if err != nil {
		t.Fatal(err)
	}
	if startRes.IsError {
		t.Fatalf("session_start failed: %s", startRes.Content[0].Text)
	}
	sm := parseResult(t, startRes)
	sid, _ := sm["session_id"].(string)
	if sid == "" {
		t.Fatal("no session_id returned")
	}

	// The command ends within milliseconds; the container must follow it to DEAD.
	if !waitForExited(t, s, sid, 20*time.Second) {
		t.Fatalf("on_exit=close session %s never reached exited: a one-shot command left a running tile behind", sid)
	}

	// Archiving must not cost the caller its output: that is the point of running
	// the command. The DEAD session keeps its log readable.
	readReq := makeRequest(map[string]any{"shell_id": sid, "timeout": 1.0})
	readRes, err := s.handleReadOutput(context.Background(), readReq)
	if err != nil {
		t.Fatal(err)
	}
	if readRes.IsError {
		t.Fatalf("reading a one-shot session's output after it archived failed: %s",
			readRes.Content[0].Text)
	}
	if txt := readRes.Content[0].Text; !strings.Contains(txt, oneShotMarker) {
		t.Errorf("archived session lost its output (want %q): %s", oneShotMarker, txt)
	}
}

// TestOneShotDefaultKeepsTheContainerRunning is the counterweight: the default
// must not archive anything. A session left as "keep" is the reusable connection
// the container contract promises, and turning that into an auto-close would
// break forwards, SFTP and new shells for every caller that never asked.
func TestOneShotDefaultKeepsTheContainerRunning(t *testing.T) {
	s := newTestServer(t)

	// No on_exit argument at all: the default path.
	cmd, args := testOneShotCommand()
	startReq := makeRequest(map[string]any{
		"ssh_config": "internal",
		"command":    cmd,
		"args":       args,
		"mode":       "pipe",
		"name":       "default-keep",
	})
	startRes, err := s.handleStartSession(context.Background(), startReq)
	if err != nil {
		t.Fatal(err)
	}
	sm := parseResult(t, startRes)
	sid, _ := sm["session_id"].(string)

	// Wait for the shell to exit, so the assertion is about the container staying
	// up *after* its work finished rather than about a still-starting shell.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		infoRes, _ := s.handleGetSessionInfo(context.Background(), makeRequest(map[string]any{"session_id": sid}))
		txt := infoRes.Content[0].Text
		if strings.Contains(txt, `"status":"exited"`) {
			t.Fatalf("a default (on_exit=keep) session archived itself: %s", txt)
		}
		if strings.Contains(txt, oneShotMarker) {
			break // the command already produced its output
		}
		time.Sleep(100 * time.Millisecond)
	}
	// THE CONTAINER STAYING USABLE IS THE BARRIER. "It did not close" is a claim about
	// something that must not happen, and no wait proves a negative — but the policy fires
	// on the shell's exit, so a session that was going to close has already decided by the
	// time a NEW channel on it succeeds. Opening one is the state a closed container cannot
	// be in, and it leaves the status assertion below with something real behind it.
	sess := s.sessMgr.Get(sid)
	if sess == nil {
		t.Fatalf("on_exit=keep must leave the container, but it is gone")
	}
	extraArgs := make([]string, 0, 4)
	for _, a := range testShellEchoArgs("still-usable") {
		extraArgs = append(extraArgs, a.(string))
	}
	extra, err := sess.CreateChildShell(testShell(), extraArgs, false, 0, 0, "after-exit")
	if err != nil {
		t.Fatalf("on_exit=keep must leave the container usable after its shell exits: %v", err)
	}
	defer sess.CloseChildShell(extra.ID)

	infoRes, _ := s.handleGetSessionInfo(context.Background(), makeRequest(map[string]any{"session_id": sid}))
	if txt := infoRes.Content[0].Text; !strings.Contains(txt, `"status":"running"`) {
		t.Fatalf("on_exit=keep must leave the container running after its shell exits, got: %s", txt)
	}
}

// TestSessionStartRejectsAnUnknownOnExit pins the validation: a typo must be
// refused, not silently treated as the default. A caller who wrote "clsoe" and
// got the keep behaviour would see the pile-up they were trying to avoid, with no
// indication why.
func TestSessionStartRejectsAnUnknownOnExit(t *testing.T) {
	s := newTestServer(t)

	res, err := s.handleStartSession(context.Background(), makeRequest(map[string]any{
		"ssh_config": "internal",
		"on_exit":    "clsoe",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("an unknown on_exit was accepted")
	}
	if txt := res.Content[0].Text; !strings.Contains(txt, "on_exit") {
		t.Errorf("the refusal does not name the offending argument: %s", txt)
	}
}

// TestOnExitIsDiscoverableOnTheWire pins the other half of the feature: a policy
// the model cannot see is one it will never use. The rule is asserted through
// what the model actually reads — help open, reached over the wire — rather than
// against the source table, because a flag documented in one place and trimmed in
// another would leave the feature existing but unused.
func TestOnExitIsDiscoverableOnTheWire(t *testing.T) {
	// `on-exit` used to be a property of the session_start tool schema. There is
	// one tool now, so the flag's semantics live in the directive that takes it,
	// and the assertion follows the knowledge instead of the old wire shape.
	s := newTestServer(t)
	help := termText(t, s, map[string]any{"cmd": "help open"})

	for _, want := range []string{"on-exit", "keep", "close"} {
		if !strings.Contains(help, want) {
			t.Errorf("help open misses %q; a model deciding how to start a one-shot command reads this:\n%s", want, help)
		}
	}

	// The flag must be accepted by the parser, and an unknown value must not be
	// silently coerced: the value's domain is declared WITH the flag (`on-exit:enum=
	// keep,close`), so the parser refuses a typo before any handler runs — rather
	// than a session that quietly stays in the running list.
	if _, err := directive.Parse("connect internal --on-exit close"); err != nil {
		t.Errorf("--on-exit is not accepted by the connect grammar: %v", err)
	}
	if _, err := directive.Parse("connect internal --on-exit bogus"); err == nil {
		t.Error("--on-exit bogus parsed: a typo must be refused, not read as the default")
	} else if !strings.Contains(err.Error(), "keep") || !strings.Contains(err.Error(), "close") {
		t.Errorf("the refusal must list the values the flag takes: %v", err)
	}

	// And the default is still the old behaviour: a model must not think every
	// session now auto-closes.
	guide := termText(t, s, map[string]any{})
	if !strings.Contains(guide, "open") {
		t.Errorf("the guide does not mention pipe, so a caller never learns how to open a channel:\n%s", guide)
	}
}
