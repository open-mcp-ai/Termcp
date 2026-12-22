package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestASecondPathIsRefusedNotDropped pins the one thing a file statement may not do:
// answer about one path while a second was typed beside it.
//
// `read`, `rm` and `ls` refuse a stray word in the parser (NoPositional). The verbs
// that reach a file through directiveFile did not, so `write s file /a /b --data hi`
// answered 200 having written /a alone — the reply looked like success and /b was
// never mentioned. A refusal that names the `;` form is what the caller needs, and
// the second case proves that form really writes both.
func TestASecondPathIsRefusedNotDropped(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	sid := strings.SplitN(h, ":", 2)[0]
	dir := t.TempDir()
	first, second := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")

	out := termText(t, s, map[string]any{"cmd": "write " + sid + " file " + first + " " + second + " --data hi"})
	if !statusLineIs(out, "400") {
		t.Fatalf("a second path must be refused, got:\n%s", out)
	}
	if !strings.Contains(out, "one statement each") || !strings.Contains(out, "recursive") {
		t.Errorf("the refusal must name both ways to write several files:\n%s", out)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Errorf("the refused call still wrote %s", first)
	}

	// The spelling the refusal recommends: one statement per file, one call.
	two := termText(t, s, map[string]any{"cmd": "write " + sid + " file " + first + " --data one; write " + sid + " file " + second + " --data two"})
	if statusLineIs(two, "400") {
		t.Fatalf("one statement per file must work:\n%s", two)
	}
	for path, want := range map[string]string{first: "one", second: "two"} {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s was not written: %v", path, err)
		}
		if string(body) != want {
			t.Errorf("%s holds %q, want %q", path, body, want)
		}
	}

	// `get` and `create` reach the same function and must refuse it too.
	for _, cmd := range []string{
		"get " + sid + " file " + first + " " + second,
		"create " + sid + " file " + filepath.Join(dir, "c") + " " + filepath.Join(dir, "d"),
		// `read` and `rm` are refused in the parser (NoPositional). The wording is the
		// same function's, so the two halves cannot describe this mistake differently
		// — the dogfood round found `rm … file /a /b` advised `rm <session>:99`.
		"read " + sid + " file " + first + " " + second,
		"rm " + sid + " file " + first + " " + second,
	} {
		got := termText(t, s, map[string]any{"cmd": cmd})
		if !statusLineIs(got, "400") {
			t.Errorf("%s must be refused, got:\n%s", cmd, got)
		}
		if !strings.Contains(got, "names ONE path") || !strings.Contains(got, "one statement each") {
			t.Errorf("%s must refuse it as a second path, not as a stray positional word:\n%s", cmd, got)
		}
		if strings.Contains(got, ":99") {
			t.Errorf("%s still advises a channel index for a file path:\n%s", cmd, got)
		}
	}

	// A path that landed after a flag named nothing at all: the refusal must not
	// claim the call would answer about an empty path.
	noPath := termText(t, s, map[string]any{"cmd": "get " + sid + " file --full " + first})
	if !statusLineIs(noPath, "400") || !strings.Contains(noPath, "right after `file`") {
		t.Errorf("a flag before the path must be refused naming the order:\n%s", noPath)
	}

	// A VALUE TAKING FLAG BEFORE THE PATH IS THE SAME MISTAKE IN THE OTHER SPELLING,
	// and it must not get the other diagnosis. `--mode hex /a` used to answer "--mode
	// took \"hex\" as its value … Quote a value that contains a space" — advice that
	// cannot fix the line, so the caller quotes (dogfood round two's top gap).
	for _, cmd := range []string{
		"read " + sid + " file --mode hex " + first,
		"read " + sid + " file --grep x " + first,
		"get " + sid + " file --op stat " + first,
		"write " + sid + " file --data x " + first,
	} {
		got := termText(t, s, map[string]any{"cmd": cmd})
		if !statusLineIs(got, "400") {
			t.Errorf("%s must be refused, got:\n%s", cmd, got)
		}
		if !strings.Contains(got, "right after `file`") {
			t.Errorf("%s must name where the path goes:\n%s", cmd, got)
		}
		if strings.Contains(got, "as its value") || strings.Contains(got, "Quote a value that contains a space") {
			t.Errorf("%s blames the flag's value instead of the misplaced path:\n%s", cmd, got)
		}
	}

	// A parse refusal answers the same `Path` header a handler refusal does: one
	// mistake got two header shapes, and `help reply` promises Path on every reply.
	for _, cmd := range []string{
		"read " + sid + " file " + first + " " + second,
		"rm " + sid + " file " + first + " " + second,
		"get " + sid + " file " + first + " " + second,
	} {
		got := termText(t, s, map[string]any{"cmd": cmd})
		if p, ok := headerValue(t, got, "Path"); !ok || p != cmd {
			t.Errorf("%s: Path header = %q (present %v), want the statement itself:\n%s", cmd, p, ok, got)
		}
	}

	// `--force` is `rm <session>`'s flag and is refused on the other kinds, so it must
	// be refused here too rather than accepted and ignored.
	forced := termText(t, s, map[string]any{"cmd": "rm " + sid + " file " + first + " --force"})
	if !statusLineIs(forced, "400") || !strings.Contains(forced, "--force") {
		t.Errorf("`rm … file … --force` must be refused, not silently accepted:\n%s", forced)
	}
	if _, err := os.Stat(first); err != nil {
		t.Errorf("the refused call still removed %s: %v", first, err)
	}
}
