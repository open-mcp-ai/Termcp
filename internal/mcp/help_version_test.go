package mcp

// "WHICH BUILD IS THIS?" IS A QUESTION ABOUT THE PROCESS, NOT THE GRAMMAR.
//
// The answer lived in GET /api/version and in the Web UI header — a second surface, for a
// value a caller needs the moment a page surprises it or it files a report. `help version`
// answers it inside the one tool, and this test pins the two properties that make it
// useful: it carries THIS build's string (not a constant), and it says what `dev` means,
// because a report quoting `dev` identifies nothing.

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/term/directive"
)

func TestHelpVersionAnswersThisBuild(t *testing.T) {
	s := newTestServer(t)
	s.version = "v0.0.0-test"
	page := termText(t, s, map[string]any{"cmd": "help version"})

	if !strings.Contains(page, "v0.0.0-test") {
		t.Fatalf("help version does not name the build:\n%s", page)
	}
	for _, want := range []string{"GET /api/version", "dev", "changelog"} {
		if !strings.Contains(page, want) {
			t.Errorf("help version does not explain %q:\n%s", want, page)
		}
	}
	// The placeholder is stated, not implied: an empty version must not print an empty line.
	empty := newTestServer(t)
	empty.version = ""
	if body := termText(t, empty, map[string]any{"cmd": "help version"}); !strings.Contains(body, "termcp dev") {
		t.Errorf("an unversioned build must answer `dev`:\n%s", body)
	}
}

// TestTheIndexAndThePersonPageBothPointAtVersion: a page nobody can find is not a page,
// and `help ui` used to say the version was NOT reachable from a term reply.
func TestTheIndexAndThePersonPageBothPointAtVersion(t *testing.T) {
	s := newTestServer(t)
	index := termText(t, s, map[string]any{"cmd": "help"})
	if !strings.Contains(index, "help version") {
		t.Errorf("the index never lists help version:\n%s", index)
	}
	ui := termText(t, s, map[string]any{"cmd": "help ui"})
	if strings.Contains(ui, "the version is not in a") {
		t.Errorf("help ui still says the version is unreachable from a reply:\n%s", ui)
	}
	if !strings.Contains(ui, "help version") {
		t.Errorf("help ui does not name the page that answers the version")
	}
}

// TestTheVersionLineSitsInTheIndexColumn: the index is read by scanning one column, and a
// line that pads to a different width reads as a footnote to the line above it. The column
// is the name field TopicList pads to, so the assertion is that every line's description
// starts exactly there.
func TestTheVersionLineSitsInTheIndexColumn(t *testing.T) {
	s := newTestServer(t)
	index := termText(t, s, map[string]any{"cmd": "help"})
	start := 2 + len("help ") + directive.TopicNameWidth() + 2 // "  help " + name field + gap
	seen := 0
	for _, line := range strings.Split(index, "\n") {
		if !strings.HasPrefix(line, "  help ") || len(line) <= start {
			continue
		}
		seen++
		if line[start-1] != ' ' || line[start] == ' ' {
			t.Errorf("index line is not in the column (%d): %q", start, line)
		}
	}
	if seen < 8 {
		t.Fatalf("only %d index lines found; the index is not what this test thinks it is", seen)
	}
}
