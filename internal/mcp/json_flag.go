package mcp

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// A JSON-VALUED FLAG TAKES ITS VALUE AS DATA, NEVER AS COMMAND-LINE TEXT.
//
// The command line is split into words before anything reads it, so an object written
// into it survives only while its quoting does: `--headers {"a":"b"}` loses the quotes to
// the word splitter and arrives as `{a:b}`, which is not JSON. Single quotes repair that
// (`--headers '{"a":"b"}'`), and the repair is the trap — it has to be right twice, in the
// line and in the JSON, and every miss costs a turn. It is the same rule as `call`'s frame
// (see checkPayloadType), so it gets the same three doors, and the literal is refused so a
// caller finds them.
//
// THE LITERAL IS REFUSED IN THE PARSER, not here. By the time a handler runs, `$F` has
// been expanded into the very bytes a literal would have produced, and the two are
// indistinguishable; the parser still holds the caller's own text, so that is the only
// place the question can be asked. What remains for this file is the third door — the file.
//
// THIS IS A SEPARATE FILE because the two readers live in term_generated.go, whose name
// says "the table writes this". It does not (nothing generates it), but keeping behaviour
// out of a file other people expect to regenerate is cheaper than re-explaining that.

// jsonFlagValue resolves one JSON-valued flag: `@path` reads the bytes from disk, and
// anything else is returned as written (a variable has already been expanded by the time
// a handler sees it).
//
// THE FILE FORM EXISTS BECAUSE A FRAME HAS ONE. `call --file /tmp/frame.json` was added
// for a frame too big to type; a headers map or a targets list has the same ceiling and no
// smaller spelling. Before this, `--headers @/tmp/h.json` reached json.Unmarshal as the
// literal text "@/tmp/h.json" and was refused as "not a JSON object" — a refusal that named
// the syntax and hid the door.
func jsonFlagValue(v string) (string, error) {
	s := strings.TrimSpace(v)
	if !strings.HasPrefix(s, "@") {
		return v, nil
	}
	return readJSONFile(strings.TrimSpace(s[1:]))
}

// readJSONFile reads a JSON document after the line is parsed, so no quoting layer touches
// the bytes.
//
// THE PATH IS NAMED IN EVERY FAILURE, because a caller that wrote a path and got a JSON
// syntax error needs to know which of the two it got wrong. An empty file is refused by
// name rather than parsed: "unexpected end of JSON input" does not contain the fix, and the
// fix is one word.
func readJSONFile(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("a value starting with @ names a file, and this one names none: " +
			"write @/tmp/values.json, or pass the JSON as a variable")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("cannot read %q: %w", path, err)
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return "", fmt.Errorf("%q is empty, so there is no JSON in it", path)
	}
	return string(b), nil
}
// extensionOnlyFlags are declared on create/edit because those verbs cover three kinds —
// host, ext and alias — while only `ext` reads them.
var extensionOnlyFlags = []string{"headers", "targets", "forwards", "values", "template", "url",
	"command", "args", "allow", "paths", "termcp-tool", "resident", "idle-timeout"}

// refuseExtensionOnlyFlags names a flag that this KIND does not read.
//
// THE FLAG LIST IS PER-VERB, NOT PER-KIND, and that is the defect this answers: `create
// host x --headers $F` parsed, reached a handler that never looks at `headers`, saved the
// host, and answered 200. The value was gone and the reply said it worked — the same silent
// drop the ext handler's own comments describe, one kind over.
//
// IT IS A REFUSAL RATHER THAN A CAPABILITY, because there is nothing to build: a host is a
// connection profile and a tunnel belongs to a session or an extension. Accepting the flag
// and storing nothing is the one answer that cannot be noticed.
//
// THE MESSAGE NAMES WHAT DOES TAKE IT, which is the difference between "you cannot" and
// "here is where". A caller that wanted a tunnel under a profile has `open <session>
// forward`, and that is one word away.
func refuseExtensionOnlyFlags(stmt directive.Statement, kind string) *envelope.Slot {
	for _, name := range extensionOnlyFlags {
		if _, ok := stmt.Flag(name); !ok {
			continue
		}
		body := "--" + name + " is not read on `" + stmt.Op + " " + kind + "`: this flag is declared for an " +
			"extension template, and a " + kind + " would save without it. Nothing was changed.\n" +
			"  what takes it: create ext|edit ext <name> --" + name + " …\n"
		if name == "forwards" {
			body += "  a tunnel under a connection: open <session> forward --local-port … --remote-host …\n"
		}
		return &envelope.Slot{Code: 400, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": "invalid_argument",
		}, Body: body}
	}
	return nil
}
