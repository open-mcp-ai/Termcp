package extensions

// AN UPDATE WRITES WHAT CHANGED, NOT WHAT THE STRUCT HOLDS.
//
// `config.toml` is a document; `Extension` is a projection of it. Writing the
// projection back deleted everything the struct cannot see — a `[dsh]` table another
// consumer keeps there, a field a newer termcp wrote — and added every zero value the
// struct happened to hold. It did so on the one write an author reaches for most (the
// UI's enable toggle), and it said nothing.
//
// These are the four facts that fix has to keep true, each through the same store the
// two authoring surfaces use.

import (
	"os"
	"strings"
	"testing"
)

// anUpdate is the shape both surfaces take: load, snapshot, apply the caller's
// arguments, write the difference.
func anUpdate(t *testing.T, st *Store, name string, args map[string]any) {
	t.Helper()
	ext, err := st.Load(name)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	before := DocMap(ext)
	if err := ApplyArgs(ext, args, true); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := SaveUpdate(st, ext, before); err != nil {
		t.Fatalf("save: %v", err)
	}
}

func configOf(t *testing.T, st *Store, name string) string {
	t.Helper()
	p, err := st.configPath(name)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A TABLE THIS BUILD DOES NOT MODEL SURVIVES THE EDIT. It is another consumer's data
// (dsh keeps its plugin list there) or a newer termcp's field; either way the file is
// not this build's to delete.
func TestAnUpdateKeepsWhatTheBuildDoesNotModel(t *testing.T) {
	st := NewStore(t.TempDir())
	src := `target = "internal"
resident = false
paths = ["/tmp"]

[dsh]
plugins = ["a"]
hooks = ["tools/pre-execute"]
`
	if err := st.SaveTemplate("demo", []byte(src)); err != nil {
		t.Fatal(err)
	}

	anUpdate(t, st, "demo", map[string]any{"resident": true})

	after := configOf(t, st, "demo")
	for _, want := range []string{"[dsh]", "plugins = [\"a\"]", "tools/pre-execute", "resident = true"} {
		if !strings.Contains(after, want) {
			t.Errorf("the update lost %q:\n%s", want, after)
		}
	}
}

// AND IT INVENTS NOTHING. `rows = 0`, `cols = 0` and an `allow` list were all written by
// an edit that named one boolean. (A `notes` paragraph was invented the same way, and
// it has its own test because its cause was a different line.)
func TestAnUpdateWritesNoFieldTheCallerDidNotAskFor(t *testing.T) {
	st := NewStore(t.TempDir())
	if err := st.SaveTemplate("demo", []byte("target = \"internal\"\nresident = false\npaths = [\"/tmp\"]\n")); err != nil {
		t.Fatal(err)
	}

	anUpdate(t, st, "demo", map[string]any{"resident": true})

	after := configOf(t, st, "demo")
	for _, unwanted := range []string{"rows", "cols", "allow"} {
		if strings.Contains(after, unwanted) {
			t.Errorf("the update invented %q:\n%s", unwanted, after)
		}
	}
	if !strings.Contains(after, "resident = true") {
		t.Errorf("the update did not write the field it was asked for:\n%s", after)
	}
}

// A DERIVED CLEAR IS PART OF THE DIFF. `--url` drops the command the template no
// longer runs, and that key was not named by the caller: a "named keys only" write
// would leave both in the document and the extension would stop validating on the
// next load.
func TestAnUpdateCarriesTheClearsItsOwnEditImplies(t *testing.T) {
	st := NewStore(t.TempDir())
	src := "target = \"internal\"\ncommand = \"node\"\nmode = \"pipe\"\nargs = [\"-y\", \"srv\"]\n"
	if err := st.SaveTemplate("demo", []byte(src)); err != nil {
		t.Fatal(err)
	}

	anUpdate(t, st, "demo", map[string]any{"url": "http://127.0.0.1:9000/mcp"})

	after := configOf(t, st, "demo")
	for _, gone := range []string{"command", "args"} {
		if strings.Contains(after, gone) {
			t.Errorf("%q survived the switch to an endpoint:\n%s", gone, after)
		}
	}
	// AND THE RESULT STILL LOADS, which is what the clear is for.
	if _, err := st.Load("demo"); err != nil {
		t.Errorf("the edited extension no longer loads: %v\n%s", err, after)
	}
}

// A TEMPLATE WITH HOLES IS STILL REFUSED: a hole is a value this installation
// supplies, and writing a field into the recipe would bake it in. The refusal predates
// this change and must survive it.
func TestAnUpdateStillRefusesATemplateWithHoles(t *testing.T) {
	st := NewStore(t.TempDir())
	src := "target = \"{{target}}\"\npaths = [\"/tmp\"]\n\n[params.target]\nhelp = \"which connection\"\n"
	if err := st.SaveTemplate("pkg", []byte(src)); err != nil {
		t.Fatal(err)
	}
	if err := st.SetValues("pkg", map[string]any{"target": "internal"}); err != nil {
		t.Fatal(err)
	}

	ext, err := st.Load("pkg")
	if err != nil {
		t.Fatal(err)
	}
	before := DocMap(ext)
	if err := ApplyArgs(ext, map[string]any{"resident": true}, true); err != nil {
		t.Fatal(err)
	}
	err = SaveUpdate(st, ext, before)
	if err == nil || !strings.Contains(err.Error(), "template with values") {
		t.Fatalf("a template with holes was written as a struct: %v", err)
	}
	// The values file is the installation's, and the recipe still has its hole.
	if after := configOf(t, st, "pkg"); !strings.Contains(after, "{{target}}") {
		t.Errorf("the template lost its hole:\n%s", after)
	}
}

// A CLEARED FIELD LEAVES THE DOCUMENT, rather than being stored as an empty string
// that reads back as "the author wrote nothing here".
func TestAnUpdateClearsAFieldItWasAskedToClear(t *testing.T) {
	st := NewStore(t.TempDir())
	src := "target = \"internal\"\npaths = [\"/tmp\"]\nnotes = \"mine\"\n"
	if err := st.SaveTemplate("demo", []byte(src)); err != nil {
		t.Fatal(err)
	}

	anUpdate(t, st, "demo", map[string]any{"notes": ""})

	if after := configOf(t, st, "demo"); strings.Contains(after, "notes") {
		t.Errorf("a cleared notes was stored as a value:\n%s", after)
	}
}

// AN AUTHOR'S NOTES ARE NEVER REWRITTEN BY AN EDIT THAT DID NOT NAME THEM — and
// neither is the absence of notes filled in. Empty notes used to count as a preset,
// so `PUT {"enabled":true}` on an extension whose author had written no notes returned
// one with a paragraph about skills.
func TestAnUpdateDoesNotInventNotes(t *testing.T) {
	st := NewStore(t.TempDir())
	if err := st.SaveTemplate("demo", []byte("target = \"internal\"\npaths = [\"/tmp\"]\n")); err != nil {
		t.Fatal(err)
	}

	anUpdate(t, st, "demo", map[string]any{"enabled": true})
	if after := configOf(t, st, "demo"); strings.Contains(after, "notes") {
		t.Errorf("an edit invented notes the author never wrote:\n%s", after)
	}

	// A STORED PRESET IS STILL REFRESHED when the shape changes: that is what the
	// refresh is for, and it is the one case where the notes are this package's text
	// rather than the author's. The text arrives the way a create puts it there.
	stdio := &Extension{Name: "shaped", Target: "internal", Command: "node", Mode: "pipe"}
	ApplyDefaults(stdio)
	if err := SaveStruct(st, stdio); err != nil {
		t.Fatal(err)
	}
	anUpdate(t, st, "shaped", map[string]any{"url": "http://127.0.0.1:9000/mcp"})
	if after := configOf(t, st, "shaped"); !strings.Contains(after, "over HTTP") {
		t.Errorf("the preset recipe was not refreshed for the new shape:\n%s", after)
	}
}

// THE DOCUMENT ROUND-TRIPS THROUGH THE MAP. An update reads the file into a map and
// writes it back, so the tables the struct models as slices of structs — targets,
// forwards — have to come out the way they went in.
func TestAnUpdateKeepsTheTablesItDoesNotTouch(t *testing.T) {
	st := NewStore(t.TempDir())
	src := `command = "node"
mode = "pipe"

[[targets]]
host = "node1"

[[targets.forward]]
kind = "local"
local_port = 8080
remote_host = "127.0.0.1"
remote_port = 80
`
	if err := st.SaveTemplate("demo", []byte(src)); err != nil {
		t.Fatal(err)
	}

	anUpdate(t, st, "demo", map[string]any{"enabled": false})

	after := configOf(t, st, "demo")
	for _, want := range []string{"[[targets]]", "node1", "[[targets.forward]]", "8080"} {
		if !strings.Contains(after, want) {
			t.Errorf("the untouched tables lost %q:\n%s", want, after)
		}
	}
	ext, err := st.Load("demo")
	if err != nil {
		t.Fatalf("the edited document no longer loads: %v\n%s", err, after)
	}
	if len(ext.Targets) != 1 || len(ext.Targets[0].Forwards) != 1 {
		t.Errorf("the tables came back different: %+v", ext)
	}
}
