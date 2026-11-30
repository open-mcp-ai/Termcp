package directive

import "testing"

// TestNoTopicNameIsAlsoAVerb: `help <word>` answers a verb page or a topic page, and the
// index lists both. That is fine as long as no word is both — otherwise one of the two
// pages is unreachable by the only spelling it has.
func TestNoTopicNameIsAlsoAVerb(t *testing.T) {
	for _, name := range topicNames {
		if op, ok := Lookup(name); ok {
			t.Errorf("%q is a topic AND the verb %q: `help %s` cannot answer both", name, op.Name, name)
		}
	}
}
