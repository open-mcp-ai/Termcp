package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ONE SHELL LINE, NO DSL (issue #319).
//
// The point of this surface is what it does NOT do: the line is handed to a shell
// verbatim. `;`, `|`, `&&`, quotes, `$(…)` and `%{http_code}` are the shell's business,
// and the DSL's six ambiguity classes (placeholder conflicts, flag capture, polymorphic
// arguments, reserved words, implicit semantics, switch ambiguity) cannot occur because
// nothing is parsed.
//
// The assertion is therefore on SHELL SEMANTICS ARRIVING INTACT, not on a reply shape:
// a pipeline, a quote with a space, and a `%{…}` that the DSL would have had opinions
// about.
func TestRunHandsTheLineToTheShellVerbatim(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)

	got := termText(t, s, map[string]any{
		"run":     `printf '%s\n' "a b" | tr ' ' '_'; echo "%{http_code}"`,
		"session": sid,
		"timeout": 10,
	})
	if !strings.Contains(got, "a_b") {
		t.Fatalf("the pipeline did not reach the shell:\n%s", got)
	}
	if !strings.Contains(got, "%{http_code}") {
		t.Fatalf("a literal the DSL has opinions about was mangled:\n%s", got)
	}
}

// A ONE-SHOT RUN REPORTS THE PROCESS'S EXIT CODE, which is the whole reason it is a
// separate spelling from `shell`: it owns a process that exits.
func TestRunSessionReportsAnExitCode(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)

	ok := termText(t, s, map[string]any{"run": "echo ONE-SHOT", "session": sid, "timeout": 10})
	if !strings.Contains(ok, "ONE-SHOT") {
		t.Fatalf("the one-shot run produced no output:\n%s", ok)
	}
	if !strings.Contains(ok, "Exit-Code: 0") {
		t.Errorf("a one-shot run does not report its exit code:\n%s", ok)
	}

	failed := termText(t, s, map[string]any{"run": "exit 7", "session": sid, "timeout": 10})
	if !strings.Contains(failed, "Exit-Code: 7") {
		t.Errorf("a non-zero exit was not reported:\n%s", failed)
	}
}

// `shell` TYPES INTO AN EXISTING SHELL, so state persists and there is no exit code —
// the difference the two spellings exist to make.
func TestRunShellKeepsStateAndClaimsNoExitCode(t *testing.T) {
	s := newTestServer(t)
	// A WIDE CONSOLE, because the answer being asserted is a PATH: at the default 80
	// columns PowerShell's table formatter cuts the value to the width of the console
	// (…\run-shortcu…), so a t.TempDir() path — 84 chars on the Windows runner — was
	// truncated out of the reply and this asserted on the PROMPT line instead, which
	// arrives whenever the prompt happens to land inside the same window. Widening the
	// pty is the honest fix: the shell prints its answer, and the answer fits.
	text := termText(t, s, map[string]any{"cmd": "connect internal --cols 200"})
	if !strings.HasPrefix(text, "TERM/1 200 OK") {
		t.Fatalf("connect internal --cols 200 failed:\n%s", text)
	}
	h := handleFrom(t, text)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	awaitPtyReady(t, s, h)

	// A DIRECTORY THE TEST OWNS, WITH ITS BASENAME FOR THE ASSERTION. `/tmp` is not
	// the same place on every platform (PowerShell resolves it to `D:\tmp` or
	// `C:\tmp`), so the old spelling compared a POSIX path against a Windows answer and
	// failed on a machine where the feature worked. A basename is spelling-stable where the
	// path is not: a short 8.3 form and its long form share it, which is what makes this
	// hold on the Windows runner too.
	dir := filepath.Join(t.TempDir(), "run-shortcut-state")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// SLASHES, NOT THE PLATFORM SEPARATOR: the line is handed to a shell verbatim, and a
	// backslash inside double quotes is an escape to bash. PowerShell accepts `/`.
	quoted := `"` + filepath.ToSlash(dir) + `"`

	termText(t, s, map[string]any{"run": "cd " + quoted, "shell": h, "timeout": 10})
	// POLL, BECAUSE A PTY GIVES NO COMPLETION SIGNAL. `run` on a shell waits until the
	// stream goes quiet, and on a loaded runner the shell is still between the echo of the
	// line and its answer when that happens: CI's first reply was `204 No Content`,
	// `Sampled: true`, `Content-Range: bytes */768` — bytes arrived, none of them the
	// answer. The state asserted is "a reply names the directory", so the loop waits for
	// that state and the deadline only bounds how long a failure takes to report.
	deadline := time.Now().Add(30 * time.Second)
	var got string
	for {
		got = termText(t, s, map[string]any{"run": "pwd", "shell": h, "timeout": 10})
		if strings.Contains(got, "run-shortcut-state") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the second line did not run in the shell the first one changed:\n%s", got)
		}
	}
	// A TERMINAL NEVER REPORTS THAT A COMMAND INSIDE IT FINISHED, so claiming an exit code
	// here would be a measurement the server cannot make.
	if strings.Contains(got, "Exit-Code:") {
		t.Errorf("an interactive shell claimed an exit code:\n%s", got)
	}
}

// THE PAIR IS EXACTLY ONE TARGET, and a call that names both or neither is refused with
// the difference spelled out — that refusal is the whole documentation for the choice.
func TestRunRefusesAnAmbiguousTarget(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)

	both := termText(t, s, map[string]any{
		"run": "echo hi", "session": sid, "shell": sid + ":1", "timeout": 5,
	})
	if !strings.Contains(both, "TERM/1 400") || !strings.Contains(both, "alternatives") {
		t.Errorf("session+shell together was not refused:\n%s", both)
	}

	neither := termText(t, s, map[string]any{"run": "echo hi", "timeout": 5})
	if !strings.Contains(neither, "TERM/1 400") || !strings.Contains(neither, "one-shot pipe") {
		t.Errorf("a run with no target was not refused with the difference:\n%s", neither)
	}
}

// TWO COMMAND LINES ARE TWO REQUESTS: `cmd` is the DSL and `run` is a shell line, so a
// call carrying both is refused rather than having one silently win.
func TestRunAndCmdCannotBeMixed(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)

	got := termText(t, s, map[string]any{
		"cmd": "ls", "run": "echo hi", "session": sid, "timeout": 5,
	})
	if !strings.Contains(got, "TERM/1 400") || !strings.Contains(got, "two different command lines") {
		t.Errorf("cmd+run was not refused:\n%s", got)
	}
}

// A CALL WITHOUT `run` IS UNTOUCHED. Every existing caller must keep working, which is
// the property that lets this be an addition rather than a migration.
func TestACallWithoutRunStillUsesTheDSL(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)

	got := termText(t, s, map[string]any{"cmd": "get " + sid, "timeout": 10})
	if !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("a DSL call stopped working:\n%s", got)
	}
}

// A TARGET WITHOUT A LINE IS REFUSED, not silently ignored: `session`/`shell` mean
// something only beside `run`, and ignoring them would answer a request the caller did
// not make (the DSL path would run, or the guide would come back).
func TestATargetWithoutALineIsRefused(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)

	got := termText(t, s, map[string]any{"session": sid, "timeout": 5})
	if !strings.Contains(got, "TERM/1 400") || !strings.Contains(got, "only means something with `run`") {
		t.Errorf("an orphan session argument was silently ignored:\n%s", got)
	}
}

// A PREVIEW MUST NOT RUN THE LINE. This is the one failure of this surface that cannot be
// walked back: the whole point of `dry_run` is to look before doing, so a shortcut that
// ignored the flag would turn "let me check that command first" into the command.
//
// The assertion is on the world, not on the reply: the marker file must not exist. A reply
// that says "dry run" while the line ran would pass any check that reads only headers.
func TestADryRunShortcutDoesNotRunTheLine(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)
	dir := t.TempDir()
	marker := filepath.Join(dir, "must-not-exist")

	// SLASHES, NOT THE PLATFORM SEPARATOR, and this is the change that keeps a stray file
	// out of the repository.
	//
	// The line below is handed to a shell. A Windows path in it carries backslashes, and a
	// shell eats them: `C:\Users\x` reaches the redirect as `C:Usersx`. On the Windows
	// runner that wrote the file into the PACKAGE directory (under a name whose colon had
	// become U+F03A), while the `os.Stat` at the end still asked about the real `C:\...`
	// path and found nothing -- so a test whose subject is "the line must not run" passed
	// while the line ran.
	//
	// The file it left behind was tracked by a `git add -A` and shipped in v0.2.10-rc.3,
	// where Go refused to build ANY archive from that tag: `malformed file path ... invalid
	// char '\uf03a'`. A stray file from a test is not cosmetic when the release is what
	// reads the tree, and `TestNoRepositoryPathIsUnportable` (internal/guard) is the gate
	// that fails on one before a tag is cut.
	//
	// `os.Stat` keeps the REAL path, because that is the thing being asserted about: a
	// slash spelling only works if the shell maps it back to the same file.
	slashMarker := filepath.ToSlash(marker)

	for _, spelling := range []map[string]any{
		{"run": "echo RAN > " + slashMarker, "session": sid},
		{"run": "echo RAN > " + slashMarker, "shell": sid + ":1"},
	} {
		spelling["dry_run"] = true
		got := termText(t, s, spelling)
		if !strings.Contains(got, "Dry-Run: true") {
			t.Errorf("a preview did not say it was one:\n%s", got)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("a dry run executed the line and wrote %s", marker)
	}
}

// THE SHAPE IS STILL CHECKED IN A PREVIEW, or the verdict would be worthless: a target
// without a line, both targets at once, and an empty line are all refused with the same
// 400 a real call gets.
func TestADryRunShortcutStillRefusesAWrongShape(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)

	for name, args := range map[string]map[string]any{
		"no target":    {"run": "echo hi", "dry_run": true},
		"two targets":  {"run": "echo hi", "session": sid, "shell": sid + ":1", "dry_run": true},
		"empty line":   {"run": "   ", "session": sid, "dry_run": true},
		"line and cmd": {"run": "echo hi", "cmd": "ls", "session": sid, "dry_run": true},
	} {
		got := termText(t, s, args)
		if !statusLineIs(got, "400") {
			t.Errorf("%s: a preview accepted a shape a real call refuses:\n%s", name, got)
		}
	}
}
