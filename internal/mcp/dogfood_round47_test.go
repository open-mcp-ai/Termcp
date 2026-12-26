package mcp

import (
	"strings"
	"testing"
)

// ROUND 15. Three accidents in the code (W4, W5, W7) plus M3 (a flag `ls` accepts and
// never reads), and eleven sentences that said more than the behaviour gives (W1, W2,
// W3, W6, M1, M2, M4, M5, M6, M7). One pin each.

// W1 — the guide promised `get` prints `name: use:<host>` "in any state"; with two
// retained records it is the 400 that names their ids.
func TestTheGuideSaysWhenGetUseHostIsThe400(t *testing.T) {
	s := newTestServer(t)
	body := termGuideBody(t, s)
	if strings.Contains(body, "in any state") {
		t.Errorf("the guide still promises `in any state`:\n%s", body)
	}
	if !strings.Contains(body, "several retained = the 400 naming ids") {
		t.Errorf("the guide does not say what several retained records answer:\n%s", body)
	}
	if n := len(body); n > 8192 {
		t.Errorf("the guide body is %d bytes, over the 8192-byte window", n)
	}
}

// W2 — `ls host` prints local/ssh while `get host` prints kind: internal/remote; the
// columns note names both vocabularies so a reader does not treat them as one.
func TestTheLsColumnsNoteNamesBothKindVocabularies(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "ls")
	for _, want := range []string{"local/ssh", "internal/remote"} {
		if !strings.Contains(page, want) {
			t.Errorf("help ls --all does not name %q in the host-row column note:\n%s", want, page)
		}
	}
	// Both vocabularies are what the code prints today: the pin is on the pair.
	listing := termText(t, s, map[string]any{"cmd": "ls host"})
	if !strings.Contains(listing, "\tlocal\t") {
		t.Errorf("ls host no longer prints local for the internal profile:\n%s", listing)
	}
	rec := termText(t, s, map[string]any{"cmd": "get host internal"})
	if !strings.Contains(rec, "kind: internal") {
		t.Errorf("get host internal no longer prints kind: internal:\n%s", rec)
	}
}

// W3 — `get host internal` reports port: 0 and dial_timeout: 0, outside the ranges the
// page gives; the page now says what the zeros mean.
func TestTheHostPageSaysWhatAZeroPortMeans(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "host")
	if !strings.Contains(page, "MEAN NOT WRITTEN") {
		t.Errorf("help host --all does not explain port: 0 / dial_timeout: 0:\n%s", page)
	}
	for _, want := range []string{"port: 0", "dial_timeout: 0"} {
		if !strings.Contains(page, want) {
			t.Errorf("help host --all does not name %q as the zero form", want)
		}
	}
}

// W4 — a directory stat over a pooled host dropped `use_host: true` (the file stat
// prints it), though `help get` promises the pooled stat carries it.
func TestADirectoryStatOverUseHostCarriesTheMarker(t *testing.T) {
	s := newTestServer(t)
	got := termText(t, s, map[string]any{"cmd": "get use:internal file .", "timeout": 20})
	if statusCode(t, got) >= 400 {
		t.Skipf("no pooled transport in this environment:\n%s", got)
	}
	if !strings.Contains(got, "(directory") {
		t.Skipf("not a directory stat here:\n%s", got)
	}
	if !strings.Contains(got, "use_host: true") {
		t.Errorf("a directory stat over use:<host> has no use_host marker:\n%s", got)
	}
}

// W5 — the guide's own `ls` block counted the learn_mode usage lines as lines of the
// listing ("11 more line(s)") while a plain `ls` has two.
func TestTheGuideCountsTheListingNotItsOwnTeaching(t *testing.T) {
	s := newTestServer(t)
	// Enough live rows that the 128-byte block must cut.
	for i := 0; i < 4; i++ {
		startTestSession(t, s)
	}
	plain := termText(t, s, map[string]any{"cmd": ""})
	learned := termText(t, s, map[string]any{"cmd": "", "learn_mode": true})
	const want = "more line(s) of this instance's `ls` did not fit: call `ls`"
	if !strings.Contains(plain, want) {
		t.Errorf("the guide does not print the plain count:\n%s", plain)
	}
	tail := func(s string) string {
		i := strings.Index(s, "running now (from ls):")
		if i < 0 {
			return ""
		}
		return s[i:]
	}
	if tail(learned) != tail(plain) {
		t.Errorf("learn_mode changed the guide's own ls block:\nlearned:\n%s\nplain:\n%s", tail(learned), tail(plain))
	}
}

// W6 — `help best-practices --errors` quoted a refusal no build emits once `command`
// became an alias for `cmd`.
func TestTheErrorsPageDatesItsCommandQuote(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help best-practices --errors", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "measured\n    before the alias") && !strings.Contains(page, "measured before the alias") {
		t.Errorf("the errors page does not date the command= quote:\n%s", page)
	}
	if strings.Contains(page, `Refused with "unknown argument command; term takes cmd, …". `+"`command`") {
		t.Errorf("the errors page still quotes the refusal as current:\n%s", page)
	}
}

// W7 — `cmd: ""` together with `run` was refused as "two command lines", though an
// empty cmd is documented as the guide, never an error.
func TestAnEmptyCmdDoesNotCompeteWithRun(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)
	got := termText(t, s, map[string]any{"cmd": "", "run": "echo hi", "session": sid, "dry_run": true})
	if statusLineIs(got, "400") {
		t.Errorf("an empty cmd beside run was refused as two command lines:\n%s", got)
	}
	if !strings.Contains(got, "Expanded: echo hi") {
		t.Errorf("an empty cmd beside run did not preview the line:\n%s", got)
	}
	// A cmd that IS a line still competes.
	real := termText(t, s, map[string]any{"cmd": "ls", "run": "echo hi"})
	if !strings.Contains(real, "two different command lines") {
		t.Errorf("a real cmd beside run stopped being refused:\n%s", real)
	}
}

// M1 — two retained use:<host> records differ only by created and channels; the use page
// now says so.
func TestTheUsePageSaysHowToCompareRetainedRecords(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "use")
	if !strings.Contains(page, "nothing marks the newest") {
		t.Errorf("help use --all does not say how to tell retained records apart:\n%s", page)
	}
	if !strings.Contains(page, "created") {
		t.Errorf("help use --all does not name created as the field to compare")
	}
}

// M2 — the Count header rides a `rm --dead --dry-run` DISPATCHED by the verb; the tool's
// `dry_run:true` stops before dispatch and never shows it.
func TestTheReplyPageSaysDryRunNeverShowsCount(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "never Count") {
		t.Errorf("help reply does not say dry_run:true never shows Count:\n%s", page)
	}
}

// M3 — `--all` is declared on the ls verb and read by three shapes; `ls host --all`,
// `ls alias --all` and `ls task --all` were accepted and changed nothing.
func TestAllIsRefusedWhereLsDoesNotReadIt(t *testing.T) {
	s := newTestServer(t)
	for _, cmd := range []string{"ls host --all", "ls alias --all", "ls task --all"} {
		got := termText(t, s, map[string]any{"cmd": cmd})
		if !statusLineIs(got, "400") {
			t.Errorf("%q is not refused:\n%s", cmd, got)
		}
		if !strings.Contains(got, "`--all` is read by `ls`, `ls <session>` and `ls ext`") {
			t.Errorf("%q refusal does not name the shapes that read --all:\n%s", cmd, got)
		}
		pre := termText(t, s, map[string]any{"cmd": cmd, "dry_run": true})
		if !strings.Contains(pre, "Verdict: invalid") {
			t.Errorf("the dry run of %q is not invalid:\n%s", cmd, pre)
		}
	}
	// The three shapes that read it still take it.
	for _, cmd := range []string{"ls --all", "ls ext --all"} {
		if got := termText(t, s, map[string]any{"cmd": cmd}); statusLineIs(got, "400") {
			t.Errorf("%q lost --all:\n%s", cmd, got)
		}
	}
	sid, _ := startTestSession(t, s)
	if got := termText(t, s, map[string]any{"cmd": "ls " + sid + " --all"}); statusLineIs(got, "400") {
		t.Errorf("ls <session> --all is refused:\n%s", got)
	}
}

// M4 — `get <session>` and `get <channel>` print fields no page named.
func TestTheGetPageNamesTheExtraRecordFields(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "get")
	for _, want := range []string{"exit_reason", "bytes"} {
		if !strings.Contains(page, want) {
			t.Errorf("help get --all does not name %q:\n%s", want, page)
		}
	}
}

// M5 — the help index read "(help daemon | … | language answer too:" as if `answer`
// were a page word.
func TestTheHelpIndexDoesNotOfferAnswerAsAPage(t *testing.T) {
	s := newTestServer(t)
	index := termText(t, s, map[string]any{"cmd": "help", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(index, "language answer too") {
		t.Errorf("the help index still reads as if `answer` were a page word:\n%s", index)
	}
	if got := termText(t, s, map[string]any{"cmd": "help answer"}); !strings.Contains(got, "unknown_directive") {
		t.Errorf("help answer is no longer refused, so the sentence changed meaning:\n%s", got)
	}
}

// M6 — `help file` promised `Path-Adapted:` as the line a refusal ends with, while a
// drive-less Windows path is not adapted and its 404 carries no line.
func TestTheFilePageSaysWhichPathIsNotAdapted(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "file")
	if !strings.Contains(page, "SPELLING WAS ADAPTED") {
		t.Errorf("help file --all does not qualify when Path-Adapted appears:\n%s", page)
	}
	if !strings.Contains(page, "no drive letter is not") {
		t.Errorf("help file --all does not say a drive-less path is not adapted")
	}
}

// M7 — `--op urls` is in the `get … file` op enum but refused on `use:<host>`.
func TestTheGetPageSaysOpUrlsIsRefusedOnAHost(t *testing.T) {
	s := newTestServer(t)
	page := helpPageText(t, s, "get")
	if !strings.Contains(page, "`--op urls` IS REFUSED") {
		t.Errorf("help get --all does not say --op urls is refused on a host target:\n%s", page)
	}
	got := termText(t, s, map[string]any{"cmd": "get use:internal file . --op urls", "timeout": 10})
	if !statusLineIs(got, "400") {
		t.Errorf("--op urls on use:<host> is no longer refused:\n%s", got)
	}
}
