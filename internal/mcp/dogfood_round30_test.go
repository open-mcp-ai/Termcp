package mcp

import (
	"strings"
	"testing"
	"time"
)

// Dogfood round 30: a grep reply that dropped the exit status the page promises, a
// `get use:<host>` that named a session nobody could have, a `--op` whose advice asked
// for an invalid enum value, `ls --all` not listing what its own fold counted, and
// pages that described the file form, the pool and the transfer hints differently from
// the calls. Each test asks the call or the page, not the source.

// 1. `help run --all` promises "exit status still rides in Exit-Code — those are
// properties of the reply, not of a channel". `run --grep` answered without it, so a
// caller filtering output read the missing header as "unknown".
func TestGrepReplyCarriesTheExitStatusOfAClosedChannel(t *testing.T) {
	s := newTestServer(t)
	h := openPipe(t, s, "sh")
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	// A command whose own output has NO match, so the no-match branch is the one asked.
	got := termText(t, s, map[string]any{
		"cmd":     "run " + h + " --grep NOTTHERE $1",
		"args":    []any{"printf 'aaa\\n'; exit 3"},
		"timeout": 5,
	})
	page := termText(t, s, map[string]any{"cmd": "help run --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "exit status still rides in") {
		t.Fatalf("the promise this test guards is gone from help run --all")
	}
	// THE CHANNEL HAS TO SETTLE BEFORE THE ASSERTION: the run's own window can return
	// while the process is still going on a loaded runner, and "Status: running" is not
	// the case this test is about. A poll loop, not a longer wait.
	deadline := time.Now().Add(20 * time.Second)
	for {
		if v, ok := headerValue(t, got, "Status"); ok && v != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the grep reply never carried a settled Status/Exit-Code:\n%s", got)
		}
		got = termText(t, s, map[string]any{"cmd": "read " + h + " --grep NOTTHERE", "timeout": 5})
	}
	if _, ok := headerValue(t, got, "Exit-Code"); !ok {
		t.Errorf("a grep reply on a closed channel carries no Exit-Code:\n%s", got)
	}
}

// 2. `get use:<host>` before the pool exists answered 409 session_not_running, named the
// host without its prefix, and recommended `connect` — which opens a DIFFERENT session
// and leaves the pool still absent. `ls use:<host>` already answered 404 for the same
// question and named what creates the pool.
func TestGetUseHostBeforeThePoolExistsNamesWhatCreatesIt(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{"cmd": "get use:internal", "timeout": 10})
	if !statusLineIs(got, "404") {
		t.Fatalf("a pool that does not exist yet is not a session in the wrong state:\n%s", got)
	}
	if !strings.Contains(got, "use:internal") {
		t.Errorf("the refusal does not name the object the call named:\n%s", got)
	}
	if !strings.Contains(got, "run use:internal") {
		t.Errorf("the refusal does not name the call that creates the pool:\n%s", got)
	}
	if strings.Contains(got, "connect internal") {
		t.Errorf("the refusal still recommends `connect`, which opens another session:\n%s", got)
	}
	// The same question through the other verb answers the same way.
	ls := termText(t, s, map[string]any{"cmd": "ls use:internal", "timeout": 10})
	if !statusLineIs(ls, "404") {
		t.Errorf("ls use:<host> and get use:<host> disagree about an absent pool:\n%s", ls)
	}
}

// 3. `get <s> file <path> --op stat extra` was told to quote `--op "stat extra"` — an
// enum value no statement can hold, so the advice could not be followed.
func TestAStrayWordAfterOpIsNotToldToQuote(t *testing.T) {
	s := newTestServer(t)
	h := openPipe(t, s, "sh")
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	sid := strings.SplitN(h, ":", 2)[0]

	for _, cmd := range []string{
		"get " + sid + " file /tmp/x --op stat extra",
		"write " + sid + " file /tmp/x --op stat extra",
	} {
		got := termText(t, s, map[string]any{"cmd": cmd, "timeout": 10})
		if !statusLineIs(got, "400") {
			t.Fatalf("%s was accepted:\n%s", cmd, got)
		}
		if strings.Contains(got, "Quote a value that contains a space") {
			t.Errorf("%s advises quoting a value --op cannot hold:\n%s", cmd, got)
		}
		if !strings.Contains(got, "names ONE path") {
			t.Errorf("%s does not diagnose the stray word as a second path:\n%s", cmd, got)
		}
	}
}

// 4. The fold promised "`ls --all` lists them" for the finished sessions it counted, and
// the listing then printed nothing for them: a session with no live channels was skipped
// outright. The fold now names what `--all` prints.
func TestTheLsFoldNamesTheShapeAllPrints(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ls --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "The shape was already right; only the") {
		t.Errorf("help ls --all still narrates a past rendering defect")
	}
	h := openPipe(t, s, "sh")
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	if !strings.Contains(termText(t, s, map[string]any{"cmd": "ls --all"}), h) {
		t.Errorf("ls --all lost the channel it must still list")
	}
}

// 5. The pages that describe the pooled session, the file form and the transfer hints
// have to say what the calls do.
func TestPagesAgreeWithTheCallsAfterRound30(t *testing.T) {
	s := newTestServer(t)

	// The note is quoted one way, in every place it is quoted.
	ls := termText(t, s, map[string]any{"cmd": "help ls --all", "bytes_limit": 32768, "lines_limit": 100000})
	runPage := termText(t, s, map[string]any{"cmd": "help run --all", "bytes_limit": 32768, "lines_limit": 100000})
	usePage := termText(t, s, map[string]any{"cmd": "help use --all", "bytes_limit": 32768, "lines_limit": 100000})
	const note = "(no live channel; `open` still works)"
	for name, page := range map[string]string{"help ls --all": ls, "help run --all": runPage, "help use --all": usePage} {
		if !strings.Contains(page, note) {
			t.Errorf("%s quotes the pooled session's note in another spelling:\n%s", name, firstLines(page, 200))
		}
	}

	// `ls <host>` is not the alternative to `ls use:<host>`: it can be the ambiguous-name
	// refusal. `statusLineIs` reads a REPLY; these are pages, so the guard for status
	// codes does not apply — the word is matched where the page prints it.
	for name, page := range map[string]string{"help run --all": runPage, "help use --all": usePage} {
		if !strings.Contains(page, "is not one of them") {
			t.Errorf("%s still presents `ls <host>` as a clean alternative to `ls use:<host>`:\n%s", name, firstLines(page, 200))
		}
	}

	// The read usage line names the flags the file form honours.
	read := termText(t, s, map[string]any{"cmd": "help read", "bytes_limit": 32768, "lines_limit": 100000})
	for _, flag := range []string{"--lines", "--raw", "--encoding"} {
		if !strings.Contains(read, flag) {
			t.Errorf("help read: the read … file usage line does not name %s", flag)
		}
	}

	// The adapted-path notice is a body field / a line, not a Hint header.
	file := termText(t, s, map[string]any{"cmd": "help file --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(file, "in a `Hint` header") {
		t.Errorf("help file still promises a Hint header for an adapted path")
	}
	if !strings.Contains(file, "path_adapted") {
		t.Errorf("help file does not name the path_adapted field")
	}

	// "internal is always there" contradicted "if enabled" seven lines above it on the
	// same page.
	guide := termText(t, s, map[string]any{"cmd": "", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(guide, "`internal` is always there") {
		t.Errorf("the first-run page still says internal is always there")
	}
	if !strings.Contains(guide, "--no-internal") {
		t.Errorf("the first-run page does not say when internal is refused")
	}

	// help ext must not send an agent to the switch for a package default it cannot
	// name, nor claim `apply` undoes a disable.
	ext := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(ext, "disabled means this installation\nturned it off") {
		t.Errorf("help ext still attributes every disabled row to a person's act")
	}
	if !strings.Contains(ext, "enable it before retrying") {
		t.Errorf("help ext does not say what a disabled retry answers")
	}
	// The page a disabled row's status vocabulary comes from is help ui: the agent does
	// see a status column.
	ui := termText(t, s, map[string]any{"cmd": "help ui --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(ui, "idle / parked / probing") {
		t.Errorf("help ui still gives a status vocabulary that matches no call")
	}
	if !strings.Contains(ui, "ls ext") {
		t.Errorf("help ui does not say an agent reads an extension's status with ls ext")
	}

	// A pool session exists, so `help read` must not say the file form creates none.
	if strings.Contains(read, "it creates no session") {
		t.Errorf("help read still says the pooled file form creates no session")
	}
}
