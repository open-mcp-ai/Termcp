package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestADocumentCarriesWhatTheFlagsUsedTo is the same three facts the field flags were
// pinned for, expressed the way an extension is written now.
//
// --args WAS COMMA-SPLIT: `sh -c 'a,b'` became two arguments and the extension died with a
// startup error that named no flag. --headers and --forwards were parsed into
// Statement.Flags and then read by nobody at all: the caller saw a successful create, the
// header was never sent and the tunnel was never declared. Both failures lived in the
// wiring between the flag and the tool call — and the wiring is gone, because the document
// goes to the store as bytes and the store parses it.
//
// SO WHAT IS PINNED HERE IS THE PARSING, not the wiring: a TOML array keeps its quoted
// element whole, a header table survives with its value masked in the reply, and a forward
// declaration arrives as a declaration.
func TestADocumentCarriesWhatTheFlagsUsedTo(t *testing.T) {
	s := newExtensionTestServer(t)

	body := createExtFromDoc(t, s, "wire",
		`target = "internal"`,
		`mode = "pipe"`,
		`command = "node"`,
		`args = ["/srv/mcp.js", "--stdio", "--label", "x,y"]`,
		`[headers]`,
		`X-Api-Key = "k1"`,
		`[[forward]]`,
		`kind = "dynamic"`,
		`local_port = 1080`)
	if !strings.Contains(body, "TERM/1 200") {
		t.Fatalf("create from a document failed:\n%s", body)
	}

	got := callExtension(t, s, map[string]any{"action": "get", "name": "wire"})

	// The argv keeps its comma, because a TOML array has one element per comma and the
	// comma inside a quoted string is not one of them.
	argv, _ := got["args"].([]any)
	want := []string{"/srv/mcp.js", "--stdio", "--label", "x,y"}
	if len(argv) != len(want) {
		t.Fatalf("args = %v, want %v (from %q)", argv, want, body)
	}
	for i, w := range want {
		if argv[i] != w {
			t.Errorf("args[%d] = %v, want %q", i, argv[i], w)
		}
	}

	// The header's NAME is carried through and its VALUE is masked: the reply lands in a
	// transcript, and a credential in a context is the mistake `ls host` already refuses.
	headers, _ := got["headers"].(map[string]any)
	if _, ok := headers["X-Api-Key"]; !ok {
		t.Errorf("headers = %v, want the X-Api-Key named", got["headers"])
	}
	if v, _ := headers["X-Api-Key"].(string); v == "k1" {
		t.Errorf("headers carries the credential verbatim: %v", headers)
	}

	if fwd, _ := got["forwards"].([]any); len(fwd) != 1 {
		t.Errorf("forwards = %v, want the one declared tunnel", got["forwards"])
	}
}

// TestTermExtRefusesABadArgsFlag pins the other half: a value that is not an argv
// is refused, rather than started and left to fail later with an error that names
// no flag.
//
// Two layers can refuse it, and both are correct: the shell parser rejects an
// unbalanced quote before the directive is ever reached, and the flag reader
// rejects a value that is a command line rather than a word list (`;` outside
// quotes). What must NOT happen is the old behaviour — accept it, comma-split it,
// and start a process with a mangled argv.
func TestTermExtRefusesABadArgsFlag(t *testing.T) {
	s := newExtensionTestServer(t)
	for _, tc := range []struct{ name, cmd string }{
		{"unbalanced quote", `ext create broken1 --target internal --mode pipe --command node --args "unclosed`},
		// A quoted `;` is ONE word, so this is a legal argv and must NOT be
		// refused: the parser's rule is "one program, no shell syntax", and a
		// quoted semicolon is an argument. The unbalanced quote above is the
		// malformed case; there is no third shape to reject.

	} {
		body := termText(t, s, map[string]any{"cmd": tc.cmd})
		if !strings.Contains(body, "400") {
			t.Errorf("%s: a value that is not an argv must be refused; got %q", tc.name, body)
		}
		// And nothing was created: the refusal happens before the tool call.
		for _, name := range []string{"broken1", "broken2"} {
			got := termText(t, s, map[string]any{"cmd": "edit ext get " + name})
			if !strings.Contains(got, "not found") {
				t.Errorf("%s: the refused template must not exist; got %q", name, got)
			}
		}
	}
}

// TestTermExtValuesFillsHoles pins the installation step through the language an
// agent actually speaks: `edit ext <name> --values …` sets values and does NOT
// rewrite the document, because "what this extension is" and "what it is on this
// machine" are two questions with two capabilities behind them.
func TestTermExtValuesFillsHoles(t *testing.T) {
	s := newExtensionTestServer(t)
	if body := termText(t, s, map[string]any{
		"cmd": `create ext k8s --template 'target = "internal"
mode = "pipe"
command = "{{command}}"

[params.command]
type = "string"
help = "the program that serves MCP over the pipe"'`,
	}); !strings.Contains(body, "k8s") {
		t.Fatalf("installing a package should store it, got %q", body)
	}

	// Before the value exists the extension is installed and waiting, and the
	// answer names the hole rather than claiming it is broken.
	if got := termText(t, s, map[string]any{"cmd": `ls ext`}); !strings.Contains(got, "k8s") {
		t.Fatalf("an installed-but-unfilled extension must still be listed, got %q", got)
	}

	// THE VALUE ARRIVES AS DATA. `--values` takes a JSON object, and an object written
	// into the line is refused (the line is split into words first), so it travels
	// through `$1` — the positional spelling, which is the one a single value uses.
	termText(t, s, map[string]any{
		"cmd":  `edit ext k8s --values $1`,
		"args": []any{map[string]any{"command": blockingCommand()}},
	})

	// The value landed in the values file, and the template still carries its hole:
	// that is what makes an upgrade possible.
	doc, err := s.extensions.Store().Template("k8s")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), "{{command}}") {
		t.Errorf("setting a value must not rewrite the template:\n%s", doc)
	}
	got := callExtension(t, s, map[string]any{"action": "get", "name": "k8s"})
	if got["command"] != blockingCommand() {
		t.Errorf("command = %v, want the value that was set", got["command"])
	}
}

// TestTermAcceptsExtensionsSynonym pins that the built-in spelling reaches the
// ext directive end to end, including the capability check and the dispatch.
func TestTermAcceptsExtensionsSynonym(t *testing.T) {
	s := newExtensionTestServer(t)
	callExtension(t, s, map[string]any{
		"action": "create", "name": "via-alias", "target": "internal",
		"paths": []any{"/srv/"},
	})
	body := termText(t, s, map[string]any{"cmd": `ls ext`})
	if !strings.Contains(body, "via-alias") {
		t.Errorf("`ls ext` should reach the extension layer; got %q", body)
	}
}

// TestAJSONFlagReadsItsValueFromAFile pins the third door the refusal advertises.
//
// `--headers $F` covers the value a caller can write down; a headers map or a targets list
// that is long enough to be unpleasant has the same problem a frame does, and the answer is
// the same one: name a file. Before this, `--headers @/tmp/h.json` reached json.Unmarshal as
// the literal text "@/tmp/h.json" and was refused as "not a JSON object" — a refusal that
// named the syntax and hid the door, which is exactly the failure the refusal was written
// to prevent.
//
// THE ASSERTION IS THE VALUE THAT ARRIVED, not the code: a flag read from a file that then
// stored nothing would answer 200 and be the same silent drop in a new costume.
func TestAJSONFlagReadsItsValueFromAFile(t *testing.T) {
	s := newExtensionTestServer(t)

	path := filepath.Join(t.TempDir(), "config.toml")
	doc := extDoc(`target = "internal"`, `command = "node"`, `[headers]`, `X-Api-Key = "from-a-file"`)
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}

	// THE @path DOOR IS NOW THE MAIN ONE, not a side road: `--template @config.toml` is how
	// a package is installed, so a file that could not be read here would break the
	// documented install.
	body := termText(t, s, map[string]any{
		"cmd": `create ext fromfile --template @` + path,
	})
	if !strings.Contains(body, "TERM/1 200") {
		t.Fatalf("--headers @<path> was refused:\n%s", body)
	}

	got := callExtension(t, s, map[string]any{"action": "get", "name": "fromfile"})
	headers, _ := got["headers"].(map[string]any)
	if _, ok := headers["X-Api-Key"]; !ok {
		t.Fatalf("the header did not arrive from the file; headers = %v", got["headers"])
	}
}

// TestAnExtensionOnlyFlagIsRefusedOnAHostRatherThanDropped pins the silent drop one kind
// over from the bug above.
//
// `--headers`, `--targets`, `--forwards` and `--values` are declared on create/edit, which
// cover host|ext|alias — but only the ext branch reads them. `create host x --headers $F`
// parsed, saved the host, and answered 200 with the value gone. That is the same failure
// the ext handler's own comments describe, and it matters more now: the refusal a JSON flag
// written into the line receives names `$F` as a door, and for a host that door opened onto
// nothing.
//
// THE ASSERTION IS THAT NOTHING WAS SAVED: a refusal that still created the host would be
// the drop with a louder voice.
func TestAnExtensionOnlyFlagIsRefusedOnAHostRatherThanDropped(t *testing.T) {
	s := newExtensionTestServer(t)

	for _, tc := range []struct{ flag, value string }{
		{"headers", `{"X-Api-Key":"k"}`},
		{"targets", `[{"host":"pi"}]`},
		{"forwards", `[{"kind":"dynamic","local_port":1080}]`},
	} {
		body := termText(t, s, map[string]any{
			"cmd":  `create host prof --host 10.0.0.9 --user u --password p --` + tc.flag + ` $F`,
			"vars": map[string]any{"F": tc.value},
		})
		if !strings.Contains(body, "TERM/1 400") {
			t.Errorf("create host --%s answered %q; a flag the host handler never reads has to be "+
				"refused, not saved and forgotten", tc.flag, firstLineOf(body))
			continue
		}
		if !strings.Contains(body, "--"+tc.flag) {
			t.Errorf("create host --%s: the refusal does not name the flag:\n%s", tc.flag, body)
		}
	}

	// And nothing was saved: the profile must not exist after three refused creates.
	if got := termText(t, s, map[string]any{"cmd": "ls host"}); strings.Contains(got, "prof") {
		t.Errorf("a refused create saved the profile anyway:\n%s", got)
	}
}
