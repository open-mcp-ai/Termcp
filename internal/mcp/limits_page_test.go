package mcp

// A PAGE OF NUMBERS IS THE TEXT THAT GOES STALE IN SILENCE.
//
// `help limits` states what this server enforces. Every number in it is checked here
// against the constant that enforces it, so raising a cap without touching the page — or
// writing a page the code disagrees with, which is how "up to 5" survived the removal of
// that ceiling — fails instead of misleading a caller.

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestTheLimitsPageStatesTheNumbersTheCodeEnforces(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help limits"})
	if strings.Contains(page, "unknown directive") {
		t.Fatalf("help limits is not a page:\n%s", page)
	}

	for _, want := range []struct {
		number int
		what   string
	}{
		{defaultBytesLimit, "bytes_limit default"},
		{windowBytesMax, "the byte window to stay under"},
		{minWindowBytes, "the byte-window floor"},
		{defaultLinesLimit, "lines_limit default"},
		{windowLinesMax, "the line window to stay under"},
		{defaultTotalBytesLimit, "total_bytes_limit default"},
		{maxWaitSeconds, "the wait to stay under"},
		{maxSearchFileBytes, "the per-file search cap"},
		{maxSearchMatches, "the match ceiling"},
		{maxSearchContext, "the context cap"},
		{maxTermcpHops, "the nesting depth"},
	} {
		if !pageStates(page, want.number) {
			t.Errorf("help limits never states %d (%s):\n%s", want.number, want.what, page)
		}
	}

	// THE PER-READ CEILING LIVES IN ANOTHER PACKAGE (sftp.maxInlineRead), so the page is
	// pinned by the number a caller reads rather than by a constant this test can reach.
	if !strings.Contains(page, "8 MiB per read") {
		t.Errorf("help limits does not state the per-read ceiling:\n%s", page)
	}

	// THE TWO KINDS OF NUMBER MUST READ DIFFERENTLY, because what to do about them
	// differs: one is a default you can raise, the other is a ceiling.
	if !strings.Contains(page, "STAY UNDER") || !strings.Contains(page, "CEILING") {
		t.Errorf("help limits does not separate a default from a ceiling:\n%s", page)
	}
	// A search cannot page, so its match cap is the one place the advice is "narrow",
	// not "ask for more" — and the reply says so too (file_search.go).
	if !strings.Contains(page, "--grep-limit cannot exceed it") {
		t.Errorf("help limits does not say the match cap cannot be raised:\n%s", page)
	}
}

// pageStates reports whether the page names n, in bytes or in whole MiB — a page that
// says "1 MiB" and a constant of 1048576 agree, and the test should not fail on the unit.
func pageStates(page string, n int) bool {
	if strings.Contains(page, strconv.Itoa(n)) {
		return true
	}
	if n >= 1<<20 && n%(1<<20) == 0 {
		return strings.Contains(page, strconv.Itoa(n>>20)+" MiB")
	}
	return false
}

// THE REPLY'S OWN ACCOUNT OF A CAP HAS TO MATCH THE CAP. It told the caller to raise
// --grep-limit, which is clamped to the same 200 it had already reached.
func TestTheMatchCeilingDoesNotTellTheCallerToRaiseIt(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)
	root := writeSearchTree(t)

	got := termText(t, s, map[string]any{
		"cmd": "read " + sid + " file " + root + " --grep NEEDLE --grep-limit 1", "timeout": 15,
	})
	if !strings.Contains(got, "limit 1 reached") {
		t.Fatalf("the search did not report hitting its limit:\n%s", got)
	}
	if strings.Contains(got, "raise --grep-limit") {
		t.Errorf("the trailer names a flag that cannot go higher (%d is the ceiling):\n%s",
			maxSearchMatches, got)
	}
	if !strings.Contains(got, fmt.Sprint("cannot go past ", maxSearchMatches)) {
		t.Errorf("the trailer does not say where the ceiling is:\n%s", got)
	}
}
