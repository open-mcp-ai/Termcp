package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
