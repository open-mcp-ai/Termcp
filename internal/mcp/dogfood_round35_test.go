package mcp

import (
	"strings"
	"testing"
)

// Round 35's page-vs-call contradictions, one assertion each. Every failure here
// was first observed by driving the running server and quoting both sides; the
// page is the side that was wrong unless noted. See
// docs/agents/interface-alignment.md.

// 1. `help open --all` said "open only ever acts on a session that exists", while
// `open internal --argv …` dials a new session and `open nosuchthing` resolves an
// ssh profile — the page's own CDP examples do exactly that.
func TestOpenPageDoesNotDenyThatOpenConnects(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help open --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "open only ever acts on a session that exists") {
		t.Errorf("help open --all still denies that open connects to a host:\n%s", page)
	}
	if !strings.Contains(page, "open <host>") {
		t.Errorf("help open --all does not say open <host> dials:\n%s", page)
	}
}

// 2. The ui page's extensions row said `apply|restart ext (both clear a Stop)`,
// while the same page and `help apply --all` say only a NAMED apply ext clears it.
func TestUICellSaysOnlyANamedApplyExtClearsAStop(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ui --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "apply|restart ext (both clear a Stop)") {
		t.Errorf("the extensions row still says an unnamed apply ext clears a Stop:\n%s", page)
	}
	if !strings.Contains(page, "clears a Stop") || !strings.Contains(page, "NAMED") {
		t.Errorf("the row no longer says a NAMED apply/restart clears a Stop:\n%s", page)
	}
}

// 3. The three "not implied by any shape" lists read as the whole set, while
// `help capability --all` marks 46 capabilities review- or device-gated.
func TestTheAllowListsSayTheyAreExamples(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "examples, not a boundary") {
		t.Errorf("the derived-set paragraph still reads as a closed list:\n%s", page)
	}
	if !strings.Contains(page, "examples of what a caller assumes") {
		t.Errorf("the first list still reads as the whole set:\n%s", page)
	}
	if !strings.Contains(page, "examples, not the whole set") {
		t.Errorf("the third list still reads as the whole set:\n%s", page)
	}
}

// 4. `help get --all` promised session fields called mode, age and "why it ended";
// `get <session>` prints id, name, status, ssh_config, endpoint, shell_family, os,
// created, approval, shell.
func TestGetPageNamesTheSessionFieldsActuallyPrinted(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help get --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "status, endpoint, mode, age, and why it ended") {
		t.Errorf("help get --all still promises mode/age/why-it-ended:\n%s", page)
	}
	if !strings.Contains(page, "ssh_config") || !strings.Contains(page, "created") {
		t.Errorf("help get --all no longer names the fields get <session> prints:\n%s", page)
	}
}

// 5. `help span` defined the byte range as "where the COMMAND began and ended" for
// every span, while an input span arrives zero-width (514-514); and it named the
// HTTP entrance `i` while run/read call the same entrance Typed-By: api.
func TestSpanPageCoversZeroWidthInputSpansAndTheApiName(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help span --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "zero-width") {
		t.Errorf("help span does not say an input span is zero-width:\n%s", page)
	}
	if !strings.Contains(page, "Typed-By: api") {
		t.Errorf("help span does not tie `i` to the Typed-By: api header:\n%s", page)
	}
}

// 6. `--link-path` was declared on `create`, accepted, and silently dropped — a 200
// with a symlink the caller did not describe.
func TestCreateRefusesLinkPathByName(t *testing.T) {
	s := newTestServer(t)
	h := openPty(t, s)
	defer termText(t, s, map[string]any{"cmd": "close " + h})

	out := termText(t, s, map[string]any{"cmd": "create " + h + " file /tmp/round35-p2 --link-path /tmp/round35-p3"})
	if !statusLineIs(out, "400") {
		t.Errorf("--link-path was not refused:\n%s", out)
	}
	if !strings.Contains(out, "--target") {
		t.Errorf("the refusal does not name --target as the flag that says what it points at:\n%s", out)
	}
	page := termText(t, s, map[string]any{"cmd": "help create --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "--link-path IS NOT A FLAG HERE") {
		t.Errorf("help create --all does not say --link-path is refused:\n%s", page)
	}
}

// 7. `help best-practices` said "a1f3:1 resolves to it too" with no boundary:
// `ls a1f3:1` refuses and asks for the session.
func TestPracticePageNamesWhereAChannelHandleIsRefused(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help best-practices --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "`ls` refuses it") {
		t.Errorf("the peer-addressing paragraph does not say ls refuses a channel handle:\n%s", page)
	}
}
