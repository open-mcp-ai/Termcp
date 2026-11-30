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
