package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/pkg/api"
)

// Dogfood round 27: nine contradictions the pages and the calls made against each
// other. Each test asks the call, not the source.

// 1. `run use:<host>`'s timeout was described as a DEADLINE that stops the command and
// reports "Status: stopped" — a status SessionStatus cannot even hold (running |
// awaiting_auth | exited | error) — while the reply actually says Still-Running: true
// and the process keeps running, readable through the Channel it names.
func TestRunShortcutTimeoutIsAWindowNotAKill(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help run --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "Status: stopped") || strings.Contains(page, "DEADLINE here") {
		t.Errorf("help run --all still says the command is stopped at the window:\n%s", page)
	}
	if !strings.Contains(page, "WINDOW here, not a kill") || !strings.Contains(page, "Still-Running: true") {
		t.Errorf("help run --all does not describe what the window really does:\n%s", page)
	}
	// The protocol page must not name a status the type cannot hold.
	proto := termText(t, s, map[string]any{"cmd": "help reply --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(proto, "exited, stopped") || strings.Contains(proto, "exited or stopped") {
		t.Errorf("help protocol still names a stopped status:\n%s", proto)
	}
	// Still-Running is not tied to bytes arriving: a 204 with no bytes carries it too.
	if !strings.Contains(proto, "or none had arrived yet") {
		t.Errorf("help protocol still defines Still-Running as bytes arriving alone:\n%s", proto)
	}
}

// 2. The practice page's one-call form promised the exit code unconditionally, while a
// command outliving the window answers Still-Running and a Channel instead.
func TestPracticeDoesNotPromiseAnExitCodeForTheOneCallForm(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help best-practices", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "Still-Running: true plus a Channel") {
		t.Errorf("best-practices does not say what the one-call form answers when the window ends first:\n%s", page)
	}
	if len(page) > 4800 {
		t.Errorf("the best-practices page is %d bytes; it is meant to be read once", len(page))
	}
}

// 3. `ls internal` listed channels from dozens of sessions while `ls internal cdp` and
// `get internal mcp:1 tools` refused the same word with the ids of the sessions named
// internal. One word, one answer: an ambiguous target is refused with the ids.
func TestLsOfAnAmbiguousNameRefusesWithTheIds(t *testing.T) {
	s := newTestServer(t)
	first := createTestSession(t, s, api.ModePipe)
	second := createTestSession(t, s, api.ModePipe)
	got := termText(t, s, map[string]any{"cmd": "ls internal", "timeout": 10})
	if !statusLineIs(got, "400") {
		t.Fatalf("ls of a name two sessions share was not refused:\n%s", got)
	}
	if !strings.Contains(got, first) || !strings.Contains(got, second) {
		t.Errorf("the refusal does not name both sessions:\n%s", got)
	}
	// One session under the profile is still listed, and an id still works.
	s2 := newTestServer(t)
	only := createTestSession(t, s2, api.ModePipe)
	if got := termText(t, s2, map[string]any{"cmd": "ls internal", "timeout": 10}); statusLineIs(got, "400") {
		t.Errorf("ls of the only session on a profile was refused:\n%s", got)
	}
	if got := termText(t, s2, map[string]any{"cmd": "ls " + only, "timeout": 10}); !strings.Contains(got, only+":1") {
		t.Errorf("ls <id> does not list the session's channels:\n%s", got)
	}
}

// 4. `--all` is `open ext`'s flag; `help open --all` is help's own; `open <session>
// --all` parsed and changed nothing. It is refused by name, and the page says so.
func TestOpenAllBelongsToOpenExtAlone(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)
	got := termText(t, s, map[string]any{"cmd": "open " + sid + " --all --argv echo hi", "timeout": 15})
	if !statusLineIs(got, "400") {
		t.Fatalf("open <session> --all was accepted:\n%s", got)
	}
	if !strings.Contains(got, "open ext") || !strings.Contains(got, "help open --all") {
		t.Errorf("the refusal does not say whose flag --all is:\n%s", got)
	}
	page := termText(t, s, map[string]any{"cmd": "help open --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "is help's OWN flag") {
		t.Errorf("help open --all does not separate the two spellings:\n%s", page)
	}
}

// 5. `get use:internal cdp:1 --limit 5` answered 404 about a missing browser while
// `--op` on the same node answered 400 about the flag — the same verb's flag table,
// two different codes, and the 404 looked like the tab scope was the problem. The three
// cdp flags are refused before the node is looked up, like the file three.
func TestGetRefusesCdpFlagsOnAConnectionNotATab(t *testing.T) {
	s := newTestServer(t)
	createTestSession(t, s, api.ModePipe)
	for _, flag := range []string{"--limit 5", "--full", "--format png"} {
		got := termText(t, s, map[string]any{"cmd": "get use:internal cdp:1 " + flag, "timeout": 10})
		if !statusLineIs(got, "400") {
			t.Errorf("`get use:internal cdp:1 %s` was not a 400 about the flag:\n%s", flag, got)
			continue
		}
		if !strings.Contains(got, "is read by") || !strings.Contains(got, "refused rather than dropped") {
			t.Errorf("`%s`: the refusal does not name the flag's owner:\n%s", flag, got)
		}
	}
	// An address WITH a tab still reaches the peer lookup for those flags.
	if got := termText(t, s, map[string]any{"cmd": "get use:internal cdp:1@abc --limit 5", "timeout": 10}); strings.Contains(got, "is read by") {
		t.Errorf("a tab address lost its cdp flags:\n%s", got)
	}
}

// 6. `--op statvfs` is accepted and the internal target's SFTP answers 500 "operation
// not supported", which the vocabulary page never mentioned — so the 500 read like a
// network fault.
func TestWritePageSaysStatvfsIsUnsupportedByTheInternalTarget(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help write --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "statvfs ASKS THE SFTP SERVER") || !strings.Contains(page, "operation not supported") {
		t.Errorf("help write --all does not say the internal target refuses statvfs:\n%s", page)
	}
}

// 7. `help ext --all` argued with itself: the five SHAPES were said to be the whole
// requirement, and two sentences later expose and channel were accepted — and the quoted
// refusal spelled the last capability `mode=pty` while the list spells it `mode = "pty"`.
func TestHelpExtReconcilesItsCapabilityRule(t *testing.T) {
	s := newExtensionTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "SHAPES are five, the RULE is seven") {
		t.Errorf("help ext --all does not reconcile the shape list with the seven-item rule:\n%s", page)
	}
	if strings.Contains(page, "mode=pty") {
		t.Errorf("the quoted refusal still spells the capability differently from the list:\n%s", page)
	}
	// THE PAGE QUOTES WHAT THE SERVER PRINTS, so an empty document must answer with
	// exactly the sentence the page carries.
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("target = \"internal\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := termText(t, s, map[string]any{"cmd": "create ext empty --template @" + path, "timeout": 10})
	want := "explicitly specify at least one of command, url, paths, forward, expose, channel, or mode = \"pty\""
	if !strings.Contains(got, want) {
		t.Errorf("an empty template is refused with a string the page does not quote:\n%s", got)
	}
	if !strings.Contains(page, want) {
		t.Errorf("the page quotes a refusal the server no longer prints:\n%s", page)
	}
}

// 8. The run page argued with a rule it no longer had, in the middle of stating the
// current one.
func TestRunPageDoesNotArgueWithARetiredRule(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help run --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "This paragraph used to say") {
		t.Errorf("help run --all still carries the paragraph about the retired rule:\n%s", page)
	}
	if !strings.Contains(page, "args and vars go to the server log verbatim") {
		t.Errorf("the recording rule itself is gone:\n%s", page)
	}
}
