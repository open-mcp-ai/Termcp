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
	if !strings.Contains(got, "400") || !strings.Contains(got, "TERMINAL") {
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

// TestAShapeWithoutToolsSaysWhatItIsAndWhatComesNext walks four addresses that are real but
// are not tool servers.
//
// THE FAILURE IT PINS WAS 503 "is up but has no channel to call through yet", which reads as
// "wait and it will" — and for a file window, a tunnel or an expose it never will, so the
// reader waits instead of taking the step that exists. The other half is the 200: a template
// whose DEFAULT channel is a terminal accepted a `tools/call` frame and echoed it back as if
// something had happened, because only `mode = "pty"` was checked and not the channel the
// call actually landed on.
func TestAShapeWithoutToolsSaysWhatItIsAndWhatComesNext(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "skill", `target = "internal"`, `paths = ["/srv/data"]`)
	createExtFromDoc(t, s, "tunnel", `target = "internal"`,
		`[[forward]]`, `kind = "local"`, `remote_host = "127.0.0.1"`, `remote_port = 22`)
	createExtFromDoc(t, s, "ptymain", `target = "internal"`,
		`[[channel]]`, `name = "sh"`, `mode = "pty"`, `command = "bash"`, `default = true`,
		`[[channel]]`, `name = "api"`, `command = "cat"`)

	for _, tc := range []struct{ name, want, repair string }{
		{"skill", "FILE WINDOW", "read <session> file ext:skill/<path>"},
		{"tunnel", "FORWARD", "ls <session> forward"},
	} {
		got := termText(t, s, map[string]any{"cmd": "call ext:" + tc.name + " anything", "timeout": 15})
		if !strings.Contains(got, "400") || !strings.Contains(got, tc.want) {
			t.Errorf("%s was not refused by shape:\n%s", tc.name, got)
		}
		if strings.Contains(got, "has no channel to call through yet") {
			t.Errorf("%s is told to wait for a channel that will never exist:\n%s", tc.name, got)
		}
		if !strings.Contains(got, tc.repair) {
			t.Errorf("%s does not name the call that works (%q):\n%s", tc.name, tc.repair, got)
		}
	}

	// A TERMINAL DEFAULT MUST NOT SWALLOW A TOOL CALL — and the repair names the channel
	// that can take one, because this template has one.
	got := termText(t, s, map[string]any{"cmd": "call ext:ptymain anything", "timeout": 15})
	if !strings.Contains(got, "400") {
		t.Fatalf("a tool call landed on a terminal channel and was answered:\n%s", got)
	}
	if !strings.Contains(got, "open ext ptymain --channel api") {
		t.Errorf("the refusal does not name the channel that speaks tools:\n%s", got)
	}
}

// TestABareCommandStillStartsItsProcess is a defect this round found while reading the
// channel shapes, and it was not in the tool surface at all.
//
// THE v1 SPELLING IS `command` WITH NO `mode`. `EffectiveChannels` derives one channel from
// those top-level fields, and it used to stop at `inferKind` — which fills `kind` and
// nothing else. So `mode` stayed empty, `chMode` read an empty mode as "this template
// declares no shell", and the reconciler never forked the process: the extension came up
// `available` with a session, no channel, and answered every tool call with "has no channel
// to call through yet" for as long as it lived. Nothing failed, nothing retried, and the
// document looked correct.
//
// THE ASSERTION IS ON THE WORLD, not on the sentence: a `cat` channel echoes the frame it
// is sent, so a tools/list that comes back as a frame in the reply is proof the process
// exists and is reading. A `mode` of "" makes the same test pass trivially by answering
// 503, which is why the 200 matters.
func TestABareCommandStillStartsItsProcess(t *testing.T) {
	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "v1cat", `target = "internal"`, `command = "cat"`)

	got := termText(t, s, map[string]any{"cmd": "get ext:v1cat tools", "timeout": 20})
	if strings.Contains(got, "has no channel to call through yet") {
		t.Fatalf("a template that wrote a bare `command` never started its process:\n%s", got)
	}
	if !strings.Contains(got, "200") || !strings.Contains(got, "tools/list") {
		t.Fatalf("the frame did not reach the channel:\n%s", got)
	}
	// And the derived channel has a name, because a channel with no name cannot be
	// addressed by the `--channel` form that multi-channel templates already use.
	ext, err := s.extensions.Store().Load("v1cat")
	if err != nil {
		t.Fatal(err)
	}
	ch, ok := ext.ChannelNamed("")
	if !ok || ch.Name == "" || ch.Mode != "pipe" {
		t.Fatalf("the derived channel is not addressable: ok=%v name=%q mode=%q", ok, ch.Name, ch.Mode)
	}
}

// TestAnEndpointIsDialledNotForked is the other half of the same repair, and the reason
// `Normalize` could not simply be called on the derived channel: it fills `mode = "pipe"`
// for an http channel too, and a pipe means a process. The URL extension then tried to run
// the relay as a binary on the target and failed with `termcp-mcp-bridge: command not
// found` — an error that names our own internal helper, which no author can act on.
func TestAnEndpointIsDialledNotForked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		_ = json.NewDecoder(r.Body).Decode(&env)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": env["id"],
			"result": map[string]any{"tools": []any{}}})
	}))
	defer srv.Close()

	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "endpoint", `target = "internal"`, `url = "`+srv.URL+`"`)
	ext, err := s.extensions.Store().Load("endpoint")
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := ext.ChannelNamed("")
	if ch.Mode == "pipe" || ch.Mode == "pty" {
		t.Fatalf("an endpoint channel was given a shell mode %q, so it is forked instead of dialled", ch.Mode)
	}
	got := termText(t, s, map[string]any{"cmd": "open ext endpoint", "timeout": 20})
	if strings.Contains(got, "bridge") || strings.Contains(got, "command not found") {
		t.Fatalf("the endpoint was launched as a process:\n%s", got)
	}
}

// TestTheWholeWalkTakesTwoCalls is the count, pinned: from nothing installed to a tool
// result, an agent spends TWO calls, and both of them use the name.
//
// THE COUNT IS THE INTERFACE. A reader who has to open the extension, copy a handle, and
// then call it spends three turns on an address that expires; a reader who is handed the
// name in the first reply spends two, and the second one still works after a restart. The
// rows that used to break this were quiet ones: a lazy extension listed with a dash (the
// most common state on a fresh instance, so the first look taught nothing), and a tool
// table whose `->` lines echoed the resolved `mcp:N` instead of the `ext:<name>` the caller
// had just typed.
func TestTheWholeWalkTakesTwoCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		_ = json.NewDecoder(r.Body).Decode(&env)
		var res any
		switch env["method"] {
		case "initialize":
			res = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]any{"name": "n", "version": "1"},
				"capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			res = map[string]any{"tools": []any{map[string]any{"name": "list_notes", "description": "notes",
				"inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			res = map[string]any{"content": []any{map[string]any{"type": "text", "text": "alpha, beta"}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": env["id"], "result": res})
	}))
	defer srv.Close()

	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "notes", `target = "internal"`, `url = "`+srv.URL+`"`)

	// CALL 1 — the list, before anything has started. It has to name the next call, or the
	// reader has nothing to type and the count becomes a guess.
	list := termText(t, s, map[string]any{"cmd": "ls ext", "timeout": 20})
	if !strings.Contains(list, "call ext:notes") {
		t.Fatalf("the list does not hand over a call before anything is running:\n%s", list)
	}
	if strings.Contains(list, "mcp:") {
		t.Errorf("the list names a peer handle for an extension that has not started:\n%s", list)
	}

	// CALL 2 — the tool itself, by name, with no `open ext` in between.
	got := termText(t, s, map[string]any{"cmd": "call ext:notes list_notes", "timeout": 20})
	if !strings.Contains(got, "alpha, beta") {
		t.Fatalf("the second call did not reach the tool:\n%s", got)
	}

	// And the table that describes it must keep teaching the name, not the handle it
	// resolved to on the way in.
	tools := termText(t, s, map[string]any{"cmd": "get ext:notes tools", "timeout": 20})
	if !strings.Contains(tools, "get ext:notes tools list_notes") {
		t.Errorf("the tool table's expand line dropped the stable spelling:\n%s", tools)
	}
	for _, line := range strings.Split(tools, "\n") {
		if strings.Contains(line, "->") && strings.Contains(line, "mcp:") {
			t.Errorf("a hint line teaches the volatile address:\n%s", line)
		}
	}
}

// TestTheListCanAnswerWhatEachExtensionOffers is the "I was told about one tool" case.
//
// AN AGENT USUALLY WANTS ONE TOOL AND DOES NOT KNOW WHICH EXTENSION PUBLISHES IT. Asking one
// at a time costs a turn each — 6-9s of model time for 2-10ms of work — so the shape of the
// task decides the interface: one call that answers "what does each of them offer".
//
// IT STARTS THE LAZY ONES, which is why it is a flag and not the default: `ls ext` is read
// often and must stay a cheap read. The extension that cannot answer is reported in its own
// row rather than taking the listing down — the caller asked for a map, and a map with a hole
// in it is worth more than no map.
func TestTheListCanAnswerWhatEachExtensionOffers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		_ = json.NewDecoder(r.Body).Decode(&env)
		var res any
		switch env["method"] {
		case "initialize":
			res = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]any{"name": "n", "version": "1"},
				"capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			res = map[string]any{"tools": []any{
				map[string]any{"name": "list_notes", "description": "notes", "inputSchema": map[string]any{"type": "object"}},
				map[string]any{"name": "read_note", "description": "one", "inputSchema": map[string]any{"type": "object"}},
			}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": env["id"], "result": res})
	}))
	defer srv.Close()

	s := newExtensionTestServer(t)
	createExtFromDoc(t, s, "notes", `target = "internal"`, `url = "`+srv.URL+`"`)
	createExtFromDoc(t, s, "plain", `target = "internal"`, `command = "cat"`)

	// WITHOUT THE FLAG: cheap, and it names the call rather than the tools.
	plain := termText(t, s, map[string]any{"cmd": "ls ext", "timeout": 20})
	if strings.Contains(plain, "list_notes") {
		t.Errorf("the plain listing started an extension to answer a question nobody asked:\n%s", plain)
	}
	if !strings.Contains(plain, "call ext:notes <tool>") {
		t.Errorf("the plain listing does not name the call:\n%s", plain)
	}

	// WITH THE FLAG: the names, in one call, for an extension that had never run.
	got := termText(t, s, map[string]any{"cmd": "ls ext --tools", "timeout": 30})
	if !strings.Contains(got, "call ext:notes list_notes · read_note") {
		t.Fatalf("`--tools` did not answer what the extension offers:\n%s", got)
	}
	// AND IT MUST ALSO ANSWER FOR ONE THAT IS ALREADY RUNNING. Checking the flag only on the
	// not-running branch is how it first shipped doing nothing at all: a live handle took the
	// other branch and printed the generic hint.
	again := termText(t, s, map[string]any{"cmd": "ls ext --tools", "timeout": 30})
	if !strings.Contains(again, "call ext:notes list_notes · read_note") {
		t.Errorf("`--tools` stopped answering once the extension was up:\n%s", again)
	}
	// A ROW THAT CANNOT ANSWER SAYS SO IN PLACE, and does not read as if a CALL had failed:
	// nothing was called, the extension was asked what it offers.
	if !strings.Contains(got, "plain") {
		t.Fatalf("the extension that is not a tool server vanished from the listing:\n%s", got)
	}
	if !strings.Contains(got, "no tools to list:") {
		t.Errorf("a channel that is not an MCP server is not reported as such:\n%s", got)
	}
}
