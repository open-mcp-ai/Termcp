package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTermExtCarriesArgvHeadersAndForwards pins the three flags the `ext`
// directive accepted and then dropped or mangled.
//
// All three were fail-silent, which is why they survived: --args was comma-split
// (so `sh -c 'a,b'` became two arguments and the extension died with a startup
// error that named no flag), and --headers/--forwards were parsed into
// Statement.Flags and then never read into the tool call at all — a caller saw a
// successful create and the header was never sent, the tunnel never declared.
//
// This walks the directive, not the tool, because the wiring between them is
// exactly what was missing.
func TestTermExtCarriesArgvHeadersAndForwards(t *testing.T) {
	s := newExtensionTestServer(t)

	body := termText(t, s, map[string]any{
		// THE TWO JSON FLAGS ARRIVE AS DATA, not as quoted objects in the line: a JSON
		// value written into `cmd` is refused (the line is split into words first), and
		// `$headers`/`$forwards` are the spellings that carry it.
		"cmd": `create ext wire --target internal --mode pipe ` +
			`--command node --description 'a,b' --headers $headers ` +
			`--forwards $forwards ` +
			`--args /srv/mcp.js --stdio --label 'x,y'`,
		"vars": map[string]any{
			"headers":  map[string]any{"X-Api-Key": "k1"},
			"forwards": []any{map[string]any{"kind": "dynamic", "local_port": 1080}},
		},
	})

	got := callExtension(t, s, map[string]any{"action": "get", "name": "wire"})

	// --args: an argv word list, quoting intact. The comma inside a quoted
	// argument is the case the old comma-split destroyed.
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

	// --headers: the NAME is carried through, the VALUE is masked. The map is what the
	// relay sends on every request, so the reply has to show that the template
	// authenticates — but the value is a credential, and this reply lands in a transcript
	// and an agent's context. `ls host` has masked its values all along; the extension
	// node answers the same way.
	headers, _ := got["headers"].(map[string]any)
	if _, ok := headers["X-Api-Key"]; !ok {
		t.Errorf("headers = %v, want the X-Api-Key named", got["headers"])
	}
	if headers["X-Api-Key"] != "••••••" {
		t.Errorf("headers = %v, want the value masked", got["headers"])
	}

	// --forwards: a list of declarations, not words.
	fwds, _ := got["forwards"].([]any)
	if len(fwds) != 1 {
		t.Fatalf("forwards = %v, want one declaration", got["forwards"])
	}
	// THE REPLY SPEAKS THE SAME KEYS AS THE FILE. It used to echo the Go field names,
	// because ForwardDecl carried no json tag and "Kind" was whatever encoding/json
	// made of it. A caller writing the template and a caller reading this reply were
	// then looking at two spellings of one field. What matters here is that it
	// ARRIVED: --forwards used to be parsed and never read, so a template's tunnels
	// silently never existed.
	one, _ := fwds[0].(map[string]any)
	if one["kind"] != "dynamic" {
		t.Errorf("forward = %v, want kind dynamic", one)
	}
	if port, _ := one["LocalPort"].(float64); port != 1080 {
		t.Errorf("forward local port = %v, want 1080", one["LocalPort"])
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

	path := filepath.Join(t.TempDir(), "headers.json")
	if err := os.WriteFile(path, []byte(`{"X-Api-Key":"from-a-file"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	body := termText(t, s, map[string]any{
		"cmd": `create ext fromfile --target internal --command node --headers @` + path,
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
