package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	createExtFromDoc(t, s, "parked", `target = "internal"`, `paths = ["/srv/data"]`, `enabled = false`)

	got := termText(t, s, map[string]any{"cmd": "open ext parked", "timeout": 5})
	if !strings.Contains(got, "409") {
		t.Fatalf("a parked extension answered without a conflict:\n%s", got)
	}
	for _, want := range []string{"DISABLED", "PERSON'S ACTION", "WebUI"} {
		if !strings.Contains(got, want) {
			t.Errorf("the refusal does not say %q, so it cannot be passed on:\n%s", want, got)
		}
	}
	if strings.Contains(got, "starting extension") {
		t.Errorf("a parked extension is reported as a start failure:\n%s", got)
	}
}

// TestCallExtNameAddressesTheRunningInstance pins the stable address.
//
// `open ext` hands back a handle — session id, channel index, peer number — and all three
// change when the extension restarts. A caller that writes them down holds an address that
// expires; `call ext:<name>` re-resolves on every call, so the name is the only thing worth
// remembering.
func TestCallExtNameAddressesTheRunningInstance(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "echoer", `target = "internal"`, `command = "cat"`)

	got := termText(t, s, map[string]any{"cmd": "get ext:echoer tools", "timeout": 20})
	// THE DISCRIMINATOR IS THE UNRESOLVED PATH'S OWN SENTENCE: with no resolution `ext:echoer`
	// is taken for a session name and the reply is `Session 'ext:echoer' not found`.
	if strings.Contains(got, "Session 'ext:echoer' not found") || strings.Contains(got, "no extension named") {
		t.Fatalf("`ext:<name>` was not resolved as an address:\n%s", got)
	}

	createExtFromDoc(t, s, "shellbox", `target = "internal"`, `mode = "pty"`)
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
	createExtFromDoc(t, s, "docs", `target = "internal"`, `paths = ["/srv/data"]`)

	saved := termText(t, s, map[string]any{"cmd": "get ext docs --template", "timeout": 5})
	if !strings.Contains(saved, "paths") {
		t.Fatalf("`get ext <name> --template` is not the stored document:\n%s", saved)
	}
	live := termText(t, s, map[string]any{"cmd": "get ext:docs", "timeout": 10})
	if strings.Contains(live, "paths = ") {
		t.Errorf("`get ext:<name>` answered the stored document instead of the live instance:\n%s", live)
	}
}

// TestTheListTeachesTheAddressThatSurvives is the witness finding, pinned.
//
// `ls ext` is the page the guide calls the capability hub, and its rows used to end with the
// volatile handle — session id and peer number — as the thing to type next, while `help ext`
// says in as many words that those parts are renumbered by the reconciler. So the listing
// taught the one spelling it also told the reader not to write down; a witness run spent two
// extra turns holding a working-but-expiring address.
//
// IT TAKES AN ENDPOINT EXTENSION to see this: a `command` extension is reached through its
// channel, and its next call really is `run`. The address that goes stale is the `mcp:N` peer
// of a `url` one.
func TestTheListTeachesTheAddressThatSurvives(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		id := env["id"]
		method, _ := env["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
				"protocolVersion": "2024-11-05",
				"serverInfo":      map[string]any{"name": "mock-mcp", "version": "1.0"},
				"capabilities":    map[string]any{"tools": map[string]any{}},
			}})
		case "notifications/initialized":
			w.WriteHeader(http.StatusOK)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
				"tools": []any{map[string]any{"name": "echo_tool", "description": "echoes", "inputSchema": map[string]any{"type": "object"}}},
			}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
		}
	}))
	t.Cleanup(srv.Close)

	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "notes", `target = "internal"`, `url = "`+srv.URL+`"`)
	if got := termText(t, s, map[string]any{"cmd": "open ext notes", "timeout": 20}); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("could not mount the extension:\n%s", got)
	}

	got := termText(t, s, map[string]any{"cmd": "ls ext", "timeout": 20})
	if !strings.Contains(got, "ext:notes") {
		t.Fatalf("the listing never names the stable address:\n%s", got)
	}
	// The sentence that makes the difference usable, not merely present: the reader has to
	// know WHICH of the two spellings to keep.
	if !strings.Contains(got, "write down") {
		t.Errorf("the listing names the stable form without saying why it is the one to keep:\n%s", got)
	}
	// And the hint under the row must lead with the name rather than with the handle.
	for _, line := range strings.Split(got, "\n") {
		if !strings.Contains(line, "→") {
			continue
		}
		name, handle := strings.Index(line, "ext:notes"), strings.Index(line, "mcp:")
		if handle >= 0 && (name < 0 || handle < name) {
			t.Errorf("the hint leads with the volatile peer handle:\n%s", line)
		}
	}
	// The tool table echoes the caller's own spelling back, so the call that asked for the
	// stable form does not answer with the volatile one in its hints.
	tools := termText(t, s, map[string]any{"cmd": "get ext:notes tools", "timeout": 20})
	if !strings.Contains(tools, "ext:notes") {
		t.Errorf("`get ext:notes tools` did not echo the spelling that was used:\n%s", tools)
	}
}
