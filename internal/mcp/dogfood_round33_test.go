package mcp

import (
	"strings"
	"testing"
)

// Round 33's page-vs-call contradictions, one assertion each. See
// docs/agents/interface-alignment.md: a page that says something a call
// contradicts is the defect, and the fix is not complete until the same usage
// stops confusing a fresh reader.

// 1. The dead-peer 404 told a caller who wrote `get a1f3:1 mcp:1 tools` to run
// `ls a1f3:1`, which lists that CHANNEL — not where peer addresses live.
func TestDeadPeerHintNamesTheSessionNotTheChannelHandle(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	sess := h[:strings.Index(h, ":")]

	out := termText(t, s, map[string]any{"cmd": "get " + h + " mcp:9 tools"})
	if !strings.Contains(out, "`ls "+sess+"`") {
		t.Errorf("the hint does not name the session to list:\n%s", out)
	}
	if strings.Contains(out, "ls "+h+"`") {
		t.Errorf("the hint lists the channel handle, which holds no peer addresses:\n%s", out)
	}
}

// 2. The --all footer said "this verb has no flag table" three lines under a
// `Flags:` line that IS one.
func TestNoTableFooterDoesNotDenyTheFlagsLine(t *testing.T) {
	s := newTestServer(t)
	for _, page := range []string{"help ls --all", "help key --all"} {
		out := termText(t, s, map[string]any{"cmd": page, "bytes_limit": 32768, "lines_limit": 100000})
		if strings.Contains(out, "has no flag table") {
			t.Errorf("%s: the footer denies the Flags: line above it:\n%s", page, tailLines(out, 3))
		}
		// Either wording is fine as long as it names what --all skipped: a verb with no
		// --all of its own says "no per-flag table", and one that HAS --all (ls) says
		// which of the two --all the caller typed.
		if !strings.Contains(out, "no per-flag table") && !strings.Contains(out, "the VERB's flag") {
			t.Errorf("%s: the footer no longer says what --all actually skipped:\n%s", page, tailLines(out, 3))
		}
	}
}

// 3. The 204 Error-Code row said a closed channel carries child_exit. A closed
// channel that exited 0 carries NONE, like a live silent success.
func TestClosedChannelAtExitZeroCarriesNoErrorCode(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "exited non-zero, or its channel is closed") {
		t.Errorf("the 204 row still claims a closed channel always carries an Error-Code:\n%s", page)
	}
	if !strings.Contains(page, "exited NON-ZERO") {
		t.Errorf("the 204 row no longer says the Error-Code tracks a non-zero exit:\n%s", page)
	}
}

// 4. `help ui`'s extensions row named four status words and no Stop; the panel
// table and `help ext` are the whole inventory.
func TestHelpUINamesTheWholeExtensionStatusVocabulary(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ui --all", "bytes_limit": 32768, "lines_limit": 100000})
	for _, want := range []string{"available/", "idle/probing/unavailable/disabled", "Stop a running one", "clears a"} {
		if !strings.Contains(page, want) {
			t.Errorf("help ui --all does not say %q:\n%s", want, page)
		}
	}
}

// 5. The derived allow set was stated three ways; the middle one dropped
// session.info's siblings and named 3 of the 6 capabilities no shape implies.
func TestEveryStatementOfTheDerivedAllowSetAgrees(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	for _, want := range []string{
		"shell.reader.register",
		"session.info",
		"file.rename",
		"shell.resize",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("help ext --all never names %q in a derived-allow statement", want)
		}
	}
}

// 6. `help write --all`'s "whole vocabulary" omitted create's link, and the
// file page omitted replace.
func TestOpVocabularyNamesLinkAndReplace(t *testing.T) {
	s := newTestServer(t)
	write := termText(t, s, map[string]any{"cmd": "help write --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(write, "--op link") {
		t.Errorf("help write --all calls its list the whole vocabulary and omits create's link:\n%s", write)
	}
	if !strings.Contains(write, "statvfs, replace") {
		t.Errorf("help write --all omits replace from the write list:\n%s", write)
	}
	file := termText(t, s, map[string]any{"cmd": "help file --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(file, "truncate|statvfs|replace") {
		t.Errorf("help file --all omits replace from the named ops:\n%s", file)
	}
}

// The round-34 batch.
func TestRound34PagesAgreeWithCalls(t *testing.T) {
	s := newTestServer(t)
	ext := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(ext, "fill the document's holes") {
		t.Errorf("help ext still says --values fills the document's holes:\n%s", ext)
	}
	if !strings.Contains(ext, "answer its holes in config.local.toml") {
		t.Errorf("help ext no longer names the file --values writes")
	}
	rev := termText(t, s, map[string]any{"cmd": "help review --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(rev, "Everything else — reads, listings, session.info — is") {
		t.Errorf("help review still calls everything outside the list operator:\n%s", rev)
	}
	if !strings.Contains(rev, "`device`") {
		t.Errorf("help review does not name the device gate:\n%s", rev)
	}
	ls := termText(t, s, map[string]any{"cmd": "help ls --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(ls, "--all changed nothing here") {
		t.Errorf("help ls --all claims the verb's own flag changed nothing:\n%s", tailLines(ls, 3))
	}
	if !strings.Contains(ls, "is the VERB's flag") {
		t.Errorf("help ls --all does not say which --all it means:\n%s", tailLines(ls, 3))
	}
	// A word another verb owns must name that verb.
	bad := termText(t, s, map[string]any{"cmd": "write internal file /x --op link"})
	if !strings.Contains(bad, "create") {
		t.Errorf("the write --op link refusal does not point at create:\n%s", bad)
	}
	if strings.Contains(bad, "the same vocabulary `get --op`") {
		t.Errorf("the refusal still claims write and get share one vocabulary:\n%s", bad)
	}
}

// A single character is a key — the refusal and `help input` promised it, and
// KeyBytes refused it (round 34).
func TestASingleCharacterIsAKey(t *testing.T) {
	s := newTestServer(t)
	if !strings.Contains(termText(t, s, map[string]any{"cmd": "help key", "bytes_limit": 32768, "lines_limit": 100000}), "SINGLE character") {
		t.Errorf("help key still does not list a single character")
	}
}
