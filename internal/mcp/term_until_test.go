package mcp

import (
	"context"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/term/directive"
)

// `--until` IS THE CALLER NAMING THE EVIDENCE THAT ENDS THE WAIT.
//
// The server cannot see whether a command finished on a pty, and it used to say
// `Completion: quiet` when the stream merely stopped talking. A caller that knows what
// "finished" looks like on its own host can say so instead, and then the reply reports
// an observation rather than an inference.

// THE PRESETS ARE UNIT-TESTED BECAUSE THE MARKER IS NOT TYPABLE BY HAND.
//
// Nobody writes `ESC ] 133 ; D ; <status> ST` from memory, and the two terminators
// (`ESC \` and BEL) differ between shells. `--until exit` exists so the caller does not
// have to, and these are the two things it must get right: the marker, and the status
// it carries.
func TestUntilExitPresetReadsTheShellsOwnReport(t *testing.T) {
	s := newTestServer(t)
	spec, bad := s.untilFrom(stmtWithFlag("exit"))
	if bad != nil {
		t.Fatalf("the exit preset did not compile: %s", bad.msg)
	}
	if !spec.verdict {
		t.Fatalf("the exit preset must carry a verdict: its capture group is the exit status")
	}
	for _, marker := range []string{
		"\x1b]133;D;0\x1b\\", // ST-terminated, what kitty and WezTerm send
		"\x1b]133;D;7\x07",   // BEL-terminated, what older scripts send
	} {
		loc := spec.re.FindStringSubmatch(marker)
		if loc == nil {
			t.Fatalf("the exit preset did not match %q", marker)
		}
		if loc[1] == "" {
			t.Fatalf("the exit preset matched %q but captured no status", marker)
		}
	}
	if got := spec.re.FindStringSubmatch("\x1b]133;D;7\x07"); got[1] != "7" {
		t.Fatalf("the exit preset captured %q, want 7", got[1])
	}
}

func TestUntilPromptPresetMatchesAShellPrompt(t *testing.T) {
	s := newTestServer(t)
	spec, bad := s.untilFrom(stmtWithFlag("prompt"))
	if bad != nil {
		t.Fatalf("the prompt preset did not compile: %s", bad.msg)
	}
	for _, line := range []string{"user@host:~$ ", "PS C:\\Users\\Administrator> ", "root@box:/# "} {
		if !spec.re.MatchString(line) {
			t.Fatalf("the prompt preset did not match %q", line)
		}
	}
	if spec.re.MatchString("the build finished successfully") {
		t.Fatalf("the prompt preset matched a line that is not a prompt")
	}
}

// A MATCH IS REPORTED AS A MATCH, and the pattern that produced it is named: a caller
// paging through several runs needs to know which evidence the reply is resting on.
func TestUntilReportsAMatch(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	got := termText(t, s, map[string]any{
		"cmd":     "run " + h + " --until SECOND-LINE $1",
		"args":    []any{"echo FIRST-LINE; echo SECOND-LINE"},
		"timeout": 20,
	})
	if v, ok := headerValue(t, got, "Completion"); !ok || v != "matched" {
		t.Fatalf("a matched --until did not say so (Completion=%q, present=%v):\n%s", v, ok, firstLine(got))
	}
	if v, ok := headerValue(t, got, "Until"); !ok || v != "SECOND-LINE" {
		t.Fatalf("the reply did not name the evidence it matched (Until=%q, present=%v)", v, ok)
	}
}

// THE ECHO OF THE CALLER'S OWN COMMAND IS NOT THE EVIDENCE.
//
// `run ch "echo hi # MARKER"` echoes the text `MARKER` into the same stream it is about
// to run in. A matcher that read the whole window would answer "matched" before the
// command produced anything — which is the classic expect bug, and it makes a `--until`
// that looks right on a quiet command silently wrong on a busy one.
func TestUntilIgnoresTheEchoedCommandLine(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	// A PROMPT THAT IS STILL PAINTING JOINS THE TYPED LINE. Without this the window's first
	// line is `PS …> echo hi # MARKER` — the startup banner and our input on one line — and
	// the echo region becomes harder to describe than the property under test.
	awaitPtyReady(t, s, h)

	got := termText(t, s, map[string]any{
		"cmd":     "run " + h + " --until MARKER-ONLY-IN-THE-ECHO $1",
		"args":    []any{"echo hi # MARKER-ONLY-IN-THE-ECHO"},
		"timeout": 1,
	})
	if v, ok := headerValue(t, got, "Completion"); ok {
		// THE WHOLE REPLY, because this assertion is about BYTES: "the echo matched"
		// names no byte, and the runner that echoes differently is exactly the machine
		// whose window text is the evidence. A one-line message sent the Windows
		// failure back unreadable.
		t.Fatalf("the echo of the caller's own command matched (Completion=%q); the echo is not evidence:\n%s", v, got)
	}
	// AND THE MISS SAYS SOMETHING USEFUL. A refusal to claim completion must not leave
	// the caller guessing what to do next.
	if v, ok := headerValue(t, got, "Hint"); !ok || !strings.Contains(v, "--until") {
		t.Fatalf("a missed --until gave no usable hint (Hint=%q, present=%v)", v, ok)
	}
}

func stmtWithFlag(value string) directive.Statement {
	v := value
	return directive.Statement{Flags: map[string]*string{"until": &v}}
}

// A READ CAN WAIT FOR THE SAME EVIDENCE, which is the verb that has no other way to
// wait at all: `read` returns what is there now, and a caller watching a long command
// had to poll it. With `--until` it is a wait primitive — the same predicate, applied
// to the bytes that arrive next.
func TestReadUntilWaitsForTheEvidence(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	// Start a command that prints late, then wait for its output in a separate call.
	termText(t, s, map[string]any{
		"cmd":     "run " + h + " $1",
		"args":    []any{"sleep 2; echo ARRIVED-LATER"},
		"timeout": 0,
	})
	got := termText(t, s, map[string]any{
		"cmd":     "read " + h + " --until ARRIVED-LATER",
		"timeout": 20,
	})
	if v, ok := headerValue(t, got, "Completion"); !ok || v != "matched" {
		t.Fatalf("a read whose --until matched did not say so (Completion=%q, present=%v):\n%s", v, ok, firstLine(got))
	}
	if !strings.Contains(got, "ARRIVED-LATER") {
		t.Fatalf("the read matched the evidence but did not return it:\n%s", firstLine(got))
	}
}

// AND IT IS OPTIONAL: without `--until` a read still returns at once and claims nothing.
func TestReadWithoutUntilDoesNotWait(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	awaitPtyReady(t, s, h)

	// A command that sleeps before printing, in the syntax of whichever shell was given.
	//
	// THE MARKER IS BUILT BY THE SHELL, NOT SPELLED IN THE LINE: the pty echoes what was
	// typed, so a line containing the literal marker puts it in the read's window and the
	// assertion starts testing the echo instead of the wait. Quoting splits it only in the
	// echoed text — the shell still prints one word.
	cmd := `sleep 5; echo NEVER-"WAITED"-FOR`
	if runtime.GOOS == "windows" {
		cmd = `Start-Sleep -Seconds 5; echo ("NEVER-" + "WAITED-FOR")`
	}
	termText(t, s, map[string]any{
		"cmd":     "run " + h + " $1",
		"args":    []any{cmd},
		"timeout": 0,
	})
	got := termText(t, s, map[string]any{"cmd": "read " + h, "timeout": 0})
	if v, ok := headerValue(t, got, "Completion"); ok {
		t.Fatalf("a plain read claimed Completion=%q; only evidence may produce it", v)
	}
	if strings.Contains(got, "NEVER-WAITED-FOR") {
		t.Fatalf("a read without --until waited for later output:\n%s", got)
	}
}

// A WAIT THAT HAS SEEN NOTHING NEW DOES NOT LOOK AGAIN.
//
// The stream is append-only and the matcher is a pure function of the bytes it can see,
// so an unchanged size cannot produce a different answer. It used to ask anyway: every
// twenty milliseconds re-read the identical window and re-ran the identical regex, which is exactly
// when a wait lasts longest — a command still running, a prompt that never comes.
// A live report showed a 660-second `--until prompt` spending 33,000 identical
// shell_output calls, and, because every inner call logs, 66,000 log lines: it read as an
// infinite loop and was really one wait disbelieving its own answer.
//
// COUNTING THE INNER CALLS IS THE ASSERTION, because that is what the report was about:
// the cost of the wait is the number of reads it makes, and the log line is one per read.
func TestAStalledWaitDoesNotReadAgain(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	awaitPtyReady(t, s, h)

	cap := withCapturedLogger(t)
	// A predicate that cannot match, so the ONLY thing that can end a look is the guard.
	w := &untilWatch{spec: &untilSpec{raw: "never", re: regexp.MustCompile("NEVER-APPEARS-ANYWHERE")}}
	ctx := context.Background()
	// FROM ZERO, so the first look has bytes to read whatever the shell has printed.
	start := int64(0)

	look := func() (size int64, reads int) {
		t.Helper()
		before, ok := s.outputSizeFor(h)
		if !ok {
			t.Fatalf("the channel went away: %s", h)
		}
		readsBefore := countShellOutputReads(cap, h)
		matched, ok := s.matchUntil(ctx, h, start, w)
		if !ok {
			t.Fatalf("the look at %s could not read the channel at all", h)
		}
		if matched {
			t.Fatalf("a predicate that cannot match reported a match")
		}
		if after, ok := s.outputSizeFor(h); !ok || after != before {
			// The shell spoke during the look, so this attempt is not the observation this
			// test is about. Report it as "moved" and let the caller try again.
			return -1, 0
		}
		return before, countShellOutputReads(cap, h) - readsBefore
	}

	// THE FIRST LOOK IS THE ONE THAT ESTABLISHES THE SIZE, so it is allowed to read: it has
	// bytes it has never seen. Everything after it is the property.
	size, firstReads := look()
	deadline := time.Now().Add(20 * time.Second)
	for size < 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the shell kept talking during every look, so no still stream was ever observed")
		}
		size, firstReads = look()
	}
	if firstReads == 0 {
		t.Fatalf("the first look read nothing, so there was no window for the guard to skip")
	}

	for {
		size2, reads := look()
		if size2 < 0 {
			if time.Now().After(deadline) {
				t.Fatalf("the shell kept talking during every look, so no still stream was ever observed")
			}
			continue
		}
		if size2 != size {
			// The stream grew, so a read is the honest answer. Adopt the new size and ask again.
			size = size2
			if reads == 0 {
				t.Fatalf("the stream grew from %d to %d and the look made no read at all", size, size2)
			}
			continue
		}
		if reads != 0 {
			t.Fatalf("a look over a stream that had not grown made %d inner read(s); "+
				"those are the bytes it already read, so the answer cannot have changed", reads)
		}
		return
	}
}

// countShellOutputReads counts the reads one channel's inner shell_output calls made, which
// is what the log records and what a stalled wait used to produce 50 of per second.
func countShellOutputReads(cap *captureHandler, handle string) int {
	n := 0
	for _, r := range cap.snapshot() {
		if r.Message != "tool call start" {
			continue
		}
		if v, ok := attrValue(r, "tool"); !ok || v.String() != "shell_output" {
			continue
		}
		if v, ok := attrValue(r, "shell_id"); !ok || v.String() != handle {
			continue
		}
		n++
	}
	return n
}

// THE WAIT IS AN EVENT, NOT AN INTERVAL, and this is the test that says so.
//
// The defect it replaces: a `--until` wait asked "have the bytes arrived" by sleeping and
// reading again, 50 times a second for the caller's whole window. Nine hundred and sixty
// looks over sixteen minutes, all of them answered by the same 774 bytes. The shell's
// output buffer already closes a channel on every write, so the question has an answer
// that arrives by itself — this asserts the wait is woken BY the bytes rather than by a
// timer, and that it wakes promptly instead of on a schedule.
//
// THE ASSERTION IS THE LATENCY, and it is a state rather than a duration in the sense that
// matters: a wait that polls fast also scores well here, but a wait that polls slowly (or
// backs off to 3 s, or is under a loaded runner) cannot. What bounds it below is the
// opposite mistake — a wait that does not block at all, spinning through looks.
func TestTheWaitWakesOnTheBytesNotOnATimer(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	awaitPtyReady(t, s, h)

	// A command that says nothing for a full second and then says the marker. A polling
	// wait at any interval above the evidence's own delay answers late; an event-driven
	// one answers when the byte lands.
	const quiet = 1200 * time.Millisecond
	silent := quietThenMarker("LATE-MARKER", quiet)
	start := time.Now()
	got := termText(t, s, map[string]any{
		"cmd":     "run " + h + " --until LATE-MARKER $1",
		"args":    []any{silent},
		"timeout": 20,
	})
	if !strings.Contains(got, "Completion: matched") {
		t.Fatalf("the marker arrived and the wait did not report matching it: %s", got)
	}
	elapsed := time.Since(start)
	// THE EVIDENCE APPEARS AT `quiet`; a wait woken by it costs a scheduling hop. The
	// allowance is generous on purpose (a shared runner is several times slower than a
	// laptop) and still under any interval a backoff would have grown into: a wait that
	// had backed off to 3 s finds this marker at ~3 s, which is why that is the number
	// the allowance has to stay below.
	if elapsed > quiet+1500*time.Millisecond {
		t.Errorf("the marker landed %v into the run and the reply took %v, so the wait was "+
			"not woken by the bytes", quiet, elapsed)
	}
}

// quietThenMarker is a command that prints nothing for a while and then one line.
//
// THE DELAY IS THE MEASUREMENT, so it has to be a real silence: a command that prints
// immediately would be found by the very first look and prove nothing about the wait.
func quietThenMarker(marker string, quiet time.Duration) string {
	ms := quiet.Milliseconds()
	if runtime.GOOS == "windows" {
		// ConPTY can join the command echo and the first output line. Keep the
		// marker out of the echo and start the evidence on its own line.
		return "Start-Sleep -Milliseconds " + strconv.FormatInt(ms, 10) +
			"; echo ([Environment]::NewLine + '" + marker[:1] + "' + '" + marker[1:] + "')"
	}
	return "sleep " + strconv.FormatFloat(quiet.Seconds(), 'f', 3, 64) + "; echo " + marker
}
