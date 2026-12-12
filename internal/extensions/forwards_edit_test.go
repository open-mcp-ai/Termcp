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

// THE HOST LINE GOES WHEN THE LAST TUNNEL DOES. A template the picker gave a `target` to
// holds that line so its tunnels have somewhere to be built; removing the last of them
// leaves a line naming a machine nothing runs on, which is exactly the document the save
// refuses ("extension declares no capability"). Removing it in the same edit is what makes
// the button answer the question it was pressed for instead of handing back a file that
// cannot be saved.
func TestRemovingTheLastTunnelTakesTheHostLineWithIt(t *testing.T) {
	// The shape the picker writes: a comment menu, then the host, then the tunnel.
	doc := "# a menu\n#   command = \"x\"\n\ntarget = \"pi\"\n\n[[forward]]\n  kind = \"dynamic\"\n  local_port = 10801\n"
	out, err := RemoveTemplateForward(doc, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "target") {
		t.Errorf("the host line outlived the tunnel it was written for:\n%s", out)
	}
	if !strings.Contains(out, "# a menu") || !strings.Contains(out, "#   command = \"x\"") {
		t.Errorf("the removal took the comments with it:\n%s", out)
	}
	// And what is left is a document, not a fragment: it parses, it just declares nothing.
	if _, err := Parse([]byte(out)); err != nil {
		t.Errorf("the cleaned document does not parse: %v\n%s", err, out)
	}
}

// AND IT STAYS WHEN THE DOCUMENT STILL HAS SOMETHING TO RUN. A command, a path list or
// another tunnel all need a host; deleting the line under them would break a document
// nobody asked to change.
func TestTheHostLineStaysWhileTheTemplateStillDoesSomething(t *testing.T) {
	cases := []struct{ name, doc string }{
		{"a command", "target = \"pi\"\ncommand = \"htop\"\nmode = \"pty\"\n\n[[forward]]\n  kind = \"dynamic\"\n  local_port = 10801\n"},
		{"a second tunnel", "target = \"pi\"\n\n[[forward]]\n  kind = \"dynamic\"\n  local_port = 10801\n\n[[forward]]\n  kind = \"dynamic\"\n  local_port = 10802\n"},
		{"an expose", "target = \"pi\"\n\n[[forward]]\n  kind = \"dynamic\"\n  local_port = 10801\n\n[[expose]]\n  local_port = 9000\n"},
	}
	for _, c := range cases {
		out, err := RemoveTemplateForward(c.doc, 0)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !strings.Contains(out, `target = "pi"`) {
			t.Errorf("%s: removing a tunnel took the host line the rest of the document needs:\n%s", c.name, out)
		}
	}
}

// THE LINE IS FOUND BY WHAT THE FILE DECLARES, NOT BY ITS SPELLING. A description is
// free text a person wrote, and it can contain `target = "pi"` — in a multi-line string,
// or inside another table. A scan for the first line that looks like the declaration would
// cut the explanation and leave the declaration, which is the worst of both: the file
// loses what the author wrote and keeps what it was asked to remove.
func TestTheHostLineIsFoundByTheDeclarationNotTheSpelling(t *testing.T) {
	doc := "description = \"\"\"\ntarget = \"pi\"\n\"\"\"\n\ntarget = \"pi\"\n\n[[forward]]\n  kind = \"dynamic\"\n  local_port = 1080\n"
	ext, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if ext.Target != "pi" {
		t.Fatalf("the document does not read as target = %q", ext.Target)
	}
	out, err := RemoveTemplateForward(doc, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "description = \"\"\"") || !strings.Contains(out, "\"\"\"") {
		t.Errorf("the removal cut into the description:\n%s", out)
	}
	got, err := Parse([]byte(out))
	if err != nil {
		t.Fatalf("the cleaned document does not parse: %v\n%s", err, out)
	}
	if got.Target != "" {
		t.Errorf("the declaration survived: target = %q\n%s", got.Target, out)
	}
	if !strings.Contains(out, "target = \"pi\"") {
		t.Errorf("the line inside the description was deleted:\n%s", out)
	}
}

// A [[targets]] BLOCK IS NOT THE PICKER'S TO DELETE. The picker writes a `target` line; a
// targets list is the author's own statement of which machines the extension runs on, and
// an empty tunnel count does not make it the editor's to remove.
func TestRemovingTheLastTunnelLeavesAHandWrittenTargetsList(t *testing.T) {
	doc := "[[targets]]\n  host = \"pi\"\n\n  [[targets.forward]]\n    kind = \"dynamic\"\n    local_port = 1080\n"
	out, err := RemoveTemplateForward(doc, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "[[targets]]") || !strings.Contains(out, `host = "pi"`) {
		t.Errorf("the removal deleted a host declaration the author wrote:\n%s", out)
	}
	if strings.Contains(out, "local_port") {
		t.Errorf("the tunnel is still in the document:\n%s", out)
	}
}

// A MULTI-HOST DOCUMENT'S TUNNELS ARE SPELLED [[targets.forward]], and the line scan has
// to know that spelling. It used to know only [[forward]], so a document declaring three
// tunnels counted zero and every removal was refused as "cannot be edited as a list".
func TestATunnelInsideATargetsBlockCanBeRemoved(t *testing.T) {
	doc := `[[targets]]
  host = "pi"

  [[targets.forward]]
    kind = "dynamic"
    local_port = 1080

[[targets]]
  host = "vps"

  [[targets.forward]]
    kind = "local"
    local_port = 5432
    remote_host = "db"
    remote_port = 5432
`
	out, err := RemoveTemplateForward(doc, 0)
	if err != nil {
		t.Fatalf("a [[targets.forward]] could not be removed: %v", err)
	}
	got, err := TemplateForwards(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Host != "vps" || got[0].LocalPort != 5432 {
		t.Fatalf("after removing pi's tunnel the document declares %+v", got)
	}
	if !strings.Contains(out, `host = "pi"`) {
		t.Errorf("removing the tunnel took the host block it lived in:\n%s", out)
	}
	if strings.Contains(out, "1080") {
		t.Errorf("the removed tunnel is still in the document:\n%s", out)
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
	}, "[[forward]]")
	if err != nil {
		t.Fatal(err)
	}
	want := "[[forward]]\n  kind = \"local\"\n  bind_host = \"0.0.0.0\"\n  local_port = 8080\n  remote_host = \"db\"\n  remote_port = 5432\n"
	if block != want {
		t.Errorf("rendered block =\n%q\nwant\n%q", block, want)
	}
	if _, err := renderForwardTable(TemplateForward{}, "[[forward]]"); err == nil {
		t.Error("a forward with no kind was rendered")
	}

	// WHAT A TABLE DOES NOT SAY IS PART OF THE TABLE. A SOCKS5 tunnel has no far side, and
	// the encoder writes a zero as a value unless the field is absent: `remote_port = 0` in a
	// document reads as a destination somebody chose, and it survives being read back (0 ==
	// absent), so only the text can catch it.
	dyn, err := renderForwardTable(TemplateForward{Kind: "dynamic", LocalPort: 1080}, "[[forward]]")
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
	}, "[[forward]]")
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

// THE HOST THE PERSON PICKED IS THE HOST THE TABLE GOES UNDER. A multi-host template has
// one block per host and a tunnel belongs to one of them; the alternative was a refusal
// that told the caller to edit the text, which is the button doing nothing.
func TestAddTemplateForwardPutsTheTunnelUnderTheChosenHost(t *testing.T) {
	doc := `description = "one extension, two hosts"

[[targets]]
host = "pi"

[[targets.forward]]
kind = "local"
local_port = 8443
remote_port = 443

[[targets]]
host = "vps"
`
	out, err := AddTemplateForward(doc, TemplateForward{
		Kind: "remote", LocalHost: "127.0.0.1", LocalPort: 9000,
		RemoteHost: "localhost", RemotePort: 80, Host: "vps",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := TemplateForwards(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("after the add the document declares %d tunnels: %+v\n%s", len(got), got, out)
	}
	if got[0].Host != "pi" || got[0].LocalPort != 8443 {
		t.Errorf("pi's tunnel changed: %+v", got[0])
	}
	if got[1].Host != "vps" || got[1].Kind != "remote" || got[1].LocalPort != 9000 {
		t.Errorf("the new tunnel is not under vps: %+v", got[1])
	}
	// THE TABLE HAS TO BE INSIDE THE BLOCK, not merely after it: a [[targets.forward]] that
	// lands between the two [[targets]] headers belongs to the host above it, and only the
	// text says which header that is.
	if strings.Index(out, "[[targets.forward]]\n  kind = \"remote\"") < strings.Index(out, "host = \"vps\"") {
		t.Errorf("the new table was written above the host it belongs to:\n%s", out)
	}
}

// The same add into the FIRST host, whose block already has a table: the new one follows
// it rather than being appended after the second host's.
func TestAddTemplateForwardAppendsInsideTheFirstHostsBlock(t *testing.T) {
	doc := `[[targets]]
host = "pi"

[[targets.forward]]
kind = "local"
local_port = 8443
remote_port = 443

[[targets]]
host = "vps"

[[targets.forward]]
kind = "local"
local_port = 9443
remote_port = 443
`
	out, err := AddTemplateForward(doc, TemplateForward{Kind: "dynamic", LocalPort: 1080, Host: "pi"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := TemplateForwards(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []TemplateForward{
		{Kind: "local", LocalPort: 8443, RemotePort: 443, Host: "pi"},
		{Kind: "dynamic", LocalPort: 1080, Host: "pi"},
		{Kind: "local", LocalPort: 9443, RemotePort: 443, Host: "vps"},
	}
	if len(got) != len(want) {
		t.Fatalf("read %d tunnels, want %d:\n%s", len(got), len(want), out)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("tunnel #%d = %+v, want %+v\n%s", i, got[i], want[i], out)
		}
	}
}

// A HOST THE DOCUMENT DOES NOT NAME IS NOT A HOST THIS TEMPLATE RUNS ON: accepting it
// would need a new [[targets]] entry, which changes where the extension runs rather than
// where one tunnel goes. The refusal names the hosts the file does have.
func TestAddTemplateForwardRefusesAHostTheDocumentDoesNotName(t *testing.T) {
	doc := "[[targets]]\nhost = \"pi\"\n"
	out, err := AddTemplateForward(doc, TemplateForward{Kind: "dynamic", LocalPort: 1080, Host: "vps"})
	if err == nil {
		t.Fatalf("a tunnel was written for a host the template does not name:\n%s", out)
	}
	if !strings.Contains(err.Error(), "vps") || !strings.Contains(err.Error(), "pi") {
		t.Errorf("error = %q, want it to name both the asked-for host and the ones the file has", err)
	}
}

// THE HOST PICK IS HOW A NEW TEMPLATE GETS ONE. The seed document names no host, so the
// first tunnel is the moment the answer exists: it is written as `target`, which is the
// only spelling a one-host template has.
//
// AND IT IS WRITTEN WHERE THE TABLE IS, AT THE END. Splicing the host onto line 1 and
// appending the tunnel to the last line would be two edits that only make sense together:
// the person presses one button, and the document they are reading changes in two places,
// neither of them where they are looking. One press writes one block.
func TestAddTemplateForwardWritesTheHostATemplateDidNotHave(t *testing.T) {
	out, err := AddTemplateForward("# a comment I want kept\n", TemplateForward{Kind: "dynamic", LocalPort: 1080, Host: "pi"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "target = \"pi\"") {
		t.Errorf("the picked host is not in the document:\n%s", out)
	}
	if !strings.Contains(out, "# a comment I want kept") {
		t.Errorf("the host line was written over the document:\n%s", out)
	}
	if !strings.HasPrefix(out, "# a comment I want kept") {
		t.Errorf("the host was written above the document instead of with the table:\n%s", out)
	}
	hostAt := strings.Index(out, "target = \"pi\"")
	tableAt := strings.Index(out, "[[forward]]")
	if hostAt < 0 || tableAt < 0 || hostAt > tableAt {
		t.Errorf("the host does not read as the heading of the table it was picked for:\n%s", out)
	}
	ext, err := Parse([]byte(out))
	if err != nil {
		t.Fatalf("the edited document does not parse: %v\n%s", err, out)
	}
	if ext.Target != "pi" {
		t.Errorf("the document reads back with target = %q", ext.Target)
	}
}

// AND A DIFFERENT HOST IS NOT A REWRITE: `target` names the machine the whole template
// runs on, so replacing it would move every tunnel already in the file. The message says
// which shape would hold two hosts instead.
func TestAddTemplateForwardRefusesToMoveASingleTargetTemplate(t *testing.T) {
	out, err := AddTemplateForward("target = \"pi\"\n", TemplateForward{Kind: "dynamic", LocalPort: 1080, Host: "vps"})
	if err == nil {
		t.Fatalf("a template's host was silently changed:\n%s", out)
	}
	if !strings.Contains(err.Error(), "pi") || !strings.Contains(err.Error(), "vps") || !strings.Contains(err.Error(), "[[targets]]") {
		t.Errorf("error = %q, want it to name both hosts and the shape that fits them", err)
	}
}
