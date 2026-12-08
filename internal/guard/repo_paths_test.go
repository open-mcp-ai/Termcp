package guard

import (
	"os/exec"
	"path"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// TestNoRepositoryPathIsUnportable is a GATE ON THE TREE, because a file name is part of
// the release.
//
// v0.2.10-rc.3 shipped a file whose name was one mangled temporary path: a test handed a
// shell the Windows spelling of its own temp directory, and the shell ate the backslashes,
// so the redirect landed in the PACKAGE directory instead of the temp directory, under a
// single name built from the whole path — with the illegal colon encoded as the
// private-use character U+F03A. Reading that name as a path is not the point; the point is
// that a private-use character in a file name is something a release archive refuses to
// hold. A `git add -A` took it, and then Go refused to build ANY archive from that tag —
// `malformed file path … invalid char '\uf03a'` — so the release could not be fetched by
// anyone. The test passed the whole time, because it asserted on the real path while the
// file had gone somewhere else.
//
// So the rule is about the tree, not about one test: every path git tracks has to be
// representable on every platform this repository ships to. A name with a private-use
// character, a control character, or a Windows-reserved character cannot be, and a name
// that cannot be zipped cannot be released.
//
// THE MESSAGE NAMES THE FILE AND WHAT IS WRONG WITH IT, because the next person to hit
// this is looking at a `git status` with a name that renders as a box in their terminal.
func TestNoRepositoryPathIsUnportable(t *testing.T) {
	// FROM THE ROOT, and that is not a formality: `git ls-files` in a subdirectory lists
	// only that subdirectory, so a guard running here read three test files and passed
	// while the offending name sat one package over.
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = repoRoot(t)
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("git is not available, so the tracked tree cannot be read: %v", err)
	}

	var doomed []string
	for _, raw := range strings.Split(string(out), "\x00") {
		if raw == "" {
			continue
		}
		if reason := unportablePath(raw); reason != "" {
			doomed = append(doomed, raw+"  <- "+reason)
		}
	}
	if len(doomed) > 0 {
		t.Fatalf("these tracked paths cannot be represented on every platform this repository ships to:\n  %s",
			strings.Join(doomed, "\n  "))
	}
}

// unportablePath says why a path cannot be carried by this repository, or "".
func unportablePath(p string) string {
	if !utf8.ValidString(p) {
		return "not valid UTF-8"
	}
	for _, r := range p {
		switch {
		case r < 0x20 || r == 0x7f:
			return "control character U+" + strings.ToUpper(hex4(r))
		case unicode.Is(unicode.Co, r):
			// A PRIVATE-USE CODE POINT is how Windows spells a character the filesystem
			// forbids. It survives NTFS, is meaningless everywhere else, and Go's zip
			// writer rejects it — which is exactly what broke rc.3.
			return "private-use character U+" + strings.ToUpper(hex4(r))
		}
	}
	// THE WINDOWS-RESERVED SET, checked on every platform on purpose: a name that is
	// legal here and illegal there is a file only half the contributors can check out.
	for _, bad := range []string{":", "*", "?", "\"", "<", ">", "|"} {
		if strings.Contains(p, bad) {
			return "contains " + string(bad) + ", which Windows cannot name"
		}
	}
	// A TRAILING DOT OR SPACE IS SILENTLY DROPPED BY WINDOWS, so a checkout there would
	// produce a different tree than the commit.
	base := path.Base(p)
	if strings.HasSuffix(base, ".") || strings.HasSuffix(base, " ") {
		return "ends with a dot or space, which Windows drops"
	}
	return ""
}

func hex4(r rune) string {
	const digits = "0123456789abcdef"
	b := []byte{'0', '0', '0', '0'}
	for i := 3; i >= 0; i-- {
		b[i] = digits[r&0xf]
		r >>= 4
	}
	return string(b)
}
