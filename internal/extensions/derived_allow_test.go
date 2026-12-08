package extensions

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/session"
)

// THREE SPELLINGS, THREE MEANINGS, and they used to be two.
//
//	no `allow` key      the extension gets the narrow set its SHAPE needs (DerivedAllow)
//	allow = []          the extension may do NOTHING (an explicit empty whitelist)
//	allow = [...]       exactly those capabilities
//
// `allow = []` reading as "everything" was the trap: a file that says "nothing allowed"
// granted the whole session surface, because a plain slice cannot tell nil from empty and
// `len(allow) == 0` was the unrestricted default that ordinary sessions need.
func TestAnEmptyAllowListAllowsNothingAndAnAbsentOneGetsTheShape(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	// ONE DOCUMENT SAYS NOTHING ABOUT allow, the other says `allow = []`.
	doc := func(allow string) string {
		return "target = \"internal\"\npaths = [\"/srv/data\"]\n" + allow
	}
	if err := os.MkdirAll(filepath.Join(dir, "ssh_configs"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, allow := range map[string]string{
		"silent":  "",
		"nothing": "allow = []\n",
		"listed":  "allow = [\"file.stat\"]\n",
	} {
		if err := store.SaveTemplate(name, []byte(doc(allow))); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}

	silent, err := store.Load("silent")
	if err != nil {
		t.Fatal(err)
	}
	if len(silent.Allow) == 0 {
		t.Fatalf("a document that says nothing about allow got no derived set; the shape (paths) implies a read-only window")
	}
	r, err := session.NewRestriction(silent.Allow, silent.Paths)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Allows("file.read") {
		t.Errorf("the derived window does not even allow reading: %v", silent.Allow)
	}
	if r.Allows("file.write") {
		t.Errorf("the derived window allows writing, which no shape implies: %v", silent.Allow)
	}

	nothing, err := store.Load("nothing")
	if err != nil {
		t.Fatal(err)
	}
	if nothing.Allow == nil {
		t.Fatalf("`allow = []` came back nil, so it is indistinguishable from an absent key")
	}
	rn, err := session.NewRestriction(nothing.Allow, nothing.Paths)
	if err != nil {
		t.Fatal(err)
	}
	if rn.Allows("file.read") || rn.Allows("shell.input") {
		t.Errorf("`allow = []` allowed something; the empty list is how an author says \"nothing\"")
	}

	listed, err := store.Load("listed")
	if err != nil {
		t.Fatal(err)
	}
	rl, err := session.NewRestriction(listed.Allow, listed.Paths)
	if err != nil {
		t.Fatal(err)
	}
	if !rl.Allows("file.stat") {
		t.Errorf("an explicit list was overridden: %v", listed.Allow)
	}
	if rl.Allows("file.read") {
		t.Errorf("`allow = [\"file.stat\"]` also allowed file.read; an explicit list is the whole set: %v", listed.Allow)
	}
}

// EVERY SHAPE Validate ACCEPTS MUST DERIVE SOMETHING. The derivation is what makes an
// absent `allow` safe, and a shape nobody wrote a row for would silently keep the old
// meaning — an absent key granting everything — for exactly that shape. So this asks the
// REAL Validate which shapes are legal, and then asks the derivation for an answer.
func TestEveryShapeValidateAcceptsDerivesANarrowAllow(t *testing.T) {
	base := func() *Extension {
		return &Extension{Name: "probe", Target: "internal"}
	}
	shapes := map[string]func(e *Extension){
		"command": func(e *Extension) { e.Command = "cat" },
		"url":     func(e *Extension) { e.URL = "http://127.0.0.1:9000/mcp" },
		"paths":   func(e *Extension) { e.Paths = []string{"/srv/data"} },
		"expose":  func(e *Extension) { e.Exposes = []ExposeDecl{{Paths: []string{"/api"}}} },
		"forward": func(e *Extension) {
			e.Forwards = []ForwardDecl{{DirectionKind: "local", RemoteHost: "127.0.0.1", RemotePort: 22}}
		},
		"pty":      func(e *Extension) { e.Mode = "pty" },
		"channel":  func(e *Extension) { e.Channels = []Channel{{Name: "api", Command: "cat"}} },
		"chan-pty": func(e *Extension) { e.Channels = []Channel{{Name: "sh", Mode: "pty", Command: "bash"}} },
		"tgt-forward": func(e *Extension) {
			e.Target = "" // target and [[targets]] are alternatives
			e.Targets = []TargetDecl{{Host: "internal", Forwards: []ForwardDecl{{DirectionKind: "local", RemoteHost: "127.0.0.1", RemotePort: 22}}}}
		},
	}
	for name, apply := range shapes {
		ext := base()
		apply(ext)
		ext.Normalize()
		if err := ext.Validate(); err != nil {
			// A SHAPE THAT DOES NOT VALIDATE NEEDS NO DERIVATION: the save is refused, so
			// there is no document to be silent about `allow`.
			t.Logf("%s does not validate on its own (%v); skipped", name, err)
			continue
		}
		got := DerivedAllow(ext)
		if len(got) == 0 {
			t.Errorf("%s validates but derives nothing, so an absent allow would mean UNRESTRICTED for it", name)
			continue
		}
		// And the derived set must actually be usable: an extension nobody can read from
		// is not a safer default, it is a broken one.
		r, err := session.NewRestriction(got, ext.Paths)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := r.Allows("shell.output"); !got && ext.Mode == "pty" {
			t.Errorf("%s: a pty extension that cannot be read from: %v", name, DerivedAllow(ext))
		}
	}
}
