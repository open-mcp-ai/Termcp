package mcp

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/pkg/api"
)

// Dogfood round 28: a pooled one-shot that came back at 179 ms while the page said a
// pipe returns at process exit, a hint recommending an address that answers 400, and an
// ext page arguing with a field path it had just declared deleted. Each test asks the
// call or the page, not the source.

// 1. The page said the pooled session is "labelled by the host" and that it carries the
// "(no live channel …)" note; the record says `name: use:internal`, and the peer 404's
// own Hint sends the caller to `ls use:internal` — which answered 400 with 24 ids,
// because the pool gives every host's session exactly that display name.
func TestPooledSessionIsAddressedByItsLocatorNotResolvedByName(t *testing.T) {
	s := newTestServer(t)
	// Two sessions named after the same profile: `ls internal` is the ambiguity refusal,
	// and `ls use:<host>` must not be, because it is a locator rather than a display name.
	first := createTestSession(t, s, api.ModePipe)
	second := createTestSession(t, s, api.ModePipe)
	if got := termText(t, s, map[string]any{"cmd": "ls internal", "timeout": 10}); !strings.Contains(got, first) || !strings.Contains(got, second) {
		t.Fatalf("the profile name is no longer the ambiguity refusal:\n%s", got)
	}
	got := termText(t, s, map[string]any{"cmd": "ls use:internal", "timeout": 10})
	if strings.Contains(got, "sessions are named") {
		t.Errorf("`ls use:<host>` still resolves a display name and refuses the pool:\n%s", got)
	}
	if !strings.Contains(got, "no session") {
		t.Errorf("with no pooled session, `ls use:internal` is not a plain not-found:\n%s", got)
	}
}

// 2. `ls use:internal` was recommended by the peer 404's Hint; the pages describing the
// pooled session repeated the claim that `ls` labels it by the host.
func TestHelpUseDescribesThePooledSessionsOwnName(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help use --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "labelled by the host") {
		t.Errorf("help use still says the pool session is labelled by the host:\n%s", page)
	}
	for _, want := range []string{"use:<host>", "ls use:<host>"} {
		if !strings.Contains(page, want) {
			t.Errorf("help use does not name %q as the pooled session's own name", want)
		}
	}
	run := termText(t, s, map[string]any{"cmd": "help run --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(run, "labelled by the host") {
		t.Errorf("help run --all still says the pooled session is labelled by the host:\n%s", run)
	}
}

// 3. A pipe's ending was described as the process exit alone ("run returns as soon as it
// happens", "the call returns the moment it exits"), while the observed call returned in
// 179 ms with Still-Running: true — it ended on the quiet window, which the page
// attributed only to a resident shell.
func TestRunPageGivesAPipeBothEndings(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help run --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "so its exit is observed and run returns as soon as it happens") {
		t.Errorf("help run --all still says a pipe returns only at process exit:\n%s", page)
	}
	if strings.Contains(page, "so the call returns the moment it exits") {
		t.Errorf("help run --all still says the shortcut returns the moment the process exits:\n%s", page)
	}
	for _, want := range []string{"Whichever comes first", "a tenth of a second"} {
		if !strings.Contains(page, want) {
			t.Errorf("help run --all does not name both pipe endings (%q missing)", want)
		}
	}
}

// 4. `open <session> --all` was refused with the verb's own channel example — an address
// for a word the refusal had just said does not belong on a session.
func TestOpenAllRefusalShowsAnAllExample(t *testing.T) {
	s := newTestServer(t)
	sid, _ := startTestSession(t, s)
	got := termText(t, s, map[string]any{"cmd": "open " + sid + " --all --argv echo hi", "timeout": 15})
	if !statusLineIs(got, "400") {
		t.Fatalf("open <session> --all was accepted:\n%s", got)
	}
	if !strings.Contains(got, "Example: open ext ") {
		t.Errorf("the refusal's example is not an --all form:\n%s", got)
	}
	// The one-line flag summary must carry the position too, not only "open ext:".
	open := termText(t, s, map[string]any{"cmd": "help open", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(open, "after the extension name") {
		t.Errorf("help open's --all row does not say where the word goes:\n%s", firstLines(open, 120))
	}
}

// 5. `help get --all` listed six per-node flags in one flat table and never said that a
// flag is checked before the address resolves — so a 404 about `cdp:1@abc` was the only
// evidence a tab address had accepted `--limit 5`.
func TestHelpGetSaysFlagsAreCheckedBeforeTheAddress(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help get --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "A FLAG IS CHECKED BEFORE THE ADDRESS IS RESOLVED") {
		t.Errorf("help get --all does not say which check comes first:\n%s", page)
	}
	for _, want := range []string{"--limit            get <session> cdp:N@<tab>", "--template         get ext <name> --template"} {
		if !strings.Contains(page, want) {
			t.Errorf("help get --all does not say which node reads %q", want)
		}
	}
}

// 6. `help ext --all` declared the field flags deleted and then described a surviving
// "FIELD path (edit ext <name> --values, or the panel's own toggle) rewrites the file
// from its values" — while the same page says the toggle writes state.toml.
func TestHelpExtDoesNotDescribeADeletedFieldPath(t *testing.T) {
	s := newExtensionTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	for _, bad := range []string{
		"the panel's own toggle) rewrites the file from its values",
		"here any more",
		"used to be written back out through the struct",
	} {
		if strings.Contains(page, bad) {
			t.Errorf("help ext --all still carries the retired wording %q:\n%s", bad, page)
		}
	}
}

// 7. The statvfs workaround named only the channel form, on a page whose subject was the
// pooled target — where there is no channel yet.
func TestWritePageNamesThePooledRunFormForStatvfs(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help write --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "run use:<host> $1") {
		t.Errorf("help write --all's statvfs workaround does not name the pooled form:\n%s", page)
	}
}

// 8. `help ui --all` said `/api.md` is "the REST surface behind it" without saying it is
// the whole of it — the review queue and the keychain routes are behind no directive.
func TestUiPageSaysApiMdIsTheWholeRestSurface(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ui --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "the WHOLE REST surface behind it") {
		t.Errorf("help ui --all does not say /api.md covers the panels no directive reaches:\n%s", firstLines(page, 120))
	}
}
