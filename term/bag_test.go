package term

import (
	"strings"
	"testing"
)

// TestAWholeTableFrameKeepsItsJSONTypes pins the defect the frame route had.
//
// TakeFrame turns a frame-carrying verb with no reference into the frame its table
// describes. It used to rebuild that frame from the flattened table, which holds each
// value as TEXT — and text cannot tell the string "2.0" from the number 2.0. So every
// `{"jsonrpc":"2.0",…}` a caller sent as a table arrived at the peer as
// `{"jsonrpc":2.0,…}`: valid JSON, wrong type, and the peer answered a parse error
// about a frame the caller never wrote.
//
// The rule is that a value goes back out as the type it came in as, because the caller
// wrote a JSON document and this layer's only job is to stop it having to be escaped.
func TestAWholeTableFrameKeepsItsJSONTypes(t *testing.T) {
	bag, err := ReadBag(map[string]any{
		"args": map[string]any{
			"jsonrpc": "2.0",
			"id":      float64(1),
			"method":  "tools/list",
		},
	})
	if err != nil {
		t.Fatalf("read bag: %v", err)
	}
	cmd := bag.TakeFrame("call s1:0", DefaultGrammar())
	if !strings.HasSuffix(cmd, " $"+frameSlotName) {
		t.Fatalf("the table was not taken as the frame: cmd = %q", cmd)
	}
	got := bag.Named[frameSlotName]
	if !strings.Contains(got, `"jsonrpc":"2.0"`) {
		t.Errorf("the string \"2.0\" came back as something else, so the frame was rewritten:\n  %s", got)
	}
	if !strings.Contains(got, `"id":1`) {
		t.Errorf("the number 1 did not survive the round trip:\n  %s", got)
	}
}

// TestOneObjectIsTheFrameAndTwoValuesAreNot: the rule fires only where there is nothing
// to interpret. One value that is already an object IS the frame; anything else keeps
// the refusal, because there the caller may have meant a name and picking for it would
// be the silent drop the unused-value rule exists to prevent.
func TestOneObjectIsTheFrameAndTwoValuesAreNot(t *testing.T) {
	g := DefaultGrammar()

	one, err := ReadBag(map[string]any{"args": []any{map[string]any{"a": 1}}})
	if err != nil {
		t.Fatalf("read bag: %v", err)
	}
	if got := one.TakeFrame("call s1:0", g); got != "call s1:0 $1" {
		t.Errorf("one object did not become the frame: %q", got)
	}

	two, err := ReadBag(map[string]any{"args": []any{"a", "b"}})
	if err != nil {
		t.Fatalf("read bag: %v", err)
	}
	if got := two.TakeFrame("call s1:0", g); got != "call s1:0" {
		t.Errorf("two values were guessed at: %q", got)
	}

	// A `$` anywhere means the caller already decided, so nothing is appended.
	named, err := ReadBag(map[string]any{"vars": map[string]any{"F": map[string]any{"a": 1}}})
	if err != nil {
		t.Fatalf("read bag: %v", err)
	}
	if got := named.TakeFrame("call s1:0 $F", g); got != "call s1:0 $F" {
		t.Errorf("a line that names its own frame was rewritten: %q", got)
	}

	// A verb that declares no verbatim payload is not a frame carrier.
	if got := named.TakeFrame("ls", g); got != "ls" {
		t.Errorf("a non-frame verb took the table as its payload: %q", got)
	}
}

// TestAFrameTableInAPipelineFillsTheLeftStatement pins where the appended reference
// goes when the line is a pipeline.
//
// THE REFERENCE IS THE LEFT VERB'S PAYLOAD. Appending it to the end of the line put it
// after `| write … file <path>`, where it filled a value of the sink and the whole line
// was refused for a reference in a word nobody reads — so the one shape the table route
// exists to make easy (`call ext:x tool | write internal file /tmp/dump.json` with the
// arguments as the table) could not be written that way at all.
func TestAFrameTableInAPipelineFillsTheLeftStatement(t *testing.T) {
	g := DefaultGrammar()
	line := "call ext:adb ui_dump | write internal file /tmp/dump.json"

	bag, err := ReadBag(map[string]any{"args": map[string]any{"q": "why"}})
	if err != nil {
		t.Fatalf("read bag: %v", err)
	}
	if got, want := bag.TakeFrame(line, g), "call ext:adb ui_dump $"+frameSlotName+" | write internal file /tmp/dump.json"; got != want {
		t.Errorf("the frame did not land on the call:\n got %q\nwant %q", got, want)
	}

	one, err := ReadBag(map[string]any{"args": []any{map[string]any{"a": 1}}})
	if err != nil {
		t.Fatalf("read bag: %v", err)
	}
	if got, want := one.TakeFrame(line, g), "call ext:adb ui_dump $1 | write internal file /tmp/dump.json"; got != want {
		t.Errorf("the object did not land on the call:\n got %q\nwant %q", got, want)
	}

	// A `|` that is not a declared pairing is not a pipeline this vocabulary reads, so
	// nothing is inserted in front of it: the line is refused by the grammar either way.
	if got, want := one.TakeFrame("call ext:adb ui_dump | grep x", g), "call ext:adb ui_dump | grep x $1"; got != want {
		t.Errorf("a non-pairing pipe moved the reference: %q", got)
	}
}

// TestTheTableShapesAreCheckedBeforeAnythingRuns: every refusal names the entry that is
// wrong, and all of them happen while the line is still unexecuted.
func TestTheTableShapesAreCheckedBeforeAnythingRuns(t *testing.T) {
	for _, c := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"a bare string is not a list", map[string]any{"args": "pwd"}, "args must be a list of values"},
		{"a digit key names nothing", map[string]any{"args": map[string]any{"1": "x"}}, "looks positional"},
		{"one name in two tables", map[string]any{
			"vars":    map[string]any{"N": "a"},
			"secrets": map[string]any{"N": "b"},
		}, "defined in both vars and secrets"},
		{"a secret is text", map[string]any{"secrets": map[string]any{"N": 1}}, "must be a string"},
		{"vars must be an object", map[string]any{"vars": "x"}, "must be an object"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := ReadBag(c.args)
			if err == nil {
				t.Fatalf("accepted %v", c.args)
			}
			if !strings.Contains(err.Msg, c.want) {
				t.Errorf("refusal does not say %q:\n%s", c.want, err.Msg)
			}
		})
	}
}

// TestTheTableRouteIsDeclaredPerVerb pins why the permission is a declaration.
//
// TakeFrame used to fire for every verb that declared `PayloadSpan: SpanVerbatim`.
// That answers "does a shell read this text", which is a question about quoting — and
// it happened to be true of `call`, so the route worked for the one verb that needed it
// and for no stated reason. The two questions have to be separate, because the shape
// this route creates is irreversible in one direction: a verb that treats its table as
// its payload WRITES THAT TABLE TO ITS DESTINATION, so a caller that meant "these are
// my arguments" gets them stored as prose.
//
// So: a verb that wants the route says so, and a verb that does not is unaffected even
// when it declares a verbatim payload.
func TestTheTableRouteIsDeclaredPerVerb(t *testing.T) {
	bag, err := ReadBag(map[string]any{"args": map[string]any{"q": "why", "a": "because"}})
	if err != nil {
		t.Fatalf("read bag: %v", err)
	}

	// A data verb that declares a VERBATIM payload but not the table route: its payload
	// is a document, yet its arguments are still arguments.
	g := NewGrammar([]Op{
		{Name: "frame", Kind: KindPayload, Target: true, PayloadSpan: SpanVerbatim,
			Usage: "frame <peer> $1"},
		{Name: "round", Kind: KindPayload, Target: true, TargetOptional: true,
			PayloadType: PayloadVar, PayloadSpan: SpanVerbatim, TableIsPayload: true,
			Usage: "round [<tree>] $ROUND"},
	})
	if got := bag.TakeFrame("frame s1:0", g); got != "frame s1:0" {
		t.Errorf("a verb that did not declare the route took the table anyway: %q", got)
	}

	// The one that declared it does, and the round's own table becomes its payload.
	got := bag.TakeFrame("round", g)
	if !strings.HasSuffix(got, " $"+frameSlotName) {
		t.Fatalf("the declaring verb did not take the table: %q", got)
	}
	if !strings.Contains(bag.Named[frameSlotName], `"q":"why"`) {
		t.Errorf("the table was not carried as the payload: %s", bag.Named[frameSlotName])
	}

	// And the shipped table still routes `call`, which is the verb that motivated it.
	callBag, err := ReadBag(map[string]any{"args": map[string]any{"method": "tools/list"}})
	if err != nil {
		t.Fatalf("read bag: %v", err)
	}
	if got := callBag.TakeFrame("call s1:0", DefaultGrammar()); !strings.HasSuffix(got, " $"+frameSlotName) {
		t.Errorf("call stopped taking the table as its frame: %q", got)
	}
}

// TestTheTableRouteRequiresADocumentPayload is the declaration's own half-check.
//
// `TableIsPayload` says "with no reference in cmd, my arguments ARE my payload". The
// only destination where that sentence is safe is one where the payload is a DOCUMENT a
// shell never reads — because at a shell-line destination "my arguments are my payload"
// means "my arguments are the command", which is the failure the whole protocol is built
// to prevent. So the two declarations travel together: a verb may not open the table
// route while declaring that a shell reads what arrives.
func TestTheTableRouteRequiresADocumentPayload(t *testing.T) {
	g := DefaultGrammar()
	for _, op := range g.Ops() {
		if !op.TableIsPayload {
			continue
		}
		if op.PayloadSpan != SpanVerbatim {
			t.Errorf("%s takes the whole table as its payload but its payload span is %v, not SpanVerbatim: "+
				"the caller's arguments would arrive as a command line", op.Name, op.PayloadSpan)
		}
	}
	if op, ok := g.Lookup("call"); !ok || !op.TableIsPayload {
		t.Errorf("call is the verb the table route exists for, and it stopped declaring it")
	}
}
