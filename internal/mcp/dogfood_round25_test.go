package mcp

import (
	"strings"
	"testing"
)

// Dogfood round 25: three sentences the calls contradicted. Each test asks the call
// and reads the rendered text.

// 1. `read … file <path> --grep a extra` diagnosed a stray word that "nothing would
// use", then advised quoting the value — and quoted `--grep "a b"`, a value the caller
// never typed. Quoting `"a extra"` IS the other reading, so the advice has to show that
// spelling and not a different one.
func TestStrayWordAdviceQuotesTheCallersOwnWords(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	sid := strings.Split(h, ":")[0]

	got := termText(t, s, map[string]any{"cmd": "read " + sid + " file /tmp/x --grep a extra", "timeout": 10})
	if !statusLineIs(got, "400") {
		t.Fatalf("the stray word was accepted:\n%s", got)
	}
	if !strings.Contains(got, "is a separate word after it") {
		t.Errorf("the diagnosis is gone:\n%s", got)
	}
	if !strings.Contains(got, `--grep "a extra"`) {
		t.Errorf("the advice quotes words the caller did not type:\n%s", got)
	}
	if strings.Contains(got, `--grep "a b"`) {
		t.Errorf("the advice still shows the placeholder `a b`:\n%s", got)
	}
	// The domain-flag case keeps its refusal shape: no quote advice at all for --tail.
	dom := termText(t, s, map[string]any{"cmd": "read " + sid + " file /tmp/x --tail 5 extra", "timeout": 10})
	if !statusLineIs(dom, "400") || strings.Contains(dom, "Quote a value that contains a space") {
		t.Errorf("--tail (a domain flag) must not be told to quote:\n%s", dom)
	}
}

// 2. `help reply --all` promised the parser fills in an Example on a parser refusal;
// a `file`-form refusal carries none (its verb example is a channel read). The page now
// says either header can be absent, and names that case.
func TestHelpReplySaysAParserRefusalCanCarryNoExample(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "EITHER CAN BE ABSENT") {
		t.Errorf("the Usage/Example entry still promises both headers unconditionally:\n%s", firstLines(page, 120))
	}

	// And the call it describes: a file-form refusal carries Usage but no Example.
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})
	sid := strings.Split(h, ":")[0]
	got := termText(t, s, map[string]any{"cmd": "read " + sid + " file /tmp/x --grep a extra", "timeout": 10})
	if statusLineIs(got, "400") && strings.Contains(got, "\nExample: ") {
		t.Errorf("a file-form parser refusal now prints a channel Example:\n%s", got)
	}
}

// 3. `get host internal --format bogus --op bogus --full --limit 1 --offset 1 --length 1`
// answered 200 six times with the identical body. Each of the six is read by one kind of
// node; on any other it is refused by name.
func TestGetRefusesAFilesFlagOnANode(t *testing.T) {
	s := newTestServer(t)
	for _, flag := range []string{
		"--format bogus", "--op bogus", "--full", "--limit 1", "--offset 1", "--length 1",
	} {
		got := termText(t, s, map[string]any{"cmd": "get host internal " + flag, "timeout": 10})
		if !statusLineIs(got, "400") {
			t.Errorf("`get host internal %s` was accepted:\n%s", flag, got)
			continue
		}
		if !strings.Contains(got, "is read by") || !strings.Contains(got, "refused rather than dropped") {
			t.Errorf("`%s`: the refusal does not name the flag's owner:\n%s", flag, got)
		}
	}
	// The nodes that DO read them are untouched: the cdp shot still takes --full.
	if got := termText(t, s, map[string]any{"cmd": "get host internal --all", "timeout": 10}); !statusLineIs(got, "400") {
		t.Errorf("`--all` on a host stopped being refused:\n%s", got)
	}
}

// 4. `read <s> file <dir> --mode hex` answered 200 with a directory listing, dropping
// the mode. A directory has no bytes to hex.
func TestHexModeOnADirectoryIsRefused(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)
	got := termText(t, s, map[string]any{"cmd": "read " + sid + " file . --mode hex", "timeout": 15})
	if !statusLineIs(got, "400") {
		t.Errorf("--mode hex on a directory answered a listing:\n%s", got)
	}
	// The plain read is still the listing.
	plain := termText(t, s, map[string]any{"cmd": "read " + sid + " file .", "timeout": 15})
	if statusLineIs(plain, "400") || !strings.Contains(plain, "(directory)") {
		t.Errorf("a plain read of a directory stopped being a listing:\n%s", plain)
	}
}

// 5. The compact `help ext` derived-capability paragraph named "the reader pair" — not a
// capability id — and omitted expose, channels, file.delete and shell.resize, which the
// expanded page has.
func TestHelpExtNamesTheDerivedSetWithoutShortWords(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "the reader pair") {
		t.Errorf("help ext still says \"the reader pair\" instead of the two ids")
	}
	for _, want := range []string{"shell.reader.register", "shell.reader.unregister", "expose", "file.delete", "shell.resize"} {
		if !strings.Contains(page, want) {
			t.Errorf("help ext does not name %q in the derived set", want)
		}
	}
}

// 6. `help ext --all` claimed the no-capability rule's refusal "is the only place the
// rule used to be written down" while the same page states the rule twice.
func TestHelpExtNoCapabilityRuleIsNotCalledTheOnlyPlace(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "the only place the rule used to be written down") {
		t.Errorf("help ext --all still says the refusal is the only place the rule was written")
	}
	if !strings.Contains(page, "extension declares no capability") {
		t.Errorf("the refusal text a caller will see is gone from the page")
	}
}

// 7. `help open --all` called `get ext <name> --all` "the same document" as the template,
// while `help get --all` called it the whole reference. The template bytes are
// `--template`; a caller piping the reference into `edit --template` writes non-TOML.
func TestHelpOpenDoesNotCallTheReferenceTheTemplate(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help open --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "get ext <name> --template") {
		t.Errorf("help open --all does not name --template as the bytes:\n%s", firstLines(page, 80))
	}
}

// 8. `help read` never showed `--mode hex` in its Usage line though the call works.
func TestReadUsageNamesModeHex(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help read --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "read <session> file <path> --mode hex") {
		t.Errorf("help read --all still omits the --mode hex shape from its Usage line")
	}
}
