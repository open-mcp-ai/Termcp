package directive

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/capability"
)

// TestEveryCapabilityNameInHelpExists pins the mistake a fresh reader cannot catch: a
// help page naming a capability that is not in the table.
//
// THE FAILURE MODE IS THE WORST KIND. `help ext` teaches a read-only window as
// `allow = ["file.read", "file.list"]`, and there is no `file.list` — a directory listing
// is `file.read`. The refusal a wrong id produces is not "unknown capability" at parse
// time; the id simply matches nothing, so the window the author meant to build is either
// empty or, worse, a wider one whose real boundary nobody checked. A dry_run cannot see
// it either: the ids are data inside a document, not grammar.
//
// THE VOCABULARY COMES FROM THE CODE, not from a copy in the test: capability.All() is
// the table the gates consult, so a capability added or renamed keeps this honest without
// anyone remembering to edit it.
func TestEveryCapabilityNameInHelpExists(t *testing.T) {
	known := map[string]bool{}
	for _, c := range capability.All() {
		known[c.ID] = true
	}
	// Every prose layer that can teach a name: op pages (which includes nodeNotes, the
	// short page a blank session reads first) and the generated topics.
	type page struct{ name, text string }
	var pages []page
	for _, op := range Ops() {
		pages = append(pages, page{"help " + op.Name, op.Detail})
	}
	// THE NODE PAGES ARE NOT OPS. `extDetail` and `nodeNotes["ext"]` are what `help ext`
	// and `help ext --all` print, and they are reached through NodeDetail/NodeNote rather
	// than through the grammar — which is exactly why the first version of this scan
	// missed the example that taught a capability nobody has.
	for n := range nodeNames {
		if d, ok := NodeDetail(n); ok {
			pages = append(pages, page{"help " + n + " --all", d})
		}
		if note, ok := NodeNote(n); ok {
			pages = append(pages, page{"help " + n, note})
		}
	}
	for _, t := range topicLines {
		if text, ok := TopicPage(t.name, true); ok {
			pages = append(pages, page{"help " + t.name, text})
		}
	}

	// A CAPABILITY ID IS A DOT-JOINED PAIR of known nouns, so it can be recognised
	// without a list: `shell.input`, `file.read`. The nouns come from the table, so
	// `config.toml`, `mcp:1` and `a1f3:1` (colon, not dot) cannot be mistaken for one.
	nouns := map[string]bool{}
	for id := range known {
		if i := strings.Index(id, "."); i > 0 {
			nouns[id[:i]] = true
		}
	}

	var checked int
	for _, p := range pages {
		for _, field := range strings.Fields(p.text) {
			word := strings.Trim(field, "`\"'[](),.;:")
			i := strings.Index(word, ".")
			if i <= 0 || i == len(word)-1 {
				continue
			}
			if !nouns[word[:i]] {
				continue
			}
			checked++
			if !known[word] {
				t.Errorf("%s names %q, which is not a capability id — the table has no such entry", p.name, word)
			}
		}
	}
	// A CANARY, not a coverage number: the corpus names only a handful of ids, and the
	// point of this line is that zero means the scan stopped looking (a renamed field, an
	// empty Detail), not that the pages got clean.
	if checked < 2 {
		t.Fatalf("only %d capability-shaped words found; the scan is not looking at the pages", checked)
	}
}
