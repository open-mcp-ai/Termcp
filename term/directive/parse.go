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
	"fmt"
	"sort"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Parse reads cmd into statements.
//
// Statements are separated by `;` and newlines — the shell's own sequencing —
// while `&&`, `||` and `|` stay INSIDE a statement's payload. That split is
// deliberate: `run h make && echo ok` is one command whose result the caller
// wants (and one reply slot), whereas `run a:1 'x'; run b:1 'y'` asks two
// questions and gets two slots.
func Parse(src string) (*File, error) { return ParseGrammar(src, Subst{}, nil) }

// ParseWithSubst reads cmd into statements, with the caller's values filled in at
// the two places they can appear: shell syntax, and the directive's own arguments.
//
// WHY SUBSTITUTE AT ALL. A caller that wants to send a payload containing a quote,
// a newline, a semicolon or a carriage return has no way to write it into cmd: every
// one of those either ends the statement or is re-interpreted by the shell that
// eventually receives it. Escaping it is a guessing game about which layer will
// decode it. The table is the way out — the value never appears in the command
// text, so nothing in the command text can mangle it.
//
// It is NOT a process environment: nothing here is exported to the child, a key the
// caller supplies but cmd never mentions is ignored, and a name cmd uses that the
// table does not define is an error rather than an empty expansion.
//
// THE TWO ROLES ARE DIFFERENT AND BOTH ARE NEEDED. A named value (vars) becomes one
// shell WORD, because it is data: `--data $BODY` must not let a newline in BODY
// become a second command. A positional value (args) becomes shell SYNTAX inside a
// payload, because it is a command line: `run h:1 $1` with `pwd; whoami` must run
// two commands, not look for a program called `pwd; whoami`. See Subst.
//
// The substitution is a NODE REPLACEMENT, not a reparse: the parameter expansion's
// byte range is replaced with the value, and every other byte of src stays exactly
// where the caller put it. That keeps the zero-rewrite guarantee the rest of this
// package rests on — the payload is still a slice of the source the caller wrote,
// only with the named holes filled in.
//
// AN UNUSED VALUE IS REFUSED, and that is a change of policy. It used to be allowed
// on the grounds that cmd and the table are two independent inputs and a caller may
// share one table across several calls — but the caller cannot see the difference:
// values it passed and never referenced are dropped in silence, so "I sent three and
// one arrived" and "all three arrived" produce the same reply. The other direction was
// already an error (`vars does not define $X`), and a rule that only fires one way is
// how a table that is wrong by one entry stays wrong.
//
// The cost is that a shared table has to be trimmed per call. That is the cheaper
// mistake: a caller that notices an unused value learns which one it never referenced,
// and nothing has run yet when it is told.
func ParseWithSubst(src string, sub Subst) (*File, error) {
	return ParseGrammar(src, sub, nil)
}

// ParseGrammar is Parse against a caller's vocabulary. A nil grammar means the
// one this build ships, so a caller that adds verbs passes its own and every
// rule that reads a verb — payload shape, target kind, flag domains, the
// right-of-| check — resolves through that table instead.
func ParseGrammar(src string, sub Subst, g *Grammar) (*File, error) {
	if strings.TrimSpace(src) == "" {
		if names := unusedNames(sub, usage{}); len(names) > 0 {
			return nil, &Error{Msg: unusedMessage(names, true)}
		}
		return &File{Empty: true}, nil
	}
	// RAW IS A PROPERTY OF THE PARSE, SO IT NEEDS A FIRST PASS. Which `$N` sits
	// inside a payload cannot be known until the statement is parsed — the payload
	// boundary is what decides — so the first pass is run against the caller's own
	// text only to find those regions, and its failures are not reported: the real
	// parse below is the one that answers.
	//
	// ONE WALK FOR BOTH. The spans (which regions are shell syntax, arithmetic, or
	// here-doc) and the refs (where the `$N` parameter expansions sit and whether an
	// enclosing double-quote owns them) are collected in a single walk over one AST.
	// Running two parses over the same source text only introduced the possibility of
	// them seeing different things.
	raw, refs := analyzeSource(src, g)
	substituted, sentinels, used, err := substitute(src, sub, raw, refs)
	if err != nil {
		return nil, &Error{Msg: "cannot parse cmd: " + err.Error()}
	}
	if names := unusedNames(sub, used); len(names) > 0 {
		return nil, &Error{Msg: unusedMessage(names, false)}
	}
	src = substituted
	parser := syntax.NewParser()
	file, err := parser.Parse(strings.NewReader(src), "")
	if err != nil {
		// A LINE THAT FAILS TO PARSE IS THE ONE PLACE A SOURCE SCAN IS SAFE: nothing
		// legitimate reaches here, so finding `<name>` in the text cannot mistake a
		// caller's data for a page's metasyntax. This is where `connect <host>` and
		// `open <session> mcp <url>` die — the shell parser sees `<` as an input
		// redirect and then has no word for the `>` that follows.
		if ph, ok := firstPlaceholder(src); ok {
			return nil, placeholderError(Op{Name: "cmd"}, ph)
		}
		return nil, &Error{Msg: "cannot parse cmd: " + err.Error() + quoteLayerHint(src, g)}
	}
	// THE FIRST PASS'S OFFSETS ARE NOT REUSED: a raw value is a sentinel of a
	// different length, so they no longer address the same bytes. Nothing after the
	// parse needs them — the payload span is known at parse time, which is exactly
	// what made the raw decision possible in the first place.
	out := &File{}
	for _, stmt := range file.Stmts {
		if stmt == nil || stmt.Cmd == nil {
			continue
		}
		// A `&&`/`||` CHAIN IS SEVERAL DIRECTIVES, NOT ONE PAYLOAD.
		//
		// The shell parser reports `a && b` as a single Stmt holding a BinaryCmd,
		// which is right for shell text and wrong for a directive line: the shell
		// operators were being swallowed into run's payload, so a caller writing
		// `run h:1 make && notify done` got one shell command line instead of two
		// directives with a condition between them.
		//
		// Shell text still arrives intact — through `$1`/`$FOO`, which are replaced
		// with opaque tokens BEFORE this parse, so a `&&` inside a value is part of
		// that token and cannot appear here as an operator.
		for _, part := range flattenCond(stmt) {
			parsed, ok, err := parseStatement(src, part.stmt, sentinels, g)
			if err != nil {
				// The first failure wins: a cmd is one instruction, and reporting the
				// rest of a broken instruction teaches nothing. A directive the caller
				// defined itself (an alias) surfaces as an unknown-directive error
				// carrying Op+Rest, which is what lets the caller resolve it.
				if derr, ok := err.(*Error); ok {
					derr.Parsed = len(out.Statements)
					derr.AfterPayload, derr.TrailingSep = trailingPayloadInfo(out.Statements, part.cond, g)
					// THE SAME `Path` A PARSED STATEMENT CARRIES, so a refusal and a
					// success answer with the same header (`help reply`). Filled here
					// rather than at each return, because a parse failure has exactly
					// one way out and this is it.
					//
					// EXPANDED, NOT SPELLED: this header is the line as it reads after
					// substitution on every other reply, and the table's placeholder
					// is this parser's bookkeeping — a refusal that echoed
					// `{"text":__hole_9f3c_0__}` showed a string the caller never
					// typed and could not match against their own cmd. The ONE
					// exception is a refusal ABOUT the spelling, which set its own
					// Path already (spelledPath): showing the expansion in front of
					// "there is no shell concatenation" displayed the concatenation
					// being refused (dogfood round 14 W3).
					if derr.Path == "" {
						derr.Path = sentinels.expand(statementPath(src, part.stmt))
					}
				}
				return nil, err
			}
			if !ok {
				continue
			}
			// The statement's own punctuation, before anything asks about its shape:
			// a trailing `&` is this language's operator and the payload check has to
			// know that, or `run h:1 $1 &` looks like a payload with an `&` in it.
			parsed.Background = part.stmt.Background

			// WHAT THE PAYLOAD IS, BEFORE IT STOPS BEING A REFERENCE.
			if op, known := g.Lookup(parsed.Op); known {
				if err := checkPayloadType(parsed, sentinels, op); err != nil {
					if derr, ok := err.(*Error); ok {
						derr.Parsed = len(out.Statements)
						if derr.Path == "" {
							derr.Path = sentinels.expand(parsed.Path)
						}
					}
					return nil, err
				}
			}
			filled := sentinels.expandStatement(parsed)
			// WHAT THE VALUE IS, AFTER IT IS THE VALUE. The whole-word rule and the
			// payload rule have to run BEFORE this line, because both are questions
			// about the shape of the caller's text and a hole is still visible there.
			// A domain question is the opposite: `--repeat $1` is a number when the
			// value arrives, and asking before the holes are filled refused it as
			// "got \"__hole_…\"" — every numeric, enum and geometry flag was
			// unreachable through a reference, and the caller was told their 3 was not
			// a number.
			if op, known := g.Lookup(filled.Op); known {
				if err := checkParamDomains(filled, op); err != nil {
					if derr, ok := err.(*Error); ok {
						derr.Parsed = len(out.Statements)
						if derr.Path == "" {
							derr.Path = filled.Path
						}
					}
					return nil, err
				}
			}
			if err := checkTargetKindAfterSubst(filled, g); err != nil {
				if derr, ok := err.(*Error); ok {
					derr.Parsed = len(out.Statements)
					if derr.Path == "" {
						derr.Path = filled.Path
					}
				}
				return nil, err
			}
			// The first statement of the whole cmd has nothing to be conditional on,
			// and a `;`-separated statement starts a fresh chain: flattenCond reports
			// "" for those, so the executor never waits on a result that is not there.
			if len(out.Statements) == 0 {
				filled.Cond = ""
			} else {
				filled.Cond = part.cond
			}
			filled.Background = part.stmt.Background
			out.Statements = append(out.Statements, filled)
		}
	}
	if len(out.Statements) == 0 {
		return &File{Empty: true}, nil
	}
	return out, nil
}

// condPart is one directive in a `&&`/`||` chain: the statement to parse and the
// operator that connects it to the one before it.
type condPart struct {
	stmt *syntax.Stmt
	cond string // "" (unconditional), "&&", "||"
}

// flattenCond splits a shell BinaryCmd into the directives it connects.
//
// `a && b || c` parses as BinaryCmd(||, BinaryCmd(&&, a, b), c), so the left spine
// is the chain in source order: walk X while it is a BinaryCmd with an operator this
// language gives meaning to, then emit the leaves.
//
// ONLY `&&` AND `||` ARE SPLIT. `|` is a pipeline, and a pipeline is one command
// line whose parts run concurrently — there is no "did the left succeed" to gate on,
// so it stays inside the payload. `&` and `;` never reach here: the shell parser
// already made them separate Stmts, which is what makes `;` start a fresh chain.
func flattenCond(stmt *syntax.Stmt) []condPart {
	var parts []condPart
	var walk func(s *syntax.Stmt, cond string)
	walk = func(s *syntax.Stmt, cond string) {
		if b, ok := s.Cmd.(*syntax.BinaryCmd); ok {
			switch b.Op {
			case syntax.AndStmt, syntax.OrStmt:
				walk(b.X, cond)
				op := "&&"
				if b.Op == syntax.OrStmt {
					op = "||"
				}
				walk(b.Y, op)
				return
			}
		}
		parts = append(parts, condPart{stmt: s, cond: cond})
	}
	walk(stmt, "")
	return parts
}

// trailingPayloadOp names the last statement's directive when it was one that
// hands raw bytes to a terminal, or "" when it was not.
//
// It answers one question for the reply: was the caller writing SHELL text when
// the parse broke, or termcp instructions? `run h:1 pwd; whoami` is the first case,
// and the `;` the shell would have accepted is the thing that ended the payload. The
// reply can say so, but only if the parser leaves a mark here — the failing
// statement is a bare word (`whoami`) and carries no trace of what preceded it.
func trailingPayloadInfo(stmts []Statement, currentCond string, g *Grammar) (name, sep string) {
	if len(stmts) == 0 {
		return "", ""
	}
	last := stmts[len(stmts)-1]
	sep = ";"
	if last.Background {
		sep = "&"
	} else if currentCond != "" {
		sep = currentCond
	}
	op, known := g.Lookup(last.Op)
	if !known {
		return "", sep
	}
	if op.hasPayload() {
		return op.Name, sep
	}
	if op.takesRestValue(last) {
		return op.Name + " --" + op.RestValue[0], sep
	}
	return "", sep
}

// parserRefs lists every reference the grammar reports, plus the ones it cannot report.
//
// THE GRAMMAR IS ASKED, NOT IMITATED. A parameter expansion is a node; whether it sits
// inside double quotes is a question about the nodes it sits inside; whether it is
// positional is a field of the node. All three were previously re-derived by scanning
// bytes and toggling a flag, which is a second opinion about a fact the parser had already
// established — and every disagreement between the two was a defect (issue #141 among
// them).
//
// THE ONE THING THE GRAMMAR CANNOT ANSWER is a `$` inside a single-quoted string: that
// node's text is a single field with no children, because a shell expands nothing there.
// The parser is right about shell, so in a shell region that is the end of it — a quoted
// reference is the shell's literal. In a region no shell reads (a frame, `--data`, a name)
// the bytes are the truth instead, and `resolve` reads them there.
// analyzeSource runs the first AST pass over the caller's raw text.
//
// It answers two questions at once from ONE parsed tree:
//   - which byte ranges hold shell syntax, arithmetic expressions, or here-docs (spans);
//   - which parameter expansions exist and whether a double-quote encloses them (refs).
//
// Doing both in one walk guarantees they share the exact same view of the line:
// an arithmetic node cannot be in one tree and its `$1` in another. A source that
// does not parse yields nil for both; the real parse in ParseWithSubst then reports
// the syntax error where it belongs.
func analyzeSource(src string, g *Grammar) ([]span, []ref) {
	file, err := syntax.NewParser().Parse(strings.NewReader(src), "")
	if err != nil {
		return nil, nil
	}
	var (
		refs  []ref
		spans []span
	)
	syntax.Walk(file, func(node syntax.Node) bool {
		switch n := node.(type) {
		case *syntax.ParamExp:
			if r, ok := refOfParam(src, n); ok {
				refs = append(refs, r)
			}
		}
		// TWO REGION KINDS USED TO BE COLLECTED HERE, and both are unreachable now.
		//
		// The rule that a reference is the WHOLE word it sits in (see
		// checkOneWordOneLanguage) means no reference can sit inside shell syntax any
		// more, so a region describing shell syntax has nothing left to decide:
		//
		//   - ARITHMETIC (`ArithmExp`): `--data $(( $1 + 1 ))` and `run h:1 echo $(( $1 +
		//     1 ))` are both refused — the reference is glued to the operators around it.
		//     Every statement that produced one of these spans is refused, so the span
		//     never reached a decision: measured, the insertion mode it selects
		//     (`spanArithmetic`) does not appear in a single accepted statement.
		//   - A HERE-DOCUMENT BODY (`Redirect.Hdoc`): a here-doc needs a redirect, and a
		//     redirect is refused on a verb that runs no command line, while a payload
		//     verb's payload must be exactly one reference — `run h:1 $1 <<EOF` is
		//     refused for that reason. The body's references are refused with it.
		//
		// ponytail: this is deleted BECAUSE the whole-word rule holds. Lifting that rule
		// is the one change that makes both regions live again, and this comment is
		// where the two walks go back.
		return true
	})
	for _, stmt := range file.Stmts {
		if stmt == nil || stmt.Cmd == nil {
			continue
		}
		// ONE SPAN PER DIRECTIVE, NOT PER SHELL STATEMENT. `a && b` is one shell
		// statement holding two directives, so walking file.Stmts alone would leave
		// the second operand without a span.
		for _, part := range flattenCond(stmt) {
			spans = append(spans, statementRawSpans(src, part.stmt, g)...)
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].start < refs[j].start })
	return spans, refs
}

// refOfParam reads one expansion, or declines it.
//
// Declining is the point of the list: `${x:-y}`, `${#x}`, `${x/a/b}`, `$@`, `$?` and `$$`
// are the SHELL's constructs, and this protocol does not rewrite a construct whose meaning
// depends on a variable it never sees.
func refOfParam(src string, p *syntax.ParamExp) (ref, bool) {
	if p.Excl || p.Length || p.Width || p.Index != nil || p.Slice != nil || p.Repl != nil || p.Exp != nil {
		return ref{}, false
	}
	name := p.Param.Value
	if name != "" && !isIdent(name) && !allDigits(name) {
		return ref{}, false
	}
	// `Short` is the unbraced spelling (`$N`), NOT "positional": `$N` is a name and `$1`
	// is an index, and the two live in different namespaces. Only digits are positional.
	return ref{
		start:      int(p.Pos().Offset()),
		end:        int(p.End().Offset()),
		name:       name,
		positional: allDigits(name),
	}, true
}

// statementRawSpans reports the ranges of a statement whose values are SHELL
// SYNTAX rather than data. There are two, and both are read as a command line by
// something downstream:
//
//   - the payload of run/type, which goes straight to the terminal;
//   - the value of a RestValue flag (--argv on pipe/pty, --args on ext), which is
//     handed to SplitArgv and parsed as a word list.
//
// The second one is why this returns a list, and why quoting a value for --argv is
// wrong in a way that is easy to miss: the flag's value is sliced from the SOURCE
// and then RE-PARSED, so a quoted `sh -c 'echo hi'` arrives as one word and the
// server tries to exec a program with that name. A raw splice is what makes an argv
// an argv.
//
// IT MIRRORS parseStatement'S THREE KINDS, because a span that disagrees with the
// parser about where a payload starts is worse than no span at all: the value would
// be spliced into the wrong bytes.
func statementRawSpans(src string, stmt *syntax.Stmt, g *Grammar) []span {
	call := leadCall(stmt.Cmd)
	if call == nil || len(call.Args) == 0 {
		return nil
	}
	name, ok := literalWord(src, call.Args[0])
	if !ok {
		return nil
	}
	op, known := g.Lookup(name)
	if !known {
		return nil
	}
	bodyEnd := commandEnd(stmt)
	rest := call.Args[1:]
	// The target is consumed exactly where the parser consumes it, and it is RAW
	// when it is there.
	//
	// A target is an IDENTIFIER (`<session>:<n>`, a profile name, an extension id),
	// not a shell word: quoting it produced `info 's:1'`, which happens to still
	// resolve because the resolver trims quotes — but the Path echo then showed a
	// spelling nobody wrote, and any directive that compared the target as a string
	// would have seen the quotes as part of the name.
	var out []span
	if op.Target && len(rest) > 0 && !strings.HasPrefix(mustLiteralWord(src, rest[0]), "--") {
		targetEnd := int(rest[0].End().Offset())
		consumed := 1
		// THE `use <host>` FOLD TAKES A SECOND WORD WITH IT (see parseStatement).
		//
		// This walk must consume exactly the words the parser consumes, or the payload
		// region starts one word too early: `run use internal $1` left `internal` in
		// `rest`, so the payload appeared to begin there and the reference looked like
		// shell text glued to a literal. One fold, two walks, same rule.
		if useHostTarget(op.Name) && len(rest) > 1 && mustLiteralWord(src, rest[0]) == "use" {
			targetEnd = int(rest[1].End().Offset())
			consumed = 2
		}
		out = append(out, span{
			start: int(rest[0].Pos().Offset()),
			end:   targetEnd,
			mode:  SpanVerbatim,
		})
		rest = rest[consumed:]
		// `<session> <index>` IS ONE ADDRESS, SO IT TAKES TWO WORDS HERE TOO (#298).
		//
		// parseStatement folds the spaced spelling into the handle, and this walk has to
		// consume exactly the same words or the payload region starts one word early:
		// `run x 1 $1` looked like a payload beginning at `1`, which made the reference
		// beside it look like shell text glued to a literal — the error said the caller
		// had mixed DSL and shell in a line they wrote correctly.
		if len(rest) > 0 && !NamesAChannel(mustLiteralWord(src, rest[0])) {
			if _, ok := channelIndexWord(mustLiteralWord(src, rest[0])); ok {
				rest = rest[1:]
			}
		}
	}

	if op.Kind == KindFlags {
		// A flag-kind directive takes flags ANYWHERE, with positional words in
		// between (`ext <session> --args …` is a positional and then a flag). Only a
		// RestValue flag contributes a span, and it swallows the rest of the line.
		for i := 0; i < len(rest); i++ {
			w := mustLiteralWord(src, rest[i])
			if !strings.HasPrefix(w, "--") {
				continue
			}
			key, _ := splitFlag(w)
			if !allowedFlag(op, key) {
				return out
			}
			if restValueFlag(op, key) && i+1 < len(rest) {
				// PER-WORD: `--args` on ext is parsed again by SplitArgv, so each
				// whole-word `$N` is one argv element and must arrive unquoted.
				return append(out, span{start: int(rest[i+1].Pos().Offset()), end: bodyEnd, mode: SpanWords})
			}
			if !strings.Contains(w, "=") && !valuelessFlag(op, key) && i+1 < len(rest) {
				i++ // the flag's value word
			}
		}
		return out
	}

	// The payload kinds: leading flags, then a payload that runs to the end of the
	// statement. A flag AFTER the payload's first word belongs to the payload, which
	// is the same rule the parser applies.
	i := 0
	for i < len(rest) && strings.HasPrefix(mustLiteralWord(src, rest[i]), "--") {
		w := mustLiteralWord(src, rest[i])
		key, _ := splitFlag(w)
		if !allowedFlag(op, key) {
			return out
		}
		if restValueFlag(op, key) {
			// pipe/pty take their program this way, and the value is re-parsed by
			// SplitArgv, so it is syntax like a payload is. PER-WORD, for the same
			// reason as the flag kind above: each whole-word `$N` is one argv element
			// and must arrive unquoted.
			if i+1 < len(rest) {
				return append(out, span{start: int(rest[i+1].Pos().Offset()), end: bodyEnd, mode: SpanWords})
			}
			return out
		}
		i++
		if !strings.Contains(w, "=") && !valuelessFlag(op, key) && i < len(rest) {
			i++
		}
	}
	if i >= len(rest) || !op.hasPayload() {
		return out
	}
	return append(out, span{
		start: int(rest[i].Pos().Offset()),
		// THE REGION IS THE COMMAND LINE; THE PAYLOAD IS ITS WORDS. A redirect or a pipe
		// after the words is still read by the shell, so a reference there is shell syntax
		// and gets quoted as data — while `$1 | wc -l` has `$1` as its whole payload and
		// hands the terminal a command line.
		end:        bodyEnd,
		payloadEnd: wordsEnd(rest),
		// THE END COMES FROM THE SAME WORD LIST AS THE START (issues #141, #155).
		//
		// It used to be `commandEnd(stmt)` — the end of the shell STATEMENT — and a
		// shell statement is not a directive. `a && b` is ONE statement holding TWO
		// directives, and `a | b` is one statement whose payload is only the leading
		// command, so the region ran past what the directive calls its payload. The
		// substitution rule then asks "is the reference the whole region" and answers
		// no, which turns a command line into a single quoted word:
		//
		//	run h:1 $1 &              region "$1 "    terminal got `'echo C' &`
		//	run h:1 $1 ; ls host      region "$1 "    terminal got `'echo D' `
		//	run h:1 $1 && run h:1 $2  region "$1 && …" and `$2` had no region at all
		//
		// Taking both ends from the AST word list makes the region exactly the
		// payload, so the exact-equality test in the substitution is right again and
		// needs no heuristic about trailing punctuation.
		//
		// `bodyEnd` still bounds the payload TEXT that goes to the terminal: that is
		// the whole line, pipes and redirects included. Only the REGION — the answer
		// to "is this reference the payload" — stops at the last payload word.
		mode: op.payloadSpanMode(),
		// A VERB THAT SAYS ITS PAYLOAD IS A VARIABLE MEANS IT (#298). The declaration
		// is `PayloadType: PayloadVar` alone: it says the payload is ONE REFERENCE and
		// that the text arrives in that value, so nothing downstream expands a `$` in
		// it. `run` is the exception and it says so — it declares SpanCommandLine
		// because its value IS a shell line for the terminal, so an undefined `$NAME`
		// there is still the shell's own. That is pinned behaviour, and the probe table
		// in this package writes `run … $cmd` on purpose.
		//
		// THE DEFAULT IS THE STRICT ONE ON PURPOSE. Before SpanUnset existed, a verb
		// that declared only `PayloadVar` inherited the shell's permissive reading from
		// a zero value nobody wrote, so an undefined `$MISSING` passed through and the
		// literal eight characters were stored as the payload — silently, with ok.
		// Forgetting half a declaration has to fail toward "refuse and name it", not
		// toward "write the reference into the database".
		value: op.PayloadType == PayloadVar && op.PayloadSpan != SpanCommandLine,
	})
}

// wordsEnd is the source offset just past the last of these words.
//
// Empty means there is no payload to bound, which callers check before asking.
func wordsEnd(rest []*syntax.Word) int {
	if len(rest) == 0 {
		return 0
	}
	return int(rest[len(rest)-1].End().Offset())
}

// mustLiteralWord is literalWord for the span pass, which is allowed to give up.
func mustLiteralWord(src string, w *syntax.Word) string {
	s, _ := literalWord(src, w)
	return s
}

// shellSingleQuote renders a value as a single-quoted shell word.
func shellSingleQuote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", quoteSplice) + "'"
}

// quoteSplice is the shell's only way to spell one single quote INSIDE a
// single-quoted word: close the quotes, spell the quote, reopen them. The double-quoted
// spelling is the same move with a different delimiter in the middle.
const (
	quoteSplice    = `'\''`
	quoteSpliceAlt = `'"'"'`
)

// payloadText slices a payload out of the source, reading the one spelling the SHELL
// itself joins (#354).
//
// THE BYTES COME FIRST. A payload is a slice of the source rather than a word rebuilt
// from the parse, because a frame has spaces and quotes of its own and neither of those
// is this language's to interpret: `call <peer> {"a":"b c"}` needs no quoting at all.
//
// A POSIX QUOTE SPLICE IS THE ONE EXCEPTION, and it is forced by the two readers of this
// line. Closing the single quotes, spelling one quote and reopening them is the only way a
// shell can put a quote mark inside single quotes; the slice would then carry a
// backslash-quote, and a frame that reaches json.Unmarshal with that in it is invalid
// there — JSON has no such escape. So the splice is read here, the way the shell reads it,
// and the outer grouping quotes stay for the layer that peels them:
//
//	call p cdp:1 '{"e":"it'\''s"}'   payload  '{"e":"it's"}'
//
// ONLY A VERBATIM PAYLOAD IS READ THIS WAY. A shell line's payload goes to a terminal as
// written, and rewriting it here would be this layer evaluating the shell it does not
// evaluate.
func payloadText(raw string, op Op) string {
	if op.payloadSpanMode() != SpanVerbatim {
		return raw
	}
	return readQuoteSplices(raw)
}

// readQuoteSplices joins the POSIX spellings of a quote inside single quotes.
//
// THE GUARD IS THE OUTER QUOTES: a splice is only a splice inside a single-quoted word,
// and a bare frame that happens to contain those bytes is copied untouched — its quotes
// are JSON's, not the shell's.
func readQuoteSplices(raw string) string {
	if len(raw) < 4 || raw[0] != '\'' || raw[len(raw)-1] != '\'' {
		return raw
	}
	if !strings.Contains(raw, quoteSplice) && !strings.Contains(raw, quoteSpliceAlt) {
		return raw
	}
	joined := strings.ReplaceAll(raw, quoteSplice, "'")
	return strings.ReplaceAll(joined, quoteSpliceAlt, "'")
}

// isSentinel reports whether a value is still a raw hole waiting to be filled.
//
// It matches the MARKER, not the whole token: the rest of a hole's name is random per
// call (sentinelPrefix), so no reader can know the exact string in advance. A hole that
// reaches a reader is a bug either way, and the marker is what makes one recognizable —
// which is also why a leaked hole is now an obvious impossibility rather than a legal-
// looking path.
func isSentinel(v string) bool {
	return strings.Contains(v, sentinelMarker)
}

// isWholeReference reports whether a word is EXACTLY one reference and nothing else.
//
// isSentinel asks a different question — "does this text contain a reference" — and
// the difference is the whole point here: `{"v":"$1"}` is a FRAME whose template text
// happens to hold a reference, so it is a PAYLOAD and the peer expands it. Asking
// isSentinel would read that frame as a bare reference and refuse it as grammar.
func isWholeReference(v string) bool {
	return isSentinel(strings.Trim(v, `'"`))
}

// checkTargetKindAfterSubst re-runs the target-kind rule on a statement whose
// sentinels have been filled in.
//
// The rule belongs at PARSE time — refusing a bad target with a usage line before
// anything runs is the whole point — but a substituted target has no value yet when
// the parser sees it. Running the check in both places keeps the early refusal for a
// literal target and closes the hole for one that came from args.
func checkTargetKindAfterSubst(st Statement, g *Grammar) error {
	op, known := g.Lookup(st.Op)
	if !known || !op.Target || st.Target == "" {
		return nil
	}
	if err := checkTargetKind(op, st.Target); err != nil {
		return err
	}
	return nil
}

// leadCall finds the first CallExpr of a statement, in source order.
//
// A statement can be a pipeline or a chain (`a | b`, `a && b`); the directive is
// whatever the FIRST command is, and everything from its payload onwards belongs
// to that directive. Walking down the left spine finds it without depending on
// the statement's shape.
func leadCall(cmd syntax.Command) *syntax.CallExpr {
	switch c := cmd.(type) {
	case *syntax.CallExpr:
		return c
	case *syntax.BinaryCmd:
		if left := leadCall(c.X.Cmd); left != nil {
			return left
		}
		return leadCall(c.Y.Cmd)
	case *syntax.IfClause:
		if len(c.Then) > 0 {
			return leadCall(c.Then[0].Cmd)
		}
	case *syntax.Block:
		if len(c.Stmts) > 0 {
			return leadCall(c.Stmts[0].Cmd)
		}
	}
	return nil
}

// commandEnd is the source offset where a statement's command text ends,
// excluding the separators that stmt.End() counts as part of the statement.
//
// A payload is sliced to this offset so the caller's sequencing punctuation stays
// out of the bytes sent to the shell: `run h echo hi;` must send `echo hi`, not
// `echo hi;`. Everything else about the statement is unchanged — a pipeline or an
// `&&` chain is still one command, and its text still ends at its last word.
//
// A BACKGROUNDING `&` IS TERMCP'S SEPARATOR TOO (dogfood round 9 §2). It used to be
// kept, because a literal shell line could carry the shell's own backgrounding and
// trimming it turned `run h:1 sleep 100 &` into a foreground call that blocked. That
// reason is gone with the literal payload: `&` ends a termcp statement, so the `&`
// belongs to neither the payload, nor the `Path` the reply echoes, nor an `--argv`
// value — a shell that should background a job is told in the value
// (`args: ["sleep 100 &"]`).
func commandEnd(stmt *syntax.Stmt) int {
	if stmt.Semicolon.IsValid() {
		return int(stmt.Semicolon.Offset())
	}
	return int(stmt.End().Offset())
}

// statementPath is the statement's own text, exactly what a parsed Statement.Path
// carries. Factored out so a REFUSAL can answer the same `Path` header a success does:
// the parse loop is the one place that still holds the caller's source when a failure
// comes back, and duplicating the slice there is how the two would drift.
func statementPath(src string, stmt *syntax.Stmt) string {
	return strings.TrimSpace(src[stmt.Pos().Offset():commandEnd(stmt)])
}

// spelledPath gives a SPELLING refusal its Path as the caller WROTE it.
//
// `Path` is the expanded line on every other reply, because that is what ran. A refusal
// from checkOneWordOneLanguage is the one case where that rule shows the wrong thing:
// the sentence says there is no shell concatenation, and the expanded Path puts the
// concatenation on display — `write a1f3 file /tmp/$1` with args ["/tmp/x"] answered
// `Path: write a1f3 file /tmp//tmp/x`, a path that never existed, next to a refusal that
// quotes `/tmp/$1` (dogfood round 14 W3). Nothing ran, so nothing needs expanding.
func spelledPath(err error, path string, holes *sentinelTable) error {
	if derr, is := err.(*Error); is && derr.Path == "" {
		derr.Path = holes.spell(path)
	}
	return err
}

// checkValueWasNotCutOff refuses the two shapes where a flag's value silently ENDS.
//
// THIS IS THE SAME DEFECT THE PAYLOAD RULE FIXES, one layer down, and it is why this
// language kept leaking into itself. A directive's words are read by two grammars at
// once — this one and the shell's — and wherever the shell grammar takes over without
// saying so, the caller's bytes stop meaning what they wrote. Measured, not imagined:
//
//	write s file /x --data a>b      the shell reads `>b` as a REDIRECT, so the value
//	                                became "a", `>b` went nowhere, and the reply was
//	                                200 with no error anywhere.
//	write s file /x --data a b      `b` is a second word: the value is "a" and `b`
//	                                becomes a positional that nothing reads.
//
// The fix is not to interpret those bytes — that is the shell's job, and this parser
// does not run commands. It is to REFUSE them and say which value to pass instead. A
// value the grammar cannot cut is the only kind that means what it says.
// FilePathIsSingular is the refusal for a file statement that carries a second path
// word, and for one whose path landed after a flag where nothing reads it.
//
// It lives in the parser's package because BOTH ends refuse this mistake: `read`,
// `rm` and `ls` are refused here (NoPositional) and `write`, `get` and `create` in
// the file handler. One function, so the four verbs cannot drift into three
// different explanations of one error — which is what the dogfood pass found.
func FilePathIsSingular(op, key, extra string) string {
	if key == "" {
		// `get s file --full /tmp/a` never named a path at all, so a message about
		// "the call would answer about `` alone" would describe a statement nobody wrote.
		return "`" + op + " <session> file <path>` takes the path as the word right after `file`, " +
			"before any flag — a word after a flag is not the path, so \"" + extra + "\" went unused.\n" +
			"Put it where the path goes:  " + op + " <session> file " + extra + " <flags>"
	}
	second := extra
	stray := ""
	if !looksLikeAPath(extra) {
		// A STRAY WORD IS ONLY A SECOND PATH IF IT IS SPELLED LIKE ONE (dogfood round 22):
		// `read <s> file /tmp/x --offset 0 extra` was told to run
		// `read <session> file /tmp/x; read <session> file extra`, so following the advice
		// literally asked for a file named `extra` — a second call nobody wrote.
		second = "<path>"
		// AND THEN THE MESSAGE HAS TO SAY THE OTHER READING OUT LOUD (dogfood round 31):
		// the two-statement example is what to do when a second file was meant; when it
		// was not, the whole fix is deleting the word, and no sentence said so.
		stray = "\nIf you meant one file, delete \"" + extra + "\" — no flag takes it, and the call runs without it."
	}
	return "`" + op + " <session> file <path>` names ONE path, so \"" + extra + "\" would be read " +
		"by nobody — the call would answer about `" + key + "` alone.\n" +
		"ONE CALL STILL TAKES SEVERAL FILES, one statement each:\n" +
		"  " + op + " <session> file " + key + "; " + op + " <session> file " + second + "\n" + stray
}

// looksLikeAPath reports whether a stray word is spelled like a path rather than a
// continuation of a value. It is the line between advice that can be followed and
// advice that would make the mistake worse: for `--data x /a`, quoting the two words
// together is the one thing nobody meant.
func looksLikeAPath(word string) bool {
	return strings.ContainsAny(word, "/\\") || strings.HasPrefix(word, "~") ||
		(len(word) > 1 && word[1] == ':')
}

// flagHasDomain reports whether a flag's DECLARED value cannot hold a space: the
// declaration gives it a domain (number, enum, geometry, json) and no value in that
// domain contains one. It is the line between two refusals that used to be one:
// `--data a b` has a free-text value, so quoting IS the fix; `--tail 5 extra` does not,
// so the stray word was never part of a value and the quote advice is unfollowable.
func flagHasDomain(op Op, flag string) bool {
	// `--op` IS A CLOSED VOCABULARY EVEN THOUGH IT DECLARES NO DOMAIN (each verb
	// spells its own list in the handler). Without this, `get s file /x --op stat
	// extra` was told to quote `--op "stat extra"` — an invalid enum value, so the
	// advice could not be followed (dogfood round 30).
	if flag == "op" {
		return true
	}
	_, domain, ok := flagDomain(op, flag)
	return ok && domain != ""
}

func checkValueWasNotCutOff(op Op, flag, value string, rest []word, at int, holes *sentinelTable, kind, key string) error {
	// A WORD RIGHT AFTER THE VALUE IS A WORD THAT WAS CUT OFF. This is checked at the
	// one place that knows a value flag just took a word, rather than by guessing from
	// arity: `key s:1 enter` and `help read` take bare words legitimately, and a rule
	// about "leftover words" would refuse them.
	//
	// A PAYLOAD VERB IS EXEMPT: the word after its flags IS the payload (`notify --for
	// 5s the body`), and that payload has its own declaration and its own check.
	if op.hasPayload() {
		return nil
	}
	// A VALUELESS FLAG TOOK NO VALUE, so nothing can have been cut off. Without this
	// guard `help --errors best-practices` was refused with "--errors took \"\" as its
	// value, and \"best-practices\" is a separate word after it" — describing a value
	// flag the usage line does not have, on a flag that has no value at all. The word
	// after it is the topic, which is exactly what the caller meant.
	if valuelessFlag(op, flag) {
		return nil
	}
	if at+1 < len(rest) && !strings.HasPrefix(rest[at+1].text, "--") {
		// A FILE STATEMENT THAT HAS NOT NAMED ITS PATH YET IS NOT A CUT-OFF VALUE.
		//
		// `read s file --mode hex /a` put the path after a flag, where nothing reads it,
		// and this check fired first: it blamed the flag's VALUE ("--mode took \"hex\" …
		// Quote a value that contains a space") — advice that cannot fix the line, so the
		// caller quotes the value and retries the same wrong statement forever. The
		// diagnosis belongs to the mistake that was actually made: the path goes right
		// after `file`. Same function the valueless spelling and the handler use, so one
		// mistake cannot get three explanations.
		if kind == "file" && key == "" {
			// Same reason: this refusal is about the file form's path, so a channel
			// read underneath it is a different verb's example.
			return &Error{Op: op.Name, Msg: FilePathIsSingular(op.Name, "", holes.spell(rest[at+1].text)), Usage: op.Usage, NoExample: true}
		}
		// THE FIRST SENTENCE IS TRUE EITHER WAY; THE ADVICE UNDER IT IS NOT.
		//
		// "Quote a value that contains a space (--flag \"a b\")" is the fix for a
		// free-text value, and for `--data a b` it is right. It is UNFOLLOWABLE for a
		// flag whose declared domain cannot hold a space: `read s file /x --tail 5 extra`
		// was told to quote --tail, which no statement can do — the caller quotes,
		// retries, and is refused again (dogfood round two). What is left is a word
		// nothing reads, so the advice names what to do with THAT word.
		// THE QUOTED ILLUSTRATION IS THE CALLER'S OWN TWO WORDS (dogfood round 25):
		// `--grep a extra` was told to quote `--grep "a b"`, which is not the value
		// anyone typed — a reader concludes quoting cannot join a stray word to the
		// value, and re-guesses. Quoting `"a extra"` IS the other reading of that
		// line, and it is now visible as one.
		quote := "Quote a value that contains a space (" + "--" + flag + " " +
			strconv.Quote(holes.spell(value)+" "+holes.spell(rest[at+1].text)) + "), or pass it as args."
		advice := quote
		if !flagHasDomain(op, flag) && kind == "file" && key != "" {
			// BOTH READINGS, because the word can be either — and THE SECOND PATH GOES
			// FIRST, because a file statement already has its path and the stray word is
			// the one the reply has to act on. Leading with the quoting advice sent the
			// caller to add quotes instead of moving the path (dogfood round 13).
			//
			// A WORD THAT IS SPELLED LIKE A PATH IS NOT PART OF A VALUE: quoting
			// `--data x /a` into `--data "x /a"` is the one thing nobody meant, so
			// that reading drops the quote advice and leaves the one-path refusal alone
			// (dogfood round 14). A plain word like `b` in `--data a b` keeps both.
			advice = FilePathIsSingular(op.Name, key, holes.spell(rest[at+1].text))
			if !looksLikeAPath(rest[at+1].text) {
				advice += " " + quote
			}
		}
		if flagHasDomain(op, flag) {
			if kind == "file" && key != "" {
				// A file statement already names its path, so the stray word is a second
				// path: the one-path refusal, in the words the rest of this mistake uses.
				advice = FilePathIsSingular(op.Name, key, holes.spell(rest[at+1].text))
			} else {
				advice = "--" + flag + " takes a value with no space in it, so nothing can be quoted into it: drop the word, or pass it where it belongs."
			}
		}
		return &Error{
			Op: op.Name,
			Msg: "--" + flag + " took " + strconv.Quote(holes.spell(value)) + " as its value, and " + strconv.Quote(holes.spell(rest[at+1].text)) +
				" is a separate word after it — so it is not part of the value and nothing would use it.\n" + advice,
			Usage: op.Usage,
			// A FILE STATEMENT GETS NO CHANNEL EXAMPLE (dogfood round 24): the Example
			// header is SummaryExample(op) — `read a1f3:1 --grep RE --tail 5` — printed
			// on a refusal whose body just said the file form takes neither shape.
			NoExample: kind == "file",
		}
	}
	return nil
}

// checkNoRedirect refuses a redirect on a verb that does not run a command line.
//
// A REDIRECT IS THE SHELL'S, and this parser does not run commands: `write … --data
// a>b` was accepted with the value "a" and the `>b` dropped on the floor. The payload
// directives are exempt because their payload IS the rest of the line — `call` sends a
// frame verbatim and `run`/`input` take a reference, where a redirect is not reachable
// through a spelling this table documents.
func checkNoRedirect(src string, stmt *syntax.Stmt, op Op) error {
	if len(stmt.Redirs) == 0 {
		return nil
	}
	// A PLACEHOLDER IS NOT A REDIRECT, and the pages are made of them. Every usage line
	// and half the examples spell the variable part as `<host>`, `<session>`, `<a>` — and
	// `<` is the shell's input redirect, so a reader who types the page's own template
	// verbatim is told that their command "does not take a redirect", or (on a verb that
	// takes a payload, where the redirect is skipped) that it "needs a target" — a true
	// sentence about a line nobody meant to write, sending them after a quoting problem
	// instead of a name to fill in.
	//
	// THIS IS ASKED BEFORE THE PAYLOAD EXEMPTION. `run <channel> $1` is exactly the line
	// the exemption hides: the redirect swallows the target, the payload survives, and the
	// caller is told the target is missing when they can see it in the line.
	// THE WORD IS GONE BY NOW: `run <channel> $1` parses as an input redirect on the word
	// `channel` followed by an output redirect on `$1`, so the token the caller wrote does
	// not survive in the AST. The source offset does, and `<` is where it starts.
	if ph, ok := placeholderAt(src, int(stmt.Redirs[0].OpPos.Offset())); ok {
		return placeholderError(op, ph)
	}
	if op.hasPayload() {
		return nil
	}
	r := stmt.Redirs[0]
	return &Error{
		Op: op.Name,
		Msg: op.Name + " does not take a redirect, and " + strconv.Quote(r.Op.String()) + " was read as one by the " +
			"shell grammar — so everything after it was cut off the value you wrote.\n" +
			"Shell operators belong inside a VALUE: quote it (--data \"a>b\"). A command line belongs in args.",
		Usage: op.Usage,
	}
}

// placeholderAt reads a `<name>` starting at a byte offset, if one is there.
//
// THE SOURCE IS THE ONLY PLACE THE TOKEN STILL EXISTS: the shell parser turns `<x>` into
// two redirects and keeps neither the brackets nor the whole word, so reconstructing it
// from the AST means guessing which pair of redirects belonged together. Reading the bytes
// the caller sent cannot guess wrong.
func placeholderAt(src string, off int) (string, bool) {
	if off < 0 || off >= len(src) || src[off] != '<' {
		return "", false
	}
	end := strings.IndexByte(src[off:], '>')
	if end < 0 {
		return "", false
	}
	word := src[off : off+end+1]
	if !isPlaceholder(word) {
		return "", false
	}
	return word, true
}

// firstPlaceholder finds the first `<name>` in a line, for the failure path where the
// whole line could not be parsed and every token in it is suspect.
func firstPlaceholder(src string) (string, bool) {
	for i := 0; i < len(src); i++ {
		if src[i] != '<' {
			continue
		}
		if word, ok := placeholderAt(src, i); ok {
			return word, true
		}
	}
	return "", false
}

// isPlaceholder reports whether a word is an angle-bracketed metasyntax token.
//
// IT IS DELIBERATELY NARROW: `<` followed by a name-shaped body and `>`. A real redirect
// to a file (`a>out.txt`, `2>/dev/null`) never has that shape — its body holds a dot or a
// slash, and it usually has text in front of the `<` — so the narrow reading cannot
// mistake a caller's redirect for a page's placeholder.
func isPlaceholder(word string) bool {
	if len(word) < 3 || word[0] != '<' || word[len(word)-1] != '>' {
		return false
	}
	body := word[1 : len(word)-1]
	for i, c := range body {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_':
		case i > 0 && c >= '0' && c <= '9':
		case i > 0 && (c == '-' || c == '.'):
		default:
			return false
		}
	}
	return body != ""
}

// placeholderError says the one thing the caller needs: this word is a hole, not syntax.
//
// The usage line is included because it is where the caller copied it from, and a filled-in
// example is not offered here — the shape is one substitution away, and a wrong guess about
// which name to use is worse than being sent back to `ls`.
func placeholderError(op Op, word string) error {
	return &Error{
		Op: op.Name,
		Msg: word + " is a PLACEHOLDER, not something to send: the usage lines spell the variable part " +
			"in angle brackets, and \"<\" is the shell's input redirect, so the parser read it as one. " +
			"Replace it with a real name — `ls` lists the sessions and channels you have, `ls host` the saved " +
			"hosts — and send the line again.",
		Usage: op.Usage,
	}
}

// checkOneWordOneLanguage enforces the rule the whole language rests on: cmd IS THE DSL.
//
// A reference is either the WHOLE WORD it sits in, or it is not in cmd at all. There is
// no spelling in which a value and a literal become one word, because a word made of two
// languages is read twice and means something different to each reader:
//
//	write h file /tmp/$1              a path assembled from a literal and a value
//	--data a$1                        the value "a" glued to the caller's bytes
//	--data $(( $1 + 1 ))              a value that is also an arithmetic expression
//
// THIS IS CHECKED ON THE WORD LIST, not on the statement's fields. Every field below
// (target, kind key, positional, flag value, word list) is cut from these words, so one
// check here covers all of them — and a field-by-field version would have to be
// remembered again for each field added later.
//
// THE PAYLOAD IS NOT HERE, and does not need to be: it is sliced from the raw source
// rather than built from words, and checkPayloadType already requires it to be exactly
// one reference. A frame (`call`, PayloadSpan SpanVerbatim) is exempt by declaration:
// it never passes through a shell, so a reference inside its template is the peer's.
func checkOneWordOneLanguage(op Op, rest []word, holes *sentinelTable) error {
	if holes == nil || holes.prefix == "" {
		// No substitution ran, so there is nothing to be glued to: every `$N` in cmd is
		// the shell's own text and this language has no claim on it.
		return nil
	}
	for _, w := range rest {
		if !strings.Contains(w.text, holes.prefix) || holes.isOneWordHole(w.text) {
			continue
		}
		return &Error{
			Op: op.Name,
			Msg: "cmd mixes a value with shell text: " + strconv.Quote(holes.spell(w.text)) + "\n" +
				"cmd IS THE DIRECTIVE LANGUAGE. It holds verbs, addresses and references — a reference " +
				"($1, $2, $NAME) has to be the WHOLE word it sits in, never glued to a literal, because a " +
				"word made of two languages is read twice and means something different to each reader. " +
				"There is no shell concatenation here.\n" +
				"Pass the whole thing as the value instead:\n" +
				"  cmd: \"" + op.Name + " … $1\"   args: [<the whole value>]",
			Usage: op.Usage,
		}
	}
	return nil
}

// checkPayloadType enforces what an Op declared its payload to BE.
//
// IT IS CHECKED BEFORE THE HOLES ARE FILLED IN, which is the only moment the question
// has an answer: afterwards `$1` is gone and the payload is the shell line itself, so
// "was this a value or a line?" can no longer be asked. The payload at this point is a
// slice of the SUBSTITUTED source, so a reference appears as its stand-in token — one
// token, and nothing else around it, is exactly what "the payload is one variable"
// means in that text.
//
// WHY `run` NEEDS IT. The payload of `run` used to be "the rest of the line, read by
// the shell parser at the same time as the directive is read by this one". That is two
// languages sharing one text, and every combination of them is a different guess:
//
//	run h:1 ls | write h:2 file /x   a shell pipeline into a program called `write`
//	run h:1 echo a; b                two termcp directives
//	run h:1 make && notify done      a condition, or a shell `&&`?
//
// Requiring one variable reference removes the guess without removing the capability:
// the shell text still arrives intact, it just arrives as a VALUE — `args: ["ls | wc
// -l"]` is the command line, and the payload is the reference that carries it.
// referenceIsGrammar refuses a reference that reached a word the GRAMMAR decides.
//
// THIS IS THE DSL ESCALATION BOUNDARY, and it is deliberately a refusal rather than
// a smarter parse. A reference is filled in after the statement is parsed, so by the
// time the value arrives the shape is already fixed: a word meant to be a kind, a flag
// name, a key name or a channel index cannot become one, and it falls through to a
// positional argument — where the verb may read it as a different operation, or not
// read it at all. `close <session> $1` closed the WHOLE SESSION instead of channel 2
// that way, and answered 204 (issue #199).
//
// The alternative is not a smaller refusal but a different language: substituting
// first and parsing after would let a caller's DATA choose which directive runs. That
// is the escalation, so the reference stops here and the caller is told what to write.
func referenceIsGrammar(op Op, where string, options ...string) error {
	var b strings.Builder
	b.WriteString("a reference fills a VALUE; it never becomes part of the grammar.\n")
	b.WriteString("THIS ONE SITS " + where + ". The word cannot be read until the value arrives,\n")
	b.WriteString("and the statement's shape is decided before that — so it would fall through to a\n")
	b.WriteString("positional word, and the command would mean something else. Refused, not reinterpreted.\n")
	b.WriteString("Here is how to say it instead:\n")
	for _, o := range options {
		b.WriteString("  " + o + "\n")
	}
	b.WriteString("the same value is always reachable as data — only the spelling changes.")
	return &Error{Op: op.Name, Msg: b.String(), Usage: op.Usage}
}

func checkPayloadType(st Statement, holes *sentinelTable, op Op) error {
	// A FRAME IS DATA, SO NOTHING IS SPLICED INTO IT. `call` takes a verbatim payload —
	// JSON, sent to the peer byte for byte — and the one shape it must not accept is a
	// reference mixed into that text: the grammar does not read the region, so `{"e":"$1"}`
	// used to be substituted anyway on one path and left literal on another, and both
	// answers were wrong in a different way. The object form (the table IS the frame) makes
	// the splice unnecessary, so it is refused instead of negotiated.
	if op.Name == "call" {
		raw := strings.TrimSpace(st.Payload)
		// THE TEST IS TEXTUAL, because the region is not read by this layer: a `$1` inside
		// a frame produces no reference at all, so a check that only looks at substitution
		// would miss exactly the case that sends a literal `$1` to the peer.
		// TWO WAYS THE SAME MISTAKE SHOWS UP: a `$1` the grammar never read (it stays
		// literal here) and a reference it DID read (which by now is a stand-in token, so
		// the `$` is gone). Both mean a value was mixed into a frame.
		spliced := spliceShapeIn(raw) != ""
		if !spliced && holes != nil && holes.prefix != "" && strings.Contains(raw, holes.prefix) {
			spliced = true
		}
		// A TOOL CALL IS A NAME *AND* ITS ARGUMENTS, and the arguments are a value.
		// `call <peer> <tool> $1` — and the same thing after the bag has appended its
		// `$1` for `args:[{…}]` — used to be refused here, because the rule above asks
		// "does this payload hold a reference that is not the whole payload" and the
		// answer is yes. But the payload is not a frame in that shape: it is a tool name
		// followed by the object the tool takes, which is the ONE route that needs no
		// quoting at all. Refusing it left a caller with no working door except typing
		// the JSON into the line, which is the mistake the rule was written to prevent.
		toolAndArgs := toolArgsShape(holes.spell(raw))
		if spliced && !toolAndArgs && !isSingleRef(raw) && (holes == nil || !holes.isOneHole(raw)) {
			return &Error{
				Op: op.Name,
				Msg: "a frame is ONE value, and this one has a reference spliced into it: " +
					strconv.Quote(holes.spell(raw)) +
					". THIS PAYLOAD IS THE LINE, which the grammar reads before anything is sent: " +
					"so a $ written here is either substituted raw (and the quotes in the value break the JSON) " +
					"or left as literal text (and the peer receives $1). Both are the same mistake. " +
					"Put the frame in a value instead: cmd \"call <peer>\" with " +
					"vars:{\"method\":\"Runtime.evaluate\",\"params\":{\"expression\":\"6*7\"}}, " +
					"or cmd \"call <peer> $F\" with vars:{\"F\":{…}}. " +
					"A $ INSIDE a value is DATA — the grammar reads cmd and never the values, so a literal " +
					"$TEXT or ${A} there is sent as those characters.",
				Usage: op.Usage,
			}
		}
		// AND A FRAME TYPED INTO THE LINE IS REFUSED TOO — the payload must BE a value.
		//
		// THE COMMAND LINE IS SPLIT INTO WORDS BEFORE ANYTHING READS IT, so a JSON object
		// written into it is not one thing: `{\"query\": \"error\"}` is two words the
		// moment anyone puts a space after the colon, and the quoting that fixes that is
		// the caller's problem to solve twice (the line's layer and the JSON's). The
		// measured cost is retries: the same frame is rewritten until the quotes survive,
		// and every attempt is a turn.
		//
		// THE DATA HAS THREE DOORS THAT DO NOT QUOTE ANYTHING: the object itself in `args`
		// (which becomes the arguments), one named value (`$F`), or a file (`--file`).
		// Refusing the literal is what makes a caller find them: it is refused by name,
		// with the three spellings, instead of failing later at a quote.
		//
		// THE TEST IS ON THE CALLER'S OWN TEXT, not on the parsed result: a hole is still a
		// hole here, so `$1`/`$F` are allowed by construction and only what the caller
		// typed is judged. A payload that is not a frame at all (a bare tool name) has no
		// brace and is untouched.
		if strings.ContainsAny(holes.spell(raw), "{[") {
			return &Error{
				Op: op.Name,
				Msg: "a frame written into the command line is refused: this line is split into words first, " +
					"so JSON with a space or a quote in it arrives at the peer as something else — and the " +
					"quoting that fixes that has to be got right twice, in the line and in the JSON. " +
					"Pass the frame as DATA. The shortest is the first one: a call that names no reference " +
					"takes its whole argument table AS the frame, key for key.\n" +
					"  cmd \"call <peer>\"         args: {\"method\":\"Ping\"}              no $ in cmd: the table IS the frame\n" +
					"  cmd \"call <peer> <tool>\"  args: [{\"query\":\"error\"}]          an MCP tool; the object IS the arguments\n" +
					"  cmd \"call <peer> $F\"      args: {\"F\": {\"method\":\"Ping\"}}     one value, named — when it is reused\n" +
					"  cmd \"call <peer> --file /tmp/frame.json\"                    a frame too big to type (peers only)\n" +
					"  cmd \"call <peer> @/tmp/frame.json\"                          the same, written into the line",
				Usage: op.Usage,
			}
		}
	}
	// THE SAME RULE ONE VERB OVER: a prompt's arguments are a value.
	//
	// `get <addr> prompts <name> {…}` splits its words exactly as `call` does, so the
	// object loses its quotes on the way in and the caller is left rewriting it. The
	// position is found by the word `prompts` rather than by kind, because a prompt can
	// hang off a peer (`get s:1 mcp:1 prompts …`) as well as off a channel.
	if op.Name == "get" {
		words := st.Args
		seen := false
		for _, w := range words {
			if !seen {
				seen = w == "prompts"
				continue
			}
			if strings.HasPrefix(holes.spell(w), "{") {
				return &Error{
					Op: op.Name,
					Msg: "a prompt's arguments written into the line are refused: this line is split into words " +
						"first, so the quotes that make the object JSON are eaten before anything reads it. " +
						"Pass them as DATA: cmd \"get <addr> prompts <name> $1\" with args: [{\"who\":\"world\"}].",
					// NO Usage AND NO EXAMPLE. `get`'s usage line ends in a file read and
					// its example IS one, so printing either under a prompt refusal hands
					// the caller a second address to reconcile; the shape this refusal is
					// about is already spelled out in the sentence above.
					NoUsage:   true,
					NoExample: true,
				}
			}
		}
	}
	// AND THE SAME RULE FOR EVERY FLAG THAT CARRIES A STRUCTURE.
	//
	// A flag whose value is JSON has the identical problem: the line is split into words
	// before anything reads it, so `--headers {"A":"b"}` loses its quotes to the splitter
	// and arrives as `{A:b}`. Single quotes repair it, and the repair is the trap — a
	// caller that learned `--headers '{"A":"b"}'` has learned a spelling it must get
	// right TWICE, and the next object with an apostrophe in a value is where it fails.
	//
	// WHICH FLAGS: the declaration says so (`headers:json=object`, `forwards:json=array`),
	// read from the same list the parser already walks, so there is no second table of
	// JSON-valued flags to keep true. A flag that declares no domain is untouched.
	//
	// THE THREE DOORS ARE REAL, WHICH IS THE ONLY REASON TO REFUSE: `$F`/`$1` through the
	// substitution tables, and `@<path>` through jsonFlagValue. A refusal is worth its
	// turn only when every spelling it names actually works.
	for _, f := range op.Flags {
		base, rest, ok := strings.Cut(f, ":")
		if !ok {
			continue
		}
		kind, shape, _ := strings.Cut(rest, "=")
		if kind != "json" {
			continue
		}
		v, ok := st.Flags[base]
		if !ok || v == nil {
			continue
		}
		spelled := strings.TrimSpace(holes.spell(*v))
		if !strings.ContainsAny(spelled, "{[") {
			continue
		}
		return &Error{
			Op: op.Name,
			Msg: "a JSON " + shape + " written into the command line is refused: this line is split into words " +
				"first, so the quotes that make it JSON are eaten on the way in — " + refusalFirstLine(spelled) +
				" is not JSON by the time a reader sees it. Pass it as DATA, three ways that quote nothing:\n" +
				"  cmd \"" + op.Name + " … --" + base + " $F\"     vars:  {\"F\": " + jsonShapeValue(shape) + "}\n" +
				"  cmd \"" + op.Name + " … --" + base + " $1\"     args:  [" + jsonShapeValue(shape) + "]\n" +
				"  cmd \"" + op.Name + " … --" + base + " @/tmp/f.json\"   a file — for one too long to write down",
			// NO EXAMPLE: the verb's own example is a host or a file, and printing it
			// beside a flag refusal hands the caller an unrelated line to reconcile.
			NoExample: true,
		}
	}
	if op.PayloadType != PayloadVar {
		return nil
	}
	raw := strings.TrimSpace(st.Payload)
	// TWO SPELLINGS ARE THE SAME ANSWER. A substituted source holds this call's
	// stand-in token where the reference was; an un-substituted one (`Parse`, and the
	// usage lines a caller reads) still holds `$1`. Both mean "one variable", and the
	// rule is about the SHAPE of the payload, not about which pass is looking at it.
	if holes.isOneHole(raw) || isSingleRef(raw) {
		return nil
	}
	return &Error{
		Op: op.Name,
		Msg: op.Name + " takes a VARIABLE, not a command line: its payload must be exactly one reference " +
			"($1, $2 … or $NAME), and the shell text goes in that value.\n" +
			"Writing the line directly is refused because the payload would then be read by two languages " +
			"at once: `" + refusalFirstLine(holes.spell(raw)) + "` is a shell pipeline to one reader and a termcp directive to " +
			"the other, and neither reading is a guess worth making.\n" +
			"Use: " + op.Name + " <channel> $1   with args: [\"the command line\"]",
		Usage: op.Usage,
	}
}

// isSingleRef reports whether s is exactly one variable reference and nothing else:
// `$1`, `${12}`, `$NAME`.
func isSingleRef(s string) bool {
	if len(s) < 2 || s[0] != '$' {
		return false
	}
	rest := s[1:]
	if rest[0] == '{' {
		return len(rest) > 2 && rest[len(rest)-1] == '}' && strings.Count(rest, "}") == 1
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return false
	}
	return true
}

// refusalFirstLine keeps a refusal short enough to read. The byte budget is
// deliberate and is NOT the same rule as internal/mcp's firstLineOf, which trims a
// peer's description to 100 runes: a refusal is held to 60 bytes because it is
// printed inside another sentence, while a description is a row of a table.
func refusalFirstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	if len(s) > 60 {
		return s[:60] + "…"
	}
	return s
}

// parsePipeline reads `a | b` as two statements, and refuses every pairing that is
// not the one pipeline this language has.
//
// THE REFUSAL IS THE FEATURE. `|` inside a payload is the REMOTE SHELL's operator
// (`run h:1 $1 | wc -l`), so a caller that writes `run h:1 ls | write h:2 file /x`
// is not asking for a copy — it is asking the remote shell to pipe into a program
// called `write`, and on Linux that program exists (it messages another user's
// terminal). The two meanings cannot be told apart from the character, only from the
// verb, so the verb is what this checks and what the error names.
func parsePipeline(src string, outer *syntax.Stmt, bin *syntax.BinaryCmd, holes *sentinelTable, g *Grammar) (Statement, bool, error) {
	left, ok, err := parseStatement(src, bin.X, holes, g)
	if err != nil {
		return Statement{}, false, err
	}
	if !ok {
		return Statement{}, false, nil
	}
	// THE RIGHT SIDE IS NAMED BEFORE IT IS PARSED. `read a1f3:1 | grep x` is the
	// mistake this whole check exists for — a caller writing a SHELL pipeline — and
	// the generic "unknown directive: grep" answers a question they did not ask.
	// Naming the rule is the answer to the one they did.
	if call := leadCall(bin.Y.Cmd); call != nil && len(call.Args) > 0 {
		if word, ok := literalWord(src, call.Args[0]); ok {
			if _, known := g.Lookup(word); !known {
				return Statement{}, false, &Error{
					Op:    left.Op,
					Msg:   pipeRuleMsg(g, left.Op, word),
					Usage: pipeUsage(g),
					// THE EXAMPLE THAT WOULD RIDE HERE IS THE LEFT VERB'S OWN (an `ls` or
					// a `read` with no `|` in it), and a refusal about a pipe sending the
					// caller to a line with no pipe in it is the copyable wrong answer
					// this rule exists to avoid (dogfood round 15).
					NoExample: true,
				}
			}
		}
	}
	right, ok, err := parseStatement(src, bin.Y, holes, g)
	if err != nil {
		return Statement{}, false, err
	}
	if !ok {
		return Statement{}, false, nil
	}

	// Background and Cond are NOT set here: the caller of parseStatement reads them
	// off the outer statement, which is the one that carries the `&` or the `&&`.
	// `read … | write … &` therefore stays a backgrounded copy.
	refuse := func(msg string) (Statement, bool, error) {
		return Statement{}, false, &Error{Op: left.Op, Msg: msg, Usage: pipeUsage(g), NoExample: true}
	}

	switch {
	case bin.Op == syntax.PipeAll:
		return refuse("`|&` is not a termcp operator: a pipeline moves BYTES from one node to another, " +
			"and each side has exactly one stream. Use `|`, and pick the left side's stream with " +
			"`read … --stream o|e|all`.")
	case left.Pipe != nil || right.Pipe != nil || right.Piped:
		return refuse("a pipeline here has exactly two ends: " + pipePairsPhrase(g) + ". " +
			"Chaining a third is refused rather than run in an order you would have to guess — " +
			"write the second copy as its own statement.")
	case !isPipePair(g, left.Op, right.Op):
		pairs := g.PipePairs()
		if len(pairs) == 0 {
			// THIS VOCABULARY HAS NO PIPE AT ALL. An embedder that inherits this
			// package without a copy operator must not be told about `read | write`:
			// the hint would name a verb its own `help` does not list (issue #352).
			return refuse("`|` is not an operator in this language: no verb here pipes into another.\n" +
				shellPipeAdvice(g) + "\n" +
				"To sequence two directives, use `;` or `&&`.")
		}
		// THE COPY PAIR KEEPS ITS OWN SENTENCE, because it is the pair the operator is
		// named for: bytes moving between two nodes without passing through the
		// caller's context. A pairing declared by name is listed beside it.
		copyLine := ""
		if src, sink := g.PipePair(); src != "" && sink != "" {
			copyLine = "\n`" + src + " … | " + sink + " …` copies bytes from one node to another " +
				"without them passing through your context."
		}
		return refuse("`|` connects two termcp directives only as " + pipePairsPhrase(g) + "; got `" +
			left.Op + " | " + right.Op + "`." + copyLine + "\n" +
			"It is NOT a general pipe: `cmd1 | cmd2` is refused rather than run, because `|` one layer down " +
			"belongs to the remote shell and the same character cannot mean both.\n" +
			shellPipeAdvice(g) + "\n" +
			"To sequence two directives, use `;` or `&&`.")
	}

	left.Pipe = &right
	right.Piped = true
	// The echo in the reply is the line the caller wrote, not the half this statement
	// happens to be: a receipt for `read … | write …` that echoes only `read …` reads
	// like the copy was never asked for.
	left.Path = strings.TrimSpace(src[outer.Pos().Offset():commandEnd(outer)])
	return left, true, nil
}

func useHostTarget(op string) bool {
	switch op {
	case "run", "read", "write", "get", "rm":
		return true
	default:
		return false
	}
}

// parseStatement reads one statement. ok is false for a statement that is not a
// directive at all (an assignment, a redirection-only command) — those are left
// for the next statement rather than reported, because `cmd` is a shell string
// and a caller may legitimately begin with something else.
func parseStatement(src string, stmt *syntax.Stmt, holes *sentinelTable, g *Grammar) (st Statement, parsedOK bool, err error) {
	call := leadCall(stmt.Cmd)
	if call == nil || len(call.Args) == 0 {
		return Statement{}, false, nil
	}
	opWord := call.Args[0]
	name, ok := literalWord(src, opWord)
	if !ok {
		// e.g. "$X" as the directive: not a directive this parser can name.
		return Statement{}, false, nil
	}
	op, known := g.Lookup(name)
	if !known {
		// A caller that typed a name this build does not have is exactly who a
		// usage line helps, so the error carries the whole table rather than
		// making them ask for it in a second call.
		//
		// UNLESS THE LINE IS A PIPELINE. `grep x | head` reaches this branch on its
		// first word, and the verb table answers a question the caller did not ask:
		// it wrote a shell pipeline, so what it needs is the pipe rule and where a
		// shell line belongs (issue #352). The advice is added HERE rather than in
		// parsePipeline because the left side is looked up before the pipeline
		// branch is ever reached.
		msg := "unknown directive: " + name
		if near, ok := nearestVerb(name, g); ok {
			// A NEAR MISS IS THE COMMONEST UNKNOWN VERB, and the table it already carries
			// answers "what exists" but not "which one did I mean". The candidate goes on
			// ONE line (`Hint`), not into the body: the body says what happened, and a
			// caller reading `unknown directive: delete` needs the word it wanted.
			return Statement{}, false, &Error{
				Op:    name,
				Msg:   msg,
				Usage: "help",
				Hint:  "did you mean " + near.Name + "? " + firstForm(near.Usage),
				Rest:  restOfStatement(src, stmt),
			}
		}
		if hasPipeOperator(stmt) {
			msg += "\n" + pipeRule(g)
		}
		return Statement{}, false, &Error{
			Op:    name,
			Msg:   msg,
			Usage: "help",
			Rest:  restOfStatement(src, stmt),
		}
	}

	// A REDIRECT ON A VERB THAT RUNS NOTHING IS A CUT-OFF VALUE, not a shell command.
	if err := checkNoRedirect(src, stmt, op); err != nil {
		return Statement{}, false, err
	}

	// A PIPELINE IS TWO STATEMENTS CONNECTED, and this is the only place that sees
	// the shell AST, so it is read here. `&&`/`||` are split elsewhere (flattenCond),
	// and `;`/`&` never reach here because the shell parser already made them
	// separate Stmts.
	//
	// A PAYLOAD VERB KEEPS THE PIPE. `run h:1 $1 | wc -l` is the remote shell's
	// pipeline and the payload already contains it (`bodyEnd` covers the whole binary
	// command). The same goes for a RestValue flag the caller actually wrote, whose
	// whole point is "the rest of the line is the program's words": `connect h --argv
	// ls | wc -l` is a remote shell pipeline inside argv.
	//
	// BUT A Verb THAT DECLARES A PIPE END IS READ FOR ITS `|` WHEN THE FLAG IS ABSENT.
	// `connect prod | notify "up"` is the operator, and it used to be a silent drop:
	// the old guard asked whether the VERB had a RestValue flag, not whether this line
	// used it, so the right half of the pair went nowhere with err == nil.
	//
	// AND A PAYLOAD VERB THAT DECLARES THE SOURCE SIDE IS READ FOR ITS `|` TOO (see
	// Op.pipesFromLeft): `call <peer> <tool> [args…] | write <session> file <path>`
	// is the operator, because a tool name and a JSON arguments object are not a shell
	// line and the character cannot be the remote shell's. A payload verb that is not
	// a source keeps the pipe in its payload, which is where a shell pipeline lives.
	if bin, isPipe := stmt.Cmd.(*syntax.BinaryCmd); isPipe &&
		(bin.Op == syntax.Pipe || bin.Op == syntax.PipeAll) &&
		(!op.hasPayload() || op.pipesFromLeft()) && !restValueWritten(src, bin.X.Cmd, op) {
		return parsePipeline(src, stmt, bin, holes, g)
	}

	// The statement's body ends at the command, not at the `;`/newline that
	// separates it from the next one: stmt.End() includes a `;` separator, so a
	// payload or last word sliced to it would carry the caller's `;` into the
	// shell, the program's argv, or an identifier (`mcp tools a1f3:1;` →
	// "a1f3:1;"). An explicit newline is already excluded by stmt.End().
	bodyEnd := commandEnd(stmt)

	out := Statement{
		/* The CANONICAL name, not the word the caller typed: a synonym is a way in,
		   and everything downstream (the dispatch switch, the capability lookup,
		   the reply's op) keys on the canonical one. `extensions list` therefore
		   runs `ext` with no special case anywhere below this line. */
		Op:    op.Name,
		Flags: map[string]*string{},
		Path:  strings.TrimSpace(src[stmt.Pos().Offset():bodyEnd]),
	}

	var rest []word
	for _, arg := range call.Args[1:] {
		text, _ := literalWord(src, arg)
		rest = append(rest, word{
			text:  text,
			lit:   wordLiteral(src, arg),
			start: arg.Pos().Offset(),
			end:   arg.End().Offset(),
		})
	}

	// A FILE-FORM STATEMENT IS KNOWN BEFORE ITS KIND IS READ (dogfood round 14 W1). The
	// two word checks below refuse before `out.Kind` exists, and the rule that a refusal
	// about the `file` form carries no Example (`help reply`) has to hold for them too —
	// `write a1f3 file /tmp/$1` is a file statement refused for its spelling. This probes
	// the same two positions the kind is read from below and decides NOTHING else: the
	// detection, the refusal and the Example rule downstream are all unchanged.
	fileForm := false
	if kind, _, isKind := kindWordWithKey(op, rest); isKind {
		fileForm = kind == "file"
	} else if len(rest) > 1 {
		if kind, _, isKind := kindWordWithKey(op, rest[1:]); isKind {
			fileForm = kind == "file"
		}
	}
	// A REFUSAL ABOUT THE `file` FORM CARRIES NO EXAMPLE, and it is set here, at the one
	// exit every refusal takes, rather than at each return: the Example header is the
	// verb's CHANNEL-form example (`read a1f3:1 --grep …`), a different statement to
	// reconcile against a line that just said the file form is not that shape. Deciding
	// it per return is why the unknown-flag one still printed an Example after the
	// payload-cut one had stopped (dogfood round 14 W1).
	defer func() {
		if derr, is := err.(*Error); is && (out.Kind == "file" || fileForm) && !derr.NoExample {
			derr.NoExample = true
		}
	}()

	// ONE WORD, ONE LANGUAGE — asked before any word is read, because a word that is
	// two things at once has no single answer to give the readers below.
	//
	// THE TARGET IS ONE WORD TOO, and it is the first one for every verb.
	if len(rest) > 0 {
		if err := checkOneWordOneLanguage(op, rest[:1], holes); err != nil {
			return Statement{}, false, spelledPath(err, out.Path, holes)
		}
	}
	// WHAT IS LEFT IS ALL DSL, unless this verb takes a payload. A payload verb's
	// remaining words are its flags and then the payload itself, and the payload is not
	// a word: it is sliced from the raw source and checked against the declaration
	// (checkPayloadType), which is the only place that knows whether a payload is a
	// reference, a frame or a shell line. Its FLAGS are still words, and they are
	// checked below where the payload begins and the words before it are known.
	if !op.hasPayload() {
		if err := checkOneWordOneLanguage(op, rest, holes); err != nil {
			return Statement{}, false, spelledPath(err, out.Path, holes)
		}
	}

	// A KIND MAY OCCUPY THE TARGET'S POSITION.
	//
	// Everything below a session is addressed `<session> <kind> <key>`, and for the
	// verbs that also work on top-level collections the kind can stand alone:
	// `ls host` has no session, `rm host prod` names the entry itself. So the word in
	// second position is read as a kind when the table declares it, and as a target
	// otherwise — one rule, no verb-specific special cases.
	//
	// The KEY is the single word after the kind, and only when it is not a flag:
	// `open a1f3 forward --local-port 8080` declares no key, while
	// `read a1f3 file /etc/passwd` declares one.
	tookKind := false
	if kind, inline, ok := kindWordWithKey(op, rest); ok {
		out.Kind = kind
		rest = rest[1:]
		tookKind = true
		if inline != "" {
			out.Key = inline
		} else if !op.keyIsThePayload() && len(rest) > 0 && !strings.HasPrefix(rest[0].text, "--") {
			out.Key = rest[0].text
			rest = rest[1:]
		}
	}

	// Word 2 is the target, for the directives that take one. A flag here is
	// refused rather than read as a target: `key --repeat 3 a1f3:1 up` would
	// otherwise silently target "--repeat", and the error has to say why.
	if op.Target && !tookKind {
		switch {
		case len(rest) == 0:
			if !op.TargetOptional {
				return Statement{}, false, &Error{Op: name, Msg: "directive " + name + " needs a target", Usage: op.Usage}
			}
		case strings.HasPrefix(rest[0].text, "--"):
			if !op.TargetOptional {
				return Statement{}, false, &Error{
					Op:    name,
					Msg:   "flags come after the target, not before it: " + name + " <target> " + rest[0].text,
					Usage: op.Usage,
				}
			}
		default:
			// A PAYLOAD VERB'S LONE REFERENCE IS ITS PAYLOAD, NOT ITS TARGET (#296).
			//
			// A target is an IDENTIFIER the caller types; a reference is a VALUE. When
			// the target is optional and one word is all that is left, reading that word
			// as the target leaves the payload empty and reports success with the value in
			// the wrong field: `deploy $1` ("deploy [<env>] $1") answered
			// Target="make release", Payload="" — indistinguishable from a deploy to an
			// environment named "make release", which is exactly what this server refuses
			// to guess about elsewhere.
			//
			// The rule already exists one block below ("a payload verb is the one place a
			// lone reference is still a value", for `call h $1`), but the target had
			// already eaten the word by the time it ran. Here it can still see it.
			//
			// Only when the target is OPTIONAL. A required target keeps today's reading,
			// because `run $1` declaring a target and receiving a value is caught by the
			// target KIND check rather than by a guess about intent.
			if op.TargetOptional && op.hasPayload() && len(rest) == 1 && isWholeReference(rest[0].text) {
				break
			}
			// `use <host>` is one target, not two positional words. Fold it only on
			// the operations that accept `use` hosts, so the same explicit spelling
			// works for a one-shot run and direct file operations without changing the
			// grammar of commands whose second word is a child kind or payload.
			if len(rest) > 0 && rest[0].text == "use" && useHostTarget(name) {
				if len(rest) < 2 {
					return Statement{}, false, &Error{Op: name, Msg: "use needs a host name", Usage: op.Usage}
				}
				out.Target = "use " + rest[1].text
				rest = rest[2:]
			} else {
				out.Target = rest[0].text
				rest = rest[1:]
			}
			// THE KIND CHECK RUNS AGAIN AFTER SUBSTITUTION, not only here.
			//
			// A target that came from `args` is a sentinel at parse time
			// (`__tm…`), and this check reads the value: `read $1` was refused
			// with `read needs a CHANNEL, not "__tm…"`, which is true of the
			// placeholder and false of the handle the caller passed. A literal target
			// is refused here — before anything runs — and a substituted one is
			// checked again once it is filled in.
			if !isSentinel(out.Target) {
				if err := checkTargetKind(op, out.Target); err != nil {
					return Statement{}, false, err
				}
			}
			// `<session> <index>` is the spaced spelling of a channel. Fold it into the
			// handle form here so that one address exists downstream: the colon and the
			// space are two ways to write the same node, not two code paths.
			// EVERY VERB, NOT ONLY TargetChain: `read a1f3 1` and `close a1f3 1` name a
			// channel too, and the spaced spelling has to work wherever the colon does.
			// The fold only fires when the target is not already a handle and the next
			// word is a bare index, so a session followed by a path or a name is
			// untouched.
			if !isSentinel(out.Target) && !NamesAChannel(out.Target) && len(rest) > 0 {
				if idx, ok := channelIndexWord(rest[0].text); ok {
					out.Target = out.Target + ":" + idx
					rest = rest[1:]
				}
			}
			// A REFERENCE CANNOT BE A KIND (issue #199).
			//
			// The word right after the target is where a kind goes, and a reference is
			// filled in AFTER the statement's shape is decided — so the parser cannot see
			// what it will be, cannot match it against op.Kinds, and it falls through to a
			// positional word instead. `close <session> $1` closed the WHOLE SESSION
			// rather than channel 2 that way, and answered 204.
			//
			// The alternative costs the caller nothing, because the WHOLE handle is a
			// value: `close $1` with args ["<session>:2"] says the same thing and is
			// already supported.
			//
			// A PAYLOAD VERB IS THE ONE PLACE A LONE REFERENCE IS STILL A VALUE: `call h $1`
			// hands the frame over whole, and there is no kind in that spelling to be
			// confused with. Two words are the ambiguous shape — `call s $1 $2` can only
			// mean "kind, frame" — and that is refused.
			lonePayload := op.Kind == KindPayload && len(rest) == 1
			if len(op.Kinds) > 0 && len(rest) > 0 && !lonePayload && isWholeReference(rest[0].text) {
				where := "where the channel index goes (it folds into the address as <target>:N)"
				opts := []string{
					"an index   — put it in the address:  " + name + " <target>:2",
					"an address — pass the whole handle as the target:  " + name + " $1   args [\"<target>:2\"]",
				}
				if len(op.Kinds) > 0 {
					where = "where a kind or the channel index goes"
					opts = append([]string{
						"a kind    — write it literally, value beside it:  " + name + " <target> " + op.Kinds[0] + " 1",
					}, opts...)
				}
				return Statement{}, false, referenceIsGrammar(op, where, opts...)
			}
			// A kind may also follow the target: `open a1f3 forward`,
			// `read a1f3 file /x`, `rm a1f3 file /x`.
			if kind, inline, ok := kindWordWithKey(op, rest); ok {
				out.Kind = kind
				rest = rest[1:]
				if inline != "" {
					out.Key = inline
				} else if !op.keyIsThePayload() && len(rest) > 0 && !strings.HasPrefix(rest[0].text, "--") {
					out.Key = rest[0].text
					rest = rest[1:]
				}
			}
		}
	}

	switch op.Kind {
	case KindPayload, KindInterpreted:
		// Leading --name flags belong to the directive (`pipe mac --name x --argv
		// go test`); everything from the first non-flag word to the end of the
		// statement is the payload, raw — except a RestValue flag, whose value is
		// the rest of the statement itself.
		i := 0
		for i < len(rest) && strings.HasPrefix(rest[i].text, "--") {
			key, val := splitFlag(rest[i].text)
			if !allowedFlag(op, key) {
				msg := "unknown flag for " + name + ": --" + key
				hint := flagsOf(op)
				if retired, ok := op.RetiredFlags[key]; ok {
					// A retired flag already has a migration sentence, and that beats a
					// list of everything the verb accepts.
					msg += "\n" + retired
					hint = ""
				}
				return Statement{}, false, &Error{
					Op:    name,
					Msg:   msg,
					Usage: op.Usage,
					Hint:  hint,
				}
			}
			if restValueFlag(op, key) {
				if i+1 >= len(rest) || strings.HasPrefix(rest[i+1].text, "--") {
					return Statement{}, false, &Error{
						Op:    name,
						Msg:   "--" + key + " needs a command, e.g. " + name + " <target> --" + key + " sleep 5",
						Usage: op.Usage,
					}
				}
				// A known flag after --argv is the caller's flag, not the
				// program's argument. Feeding it to the program would be the
				// silent drop this directive exists to avoid.
				for _, w := range rest[i+1:] {
					if k, _ := splitFlag(w.text); strings.HasPrefix(w.text, "--") && allowedFlag(op, k) {
						return Statement{}, false, &Error{
							Op:    name,
							Msg:   "flags come before --" + key + ": --" + k + " would otherwise be passed to the program",
							Usage: op.Usage,
						}
					}
				}
				tail := src[rest[i+1].start:bodyEnd]
				if val != "" {
					val += " " + tail
				} else {
					val = tail
				}
				// A RestValue flag requires a following word, so this branch
				// always HAS a value: it is never absent and never empty.
				storeFlag(out.Flags, key, strings.TrimSpace(val))
				i = len(rest)
				break
			}
			hadEquals := strings.Contains(rest[i].text, "=")
			if val == "" && !hadEquals && !valuelessFlag(op, key) && i+1 < len(rest) && !strings.HasPrefix(rest[i+1].text, "--") {
				val = rest[i+1].lit
				hadEquals = true
				i++
			}
			// Three states, preserved: no `=` and no value word means the flag was
			// written without one (nil); `--name=` and an explicitly empty value
			// both carry an explicit empty string.
			if !hadEquals && !valuelessFlag(op, key) && val == "" {
				out.Flags[key] = nil
			} else {
				storeFlag(out.Flags, key, val)
			}
			// THE VALUE ENDED HERE, AND THIS IS THE ONLY PLACE THAT KNOWS IT. Both
			// spellings are covered because the check is about what FOLLOWS the value:
			// `--data a b` and `--data=a b` are the same truncation.
			if err := checkValueWasNotCutOff(op, key, val, rest, i, holes, out.Kind, out.Key); err != nil {
				return Statement{}, false, err
			}
			i++
		}
		// THE WORDS IN FRONT OF A PAYLOAD ARE STILL WORDS. The top of this function skips
		// them because a payload verb's remaining words end in the payload, which is not a
		// word; the flags in front of it are cmd, and this is the one point that knows
		// where the payload starts.
		if op.hasPayload() {
			if err := checkOneWordOneLanguage(op, rest[:i], holes); err != nil {
				return Statement{}, false, spelledPath(err, out.Path, holes)
			}
		}
		if i == len(rest) {
			if op.MinArgs > 0 {
				return Statement{}, false, &Error{Op: name, Msg: "directive " + name + " needs a payload", Usage: op.Usage}
			}
			break
		}
		if len(op.RestValue) > 0 {
			return Statement{}, false, &Error{
				Op:    name,
				Msg:   name + " takes its program via --" + op.RestValue[0] + ", not a bare payload: " + name + " <target> --" + op.RestValue[0] + " <command> [args…]",
				Usage: op.Usage,
			}
		}
		start, end := rest[i].start, bodyEnd
		if op.payloadStopsAtWord() {
			// An interpreted payload is a NAME, not a command line: it stops at
			// that word, because more words follow it (`alias jira mcp open …`).
			end = int(rest[i].end)
			out.Args = append(out.Args, texts(rest[i+1:])...)
		} else if f := trailingFlagInPayload(op, rest[i:]); f != "" {
			// A FLAG AFTER THE PAYLOAD IS NOT A FLAG, IT IS PAYLOAD BYTES (#285).
			//
			// The payload is "everything from here to the end of the line", so a flag
			// written at the tail is handed to whatever interprets those bytes. For a
			// frame that reads as a JSON syntax error about a document that is valid:
			//
			//   call h {"method":"Page.enable"} --json
			//   -> the frame is not JSON: invalid character '-' after top-level value
			//
			// and the hint then advised quoting the frame, which was never the problem.
			// The rule the caller needs already exists for the other end of the line
			// ("flags come after the target, not before it"); this is the same rule at
			// the tail, and it only fires for a flag this directive DECLARES — an
			// argument that happens to start with `--` belongs to the command being
			// run, and refusing it would break `run s1:0 $1 --version`.
			return Statement{}, false, &Error{
				Op:    name,
				Msg:   "flags come before the payload, not after it: " + name + " <target> " + f + " <payload>",
				Usage: op.Usage,
			}
		}
		// THE SPACE BEFORE A SEPARATOR IS THE SEPARATOR'S, NOT THE PAYLOAD'S (dogfood
		// round 10 §4). `src[start:end]` runs to the `&` or `;`, so `run h:1 $1 &`
		// handed the terminal `echo hi ` — a byte the caller wrote to separate two
		// directives, arriving as payload. An end-of-line statement already trims it
		// (the parser's End offset stops at the last word), so the separator case has
		// to trim it too or the same value has two lengths.
		out.Payload = payloadText(strings.TrimRight(src[start:end], " \t"), op)

	case KindFlags:
		for i := 0; i < len(rest); i++ {
			w := rest[i]
			if !strings.HasPrefix(w.text, "--") {
				out.Args = append(out.Args, w.text)
				continue
			}
			key, val := splitFlag(w.text)
			if !allowedFlag(op, key) {
				msg := "unknown flag for " + name + ": --" + key
				hint := flagsOf(op)
				if out.Kind == "ext" && (name == "create" || name == "edit") {
					// THE HINT FOR THE WHOLE VERB IS THE WRONG LIST HERE: it names
					// --host and --port, and an extension is a document — an agent
					// that follows it writes a second refused line (dogfood round 9).
					takes := "create ext takes --template and --values"
					if name == "edit" {
						takes = "edit ext takes --template, --values, --old-text and --new-text"
					}
					hint = takes + "; every field of an extension is a key in config.toml, not a flag"
				}
				if retired, ok := op.RetiredFlags[key]; ok {
					msg += "\n" + retired
					hint = ""
				}
				return Statement{}, false, &Error{
					Op:    name,
					Msg:   msg,
					Usage: op.Usage,
					Hint:  hint,
				}
			}
			/* A RestValue flag takes the REST of the line, exactly as it does for
			   the payload kinds: its value is a word list (`--args sh -c 'a,b'`),
			   and stopping at the first word would drop the program's arguments
			   without an error — the silent drop this flag list exists to avoid.
			   It must come last, and a known flag after it is refused rather than
			   handed to the program. */
			if restValueFlag(op, key) {
				if i+1 >= len(rest) || strings.HasPrefix(rest[i+1].text, "--") {
					return Statement{}, false, &Error{
						Op:    name,
						Msg:   "--" + key + " needs arguments, e.g. " + name + " … --" + key + " mcp",
						Usage: op.Usage,
					}
				}
				for _, later := range rest[i+1:] {
					if k, _ := splitFlag(later.text); strings.HasPrefix(later.text, "--") && allowedFlag(op, k) {
						return Statement{}, false, &Error{
							Op:    name,
							Msg:   "flags come before --" + key + ": --" + k + " would otherwise be passed as an argument",
							Usage: op.Usage,
						}
					}
				}
				tail := src[rest[i+1].start:bodyEnd]
				if val != "" {
					val += " " + tail
				} else {
					val = tail
				}
				storeFlag(out.Flags, key, strings.TrimSpace(val))
				break
			}
			hadEquals := strings.Contains(w.text, "=")
			if val == "" && !hadEquals && !valuelessFlag(op, key) && i+1 < len(rest) && !strings.HasPrefix(rest[i+1].text, "--") {
				val = rest[i+1].lit
				hadEquals = true
				i++
			}
			if !hadEquals && !valuelessFlag(op, key) && val == "" {
				out.Flags[key] = nil
			} else {
				storeFlag(out.Flags, key, val)
			}
			if err := checkValueWasNotCutOff(op, key, val, rest, i, holes, out.Kind, out.Key); err != nil {
				return Statement{}, false, err
			}
		}
	}

	// A REFERENCE THAT LANDED IN A POSITIONAL WORD WAS REFUSED A ROLE (issue #198).
	//
	// Reaching here with a reference in Args means the word it was meant to be could
	// not become it: a kind, a flag name and a key name are matched against a table
	// BEFORE the value exists, and a channel index is folded before it too. What is
	// left is an argument the verb may never read — silently, which is how a command
	// changes its subject.
	//
	// DataArgs is the per-directive whitelist, counted from the end. Everything in
	// front of it is grammar.
	if first := len(out.Args) - op.DataArgs; first > 0 {
		for i := 0; i < first; i++ {
			if !isWholeReference(out.Args[i]) {
				continue
			}
			// NAME THE FLAGS, because "this word is not data" is only half the
			// answer: a caller who put a value here was trying to reach one of them.
			hint := []string{"this word is read by nobody — " + name + " takes its object from the target"}
			if len(op.Flags) > 0 {
				// The declaration carries the value's domain (`cursor:number`); the
				// spelling the caller types is the name alone.
				flag := strings.SplitN(op.Flags[0], ":", 2)[0]
				hint = append(hint, "a value goes after its flag:  "+name+" <target> --"+flag+" $1")
			}
			if op.NoPositional {
				hint = append(hint, "there is no positional word here at all")
			}
			return Statement{}, false, referenceIsGrammar(op, "in a positional word this verb does not read", hint...)
		}
	}

	if op.NoPositional && len(out.Args) > 0 {
		extra := strings.Join(out.Args, " ")
		msg := name + " takes no positional words — its object is the TARGET and its detail " +
			"is a KIND and that kind's key, so the rest of the line (" + extra + ") " +
			"would be read by nobody.\n" +
			"It is refused rather than ignored because a word that goes unread can change what the " +
			"command acts on: `close <session> 99` closed the whole session that way, not channel 99.\n" +
			"If the word was meant to be an index, it belongs in the address: `" + name + " <session>:99`."
		// A FILE STATEMENT IS REFUSED IN ITS OWN WORDS. The generic sentence above
		// sends the caller to `<session>:99`, advice about channels — on `rm s file /a /b`
		// the stray word is a second PATH, and the fix is `;` or `--recursive`, neither of
		// which the generic text names. `read` and `rm` are refused here while `write`,
		// `get` and `create` are refused in the file handler, so both call the one
		// function: two wordings for one mistake is how a page and a refusal disagree.
		if out.Kind == "file" {
			msg = FilePathIsSingular(name, out.Key, extra)
		}
		// AN EXTENSION INSTANCE HAS NO ADDRESS FORM EITHER. `close <session>:99` is
		// advice about channels; on `close ext x abc` the word is an instance handle
		// and the thing that takes it is `--channel` (dogfood round 4, #406).
		if out.Kind == "ext" && name == "close" {
			msg = "close ext takes no word after the name — the rest of the line (" + extra + ") " +
				"would be read by nobody.\n" +
				"An instance a caller holds is named with a flag: `close ext " + out.Key + " --channel <shell_id>`."
		}
		return Statement{}, false, &Error{Op: name, Msg: msg, Usage: op.Usage}
	}

	if op.Kind == KindFlags && op.MaxArgs > 0 && len(out.Args) > op.MaxArgs {
		return Statement{}, false, &Error{
			Op:    name,
			Msg:   name + " takes its words as a flag, not as bare arguments — the rest of the line was \"" + strings.Join(out.Args, " ") + "\". Use --argv.",
			Usage: op.Usage,
		}
	}

	if op.Kind == KindFlags && len(out.Args) < op.MinArgs {
		return Statement{}, false, &Error{
			Op:    name,
			Msg:   "directive " + name + " needs " + fmt.Sprint(op.MinArgs) + " argument(s), got " + fmt.Sprint(len(out.Args)),
			Usage: op.Usage,
		}
	}
	return out, true, nil
}

// trailingFlagInPayload reports the flag a payload verb's tail ends in, when that
// flag is one this directive declares (#285). The payload is "everything from the
// first non-flag word to the end of the line", so a flag written at the tail is
// payload bytes — for a frame that surfaces as a JSON error about a document that
// is valid. Only a DECLARED flag is reported: an argument that happens to start
// with `--` belongs to the command being run.
func trailingFlagInPayload(op Op, payloadWords []word) string {
	if len(payloadWords) == 0 {
		return ""
	}
	// A REFERENCE AT THE TAIL IS A VALUE, NOT THE LAST WORD THE CALLER WROTE (dogfood
	// round 10 §1). The bag appends its `$1`/`$__frame` AFTER the line, so
	// `call <peer> <tool> --json` + args:[{…}] arrives here as [tool --json hole]:
	// the misplaced flag is one word before the end, and looking only at the last word
	// let the splice refusal answer instead, quoting a `$1` nobody typed.
	end := len(payloadWords)
	for end > 0 && isWholeReference(payloadWords[end-1].text) {
		end--
	}
	if end == 0 {
		return ""
	}
	last := payloadWords[end-1]
	if !strings.HasPrefix(last.text, "--") {
		return ""
	}
	key, _ := splitFlag(last.text)
	if allowedFlag(op, key) {
		return "--" + key
	}
	return ""
}

// hasPipeOperator reports whether the shell AST for this statement carries a `|`.
// It is how a refusal knows the caller wrote a pipeline rather than a misspelled
// verb, without a second parse.
func hasPipeOperator(stmt *syntax.Stmt) bool {
	if stmt == nil {
		return false
	}
	bin, ok := stmt.Cmd.(*syntax.BinaryCmd)
	if !ok {
		return false
	}
	return bin.Op == syntax.Pipe || bin.Op == syntax.PipeAll
}

// restValueWritten reports whether the caller actually wrote one of the verb's
// RestValue flags (`connect h --argv ls | wc -l`). That flag owns the rest of the line,
// `|` included, so the character is the remote shell's there and the language's
// everywhere else — the verb cannot decide alone, the line has to say.
//
// IT ASKS THE WORDS, not the parsed flags, because it runs before the statement is
// parsed: the answer decides WHICH reading produces that statement.
func restValueWritten(src string, cmd syntax.Command, op Op) bool {
	if len(op.RestValue) == 0 {
		return false
	}
	call := leadCall(cmd)
	if call == nil {
		return false
	}
	for _, arg := range call.Args {
		w, ok := literalWord(src, arg)
		if !ok || !strings.HasPrefix(w, "--") {
			continue
		}
		if key, _ := splitFlag(w); restValueFlag(op, key) {
			return true
		}
	}
	return false
}

// pipeRule is the sentence that says what `|` is here: the pairings this vocabulary
// declares, or the plain statement that it has none.
func pipeRule(g *Grammar) string {
	pairs := pipePairsPhrase(g)
	if pairs == "" {
		return "This line has a \"|\" in it, and that is not a general pipe: no verb here pipes into " +
			"another.\n" + shellPipeAdvice(g)
	}
	return "This line has a \"|\" in it, and it is not a general pipe: this language pairs " + pairs +
		" and nothing else, and cmd1 | cmd2 is refused rather than run.\n" + shellPipeAdvice(g)
}

// pipePairsPhrase names every pairing this vocabulary declares, as prose: one pair is
// "`read … | write …`", two are "`read … | write …` or `connect … | notify …`". The
// copy pair leads (see Grammar.PipePairs), which is the pair the sentences below explain.
func pipePairsPhrase(g *Grammar) string {
	pairs := g.PipePairs()
	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		parts = append(parts, "`"+p[0]+" … | "+p[1]+" …`")
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " or " + parts[len(parts)-1]
}

// isPipePair reports whether these two verbs are one of the pairs this vocabulary
// declares for `|`. Both ends must be declared and must match: a language with a source
// but no sink has no pipeline, and saying otherwise would refuse with a usage line it
// cannot honour.
func isPipePair(g *Grammar, left, right string) bool {
	for _, p := range g.PipePairs() {
		if p[0] == left && p[1] == right {
			return true
		}
	}
	return false
}

// pipeUsage is the usage line a `|` refusal prints, from the vocabulary: the copy pair
// spelled out with its arguments (that is the shape worth copying), then any other
// pairing by name.
//
// THE LEFT END NAMES BOTH SOURCES A COPY READS FROM, because it is the same pair either
// way: `read <session> <index>` is a channel and `read <session> file <path>` is a file,
// and a usage line that printed only the channel made the file form look illegal.
func pipeUsage(g *Grammar) string {
	src, sink := g.PipePair()
	if src == "" || sink == "" {
		return ""
	}
	usage := src + " <session> <index> [--stream o|e|all] | " + sink + " <session> file <path>"
	usage += "   |   " + src + " <session> file <path> | " + sink + " <session> file <path>"
	for _, p := range g.PipePairs() {
		if p[0] == src && p[1] == sink {
			continue
		}
		usage += "   |   " + p[0] + " … | " + p[1] + " …"
	}
	return usage
}

// shellPipeAdvice says where a shell pipeline belongs, in this vocabulary.
//
// THE POINT OF ASKING THE GRAMMAR: an embedder whose language has no channel verb has
// no shell line to hand anywhere, and a hint naming `run h:1 $1` would send its
// callers looking for a verb its help never lists. So the advice is either the verb
// that takes a command line, or the plain fact that a shell pipeline is the shell's
// and has no place in this language at all.
func shellPipeAdvice(g *Grammar) string {
	if v := g.PayloadVerb(); v != "" {
		return "A SHELL pipeline is written inside a payload, where `|` belongs to the shell: `" +
			v + " <channel> $1` with args [\"ls | wc -l\"]."
	}
	return "A SHELL pipeline belongs to the shell, and this language has no verb that takes a shell " +
		"command line, so there is nowhere here to write one."
}

// pipeRuleMsg is the refusal for a right-hand side that is not a verb at all.
func pipeRuleMsg(g *Grammar, left, word string) string {
	pairs := pipePairsPhrase(g)
	if pairs == "" {
		return "`" + word + "` is not a directive, and this language has no `|` operator: no verb " +
			"here pipes into another.\n" + shellPipeAdvice(g)
	}
	return "`" + word + "` is not a directive, and the right side of a termcp `|` must be one of the " +
		"verbs this language pairs: " + pairs + " — `" + left + " | " + word + "` is not a pipe.\n" +
		shellPipeAdvice(g)
}

// quoteLayerHint explains a QUOTING failure when the verb was one whose payload is
// shell-neutral bytes (issue #354).
//
// The failure it answers is the one a caller cannot diagnose from the message: a frame
// is a JSON document, JSON does not escape an apostrophe, and yet typing one inside a
// single-quoted frame produces "reached EOF without closing quote" — a complaint about
// the SHELL's quoting, from a verb whose payload the shell is not supposed to read. The
// caller then tries `\'`, which POSIX reads as "close, escaped quote, reopen".
//
// THAT SPELLING IS REFUSED NOW, so the hint must not send the caller back to it: a frame
// is DATA (a named value, a tool's argument object, a file), and those routes have no
// shell-quoting layer to get wrong. Naming the dead spellings here would be a second
// refusal dressed as help.
func quoteLayerHint(src string, g *Grammar) string {
	if !strings.ContainsAny(src, "'\"") {
		return ""
	}
	// WHICH VERB IS THIS? The first word is enough: the parse failed, so there is no
	// statement to ask, and the caller's own first word is what identifies the intent.
	fields := strings.Fields(strings.TrimLeft(src, " \t"))
	if len(fields) == 0 {
		return ""
	}
	op, known := g.Lookup(fields[0])
	if !known || op.PayloadSpan != SpanVerbatim {
		return ""
	}
	return "\n" + op.Name + " takes a VERBATIM payload — the frame is read as bytes, not as shell text, " +
		"so JSON written into the line is refused by name: the line is split into words first, and its " +
		"quotes would arrive at the peer as something else. Three routes parse, in order of how little " +
		"they ask of the quoting layer:\n" +
		"  a named value            " + op.Name + " <peer> $FRAME      with args: {\"FRAME\": {…}} — the object IS JSON\n" +
		"  read it from a file      " + op.Name + " <peer> @/tmp/frame.json\n" +
		"  a tool call's arguments  " + op.Name + " <peer> <tool>     with args: [{…}] — for an MCP tool"
}

// blankLine is the gap between the refusal and the extra paragraph that explains it.
const blankLine = "\n\n"

// spliceShapeIn reports the first reference-shaped `$` in a text, or "".
//
// ONLY REFERENCE-SHAPED COUNTS. A bare `$` is a character — jQuery's `$(`, a regex, a
// price — and `$(...)` is not a reference either: the brace is what the grammar reads, so
// `${` is the shape, and an identifier or a digit after the `$` is a reference.
func spliceShapeIn(text string) string {
	for i := 0; i < len(text); i++ {
		if text[i] != '$' || i+1 >= len(text) {
			continue
		}
		next := text[i+1]
		if next == '{' {
			return "${…}"
		}
		if !identByte(next) {
			continue
		}
		end := i + 2
		for end < len(text) && identByte(text[end]) {
			end++
		}
		return text[i:end]
	}
	return ""
}

func identByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// toolArgsShape reports whether a payload is `<tool> <one reference>`: the shape that
// names a tool and hands it the object it takes.
//
// EXACTLY TWO WORDS, the second one a whole reference, the first one not. Anything else
// is a frame with something spliced into it, which is what the caller must not send: a
// tool name is a bare word by construction (`echo`, `read_image`, `mcp__x__y`), so a
// payload that starts with `$` is a frame, and a payload of three words has text after
// the value, which is the splice again.
func toolArgsShape(spelled string) bool {
	fields := strings.Fields(spelled)
	if len(fields) != 2 {
		return false
	}
	if strings.HasPrefix(fields[0], "$") {
		return false
	}
	return isSingleRef(fields[1])
}

// jsonShapeValue is the smallest WHOLE value of the shape a JSON flag declares, for the
// refusal that has to show one.
//
// IT IS THE VALUE, BRACKETS AND ALL, because the two shapes are not interchangeable and
// the refusal is where a caller learns which one they hold: a headers map is {"a":"b"},
// while a targets list is [{"host":"pi"}]. A message that showed the object for both would
// teach `vars: {"F": {"host":"pi"}}` to a caller who then gets "must be a JSON array".
func jsonShapeValue(shape string) string {
	if shape == "array" {
		return `[{"host":"pi"}]`
	}
	return `{"X-Api-Key":"..."}`
}
