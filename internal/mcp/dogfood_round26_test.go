package mcp

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/pkg/api"
)

// Dogfood round 26: six sentences the calls contradicted. Each test asks the call.

// 1. `write … file <path> --op stat` answered 200 with a stat and `--op sha256` with a
// hash, while `help write --all` says the two verbs split the one vocabulary and a word
// from the other list "is refused by name". The shared group table let a read word
// through `write` and the caller believed a write happened.
func TestWriteRefusesTheReadOpsByName(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)
	for _, op := range []string{"stat", "realpath", "readlink", "getwd", "urls", "sha256"} {
		got := termText(t, s, map[string]any{"cmd": "write " + sid + " file . --op " + op, "timeout": 15})
		if !statusLineIs(got, "400") {
			t.Errorf("`write --op %s` was accepted:\n%s", op, got)
			continue
		}
		if !strings.Contains(got, "only reads") || !strings.Contains(got, "get <session> file <path> --op "+op) {
			t.Errorf("`write --op %s` does not name the verb that owns it:\n%s", op, got)
		}
		if strings.Contains(got, "does not know") {
			t.Errorf("`write --op %s` is called unknown, though the table holds it:\n%s", op, got)
		}
	}
	// The write words are untouched, and an unknown word still gets the list.
	if got := termText(t, s, map[string]any{"cmd": "get " + sid + " file . --op stat", "timeout": 15}); statusLineIs(got, "400") {
		t.Errorf("`get --op stat` stopped working:\n%s", got)
	}
	got := termText(t, s, map[string]any{"cmd": "write " + sid + " file . --op bogus", "timeout": 15})
	if !strings.Contains(got, "does not know") || !strings.Contains(got, "chmod, chown, chtimes, truncate, statvfs or replace") {
		t.Errorf("the unknown-op list no longer names the write words:\n%s", got)
	}
	if strings.Contains(got, "stat, realpath, readlink") {
		t.Errorf("the unknown-op list still offers the read words write refuses:\n%s", got)
	}
}

// 2. `help best-practices` tied Still-Running to 204, while a live `run` returned 200
// with Still-Running: true. The header names unfinished work; the code only says whether
// the window had bytes.
func TestPracticeDoesNotTieStillRunningTo204(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help best-practices", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "Still-Running: true (204)") {
		t.Errorf("the practice page still ties Still-Running to 204:\n%s", page)
	}
	if !strings.Contains(page, "Still-Running: true") {
		t.Errorf("the practice page stopped mentioning Still-Running")
	}
	if !strings.Contains(page, "204 with no output yet") || !strings.Contains(page, "200 with") {
		t.Errorf("the practice page does not say both codes carry it:\n%s", page)
	}
	if len(page) > 4800 {
		t.Errorf("the best-practices page is %d bytes; it is meant to be read once", len(page))
	}
}

// 3. `help open`'s flag table called --all "the full template", while `help open --all`
// says the reference is NOT the template and that `get ext <name> --template` has those
// bytes. An agent would fetch the wrong thing and think it held config.toml.
func TestHelpOpenAllSaysReferenceNotTemplate(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help open", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "return the full template") {
		t.Errorf("help open still calls --all the template:\n%s", page)
	}
	if !strings.Contains(page, "not the template") || !strings.Contains(page, "get ext <name> --template") {
		t.Errorf("help open's --all row does not say the template is elsewhere:\n%s", page)
	}
	big := termText(t, s, map[string]any{"cmd": "help open --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(big, "Neither is the template itself") {
		t.Errorf("help open --all lost the sentence that separates the two:\n%s", tailLines(big, 6))
	}
}

// 4. `help ext --all` said "those five are the SHAPES" and then listed at least-one
// capability as "command, url, paths, forward, or mode = pty" — while the check that
// refuses an empty document also accepts expose and channel, and the same page derives an
// allow set for expose. An author of an expose-only template could not tell.
func TestHelpExtListsExposeAndChannelAsCapabilities(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "Those five are the SHAPES, not the whole schema") {
		t.Errorf("the five-shape sentence is gone")
	}
	if !strings.Contains(page, "AT LEAST ONE CAPABILITY IS REQUIRED: command, url, paths, forward, expose, channel, or") {
		t.Errorf("the required-capability list still omits expose and channel:\n%s", page)
	}
	if !strings.Contains(page, "explicitly specify at least one of command, url, paths, forward, expose, channel, or mode = \"pty\"") {
		t.Errorf("the quoted refusal is not the one the server prints:\n%s", page)
	}
	compact := termText(t, s, map[string]any{"cmd": "help ext", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(compact, "command, url, paths, forward, expose,") {
		t.Errorf("help ext's compact rule still omits expose and channel:\n%s", compact)
	}
}

// 5. A host name that three sessions share answered `ls internal cdp` and
// `get internal mcp:1 tools` with "no running session named internal ... `connect internal`
// makes one" — advice that starts a fourth session the caller did not want — while plain
// `ls internal` listed the three. The resolver's own ambiguity refusal names the ids and
// was being overwritten by a sentence written for the zero case.
func TestAnAmbiguousHostNameIsNotToldToConnectAgain(t *testing.T) {
	s := newTestServer(t)
	first := createTestSession(t, s, api.ModePipe)
	second := createTestSession(t, s, api.ModePipe)

	for _, cmd := range []string{"ls internal cdp", "get internal mcp:1 tools"} {
		got := termText(t, s, map[string]any{"cmd": cmd, "timeout": 10})
		if strings.Contains(got, "no running session named internal") {
			t.Errorf("%q says no session is running, while two are:\n%s", cmd, got)
		}
		if !strings.Contains(got, "are named") && !strings.Contains(got, "ambiguous") {
			t.Errorf("%q does not say the name is ambiguous:\n%s", cmd, got)
		}
		if !strings.Contains(got, first) || !strings.Contains(got, second) {
			t.Errorf("%q does not name the sessions to choose between:\n%s", cmd, got)
		}
	}
	// A host with no live link keeps the sentence that ends in `connect`.
	if got := termText(t, s, map[string]any{"cmd": "ls nosuchhost cdp", "timeout": 10}); !strings.Contains(got, "connect nosuchhost") {
		t.Errorf("a host with nothing running no longer says how to start one:\n%s", got)
	}
}
