package mcp

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/term/directive"
)

// Round 36's page-vs-call contradictions, one assertion each. Every failure here
// was first observed by driving the running server and quoting both sides; the
// page is the side that was wrong unless noted. See
// docs/agents/interface-alignment.md.

// 1. `help stdio` answered 400 unknown_directive although `help mcp`, `help call`
// and `help ext` all use "stdio" for the stdio MCP server / pipe form.
func TestStdioAnswersTheMcpPage(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{"cmd": "help stdio"})
	if strings.Contains(got, "unknown directive") {
		t.Fatalf("`help stdio` is still refused:\n%s", got)
	}
	if !strings.Contains(got, "stdio") || !strings.Contains(got, "MCP") {
		t.Errorf("`help stdio` does not answer the page that explains stdio:\n%s", firstLines(got, 6))
	}
}

// 2. `help daemon` answered the ui page while the page itself never said the
// human-only words are aliases of it — the Path header named `help daemon` and
// the body opened `ui — …`.
func TestTheUiPageSaysTheHumanOnlyWordsLandOnIt(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help daemon", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "also answers help daemon") {
		t.Errorf("help daemon answers the ui page without saying it is the alias:\n%s", firstLines(page, 5))
	}
}

// 3. `get use:<host> file` answered without the `use_host: true` marker the get
// page promises, and `help use` never said the pooled session appears only after
// a `run use:<host>` — so a file call that dials the transport leaves `ls
// use:<host>` answering 404 with no page explaining why.
func TestAUseHostGetwdCarriesTheUseHostMarker(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{"cmd": "get use:internal file . --op getwd", "timeout": 20})
	if !statusLineIs(got, "200") {
		t.Fatalf("getwd over the pooled transport did not answer 200:\n%s", got)
	}
	if !strings.Contains(got, "use_host") {
		t.Errorf("the getwd reply over a use: host carries no use_host marker:\n%s", got)
	}
}

func TestUsePageSaysWhenThePoolSessionExists(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help use", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "run use:<host>` HAS MADE IT") && !strings.Contains(page, "ONLY ONCE") {
		t.Errorf("help use does not say that a file call leaves no pooled session:\n%s", page)
	}
}

// 4. `help ext --all` quoted its own size as "ABOUT 27 KB … lines_limit 2000"
// while the generated note on the short page says 30041 bytes / 438 lines.
func TestHelpExtPageNoLongerQuotesItsOwnSizeWrong(t *testing.T) {
	s := newExtensionTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "ABOUT 27 KB") || strings.Contains(page, "lines_limit 2000") {
		t.Errorf("help ext --all still quotes its own size and line count wrong:\n%s", page)
	}
}

// 5. `total_bytes_limit`'s schema text said "Default 32768 (under 32768)" — a
// value described as under itself.
func TestTotalBytesLimitDoesNotDescribeItsDefaultAsUnderItself(t *testing.T) {
	decl, ok := termArgDeclFor("total_bytes_limit")
	if !ok {
		t.Fatal("no declaration for total_bytes_limit")
	}
	if strings.Contains(decl.Desc, "(under ") {
		t.Errorf("total_bytes_limit is still described against the value it defaults to: %s", decl.Desc)
	}
	if !strings.Contains(decl.DocNote, "stay under") {
		t.Errorf("total_bytes_limit no longer says it is the size to stay under: %s", decl.DocNote)
	}
}

// 6. `get version` answers 404 session_not_found while `help version` is the only
// spelling; the page never said so.
func TestTheVersionPageSaysGetVersionIsNotASpelling(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help version"})
	if !strings.Contains(page, "get version") || !strings.Contains(page, "session_not_found") {
		t.Errorf("help version does not say `get version` is not a spelling:\n%s", page)
	}
}

// 7. `ls`'s usage line omitted `ls <session> cdp[:N]` that the same page's prose
// documents.
func TestLsUsageLineNamesTheCdpSubListings(t *testing.T) {
	op, ok := directive.Lookup("ls")
	if !ok {
		t.Fatal("no ls declaration")
	}
	if !strings.Contains(op.Usage, "cdp") {
		t.Errorf("the ls usage line still omits the cdp sub-listings: %s", op.Usage)
	}
}

// Round 37 (a second fresh-eyes pass on the fixed build).

// 8. `help mcp` tells the caller to read the number from `ls <session> mcp`, and
// `help ls` had no such form in its grammar line or its prose.
func TestLsPageNamesTheMcpAndJrpcSubListings(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ls --all", "bytes_limit": 32768, "lines_limit": 100000})
	for _, want := range []string{"ls a1f3 mcp", "ls a1f3 jrpc", "mcp|jrpc[:N]"} {
		if !strings.Contains(page, want) {
			t.Errorf("help ls does not name %q, so the listing the mcp page sends you to has no page:\n%s", want, page)
		}
	}
}

// 9. `help host --all` promised a "file shape below" that was on no page at all.
func TestHelpCreatePrintsTheHostFileShape(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help create --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "connections.jump") || !strings.Contains(page, "kind = \"remote\"") {
		t.Errorf("help create --all does not print the host file shape, so the page that names it points at nothing:\n%s", page)
	}
}

// 10. `help alias` and `help task` were verb lists with no prose: the grammar uses
// both words and neither said what it is.
func TestAliasAndTaskNodesSayWhatTheyAre(t *testing.T) {
	s := newTestServer(t)
	for name, want := range map[string]string{"alias": "SAVED WORD", "task": "receipt"} {
		page := termText(t, s, map[string]any{"cmd": "help " + name})
		if !strings.Contains(page, want) {
			t.Errorf("`help %s` is a bare verb list; it never says what a %s is:\n%s", name, name, page)
		}
	}
}

// 11. `help review` had a doubled quote around the notify page name.
func TestReviewPageHasNoDoubledQuote(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help review"})
	if strings.Contains(page, "''") {
		t.Errorf("help review still carries a doubled quote:\n%s", page)
	}
}
