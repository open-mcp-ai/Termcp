package sftp

// A STREAMING REPLACE IS ONLY CORRECT IF IT SEES THE MATCH, and the way it fails is by
// missing one that straddles a read boundary — a silent wrong edit, not an error. These
// tests drive the pure stream function directly (no SFTP server): the boundaries are what
// matter, and they are the one thing a big-file test would not reliably hit.

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"unicode/utf8"
)

func runReplace(t *testing.T, in, oldText, newText string) (string, ReplaceReport, error) {
	t.Helper()
	var out bytes.Buffer
	rep, err := StreamReplace(strings.NewReader(in), &out, oldText, newText)
	return out.String(), rep, err
}

func TestStreamReplaceEditsExactlyOneOccurrence(t *testing.T) {
	const in = "port = 80\ntimeout = 5\nretries = 3\n"
	got, rep, err := runReplace(t, in, "timeout = 5", "timeout = 30")
	if err != nil {
		t.Fatal(err)
	}
	if want := "port = 80\ntimeout = 30\nretries = 3\n"; got != want {
		t.Fatalf("content:\n got %q\nwant %q", got, want)
	}
	if rep.Line != 2 || rep.Old != "timeout = 5" || rep.New != "timeout = 30" {
		t.Fatalf("report = %+v", rep)
	}
	if rep.Bytes != int64(len(got)) {
		t.Fatalf("bytes = %d, content is %d", rep.Bytes, len(got))
	}
}

// The boundary is the whole risk: the pattern starts just before a read ends.
func TestStreamReplaceFindsAMatchAcrossAReadBoundary(t *testing.T) {
	for _, shift := range []int{0, 1, 2, 5, replaceChunk - 3, replaceChunk - 1, replaceChunk} {
		in := strings.Repeat("a", shift) + "NEEDLE" + strings.Repeat("b", 10)
		got, rep, err := runReplace(t, in, "NEEDLE", "PIN")
		if err != nil {
			t.Fatalf("shift %d: %v", shift, err)
		}
		want := strings.Repeat("a", shift) + "PIN" + strings.Repeat("b", 10)
		if got != want {
			t.Fatalf("shift %d: content mismatch", shift)
		}
		// The report is a diff hunk: a line thousands of characters long is clipped around
		// the seam, so only a short line can be asserted byte for byte.
		expected := strings.Repeat("a", shift) + "NEEDLE" + strings.Repeat("b", 10)
		if len(expected) <= lineCap && rep.Old != expected {
			t.Fatalf("shift %d: report line = %q, want %q", shift, rep.Old, expected)
		}
		if len(expected) > lineCap && !strings.Contains(rep.Old, "NEEDLE") {
			t.Fatalf("shift %d: the clip dropped the match: %q", shift, rep.Old)
		}
	}
}

func TestStreamReplaceRefusalsNameTheCount(t *testing.T) {
	if _, _, err := runReplace(t, "nothing here\n", "absent", "x"); !errors.Is(err, ErrPatternNotFound) {
		t.Fatalf("zero matches: %v", err)
	}
	// The count is the fact that tells the caller how to narrow the pattern, so the scan
	// has to keep reading after the second match instead of stopping at it.
	_, _, err := runReplace(t, "v = 1\nv = 1\nv = 1\n", "v = 1", "v = 2")
	if !errors.Is(err, ErrPatternAmbiguous) {
		t.Fatalf("ambiguous: %v", err)
	}
	if !strings.Contains(err.Error(), "3 times") {
		t.Fatalf("refusal must count all of them: %v", err)
	}
}

// A replacement that is longer than the pattern, on a line that keeps going: the report
// has to describe the line as it now reads, not the one it used to be.
func TestStreamReplaceReportsTheNewLine(t *testing.T) {
	in := "a\nname = old;\nz\n"
	got, rep, err := runReplace(t, in, "old", "a-much-longer-value")
	if err != nil {
		t.Fatal(err)
	}
	if got != "a\nname = a-much-longer-value;\nz\n" {
		t.Fatalf("content %q", got)
	}
	if rep.Line != 2 || rep.Old != "name = old;" || rep.New != "name = a-much-longer-value;" {
		t.Fatalf("report = %+v", rep)
	}
}

// No trailing newline: the match ends at EOF and there is no line to finish.
func TestStreamReplaceMatchAtEOF(t *testing.T) {
	got, rep, err := runReplace(t, "abc", "abc", "xyz")
	if err != nil {
		t.Fatal(err)
	}
	if got != "xyz" || rep.Line != 1 || rep.Old != "abc" || rep.New != "xyz" {
		t.Fatalf("content %q report %+v", got, rep)
	}
}

// A replacement that spans lines: the report names the FIRST changed line, and the bytes
// after the match still end up in the right place.
func TestStreamReplaceMultiLineReplacement(t *testing.T) {
	got, rep, err := runReplace(t, "head\ntail\n", "head", "one\ntwo")
	if err != nil {
		t.Fatal(err)
	}
	if got != "one\ntwo\ntail\n" {
		t.Fatalf("content %q", got)
	}
	if rep.Line != 1 || rep.Old != "head" || rep.New != "one" {
		t.Fatalf("report = %+v", rep)
	}
}

// A line longer than the report can carry is clipped, and the clip is visible.
func TestStreamReplaceClipsALongLine(t *testing.T) {
	long := strings.Repeat("x", 5000)
	in := long + "MARK" + long + "\n"
	_, rep, err := runReplace(t, in, "MARK", "OK")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Old) > 2*lineCap+8 || !strings.HasPrefix(rep.Old, "…") || !strings.HasSuffix(rep.Old, "…") {
		t.Fatalf("old line not clipped around the seam: %d bytes %q", len(rep.Old), rep.Old)
	}
	if !strings.Contains(rep.Old, "MARK") {
		t.Fatalf("the clip dropped the match itself: %q", rep.Old)
	}
}

// A SHORT WRITE IS A TRUNCATED FILE, and a truncated file that reports success is worse
// than a failure: the target gets replaced by one that opens, parses, and is missing its
// tail. io.Writer's contract lets a writer do that with a nil error, so the copy loop has
// to check the count the way io.Copy does.
func TestStreamReplaceRefusesAShortWrite(t *testing.T) {
	var dst shortWriter
	_, err := StreamReplace(strings.NewReader("aaa\nMARK\nbbb\n"), &dst, "MARK", "OK")
	if !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("a short write must be refused, got %v", err)
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) {
	if len(p) <= 1 {
		return len(p), nil
	}
	return len(p) - 1, nil // wrote less than asked, and said nothing
}

// The clip must not split a character: a mojibake diff reads as file corruption, which is
// exactly what a caller looking at this report is trying to rule out.
func TestStreamReplaceClipKeepsCharactersWhole(t *testing.T) {
	// Three-byte characters on both sides, so a byte-counted cut lands mid-rune.
	pad := strings.Repeat("中", 400)
	in := pad + "MARK" + pad + "\n"
	_, rep, err := runReplace(t, in, "MARK", "OK")
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]string{"old": rep.Old, "new": rep.New} {
		if !utf8.ValidString(s) {
			t.Fatalf("%s line is not valid UTF-8: %q", name, s)
		}
		if !strings.Contains(s, "OK") && !strings.Contains(s, "MARK") {
			t.Fatalf("%s line lost the seam: %q", name, s)
		}
	}
}
