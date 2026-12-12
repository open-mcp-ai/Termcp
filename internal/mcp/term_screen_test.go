package mcp

import (
	"strings"
	"testing"
	"time"
)

// `read --screen` ANSWERS IN THE SCREEN'S COORDINATES, NOT THE LOG'S (#312).
//
// Every other read reports byte offsets into a stream, which is right for "what did this
// channel write" and wrong for "what does it say now": `\r` overwrites, erases remove,
// and a repainted prompt occupies ten byte ranges and one row. The model that decides this
// is the same one the Web UI draws with (internal/termview).
//
// POLLED, NOT TIMED. A pty's shell takes its own time to come up and to answer, and the
// assertion is about what the screen says once the bytes are there — so the loop waits for
// that state and the deadline only bounds how long a failure takes to report.
//
// THE MARKERS ARE SPLIT IN THE COMMAND (`echo NEW""ROW`) so the word the test looks for is
// not in the echoed command line. Without that the echo of the command satisfies the poll
// before the command has produced anything, and the test passes on the wrong row.
func screenUntil(t *testing.T, s *Server, h, want string) string {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	var got string
	for time.Now().Before(deadline) {
		got = termText(t, s, map[string]any{"cmd": "read " + h + " --screen", "timeout": 0})
		if strings.Contains(got, want) {
			return got
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("the screen never showed %q within the deadline:\n%s", want, firstLine(got))
	return got
}

// screenSettled waits until the screen STOPS CHANGING, so two reads of it can be compared
// byte for byte.
//
// A PTY IS A PRODUCER AND IT IS NOT DONE when the command that printed the marker has
// finished: the shell paints its prompt in more than one write, and a read that lands in
// the middle of that returns a screen one row short of the one the next read returns. The
// drift is the shell's, so no retry count fixes it — a test that compares two live reads
// has to wait for the producer to go quiet first.
//
// TWO IDENTICAL READS IS THE STATE, not a duration: the loop returns on the first pair that
// matches, so a slow machine costs iterations. The deadline only bounds a screen that never
// settles, and it returns rather than failing — what the caller then asserts on is its own
// business.
func screenSettled(t *testing.T, s *Server, h string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	last := ""
	for {
		got := termText(t, s, map[string]any{"cmd": "read " + h + " --screen", "timeout": 0})
		_, body, _ := strings.Cut(got, "\n\n")
		if body == last {
			return
		}
		last = body
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestReadScreenReportsTheRowsAndTheCursor(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	termText(t, s, map[string]any{"cmd": "run " + h + " $1", "args": []any{`echo SCREEN""ONE`}, "timeout": 5})
	termText(t, s, map[string]any{"cmd": "run " + h + " $1", "args": []any{`echo SCREEN""TWO`}, "timeout": 5})

	got := screenUntil(t, s, h, "SCREENTWO")
	if !strings.Contains(got, "SCREENONE") {
		t.Fatalf("the screen dropped an earlier row:\n%s", firstLine(got))
	}
	if _, ok := headerValue(t, got, "Cursor"); !ok {
		t.Fatalf("a screen read said nothing about where the cursor is:\n%s", firstLine(got))
	}
	// A full-screen program's buffer is not recorded, so the only honest answer about it
	// is whether one is in control. That has to be said either way.
	if v, ok := headerValue(t, got, "Alt-Screen"); !ok || v != "no" {
		t.Fatalf("the reply did not say whether a full-screen program holds the screen (Alt-Screen=%q, present=%v)", v, ok)
	}
}

// --tail IS THE NUMBER OF SCREEN ROWS, not log lines: the caller is asking about what is
// displayed, and the two count different things once anything repaints.
//
// THE COUNT IS WHAT IS ASSERTED, not which row happened to be newest: a shell repaints its
// prompt when a command ends, so "the last row is the command's output" is a coin flip
// decided by how fast this machine is. The count is the contract.
func TestReadScreenTailCountsRows(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	termText(t, s, map[string]any{"cmd": "run " + h + " $1", "args": []any{`echo OLD""ROW`}, "timeout": 5})
	termText(t, s, map[string]any{"cmd": "run " + h + " $1", "args": []any{`echo NEW""ROW`}, "timeout": 5})
	screenUntil(t, s, h, "NEWROW")
	// BEFORE TWO READS OF THE SAME SCREEN ARE COMPARED, THE PRODUCER HAS TO BE QUIET (see
	// screenSettled). It was not, and the comparison drifted: a shell repaints its prompt
	// in more than one write, so `--tail 1` and `--tail 8` could land on either side of a
	// repaint — observed once in a full-package run as "`--tail 8` lost OLDROW", with the
	// row that was three rows up simply not painted yet.
	screenSettled(t, s, h)

	one := termText(t, s, map[string]any{"cmd": "read " + h + " --screen --tail 1", "timeout": 0})
	if v, ok := headerValue(t, one, "Screen-Rows"); !ok || v != "1" {
		t.Fatalf("--tail 1 reported Screen-Rows=%q (present=%v), want 1:\n%s", v, ok, one)
	}

	wide := termText(t, s, map[string]any{"cmd": "read " + h + " --screen --tail 8", "timeout": 0})
	for _, want := range []string{"OLDROW", "NEWROW"} {
		if !strings.Contains(wide, want) {
			// THE WHOLE REPLY: the count comes from the Screen-Rows header and the rows are
			// the body, so firstLine said only "200 OK" and left the reader guessing whether
			// the screen was short or the roll-up was wrong.
			t.Fatalf("--tail 8 lost %s, which is inside the last eight rows:\n%s", want, wide)
		}
	}
}

// --top AND --rows PAGE THROUGH THE SCREEN IN THE MODEL'S ROW NUMBERING (#312).
//
// `--tail` only looks down; a caller reading output that has already scrolled off needs
// to walk back without having to switch to byte reads.
func TestReadScreenPagingWalksPastRows(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	termText(t, s, map[string]any{"cmd": "run " + h + " $1", "args": []any{`echo ROW""ZERO`}, "timeout": 5})
	termText(t, s, map[string]any{"cmd": "run " + h + " $1", "args": []any{`echo ROW""ONE`}, "timeout": 5})
	screenUntil(t, s, h, "ROWONE")

	banner := termText(t, s, map[string]any{"cmd": "read " + h + " --screen --top 0 --rows 2", "timeout": 0})
	if v, ok := headerValue(t, banner, "Screen-Top"); !ok || v != "0" {
		t.Fatalf("banner page reported Screen-Top=%q, want 0:\n%s", v, firstLine(banner))
	}
	if v, ok := headerValue(t, banner, "Screen-Rows"); !ok || v != "2" {
		t.Fatalf("banner page reported Screen-Rows=%q, want 2:\n%s", v, firstLine(banner))
	}

	// ASK FOR THE WHOLE MODEL rather than a guessed window: how many rows the buffer
	// holds depends on how far the prompt theme wrapped, so "--top 8" describes a
	// position this test has no way to know. The paging this asserts is that a window
	// can be named at all; where the newest row happens to sit is the shell's business.
	newest := termText(t, s, map[string]any{"cmd": "read " + h + " --screen --top 0 --rows 100", "timeout": 0})
	if !strings.Contains(newest, "ROWONE") {
		t.Fatalf("a page covering the whole model is missing the last command:\n%s", firstLine(newest))
	}
	for _, hname := range []string{"Cursor-Visible", "Paste-Mode", "Screen-Total"} {
		if _, ok := headerValue(t, newest, hname); !ok {
			t.Fatalf("paged screen is missing header %s:\n%s", hname, firstLine(newest))
		}
	}
}

// connect --cols and --rows MUST TAKE EFFECT (#312).
//
// Both were declared on `connect` and `open` and neither was read: only `--size`
// took effect, so a caller who passed `--cols 40` got 200 OK and an 80-wide screen.
func TestConnectColsAndRowsTakeEffect(t *testing.T) {
	s := newTestServer(t)
	text := termText(t, s, map[string]any{"cmd": "connect internal --cols 40 --rows 12"})
	if !strings.HasPrefix(text, "TERM/1 200 OK") {
		t.Fatalf("connect --cols 40 --rows 12 failed:\n%s", text)
	}
	h := handleFrom(t, text)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	awaitPtyReady(t, s, h)

	sc := termText(t, s, map[string]any{"cmd": "read " + h + " --screen", "timeout": 0})
	if v, _ := headerValue(t, sc, "Cols"); v != "40" {
		t.Fatalf("Cols=%q, want 40:\n%s", v, firstLine(sc))
	}
	if v, _ := headerValue(t, sc, "Rows"); v != "12" {
		t.Fatalf("Rows=%q, want 12:\n%s", v, firstLine(sc))
	}
}

// --rows PAST THE END OF THE MODEL IS CLAMPED.
//
// Paging past the end of the buffer must not return padding that pretends to be
// real terminal rows. Screen-Rows describes what the screen has, not what was asked.
func TestReadScreenRowsPastTheEndIsClamped(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	awaitPtyReady(t, s, h)

	sc := termText(t, s, map[string]any{"cmd": "read " + h + " --screen --top 0 --rows 500", "timeout": 0})
	totalStr, ok := headerValue(t, sc, "Screen-Total")
	if !ok {
		t.Fatalf("missing Screen-Total:\n%s", firstLine(sc))
	}
	rowsStr, _ := headerValue(t, sc, "Screen-Rows")
	if rowsStr != totalStr {
		t.Fatalf("Screen-Rows=%q, want it clamped to Screen-Total=%s:\n%s", rowsStr, totalStr, firstLine(sc))
	}
}

// A DEAD CHANNEL'S SCREEN MUST NOT SHOW THE SESSION TWICE (#312).
//
// After the shell exits, the store serves the archived transcript beside the live buffer,
// so a replay that trusts the read rather than the size models the whole session a second
// time — raw, carriage returns and all — and the caller reading `--screen` sees the
// session echoed under itself. The size is the contract.
func TestReadScreenOnAExitedChannelDoesNotRepeatTheLog(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	awaitPtyReady(t, s, h)

	termText(t, s, map[string]any{"cmd": "run " + h + " $1", "args": []any{`echo ONLY""ONCE`}, "timeout": 15})
	screenUntil(t, s, h, "ONLYONCE")

	// End the shell itself: the channel exits, and from then on its log is served from
	// the archive rather than the live buffer.
	termText(t, s, map[string]any{"cmd": "run " + h + " exit", "timeout": 15})

	// POLLED, NOT TIMED: the archive comes into play when the child is reaped, which is
	// after the run's own reply.
	deadline := time.Now().Add(30 * time.Second)
	var sc string
	for time.Now().Before(deadline) {
		sc = termText(t, s, map[string]any{"cmd": "read " + h + " --screen", "timeout": 0})
		if v, ok := headerValue(t, sc, "Screen-Total"); ok && v != "" {
			if !strings.Contains(sc, "\r") && strings.Count(sc, "ONLYONCE") == 1 {
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("the screen of an exited channel repeated its transcript (marker x%d):\n%s",
		strings.Count(sc, "ONLYONCE"), firstLine(sc))
}
