package term

import (
	"context"
	"strings"
	"testing"
)

// TestTheLineEntryPointReadsTheArgumentTable pins that the public Serve is not a
// second language with the `$` references removed.
//
// It used to parse with an EMPTY substitution table, so `{"cmd":"run h:1 $1",
// "args":["ls"]}` was a parse error while the value sat in the same request. An
// embedder that wanted the table had to read it by hand, which is a boundary copy of
// the rule — and the two copies answer differently the moment either changes.
func TestTheLineEntryPointReadsTheArgumentTable(t *testing.T) {
	tr := New(DefaultGrammar(), WithHandler(capture{}))
	for _, c := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"positional", map[string]any{"cmd": "run h:1 $1", "args": []any{"ls"}}, "ls"},
		{"named", map[string]any{"cmd": "run h:1 $NAME", "vars": map[string]any{"NAME": "ls"}}, "ls"},
		{"a number keeps its JSON spelling", map[string]any{"cmd": "run h:1 $1", "args": []any{3}}, "3"},
		{"a frame with no name", map[string]any{"cmd": "call s1:0", "args": map[string]any{"method": "x"}}, `"method":"x"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			reply := tr.Serve(context.Background(), c.args)
			if len(reply.Slots) != 1 {
				t.Fatalf("slots = %d, want 1: %+v", len(reply.Slots), reply)
			}
			if reply.Slots[0].Code != 200 {
				t.Fatalf("code %d: %s", reply.Slots[0].Code, reply.Slots[0].Body)
			}
			if !strings.Contains(reply.Slots[0].Body, c.want) {
				t.Errorf("the handler saw %q, which does not carry %q", reply.Slots[0].Body, c.want)
			}
		})
	}
}

// TestAnUnusableTableIsAnsweredRatherThanGuessed: every refusal names the entry that
// is wrong, and it arrives as a 400 slot rather than a transport failure.
func TestAnUnusableTableIsAnsweredRatherThanGuessed(t *testing.T) {
	tr := New(DefaultGrammar(), WithHandler(capture{}))
	reply := tr.Serve(context.Background(), map[string]any{"cmd": "run h:1 x", "args": "pwd"})
	if len(reply.Slots) != 1 || reply.Slots[0].Code != 400 {
		t.Fatalf("a bare string table was not refused: %+v", reply)
	}
	if !strings.Contains(reply.Slots[0].Body, "args must be a list of values") {
		t.Errorf("the refusal does not say what to change:\n%s", reply.Slots[0].Body)
	}
	if got := reply.Slots[0].Headers["Error-Code"]; got != "invalid_argument" {
		t.Errorf("Error-Code = %q, want invalid_argument", got)
	}
}

// capture is a handler that echoes what it was handed, so the test reads the parse
// the caller would have run rather than a rendering of it.
type capture struct{}

func (capture) Handle(ctx context.Context, st Statement) []Slot {
	return []Slot{{Code: 200, Body: st.Payload}}
}
