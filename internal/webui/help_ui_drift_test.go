package webui

// THE `help ui` PAGE DESCRIBES THIS PAGE, SO THE TWO MUST NOT DRIFT.
//
// The page is prose: no generator can write it, and a generator that tried would produce
// sentences nobody reads. What a generator CAN do is notice when the thing being described
// moved — so this test pins the panel ids the page names against the ids `index.html`
// actually defines. Add a panel, rename one, or delete one here and the AI-facing page
// fails until it is updated, which is the only forcing function a hand-written
// description can have.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/term/directive"
)

// readUIAssets returns index.html plus every script and stylesheet, concatenated: the
// page's surface is what the browser ends up with, not what one file spells.
func readUIAssets(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, pattern := range []string{"assets/index.html", "assets/static/js/*.js", "assets/static/css/*.css"} {
		paths, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		for _, path := range paths {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			b.Write(raw)
		}
	}
	if b.Len() == 0 {
		t.Fatal("read no UI assets at all")
	}
	return b.String()
}

func TestTheHelpUIPageNamesPanelsThatExist(t *testing.T) {
	// SOME IDS ARE IN THE HTML AND SOME ARE MADE BY THE SCRIPTS (the keychain button is
	// created by config-storage.js), so the surface to search is both: an id the page
	// names has to exist somewhere, or the page is describing a panel that moved.
	blob := readUIAssets(t)
	page, ok := directive.TopicPage("ui", false)
	if !ok {
		t.Fatal("there is no `help ui` page")
	}

	// The ids that carry a whole panel, one per row of the page's table. Each must be
	// real in the HTML (or the page describes a page that is gone) and named by the page
	// (or the page has stopped saying which panel it means).
	for _, id := range []string{
		"nethub", "ext-plate", "sessdock", "archive-grid",
		"modal-forward", "clients-menu", "config-storage-open",
	} {
		if !strings.Contains(blob, id) {
			t.Errorf("no UI asset defines %q; the `help ui` page still names it", id)
		}
		if !strings.Contains(page, id) {
			t.Errorf("`help ui` does not name the %q panel, so an agent cannot point at it", id)
		}
	}
}
