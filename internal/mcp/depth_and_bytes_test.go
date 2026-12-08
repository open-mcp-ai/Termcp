package mcp

// THE SIZES A READ TAKES ARE DIFFERENT NUMBERS, AND THE PAGES SAID ONE.
//
// `--depth` walked 5 levels on a listing (the search's default) while every page said a
// listing walks 1; the reply's own trailer still promised "up to 5" and "up to 2000"
// after both ceilings were removed; and `--bytes` was accepted on a file read and
// changed nothing, so a caller that asked for 5 bytes was handed the whole file. One
// fact per test below — the behaviour, the reply's account of it, and the size flag —
// because they only went wrong apart from each other.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAListingWalksOneLevel(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)
	root := writeSearchTree(t)

	// A listing is one level: the subdirectory is named, its contents are not walked.
	// THE SEARCH'S DEFAULT IS THE OTHER SHAPE and is pinned where it belongs, by
	// TestATreeGrepFindsMatchesAtDepth — the two defaults differ on purpose, which is
	// why the same `read <dir>` call has two of them.
	listed := termText(t, s, map[string]any{"cmd": "read " + sid + " file " + root, "timeout": 10})
	if strings.Contains(listed, "b.go") {
		t.Errorf("a listing walked deeper than its one level:\n%s", listed)
	}
	if !strings.Contains(listed, "sub") {
		t.Errorf("a listing does not name the subdirectory it did not walk:\n%s", listed)
	}
}

// A CEILING THE REPLY NAMES MUST BE ONE THE CODE HAS. Both sentences pointed at caps
// that no longer existed, so a caller was told to ask for a number it had already asked
// for.
func TestTheListingTrailerNamesNoCeilingItDoesNotHave(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)
	root := writeSearchTree(t)

	listed := termText(t, s, map[string]any{
		"cmd": "read " + sid + " file " + root + " --limit 1", "timeout": 10,
	})
	if !strings.Contains(listed, "more not listed") {
		t.Fatalf("the listing withheld rows without saying so:\n%s", listed)
	}
	for _, lie := range []string{"up to 2000", "up to 5"} {
		if strings.Contains(listed, lie) {
			t.Errorf("the trailer still promises a ceiling the code does not have (%q):\n%s", lie, listed)
		}
	}
}

// `--bytes N` ON A FILE READ IS A SIZE, NOT A SUGGESTION.
func TestBytesBoundsAFileRead(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	sid := strings.SplitN(h, ":", 2)[0]

	p := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(p, []byte("0123456789ABCDEFGHIJ\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := termText(t, s, map[string]any{"cmd": "read " + sid + " file " + p + " --offset 3 --bytes 5"})
	if !strings.Contains(got, "34567") || strings.Contains(got, "89ABCDEF") {
		t.Fatalf("--bytes 5 did not bound the read to 5 bytes from offset 3:\n%s", got)
	}
}
