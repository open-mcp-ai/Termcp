package mcp

// The dogfood pass found these three; each is a flag or a header that described something
// other than what happened.

import (
	"strings"
	"testing"
	"time"
)

// SCREEN-TOP MUST NAME THE FIRST ROW RETURNED. It was computed as total-rows, so a caller
// following the documented round trip ("ask again from that --top") landed somewhere else:
// the rows below the cursor are blank and the tail skips them, so the two numbers differ
// exactly when the screen is not full.
func TestScreenTopNamesTheFirstReturnedRow(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	awaitPtyReady(t, s, h)

	termText(t, s, map[string]any{"cmd": "run " + h + " $1", "args": []any{`echo TOP""ROW`}, "timeout": 5})
	screenUntil(t, s, h, "TOPROW")
	// THE SHELL IS STILL PAINTING ITS PROMPT when the marker lands, and this test compares
	// two reads of the same screen: a read that catches it mid-draw is one row short, and
	// the comparison then fails on the shift rather than on the coordinate it is about.
	screenSettled(t, s, h)

	body := func(text string) string {
		_, b, _ := strings.Cut(text, "\n\n")
		return b
	}
	// The paged read keeps blank rows, so compare after trimming them from both sides.
	trim := func(b string) string {
		lines := strings.Split(strings.TrimRight(b, "\n"), "\n")
		for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
			lines = lines[1:]
		}
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		return strings.Join(lines, "\n")
	}

	// Reading again from the reported top must return the same rows, in the same order.
	//
	// THE SHELL REPAINTS ITS PROMPT WHILE THIS IS READ, and the two reads are two commands:
	// `connect internal` opens the login shell, which redraws its prompt under the marker,
	// and a redraw landing between the reads blanks a row the first one had. What is
	// compared is therefore the ROW Screen-Top NAMES, not the page's bytes: a page also
	// carries the prompt below it, and on a themed shell that prompt paints in pieces, so
	// two reads of the same page can differ in rows this test never asked about.
	//
	// Polling makes the remaining repaint race a state rather than a coin flip: a Screen-Top
	// that names the wrong row disagrees on every attempt (its first row is blank, or is
	// somebody else's), so the deadline only bounds how long a real failure takes to report.
	deadline := time.Now().Add(10 * time.Second)
	for {
		got := termText(t, s, map[string]any{"cmd": "read " + h + " --screen --tail 3", "timeout": 0})
		topStr, ok := headerValue(t, got, "Screen-Top")
		if !ok {
			t.Fatalf("no Screen-Top header:\n%s", firstLine(got))
		}
		rowsStr, _ := headerValue(t, got, "Screen-Rows")
		totalStr, _ := headerValue(t, got, "Screen-Total")
		if rowsStr == "" || totalStr == "" {
			t.Fatalf("missing Screen-Rows/Screen-Total:\n%s", firstLine(got))
		}
		again := termText(t, s, map[string]any{
			"cmd": "read " + h + " --screen --top " + topStr + " --rows " + rowsStr, "timeout": 0})
		first := func(b string) string {
			lines := strings.Split(trim(b), "\n")
			if len(lines) == 0 {
				return ""
			}
			return strings.TrimSpace(lines[0])
		}
		if want, gotFirst := first(body(got)), first(body(again)); want != "" && want == gotFirst {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Screen-Top=%s does not name the first returned row; re-reading from it gave different rows:\n--- tail ---\n%s\n--- page ---\n%s",
				topStr, trim(body(got)), trim(body(again)))
		}
	}
}

// --top AND --rows DESCRIBE A SCREEN PAGE. Without --screen they were parsed, ignored and
// answered with the whole log, which is silent wrongness.
func TestReadTopWithoutScreenIsRefused(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	awaitPtyReady(t, s, h)

	for _, cmd := range []string{"read " + h + " --top 0", "read " + h + " --rows 5"} {
		got := termText(t, s, map[string]any{"cmd": cmd, "timeout": 0})
		if !strings.HasPrefix(got, "TERM/1 4") {
			t.Fatalf("%q was not refused:\n%s", cmd, firstLine(got))
		}
		if !strings.Contains(got, "--screen") {
			t.Fatalf("%q refused without naming --screen:\n%s", cmd, firstLine(got))
		}
	}
}
