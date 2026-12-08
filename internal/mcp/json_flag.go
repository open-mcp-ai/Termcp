package mcp

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/sftp"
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

// documentOnlyFlags are what an extension's write accepts, and the list is short on
// purpose: an extension IS a document, and everything it can be is a key in that file.
//
// THE OTHERS ARE NOT "UNIMPLEMENTED FIELDS", they are absent from the grammar on purpose.
// --description, --target, --mode, --op and --link-path are still declared on create/edit
// because host and file read them, so on an ext they would parse and be dropped by a
// handler that never looks at them — the silent write this codebase keeps removing. The
// same goes for every host flag: `create ext x --host 10.0.0.5` used to answer 200.
var documentOnlyFlags = []string{"name", "template", "values", "old-text", "new-text", "apply"}

// refuseNonDocumentFlags names a flag that an extension does not take.
//
// IT IS A REFUSAL RATHER THAN A SILENT DROP, and rather than a grammar error, because the
// flag IS in the grammar for another kind: `--description` on a host is real, so "unknown
// flag" would be a lie about the language. What is true is that an extension has no such
// flag any more — its fields live in config.toml — and that is what the message says.
func refuseNonDocumentFlags(stmt directive.Statement) *envelope.Slot {
	for key := range stmt.Flags {
		allowed := false
		for _, ok := range documentOnlyFlags {
			if key == ok {
				allowed = true
				break
			}
		}
		if allowed {
			continue
		}
		return &envelope.Slot{Code: 400, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": "invalid_argument",
		}, Body: "--" + key + " is not an extension flag: an extension is a DOCUMENT, and every field it " +
			"has is a key in config.toml. Nothing was changed.\n" +
			"  read it:   get ext <name> --template\n" +
			"  change it: edit ext <name> --template $F   # vars: {\"F\": \"<the document, edited>\"}\n" +
			"  install:   create ext <name> --template @config.toml [--values $F]\n" +
			"A flag could not do this without rewriting the file from its values, which drops your comments " +
			"and any key this build does not model."}
	}
	return nil
}

// editDocument replaces one exact place in a stored document and saves the result.
//
// THE REPLACEMENT IS sftp.StreamReplace, not a second implementation of the same rule. A
// caller who learned "exactly once, and the refusal names the count" from
// `write --op replace` must get the same answer here, and one code path is the only way to
// promise that. The document is handed over as a bytes.Reader: the SFTP door streams
// because it cannot assume a file fits in memory, and this door does not need that.
//
// IT GOES THROUGH SaveTemplate, WHICH IS THE WHOLE POINT. The alternative — point the file
// verbs at the extension directory — writes bytes behind the store: no validation, and no
// notifyChange, so the reconciler never learns the file moved and a running extension keeps
// the configuration it started with. Here the same call validates the document and tells
// the reconciler, so a targeted edit takes effect the way a whole-document edit does.
//
// NOT A RE-MARSHAL. The bytes are edited in place and saved verbatim, so a comment beside
// the line that changed is still there afterwards — which is the reason the field flags
// were removed in the first place.
func (s *Server) editDocument(name, oldText, newText string) (sftp.ReplaceReport, error) {
	doc, err := s.extensions.Store().Template(name)
	if err != nil {
		return sftp.ReplaceReport{}, err
	}
	var out bytes.Buffer
	rep, err := sftp.StreamReplace(bytes.NewReader(doc), &out, oldText, newText)
	if err != nil {
		return sftp.ReplaceReport{}, err
	}
	return rep, s.extensions.Store().SaveTemplate(name, out.Bytes())
}

// extensionFlags are the words that mean something only for an extension.
//
// THE FLAG LIST IS PER-VERB, NOT PER-KIND, so on `edit host` they parse and reach a handler
// that never reads them: the host is saved, the reply says 200, and the flag did nothing.
// That is the same silent write this file exists to remove, one kind over — `edit host x
// --template @f.toml` used to answer success and store no document at all.
var extensionFlags = []string{"template", "values", "old-text", "new-text", "apply"}

// refuseExtensionFlagsOnKind names an extension-only flag on a kind that has no document.
func refuseExtensionFlagsOnKind(stmt directive.Statement, kind string) *envelope.Slot {
	for _, key := range extensionFlags {
		if _, ok := stmt.Flag(key); !ok {
			continue
		}
		body := "--" + key + " is an extension flag, and `" + stmt.Op + " " + kind + "` has no document to " +
			"apply it to. Nothing was changed."
		if kind == "host" {
			body += "\n  a connection profile is edited by its own flags: --host --user --port --password " +
				"--private-key --proxy --default-shell and the rest; `help edit` lists them."
		}
		return &envelope.Slot{Code: 400, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": "invalid_argument"}, Body: body}
	}
	return nil
}

// applyNote is what `edit ext <name> --apply` says about what it just did.
//
// THE CALL ANSWERS A QUESTION THE REPLY HAS TO ANSWER TOO: "did it pick up my change?"
// `success: true` cannot, because it is the same word for "the document had moved and the
// extension was rebuilt from it" and "the document was already what it is, so nothing
// happened" — and those are the two answers a caller is trying to tell apart. Which one it
// was is known before the call, so it is stated rather than implied.
func applyNote(wasPending bool) string {
	if wasPending {
		return "applied: config.toml had changed since this extension was brought up, so it was re-read " +
			"and what it holds was rebuilt from the new template.\n\n"
	}
	return "applied: config.toml already said what this extension is doing, so nothing was rebuilt. " +
		"(A change that does not affect behaviour — a comment, a key reordered — is this answer too.)\n\n"
}
