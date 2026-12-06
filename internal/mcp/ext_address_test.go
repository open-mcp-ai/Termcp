package mcp

import (
	"strings"
	"testing"
)

// TestADisabledExtensionIsRefusedNotAnswered is the one thing a model needs in order to ASK A
// PERSON: the reply has to say that enabling is somebody else's action.
//
// It used to answer 200 with `status: disabled` and no handle. 200 says something happened,
// so a caller looks for the handle it did not get — it guesses the handle is in the notes, or
// that the name is wrong, and spends turns on both. Nothing about the state is wrong that a
// retry could fix: `enabled` is a key in config.toml, so turning it on is a write that has to
// survive a restart, which means a person.
func TestADisabledExtensionIsRefusedNotAnswered(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "parked", "target = \"internal\"", "paths = [\"/srv/data\"]", "enabled = false")

	got := termText(t, s, map[string]any{"cmd": "open ext parked", "timeout": 5})
	if !strings.Contains(got, "409") {
		t.Fatalf("a parked extension answered without a conflict:\n%s", got)
	}
	// The three facts a caller can relay, in the words of the refusal.
	for _, want := range []string{"DISABLED", "PERSON'S ACTION", "WebUI"} {
		if !strings.Contains(got, want) {
			t.Errorf("the refusal does not say %q, so it cannot be passed on:\n%s", want, got)
		}
	}
	// And it must not read as a failure of the server: `starting ... : ...` is what a broken
	// command prints, and the repair is different.
	if strings.Contains(got, "starting extension") {
		t.Errorf("a parked extension is reported as a start failure:\n%s", got)
	}
}

// TestCallExtNameAddressesTheRunningInstance pins the stable address.
//
// `open ext` hands back a handle — a session id, a channel index and a peer number — and all
// three change when the extension restarts. A caller that writes them down holds an address
// that expires; `call ext:<name>` re-resolves on every call, so the name is the only thing
// worth remembering. The assertion here is that the name reaches the same tool surface
// WITHOUT the caller ever seeing a handle.
func TestCallExtNameAddressesTheRunningInstance(t *testing.T) {
	s := newExtensionTestServer(t)
	// A stdio MCP server on this machine, declared the way a document declares one.
	createExtFromDoc(t, s, "echoer", "target = \"internal\"", "command = \"cat\"")

	got := termText(t, s, map[string]any{"cmd": "get ext:echoer tools", "timeout": 20})
	// THE DISCRIMINATOR IS THE UNRESOLVED PATH'S OWN SENTENCE: with no resolution `ext:echoer`
	// is taken for a session name and the reply is `Session 'ext:echoer' not found`. A reply
	// that is about the extension instead proves the address was translated.
	if strings.Contains(got, "Session 'ext:echoer' not found") || strings.Contains(got, "no extension named") {
		t.Fatalf("`ext:<name>` was not resolved as an address:\n%s", got)
	}
	// A pty extension has a terminal and no tool surface; saying so is the difference between
	// a caller that re-reads the page and one that keeps calling a tool that cannot exist.
	createExtFromDoc(t, s, "shellbox", "target = \"internal\"", "mode = \"pty\"")
	got = termText(t, s, map[string]any{"cmd": "call ext:shellbox anything", "timeout": 10})
	if !strings.Contains(got, "400") || !strings.Contains(got, "pty") {
		t.Fatalf("calling tools on a pty extension was not refused by name:\n%s", got)
	}
	if !strings.Contains(got, "open ext shellbox") {
		t.Errorf("the refusal does not name the spelling that works:\n%s", got)
	}
}

// TestSaveAndLiveAreTwoSpellings keeps `ext <name>` and `ext:<name>` apart, because one
// character cannot be the difference between "the file" and "the process" without a sentence
// that says so.
func TestSaveAndLiveAreTwoSpellings(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "docs", "target = \"internal\"", "paths = [\"/srv/data\"]")

	// The space form is the SAVED extension: the document, whatever its status.
	saved := termText(t, s, map[string]any{"cmd": "get ext docs --template", "timeout": 5})
	if !strings.Contains(saved, "paths") {
		t.Fatalf("`get ext <name> --template` is not the stored document:\n%s", saved)
	}
	// The colon form is the RUNNING one: a live address, or an explanation of why there is
	// none. It must not answer with the file, or a caller that wanted tools gets prose.
	live := termText(t, s, map[string]any{"cmd": "get ext:docs", "timeout": 10})
	if strings.Contains(live, "paths = ") {
		t.Errorf("`get ext:<name>` answered the stored document instead of the live instance:\n%s", live)
	}
}
