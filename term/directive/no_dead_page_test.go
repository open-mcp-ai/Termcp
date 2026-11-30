package directive

// A PAGE NO WORD REACHES IS A PAGE THAT DOES NOT EXIST.
//
// `hostDetail` and `extDetail` were written, reviewed and committed, and no `help` word
// returned them: `help host --all` and `help ext --all` answered the short node page
// twice. Their content — `--target` as egress, `--paths` narrowing the file capabilities,
// `via` naming a second host — was in the binary and unreachable from the tool, which is
// indistinguishable from not having been written.
//
// The check is structural because the failure is structural: every page constant in this
// package must be READ somewhere besides its own declaration. A hand-kept list of pages
// would have to be updated by the same person who forgot to wire the last one.

import (
	"os"
	"strings"
	"testing"
)

func TestEveryPageConstantIsReadSomewhere(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	sources := map[string]string{}
	for _, f := range files {
		name := f.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		sources[name] = string(raw)
	}
	if len(sources) == 0 {
		t.Fatal("read no sources; the working directory is not this package")
	}

	checked := 0
	for name, body := range sources {
		for _, line := range strings.Split(body, "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, "const ") || !strings.Contains(trimmed, "Detail = `") {
				continue
			}
			ident := strings.Fields(trimmed)[1]
			// Its own declaration line plus at least one other mention.
			uses := 0
			for _, other := range sources {
				uses += strings.Count(other, ident)
			}
			uses-- // the declaration itself
			if uses == 0 {
				t.Errorf("%s: %s is declared and never read — no `help` word can reach it", name, ident)
			}
			checked++
		}
	}
	if checked < 5 {
		t.Fatalf("found only %d page constants; this test is not looking where the pages are", checked)
	}
}

// TestTheNodeReferenceIsReachable is the behavioural half: the flag map must come out of a
// word a caller can type.
func TestTheNodeReferenceIsReachable(t *testing.T) {
	host, ok := NodeDetail("host")
	if !ok || !strings.Contains(host, "A bastion is described by --jump-host") {
		t.Fatalf("the host flag map is not reachable through NodeDetail")
	}
	ext, ok := NodeDetail("ext")
	if !ok || !strings.Contains(ext, "VIA IS THE ONE FIELD") {
		t.Fatalf("the extension flag map is not reachable through NodeDetail")
	}
	if _, ok := NodeDetail("session"); ok {
		t.Error("session has no flag map; NodeDetail must not invent one")
	}
}
