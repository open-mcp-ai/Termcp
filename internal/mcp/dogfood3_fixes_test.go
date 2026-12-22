package mcp

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/term/directive"
)

// Dogfood round three found four places where a page and a call disagreed. Each check
// here is one of them: the page said X, the call answered Y, and a reader who quoted
// both was told to pick one.
//
// The pages are read whole (--all, big windows) because a cut page is a different
// claim, and the calls go through the same term entry a caller uses.

// 1. `help ui` turned the agent marker into a blanket 403. The header is a marker the
// ROUTE reads: the routes that change a key refuse it, the reads answer 200 to the
// same header. A reader who believed the page would not try a read it is allowed.
func TestHelpUIScopesTheAgentMarkerToTheRoutesThatRefuseIt(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ui", "bytes_limit": 32768, "lines_limit": 100000})

	if strings.Contains(page, "refused with 403 — that header") {
		t.Error("the page still reads as a blanket: the marker is refused by the routes that change a key, not by every request carrying it")
	}
	for _, want := range []string{"X-Termcp-Role: agent", "403"} {
		if !strings.Contains(page, want) {
			t.Errorf("help ui no longer names the marker at all: %q is missing", want)
		}
	}
}

// 2. `help reply` promised `Path` on EVERY reply or refusal, and a refusal about the
// whole cmd carries none — there is no statement to name. The page has to say so, or a
// harness keying on Path loses the slot on exactly that refusal.
func TestHelpReplySaysWhichRefusalsHaveNoPath(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply", "bytes_limit": 32768, "lines_limit": 100000})

	if !strings.Contains(page, "Path") {
		t.Fatal("help reply stopped documenting Path")
	}
	if !strings.Contains(page, "no statement to name") {
		t.Error("help reply still promises Path on every refusal, and a whole-cmd refusal has none")
	}

	// The claim has to match the call: an unused value is refused, and refused without
	// a Path header.
	out := termText(t, s, map[string]any{"cmd": "ls", "vars": map[string]any{"X": "1"}})
	if !statusLineIs(out, "400") {
		t.Fatalf("an unused value must be refused, got:\n%s", out)
	}
	if got, ok := headerValue(t, out, "Path"); ok {
		t.Errorf("Path = %q on a refusal about the whole cmd, want no Path at all", got)
	}
}

// 3. `help rm` documented `rm <host> file <path>` in its prose and its Usage line only
// offered `rm <session> file <path>` — so the spelling the page itself teaches was
// missing from the one line a caller scans. The usage line has to carry both.
func TestRMsUsageLineOffersTheHostFileForm(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help rm", "bytes_limit": 32768, "lines_limit": 100000})

	usage := firstBodyLine(page)
	if !strings.Contains(usage, "host") || !strings.Contains(usage, "file <path>") {
		t.Errorf("rm's usage line does not offer the host-target file form: %q", usage)
	}
	// And the prose that teaches it is still there, so the two agree.
	if !strings.Contains(page, "rm <host> file <path>") {
		t.Error("the prose that documents the host form is gone")
	}
}

// 4. `help mcp` quoted two flag-position refusals and claimed they "say exactly that
// back". One of them stopped at the flag ("call --json") — no target, no payload — and
// the page's own quote said "go …, not …" where the refusal says "come …, not …". Both
// halves are checked here: the page quotes the refusal, and the refusal carries the
// rest of the line so the quote is a shape and not a fragment.
func TestFlagPositionRefusalsQuoteBackAsShapes(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help mcp", "bytes_limit": 32768, "lines_limit": 100000})

	// The page names the refusal text it is describing. Wrapped lines are joined first:
	// the page breaks the quote across lines, so a raw substring match would miss it.
	flat := strings.Join(strings.Fields(page), " ")
	if strings.Contains(flat, "go BEFORE THE PAYLOAD") || strings.Contains(flat, "go AFTER THE TARGET") {
		t.Error("the page still paraphrases the refusals with \"go\"; they answer with \"come\"")
	}
	for _, want := range []string{"flags come before the payload", "flags come after the target"} {
		if !strings.Contains(flat, want) {
			t.Errorf("help mcp does not quote the refusal it describes: %q missing", want)
		}
	}

	// A flag after the payload: the refusal names the payload slot.
	_, err := directive.Parse(`call s mcp:1 search --json`)
	if err == nil {
		t.Fatal("a flag after the payload was accepted")
	}
	if msg := err.Error(); !strings.Contains(msg, "flags come before the payload") || !strings.Contains(msg, "<payload>") {
		t.Errorf("payload-side refusal does not show where the flag goes: %s", msg)
	}

	// A flag before the target: the refusal used to end at the flag itself, showing a
	// line with nothing else in it. It has to name the target slot too.
	_, err = directive.Parse(`call --json s mcp:1 search`)
	if err == nil {
		t.Fatal("a flag before the target was accepted")
	}
	msg := err.Error()
	if !strings.Contains(msg, "flags come after the target") {
		t.Errorf("target-side refusal lost its rule: %s", msg)
	}
	if !strings.Contains(msg, "<target>") {
		t.Errorf("target-side refusal stops at the flag, so its example shows nothing but the mistake: %s", msg)
	}
}

// firstBodyLine is the first line of the body, past the status line and the headers
// this envelope puts above it. A usage line is that line, and reading it out of the
// rendered text is what a caller does.
func firstBodyLine(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if line == "" {
			if i+1 < len(lines) {
				return lines[i+1]
			}
			return ""
		}
	}
	return ""
}
