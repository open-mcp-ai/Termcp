// Package directive turns the single-entry `term` tool's `cmd` string into
// statements: which directive, which target, which flags, and — the part that
// must not be re-derived anywhere — the payload, taken as a SLICE OF THE SOURCE
// rather than re-assembled from parsed words.
//
// It parses with the real shell grammar (mvdan.cc/sh/v3/syntax) and never
// evaluates: `$HOME` in a payload is not expanded here, it is handed to the
// shell that will expand it. The rule that makes the whole format work is the
// one in the issue that produced this package: every word in `cmd` must be a word
// the shell itself can parse. `#` is a comment character, so a locator can never
// start with one — `run #a1f3:1 'x'` parses to just `run`, and that is reported
// as an error rather than silently fixed up.
//
// Two shapes exist, and the difference is a property of the directive:
//
//	payload  (run, alias):        everything after the target is raw bytes
//	flags    (key, read, file, …): --name[=value] after the target
//
// `pipe`/`pty` are payload directives whose `--argv` flag takes the REST of the
// statement: an argv is a word list (`--argv sh -c 'echo hi'`), and reading only
// the word after the flag would silently drop the program's arguments.
//
// Flags go AFTER the target, never before: `key --repeat 3 a1f3:1 up` is
// rejected, because a flag in second position breaks the one positional rule the
// whole syntax rests on ("word 2 is the target").
package directive

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"

	"github.com/open-mcp-ai/termcp/term/locator"
)

// DetectRawControl scans a command line for raw control bytes that the terminal
// would act on (submit, interrupt, suspend, EOF) rather than print.
//
// IT DOES NOT EXCLUDE QUOTED SECTIONS, and that is the correction: this used to skip
// anything inside `'…'` or `"…"` on the theory that a quoted byte is the caller's
// data. It is the caller's data to the SHELL — but the byte reaches the TERMINAL
// first, and the line editor does not parse quotes. Measured: `run h:1 echo 'a␍b'`
// with a quoted carriage return left PowerShell at its continuation prompt `>>`,
// ran something the caller never asked for, and answered 200. A quoted control byte
// is exactly as dangerous as an unquoted one, so there is no quoting rule to apply
// here — only "a raw control byte in the line is refused unless the caller says
// otherwise".
//
// The bytes checked are the C0 control set (< 0x20), excluding the two that are
// whitespace to every layer: TAB (0x09) and newline (0x0a), the latter being this
// protocol's own statement separator. Everything else — CR (0x0d), Ctrl-C (0x03),
// Ctrl-D (0x04), Ctrl-Z (0x1a), ESC (0x1b), NUL (0x00) — is a terminal action.
func DetectRawControl(src string) (byte, string, bool) {
	for i := 0; i < len(src); i++ {
		b := src[i]
		if b < 0x20 && b != '\t' && b != '\n' {
			return b, controlByteName(b), true
		}
	}
	return 0, "", false
}

// controlByteName names a control byte for the rejection message.
func controlByteName(b byte) string {
	switch b {
	case '\r':
		return "carriage return (\\r, 0x0d)"
	case 0x00:
		return "NUL byte (0x00)"
	case 0x03:
		return "Ctrl-C (0x03, interrupt)"
	case 0x04:
		return "Ctrl-D (0x04, EOF)"
	case 0x1a:
		return "Ctrl-Z (0x1a, suspend)"
	case 0x1b:
		return "ESC (0x1b, terminal escape sequence)"
	default:
		return fmt.Sprintf("control byte 0x%02x", b)
	}
}

// SessionTargetProblem is the message for a target that names a channel where a
// container was required.
//
// It names the two spellings that do what the caller probably meant, because "you
// gave me a channel" alone leaves them guessing which of close/rm applies: `close`
// takes a channel and stops it, `rm` takes a session and erases the record.
func SessionTargetProblem(op Op, target string) string {
	return op.Name + " needs a SESSION, not the channel \"" + target + "\". " +
		"A channel address names one shell inside a session; this directive acts on the " +
		"container. To stop a single channel use `close " + target + "`; to erase the " +
		"whole session use its id without the `:N` suffix (`ls` prints it in the first column)."
}

// ChannelTargetProblem is the message for a target that names a container where a
// channel was required.
//
// It is exported because the same refusal happens at two layers — the parser and
// the dispatch entry — and the two must say the same thing. It names `ls` and the
// shape rather than just rejecting, because "which channel" is answerable in one
// line and an error that only refuses leaves the caller to work it out.
func ChannelTargetProblem(op Op, target string) string {
	msg := op.Name + " needs a CHANNEL, not \"" + target + "\". Run `ls` and use the channel it prints (`<session>:N`); a session is the container, and which of its channels to use is not something this directive will guess."
	// A BARE SESSION LOOKS LIKE THE FIRST CHANNEL TO ANYONE WHO ASSUMES INDEX 0. The
	// spelling `<session>:0` is the one a caller reaches for next, and it is refused for
	// a different reason (a handle with index 0 is the session itself), so the same
	// message is what has to say the indexes start at one.
	if strings.HasSuffix(target, ":0") {
		msg += " Channel indexes START AT 1: `<session>:0` is the session, not a channel, so the first one is `" +
			strings.TrimSuffix(target, "0") + "1`."
	}
	return msg
}

// NamesAChannel reports whether a target explicitly names channels, one per entry.
//
// The rule is one comparison per entry: a handle carries a non-zero channel index.
// That is what `locator.SplitHandle` already decides for every other reader, so a
// target this function accepts is exactly a target the resolvers will read as a
// channel — there is no second spelling to keep in sync.
//
// A COMMA-SEPARATED BATCH is accepted when EVERY entry names a channel: `a:1,b:2`
// is two channels, while `a:1,b` mixes a channel with a container and is refused as
// a whole. All-or-nothing is the same rule a batch already follows everywhere else
// (one bad statement refuses the batch), and it keeps the caller from getting half
// a reply without knowing which half was guessed at.
//
// A bare session id, an entry name and a `#<session>` locator all have index 0 and
// are therefore NOT channel targets. That is the breaking change: `run <session>`
// used to work by falling back to the primary channel, and now it is refused at
// parse time.
// kindWord reports whether the next word names a sub-resource this verb accepts.
//
// Only a DECLARED word counts. A path, a url or a session id may look like anything,
// and quietly promoting one of them to a kind would turn `read a1f3 /etc/passwd`
// into "the file /etc/passwd of session a1f3" when the caller meant the channel read
// whose target they mistyped. Requiring the declaration keeps the reading obvious.
func kindWord(op Op, rest []word) (string, bool) {
	kind, _, ok := kindWordWithKey(op, rest)
	return kind, ok
}

// kindWordWithKey reads a KIND, including the two compact forms that attach a key
// to it: `<peer>:<index>` names one attached session (the same colon a channel uses
// to carry its index), and `<peer>@<targetId>` names a one-shot session on a target.
//
// THEY ARE ONE WORD BECAUSE THEY ARE ONE NODE. `a1f3:1` is a channel, not a session
// plus a suffix; `a1f3 cdp:1` is an attached page, not a peer plus a suffix. Keeping
// the key attached to the kind is what lets the address be copied out of a reply and
// pasted back into the next command.
func kindWordWithKey(op Op, rest []word) (kind, key string, ok bool) {
	if len(op.Kinds) == 0 || len(rest) == 0 {
		return "", "", false
	}
	w := rest[0].text
	if isSentinel(w) {
		return "", "", false
	}
	for _, k := range op.Kinds {
		if k == w {
			return w, "", true
		}
		if strings.HasPrefix(w, k+"@") {
			target := strings.TrimPrefix(w, k+"@")
			if target == "" {
				return "", "", false
			}
			return k, "@" + target, true
		}
		if strings.HasPrefix(w, k+":") {
			// `<kind>:<index>` names a connection; `<kind>:<index>@<target>` names one
			// target inside it. Both are ONE word because they are ONE address — the
			// split happens downstream, where the peer's own state says whether the
			// target exists.
			rest2 := strings.TrimPrefix(w, k+":")
			idx := rest2
			if at := strings.IndexByte(rest2, '@'); at >= 0 {
				idx = rest2[:at]
				if rest2[at+1:] == "" {
					return "", "", false
				}
			}
			if _, isIndex := channelIndexWord(idx); !isIndex {
				return "", "", false
			}
			return k, rest2, true
		}
	}
	return "", "", false
}

// channelIndexWord reports whether word is a bare channel index and returns it
// normalised. Only digits qualify: a channel's key is its position in the session,
// and accepting anything else would let `run a1f3 file` name a channel called "file".
func ChannelIndex(word string) (string, bool) { return channelIndexWord(word) }

func channelIndexWord(word string) (string, bool) {
	w := strings.TrimSpace(word)
	if w == "" {
		return "", false
	}
	for _, r := range w {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	if w == "0" {
		// Channel indices start at 1; 0 would be a name no reply ever prints.
		return "", false
	}
	return w, true
}

// SplitHandleSession returns the session part of an address: `a1f3:2` -> `a1f3`.
//
// IT EXISTS SO A REFUSAL CAN NAME THE CALLER'S OWN SESSION. `close a1f3:1 --all` is
// refused with "write `close a1f3`", and the id there must be the one in the target,
// not a guess from splitting on ':' at each call site — a session id that contains a
// colon would make that guess wrong.
func SplitHandleSession(target string) string {
	return locator.SplitHandle(strings.TrimSpace(target)).SessionID
}

// NamesAChannel reports whether every entry of a (possibly comma-separated) target
// names a channel.
func NamesAChannel(target string) bool {
	entries := strings.Split(target, ",")
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if locator.SplitHandle(entry).Index <= 0 {
			return false
		}
	}
	// An all-empty target is not a channel either.
	return len(entries) > 0 && strings.TrimSpace(target) != ""
}

// word is a parsed argument plus its byte range in the source, so a payload can
// be SLICED instead of re-joined from parts.
//
// lit is the shell's own reading of the word — unquoted, but NOT expanded (no
// `$HOME`, no `$(cmd)`): the parser is forbidden from evaluating. A flag VALUE is
// taken from lit, because `--argv go build ./...` means the program name and its
// arguments, not a string with quotes in it; a payload is taken from the slice,
// because the shell downstream must see the quotes.
type word struct {
	text  string
	lit   string
	start uint
	end   uint
}

// texts returns the words' text, for the positional arguments that follow an
// interpreted payload.
func texts(ws []word) []string {
	out := make([]string, 0, len(ws))
	for _, w := range ws {
		out = append(out, w.lit)
	}
	return out
}

// restOfStatement is everything after the directive word, verbatim.
//
// The slice comes from the source, so it is byte-identical to what the caller
// wrote: this is the same rule the payload follows, and it exists for the one
// statement the parser could not parse — a caller-defined directive, whose meaning
// only the alias table knows.
func restOfStatement(src string, stmt *syntax.Stmt) string {
	start, end := int(stmt.Pos().Offset()), commandEnd(stmt)
	if start < 0 || end > len(src) || start >= end {
		return ""
	}
	text := src[start:end]
	if i := strings.IndexAny(text, " 	"); i >= 0 {
		return strings.TrimSpace(text[i+1:])
	}
	return ""
}

// wordLiteral is the shell's reading of one word: the caller's own bytes with the
// quoting removed, and NOTHING else touched.
//
// The rule is "read the source slice, not the node". `syntax` offers a `Value` on
// every literal, and it is not a byte-faithful copy of what the caller typed:
//
//	quoted CRLF   Value drops the CR   ("a\r\nb" parses to a\nb)
//	quoted CR     Value keeps it
//	$((1+2))      Value does not exist at all
//
// `Value` is the parser's model of what a shell WOULD expand to, which is not what
// this protocol wants: the caller is writing a value, not asking for expansion. The
// source slice at Pos()/End() is the bytes they wrote, so that is what a flag value
// and an interpreted word are read from.
//
// What this replaced lost data in three separate ways, all silent:
//
//   - A `*syntax.DblQuoted` only copied its `*syntax.Lit` children, so anything
//     else inside the quotes vanished: `--data "$HOME/x"` became `/x`, and
//     `--data "A`core`B"` became `AB`.
//   - `partText` INVENTED text for unquoted expansions: `$B` came back as `${B}`
//     and `$((1+2))` as `…` — the parser rewriting the caller's command.
//   - `SglQuoted.Value` and `Lit.Value` drop a CR, so a quoted CRLF lost its CR.
//
// The payload never came through here (it is sliced whole), which is why `run` was
// unaffected by all three while `--data` was mangled by each.
func wordLiteral(src string, w *syntax.Word) string {
	if w == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range w.Parts {
		writeWordPart(&b, src, part)
	}
	return b.String()
}

// writeWordPart appends one part's bytes to b: quotes removed, everything else
// verbatim.
func writeWordPart(b *strings.Builder, src string, part syntax.WordPart) {
	switch p := part.(type) {
	case *syntax.DblQuoted:
		// The quotes are the caller's quoting, so they are dropped; what is INSIDE
		// them is theirs and is copied byte for byte, recursively — including the
		// parts that are not literals.
		for _, inner := range p.Parts {
			writeWordPart(b, src, inner)
		}
	case *syntax.SglQuoted:
		b.WriteString(quotedBody(src, p))
	default:
		// A literal, or a construct the parser must not evaluate ($VAR, $(cmd),
		// `cmd`, $((…)), <(…)). All of them are handed over as the caller spelled
		// them: the parser's job is to hand a value through intact, never to guess
		// at it or to rewrite it into a spelling it likes better.
		b.WriteString(sourceSpan(src, part))
	}
}

// quotedBody is a single-quoted part's bytes without its quotes.
//
// It cannot come from Value: that form drops a CR from a CRLF, so a quoted
// `a\r\nb` arrived as `a\nb` and the caller's line ending was gone.
func quotedBody(src string, q *syntax.SglQuoted) string {
	body := sourceSpan(src, q)
	// $'…' has two bytes of opening delimiter, '…' has one, and both close with one.
	open := 1
	if q.Dollar {
		open = 2
	}
	if len(body) < open+1 {
		return q.Value
	}
	return body[open : len(body)-1]
}

// sourceSpan is a node's own bytes, or "" if the range is not inside src.
//
// The bounds check is not defensive noise: a caller may Parse a slice of a larger
// string, and an out-of-range position must yield no bytes rather than panic in the
// middle of a reply.
func sourceSpan(src string, node syntax.Node) string {
	start, end := int(node.Pos().Offset()), int(node.End().Offset())
	if start < 0 || end > len(src) || start >= end {
		return ""
	}
	return src[start:end]
}

// storeFlag records an explicit value.
//
// Every write goes through here or through a `nil` assignment, so the three states
// (absent / no-value / empty-value) have exactly two spellings in this file and
// neither can be produced by accident.
func storeFlag(flags map[string]*string, key, val string) {
	v := val
	flags[key] = &v
}

// splitFlag reads --name and --name=value.
func splitFlag(word string) (key, val string) {
	trimmed := strings.TrimPrefix(word, "--")
	if key, val, ok := strings.Cut(trimmed, "="); ok {
		return key, val
	}
	return trimmed, ""
}

// restValueFlag reports whether a flag's value is the rest of the statement.
func restValueFlag(op Op, key string) bool {
	for _, f := range op.RestValue {
		if f == key {
			return true
		}
	}
	return false
}

// valuelessFlag reports whether a flag takes no value.
func valuelessFlag(op Op, key string) bool {
	for _, f := range op.Valueless {
		if f == key {
			return true
		}
	}
	return false
}

// allowedFlag reports whether the directive accepts a flag.
func allowedFlag(op Op, key string) bool {
	_, _, ok := flagDomain(op, key)
	return ok
}

// PayloadVar is the one payload type this language declares: exactly one variable
// reference, so the shell line arrives as a VALUE.
const PayloadVar = "var"

// FlagNames returns the declared flags with their value-domain annotation stripped.
//
// THE ANNOTATION IS PART OF THE DECLARATION, NOT PART OF THE NAME. Writing the domain
// into the flag's own entry ("offset:number") is what keeps one list true instead of
// two, but `offset:number` is not a flag anybody can pass — and every surface that
// renders a flag name reads this table. Rendering the raw entries put `--cursor:number`
// in `help read` with an empty description beside it, because the summary table is keyed
// by the name. So the annotation is stripped at the one place names leave this package.
func (op Op) FlagNames() []string {
	out := make([]string, 0, len(op.Flags))
	for _, f := range op.Flags {
		base, _, _ := strings.Cut(f, ":")
		out = append(out, base)
	}
	return out
}

// flagDomain finds a declared flag and returns its name, its domain and whether it is
// declared at all. The domain is written into the flag's own entry ("offset:number"),
// so there is one list to keep true rather than two.
func flagDomain(op Op, key string) (name, domain string, ok bool) {
	for _, f := range op.Flags {
		base, dom, _ := strings.Cut(f, ":")
		if base == key {
			return base, dom, true
		}
	}
	return "", "", false
}

// checkParamDomains refuses a value that is outside the domain its flag declared, and
// it runs AFTER substitution so a value that arrived through $1 is checked too.
//
// IT IS NOT A REPLACEMENT FOR THE HANDLERS' OWN CHECKS, it is the layer above them:
// a handler validates what it needs to do its job, this one catches a value the
// declaration already knew was impossible — and catches it before any handler runs,
// which is the difference between "the reply explains the flag" and "the reply reports
// whatever the handler did with the wrong value".
func checkParamDomains(st Statement, op Op) error {
	for name, v := range st.Flags {
		if v == nil {
			continue
		}
		_, domain, ok := flagDomain(op, name)
		if !ok || domain == "" {
			continue
		}
		kind, values, _ := strings.Cut(domain, "=")
		switch kind {
		case "number":
			if !isNumber(*v) {
				return &Error{Op: op.Name, Msg: "--" + name + " takes a number, got " + strconv.Quote(*v), Usage: op.Usage}
			}
		case "enum":
			if !inList(*v, values) {
				return &Error{Op: op.Name, Msg: "--" + name + " takes one of " + strings.ReplaceAll(values, ",", ", ") +
					", got " + strconv.Quote(*v), Usage: op.Usage}
			}
		case "geometry":
			// --size IS `<rows>x<cols>`, and it used to be parsed by fmt.Sscanf, which
			// returns 0 for anything it does not understand — and the caller of that
			// parser then skipped the values when they were 0. So `--size nonsense`
			// started a terminal at the default size and said nothing.
			if !isGeometry(*v) {
				return &Error{Op: op.Name, Msg: "--" + name + " takes ROWSxCOLS (e.g. 40x120), got " +
					strconv.Quote(*v), Usage: op.Usage}
			}
		case "json":
			// THE SHAPE IS CHECKED HERE, THE CONTENT BY THE HANDLER. A malformed object is a
			// mistake in the CALLER'S OWN TEXT, so it belongs at the layer that still has
			// that text — and checking it here means the refusal arrives with the verb's
			// usage instead of as whatever a decoder said three layers down.
			//
			// THE FILE FORM IS SKIPPED: this layer never touches the filesystem, so it
			// cannot read `@/tmp/v.json` and must not pretend the path is the value. A
			// missing or malformed file is reported where it is read, naming the path.
			//
			// A LITERAL IS ALREADY REFUSED before this runs (see checkPayloadType), so what
			// reaches here is a value that arrived through `$F`/`$1` — the spelling this
			// check exists to keep usable.
			if strings.HasPrefix(strings.TrimSpace(*v), "@") {
				continue
			}
			if !json.Valid([]byte(*v)) {
				// THE VALUE IS QUOTED, NOT PASTED IN. A refusal that ends in the caller's own
				// bytes reads as "here is the thing to paste back", and an invalid fragment is
				// exactly the wrong thing to paste: the first version printed `{not json}`
				// bare, which looks like a value to retry.
				//
				// AND IT NAMES THE MISTAKE THE STRING FORM CAUSES. `vars: {"F": "{\"a\":1}"}`
				// is a STRING, and a string is sent verbatim — including its outer quotes —
				// so a caller who meant an object and wrote one in quotes gets a JSON parse
				// error about a document that looks correct in their editor. That is the one
				// failure this message has to head off, because the fix is invisible from
				// the value alone.
				_, shape, _ := strings.Cut(values, "=")
				return &Error{Op: op.Name,
					Msg: "--" + name + " takes " + jsonShapeWords(shape) + ", and the value it received is not JSON: " +
						strconv.Quote(refusalFirstLine(*v)) +
						"\nThe value arrives as DATA, so these are the CALLER's bytes, and they have to be JSON. " +
						"A string in vars is sent VERBATIM — outer quotes included — so pass the object itself " +
						"(vars: {\"F\": {\"host\": \"pi\"}}), not a string holding one.",
					Usage: op.Usage}
			}
		}
	}
	return nil
}

// isNumber accepts what the numeric flag readers accept: an integer or a decimal,
// with an optional sign. It is deliberately the same shape they parse, so this layer
// cannot pass something they will reject (or reject something they would take).
func isNumber(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	if _, err := strconv.ParseFloat(s, 64); err != nil {
		return false
	}
	return true
}

// isGeometry accepts `<digits>x<digits>`, which is the one shape --size documents.
func isGeometry(s string) bool {
	rows, cols, ok := strings.Cut(strings.ToLower(strings.TrimSpace(s)), "x")
	if !ok {
		return false
	}
	digits := func(v string) bool {
		if v == "" {
			return false
		}
		for i := 0; i < len(v); i++ {
			if v[i] < '0' || v[i] > '9' {
				return false
			}
		}
		return true
	}
	return digits(rows) && digits(cols)
}

func inList(v, list string) bool {
	v = strings.TrimSpace(v)
	for _, allowed := range strings.Split(list, ",") {
		if v == strings.TrimSpace(allowed) {
			return true
		}
	}
	return false
}

// literalWord is a word's text as the SHELL reads it: quotes joined, nothing
// expanded. It is the same reading wordLiteral gives a flag value and an
// interpreted payload, so a word means the same thing in every position.
//
// Two things follow, and both are the point:
//
//   - Quoting a target does not change which target it names: `info 'a1f3:1'` and
//     `info a1f3:1` name the same channel. That matters because quoting is the
//     ONLY way to write a word-initial '#' — unquoted, `#` starts a comment —
//     which is how a `#<session>` locator gets typed into a shell at all.
//   - A word is never reported as the empty string. The previous reading sliced
//     the source and refused anything containing a quote, and its one caller
//     discarded the refusal, so a quoted target parsed to "" and `info '#sid'`
//     answered `Session ” not found`: the quotes silently DELETED the target.
//
// A word that cannot be read without evaluating it (`$VAR`, `$(cmd)`) comes back
// in its source spelling and then fails to resolve visibly. The payload never
// comes through here — it is sliced, because the shell downstream must see the
// quotes.
func literalWord(src string, w *syntax.Word) (string, bool) {
	if w == nil {
		return "", false
	}
	return wordLiteral(src, w), true
}

// takesRestValue reports whether THIS statement carried a flag whose value is the
// rest of the line — the other way a caller hands a whole command line to a directive
// (issue #208.3).
//
// The question is asked about a statement rather than about the op because every
// directive with a RestValue flag makes it optional: `open internal --pty` has no argv
// and must not be blamed for the `&` that ended the line.
func (op Op) takesRestValue(st Statement) bool {
	for _, name := range op.RestValue {
		if _, ok := st.Flag(name); ok {
			return true
		}
	}
	return false
}

// SplitArgv turns a --argv value into the executable and its arguments.
//
// Words are read with the shell's own grammar, so quoting groups the way a
// caller expects (`sh -c "echo hi"` is three words, the third keeping its
// space), but nothing is evaluated. There is no second rule for a value that is
// one quoted word: `--argv 'go build ./...'` is ONE word, exactly as it would be
// in a terminal.
//
// A value that is a command line rather than a word list — a second statement,
// a pipeline, a redirection, an assignment — is an error, not something to feed
// to the program as text.
func SplitArgv(raw string) (string, []string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil, nil
	}
	words, err := shellWords(raw)
	if err != nil {
		return "", nil, err
	}
	if len(words) == 0 {
		return "", nil, nil
	}
	return words[0], words[1:], nil
}

// shellWords parses raw as a single simple command and returns each word's
// literal, with quotes removed and expansions left unexpanded.
func shellWords(raw string) ([]string, error) {
	file, err := syntax.NewParser().Parse(strings.NewReader(raw), "")
	if err != nil {
		return nil, fmt.Errorf("cannot read --argv: %v", err)
	}
	notArgv := fmt.Errorf("%q is a command line, not an argv: --argv takes one program and its arguments, not shell operators; for compound commands pass the whole shell line as a value, e.g. `open <session> --argv sh -c $1` with args=[\"command1 && command2\"], or write a script and run it", raw)
	if len(file.Stmts) != 1 || file.Stmts[0].Background {
		return nil, notArgv
	}
	call, ok := file.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 || len(call.Assigns) > 0 || len(file.Stmts[0].Redirs) > 0 {
		return nil, notArgv
	}
	words := make([]string, 0, len(call.Args))
	for _, w := range call.Args {
		words = append(words, wordLiteral(raw, w))
	}
	return words, nil
}

// hasPayload reports whether this directive takes bytes after its target at all.
//
// IT IS ASKED IN FOUR PLACES — does a statement contribute a raw span, may a payload
// be sliced here, does the error hint apply — and each of them used to spell the
// answer out as `Kind == KindPayload || Kind == KindInterpreted`. That spelling is
// what made a fourth kind a four-line change with a silent failure mode when one copy
// was missed: a directive that takes a payload but is not recognised as one simply
// gets no substitution, and nothing says so.
func (op Op) hasPayload() bool {
	return op.Kind == KindPayload || op.Kind == KindInterpreted
}

// payloadStopsAtWord reports whether a payload is one NAME rather than a command
// line, so it ends at that word instead of running to the end of the statement.
func (op Op) payloadStopsAtWord() bool { return op.Kind == KindInterpreted }

// payloadSpanMode is how a directive's payload region is substituted.
//
// AN UNSET SPAN READS AS A COMMAND LINE. That is the compatibility half of #297: a
// verb that says nothing keeps the shell-line insertion rules it has always had. It
// is NOT the same as declaring SpanCommandLine, and the difference is what #298's
// other half was missing: a `PayloadVar` verb that leaves this unset has not said a
// shell reads the value, so an undefined name there is a misspelling rather than the
// shell's own (see the `value` flag in analyzeSource).
//
// A pipe or pty program takes its argv through a RestValue flag, and that value is a
// word list no matter what the directive's payload would have been — so the flag's
// own rule wins over the declaration.
func (op Op) payloadSpanMode() SpanMode {
	if op.PayloadSpan == SpanUnset {
		return SpanCommandLine
	}
	return op.PayloadSpan
}

// keyIsThePayload reports whether a verb's words after the kind ARE its payload.
//
// `call a1f3 cdp '{"method":"Page.enable"}'` is a peer address followed by a frame,
// and the frame is the whole rest of the statement. Reading the first word as a KEY
// (the rule for `read a1f3 file /etc/passwd`) ate the frame and then answered "needs
// a JSON-RPC frame" about the frame it had just swallowed. A payload verb therefore
// takes its key only in the attached spellings — `cdp:1`, `cdp@ABC123` — where the
// boundary is a colon or an `@`, not a space.
func (op Op) keyIsThePayload() bool {
	return op.Kind == KindPayload || op.Kind == KindInterpreted
}

// flagsOf renders the flags a verb DOES take as one header line, for the refusal that
// just named one it does not.
//
// A caller that typed `get … --bytes` (a `read` flag) has one question: what does this verb
// accept? Answering "unknown flag" and stopping sends it to `help get` — a whole page for
// one line — and a session that measured this spent three 400s in a row guessing instead.
// The list already exists in the table; printing it costs a line and removes the round trip.
func flagsOf(op Op) string {
	if len(op.Flags) == 0 {
		return ""
	}
	names := make([]string, 0, len(op.Flags))
	for _, f := range op.Flags {
		// The declaration carries a domain (`op:enum=stat,…`, `grace:number`); the caller
		// needs the flag, not the grammar the parser reads it with.
		if i := strings.IndexByte(f, ':'); i > 0 {
			f = f[:i]
		}
		names = append(names, "--"+f)
	}
	return op.Name + " takes " + strings.Join(names, " ")
}

// retiredWords names the word a caller most often means, for the spellings that changed or
// that belong to another command's vocabulary. It is a SHORT list on purpose: a suggestion
// engine that guesses wrong is worse than none, because the caller tries the guess.
var retiredWords = map[string]string{
	"delete": "rm",
	"remove": "rm",
	"kill":   "close",
	"list":   "ls",
	"show":   "get",
	"exec":   "run",
	"pipe":   "connect",
	"pty":    "connect",
	"ps":     "ls",
	"echo":   "run",
}

// nearestVerb finds the directive an unknown word was probably meant to be: an exact entry
// in retiredWords, or a name one edit away from a directive that exists (so `conect`,
// `lsit` and `gset` land somewhere instead of on the whole table).
func nearestVerb(name string, g *Grammar) (Op, bool) {
	if g == nil {
		// A nil grammar means "the one this build ships", which is how Lookup reads it too;
		// Ops() answers nil for nil, so a typo would silently get no suggestion.
		g = DefaultGrammar
	}
	if target, ok := retiredWords[strings.ToLower(name)]; ok {
		if op, found := g.Lookup(target); found {
			return op, true
		}
	}
	lower := strings.ToLower(name)
	best, bestDist := Op{}, 3 // two edits at most: one insertion/swap is a typo, three is a guess
	for _, op := range g.Ops() {
		d := editDistance(lower, strings.ToLower(op.Name))
		if d < bestDist {
			best, bestDist = op, d
		}
	}
	// A WORD THAT IS ALL EDITS LONG IS NOT A TYPO (dogfood round 14 W7): `{}` is two
	// edits from `ls` and two bytes long, so "did you mean ls?" was a guess dressed as a
	// correction — a client error that sent `{}` has no verb in it to correct. The
	// suggestion must be strictly shorter than the word it replaces.
	return best, bestDist <= 2 && bestDist < utf8.RuneCountInString(lower)
}

// editDistance is Levenshtein, over short words: a verb name is a handful of bytes, so the
// quadratic table costs nothing and the alternative (a prefix test) misses `rm`/`run`.
func editDistance(a, b string) int {
	if a == b {
		return 0
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, min(cur[j-1]+1, prev[j-1]+cost))
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// firstForm is the first alternative of a usage line (`a   |   b` → `a`).
//
// A suggestion is one line in a header; the whole grammar of the verb it suggests belongs
// to `help <verb>`, and pasting it here turns a typo report into a wall the caller scrolls
// past. The first form is also the commonest one.
func firstForm(usage string) string {
	if i := strings.Index(usage, "   |"); i > 0 {
		usage = usage[:i]
	}
	if utf8.RuneCountInString(usage) > 90 {
		usage = string([]rune(usage)[:87]) + "…"
	}
	return strings.TrimSpace(usage)
}

// jsonShapeWords names a JSON flag's shape in a sentence. `object` and `array` are what
// the declaration writes; anything else is a declaration mistake, and saying "JSON value"
// is still true.
func jsonShapeWords(shape string) string {
	switch shape {
	case "object":
		return "a JSON object"
	case "array":
		return "a JSON array"
	default:
		return "a JSON value"
	}
}
