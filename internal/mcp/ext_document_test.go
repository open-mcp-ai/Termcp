package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/capability"
)

// TestTheDocumentComesBackAsTheBytesOnDisk pins the read half of "edit the file".
//
// config.toml IS NOT A DUMP OF THE STRUCT. It carries comments and keys this build does
// not model, and until this reply existed a caller could only ever see the fields termcp
// recognised. So an author who kept a note in the file had no way to read it back, and a
// "small edit" meant rewriting the document from memory — deleting every line that was not
// in the reply, which is exactly the content they wrote it for.
//
// THE ASSERTION IS BYTE EQUALITY, not "the fields are there". A reply that normalises
// whitespace or reorders keys is not round-trippable, and the caller would find out only
// after writing its edit back.
func TestTheDocumentComesBackAsTheBytesOnDisk(t *testing.T) {
	s := newExtensionTestServer(t)

	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	doc := "# a note to myself: this one is for the k8s debugging\n" +
		"command = \"node\"\ntarget = \"internal\"\n\n" +
		"# my own table, which termcp does not read\n" +
		"[my_own_notes]\nowner = \"me\"\n"
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("writing the template: %v", err)
	}

	if body := termText(t, s, map[string]any{"cmd": "create ext mine --template @" + path}); !strings.Contains(body, "TERM/1 200") {
		t.Fatalf("create answered %q", body)
	}

	got := documentBody(t, termText(t, s, map[string]any{"cmd": "get ext mine --template"}))
	if got != doc {
		t.Errorf("`get ext --template` did not return the file.\n got: %q\nwant: %q", got, doc)
	}

	// AND IT GOES BACK IN UNCHANGED, which is what makes the pair a door rather than two
	// commands. A document that reads back differently would drift on every save.
	if body := termText(t, s, map[string]any{
		"cmd":  "edit ext mine --template $F",
		"vars": map[string]any{"F": got},
	}); !strings.Contains(body, "TERM/1 200") {
		t.Fatalf("editing with the document it just returned answered %q", body)
	}
	back := documentBody(t, termText(t, s, map[string]any{"cmd": "get ext mine --template"}))
	if back != doc {
		t.Errorf("the round trip changed the document.\n got: %q\nwant: %q", back, doc)
	}
}

// TestGetNamesTheKeysItDidNotUnderstand is the other half of the same question.
//
// The document keeps every key (SaveUpdate writes only what changed), so "my table is
// still there" and "my table is being used" used to look identical from a reply that
// listed recognized fields only. Naming them makes the difference visible without a
// second read of the file.
func TestGetNamesTheKeysItDidNotUnderstand(t *testing.T) {
	s := newExtensionTestServer(t)

	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	doc := "command = \"node\"\ntarget = \"internal\"\n\n" +
		"[my_own_notes]\nowner = \"me\"\nwhy = \"debugging\"\n"
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("writing the template: %v", err)
	}
	if body := termText(t, s, map[string]any{"cmd": "create ext noted --template @" + path}); !strings.Contains(body, "TERM/1 200") {
		t.Fatalf("create answered %q", body)
	}

	body := termText(t, s, map[string]any{"cmd": "get ext noted"})
	if !strings.Contains(body, "my_own_notes") {
		t.Errorf("get does not name the key it did not decode:\n%s", body)
	}
	// THE TABLE IS NAMED ONCE, not once per key inside it: `my_own_notes.owner` and
	// `my_own_notes.why` are the same answer repeated, and they bury the next table.
	if strings.Contains(body, "my_own_notes.owner") {
		t.Errorf("get lists the keys inside an unknown table as well as the table:\n%s", body)
	}
}

// TestTemplateOnGetIsRefusedWhereThereIsNoDocument keeps the new flag from becoming the
// next silent drop.
//
// `--template` is declared on `get`, and `get` covers host|ext|task|peers as well — the
// flag list is per-VERB, so on every kind but ext it would parse and reach a handler that
// never reads it. The answer would be 200 and the flag would have meant nothing.
func TestTemplateOnGetIsRefusedWhereThereIsNoDocument(t *testing.T) {
	s := newExtensionTestServer(t)

	// A task is the cheapest kind with no document, and it needs no ssh-config switch: the
	// point is the KIND, not which one.
	body := termText(t, s, map[string]any{"cmd": "get task nosuchid --template"})
	if !strings.Contains(body, "TERM/1 400") {
		t.Errorf("`get task --template` answered %q; a flag no handler reads has to be refused", firstLineOf(body))
	}
	if !strings.Contains(body, "get ext") {
		t.Errorf("the refusal does not name the kind that does have a document:\n%s", body)
	}
}

// documentBody strips the TERM/1 preamble from a reply that IS a document, which is the
// part a caller pastes back into `--template`.
func documentBody(t *testing.T, reply string) string {
	t.Helper()
	_, after, ok := strings.Cut(reply, "\n\n")
	if !ok {
		t.Fatalf("the reply has no body: %q", reply)
	}
	return after
}

// extDoc builds a template document out of the lines a test used to pass as flags.
//
// AN EXTENSION HAS NO FIELD FLAGS ANY MORE, so a test that means "an extension with this
// command and this target" has to say it in the file's own language. That is not a
// workaround: it is the same write a package does, and it is what the flags used to
// compile down to — minus the round trip through the struct that lost the comments.
func extDoc(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

// createExtFromDoc installs a document, which is the only way an extension is created.
func createExtFromDoc(t *testing.T, s *Server, name string, lines ...string) string {
	t.Helper()
	return termText(t, s, map[string]any{
		"cmd":  "create ext " + name + " --template $F",
		"vars": map[string]any{"F": extDoc(lines...)},
	})
}

// TestATargetedEditChangesOnePlaceAndKeepsTheRest picks the third way to write a document,
// and pins what makes it different from the other two.
//
// THE THREE ARE NOT THREE SPELLINGS OF ONE THING. `--template @f` installs a file,
// `--template $F` sends a whole document back, and `--old-text/--new-text` changes one
// place in the document already stored — which matters because sending the whole thing
// back means reproducing it, and a caller that drops a comment it did not notice has
// edited a file it meant to leave alone.
//
// THE RULE IS THE FILE VERBS' RULE, copied rather than reinvented: exactly one match, and
// both other answers are refusals that name the count. A caller who has used
// `write --op replace` should not have to learn a second semantics for the same pair of
// flags.
func TestATargetedEditChangesOnePlaceAndKeepsTheRest(t *testing.T) {
	s := newExtensionTestServer(t)

	doc := extDoc(
		`target = "internal"`,
		`command = "node"`,
		`allow = ["shell.input"]`,
		``,
		`# my own note, which no edit may drop`,
		`[my_notes]`,
		`owner = "me"`)
	if got := termText(t, s, map[string]any{
		"cmd":  `create ext t --template $F`,
		"vars": map[string]any{"F": doc},
	}); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("create answered %q", got)
	}

	edited := termText(t, s, map[string]any{
		"cmd":  `edit ext t --old-text $1 --new-text $2`,
		"args": []any{`command = "node"`, `command = "node2"`},
	})
	if !strings.Contains(edited, "TERM/1 200") {
		t.Fatalf("the targeted edit was refused: %s", edited)
	}

	back := documentBody(t, termText(t, s, map[string]any{"cmd": "get ext t --template"}))
	if !strings.Contains(back, `command = "node2"`) {
		t.Errorf("the edit did not land:\n%s", back)
	}
	// THE OTHER LINES ARE UNTOUCHED, byte for byte — that is the whole reason to prefer
	// this over sending the document back.
	if !strings.Contains(back, "# my own note, which no edit may drop") || !strings.Contains(back, `owner = "me"`) {
		t.Errorf("the edit dropped what it was not asked to touch:\n%s", back)
	}
	if strings.Contains(back, `command = "node"`+"\n") {
		t.Errorf("the old text is still there:\n%s", back)
	}

	// NOTHING WAS CHANGED is the promise both refusals have to keep: a caller that reads
	// "appears 12 times" and then finds the file half-edited has been told a lie.
	for _, tc := range []struct{ name, old string }{
		{"absent", `command = "ruby"`},
		{"ambiguous", `=`},
	} {
		body := termText(t, s, map[string]any{
			"cmd":  `edit ext t --old-text $1 --new-text $2`,
			"args": []any{tc.old, `X`},
		})
		if !strings.Contains(body, "TERM/1 400") {
			t.Errorf("%s: --old-text was accepted, so the edit is not exactly one place:\n%s", tc.name, body)
		}
		if !strings.Contains(body, "Nothing was changed") {
			t.Errorf("%s: the refusal does not promise the document is untouched:\n%s", tc.name, body)
		}
		// THE RULE IS THE FILE VERBS' RULE, so the wording is theirs — and it must not come
		// with an unrelated example: `edit host prod --port 2222` beside a document refusal
		// hands the caller a line to reconcile that has nothing to do with what failed.
		if strings.Contains(body, "edit host prod") {
			t.Errorf("%s: the refusal carries the host example:\n%s", tc.name, body)
		}
	}

	after := documentBody(t, termText(t, s, map[string]any{"cmd": "get ext t --template"}))
	if after != back {
		t.Errorf("a refused edit changed the document.\n got: %q\nwant: %q", after, back)
	}
}

// TestAnExtensionFlagOnAHostIsRefusedRatherThanDropped closes the other half of the same
// door.
//
// --template, --values, --old-text, --new-text and --apply are declared on create/edit,
// which also cover host and alias. A host handler reads none of them, so `edit host x
// --template @f.toml` used to parse, save the host, and answer 200 — the flag had no
// effect and nothing said so. That is the exact shape of the bug the extension rewrite
// removed on the ext side, one kind over.
func TestAnExtensionFlagOnAHostIsRefusedRatherThanDropped(t *testing.T) {
	s := newExtensionTestServer(t)

	for _, flag := range []string{"--template @x.toml", "--values $F", "--old-text a --new-text b", "--apply"} {
		// The vars travel only where the line names them: a value nothing references is
		// refused at the entrance, which would hide the flag refusal behind a different one.
		call := map[string]any{"cmd": "edit host nosuchhost " + flag}
		if strings.Contains(flag, "$F") {
			call["vars"] = map[string]any{"F": `{"a":1}`}
		}
		body := termText(t, s, call)
		if !strings.Contains(body, "TERM/1 400") {
			t.Errorf("edit host accepted %q (%s); no host handler reads it, so it would be dropped",
				flag, firstLineOf(body))
			continue
		}
		if !strings.Contains(body, "is an extension flag") {
			t.Errorf("the refusal for %q does not say why:\n%s", flag, body)
		}
	}
}

// TestEveryFileActionHasACapabilityRow is the check that would have caught `file_replace`.
//
// `fileToolForAction` maps a `file --action` onto a tool AND a capability, but the tool
// name only becomes reachable through `capability.toolIDs`. A tool missing from that map
// answers `known: false` at admission, and checkSession refuses an operation with no
// capability row — so the action is unreachable from any restricted session even when the
// template granted the capability it names. On an unrestricted session it runs without the
// path work PathArgs does, which is how it escaped notice: the second kind of session
// answers 200 and hides the first kind's 403.
func TestEveryFileActionHasACapabilityRow(t *testing.T) {
	for _, action := range []string{"read", "write", "replace", "stat", "delete", "rename",
		"mkdir", "urls", "perm", "link", "fs", "getwd"} {
		tool, _, ok := fileToolForAction(action)
		if !ok {
			t.Errorf("file --action %s maps to no tool", action)
			continue
		}
		if _, known := capability.ForTool(tool); !known {
			t.Errorf("file --action %s uses tool %q, which has no capability row: a restricted "+
				"session cannot reach it at all, and an unrestricted one skips its path arguments",
				action, tool)
		}
	}
}

// TestAnExtensionDirectoryHasAName pins the address, not the verbs.
//
// Every operation a caller wants on an extension's own files already existed — `read` on a
// directory lists it and walks it with --depth, `write` puts bytes, `--op replace` edits one
// place — and the directory sits on this machine where all of them reach. What a caller
// could not do was NAME it: the data directory is a startup flag, and nobody can write down
// an absolute path they were never told.
//
// THE RESOLUTION HAPPENS BEFORE ADMISSION, which is the part worth pinning: a template's
// whitelist compares against the path the handler will open, so a rule written for the real
// path has to admit `ext:<name>/…` too. Resolving inside a handler would leave the
// whitelist reading a string no rule could match.
func TestAnExtensionDirectoryHasAName(t *testing.T) {
	s := newExtensionTestServer(t)

	dir := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(dir, []byte(extDoc(`target = "internal"`, `command = "node"`)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := termText(t, s, map[string]any{
		"cmd":  `create ext named --template $F`,
		"vars": map[string]any{"F": extDoc(`target = "internal"`, `command = "node"`)},
	}); !strings.Contains(got, "TERM/1 200") {
		t.Fatalf("create answered %q", got)
	}

	// The address resolves to the store's own directory for that name, and nothing else.
	resolved, ok := s.resolveExtPath("ext:named/notes.md")
	if !ok {
		t.Fatal("ext:<name>/<file> did not resolve")
	}
	wantDir, err := s.extensions.Store().Dir("named")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(wantDir, "notes.md"); resolved != want {
		t.Errorf("resolved to %q, want %q", resolved, want)
	}
	if bare, _ := s.resolveExtPath("ext:named"); bare != wantDir {
		t.Errorf("ext:<name> resolved to %q, want the directory %q", bare, wantDir)
	}

	// AN ORDINARY PATH IS LEFT ALONE, and so is a name that would walk out of the tree:
	// the prefix must not become a way to reach anything the store would refuse.
	for _, raw := range []string{"/srv/app/x", `C:\tc\x`, "ext:", "ext:../etc/passwd"} {
		if got, ok := s.resolveExtPath(raw); ok {
			t.Errorf("resolveExtPath(%q) resolved to %q; it is not an extension path", raw, got)
		}
	}
}
