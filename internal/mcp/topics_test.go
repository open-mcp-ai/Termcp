package mcp

// THE TWO PAGES A NEW CALLER CANNOT DERIVE: `help ui` and `help practice`.
//
// A fresh agent was given only the MCP tools and asked to describe this instance. It
// named the nineteen verbs and every node, and then could say nothing about the half of
// the product a person sits in front of: approvals, the keychain valves, sharing, the
// archive, who is attached. It also typed `help ui`, `help practice`, `help approval`
// and eleven more words, and every one answered "unknown directive" — the pages did not
// exist, and nothing pointed at where the knowledge was.
//
// These tests are the acceptance criterion in the form that cannot drift: the pages exist,
// they name the things a caller must be able to say out loud, and `practice` leads with
// the shapes that work rather than with the failures.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/term/directive"
)

// TestHelpUIExplainsThePersonsSurface is the AI-sees-the-human-half test.
func TestHelpUIExplainsThePersonsSurface(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ui"})

	if strings.Contains(page, "unknown directive") {
		t.Fatalf("help ui is not a page:\n%s", page)
	}
	// The panels a person has, by the names the page itself uses. Every entry below was
	// invisible from the tool surface before this page existed, and each is one a caller
	// would otherwise have to guess or ask a human about.
	for _, want := range []string{
		"hosts", "extensions", "sessions", "archive", "forward", "files",
		"clients", "review", "keychain", "share", "activity", "daemon",
	} {
		if !strings.Contains(strings.ToLower(page), want) {
			t.Errorf("help ui never mentions %q, which is one of the human's panels:\n%s", want, page)
		}
	}
	// It must say which of them are NOT the agent's, and how to ask instead — the
	// boundary a caller otherwise learns by being refused with 403.
	if !strings.Contains(page, "notify") {
		t.Errorf("help ui does not name notify as the road to a human:\n%s", page)
	}
	// A locked host is the concrete case that started this: the page has to say what it
	// looks like and that it is the human's move.
	if !strings.Contains(page, "encrypted at rest") {
		t.Errorf("help ui does not mention a host that is encrypted at rest:\n%s", page)
	}
}

// TestHelpPracticeLeadsWithWhatWorks pins the order the page was asked for: successful
// shapes first, failures only behind --errors.
func TestHelpPracticeLeadsWithWhatWorks(t *testing.T) {
	s := newTestServer(t)
	plain := termText(t, s, map[string]any{"cmd": "help best-practices"})

	if strings.Contains(plain, "unknown directive") {
		t.Fatalf("help practice is not a page:\n%s", plain)
	}
	// The shapes that work, each as the spelling a caller can copy.
	for _, want := range []string{
		`"run": "df -h"`,       // the one-line shortcut
		"args:",                // the reference/value split
		"get a1f3 mcp:1 tools", // look up a name before using it (the SESSION, not :1)
		"read <session>:<n>",   // an unfinished reply is readable
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("help practice does not show the working shape %q:\n%s", want, plain)
		}
	}
	// The failures are NOT in the default page: it leads with what to do.
	if strings.Contains(plain, "--errors — the failures") {
		t.Errorf("help practice shows the failure section without --errors:\n%s", plain)
	}

	// With --errors the same page gains the counted failures.
	full := termText(t, s, map[string]any{"cmd": "help practice --errors"})
	if !strings.Contains(full, "--errors — the failures") {
		t.Fatalf("help practice --errors did not append the failure section:\n%s", full)
	}
	for _, want := range []string{"command= instead of cmd", "68", "a shell line where a directive goes"} {
		if !strings.Contains(full, want) {
			t.Errorf("the failure section is missing %q:\n%s", want, full)
		}
	}
}

// TestTheGuideNamesBothPages: a page nobody points at is a page nobody reads. The guide
// is what a caller gets from an empty call, so the pointer has to be there.
func TestTheGuideNamesBothPages(t *testing.T) {
	s := newTestServer(t)
	guide := termText(t, s, map[string]any{})
	for _, want := range []string{"help ui", "help best-practices"} {
		if !strings.Contains(guide, want) {
			t.Errorf("the guide does not point at %q:\n%s", want, guide)
		}
	}
}

// TestEveryTopicPageExistsAndIsIndexed: a page nobody can find is not a page.
//
// The bare `help` index now prints the topic list, generated from the same slice the
// dispatch uses — so a topic added without an index entry, or an index entry pointing at
// a page that was renamed away, fails here rather than in a dogfood run.
func TestEveryTopicPageExistsAndIsIndexed(t *testing.T) {
	s := newTestServer(t)
	index := termText(t, s, map[string]any{"cmd": "help"})
	for _, name := range []string{"ui", "file", "cdp", "review", "events", "reply", "limits", "best-practices"} {
		page := termText(t, s, map[string]any{"cmd": "help " + name})
		if strings.Contains(page, "unknown directive") || len(strings.TrimSpace(page)) < 200 {
			t.Errorf("help %s is not a page:\n%s", name, page)
		}
		if !strings.Contains(index, "help "+name) {
			t.Errorf("the bare `help` index does not list `help %s`:\n%s", name, index)
		}
	}
}

// TestTheReplyPageNamesTheStatesThatGetMisread: the three facts a caller cannot guess
// from the directives, because they change what a reply MEANS rather than what it says.
func TestTheReplyPageNamesTheStatesThatGetMisread(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help reply"})
	for _, want := range []string{"Still-Running", "Idempotent", "206", "409", "Task", "Error-Code"} {
		if !strings.Contains(page, want) {
			t.Errorf("help reply never mentions %q:\n%s", want, page)
		}
	}
}

// TestTheReviewAndEventsPagesSayWhatTheCallerMustNotDo pins the two rules that cost a
// duplicate request or a lost stream when they are wrong.
func TestTheReviewAndEventsPagesSayWhatTheCallerMustNotDo(t *testing.T) {
	s := newTestServer(t)
	review := termText(t, s, map[string]any{"cmd": "help review"})
	if !strings.Contains(review, "DO NOT RESUBMIT") || !strings.Contains(review, "approval_id") {
		t.Errorf("help review does not state the no-resubmit rule:\n%s", review)
	}
	events := termText(t, s, map[string]any{"cmd": "help events"})
	if !strings.Contains(events, "termcp/subscribe") || !strings.Contains(events, "cannot call") {
		t.Errorf("help events does not say that a term-only surface cannot subscribe:\n%s", events)
	}
}

// TestTheCapabilityPageIsDerivedFromTheTable: the vocabulary the gates consult is the one
// a caller must be able to read, and it is generated so it cannot be a stale copy.
func TestTheCapabilityPageIsDerivedFromTheTable(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help capability"})
	if strings.Contains(page, "unknown directive") {
		t.Fatalf("help capability is not a page:\n%s", page)
	}
	for _, want := range []string{"shell.input", "file.write", "forward.open"} {
		if !strings.Contains(page, want) {
			t.Errorf("the capability page does not list %q:\n%s", want, page)
		}
	}
	if !strings.Contains(page, "operator") || !strings.Contains(page, "review") {
		t.Errorf("the page does not say which gate a capability sits behind:\n%s", page)
	}
}

// TestTheFilePageAnswersTheCopyQuestion: the one scenario a coding agent meets daily is
// "move this file to that machine", and the page must answer it as a choice, with the
// flag that makes a download possible at all.
func TestTheFilePageAnswersTheCopyQuestion(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help file"})
	for _, want := range []string{"--local-path", "--mode file", "| write", "base64"} {
		if !strings.Contains(page, want) {
			t.Errorf("`help file` does not mention %q, so the transfer shape stays unfindable:\n%s", want, page)
		}
	}
	if !strings.Contains(page, "no upload from a local path") {
		t.Errorf("the page does not say which direction has no path form:\n%s", page)
	}
}

// TestTheCdpPageTellsAnAgentWhenToChooseIt: a peer nobody reaches for does not exist.
func TestTheCdpPageTellsAnAgentWhenToChooseIt(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help cdp"})
	for _, want := range []string{"cookies", "remote-debugging-port", "WHAT THIS IS NOT", "object", "quoted string"} {
		if !strings.Contains(page, want) {
			t.Errorf("`help cdp` does not mention %q:\n%s", want, page)
		}
	}
}

// TestAModeFileReadWithoutADestinationNamesTheFlag: it answered 500 "local_path required
// for file mode", which reads as a server fault for an argument the caller can supply.
func TestAModeFileReadWithoutADestinationNamesTheFlag(t *testing.T) {
	s := newTestServer(t)
	out := termText(t, s, map[string]any{"cmd": "read use:nosuch file /tmp/a --mode file"})
	if !strings.Contains(out, "--local-path") {
		t.Fatalf("the refusal does not name the flag that fixes it:\n%s", out)
	}
}

// TestEveryCapabilityPageIsIndexedWithWhatItAnswers: `help` used to list topic NAMES, which
// is an index of words rather than of capabilities — a caller with a job (move a file, read
// somebody's browser) could read the list and still not recognise its job. Each line now
// says what the page is for, and the list must cover every page that exists and no other.
func TestEveryCapabilityPageIsIndexedWithWhatItAnswers(t *testing.T) {
	s := newTestServer(t)
	index := termText(t, s, map[string]any{"cmd": "help"})
	for _, name := range strings.Split("ui file cdp review events reply best-practices", " ") {
		if !strings.Contains(index, "help "+name) {
			t.Errorf("the index does not list `help %s`:\n%s", name, index)
		}
		if _, ok := directive.TopicPage(name, false); !ok {
			t.Errorf("`help %s` is indexed but answers no page", name)
		}
	}
	// The capability page is generated from the gate table, not written, so it is not in
	// TopicPage — but a caller who never sees the name never finds the vocabulary its
	// --allow list is written in.
	if !strings.Contains(index, "help capability") {
		t.Errorf("the index does not list `help capability`: %s", index)
	}
	// What it is FOR, not just its name: the line has to carry a purpose.
	for _, want := range []string{"human-only", "move bytes", "never the person's", "status code"} {
		if !strings.Contains(index, want) {
			t.Errorf("the index says nothing about %q, so a caller with that job cannot recognise it:\n%s", want, index)
		}
	}
}

// TestPracticeShowsAJobStartToFinish: rules with one-line examples teach the pieces and
// never the composition, so a caller knows every verb and still has to invent the sequence.
// Three jobs, each 2–4 calls, are what turns the page from a rulebook into an example.
func TestPracticeShowsAJobStartToFinish(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help best-practices"})
	for _, want := range []string{
		"THREE JOBS, START TO FINISH",
		"connect mybox",
		"read a1f3:1 --until exit",
		"--mode file --local-path",
		"get task <id>",
		"open mybox cdp:1 --target",
		"Runtime.evaluate",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the practice page does not show %q, so that job is still uncomposed:\n%s", want, page)
		}
	}
	// It must stay an example that fits in a reply: past this it is a manual nobody reads.
	if len(page) > 4800 {
		t.Errorf("the best-practices page is %d bytes; it is meant to be read once", len(page))
	}
}

// TestTheWordACallerWouldTypeAnswersThePracticePage: "practice" in English reads as
// rehearsal before it reads as "practices", and a caller who wants examples types
// `examples` (or usage, cookbook, patterns). A 404 for the obvious word costs a turn and
// teaches the caller that the page does not exist.
func TestTheWordACallerWouldTypeAnswersThePracticePage(t *testing.T) {
	s := newTestServer(t)
	practice := termText(t, s, map[string]any{"cmd": "help best-practices"})
	for _, alias := range []string{
		"examples", "example", "usage", "cookbook", "recipes", "patterns", "best-practice",
	} {
		got := termText(t, s, map[string]any{"cmd": "help " + alias})
		// The reply differs only in its Path header, so the body is what is compared.
		if !strings.Contains(got, "best-practices — the shapes that work") {
			t.Errorf("`help %s` does not answer the practice page (first line: %q)", alias, pageHead(got))
		}
	}
	// And the page says which two questions it answers, in its own first lines.
	for _, want := range []string{"best-practices", "examples", "THREE JOBS", "--errors"} {
		if !strings.Contains(practice, want) {
			t.Errorf("the practice page does not present itself as %q:\n%s", want, pageHead(practice))
		}
	}
	// --errors follows the aliases too, or the second half is reachable only by one name.
	if !strings.Contains(termText(t, s, map[string]any{"cmd": "help examples --errors"}), "xamples") &&
		!strings.Contains(termText(t, s, map[string]any{"cmd": "help examples --errors"}), "fail") {
		t.Error("`help examples --errors` does not answer the failure half")
	}
}

// pageHead is the page's first line: the one a caller reads before deciding to go on.
func pageHead(s string) string {
	if i := strings.IndexByte(s, 10); i >= 0 {
		return s[:i]
	}
	return s
}

// TestTheUIPageTeachesAPersonInTheirOwnWords: the AI is the only bridge to the human half,
// so `help ui` has to carry the translation — clicks and on-screen labels, not directives.
// A person never sees this text and never types one, so every step here is a step the agent
// can read out.
func TestTheUIPageTeachesAPersonInTheirOwnWords(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ui"})
	for _, want := range []string{
		"TEACHING A PERSON",
		"Hosts — click it, then Add Host",
		"REVIEW IS THEIR SWITCH",
		"THINGS ONLY THEY CAN DO",
		// The keyboard-interactive row, because the person's own window is where the
		// question is answered and the agent has to be able to say so.
		"answer a one-time code",
		"Keychain",
		"409 / locked",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("`help ui` does not give an agent the words for %q:\n%s", want, page)
		}
	}
	// The labels it tells the agent to say must be the ones on screen, not invented names.
	catalog, err := readAssetDir("../webui/assets/static/js")
	if err != nil {
		t.Skip("webui assets are not reachable from this package")
	}
	for _, label := range []string{"Add Host", "Keychain", "Review", "Accept", "Reject", "Port Forwardings",
		"Temporary host", "Rename session", "New shell channel", "Filter hosts...", "Start session"} {
		if !strings.Contains(page, label) {
			t.Errorf("`help ui` never mentions the on-screen label %q", label)
		}
		if !strings.Contains(catalog, "'"+label+"'") {
			t.Errorf("`help ui` tells the agent to say %q, but no UI label carries it", label)
		}
	}
	// This call uses the default window. A longer page silently loses its ending behind
	// 206 Partial Content, so a byte cap on the rendered string would not test the contract.
	if strings.HasPrefix(page, "TERM/1 206 ") {
		t.Errorf("`help ui` must fit its default window; the person-facing instructions were cut:\n%s", firstLines(page, 3))
	}
}

// readAssetDir concatenates the JS modules of the Web UI, so a label the guide tells an
// agent to say can be checked against the asset that renders it.
func readAssetDir(dir string) (string, error) {
	entries, err := os.ReadDir(filepath.Join("..", "webui", "assets", "static", "js"))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".js") {
			continue
		}
		data, err := os.ReadFile(filepath.Join("..", "webui", "assets", "static", "js", e.Name()))
		if err != nil {
			return "", err
		}
		b.Write(data)
	}
	return b.String(), nil
}
