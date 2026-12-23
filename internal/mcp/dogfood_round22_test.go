package mcp

import (
	"strings"
	"testing"
)

// Dogfood round 22 produced six disagreements between a page and a call. Each test
// reads the rendered text the way the caller does.

// 1. `close task nosuch` answered 404 `invalid_argument` while `get task nosuch`
// answered `task_not_found`, and `help reply` promises a 404's Error-Code names the
// collection that was searched.
func TestAMissingTaskIsTaskNotFoundOnBothVerbs(t *testing.T) {
	s := newTestServer(t)
	for _, cmd := range []string{"get task nosuch", "close task nosuch"} {
		out := termText(t, s, map[string]any{"cmd": cmd})
		if v, _ := headerValue(t, out, "Error-Code"); v != CodeTaskNotFound {
			t.Errorf("`%s` Error-Code = %q, want %q:\n%s", cmd, v, CodeTaskNotFound, out)
		}
	}
}

// 2. `--all` widened exactly one node and was accepted-and-ignored on every other:
// `get host internal --all` and `get <s>:1 --all` returned the plain reply while
// `help ls` states the principle that a verb refuses a flag that changes nothing.
func TestGetRefusesAllOnTheNodesItDoesNotWiden(t *testing.T) {
	s := newTestServer(t)
	h := openPipe(t, s, "echo hi")
	sess, _, _ := strings.Cut(h, ":")
	for _, cmd := range []string{"get host internal --all", "get " + sess + " --all", "get " + h + " --all"} {
		out := termText(t, s, map[string]any{"cmd": cmd})
		if !statusLineIs(out, "400") {
			t.Errorf("`%s` accepted --all:\n%s", cmd, out)
			continue
		}
		if v, _ := headerValue(t, out, "Error-Code"); v != CodeInvalidArgument {
			t.Errorf("`%s` Error-Code = %q, want invalid_argument", cmd, v)
		}
		if !strings.Contains(out, "get ext <name> --all") {
			t.Errorf("`%s` does not name the one node --all belongs to:\n%s", cmd, out)
		}
	}
	// `get ext <name> --all` is the one form that keeps the flag.
	if out := termText(t, s, map[string]any{"cmd": "get ext nosuchext --all"}); strings.Contains(out, "widens one node") {
		t.Errorf("get ext refused --all, which is the node it belongs to:\n%s", out)
	}
}

// 3. The price a page quotes names a call that delivers it: `help open` quoted 21596
// bytes for `help open --all`, and that call came back 206 with 13404 withheld,
// because the default window is 8192/200 and the sentence named neither.
func TestThePagePriceNamesTheWindowThatDeliversIt(t *testing.T) {
	s := newTestServer(t)
	for _, verb := range []string{"open", "ext", "read"} {
		win := map[string]any{"bytes_limit": 32768, "lines_limit": 100000}
		summary := termText(t, s, map[string]any{"cmd": "help " + verb, "bytes_limit": 32768, "lines_limit": 100000})
		if !strings.Contains(summary, "bytes_limit=") || !strings.Contains(summary, "lines_limit=") {
			t.Errorf("`help %s` quotes a page without the window that delivers it:\n%s", verb, tailLines(summary, 6))
			continue
		}
		// The numbers the summary names are the ones the cut reply's own advice prints,
		// so the two sentences cannot disagree about how big the page is.
		full := termText(t, s, map[string]any{"cmd": "help " + verb + " --all", "bytes_limit": win["bytes_limit"], "lines_limit": win["lines_limit"]})
		body := full[strings.Index(full, "\n\n")+2:]
		wantBytes := "bytes_limit=" + itoa(len(body))
		wantLines := "lines_limit=" + itoa(strings.Count(body, "\n"))
		if !strings.Contains(summary, wantBytes) {
			t.Errorf("`help %s` does not name %s, the size `--all` returns (%d):\n%s", verb, wantBytes, len(body), tailLines(summary, 6))
		}
		if !strings.Contains(summary, wantLines) {
			t.Errorf("`help %s` does not name %s, the line count `--all` returns:\n%s", verb, wantLines, tailLines(summary, 6))
		}
	}
}

// 4. An out-of-range channel had one code and two sentences: `get s:9` said "no
// channel 9 on s; it has :1" and `read s:9` said "shell index 9 out of range
// (session "s" has 1 shell(s))". Two agents quoting the same absence could not
// reconcile them.
func TestAnOutOfRangeChannelHasOneSentenceOnEveryVerb(t *testing.T) {
	s := newTestServer(t)
	h := openPipe(t, s, "echo hi")
	sess, _, _ := strings.Cut(h, ":")
	get := termText(t, s, map[string]any{"cmd": "get " + sess + ":9"})
	read := termText(t, s, map[string]any{"cmd": "read " + sess + ":9"})
	body := func(text string) string {
		if i := strings.Index(text, "\n\n"); i >= 0 {
			return strings.TrimSpace(text[i+2:])
		}
		return strings.TrimSpace(text)
	}
	if body(get) != body(read) {
		t.Errorf("get and read describe the same missing channel differently:\nget:  %s\nread: %s", body(get), body(read))
	}
	if !strings.Contains(body(get), "out of range") {
		t.Errorf("the sentence lost 'out of range', which is what a caller searches for:\n%s", body(get))
	}
}

// 5. The stray-word refusal recast the stray word as a file path: `read s file /tmp/x
// --offset 0 extra` advised `read <session> file extra`, so following it literally
// asked for a file named `extra`.
func TestAStrayWordIsNotRecastAsAPath(t *testing.T) {
	s := newTestServer(t)
	h := openPipe(t, s, "echo hi")
	sess, _, _ := strings.Cut(h, ":")
	out := termText(t, s, map[string]any{"cmd": "read " + sess + " file /tmp/x --offset 0 extra"})
	if !statusLineIs(out, "400") {
		t.Fatalf("the stray word was accepted:\n%s", out)
	}
	if strings.Contains(out, "file extra") {
		t.Errorf("the advice recasts the stray word as a file path:\n%s", out)
	}
	if !strings.Contains(out, "ONE CALL STILL TAKES SEVERAL FILES") {
		t.Errorf("the several-files advice is gone:\n%s", out)
	}
	// A word that IS spelled like a path is still quoted as the second file: the
	// advice is only wrong when the word could not be one.
	dir := t.TempDir()
	second := dir + "/b.txt"
	both := termText(t, s, map[string]any{"cmd": "get " + sess + " file " + dir + "/a.txt " + second})
	if !strings.Contains(both, second) {
		t.Errorf("a path-shaped second path is no longer quoted:\n%s", both)
	}
}

// 6. `help nosuchpage` answered "unknown directive: nosuchpage" — the caller asked
// help, which also answers nodes, tool arguments and topic pages, so the word was
// reported as the wrong kind of word entirely.
func TestHelpOnAWordItHasNoPageForSaysWhichLayerItLookedIn(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{"cmd": "help nosuchpage"})
	if !strings.Contains(out, "unknown directive: nosuchpage") {
		t.Errorf("the word is no longer named, and two tests pin that body:\n%s", out)
	}
	if v, _ := headerValue(t, out, "Error-Code"); v != "unknown_directive" {
		t.Errorf("Error-Code = %q, want unknown_directive", v)
	}
	if !strings.Contains(out, "nodes, tool arguments and topic pages") {
		t.Errorf("the reply still reads as though only verbs were searched:\n%s", out)
	}
}

// tailLines is the last n lines of a reply, for the failures that need to show the
// sentence the caller would have read.
func tailLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
