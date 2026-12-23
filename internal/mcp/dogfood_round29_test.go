package mcp

import (
	"strings"
	"testing"
)

// Dogfood round 29: a zero-byte pipe reply that the page said would carry a Hint, a pool
// session named three incompatible ways, and a REST route the page named but no
// spelling reached. Each test asks the page or the call, not the source.

// 1. `help run --all` said both "an empty reply says so in a Hint instead of
// Still-Running" and "Still-Running ... bytes were arriving, or none had arrived yet",
// while a silent pipe one-shot answered 204 + Still-Running: true. The Hint rule is a
// pty's; a pipe's zero-byte window is its process still running.
func TestRunPageScopesTheEmptyReplyRuleToAPty(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help run --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "\nAN EMPTY REPLY DOES NOT CLAIM") {
		t.Errorf("help run --all still states the empty-reply rule without scoping it to a pty:\n%s", page)
	}
	if !strings.Contains(page, "ON A PTY, AN EMPTY REPLY DOES NOT CLAIM") {
		t.Errorf("help run --all lost the pty empty-reply rule:\n%s", page)
	}
	if !strings.Contains(page, "Still-Running: true on a pipe") {
		t.Errorf("help run --all does not say what a zero-byte pipe reply carries:\n%s", page)
	}
	// Nothing printed is not an ending: the wait runs to the call's timeout, for a pipe too.
	if !strings.Contains(page, "No byte yet\nis NOT an ending") && !strings.Contains(page, "No byte yet is NOT an ending") {
		t.Errorf("help run --all does not say that zero bytes waits the window:\n%s", page)
	}
}

// 2. The pooled session was named three incompatible ways across the guide, `help run`
// and `help use`, and `ls` prints no display-name column — `get` does.
func TestPooledSessionNamingAgreesAcrossPages(t *testing.T) {
	s := newTestServer(t)
	guide := termText(t, s, map[string]any{"cmd": "", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(guide, "labelled by the host") {
		t.Errorf("the first-run page still says the pooled session is labelled by the host:\n%s", guide)
	}
	if !strings.Contains(guide, "name: use:<host>") {
		t.Errorf("the first-run page does not say where the pool session's name is printed:\n%s", guide)
	}
	for _, cmd := range []string{"help run --all", "help use --all"} {
		page := termText(t, s, map[string]any{"cmd": cmd, "bytes_limit": 32768, "lines_limit": 100000})
		if strings.Contains(page, "DISPLAY NAME") || strings.Contains(page, "display name is") {
			t.Errorf("%s still calls it a display name, which ls does not print:\n%s", cmd, page)
		}
		if !strings.Contains(page, "use:<host>") || !(strings.Contains(page, "profile column is the host") || strings.Contains(page, "3rd column is the host")) {
			t.Errorf("%s does not say which column is the host and that the name is use:<host>:\n%s", cmd, page)
		}
	}
}

// 3. `help ui --all` named `GET /api.md` and no spelling that reaches it — `GET` is not a
// directive, and `read use:internal file /api.md` is a 404.
func TestUiPageNamesASpellingThatReachesApiMd(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ui --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(page, "It is an\nHTTP route, not a directive") && !strings.Contains(page, "HTTP route, not a directive") {
		t.Errorf("help ui --all still offers GET /api.md as if it were a directive:\n%s", page)
	}
	if !strings.Contains(page, "run use:internal $1") || !strings.Contains(page, "curl") {
		t.Errorf("help ui --all does not say how to fetch /api.md:\n%s", page)
	}
}

// 4. `help ext --all` called a disabled extension "parked by its author" while the same
// page says the person's switch writes state.toml, and the ui page's extensions row
// never named that switch.
func TestHelpExtSaysDisabledIsThisInstallationsSwitch(t *testing.T) {
	s := newExtensionTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help ext --all", "bytes_limit": 32768, "lines_limit": 100000})
	if strings.Contains(page, "parked by its\nauthor") || strings.Contains(page, "disabled is parked by its author") {
		t.Errorf("help ext --all still says disabled is parked by the author:\n%s", page)
	}
	if !strings.Contains(page, "Enable/Disable switch") {
		t.Errorf("help ext --all does not name the switch that turns an extension off:\n%s", page)
	}
	ui := termText(t, s, map[string]any{"cmd": "help ui --all", "bytes_limit": 32768, "lines_limit": 100000})
	if !strings.Contains(ui, "Enable/Disable") {
		t.Errorf("help ui --all's extensions row does not name the switch:\n%s", firstLines(ui, 120))
	}
}

// 5. `help read --all` argued with rules it no longer has ("the old ... refusal", "it
// was not always").
func TestReadPageDoesNotArgueWithARetiredRule(t *testing.T) {
	s := newTestServer(t)
	page := termText(t, s, map[string]any{"cmd": "help read --all", "bytes_limit": 32768, "lines_limit": 100000})
	for _, bad := range []string{`the old "is a directory" refusal`, "the old channel-wide", "it was not always"} {
		if strings.Contains(page, bad) {
			t.Errorf("help read --all still carries the retired wording %q", bad)
		}
	}
}
