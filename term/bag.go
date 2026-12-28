package term

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Bag is the substitution table a call's arguments describe.
//
// IT IS THE VOCABULARY OF `cmd`'S COMPANION ARGUMENTS, not of the reply: `vars`,
// `secrets` and `args` say what the `$` references in one command line mean. An
// implementation that reads them by hand has to get three things right — which
// shapes are legal, what text a value becomes, and which values are still the
// types the caller sent — and each of them has a refusal attached that a caller
// only sees when it is wrong.
//
//	bag, err := term.ReadBag(args)      // vars, secrets, args
//	line = bag.TakeFrame(line, g)       // `call` with no reference takes the table
//	file, err := t.Parse(line, bag.Subst())
//
// # Two shapes for one table
//
// `args` is positional (`$1`, `$2`, …) as a list and named (`$NAME`) as an object.
// The object form exists because `call s1:0 $FRAME` with `args: {"FRAME": {…}}`
// carries a JSON frame as the object it is, where the list form made the caller
// write that frame as a quoted string inside `cmd` and get the quoting wrong. A
// digit-only key is refused: `$1` is positional, so that entry would name
// something no reference can reach.
//
// A string value is verbatim; every other value is its compact JSON. That one
// line is the whole value rule, and it is what keeps this from guessing.
type Bag struct {
	// Named is the table `$NAME` expands from: `vars`, `secrets`, and the object
	// form of `args`, merged. One name, one value — a name defined in two of them
	// is refused rather than resolved by whichever table was read last.
	Named map[string]string
	// Pos is the table `$1`, `$2`, … expand from, in order.
	Pos []string
	// Secrets is the subset of Named that came from `secrets`. It is the same
	// table — a `$NAME` is a `$NAME` — kept apart only because a reply must not
	// echo one back (the statement's own text carries the expansion).
	Secrets map[string]string
	// Raw holds the values of `vars` and the object form of `args` as the JSON
	// they arrived as, before valueText turned each one into text.
	//
	// IT EXISTS BECAUSE TEXT IS NOT ENOUGH INFO TO RE-ENCODE FROM. TakeFrame has
	// to turn a table of values back into a frame, and a string that LOOKS like a
	// JSON literal — the `"2.0"` in every `{"jsonrpc":"2.0",…}` — is
	// indistinguishable from the number 2.0 once both are the text `2.0`. One pass
	// of decode-then-marshal over it sent `{"jsonrpc":2.0,…}` to the peer: valid
	// JSON, wrong type, and the peer answered a parse error about a frame the
	// caller never wrote. Named is still the substitution table (that is what the
	// parser reads); this is the same values kept as types, for the one caller
	// that re-encodes them.
	Raw map[string]any
}

// Subst is the substitution table this bag fills: the form Parse takes.
func (b Bag) Subst() Subst { return Subst{Named: b.Named, Pos: b.Pos} }

// ReadBag reads `vars`, `secrets` and `args` out of a call's arguments.
//
// An absent or null table is empty, which Parse reads as "substitute nothing".
// Everything that is present is checked here, before anything runs: a caller that
// sent an unusable table learns which entry is wrong while its line is still
// unexecuted.
func ReadBag(args map[string]any) (Bag, *Error) {
	var b Bag
	vars, derr := readNamedArg(args, "vars", true)
	if derr != nil {
		return Bag{}, derr
	}
	secrets, derr := readNamedArg(args, "secrets", false)
	if derr != nil {
		return Bag{}, derr
	}
	named, derr := mergeNamed(vars, secrets, "vars", "secrets")
	if derr != nil {
		return Bag{}, derr
	}
	b.Named, b.Secrets = named, secrets
	b.Raw = rawTableOf(args)
	pos, argNames, derr := readArgsArg(args)
	if derr != nil {
		return Bag{}, derr
	}
	b.Pos = pos
	if len(argNames) > 0 {
		// THE OBJECT FORM JOINS THE SAME TABLE as vars, so "one reference, one
		// value" stays one rule.
		merged, derr := mergeNamed(argNames, b.Named, "args", "vars/secrets")
		if derr != nil {
			return Bag{}, derr
		}
		b.Named = merged
	}
	return b, nil
}

// TakeFrame lets a verb whose payload is a frame take that frame from the bag
// WITHOUT a name, and returns the line to parse.
//
// THE PROBLEM IT SOLVES IS ESCAPING, not typing. A peer frame is JSON: nested
// braces, quotes inside strings, and — for `Runtime.evaluate` — a JavaScript
// expression full of both. Writing it into `cmd` means writing it into a shell
// line, so every quote has to be escaped against a grammar that also treats `$`
// and `|` specially; naming it (`call s1:0 $FRAME` with `vars: {"FRAME": {…}}`)
// works, but the caller has to invent a name for a value it uses once, and
// inventing a name is the step where a forgetful caller gets "cmd never
// references FRAME".
//
// So: a line whose verb DECLARES that a no-reference call takes the table as its
// payload (see Op.TableIsPayload), that references NOTHING, and whose table holds
// exactly ONE value that is already an object has no ambiguity to resolve — that
// value IS the frame. It is appended as the last argument, which is the slot the
// json-args form already occupies for `call <session> mcp:<n> <tool> [<json-args>]`,
// so both shapes land in the same place.
//
// WHY THE PERMISSION IS A DECLARATION, NOT A SPAN MODE. It used to fire for every
// verb declaring `PayloadSpan: SpanVerbatim`, which answers a different question
// ("does a shell read this text") and was therefore a reason unrelated to tables —
// and the same inference hid the route from a data verb that declared no span at all.
// The verbs that may take a table here are the ones whose payload is a DOCUMENT (a
// frame, a round), because that is the only destination where "the arguments ARE the
// payload" cannot turn a caller's flags into stored prose.
//
// NOTHING ELSE IS GUESSED. Two values, or a value that is not an object, keep the
// existing refusal: there the caller may have meant a name, and picking for it
// would be the silent drop that rule exists to prevent. A `$` anywhere in the line
// means the caller already decided.
//
// A nil Grammar means the DefaultGrammar, the same rule Lookup follows.
func (b *Bag) TakeFrame(cmd string, g *Grammar) string {
	if strings.Contains(cmd, "$") || len(b.Named)+len(b.Pos) == 0 {
		return cmd
	}
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return cmd
	}
	op, known := g.Lookup(fields[0])
	if !known || !op.TableIsPayload {
		return cmd
	}
	// ONE POSITIONAL VALUE THAT IS ALREADY AN OBJECT is the frame, unchanged: that
	// is the `[<json-args>]` argument of `call <session> mcp:<n> <tool>`.
	if len(b.Pos) == 1 && isJSONObject(b.Pos[0]) {
		return insertFrameRef(cmd, g, "$1")
	}
	// OTHERWISE THE WHOLE TABLE IS THE FRAME, key for key. This is the shape a
	// client sends without thinking: the call it wants to make, written as the
	// arguments it would pass. Nothing is interpreted — a value that is JSON stays
	// JSON, anything else arrives as the string it is — because the frame is the
	// caller's, and this function's only job is to stop it from having to be
	// escaped into a command line.
	if len(b.Named) == 0 || len(b.Raw) == 0 {
		return cmd
	}
	// THE VALUES COME FROM Raw, NOT FROM THE TEXT (see Raw).
	frame := make(map[string]any, len(b.Named))
	for name, text := range b.Named {
		if raw, ok := b.Raw[name]; ok {
			frame[name] = raw
			continue
		}
		frame[name] = text
	}
	encoded, err := json.Marshal(frame)
	if err != nil {
		return cmd
	}
	b.Named = map[string]string{frameSlotName: string(encoded)}
	return insertFrameRef(cmd, g, "$"+frameSlotName)
}

// insertFrameRef appends a reference at the end of the statement the frame-carrying
// verb owns, which is BEFORE the `|` when the line is a pipeline.
//
// THE REFERENCE FILLS THE LEFT VERB'S PAYLOAD, so appending it to the end of the line
// put it after `| write … file <path>` instead — where it filled a value of the sink
// and the whole line was refused for a reference in a word nobody reads. A caller's
// table is the frame of the CALL, so that is the statement it goes into; the sink's
// path is the caller's own words and takes nothing from the table.
func insertFrameRef(cmd string, g *Grammar, ref string) string {
	if cut := pipeCutInLine(cmd, g); cut >= 0 {
		return strings.TrimRight(cmd[:cut], " \t") + " " + ref + " " + strings.TrimLeft(cmd[cut:], " \t")
	}
	return strings.TrimRight(cmd, " \t") + " " + ref
}

// pipeCutInLine returns the byte offset of the `|` that separates the two statements of
// a declared pairing, or -1 when the line has no such operator.
//
// IT ASKS THE GRAMMAR, not the text: the words either side must name a pairing the
// vocabulary declares. A `|` inside a payload (`run h:1 $1 | wc -l`) belongs to the
// remote shell, and a `|` between two verbs that are not a pair is a refusal — in both
// cases the line has no pipeline for a frame to be inserted before.
func pipeCutInLine(cmd string, g *Grammar) int {
	cut, quote := -1, byte(0)
	for i := 0; i < len(cmd) && cut < 0; i++ {
		c := cmd[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '|' && (i+1 >= len(cmd) || cmd[i+1] != '|') && (i == 0 || cmd[i-1] != '|'):
			cut = i
		}
	}
	if cut < 0 {
		return -1
	}
	left, right := strings.Fields(cmd[:cut]), strings.Fields(strings.TrimLeft(cmd[cut+1:], "&"))
	if len(left) == 0 || len(right) == 0 {
		return -1
	}
	l, r := strings.Trim(left[0], "'\""), strings.Trim(right[0], "'\"")
	for _, p := range g.PipePairs() {
		if p[0] == l && p[1] == r {
			return cut
		}
	}
	return -1
}

// frameSlotName is the reference TakeFrame appends when the table itself is the
// frame. A caller that wrote `$__frame` already sent a `$`, so the two cannot
// collide.
const frameSlotName = "__frame"

// isJSONObject reports whether a value's text is an object, not a bare string or
// number: the rule above only fires when there is nothing to interpret, and a call
// whose only value is `"yes"` is a caller who forgot the name, not one who sent a
// frame.
func isJSONObject(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") && json.Valid([]byte(trimmed))
}

// rawTableOf returns the two tables that feed the named half — the `vars` object
// and the object form of `args` — as the JSON values the caller sent.
//
// IT IS A COPY, AND THAT IS THE POINT: valueText has already flattened both tables
// into text for substitution, and re-encoding text cannot tell `"2.0"` from `2.0`.
func rawTableOf(args map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{"vars", "args"} {
		if obj, ok := args[key].(map[string]any); ok {
			for name, value := range obj {
				out[name] = value
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// readArgsArg reads the positional values.
//
// A BARE STRING IS STILL REFUSED: `args: "pwd"` and `args: ["pwd"]` would then be
// the same request spelled two ways, and a caller that wrote a shell-looking string
// would never learn that its quoting reached the server as data.
func readArgsArg(args map[string]any) ([]string, map[string]string, *Error) {
	raw, present := args["args"]
	if !present || raw == nil {
		return nil, nil, nil
	}
	switch v := raw.(type) {
	case []any:
		out := make([]string, len(v))
		for i, e := range v {
			s, derr := valueText(e)
			if derr != nil {
				return nil, nil, &Error{Msg: "args[" + strconv.Itoa(i) + "]: " + derr.Msg}
			}
			out[i] = s
		}
		return out, nil, nil
	case map[string]any:
		out := make(map[string]string, len(v))
		for k, e := range v {
			if isPositionalName(k) {
				return nil, nil, &Error{Msg: "args key " + strconv.Quote(k) + " looks positional: " +
					"`$" + k + "` is the " + k + "th value of an ar" + "ray, so this entry would name something no " +
					"reference can reach. Put positional values in a list (`args: [\"first\", \"second\"]`), or " +
					"give this one a name (`args: {\"row\": …}`)"}
			}
			s, derr := valueText(e)
			if derr != nil {
				return nil, nil, &Error{Msg: "args[" + strconv.Quote(k) + "]: " + derr.Msg}
			}
			out[k] = s
		}
		return nil, out, nil
	}
	return nil, nil, &Error{Msg: "args must be a list of values (positional: $1, $2, …) or an object of " +
		"values by name (named: $NAME), got " + ValueKind(raw) + "; write it as [\"first\", \"second\"] or " +
		"{\"FRAME\": {…}}"}
}

// readNamedArg reads one named-value dictionary: vars or secrets.
//
// The two are the same mechanism with one difference — where the values are
// RECORDED — so one function reads both and they are merged into a single
// substitution table. Keeping the reader single is what stops the two tables from
// drifting apart in what they accept.
//
// Keys must be strings, and the value rule is the argument's:
//
//   - `vars` takes the same values `args` does: a string verbatim, anything else
//     as its compact JSON. A frame is one object either way, and refusing it in
//     this spelling only taught the caller to hand-escape JSON.
//   - `secrets` stays string-only. A credential is text; accepting an object there
//     would be accepting a shape nothing needs and inviting a log line that says
//     "<map>" where a value was meant.
func readNamedArg(args map[string]any, name string, allowValues bool) (map[string]string, *Error) {
	raw, present := args[name]
	if !present || raw == nil {
		return nil, nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, &Error{Msg: name + " must be an object of name: value pairs, got " + ValueKind(raw)}
	}
	out := make(map[string]string, len(obj))
	for k, v := range obj {
		if k == "" {
			return nil, &Error{Msg: name + " has an entry with an empty name; every key must name the variable it fills"}
		}
		if !allowValues {
			s, isString := v.(string)
			if !isString {
				return nil, &Error{Msg: name + "[" + k + "] must be a string, got " + ValueKind(v)}
			}
			out[k] = s
			continue
		}
		s, derr := valueText(v)
		if derr != nil {
			return nil, &Error{Msg: name + "[" + k + "]: " + derr.Msg}
		}
		out[k] = s
	}
	return out, nil
}

// mergeNamed folds two tables into the one that expands `$NAME`.
//
// ONE TABLE, TWO RECORDS. Which table a name came from changes nothing about the
// substitution, and only the log tells them apart. A name defined in both is
// refused rather than resolved by precedence: the caller wrote two values for one
// reference, and any rule picked here would be a silent choice between them.
//
// THE NAMES ARE ARGUMENTS so the refusal can say which two tables collided: the
// same rule covers vars+secrets and the named form of args, and a message that
// named the wrong pair would send the caller to edit the table it did not
// duplicate.
func mergeNamed(first, second map[string]string, firstName, secondName string) (map[string]string, *Error) {
	for name := range second {
		if _, both := first[name]; both {
			return nil, &Error{Msg: "the name " + name + " is defined in both " + firstName + " and " +
				secondName + "; a reference has one value, so put it in the table whose record you want"}
		}
	}
	if len(second) == 0 {
		return first, nil
	}
	if len(first) == 0 {
		return second, nil
	}
	out := make(map[string]string, len(first)+len(second))
	for k, v := range first {
		out[k] = v
	}
	for k, v := range second {
		out[k] = v
	}
	return out, nil
}

// valueText renders one argument value as the text a reference expands to.
//
// A string is the text itself. Every other JSON value goes through json.Marshal,
// which is both the compact spelling and the one the caller wrote: nothing here
// reorders a map, adds whitespace or stringifies a number by hand. Object key order
// is not the caller's, and that is fine: encoding/json sorts keys, so the text is
// deterministic even though the object arrived through a parse that had no order to
// keep.
func valueText(v any) (string, *Error) {
	if s, ok := v.(string); ok {
		return s, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", &Error{Msg: "value cannot be written as JSON: " + err.Error()}
	}
	return string(raw), nil
}

// isPositionalName reports whether a name is also a positional reference number.
func isPositionalName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ValueKind names what the caller actually sent, so a refusal is actionable: "an
// object" says what to change, `map[string]interface {}` says what Go saw.
func ValueKind(raw any) string {
	switch raw.(type) {
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case []any:
		return "an array"
	case map[string]any:
		return "an object"
	}
	return fmt.Sprintf("%T", raw)
}
