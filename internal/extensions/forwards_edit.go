package extensions

import (
	"errors"
	"fmt"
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

// AddTemplateForward appends one `[[forward]]` table and returns the new document.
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
	have, err := TemplateForwards(doc)
	if err != nil {
		return "", err
	}
	// THE TABLE IS CHECKED BEFORE IT IS WRITTEN, by the same rule the save applies. The
	// editor's form cannot produce a forward that fails it, but this route is public: a
	// caller that asks for `kind = "sideways"` or a SOCKS proxy on 0.0.0.0 would otherwise
	// get a document that is refused later, at a moment they are no longer looking.
	if err := f.validate(); err != nil {
		return "", err
	}
	// A MULTI-HOST TEMPLATE HAS NO TOP LEVEL TO ADD TO: the appended table would belong to
	// nobody, and the save would refuse the document for a reason that has nothing to do
	// with what the caller asked. Say where the tunnel goes instead.
	if hosts, err := TemplateHosts(doc); err != nil {
		return "", err
	} else if len(hosts) > 0 {
		return "", fmt.Errorf("this template declares its tunnels per host (%s): add it under the host it listens for, "+
			"since a top-level [[forward]] belongs to no host", strings.Join(hosts, ", "))
	}
	block, err := renderForwardTable(f)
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
	out += block
	return verifyForwards(out, append(have, f))
}

// RemoveTemplateForward drops the index-th `[[forward]]` table and returns the new
// document. The index is the one TemplateForwards reported, which is the order the
// document declares them in.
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
	return verifyForwards(strings.Join(kept, "\n"), want)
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

// forwardTableRanges returns the line range of every `[[forward]]` table, in order, as
// [start, end) over strings.Split(doc, "\n").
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
		if t == "[[forward]]" {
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

// renderForwardTable writes one table in the shape the rest of this package writes:
// a header, then two-space-indented keys.
func renderForwardTable(f TemplateForward) (string, error) {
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
	return string(data), nil
}
