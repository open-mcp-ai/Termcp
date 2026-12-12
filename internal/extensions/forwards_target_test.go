package extensions

import (
	"strings"
	"testing"
)

// THE HOST IS THE ONE KEY EVERY EXTENSION HAS, so it is the one the editor asks for as a
// field. The edit is text surgery on a document somebody may have arranged by hand, which
// is why every case below reads the result back instead of comparing strings: what has to
// hold is that the document says the new host and everything else it said, it still says.
func TestSetTemplateTargetRewritesOnlyItsOwnLine(t *testing.T) {
	doc := `# the tunnels this host needs
target   = "vps"
mode = "pipe"
command = "mcp-server"

[[forward]]
  kind = "local"
  local_port = 18080
  remote_host = "db.internal"
  remote_port = 5432
`
	out, err := SetTemplateTarget(doc, "pi")
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse([]byte(out))
	if err != nil {
		t.Fatalf("the edited document does not read back: %v\n%s", err, out)
	}
	if back.Target != "pi" {
		t.Errorf("target = %q, want pi", back.Target)
	}
	if back.Command != "mcp-server" || back.Mode != "pipe" {
		t.Errorf("the edit touched another key: %+v", back)
	}
	if len(back.Forwards) != 1 || back.Forwards[0].LocalPort != 18080 {
		t.Errorf("the edit touched the tunnels: %+v", back.Forwards)
	}
	if !strings.Contains(out, "# the tunnels this host needs") {
		t.Errorf("the edit dropped a comment:\n%s", out)
	}
	if n := strings.Count(out, "target"); n != 1+strings.Count(doc, "target")-1 {
		// one `target` key in, one out: the comment does not name it, so exactly one.
		t.Errorf("the document has %d occurrences of target; the edit should not add one:\n%s", n, out)
	}
}

// A DOCUMENT WITH NO HOST YET GETS ONE ON TOP, where a reader looks for it, and the rest
// follows unchanged.
func TestSetTemplateTargetAddsTheKeyWhenThereIsNone(t *testing.T) {
	out, err := SetTemplateTarget("[[forward]]\n  kind = \"dynamic\"\n  local_port = 1080\n", "vps")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "target = \"vps\"\n") {
		t.Errorf("the host is not the first line:\n%s", out)
	}
	back, err := Parse([]byte(out))
	if err != nil {
		t.Fatalf("the edited document does not read back: %v\n%s", err, out)
	}
	if len(back.Forwards) != 1 {
		t.Errorf("the tunnel was lost: %+v", back.Forwards)
	}
	// And the empty document, which is what a create starts from before the field is
	// touched.
	if out, err := SetTemplateTarget("", "internal"); err != nil || out != "target = \"internal\"\n" {
		t.Errorf("on an empty document: %q (%v)", out, err)
	}
}

// WHAT CANNOT TAKE A SINGLE HOST IS REFUSED BY NAME, not silently written into a document
// where it would mean something else.
func TestSetTemplateTargetRefusesTemplatesThatNameTheirOwnHosts(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  string
		want string
	}{
		{"a targets list", "[[targets]]\nhost = \"pi\"\n", "names its hosts with [[targets]] (pi)"},
		{"a host that is a hole", "target = \"{{target}}\"\n", "takes its host as a parameter"},
	} {
		out, err := SetTemplateTarget(tc.doc, "vps")
		if err == nil {
			t.Errorf("%s was rewritten:\n%s", tc.name, out)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %q, want %q", tc.name, err, tc.want)
		}
	}
	// The name itself is checked by the same rule the store uses when the extension is
	// saved: an unaddressable profile is not a host.
	if _, err := SetTemplateTarget("target = \"vps\"\n", "not a profile/name"); err == nil {
		t.Error("a name that is not a profile was written into the document")
	}
	if _, err := SetTemplateTarget("target = \"vps\"\n", "  "); err == nil {
		t.Error("an empty host was written into the document")
	}
}
