package extensions

import (
	"strings"
	"testing"
)

func TestTemplateForwardsReadsWhatTheDocumentDeclares(t *testing.T) {
	doc := `target = "vps"

[[forward]]
  kind = "local"
  local_port = 18080
  remote_host = "db.internal"
  remote_port = 5432

[[forward]]
  kind = "dynamic"
  bind_host = "0.0.0.0"
  local_port = 1080
`
	got, err := TemplateForwards(doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("read %d forwards, want 2: %+v", len(got), got)
	}
	if got[0].Kind != "local" || got[0].LocalPort != 18080 || got[0].RemoteHost != "db.internal" || got[0].RemotePort != 5432 {
		t.Errorf("first table read as %+v", got[0])
	}
	if got[1].Kind != "dynamic" || got[1].BindHost != "0.0.0.0" || got[1].LocalPort != 1080 {
		t.Errorf("second table read as %+v", got[1])
	}
	// A document with no forwards is a document that declares none, not an error.
	empty, err := TemplateForwards("")
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 {
		t.Errorf("an empty document declared %d forwards", len(empty))
	}
}

// A MULTI-HOST TEMPLATE DECLARES ITS TUNNELS UNDER ITS HOSTS. Read as a top-level list
// it would report "no tunnels" for a document that has two - the one thing the editor's
// list must never say - so the reader walks the [[targets]] entries too, and names the
// host each tunnel belongs to.
func TestTemplateForwardsReadsPerHostTunnels(t *testing.T) {
	doc := `description = "one extension, two hosts"

[[targets]]
host = "pi"

[[targets.forward]]
kind = "local"
local_port = 8443
remote_port = 443

[[targets]]
host = "vps"

[[targets.forward]]
kind = "remote"
local_port = 9000
remote_host = "localhost"
remote_port = 80
`
	got, err := TemplateForwards(doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("read %d tunnels from a two-host template, want 2: %+v", len(got), got)
	}
	if got[0].Host != "pi" || got[0].LocalPort != 8443 {
		t.Errorf("pi's tunnel read as %+v", got[0])
	}
	if got[1].Host != "vps" || got[1].Kind != "remote" {
		t.Errorf("vps's tunnel read as %+v", got[1])
	}

	hosts, err := TemplateHosts(doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 2 || hosts[0] != "pi" || hosts[1] != "vps" {
		t.Errorf("hosts = %v, want [pi vps] in the order the document lists them", hosts)
	}
	// The single-target form has no such list, which is what tells the editor its own
	// top-level add has somewhere to put a tunnel.
	if hosts, err := TemplateHosts("target = \"vps\"\n"); err != nil || len(hosts) != 0 {
		t.Errorf("single-target hosts = %v (%v), want none", hosts, err)
	}
}

func TestAddTemplateForwardAppendsATableAndKeepsTheRest(t *testing.T) {
	doc := `# the tunnels this host needs
target = "vps"

[[forward]]
  kind = "local"
  local_port = 18080
  remote_host = "db.internal"
  remote_port = 5432
`
	out, err := AddTemplateForward(doc, TemplateForward{
		Kind: "dynamic", BindHost: "127.0.0.1", LocalPort: 1080,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "# the tunnels this host needs") {
		t.Errorf("the edit dropped a comment:\n%s", out)
	}
	if !strings.HasPrefix(out, doc) && !strings.HasPrefix(out, strings.TrimRight(doc, "\n")) {
		t.Errorf("the existing text was rewritten rather than appended to:\n%s", out)
	}
	got, err := TemplateForwards(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Kind != "dynamic" || got[1].BindHost != "127.0.0.1" || got[1].LocalPort != 1080 {
		t.Fatalf("after the append the document declares %+v", got)
	}
	// Two blank lines before a table read as one table that ends abruptly, so the
	// separator is written exactly once.
	if strings.Contains(out, "\n\n\n[[forward]]") {
		t.Errorf("the appended table is separated by a blank line too many:\n%q", out)
	}
	// Adding to an empty document starts one rather than opening with a blank line.
	first, err := AddTemplateForward("", TemplateForward{Kind: "local", LocalPort: 8080, RemoteHost: "h", RemotePort: 80})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(first, "[[forward]]") {
		t.Errorf("the first table of a document is indented by a separator:\n%q", first)
	}
}

func TestRemoveTemplateForwardTakesOnlyItsOwnLines(t *testing.T) {
	doc := `target = "vps"

[[forward]]
  kind = "local"
  local_port = 18080
  remote_host = "db.internal"
  remote_port = 5432

[[forward]]
  kind = "dynamic"
  local_port = 1080

[[expose]]
  local_port = 9000
`
	out, err := RemoveTemplateForward(doc, 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := TemplateForwards(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != "dynamic" || got[0].LocalPort != 1080 {
		t.Fatalf("after removing the first, the document declares %+v", got)
	}
	if !strings.Contains(out, "[[expose]]") || !strings.Contains(out, "local_port = 9000") {
		t.Errorf("the removal took a table it was not asked about:\n%s", out)
	}
	if strings.Contains(out, "18080") {
		t.Errorf("the removed table is still in the document:\n%s", out)
	}
	if strings.Contains(out, "\n\n\n") {
		t.Errorf("the removal left a hole where the table was:\n%q", out)
	}

	// The last one, and out of range.
	only, err := RemoveTemplateForward(out, 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err = TemplateForwards(only)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("removing the last forward left %+v", got)
	}
	if !strings.Contains(only, `target = "vps"`) || !strings.Contains(only, "[[expose]]") {
		t.Errorf("removing every forward took the rest of the document with it:\n%s", only)
	}
	if _, err := RemoveTemplateForward(doc, 2); err == nil {
		t.Error("removing a forward that is not declared was accepted")
	}
}

// CRLF is what a Windows editor writes, and the line scan must not care.
func TestTemplateForwardEditsSurviveCRLF(t *testing.T) {
	doc := "target = \"vps\"\r\n\r\n[[forward]]\r\n  kind = \"local\"\r\n  local_port = 18080\r\n  remote_host = \"db\"\r\n  remote_port = 5432\r\n"
	out, err := AddTemplateForward(doc, TemplateForward{Kind: "dynamic", LocalPort: 1080})
	if err != nil {
		t.Fatal(err)
	}
	got, err := TemplateForwards(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("after the append the document declares %+v", got)
	}
	back, err := RemoveTemplateForward(out, 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err = TemplateForwards(back)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != "dynamic" {
		t.Fatalf("after the removal the document declares %+v", got)
	}
}

// A DOCUMENT THIS CANNOT LAID-OUT-SCAN IS REFUSED, NOT CUT. The bracketed name inside a
// multi-line string looks exactly like a table header to a line scan, and a removal that
// trusted the scan would take the wrong lines out of somebody's template.
func TestTemplateForwardEditsRefuseADocumentTheyCannotCut(t *testing.T) {
	doc := "target = \"vps\"\n\ncommand = \"\"\"\n[[forward]]\nnot a table\n\"\"\"\n\n[[forward]]\n  kind = \"local\"\n  local_port = 18080\n  remote_host = \"db\"\n  remote_port = 5432\n"
	if _, err := RemoveTemplateForward(doc, 0); err == nil {
		t.Fatal("removing a forward from a document with a bracketed name in a string was accepted")
	} else if !strings.Contains(err.Error(), "edit the template text directly") {
		t.Errorf("the refusal does not say what to do instead: %v", err)
	}
	// APPENDING IS STILL FINE, and that is the point of checking the count only where it
	// decides something: a new block is written after everything else, so no line has to be
	// found. The bracketed name stays inside the string it was written in.
	appended, err := AddTemplateForward(doc, TemplateForward{Kind: "dynamic", LocalPort: 1080})
	if err != nil {
		t.Fatalf("appending to a document with a bracketed name in a string: %v", err)
	}
	got, err := TemplateForwards(appended)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Kind != "dynamic" {
		t.Fatalf("after the append the document declares %+v", got)
	}
	if !strings.Contains(appended, "[[forward]]\nnot a table") {
		t.Errorf("the string's contents were rewritten:\n%s", appended)
	}
}

func TestRenderForwardTableWritesTheShapeTheWriterUses(t *testing.T) {
	block, err := renderForwardTable(TemplateForward{
		Kind: "local", BindHost: "0.0.0.0", LocalPort: 8080, RemoteHost: "db", RemotePort: 5432,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "[[forward]]\n  kind = \"local\"\n  bind_host = \"0.0.0.0\"\n  local_port = 8080\n  remote_host = \"db\"\n  remote_port = 5432\n"
	if block != want {
		t.Errorf("rendered block =\n%q\nwant\n%q", block, want)
	}
	if _, err := renderForwardTable(TemplateForward{}); err == nil {
		t.Error("a forward with no kind was rendered")
	}

	// WHAT A TABLE DOES NOT SAY IS PART OF THE TABLE. A SOCKS5 tunnel has no far side, and
	// the encoder writes a zero as a value unless the field is absent: `remote_port = 0` in a
	// document reads as a destination somebody chose, and it survives being read back (0 ==
	// absent), so only the text can catch it.
	dyn, err := renderForwardTable(TemplateForward{Kind: "dynamic", LocalPort: 1080})
	if err != nil {
		t.Fatal(err)
	}
	dynWant := "[[forward]]\n  kind = \"dynamic\"\n  local_port = 1080\n"
	if dyn != dynWant {
		t.Errorf("rendered dynamic block =\n%q\nwant\n%q", dyn, dynWant)
	}

	// And a tunnel that rides another host says so, in the document and back out of it.
	via, err := renderForwardTable(TemplateForward{
		Kind: "remote", LocalHost: "127.0.0.1", LocalPort: 9000, RemoteHost: "localhost", RemotePort: 80, Via: "bastion",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(via, "via = \"bastion\"") {
		t.Errorf("the via host was dropped from the table:\n%s", via)
	}
	got, err := TemplateForwards("target = \"x\"\n\n" + via)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Via != "bastion" {
		t.Errorf("the table reads back without its via host: %+v", got[0])
	}
}

// WHAT THE SAVE WOULD REFUSE IS REFUSED HERE. This route is public, and a table written
// into a document is a promise about what will run: an unknown `kind`, a SOCKS proxy on a
// public interface, or a -L with no far side all fail the same checks the store applies
// when the extension is saved — and failing them now is the difference between a person
// reading the reason in the form and them finding out later.
func TestAddTemplateForwardRefusesWhatTheSaveWouldRefuse(t *testing.T) {
	doc := "target = \"vps\"\n"
	for _, tc := range []struct {
		name string
		fwd  TemplateForward
		want string
	}{
		{"an unknown kind", TemplateForward{Kind: "sideways", LocalPort: 1}, "forward direction must be dynamic, local or remote"},
		{"a SOCKS proxy on every interface", TemplateForward{Kind: "dynamic", BindHost: "0.0.0.0", LocalPort: 1080}, "a dynamic (SOCKS5) forward binds loopback only"},
		{"a local forward with no far side", TemplateForward{Kind: "local", LocalPort: 18080}, "local forward requires remote_port"},
		{"a port that is not one", TemplateForward{Kind: "local", LocalPort: 70000, RemoteHost: "db", RemotePort: 5432}, "local_port out of range"},
	} {
		out, err := AddTemplateForward(doc, tc.fwd)
		if err == nil {
			t.Errorf("%s was written into the document:\n%s", tc.name, out)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %q, want it to name the rule (%q)", tc.name, err, tc.want)
		}
	}
}

// A MULTI-HOST TEMPLATE HAS NO TOP LEVEL TO ADD TO. The table would parse as belonging to
// nobody, so the append is refused with the rule that says where the tunnel goes.
func TestAddTemplateForwardRefusesAMultiHostDocument(t *testing.T) {
	doc := "description = \"two hosts\"\n\n[[targets]]\nhost = \"pi\"\n"
	out, err := AddTemplateForward(doc, TemplateForward{Kind: "local", LocalPort: 8443, RemoteHost: "localhost", RemotePort: 443})
	if err == nil {
		t.Fatalf("a top-level table was appended to a [[targets]] template:\n%s", out)
	}
	if !strings.Contains(err.Error(), "declares its tunnels per host") || !strings.Contains(err.Error(), "pi") {
		t.Errorf("error = %q, want it to name the host the tunnel belongs to", err)
	}
}

// And the loopback default is not written down: a forward the form collected with no
// bind_host stays without one, so the document does not claim a decision nobody made.
func TestAddTemplateForwardWritesOnlyWhatWasChosen(t *testing.T) {
	out, err := AddTemplateForward("target = \"vps\"\n", TemplateForward{Kind: "local", LocalPort: 18080, RemoteHost: "db", RemotePort: 5432})
	if err != nil {
		t.Fatal(err)
	}
	for _, unwanted := range []string{"bind_host", "local_host", "via"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("the appended table carries %q, which was not chosen:\n%s", unwanted, out)
		}
	}
}
