package extensions

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// TemplateForward is one `[[forward]]` table of a template document, as the extension
// editor reads and writes it.
//
// IT IS NOT ForwardDecl, and the difference is the vocabulary rather than the data. That
// type is what a document decodes INTO and what the reconciler builds from; this is what
// crosses the wire to the form, and the form speaks the document's own names
// (`bind_host`, `local_port`) because those are the words the file uses. A third spelling
// in between would be one more translation done by hand, in both directions, forever.
type TemplateForward struct {
	Kind       string `json:"kind"`
	BindHost   string `json:"bind_host,omitempty"`
	LocalHost  string `json:"local_host,omitempty"`
	LocalPort  int    `json:"local_port"`
	RemoteHost string `json:"remote_host,omitempty"`
	RemotePort int    `json:"remote_port,omitempty"`
	// Via is carried so the editor can SHOW it. The form does not collect it — a tunnel
	// that rides another host is not something to pick from a dropdown — but a list that
	// dropped it would show a tunnel as if it ran on the extension's own connection.
	Via string `json:"via,omitempty"`
	// Host is set only for a tunnel that belongs to a [[targets]] entry. A multi-host
	// template declares its tunnels per host, so the editor cannot call them its own
	// top-level list — and a tunnel listed without the host it listens for would read as
	// one that runs on the extension's own connection.
	Host string `json:"host,omitempty"`
}

// errCannotEditInPlace is what the editor is told when the text surgery below would
// change something other than the table it was asked about.
//
// The layout this relies on is the one the writer produces: one table per block, header
// first, nothing else on that line. A document that puts a `[[forward]]` inside a
// multi-line string, or splits a table across a nested sub-table, can still be edited by
// hand — and this says so instead of silently rewriting it.
var errCannotEditInPlace = errors.New("this template cannot be edited as a list (its [[forward]] tables are not one plain block each); edit the template text directly")

// TemplateForwards lists the tunnels a template document declares, in order.
//
// IT PARSES WITH THE SAME PARSER THE SAVE PATH USES, so a document this cannot read is a
// document that would not save either, and the message is the one the save would give
// rather than a second opinion.
func TemplateForwards(doc string) ([]TemplateForward, error) {
	ext, err := Parse([]byte(doc))
	if err != nil {
		return nil, err
	}
	out := make([]TemplateForward, 0, len(ext.Forwards))
	for _, f := range ext.Forwards {
		out = append(out, templateForwardOf(f, ""))
	}
	// A MULTI-HOST TEMPLATE DECLARES ITS TUNNELS UNDER ITS HOSTS, and they are read here
	// too: the alternative is a list that reports "no tunnels" for a document that has
	// three, which is the one thing this section must never say.
	for _, t := range ext.Targets {
		for _, f := range t.Forwards {
			out = append(out, templateForwardOf(f, t.Host))
		}
	}
	return out, nil
}

// TemplateHosts names the hosts a document declares tunnels for through [[targets]], in
// the order it lists them, and is empty for the single-target form. The editor asks
// because the two forms are edited differently: adding a tunnel to the top level of a
// multi-host template is refused by validation (there is no single host it belongs to),
// so the button that would do it has to be absent rather than produce a document that
// cannot be saved.
func TemplateHosts(doc string) ([]string, error) {
	ext, err := Parse([]byte(doc))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ext.Targets))
	for _, t := range ext.Targets {
		out = append(out, t.Host)
	}
	return out, nil
}

// validate applies the declaration rules to the shape the editor collects.
func (f TemplateForward) validate() error {
	decl := ForwardDecl{
		DirectionKind: f.Kind,
		BindHost:      f.BindHost,
		LocalHost:     f.LocalHost,
		LocalPort:     f.LocalPort,
		RemoteHost:    f.RemoteHost,
		RemotePort:    f.RemotePort,
		Via:           f.Via,
	}
	return decl.Validate()
}

func templateForwardOf(f ForwardDecl, host string) TemplateForward {
	return TemplateForward{
		Kind:       f.DirectionKind,
		BindHost:   f.BindHost,
		LocalHost:  f.LocalHost,
		LocalPort:  f.LocalPort,
		RemoteHost: f.RemoteHost,
		RemotePort: f.RemotePort,
		Via:        f.Via,
		Host:       host,
	}
}

// AddTemplateForward appends one table and returns the new document.
//
// WHERE THE TABLE GOES IS WHAT f.Host ANSWERS. Empty means the top level, which is the
// only place a single-target template has. A name means that host's [[targets]] entry,
// because a multi-host template has no single host a top-level table could belong to —
// the appended table would parse as belonging to nobody, and the save would refuse the
// document for a reason that has nothing to do with what the caller asked.
//
// THE DOCUMENT IS EDITED AS TEXT, not decoded and re-marshalled. A template is somebody's
// file: it carries comments, an order they chose, and keys this layer knows nothing about
// (holes, description, restrictions). Answering a request about one table by rewriting all
// of them would quietly drop the first two and reformat the third.
//
// The edit is then CHECKED BY THE PARSER — the new text must declare exactly what the old
// one did plus the new table — because text surgery is only correct if the file is laid
// out the way this expects, and that is a fact about the bytes, not an assumption.
func AddTemplateForward(doc string, f TemplateForward) (string, error) {
	// THE TABLE IS CHECKED BEFORE IT IS WRITTEN, by the same rule the save applies. The
	// editor's form cannot produce a forward that fails it, but this route is public: a
	// caller that asks for `kind = "sideways"` or a SOCKS proxy on 0.0.0.0 would otherwise
	// get a document that is refused later, at a moment they are no longer looking.
	if err := f.validate(); err != nil {
		return "", err
	}
	hosts, err := TemplateHosts(doc)
	if err != nil {
		return "", err
	}
	if len(hosts) > 0 {
		if f.Host == "" {
			return "", fmt.Errorf("this template declares its tunnels per host (%s): name the host the tunnel "+
				"listens for, since a top-level [[forward]] belongs to no host", strings.Join(hosts, ", "))
		}
		return addForwardUnderHost(doc, f, hosts)
	}
	// A DOCUMENT WITH NO [[targets]] HAS ONE HOST, and a tunnel cannot be declared for a
	// second one without changing what the extension is: `target` names the machine the
	// whole template runs on, so rewriting it would move every tunnel already in the file.
	// Naming the host the document does not have yet is the case the picker exists for;
	// naming a different one is refused with the shape that would fit it.
	ext, err := Parse([]byte(doc))
	if err != nil {
		return "", err
	}
	// THE HOST IS THE DOCUMENT'S, AND THE TABLE DOES NOT REPEAT IT.
	writeHost := ""
	if f.Host != "" {
		switch {
		case ext.Target == "":
			// THE PICK IS WHAT PUTS THE HOST INTO THE FILE, and it goes in WITH the table:
			// one press of the button writes one block, at the end, which is where the file
			// is read to. Putting `target` on line 1 and the tunnel on the last line would
			// be two edits that only make sense together, and neither of them is the edit
			// the person asked for.
			writeHost = f.Host
		case ext.Target != f.Host:
			return "", fmt.Errorf("this template runs on %q, so every tunnel in it belongs to that host: a tunnel "+
				"for %q needs a [[targets]] list naming both, which is written in the template text",
				ext.Target, f.Host)
		}
		f.Host = ""
	}
	have, err := TemplateForwards(doc)
	if err != nil {
		return "", err
	}
	block, err := renderForwardTable(f, "[[forward]]")
	if err != nil {
		return "", err
	}
	body := strings.TrimRight(doc, "\n")
	out := body
	if body != "" {
		// One blank line between tables is how the writer lays a document out, and how a
		// person reads one.
		out += "\n\n"
	}
	if writeHost != "" {
		// The host reads as the heading of what follows it, which is what it is.
		out += "target = " + strconv.Quote(writeHost) + "\n\n"
	}
	out += block
	return verifyForwards(out, append(have, f))
}

// addForwardUnderHost writes the table into one [[targets]] block, at its end.
//
// THE BLOCK IS FOUND BY LINE RANGE, NOT BY SEARCHING FOR THE HOST STRING: a `host = "pi"`
// can appear inside a comment or a string somewhere else, and the blocks are what the
// insertion is about. The order of the ranges is the order Parse reports the targets in,
// so the host's index among them is its index among these.
func addForwardUnderHost(doc string, f TemplateForward, hosts []string) (string, error) {
	idx := -1
	for i, h := range hosts {
		if h == f.Host {
			idx = i
			break
		}
	}
	if idx < 0 {
		return "", fmt.Errorf("this template declares no host %q (%s): a tunnel belongs to a host the document "+
			"already names", f.Host, strings.Join(hosts, ", "))
	}
	lines := strings.Split(doc, "\n")
	ranges := targetBlockRanges(lines)
	if len(ranges) != len(hosts) {
		return "", errCannotEditInPlace
	}
	block, err := renderForwardTable(f, "[[targets.forward]]")
	if err != nil {
		return "", err
	}
	start, end := ranges[idx][0], ranges[idx][1]
	// The blank lines before the next block belong between the two blocks, not to this
	// one: inserting after them would leave the new table on the far side of the gap.
	for end > start+1 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	insert := append([]string{""}, strings.Split(strings.TrimRight(block, "\n"), "\n")...)
	out := append(append(append([]string{}, lines[:end]...), insert...), lines[end:]...)
	return verifyForwardsUnder(strings.Join(out, "\n"), doc, idx, f)
}

// verifyForwardsUnder insists the edit added f to one host's tunnels and changed nothing
// else: the same document, one more tunnel under the host that was asked for.
func verifyForwardsUnder(out, before string, idx int, f TemplateForward) (string, error) {
	want, err := Parse([]byte(before))
	if err != nil {
		return "", errCannotEditInPlace
	}
	got, err := TemplateForwards(out)
	if err != nil {
		return "", errCannotEditInPlace
	}
	// The new table sits at the end of its own host's run, so the expected list is the
	// hosts in document order with f appended to the forward list of the one it was
	// declared for.
	var expected []TemplateForward
	for i, t := range want.Targets {
		for _, fw := range t.Forwards {
			expected = append(expected, templateForwardOf(fw, t.Host))
		}
		if i == idx {
			expected = append(expected, f)
		}
	}
	if len(got) != len(expected) {
		return "", errCannotEditInPlace
	}
	for i := range got {
		if got[i] != expected[i] {
			return "", errCannotEditInPlace
		}
	}
	return out, nil
}

// targetBlockRanges returns the [start, end) line range of every [[targets]] block, in
// the order the document declares them. Sub-tables of a block ([[targets.forward]]) are
// part of it; every other header ends it.
func targetBlockRanges(lines []string) [][2]int {
	var out [][2]int
	start := -1
	close := func(end int) {
		if start >= 0 {
			out = append(out, [2]int{start, end})
			start = -1
		}
	}
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if !isTableHeader(t) {
			continue
		}
		switch {
		case t == "[[targets]]":
			close(i)
			start = i
		case strings.HasPrefix(t, "[[targets."):
			// A nested table of the block that is open; it does not end it.
		default:
			close(i)
		}
	}
	close(len(lines))
	return out
}

// RemoveTemplateForward drops the index-th `[[forward]]` table and returns the new
// document. The index is the one TemplateForwards reported, which is the order the
// document declares them in.
//
// THE HOST LINE GOES WITH THE TUNNEL IT WAS WRITTEN FOR. A template the picker gave a
// `target` to holds that line for one reason — the tunnels below it have to be built
// somewhere — so removing the last of them leaves a line naming a machine nothing runs
// on. It is removed in the same edit, not left for the person to notice and clean up:
// they asked to remove the last tunnel. A line that is doing other work stays: a command,
// a url, a path list or another host's tunnel still needs the host it runs on.
func RemoveTemplateForward(doc string, index int) (string, error) {
	have, err := TemplateForwards(doc)
	if err != nil {
		return "", err
	}
	if index < 0 || index >= len(have) {
		return "", fmt.Errorf("the template declares %d forward(s); there is no #%d", len(have), index)
	}
	ranges := forwardTableRanges(doc)
	if len(ranges) != len(have) {
		// The parser found a table the line scan did not (or the other way round), so the
		// document is not laid out as blocks: refuse rather than cut the wrong lines.
		return "", errCannotEditInPlace
	}
	lines := strings.Split(doc, "\n")
	start, end := ranges[index][0], ranges[index][1]
	// The blank separator belongs to the table it precedes: taking it along is what keeps
	// two blank lines from meeting where one table used to be.
	if start > 0 && strings.TrimSpace(lines[start-1]) == "" {
		start--
	}
	// A document that ends with a newline has an empty last element; it is not a row of
	// the table being removed.
	if end == len(lines) && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	kept := append(append([]string{}, lines[:start]...), lines[end:]...)
	want := append(append([]TemplateForward{}, have[:index]...), have[index+1:]...)
	out, err := dropOrphanHost(strings.Join(kept, "\n"))
	if err != nil {
		return "", errCannotEditInPlace
	}
	return verifyForwards(out, want)
}

// dropOrphanHost removes the `target` line a document no longer has a use for: a file
// whose last tunnel has just been removed and which declares nothing else.
//
// IT IS THE SAME QUESTION THE SAVE ASKS, which is why the parser answers it. A document
// that still saves has a reason for its host — a command, a path list, another tunnel —
// and that reason is not this editor's business. What is, is the one case the editor
// itself created: a host line written by the picker so that a tunnel could be built, with
// the tunnel gone and nothing else declared. Such a document is refused at save time, so
// leaving the line would hand back a file that cannot be saved and no tunnel to blame it
// on.
//
// A [[targets]] BLOCK IS LEFT ALONE. The picker writes a `target` line; it never writes a
// targets list, so a list is the author's own declaration of which machines the extension
// runs on — structure they typed, that an empty tunnel count does not give this editor
// leave to delete.
func dropOrphanHost(doc string) (string, error) {
	ext, err := Parse([]byte(doc))
	if err != nil || ext.Target == "" || ext.declaresCapability() {
		return doc, nil
	}
	return dropTargetLine(doc)
}

// dropTargetLine removes the `target = …` line and the blank line after it, leaving every
// comment and key around it where it was.
//
// A CANDIDATE COUNTS ONLY IF CUTTING IT IS WHAT REMOVES THE KEY. `target = "pi"` is also
// a line a description can contain — inside a multi-line string, or inside another table —
// and cutting there would delete what the author wrote to explain the extension. So each
// candidate is tried against the parser and kept only when the document no longer declares
// a target: the file decides which line was the declaration, not this scan.
func dropTargetLine(doc string) (string, error) {
	lines := strings.Split(doc, "\n")
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "target") {
			continue
		}
		key, _, ok := strings.Cut(t, "=")
		if !ok || strings.TrimSpace(key) != "target" {
			continue
		}
		end := i + 1
		if end < len(lines) && strings.TrimSpace(lines[end]) == "" {
			end++
		}
		kept := append(append([]string{}, lines[:i]...), lines[end:]...)
		cut := strings.Join(kept, "\n")
		ext, err := Parse([]byte(cut))
		if err != nil || ext.Target != "" {
			continue
		}
		return cut, nil
	}
	return "", errors.New("no target line")
}

// verifyForwards parses an edited document and insists it declares want. On success the
// document is returned; on failure the caller gets the refusal, not a corrupted file.
func verifyForwards(doc string, want []TemplateForward) (string, error) {
	got, err := TemplateForwards(doc)
	if err != nil {
		return "", errCannotEditInPlace
	}
	if len(got) != len(want) {
		return "", errCannotEditInPlace
	}
	for i := range got {
		if got[i] != want[i] {
			return "", errCannotEditInPlace
		}
	}
	return doc, nil
}

// forwardTableRanges returns the line range of every forward table, in order, as
// [start, end) over strings.Split(doc, "\n").
//
// A FORWARD TABLE IS SPELLED TWO WAYS and both are here: `[[forward]]` at the top level of
// a one-host template, and `[[targets.forward]]` inside a host's block of a multi-host one.
// A scan that knew only the first spelling found no tables in a document that declares
// three, so the count disagreed with the parser and every removal was refused.
func forwardTableRanges(doc string) [][2]int {
	lines := strings.Split(doc, "\n")
	var out [][2]int
	start := -1
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if !isTableHeader(t) {
			continue
		}
		if start >= 0 {
			out = append(out, [2]int{start, i})
		}
		if isForwardHeader(t) {
			start = i
		} else {
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, [2]int{start, len(lines)})
	}
	return out
}

// isForwardHeader reports whether a table header opens a forward table.
func isForwardHeader(t string) bool {
	return t == "[[forward]]" || t == "[[targets.forward]]"
}

// isTableHeader reports whether a trimmed line opens a table.
//
// A HEADER IS A BRACKETED NAME ALONE ON ITS LINE. Everything else that starts with `[` is
// something else — a value on a continuation line of a multi-line array (`["a", "b"],`), a
// closing bracket — and treating one of those as the end of a table would cut a block
// short. The parser's verdict on the result is the real guard; this only has to be right
// about the layout the writer produces.
func isTableHeader(t string) bool {
	return strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") && len(t) > 2
}

// renderForwardTable writes one table in the shape the rest of this package writes: a
// header, then two-space-indented keys. The header is the caller's because it is the one
// line that says WHERE the table lives — everything below it is the same table either way.
func renderForwardTable(f TemplateForward, header string) (string, error) {
	if f.Kind == "" {
		return "", errors.New("a forward needs a kind: local, remote or dynamic")
	}
	decl := ForwardDecl{
		DirectionKind: f.Kind,
		BindHost:      f.BindHost,
		LocalHost:     f.LocalHost,
		LocalPort:     f.LocalPort,
		RemoteHost:    f.RemoteHost,
		RemotePort:    f.RemotePort,
		Via:           f.Via,
	}
	data, err := toml.Marshal(struct {
		Forwards []declDoc `toml:"forward"`
	}{Forwards: []declDoc{declDocFrom(decl)}})
	if err != nil {
		return "", fmt.Errorf("render forward table: %w", err)
	}
	// The marshaller writes [[forward]] because that is the only name it was given; the
	// header is the one place the target of the table is spelled, so it is replaced here
	// rather than by a second struct that would have to repeat every key.
	_, rest, ok := strings.Cut(string(data), "\n")
	if !ok {
		return "", errors.New("render forward table: the marshaller wrote no keys")
	}
	return header + "\n" + rest, nil
}

// TemplateTarget names the host a document runs on, or "" for a template that declares
// its hosts as a list. The answer is read from the document rather than restated in the
// page: the editor groups the tunnels under the host they are built on, and that heading
// has to be the same string the store will see.
func TemplateTarget(doc string) (string, error) {
	ext, err := Parse([]byte(doc))
	if err != nil {
		return "", err
	}
	return ext.Target, nil
}
