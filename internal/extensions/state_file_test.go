package extensions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// THE SWITCH IS THIS INSTALLATION'S, AND THE PACKAGE'S FILE IS NOT ITS STORAGE.
//
// An extension distributed as a git repository has its config.toml under version
// control: a local answer written there shows up as a modification, is lost by the
// next pull, and is pushed back to the package as a change. The property that must
// hold is stronger than "the right value is reachable" — it is that the file is
// BYTE-IDENTICAL after a person flips the switch.
func TestTheSwitchNeverTouchesThePackageDocument(t *testing.T) {
	st := NewStore(t.TempDir())
	src := "# the package's own file\ntarget = \"internal\"\npaths = [\"/tmp\"]\n\n[dsh]\nplugins = [\"a\"]\n"
	if err := st.SaveTemplate("demo", []byte(src)); err != nil {
		t.Fatal(err)
	}

	if err := st.SetEnabled("demo", false); err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnabled("demo", true); err != nil {
		t.Fatal(err)
	}

	after, err := st.Template("demo")
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != src {
		t.Fatalf("the switch rewrote the package's document:\n--- before ---\n%s\n--- after ---\n%s", src, after)
	}
	// AND THE ANSWER IS REAL: the store has to load the extension as enabled,
	// otherwise "the file did not change" is satisfied by writing nothing anywhere.
	ext, err := st.Load("demo")
	if err != nil {
		t.Fatal(err)
	}
	if !ext.IsEnabled() {
		t.Errorf("state.toml says enabled = true but the loaded extension is still parked")
	}
}

// THE PACKAGE MAY SHIP ITS OWN DEFAULT, and a fresh install has to obey it: an
// author who packages a debugging helper that is off until asked should not need a
// state file on every machine to keep it off.
func TestAPackageDefaultAppliesUntilSomeoneChooses(t *testing.T) {
	st := NewStore(t.TempDir())
	if err := st.SaveTemplate("parked", []byte("target = \"internal\"\nenabled = false\npaths = [\"/tmp/\"]\n")); err != nil {
		t.Fatal(err)
	}
	ext, err := st.Load("parked")
	if err != nil {
		t.Fatal(err)
	}
	if ext.IsEnabled() {
		t.Fatalf("a package that ships enabled = false loaded as enabled")
	}
	// NOBODY HAS CHOSEN, so there is nothing this installation needs to remember —
	// and a file saying "false" here would outlive an upgrade that flips the default.
	if _, err := os.Stat(filepath.Join(st.stateDir(t, "parked"), StateName)); !os.IsNotExist(err) {
		t.Errorf("loading a package default wrote a state file (err=%v)", err)
	}

	// AND A LOCAL YES BEATS THE PACKAGE'S NO, in that direction too: "run it here"
	// is a different statement from "this ships parked".
	if err := st.SetEnabled("parked", true); err != nil {
		t.Fatal(err)
	}
	ext, err = st.Load("parked")
	if err != nil {
		t.Fatal(err)
	}
	if !ext.IsEnabled() {
		t.Errorf("a local enabled = true did not beat the package's enabled = false")
	}
}

// AND A LOCAL NO BEATS A PACKAGE'S YES, which is the direction the WebUI's "park"
// click travels. A test that only covered one direction would pass while half of the
// switch silently did nothing.
func TestAPersonsNoBeatsThePackagesYes(t *testing.T) {
	st := NewStore(t.TempDir())
	if err := st.SaveTemplate("loud", []byte("target = \"internal\"\npaths = [\"/tmp/\"]\n")); err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnabled("loud", false); err != nil {
		t.Fatal(err)
	}
	ext, err := st.Load("loud")
	if err != nil {
		t.Fatal(err)
	}
	if ext.IsEnabled() {
		t.Fatalf("a local enabled = false was ignored")
	}
	// AND THE PACKAGE'S FILE STILL SAYS NOTHING ABOUT IT.
	raw, err := st.Template("loud")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "enabled") {
		t.Errorf("the switch wrote into the template:\n%s", raw)
	}
}

// stateDir is the extension's directory, through the store's own accessor rather
// than by joining paths in the test: the layout is the store's to change.
func (s *Store) stateDir(t *testing.T, name string) string {
	t.Helper()
	dir, err := s.Dir(name)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
