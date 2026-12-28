package mcp

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/open-mcp-ai/termcp/internal/ns"
	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
	"github.com/open-mcp-ai/termcp/term/locator"
)

// runDirective dispatches one parsed statement onto the existing handlers.
//
// A directive that names a batch (a comma-separated target) produces one slot per
// entry; everything else produces exactly one. That is the "slots are response
// units" rule: N questions, N answers, each with its own status line.
//
// Namespace reachability is checked HERE, once, before dispatch. The outer tool
// call cannot do it: `term` carries its target inside `cmd`, so the guard that
// reads `shell_id`/`session_id` arguments sees nothing to resolve and admits
// everything. Directives that reach a handler still get the full admission (the
// handler path runs checkAdmission again); the ones that read a manager directly
// — info, ps, span — would otherwise be reachable across namespaces, which is
// exactly the isolation this feature promises.
func (s *Server) runDirective(ctx context.Context, stmt directive.Statement, win termArgs) []envelope.Slot {
	// A HANDLE THE RECONCILER TOOK AWAY EXPLAINS ITSELF HERE, once, for every
	// directive that names one.
	//
	// The channel-level 404 used to be a bare "not found", which reads the same as
	// a typo — and docs/api.md promises the id that named an instance answers with
	// what happened to it (dogfood on #183). Answering at the entrance covers
	// read/input/key/resize/close alike: they all resolve through this one place.
	//
	// The idle clock is renewed in the guard, which already resolves every id
	// spelling — one owner for "is this channel live", not two.
	if stmt.Target != "" {
		if ghost := s.explainClosedChannel(stmt); ghost != nil {
			return []envelope.Slot{*ghost}
		}
	}
	if bad := s.refuseForeignTarget(ctx, stmt); bad != nil {
		return []envelope.Slot{*bad}
	}
	// A CHANNEL DIRECTIVE TAKES A CHANNEL, and the check happens here as well as at
	// parse time. Parse-time covers the ordinary path (the target word is visible in
	// the statement); this one covers the paths the parser cannot see — an alias
	// whose expansion supplies the target, and a target that reached dispatch by
	// some route other than parseStatement. Two enforcement points, one rule, so a
	// future entry cannot reintroduce the silent primaryShell fallback.
	if op, ok := directive.Lookup(stmt.Op); ok && op.TargetKind == directive.TargetChannel {
		if stmt.Target != "" && !directive.NamesAChannel(stmt.Target) {
			return []envelope.Slot{badRequest(stmt,
				directive.ChannelTargetProblem(op, stmt.Target)+"\n"+op.Usage)}
		}
	}
	switch stmt.Op {
	// --- verbs whose target is already the node they act on ---
	//
	// TargetChain normalised `a1f3 1` to `a1f3:1` at parse time, so these four see
	// one spelling and need no kind handling at all.
	case "run":
		return s.directiveRun(ctx, stmt, win)
	case "input":
		return s.directiveType(ctx, stmt, win)
	case "key":
		return s.directiveKey(ctx, stmt, win)
	case "resize":
		return []envelope.Slot{s.directiveResize(ctx, stmt, win)}
	case "span":
		return []envelope.Slot{s.directiveSpan(ctx, stmt, win)}
	case "reader":
		return []envelope.Slot{s.directiveReader(ctx, stmt, win)}
	case "get":
		// `get ext:<name> tools` IS THE DISCOVERY HALF OF `call ext:<name> <tool>`. Same name,
		// same resolution, same restart transparency — and the words that follow `get` (`tools`,
		// `prompts`) are the ones the address already answers, so nothing new is being taught.
		//
		// `get ext <name>` (no colon) stays the SAVED extension: its document, its fields, its
		// status. The colon form is the one that is RUNNING. A caller that wanted the file and
		// got the live instance has mixed up two words, so the refusal for a wrong word names
		// both spellings.
		if name, ok := extNameFromTarget(stmt.Target); ok {
			resolved, bad := s.resolveExtAddress(ctx, stmt, name)
			if bad != nil {
				return []envelope.Slot{*bad}
			}
			stmt = resolved
		}
		// THE NODE'S NAME, NEVER A BLANK (dogfood round 16 M3): `get <channel> --template`
		// read "`get ` has no document" because Kind is empty for a session or channel
		// address, and the flag loop below called that same address "the session". One
		// label answers both: the kind when the tree declared one, else what the address
		// is.
		kindLabel := stmt.Kind
		if kindLabel == "" {
			kindLabel = "the session"
			if locator.SplitHandle(stmt.Target).Index > 0 {
				kindLabel = "the channel"
			}
		}
		// --template NAMES A DOCUMENT, AND ONLY AN EXTENSION HAS ONE. On `get host` it
		// would parse and be dropped, which is the failure this codebase keeps repeating:
		// a flag accepted by the grammar and read by nobody. Refused by name, before the
		// handler can answer as though it had honoured it.
		if stmt.Kind != "ext" && boolFlag(stmt, "template") {
			return []envelope.Slot{badRequest(stmt,
				"--template reads an extension's config.toml, and `get "+kindLabel+"` has no document. "+
					"`get "+kindLabel+"` already reads every field it holds.\n"+
					"Example: get ext <name> --template   # the document, which `edit ext <name> --template` accepts back")}
		}
		// --all WIDENS ONE NODE AND ONLY ONE (dogfood round 22): `get ext <name> --all` is
		// that extension's whole reference; every other node `get` answers is already whole,
		// so the flag parsed and changed nothing — the exact failure `help ls` names ("a verb
		// with no --all refuses the word") on the one verb that declares it for another node.
		if stmt.Kind != "ext" && boolFlag(stmt, "all") {
			return []envelope.Slot{badRequest(stmt,
				"--all widens one node and only one: `get ext <name> --all` is that extension's whole reference. "+
					"`get` already answers every field the other nodes hold, so the flag would change nothing.\n"+
					"Example: get ext <name> --all   # the reference; without it, the fields `get ext` names")}
		}
		// A FLAG READ BY ONE NODE IS NOT A FLAG OF THE VERB (dogfood round 25):
		// `get host internal --format bogus --op bogus --full --limit 1 --offset 1
		// --length 1` answered 200 six times with the identical body, while `ls host
		// --json` is refused by name and both help pages state the rule this breaks
		// ("a flag that parses and does nothing answers a different question than the
		// one asked"). Each of the six is read by exactly one kind of node, so on any
		// other node the flag is refused rather than dropped.
		// A FILE STATEMENT WITH ITS PATH AFTER A FLAG IS THE OTHER MISTAKE (dogfood round
		// 2): `get s file --full /a` must keep answering "the path goes right after
		// `file`", which directiveFile does, so the loop below defers to it.
		misplacedPath := stmt.Kind == "file" && stmt.Key == "" && len(stmt.Args) > 0
		for _, f := range []string{"op", "offset", "length", "limit", "full", "format"} {
			if misplacedPath {
				break
			}
			if stmt.FlagState(f) == directive.FlagAbsent {
				continue
			}
			// THE THREE CDP FLAGS ARE READ BY A TAB READ ALONE (`cdp:N@<targetId> text|…`),
			// and `cdp:1` without an `@` names the connection, not a page — so the flag
			// has nothing to change there either. Checking it here (dogfood round 27)
			// makes the six flags answer the same way: a 400 naming the flag, before the
			// node is looked up, instead of three 400s and three 404s about a missing
			// browser.
			if own := getFlagOwner[f]; own.kind == stmt.Kind && (own.kind != "cdp" || strings.Contains(stmt.Key, "@")) {
				continue
			}
			return []envelope.Slot{badRequest(stmt, "`--"+f+"` on `get` is read by "+getFlagOwner[f].where+
				" alone: `get "+kindLabel+"` answers the fields the node holds, so the flag would change nothing "+
				"and it is refused rather than dropped.")}
		}
		if stmt.Kind == "task" {
			// A RECEIPT IS READ WITHOUT A SESSION behind it: the transfer it describes
			// outlived the call that started it, and the caller may have no session
			// handle at all by now. `get task <id>` therefore takes no target.
			return []envelope.Slot{s.directiveGetTask(ctx, stmt, win)}
		}
		if stmt.Kind == "host" {
			// `get host <name>` reads one entry back. Without it a caller could create,
			// edit and delete a host but never see what it holds, so a partial edit had
			// to be done blind.
			return []envelope.Slot{s.directiveHost(ctx, withFlags(stmt, map[string]string{
				"action": "get", "name": stmt.Key,
			}), win)}
		}
		if stmt.Kind == "ext" {
			// `get ext <name>` reads one template back, which is what makes `ls ext
			// <name>` refusable by name rather than by a shrug. Without it the only way
			// to see one extension was the full listing, so a caller that mistyped a
			// name got fourteen rows and believed it had filtered (issue #143).
			//
			// `--template` IS FORWARDED AS THE SAME NAME on the other side, because it is
			// the other half of one door: `get ext x --template` returns what
			// `edit ext x --template` takes. A valueless selector here, a document there,
			// and neither spelling has to be learned twice.
			return []envelope.Slot{s.directiveExtension(ctx, withFlags(stmt, map[string]string{
				"action": "get", "name": stmt.Key,
			}), win)}
		}
		// A PEER'S OWN STATE IS READ HERE, not from the SSH side. `get a1f3 cdp`
		// describes the browser (attached pages, frame cursor); `get a1f3 cdp:1@<id>` names
		// one page and its live reads; `get a1f3 cdp protocol Page` reads the live signature the browser
		// publishes about itself. All three are answered from the peer, so they are
		// routed before the session/file branches that would otherwise refuse them.
		if isPeerKind(stmt.Kind) {
			h, index, bad := s.peerOf(ctx, stmt)
			if bad != nil {
				return []envelope.Slot{*bad}
			}
			if stmt.Kind == "cdp" {
				word, rest := "", stmt.Args
				if peerSubcommand("cdp", stmt.Key) {
					word = stmt.Key
				} else if len(rest) > 0 {
					word, rest = rest[0], rest[1:]
				}
				if word != "" && word != "protocol" {
					callCtx, cancel := context.WithTimeout(ctx, peerCallWindow(win))
					defer cancel()
					return []envelope.Slot{namePeerTimeout(callCtx, cdpRead(callCtx, stmt, h, index, word, rest))}
				}
			}
			// `protocol` IS A CHILD OF THE CONNECTION, so it arrives in one of two
			// positions depending on whether the address was qualified:
			//   get internal cdp protocol      -> Key="protocol"
			//   get internal cdp:1 protocol    -> Key="1", Args[0]="protocol"
			// Both mean the same thing; the second is what a caller copies out of a reply.
			if stmt.Key == "protocol" || (len(stmt.Args) > 0 && stmt.Args[0] == "protocol") {
				domain := ""
				if stmt.Key == "protocol" {
					if len(stmt.Args) > 0 {
						domain = stmt.Args[0]
					}
				} else if len(stmt.Args) > 1 {
					domain = stmt.Args[1]
				}
				return []envelope.Slot{s.cdpProtocol(ctx, stmt, h, domain)}
			}
			// `tools` IS THE MCP SIBLING OF `protocol`: the peer's own table, read live,
			// in the same two positions (`mcp tools` and `mcp:1 tools`). An argument names
			// one tool and prints its full input schema.
			if stmt.Kind == "mcp" && (stmt.Key == "tools" || (len(stmt.Args) > 0 && stmt.Args[0] == "tools")) {
				tool := ""
				if stmt.Key == "tools" {
					if len(stmt.Args) > 0 {
						tool = stmt.Args[0]
					}
				} else if len(stmt.Args) > 1 {
					tool = stmt.Args[1]
				}
				return []envelope.Slot{s.mcpToolList(ctx, stmt, h, win, tool)}
			}
			// `prompts` IS THE PEER'S OTHER NAMED TABLE. It sits on the same verb and in
			// the same positions, because the question is the same one (`what does this
			// peer publish, by name`) and only the answer's shape differs.
			if stmt.Kind == "mcp" && (stmt.Key == "prompts" || (len(stmt.Args) > 0 && stmt.Args[0] == "prompts")) {
				rest := stmt.Args
				if stmt.Key != "prompts" {
					rest = stmt.Args[1:]
				}
				if len(rest) == 0 {
					return []envelope.Slot{s.mcpPromptList(ctx, stmt, h, win)}
				}
				return []envelope.Slot{s.mcpPromptGet(ctx, stmt, h, win, rest)}
			}
			// A WORD THE PEER DOES NOT HAVE IS REFUSED, not ignored. `get a1f3 mcp:1
			// bogus` used to answer 200 with the generic description: the reply looked
			// like success and said nothing about the word, so the caller read it as
			// "that is the answer" and kept the spelling. The `call … tools` family in
			// #356 is exactly this — 6 attempts, 6 failures, all from a word in the
			// wrong layer.
			if len(stmt.Args) > 0 {
				words := peerSubcommands(stmt.Kind)
				if len(words) == 0 {
					return []envelope.Slot{badRequest(stmt, "`"+stmt.Target+" "+stmt.Kind+
						"` takes nothing after the address: a raw frame channel has no subcommands. "+
						"`read`/`call` take the frame itself.")}
				}
				// THE ADDRESS AS THE CALLER WROTE IT: `h.index` is the connection the
				// lookup resolved, which is what `dash(index)` above is not — that one
				// is the PAGE inside a browser peer, and it is empty here.
				addr := stmt.Target + " " + stmt.Kind
				if h.index != "" {
					addr += ":" + h.index
				}
				// NOT badRequest: that helper appends the verb's generic example, and the
				// generic `get` example reads a file. Two lines below a peer refusal, a
				// file example is one more address to reconcile (the failure #356 counts).
				//
				// ONE PAIR OF LINES PER WORD, built from the table, and both columns aligned
				// against the WIDEST spelling (a word plus ` <name>`): a refusal that printed
				// the first word twice ("the list" / "one entry's full detail") stopped being
				// true the moment a second word existed, and a ragged column is where a
				// caller concludes it is reading two different grammars.
				return []envelope.Slot{{Code: 400, Headers: map[string]string{
					"Path": stmt.Path, "Error-Code": CodeInvalidArgument},
					Body: "`" + stmt.Args[0] + "` is not something `" + stmt.Target + " " + stmt.Kind +
						":` answers. The words that follow the address are: " + strings.Join(words, ", ") +
						", and each takes an optional name after it:\n" + wordLines(addr, wordForms(words))}}
			}
			callCtx, cancel := context.WithTimeout(ctx, peerCallWindow(win))
			defer cancel()
			return []envelope.Slot{namePeerTimeout(callCtx, s.cdpDescribe(callCtx, stmt, h, index))}
		}
		// `get <channel> tools` IS THE STDIO SIBLING OF `get <session> mcp:1 tools`
		// (issue #316). An extension channel that runs a stdio MCP server offers the same
		// table, so the word has to mean the same thing on the address a caller actually
		// holds — the handle `open ext` printed. On any other channel `tools` is not a
		// word this address answers, and the ordinary channel description is the reply
		// (that is the unchanged path below).
		//
		// A WORD IT DOES NOT HAVE IS REFUSED BY NAME on such a channel, the same rule the
		// `mcp:` branch above applies. Without it `get <handle> resources` answered the
		// ORDINARY CHANNEL DESCRIPTION with 200 — the same "success that answers a
		// different question" the peer branch exists to remove, on the address whose
		// whole point is being a real MCP server.
		if stmt.Kind == "" && s.stdioMCPChannel(stmt.Target) != "" {
			word, rest := stmt.Key, stmt.Args
			if word == "" && len(rest) > 0 {
				word, rest = rest[0], rest[1:]
			}
			switch word {
			case "":
				// No word: the ordinary channel description, below.
			case "tools":
				tool := ""
				if len(rest) > 0 {
					tool = rest[0]
				}
				return []envelope.Slot{s.extStdioToolList(ctx, stmt, stmt.Target, win, tool)}
			case "prompts":
				if len(rest) == 0 {
					return []envelope.Slot{s.extStdioPromptList(ctx, stmt, stmt.Target, win)}
				}
				return []envelope.Slot{s.extStdioPromptGet(ctx, stmt, stmt.Target, win, rest)}
			default:
				return []envelope.Slot{{Code: 400, Headers: map[string]string{
					"Path": stmt.Path, "Error-Code": CodeInvalidArgument},
					Body: "`" + word + "` is not something `" + stmt.Target + "` answers. The words that follow " +
						"this address are: " + strings.Join(stdioMCPWords, ", ") + ", and each takes an optional " +
						"name after it:\n" + wordLines(stmt.Target, wordForms(stdioMCPWords))}}
			}
		}
		// `--offset`/`--length` ON `get` BELONG TO `--op sha256` ONLY: accepting them on
		// `get <session>` or `--op stat` and dropping them would answer a different
		// question than the one asked.
		if stmt.Kind != "file" || func() string { op, _ := stmt.Flag("op"); return op }() != "sha256" {
			for _, f := range []string{"offset", "length"} {
				if stmt.FlagState(f) != directive.FlagAbsent {
					return []envelope.Slot{badRequest(stmt, "`--"+f+"` on `get` only applies to `get <session> file <path> --op sha256`, "+
						"where it bounds the byte range hashed. For reading a range of bytes use `read <session> file <path> --offset …`.")}
				}
			}
		}
		if stmt.Kind == "file" {
			// --op names a SUB-ACTION; the sfTP layer groups those under an action
			// (perm, link, fs) and dispatches again inside the group. The group is
			// derivable from the op, so the caller never has to know it — and asking for
			// `--op stat` must not reach the fs group, where the answer is "action must
			// be truncate, realpath, or statvfs".
			op, _ := stmt.Flag("op")
			if op == "" {
				return []envelope.Slot{s.directiveFile(ctx, withFlags(stmt, map[string]string{
					"action": "stat", "remote-path": stmt.Key,
				}), win)}
			}
			action, ok := fileGroupForOp(op)
			if !ok {
				if owner, how := opOwnerVerb(op); owner != "" {
					return []envelope.Slot{badRequest(stmt, "`get --op "+op+"` is not a get word: "+how)}
				}
				return []envelope.Slot{badRequest(stmt, "get --op does not know "+quoteOrDash(op)+
					". It takes stat, realpath, readlink, getwd, urls, sha256 (a describe verb reads, so the "+
					"mode/owner/time/truncate operations are not here): use `write <session> file <path> --op "+
					"chmod|chown|chtimes|truncate|statvfs|replace` for those.")}
			}
			// THE MUTATING WORDS ARE NOT THIS VERB'S, even though the table that groups
			// them is shared. `get --op chmod` used to pass validation and reach the file
			// handler: a verb documented as describe, taking a word that changes a file,
			// refused only if a mode happened to be missing. A describe verb that can
			// mutate is the kind of surprise a caller cannot recover from.
			switch op {
			case "chmod", "chown", "chtimes", "truncate", "statvfs":
				return []envelope.Slot{badRequest(stmt, "`get --op "+op+"` is a write: `get` describes. "+
					"Use `write <session> file <path> --op "+op+"`, which is the same word on the verb that changes it.")}
			}
			return []envelope.Slot{s.directiveFile(ctx, withFlags(stmt, map[string]string{
				"action": action, "op": op, "remote-path": stmt.Key,
			}), win)}
		}
		return []envelope.Slot{s.directiveInfo(ctx, stmt, win)}
	case "notify":
		// THE RIGHT HALF OF `connect … | notify …` is only reachable through its left
		// half, so reaching it here means something routed it alone — and a toast about a
		// session nobody named is the silent kind of wrong. Refused by name, the way `read`
		// refuses a stranded `write`.
		if stmt.Piped {
			return []envelope.Slot{badRequest(stmt, "this is the right half of a `|`; it runs as part of the pipeline")}
		}
		return []envelope.Slot{s.directiveNotify(ctx, stmt, win)}
	case "help":
		return []envelope.Slot{s.directiveHelp(ctx, stmt, win)}

	// --- connect: a new SSH link ---
	case "connect":
		// `connect <host> | notify …` IS ONE INSTRUCTION: start the session and pull the
		// person to THIS one. The pairing is declared in the table, so the parser has
		// already refused every other right half by the time the pair arrives here.
		if stmt.Pipe != nil {
			return s.connectNotify(ctx, stmt, win)
		}
		return s.directiveOpen(ctx, stmt, win, wantPTY(stmt))

	// --- auth: answer the question a pending connect is parked on ---
	case "auth":
		return []envelope.Slot{s.directiveAuth(ctx, stmt, win)}

	// --- open: a child of an existing session, or a peer through it ---
	case "open":
		// --all IS `open ext`'S FLAG, AND ONLY ITS OWN. On `open <session>` the word
		// parsed and changed nothing — the same failure the get guard below refuses
		// (dogfood round 27). `help open --all` is help's flag, not this verb's, so
		// the refusal says which one owns the word in each place.
		if stmt.Kind != "ext" && boolFlag(stmt, "all") {
			// THE WORD GOES AFTER THE EXTENSION NAME, and the example shows that: the copyable
			// line the verb would otherwise append is a CHANNEL example, which is an address
			// for a word this refusal just said does not belong on a session (dogfood round 28).
			return []envelope.Slot{badRequest(stmt,
				"`--all` on `open` is read by `open ext <name> --all` alone: it returns the extension's whole "+
					"reference, and the flag goes AFTER the name. `help open --all` is help's own flag (the whole "+
					"page), and `open "+stmt.Target+
					"` has no longer form to widen, so the flag is refused rather than accepted and ignored.\n"+
					"Example: open ext boxfs --all   # the whole reference; 'get ext <name> --all' is the same document")}
		}
		switch stmt.Kind {
		case "forward":
			// THE DIRECTION IS A FLAG, and local is the default because it is the one a
			// caller reaches for when they say "forward this port" without qualifying it.
			// Without this, every forward was local: `--dynamic` and `--remote` were not
			// flags of `open` at all, so SOCKS5 and remote forwards became unreachable in
			// the rewrite while the detail page still described all three.
			action := "local"
			if boolFlag(stmt, "dynamic") {
				action = "dynamic"
			} else if boolFlag(stmt, "remote") {
				action = "remote"
			}
			return []envelope.Slot{s.directiveForward(ctx, withFlags(stmt, map[string]string{
				"action": action,
			}), win)}
		case "mcp", "cdp", "jrpc":
			// ATTACH RIDES ON OPEN, because attaching a page IS opening a child of the
			// browser — the same verb that opened the browser. The target id is a flag
			// because the key position already names the URL.
			if target, ok := stmt.Flag("target"); ok {
				h, _, bad := s.peerOf(ctx, stmt)
				if bad != nil {
					return []envelope.Slot{*bad}
				}
				return []envelope.Slot{s.cdpAttach(ctx, stmt, h, target)}
			}
			return s.openPeer(ctx, stmt, win, stmt.Kind)
		case "ext":
			// THE EXTENSION LAYER'S OPEN (issue #183). An extension that declares no
			// forward is not dialled until something asks for it, and this is the ask:
			// `open ext <name>` brings it up and hands back the handles, the same way
			// `open <session>` does for a session. There is no target here — the
			// reconciler owns the container, and a caller that could name one would be
			// able to open a channel on somebody else's connection.
			return []envelope.Slot{s.directiveExtensionUse(ctx, stmt, win)}
		default:
			return s.directiveOpen(ctx, stmt, win, wantPTY(stmt))
		}

	// --- ls: every collection is one verb ---
	case "ls":
		return s.directiveLS(ctx, stmt, win)

	// --- rm: a live node, or saved configuration ---
	case "rm":
		// A PREVIEW THAT DELETES IS WORSE THAN NO PREVIEW, and until this guard existed that
		// is what `rm ext <name> --dry-run` was: the flag is declared for sessions, the three
		// kinds below erase whatever it says, and nothing in between looked. --force is
		// refused for the mirror reason — it guards `rm <session>`, where a live transcript
		// would otherwise go unmentioned, and a host, a template and an alias have none — so
		// the caller who added it got a silent success and no way to learn it was ignored.
		//
		// REFUSED BY NAME, NOT IGNORED: the caller's next move differs for each (omit the
		// flag, or inspect first), and a flag that quietly does nothing teaches the wrong
		// thing about the flag.
		if stmt.Kind == "host" || stmt.Kind == "ext" || stmt.Kind == "alias" {
			if boolFlag(stmt, "dry-run") {
				return []envelope.Slot{badRequest(stmt,
					"`--dry-run` previews session deletion only (`rm <session> --dry-run`), and it was not doing even that here: `rm "+stmt.Kind+" <name>` erases it whatever the flag says. Inspect it first with `get "+stmt.Kind+" <name>`, then omit the flag to remove it.")}
			}
			if boolFlag(stmt, "force") {
				return []envelope.Slot{badRequest(stmt,
					"`--force` guards `rm <session>`, where erasing a live transcript would otherwise go unmentioned. `rm "+stmt.Kind+" <name>` has nothing to guard — it IS the request — so the flag is refused rather than silently ignored.")}
			}
		}
		switch {
		case stmt.Kind == "file":
			if boolFlag(stmt, "dry-run") {
				return []envelope.Slot{badRequest(stmt,
					"`--dry-run` previews session deletion only (`rm <session> --dry-run`). File removal is permanent; inspect it first with `get <host> file <path>`, then omit `--dry-run` to remove it.\n"+
						"(The `term` tool's `dry_run: true` argument is a DIFFERENT thing: it checks the line's syntax and runs nothing, so it answers `Verdict: valid-syntax` for this very line — it is not a preview of what would be erased.)")}
			}
			// THE SAME FLAG, THE SAME ANSWER, ON THE FOURTH KIND TOO. `--force` guards
			// `rm <session>`, where erasing a live transcript would otherwise go
			// unmentioned; a file has none, so the flag was accepted and did nothing —
			// the silent success this guard exists to refuse. The three other kinds
			// above already say so; leaving `file` out made `help rm`'s promise ("IT IS
			// A SESSION'S FLAG") false for the one kind most often removed.
			if boolFlag(stmt, "force") {
				return []envelope.Slot{badRequest(stmt,
					"`--force` guards `rm <session>`, where erasing a live transcript would otherwise go unmentioned. `rm <session> file <path>` has nothing to guard — it IS the request — so the flag is refused rather than silently ignored.")}
			}
			return []envelope.Slot{s.directiveFile(ctx, withFlags(stmt, map[string]string{
				"action":      "delete",
				"remote-path": stmt.Key,
			}), win)}
		case stmt.Kind == "host":
			return []envelope.Slot{s.directiveHost(ctx, withFlags(stmt, map[string]string{
				"action": "delete", "name": stmt.Key,
			}), win)}
		case stmt.Kind == "ext":
			return []envelope.Slot{s.directiveExtension(ctx, withFlags(stmt, map[string]string{
				"action": "delete", "name": stmt.Key,
			}), win)}
		case stmt.Kind == "alias":
			return []envelope.Slot{s.directiveAlias(ctx, aliasStatement(stmt, true), win)}
		default:
			// SEVERAL TARGETS IN ONE CALL (#339): a comma list of sessions, or
			// `--dead` for every session that has ended. One slot per entry.
			if slots, isBatch := s.rmBatch(ctx, stmt, win); isBatch {
				return slots
			}
			if strings.TrimSpace(stmt.Target) == "" {
				return []envelope.Slot{badRequest(stmt, "rm needs a target: `rm <session>[,<session>…]` erases "+
					"those sessions, `rm --dead` erases every session that has ended, and "+
					"`rm <session> file <path>` removes a file.")}
			}
			return []envelope.Slot{s.directiveRemove(ctx, stmt, win)}
		}

	// --- close: a channel, a session, a tunnel or a peer ---
	//
	// A NAMED KIND NEVER FALLS THROUGH. `close <session> forward <id>` is a tunnel;
	// `close <session>` is the container. If the kind is one this verb does not
	// handle, the answer is a 400 — not "close whatever the target happened to be".
	// It fell through once: `close <session> mcp 1` parsed the kind away, found no
	// branch, and took the session down, so a caller closing a peer destroyed every
	// channel on the link. That is the same shape as #132 (`close <session> --force`
	// closing the primary channel): a qualifier read as decoration.
	case "close":
		switch stmt.Kind {
		case "ext":
			// HANDING AN INSTANCE BACK (issue #183). An on-demand extension's instances
			// are the caller's to keep or give up, and a caller that knows it has
			// finished says so here rather than leaving a process on the target until
			// its silence runs out. The handle names which one; leaving it off means
			// "all of them", which is what a caller that did not keep the handle means.
			return []envelope.Slot{s.directiveExtensionRelease(ctx, stmt, win)}
		case "task":
			return []envelope.Slot{s.directiveCloseTask(ctx, stmt)}
		case "forward":
			// THE ID IS THE NODE, so it arrives as the key rather than as a flag: the tree
			// says `close <session> forward <id>`, and asking for `--forward-id` here made
			// the same object addressable two ways — a positional key when opening it,
			// a flag when closing it. An explicit flag still wins, so a caller who wrote
			// it out is not punished.
			flags := map[string]string{"action": "close"}
			if stmt.Key != "" {
				flags["forward-id"] = stmt.Key
			}
			return []envelope.Slot{s.directiveForward(ctx, withFlags(stmt, flags), win)}
		case "cdp", "mcp", "jrpc":
			// `close a1f3 cdp:1` detaches one page; `close a1f3 cdp` closes the peer.
			h, index, bad := s.peerOf(ctx, stmt)
			if bad != nil {
				return []envelope.Slot{*bad}
			}
			if index != "" {
				return []envelope.Slot{s.cdpDetach(ctx, stmt, h, index)}
			}
			return []envelope.Slot{s.closePeer(stmt, h)}
		case "":
			// AN EXPLICIT --forward-id NAMES A FORWARD, and it must not be swallowed by
			// the container close (dogfood finding on #159). The parser accepts the flag
			// — it is declared on this verb — and the dispatcher then ignored it, so
			// `close <session> --forward-id fw-…` answered 204 and TERMINATED THE WHOLE
			// SESSION: the caller asked to stop one tunnel and silently lost the
			// connection. `--grace` is the mirror image: a session deadline that must not
			// be ignored either.
			//
			// This is not reading intent out of a flag (the mistake `close <channel>
			// --force` was fixed for): no other object a close can name has a forward
			// id, so the flag picks the node rather than modifying it.
			if fid, ok := stmt.Flag("forward-id"); ok && fid != "" {
				if stmt.FlagState("grace") != directive.FlagAbsent {
					return []envelope.Slot{badRequest(stmt, "`--grace` is a session deadline; "+fid+
						" is a forward, and closing a tunnel has nothing to wait for.\n"+
						"Close the tunnel and the connection separately: `close "+stmt.Target+" --forward-id "+fid+
						"`, then `close "+stmt.Target+" --grace N` if that is also wanted.")}
				}
				return []envelope.Slot{s.directiveForward(ctx, withFlags(stmt, map[string]string{
					"action": "close", "forward-id": fid,
				}), win)}
			}
			if isPeerHandle(stmt.Target) {
				return s.peerChannel(ctx, stmt, win, "close", nil)
			}
			// SEVERAL TARGETS IN ONE CALL (#341): a comma list, `--index 1,2,3`, or
			// `--all`. One slot per target, in the order they were written; a failing
			// entry does not roll back the ones beside it.
			if slots, isBatch := s.closeBatch(ctx, stmt, win); isBatch {
				return slots
			}
			return []envelope.Slot{s.directiveClose(ctx, stmt, win)}
		default:
			return []envelope.Slot{badRequest(stmt, "close does not take a "+stmt.Kind+
				". A peer is closed by its address: `close <session> cdp`.")}
		}

	// --- read: a channel's new bytes, a file's content, or a peer's frames ---
	case "read":
		// A PIPELINE IS ONE STATEMENT WITH TWO ENDS, and it is answered by the copy
		// before any of the single-ended read paths below can claim it.
		if stmt.Pipe != nil {
			return s.pipeCopy(ctx, stmt, win)
		}
		// The right half of a pipeline is only reachable through its left half, so
		// reaching it here means something routed it alone. Refuse rather than run a
		// write against a target nobody named.
		if stmt.Piped {
			return []envelope.Slot{badRequest(stmt, "this is the right half of a `|`; it runs as part of the pipeline")}
		}
		// `--wait` IS A CHANNEL'S LONG POLL, AND IT NAMES NOTHING ON THE OTHER SHAPES.
		// A file read copies a range that is already there, a peer read waits for a frame on
		// a socket, and `--grep` answers from the bytes already on the stream — none of them
		// has a byte stream that can go quiet, so all three would accept the flag and ignore
		// it. That is the one path this surface forbids: the caller would believe it waited.
		if boolFlag(stmt, "wait") {
			switch {
			case stmt.Kind != "":
				return []envelope.Slot{badRequest(stmt, "`--wait` names a channel read: it spends the whole "+
					"timeout instead of ending the wait when the bytes stop arriving. A "+stmt.Kind+" read "+
					"has no stream to watch, so it cannot wait for one.")}
			case stmt.FlagState("grep") != directive.FlagAbsent:
				return []envelope.Slot{badRequest(stmt, "`--wait` and `--grep` are different questions: a "+
					"search answers from the bytes already on the stream and does not wait for more. "+
					"`read <channel> --wait` first, then `--grep` over what arrived.")}
			}
		}
		// `--name`, `--glob` AND `--context` BELONG TO A FILE SEARCH and name nothing on a
		// stream: a channel has no file names to match and no lines-around that `--tail`
		// does not already answer. Refused rather than accepted, because a flag that
		// parses and changes nothing answers a different question than the one asked.
		if stmt.Kind != "file" {
			for _, f := range []string{"name", "glob", "context"} {
				if stmt.FlagState(f) != directive.FlagAbsent {
					return []envelope.Slot{badRequest(stmt, "`--"+f+"` searches FILES (`read <session> file <path> "+
						"--grep RE --"+f+" …`), and a channel read has no file names or file lines to select. "+
						"`--tail N` is the channel spelling for the lines around a match.")}
				}
			}
		}
		if stmt.Kind == "file" {
			// A CHANNEL FLAG ON A FILE READ IS REFUSED, NOT DROPPED. `read s file /x
			// --tail 5` answered 200 with the whole file: --tail, --cursor, --stream,
			// --until, --from-line, --screen and the peer flags are declared on the
			// verb, so they parse, and the file path never looks at them. That is the
			// one shape this surface forbids — the caller asked for the last five
			// lines and cannot tell it was handed everything (dogfood round 9).
			for _, f := range []struct{ flag, instead string }{
				{"tail", "`--grep RE` picks lines, and `--offset N --bytes N` slices bytes"},
				{"from-line", "`--grep RE` picks lines, and `--offset N --bytes N` slices bytes"},
				{"cursor", "a file is read at `--offset N`, not at a channel cursor"},
				{"reader", "a reader is a channel cursor; a file read is at `--offset N`"},
				{"stream", "a file has one stream, and `--mode text|hex|file` says how to render it"},
				{"until", "`--until` waits on a channel's bytes; a file read returns what is there"},
				{"screen", "a screen model is a pty's; a file read is `read <session> file <path>`"},
				{"top", "a screen model is a pty's; a file read is `read <session> file <path>`"},
				{"rows", "a screen model is a pty's; a file read is `read <session> file <path>`"},
				{"since", "`--since` pages a peer's frame log; a file read is `read <session> file <path>`"},
				{"at", "`--at FRAME` slices a peer's frame; a file read is `read <session> file <path>`"},
				{"frame", "frames belong to a peer: `read <session> cdp:N --frame`"},
			} {
				if stmt.FlagState(f.flag) == directive.FlagAbsent {
					continue
				}
				// THE EXAMPLE MATCHES THE REFUSAL (dogfood round 23): withExample appended
				// `read a1f3:1 --grep 'error|fail' --tail 5` — a CHANNEL example, using the
				// very flag this refusal just ruled out — on a refusal about the file form.
				// Naming a file example here stops withExample from adding that one.
				return []envelope.Slot{badRequest(stmt, "`--"+f.flag+"` reads a channel or a peer's frame log, and "+
					"`read <session> file <path>` reads a FILE: nothing here would look at it. "+
					"What a file read takes: "+f.instead+".\n"+
					"Example: read a1f3:1 file app.log --grep RE")}
			}
			flags := map[string]string{
				"action":      "read",
				"remote-path": stmt.Key,
			}
			if mode, ok := stmt.Flag("mode"); ok {
				flags["mode"] = mode
			}
			// `--bytes N` BOUNDS THE READ. It already means exactly this one shape over —
			// `read … file … --bytes 5 | write …` moves 5 bytes — so accepting it here and
			// returning the whole file answered a different question than the one asked,
			// and the caller had no way to tell: 5 was asked for, everything came back.
			// `read` has no `--length`, so there is no second spelling to disambiguate.
			if n, ok := stmt.Flag("bytes"); ok {
				flags["length"] = n
			}
			return []envelope.Slot{s.directiveFile(ctx, withFlags(stmt, flags), win)}
		}
		// A REGISTRY HANDLE IS ALWAYS A FRAME SOURCE; A SHELL IS BYTES UNLESS ASKED.
		//
		// A network peer has no byte stream to speak of, so `read` on one can only mean
		// "the next frame". A pipe channel is the opposite: it is usually a command's
		// output, and only sometimes a JSON-RPC server — so frames need the flag, or
		// every ordinary `read` of a command's output would be parsed as protocol.
		if isPeerKind(stmt.Kind) {
			h, index, bad := s.peerOf(ctx, stmt)
			if bad != nil {
				return []envelope.Slot{*bad}
			}
			// THE FRAME LOG HAS TWO AXES, and the flags pick one of them.
			//   --since  pages forward in TIME: what arrived after n, again and again.
			//   --at     pages inside ONE frame: that frame's bytes from b onward. A
			//            frame too big to inline is answered as a receipt naming its
			//            number, and this is the read that receipt tells you to make.
			// A plain read without either is the other question — the next frame off
			// the queue, once — which is what `send` pairs with.
			if at, ok := stmt.Flag("at"); ok {
				n, err := strconv.ParseInt(strings.TrimSpace(at), 10, 64)
				if err != nil || n < 1 {
					return []envelope.Slot{badRequest(stmt, "--at takes a frame number (the number a receipt reported as Frame), got "+strconv.Quote(at))}
				}
				offset := 0
				if raw, ok := stmt.Flag("offset"); ok {
					v, err := strconv.Atoi(strings.TrimSpace(raw))
					if err != nil || v < 0 {
						return []envelope.Slot{badRequest(stmt, "--offset takes a byte offset, got "+strconv.Quote(raw))}
					}
					offset = v
				}
				limit := 0
				if raw, ok := stmt.Flag("bytes"); ok {
					v, err := strconv.Atoi(strings.TrimSpace(raw))
					if err != nil || v <= 0 {
						return []envelope.Slot{badRequest(stmt, "--bytes takes a positive page size, got "+strconv.Quote(raw))}
					}
					limit = v
				}
				// One page per frame at a time, so the answer is a slice of a known
				// frame rather than an interleaving whose offsets mean nothing.
				return []envelope.Slot{s.pageFrame(stmt, h, n, offset, limit)}
			}
			if since, ok := stmt.Flag("since"); ok {
				n, err := parseSince(since)
				if err != nil {
					return []envelope.Slot{badRequest(stmt, err.Error())}
				}
				grep, _ := stmt.Flag("grep")
				// THE PAGE IS A FILTER, NOT A DIFFERENT STREAM. One socket carries every
				// attached page's frames interleaved, each tagged with its sessionId —
				// so `read <session> cdp:1 --since N` means "the ones that belong to this
				// page". Without the filter the index would be accepted and ignored,
				// which reads like a scoped answer and is not.
				return []envelope.Slot{s.cdpEvents(ctx, stmt, h, index, n, grep, win)}
			}
			return s.peerChannel(ctx, stmt, win, "read", nil)
		}
		if boolFlag(stmt, "frame") {
			return s.peerChannel(ctx, stmt, win, "read", nil)
		}
		return s.directiveRead(ctx, stmt, win)

	// --- write: a file's content ---
	//
	// THE FRAME FORM LIVES ON call. Both are "put bytes somewhere", but a frame is a
	// payload (verbatim, quotes and all) and a file write is a set of flags
	// (--data/--mode/--offset), and one verb cannot take both: the parser has one
	// payload rule per directive, so whichever form it picked would be wrong for the
	// other. `call` already carries a verbatim payload, which is exactly what a frame
	// needs.
	case "write":
		if stmt.Kind == "file" {
			// --old-text makes it a replace: one write verb, and whether it edits in
			// place is a property of what was supplied, not a second word to learn.
			action := "write"
			extra := map[string]string{}
			if _, ok := stmt.Flag("old-text"); ok {
				action = "replace"
			} else if op, ok := stmt.Flag("op"); ok {
				// --op NAMES THE SUB-ACTION and the group comes from the same table `get`
				// uses, so the two verbs cannot drift into disagreeing about what a chmod
				// is. --mode alone still means chmod: a mode with no content can only be
				// a permission change.
				group, known := fileGroupForOp(op)
				if !known {
					// THE LIST IS THE ANSWER, as it is on `get --op`: a caller that chose
					// the wrong verb's word learns BOTH what exists here and where the one it
					// wanted lives — and, when a third verb owns the word, its name.
					//
					// ROUND 34 CAUGHT TWO LIES IN THE OLD SENTENCE: it said this list was
					// "the same vocabulary `get --op` uses" (the two lists are disjoint, and it
					// printed both of them), and it promised the refusal names the owning
					// verb while `--op link` — which `create` owns — pointed nowhere.
					if owner, how := opOwnerVerb(op); owner != "" {
						return []envelope.Slot{badRequest(stmt, "`write --op "+op+"` is not a write word: "+how)}
					}
					return []envelope.Slot{badRequest(stmt, "write --op does not know "+quoteOrDash(op)+
						". It takes chmod, chown, chtimes, truncate, statvfs or replace — one half of the file --op "+
						"vocabulary; `get --op stat|realpath|readlink|getwd|urls|sha256` is the half that only reads, and "+
						"`create --op link` is the one word on create. Content writes take no --op: --data, "+
						"--old-text/--new-text or --recursive.")}
				}
				// THE READ WORDS ARE NOT THIS VERB'S, mirroring `get --op chmod` above: the
				// table that groups the ops is shared, so without this `write … --op stat`
				// answered 200 with a stat and a caller believed a write happened.
				switch op {
				case "stat", "realpath", "readlink", "getwd", "urls", "sha256":
					return []envelope.Slot{badRequest(stmt, "`write --op "+op+"` only reads: `write` changes a file. "+
						"Use `get <session> file <path> --op "+op+"`, which is the same word on the verb that describes it.")}
				}
				action, extra["op"] = group, op
			} else if _, ok := stmt.Flag("mode"); ok {
				if _, hasData := stmt.Flag("data"); !hasData {
					action, extra["op"] = "perm", "chmod"
				}
			}
			flags := map[string]string{"action": action, "remote-path": stmt.Key}
			for k, v := range extra {
				flags[k] = v
			}
			return []envelope.Slot{s.directiveFile(ctx, withFlags(stmt, flags), win)}
		}
		return []envelope.Slot{badRequest(stmt, "write needs a kind: write <session> file <path>")}

	// --- call: one request, one reply ---
	//
	// THE HANDLE MAY BE A PEER OR A SHELL. A network peer is opened with
	// `open <session> mcp <url>` and gets a registry handle; a stdio peer is a pipe
	// channel already running the server, addressed by its channel handle. Both are
	// "something that speaks JSON-RPC", and the caller should not have to know which
	// kind of pipe it is talking through — so one verb covers both.
	case "call":
		// `call ext:<name> <tool>` IS THE STABLE ADDRESS: the name resolves to whatever
		// instance exists now, so a restart does not hand the caller a dead handle. The
		// resolution runs per call and only for this spelling — every other target is left
		// exactly as written.
		if name, ok := extNameFromTarget(stmt.Target); ok {
			if bad := s.extAddressRefusal(ctx, stmt); bad != nil {
				return []envelope.Slot{*bad}
			}
			resolved, bad := s.resolveExtAddress(ctx, stmt, name)
			if bad != nil {
				return []envelope.Slot{*bad}
			}
			stmt = resolved
		}
		// `call … | write …` IS THE THIRD PAIRING: the answer's bytes go to the same sink
		// `read … | write …` uses, so the permission model is the one already there.
		if stmt.Pipe != nil {
			return s.pipeCallWrite(ctx, stmt, win)
		}
		if stmt.Piped {
			return []envelope.Slot{badRequest(stmt, "this is the right half of a `|`; it runs as part of the pipeline")}
		}
		return s.peerChannel(ctx, stmt, win, "call", nil)

	// --- ls on a peer lists what it holds, not what the SSH side holds ---
	//
	// It is the same question `ls <session>` asks (`what hangs off this node`), so
	// it is the same verb. A browser's children are tabs; a jrpc peer has none.
	// (Handled in directiveLS, which every `ls` reaches.)

	// --- configuration, which outlives every session ---
	case "create", "edit":
		act := "create"
		if stmt.Op == "edit" {
			act = "edit"
		}
		switch stmt.Kind {
		case "file":
			// Only create reaches here: a file is made with mkdir, or as a symlink when
			// --target names what it points at.
			//
			// `--op` NAMES EXACTLY ONE WORD HERE (link), and saying so is what stops the
			// other words from being accepted: `--op mkdir` happened to work because
			// mkdir IS the default action, while `--op rename` or `--op delete` — the
			// words a caller guesses from what it wants — were accepted and then made a
			// directory instead. The answer lists where each of them actually lives.
			if op, ok := stmt.Flag("op"); ok && op != "link" {
				return []envelope.Slot{badRequest(stmt, "`create <session> file` takes one --op: link "+
					"(a hard link, with --target naming the file that already exists). Without --op it makes a "+
					"directory; --target alone makes a SYMLINK. Everything else that changes a file is `write "+
					"<session> file <path> --op chmod|chown|chtimes|truncate|statvfs`, and removing one is `rm "+
					"<session> file <path>`. Got --op "+quoteOrDash(op)+".")}
			}
			// --link-path IS DECLARED AND REFUSED, not silently dropped: the link path
			// IS the positional <path>, so a caller that typed it saw a 200 and a
			// symlink it did not describe (round 35).
			if _, ok := stmt.Flag("link-path"); ok {
				return []envelope.Slot{badRequest(stmt,
					"`--link-path` is not how a file is spelled here: the PATH you type IS the link, "+
						"and `--target <path-it-points-at>` is what it points at. "+
						"`create <session> file <link> --target <existing>` makes a symlink; "+
						"`... --target <existing> --op link` makes a hard link.")}
			}
			action := "mkdir"
			flags := map[string]string{"action": action, "remote-path": stmt.Key}
			if target, ok := stmt.Flag("target"); ok {
				// A HARD LINK IS THE SAME SENTENCE with --op link: the key is the new
				// name, --target is what it already exists as. Without this branch a hard
				// link had no spelling at all — `write --op link` wanted existing_path and
				// new_path, and neither is a flag of write.
				if op, _ := stmt.Flag("op"); op == "link" {
					flags["action"] = "link"
					flags["op"] = "link"
					flags["new-path"] = stmt.Key
					flags["existing-path"] = target
					return []envelope.Slot{s.directiveFile(ctx, withFlags(stmt, flags), win)}
				}
				flags["action"] = "link"
				flags["op"] = "symlink"
				flags["link-path"] = stmt.Key
				flags["target"] = target
			}
			return []envelope.Slot{s.directiveFile(ctx, withFlags(stmt, flags), win)}
		case "host":
			if bad := refuseExtensionFlagsOnKind(stmt, "host"); bad != nil {
				return []envelope.Slot{*bad}
			}
			return []envelope.Slot{s.directiveHost(ctx, withFlags(stmt, map[string]string{
				"action": act, "name": stmt.Key,
			}), win)}
		case "ext":
			// AN EXTENSION HAS FOUR FLAGS AND FIFTEEN IT DOES NOT.
			//
			// Its fields live in config.toml, and every one of them used to have a flag
			// here — --command, --url, --allow, --paths, --forwards, --headers, --targets,
			// --args and the rest. Those are gone from the grammar. What is left in it are
			// the flags other kinds read, and on an ext they would parse and be dropped by a
			// handler that never looks at them: `create ext x --description foo` answered
			// 200 and stored nothing.
			//
			// THE REFUSAL IS THE POINT OF THE REMOVAL. A document is written whole, so a
			// field flag could not be honoured even in principle without re-marshalling the
			// file — which is what dropped the author's comments. Refused by name, before
			// the handler runs, with the three lines that do work.
			if bad := refuseNonDocumentFlags(stmt); bad != nil {
				return []envelope.Slot{*bad}
			}
			// `update` was the old name for the same write; ext kept it because the
			// config file calls the field `update`. One verb here, one word there.
			if act == "edit" {
				act = "update"
			}
			// RE-READING THE DOCUMENT IS NOT HERE ANY MORE. It was --apply on this verb, and
			// it had to refuse every other flag to stay honest — a flag that cannot be
			// combined with any other flag is a verb asking to be its own word. It is
			// `apply ext [<name>]` now, and the note that said whether anything rebuilt
			// moved with it (see handleExtensionApply).
			// --values WITHOUT --template IS THE INSTALLATION STEP, not an edit of the
			// document. The two are different questions (what the extension IS, versus what
			// it is on this machine) and they are separate capabilities, so one call must
			// not silently do the other: a caller who sent only values meant only values.
			if _, hasValues := stmt.Flag("values"); hasValues {
				if _, hasTemplate := stmt.Flag("template"); !hasTemplate {
					act = "set"
				}
			}
			return []envelope.Slot{s.directiveExtension(ctx, withFlags(stmt, map[string]string{
				"action": act, "name": stmt.Key,
			}), win)}
		case "alias":
			if bad := refuseExtensionFlagsOnKind(stmt, "alias"); bad != nil {
				return []envelope.Slot{*bad}
			}
			return []envelope.Slot{s.directiveAlias(ctx, aliasStatement(stmt, false), win)}
		}
		usage := ""
		if op, ok := directive.Lookup(stmt.Op); ok {
			usage = "\n" + op.Usage
		}
		return []envelope.Slot{badRequest(stmt, stmt.Op+" needs a kind: "+stmt.Op+" host|ext|alias <name>"+usage)}
	// --- apply: make what runs match what is on disk ---
	case "apply":
		// THE NAME IS OPTIONAL AND IT MEANS SOMETHING. Naming one extension is an ask about
		// that extension — re-read it, rebuild if the template moved, and retry the target,
		// which clears a Stop and starts a lazy one. Naming none is a statement about the
		// store, so a stopped or disabled extension stays where a person put it.
		//
		// It rides the extension tool like every other node verb: one surface, one
		// capability (ext.retry governs both forms), one implementation.
		flags := map[string]string{"action": "apply"}
		if stmt.Key != "" {
			flags["name"] = stmt.Key
		}
		return []envelope.Slot{s.directiveExtension(ctx, withFlags(stmt, flags), win)}
	case "restart":
		// THE VERB THAT DROPS A CHANNEL AND BUILDS IT AGAIN (#406). It is not `apply`
		// (which rebuilds only when the document moved) and not `retry` (a probe, which
		// reuses a channel that still answers), so it is a verb of its own.
		//
		// A NAME IS REQUIRED: without one nothing says which extension's process is wrong,
		// and restarting everything to fix one is a surprise nobody asked for.
		if stmt.Kind != "ext" {
			return []envelope.Slot{{
				Code:    400,
				Headers: map[string]string{"Error-Code": "invalid_argument"},
				Body: "restart takes an extension: `restart ext <name>`. A channel a caller holds " +
					"is closed with `close <session> <index>`; a forward with `close <session> --forward-id <id>`.",
			}}
		}
		if stmt.Key == "" {
			return []envelope.Slot{{
				Code:    400,
				Headers: map[string]string{"Error-Code": "invalid_argument"},
				Body:    "restart needs the extension's name: `restart ext <name>`.",
			}}
		}
		return []envelope.Slot{s.directiveExtension(ctx, withFlags(stmt, map[string]string{
			"action": "restart", "name": stmt.Key,
		}), win)}
	}
	return []envelope.Slot{{
		Code:    400,
		Headers: map[string]string{"Error-Code": "unknown_directive"},
		Body:    "unknown directive: " + stmt.Op,
	}}
}

// refuseForeignTarget applies namespace isolation to every directive, including
// the ones that never reach a handler.
//
// A batch is checked entry by entry and refused as a whole: running part of it
// against somebody else's session would make the refusal partial and the outcome
// unknowable.
// explainClosedChannel answers a directive that names a channel the reconciler
// closed: the id it took away is not a typo, and a caller can only learn that from
// the reply it gets.
func (s *Server) explainClosedChannel(stmt directive.Statement) *envelope.Slot {
	if s.extensions == nil || s.sessMgr == nil {
		return nil
	}
	// Still here: nothing to explain.
	if s.sessMgr.GetChildShell(stmt.Target) != nil || s.sessMgr.GetSessionByShellID(stmt.Target) != nil {
		return nil
	}
	if _, _, _, ok := s.extensions.ExplainClosed("", stmt.Target); !ok {
		return nil
	}
	slot := failureSlot(&toolFailure{code: CodeShellNotFound, msg: s.shellNotFoundMessage(stmt.Target)})
	slot.Headers["Path"] = stmt.Path
	return &slot
}

func (s *Server) refuseForeignTarget(ctx context.Context, stmt directive.Statement) *envelope.Slot {
	callerNS := callerNamespace(ctx)
	if callerNS == "" || stmt.Target == "" {
		return nil // the operator, or a directive that names nothing
	}
	ids, _ := splitBatchIDs(stmt.Target)
	for _, id := range ids {
		if id == "" {
			continue
		}
		single := stmt
		single.Target = id
		sess := s.sessionForStatement(single)
		if sess == nil || ns.Reachable(sess.Namespace, callerNS) {
			continue
		}
		slot := failureSlot(&toolFailure{code: CodeForbidden, msg: ns.ForbiddenForeign(callerNS)})
		slot.Headers["Path"] = stmt.Path
		return &slot
	}
	return nil
}

// sessionForStatement resolves the session a directive names, for the admission
// check. A handle may be a session id, a shell id, or a locator — the same
// spellings the tool surface accepts, because a second spelling rule would be a
// second place to get it wrong.
func (s *Server) sessionForStatement(stmt directive.Statement) *session.Session {
	if stmt.Target == "" || s.sessMgr == nil {
		return nil
	}
	guard := toolGuard{server: s}
	if sess := guard.sessionForSessionID(stmt.Target); sess != nil {
		return sess
	}
	return guard.sessionForShellID(stmt.Target)
}

// The directives themselves.
//
// Each one translates to the handler that already implements it and re-renders
// the reply. Nothing below knows how to write a file, open a port or read a
// buffer; that is what keeps the single entry a re-rendering of the surface
// instead of a parallel implementation of it.

// directiveRun is one command line in one call: type the payload, press enter,
// read the window — and hand back the slot.
//
// The completion rule differs by mode, and that difference is the whole reason
// `run` exists: on a pipe channel the process exiting IS completion, so it
// returns the moment the channel closes; on a pty there is no such signal, so it
// waits out the caller's time window and returns what the terminal produced.
func (s *Server) directiveRun(ctx context.Context, stmt directive.Statement, win termArgs) []envelope.Slot {
	// RECURSIVE ROUTING (#274) COMES FIRST, because it answers a different
	// question from the paths below: does the TARGET name a downstream that
	// speaks this protocol? Only an extension that declared `termcp_tool` and
	// passed verification does, so an ordinary session, channel or `use` host
	// never reaches here and nothing below changes for them.
	if slots, routed := s.termcpRoute(ctx, stmt, win); routed {
		return slots
	}
	// SHORT-CIRCUIT `USE:<HOST>` EXECUTION (#237): `run use:<host> $1`.
	// If the target is a `use` host (bare host name or `use:<host>`), route it
	// through the per-host use container.
	if host, isUse := s.parseUseHost(stmt.Target); isUse {
		slot := s.runUse(ctx, stmt, win, host)
		return []envelope.Slot{slot}
	}

	if ids, isBatch := splitBatchIDs(stmt.Target); isBatch {
		slots := make([]envelope.Slot, 0, len(ids))
		for _, id := range ids {
			single := stmt
			single.Target = id
			slots = append(slots, s.runOne(ctx, single, win))
		}
		return slots
	}
	slot := s.runOne(ctx, stmt, win)
	// A BARE WORD THAT RESOLVES TO NOTHING IS TWO POSSIBILITIES, and only one of
	// them used to be named. `run prod $1` answered `Shell 'prod' not found` even
	// though a saved host profile is a documented target — the caller had to guess
	// that the same word works when the profile exists. Say both roads.
	if slot.Code == 404 && slot.Headers["Error-Code"] == CodeShellNotFound &&
		stmt.Target != "" && !directive.NamesAChannel(stmt.Target) && s.sshConfigs != nil {
		if entry, err := s.sshConfigs.Load(stmt.Target); err == nil && entry != nil {
			slot.Body += "\nThat name IS a saved host profile: `run " + stmt.Target + " $1` targets it directly over a `use` connection, with no session."
		} else {
			slot.Body += "\nIf you meant a saved host profile, `ls host` lists them and `run <host> $1` targets one directly."
		}
	}
	return []envelope.Slot{slot}
}

// runOne executes one `run` against one handle.
func (s *Server) runOne(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	// The cursor is captured BEFORE the bytes go out: the window must start where
	// this command's output begins, or a previous command's unread tail would be
	// delivered as if it belonged to this one.
	start, ok := s.outputSizeFor(stmt.Target)
	if !ok {
		// THE SAME ADVICE ON BOTH ROADS. A finished pipe can be refused here, before
		// anything is typed, or by the write below; only the second used to carry the
		// explanation, so a caller that arrived on the first got "process has exited"
		// with no way forward.
		return s.slotFromFailure(ctx, stmt, pipeClosedHint(stmt.Target, s.probeShell(stmt.Target), s))
	}

	// THE WINDOW IS CHECKED BEFORE ANYTHING IS TYPED, because a 400 must not be a lie.
	//
	// The window is validated where it is read — inside shell_output — and that read
	// happens after this function has typed the line and pressed Enter. So a refusal
	// about the window arrives after the command has already run (issue #179), and a 4xx
	// reads as "nothing happened": the caller retries, and the command runs twice. On a
	// mutating command the retry is the damage.
	//
	// The rule that made this reachable was the upper bound on `timeout`, which only
	// the read validator had (issue #168): every other window number is checked at the
	// entrance, before dispatch, so the tool could not show the lie. Removing that bound
	// removes the trigger; this check removes the CLASS, because the next rule added to
	// the read validator would otherwise arrive after the effect again. The same
	// validator is called with the same numbers, just earlier — one rule, two callers.
	if f := s.checkRunFlags(stmt, win); f != nil {
		return s.slotFromFailure(ctx, stmt, f)
	}
	// A COMPOUND LINE IS CHECKED AGAINST WHAT IS OBSERVED (#311): a program holding the
	// screen, or a command still producing output, refuses it; not knowing refuses nothing
	// and warns instead. Checked here, with the other flags, because a refusal must not
	// arrive after the bytes did.
	warn, gateFail := s.compoundGate(stmt)
	if gateFail != nil {
		return s.slotFromFailure(ctx, stmt, gateFail)
	}

	// THE LINE IS ONE UNIT: THE TEXT AND ITS ENTER LAND TOGETHER (issue #212).
	//
	// These are two calls into the shell layer, and nothing used to keep a second
	// `run` from landing between them -- so two concurrent runs wrote
	// `{"id":1}{"id":2}\n\n`, which is neither two lines nor one valid line, and a
	// line-protocol peer (a stdio MCP server, a JSON-RPC relay) read it as corruption
	// and exited.
	//
	// THE LOCK COVERS THE WRITES ONLY. The wait for output below must not hold it, or
	// a slow command would park every later run on this channel for the length of its
	// window -- the same reason recvReaders is per handle rather than global.
	tok := s.lineToken(stmt.Target)
	select {
	case <-tok:
	case <-ctx.Done():
		return s.slotFromFailure(ctx, stmt, &toolFailure{code: CodeInvalidArgument,
			msg: "timed out waiting for a prior command line on this channel to finish submitting"})
	}
	defer func() { tok <- struct{}{} }()
	_, inputFail := s.callTool(ctx, "shell_input", argsOf("shell_id", stmt.Target, "text", stmt.Payload))
	if inputFail != nil {
		return s.slotFromFailure(ctx, stmt, pipeClosedHint(stmt.Target, inputFail, s))
	}
	keyRes, keyFail := s.callTool(ctx, "shell_key", argsOf("shell_id", stmt.Target, "key", "enter"))
	if keyFail != nil {
		return s.slotFromFailure(ctx, stmt, pipeClosedHint(stmt.Target, keyFail, s))
	}
	// A held command line: review mode staged the text and queued it on the enter.
	// The reply is the review shape, not a read — there is nothing to read yet.
	if held := reviewPendingFrom(keyRes); held != nil {
		return held.slot(stmt.Path)
	}
	slot := s.finishRun(ctx, stmt, win, start)
	if warn != "" && slot.Code < 400 {
		if slot.Headers == nil {
			slot.Headers = map[string]string{}
		}
		slot.Headers["Warning"] = warn
	}
	return slot
}

// finishRun reads the window a command opened at start.
//
// THIS IS THE HALF OF A RUN THAT DOES NOT CARE HOW THE COMMAND GOT THERE, and that is
// why it is a function: a channel run typed the line into a live shell, a use run
// spawned a pipe channel whose process IS the line. From the byte at `start` onward
// both are the same question — what did it print, did it exit, did the window hold —
// and answering it twice is how the two roads ended up disagreeing about a status code,
// a Content-Range and the wording of one refusal.
func (s *Server) finishRun(ctx context.Context, stmt directive.Statement, win termArgs, start int64) envelope.Slot {
	// --grep CHANGES WHAT THE WINDOW COUNTS, so it takes the same path `read` does
	// (matches rather than raw lines) — scoped to this command, which is the region the
	// caller just created (issue #187).
	//
	// IT WAITS FIRST, THE SAME WAY THE PLAIN PATH DOES. A search over bytes that have not
	// arrived is not a search: it scanned nothing and answered "no line matched … in the 0
	// lines scanned", which is true and useless — found by driving it, not by a test. The
	// wait is the same one the read half uses, so the two halves of a `run` cannot
	// disagree about when the command's output is there.
	if _, ok := stmt.Flag("grep"); ok {
		waited := s.awaitRunOutput(ctx, stmt, win, start)
		slot := s.readGrepFrom(ctx, stmt, win, start, readTimeout(remaining(win, waited)))
		if slot.Code < 400 {
			if slot.Headers == nil {
				slot.Headers = map[string]string{}
			}
			// A searched run is still a run: the caller needs the offset its input landed
			// at as much here as anywhere (issue #194).
			slot.Headers["Input-At"] = strconv.FormatInt(start, 10)
			// AND SO IS ITS COMPLETION (issue #310 P3.1): a shell that reports its own
			// exit must not be heard only on the spelling that did not search.
			if end, ok := s.outputSizeFor(stmt.Target); ok {
				s.noteShellCompletion(ctx, stmt, &slot, start, end)
			}
		}
		// A searched run is evidence about completion as much as a plain one: what the
		// next `run` may assume must not depend on which spelling this one used.
		s.noteRunProof(stmt.Target, slot.Headers["Completion"] != "", slot.Headers["Still-Running"] == "true")
		return slot
	}
	slot := s.readSlotAfter(ctx, stmt, win, start)
	s.noteRunProof(stmt.Target, slot.Headers["Completion"] != "", slot.Headers["Still-Running"] == "true")
	return tailSlot(slot, stmt)
}

// probeShell resolves a handle and reports why it cannot be used, so a `run`
// against a missing handle fails before it types anything.
func (s *Server) probeShell(handle string) *toolFailure {
	if _, bad := s.requireShell(handle); bad != nil {
		return failureFromResult(bad)
	}
	return nil
}

// directiveType writes bytes without pressing enter.
func (s *Server) directiveType(ctx context.Context, stmt directive.Statement, win termArgs) []envelope.Slot {
	res, fail := s.callTool(ctx, "shell_input", argsOf("shell_id", stmt.Target, "text", stmt.Payload))
	if fail != nil {
		return []envelope.Slot{s.slotFromFailure(ctx, stmt, pipeClosedHint(stmt.Target, fail, s))}
	}
	if held := reviewPendingFrom(res); held != nil {
		return []envelope.Slot{held.slot(stmt.Path)}
	}
	headers := map[string]string{"Path": stmt.Path}
	s.addUsage(&termReply{win: win}, stmt, headers)
	return []envelope.Slot{{Code: 204, Headers: headers}}
}

// directiveKey presses a named key.
func (s *Server) directiveKey(ctx context.Context, stmt directive.Statement, win termArgs) []envelope.Slot {
	if len(stmt.Args) == 0 {
		return []envelope.Slot{badRequest(stmt, "key needs a key name, e.g. `key a1f3:1 enter`")}
	}
	args := argsOf("shell_id", stmt.Target, "key", stmt.Args[0])
	repeat, err := atoiFlag(stmt, "repeat", 1)
	if err != nil {
		return []envelope.Slot{numericFlagProblem(stmt, "repeat", err)}
	}
	if repeat > 1 {
		args["repeat"] = float64(repeat)
	}
	res, fail := s.callTool(ctx, "shell_key", args)
	if fail != nil {
		return []envelope.Slot{s.slotFromFailure(ctx, stmt, fail)}
	}
	if held := reviewPendingFrom(res); held != nil {
		return []envelope.Slot{held.slot(stmt.Path)}
	}
	return []envelope.Slot{{Code: 204, Headers: map[string]string{"Path": stmt.Path}}}
}

// pipeQuiet is how long a pipe's stream must stand still before a wait on a
// resident process calls the command done.
//
// SHORTER THAN ptyQuiet ON PURPOSE, because the two streams are not the same
// thing. A pty interposes a line discipline and, on the shells that reach a
// caller here, a prompt that repaints itself in several chunks over a second —
// ptyQuiet is sized for those gaps, and a pty channel learns its own from there
// (pty_quiet.go). A pipe is a byte stream from a child this server started: a
// command's output lands as it is written, with no repaint and no echo of the
// typed line to survive, so the gap it must outlast is one write and not five.
//
// IT IS A CALIBRATION, NOT A LAW. Raise it if a command's output ever arrives
// split across two replies; `read` returns the rest either way, and that is what
// makes a 100ms guess affordable where 500ms would be a tax on every call.
const pipeQuiet = 100 * time.Millisecond

// parseSince reads the --since cursor.
func parseSince(raw string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("--since takes a frame number (the number a previous reply reported as Latest), got %q", raw)
	}
	return n, nil
}

// fileGroupForOp maps a sub-action to the action group that dispatches it.
//
// The SFTP surface has two levels — an action that names a group (perm, link, fs)
// and an op inside it — because the handlers are grouped by what they touch. A verb
// should not expose that: `--op chmod` says everything, and which group carries it
// is an implementation detail. This is the one place that detail lives.
// opOwnerVerb names the verb that owns a file --op word this one does not, so a
// refusal for `write --op link` says `create` and not "unknown word". Empty when
// no verb owns it.
func opOwnerVerb(op string) (owner, how string) {
	switch op {
	case "link", "symlink", "mkdir":
		return "create", "`create <session> file <path> --op link --target <path-it-points-at>` makes a hard " +
			"link, `create <session> file <path> --target <path>` a symlink, and `create <session> file <path>` a " +
			"directory."
	case "rename", "delete":
		return "rm", "`create --op " + op + "` does not exist: `write` changes a file's bytes, and `rm <session> " +
			"file <path>` removes one. (There is no rename directive; read and write the bytes, or run `mv` in " +
			"a session.)"
	}
	return "", ""
}

func fileGroupForOp(op string) (string, bool) {
	switch op {
	case "stat", "getwd", "urls":
		// Their own actions, not members of a group. `urls` belongs here: it hands back
		// the download/upload addresses for a path, which is the only way to deliver a
		// file to something outside termcp, and leaving it out of the table made
		// `get <session> file <path> --op urls` answer "does not know".
		return op, true
	case "chmod", "chown", "chtimes":
		return "perm", true
	case "readlink":
		// ONLY readlink. `symlink` and `link` used to be listed here, which meant
		// `get --op symlink` (a read verb, pretending) and `write --op symlink` (refused
		// for want of --target, a flag write does not have). Both are CREATE operations
		// and both live on `create … file`, where the node's key is the link and --target
		// is what it points at.
		return "link", true
	case "truncate", "realpath", "statvfs", "sha256":
		// sha256 is a READ of the bytes, grouped with the other byte-level facts about a
		// path rather than with `read`, which returns content (#357 §1.4).
		return "fs", true
	}
	return "", false
}

// peerCallWindow chooses the deadline for a peer call.
//
// Defaults to 15s: short enough that a 30s host watchdog never kills the call
// from outside, long enough for any ordinary peer operation (a CDP evaluate, an
// MCP tool list).
//
// IT HAS TO ASK WHETHER THE CALLER SPOKE, not what the value came out as. `timeout` has a
// default of its own (2s, the read window), so `win.TimeoutSeconds` is never zero and the
// 15s branch below was unreachable from the term door: every peer call was bounded by 2
// seconds, which a cold tunnel through the internal SSH server can exceed — CI caught it
// as a 504 on an ordinary LSP frame. An explicit `timeout` still wins, including one
// shorter than the default; an explicit 0 means "do not wait", which is not a deadline a
// request/response call can use, so it falls back to the peer default.
const defaultPeerWindow = 15 * time.Second

// wordForm is one word an address answers, and what a refusal has to say about it: the
// spelling, what its bare form gives back, and what naming one gives back.
//
// ONE TABLE FOR BOTH DOORS. The peer refusal and the stdio-channel refusal name the same
// two words, and describing `tools` as "the list" on one address and "list the tools" on
// the other is how a caller concludes it is reading two grammars. The words themselves
// come from whoever enforces them (peerSubcommands, stdioMCPWords); this only says what
// each one does.
var mcpWordForms = map[string][2]string{
	"tools":   {"list the tools", "one tool's input schema"},
	"prompts": {"list the prompts", "one prompt's messages"},
}

// wordForms fills in the description of each word, in the order given.
//
// A WORD WITH NO ENTRY IS STILL LISTED, with the generic pair: a word that exists must
// appear in a refusal that exists to name the words that exist, and inventing a specific
// description for one nobody has described yet would be worse than saying less.
func wordForms(words []string) []wordForm {
	forms := make([]wordForm, 0, len(words))
	for _, w := range words {
		d, ok := mcpWordForms[w]
		if !ok {
			d = [2]string{"the list", "one entry's full detail"}
		}
		forms = append(forms, wordForm{w, d[0], d[1]})
	}
	return forms
}

type wordForm struct{ word, list, one string }

// wordLines renders both forms of every word, aligned against the widest spelling (a word
// plus ` <name>`). Alignment is not decoration: a ragged column is where a caller
// concludes it is reading two different grammars.
func wordLines(addr string, forms []wordForm) string {
	widest := 0
	for _, f := range forms {
		if n := len(f.word) + len(" <name>"); n > widest {
			widest = n
		}
	}
	var b strings.Builder
	for _, f := range forms {
		list := addr + " " + f.word
		b.WriteString("  " + list + strings.Repeat(" ", widest-len(f.word)) + "  " + f.list + "\n")
		b.WriteString("  " + list + " <name>" + strings.Repeat(" ", widest-len(f.word)-len(" <name>")) + "  " + f.one + "\n")
	}
	return b.String()
}

// stdioMCPWords is the grammar of an extension's stdio MCP channel, for the refusal that
// prints it. The switch in directiveGet is what enforces the same two words.
var stdioMCPWords = []string{"tools", "prompts"}

// getFlagOwner says, for each flag of `get` that belongs to one kind of node, which kind
// reads it and the call that spells it out. A flag outside its kind parses and changes
// nothing, which `help ls --all` and `help write --all` both name as the failure this
// refusal exists to prevent (dogfood round 25).
var getFlagOwner = map[string]struct{ kind, where string }{
	"op":     {"file", "`get <session> file <path> --op stat|realpath|readlink|getwd|urls|sha256`"},
	"offset": {"file", "`get <session> file <path> --op sha256 --offset N`"},
	"length": {"file", "`get <session> file <path> --op sha256 --length N`"},
	"limit":  {"cdp", "`get <session> cdp:N@target text|html|links|table --limit N`"},
	"full":   {"cdp", "`get <session> cdp:N@target shot --full`"},
	"format": {"cdp", "`get <session> cdp:N@target shot --format png|jpeg|webp`"},
}
