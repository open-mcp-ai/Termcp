package mcp

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/open-mcp-ai/termcp/pkg/api"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
	"github.com/open-mcp-ai/termcp/term/locator"
)

// directiveLS is the one listing verb, for every collection in the tree.
//
// IT SHEDS THE KIND BEFORE LISTING. `ls host` and `ls ext` name a collection, not a
// node: the parser put the word in Kind because that is where the resource tree says
// it goes, and this translates it into the action the collection's handler expects.
func (s *Server) directiveLS(ctx context.Context, stmt directive.Statement, win termArgs) []envelope.Slot {
	// A FLAG THAT PARSES AND DOES NOTHING IS REFUSED, which is this verb's own rule on its
	// page (`read --all` answers "unknown flag for read"). `--json` and `--tools` belong to
	// the extension listing — they change what the table carries — and every other kind
	// ignored them, so `ls --json` answered prose to a caller waiting for JSON. Naming the
	// verb that takes the flag is the same shape as the `ls host <name>` refusals below.
	if stmt.Kind != "ext" {
		for _, f := range []string{"json", "tools"} {
			if stmt.FlagState(f) != directive.FlagAbsent {
				return []envelope.Slot{badRequest(stmt, "`--"+f+"` is a flag of `ls ext` (`ls ext --"+f+
					"`); the other listings have one shape, so this one would be accepted and ignored.")}
			}
		}
	}
	// `--all` IS READ BY THREE SHAPES AND ONLY THREE (dogfood round 15 M3): bare `ls`,
	// `ls <session>` and `ls ext`. It is declared on the VERB, so `ls host --all`,
	// `ls alias --all` and `ls task --all` parsed and changed nothing — the same
	// failure the two flags above are refused for, one branch away.
	if stmt.Kind != "" && stmt.Kind != "ext" && stmt.FlagState("all") != directive.FlagAbsent {
		return []envelope.Slot{badRequest(stmt, "`--all` is read by `ls`, `ls <session>` and `ls ext`: this "+
			"listing already answers every row it holds, so the flag would be accepted and ignored.")}
	}
	switch stmt.Kind {
	case "task":
		// TASKS ARE NOT A SESSION'S COLLECTION. A transfer belongs to the process, not
		// to a session handle, so `ls task` takes no target — the same shape as
		// `ls host`.
		if stmt.Key != "" {
			return []envelope.Slot{badRequest(stmt, "`ls task` lists every transfer; for one of them use `get task "+
				stmt.Key+"` (pass a `timeout` on the call and it waits).")}
		}
		return []envelope.Slot{s.directiveLsTask(stmt)}
	case "host":
		// A NAME HERE WOULD BE SILENTLY DROPPED: the handler lists every entry, so
		// `ls host prod` answered the whole table and the caller believed it had been
		// filtered. One entry is what `get host` is for.
		if stmt.Key != "" {
			return []envelope.Slot{badRequest(stmt, "`ls` lists every host; for one entry use `get host "+
				stmt.Key+"`.")}
		}
		return []envelope.Slot{s.directiveHost(ctx, withFlags(stmt, map[string]string{"action": "list"}), win)}
	case "ext":
		// A NAME HERE WOULD BE SILENTLY DROPPED, exactly as it was on `ls host` and
		// `ls <session> forward`. `ls ext evrything` answered the whole list, so a
		// caller checking that an extension exists read fourteen rows as confirmation.
		if stmt.Key != "" {
			return []envelope.Slot{badRequest(stmt, "`ls` lists every extension; for one of them use `get ext "+
				stmt.Key+"`.")}
		}
		// `--json` RENDERS WHAT THE HANDLER SENT AND `--tools` MAKES THE HANDLER SEND MORE, so
		// the pair is not a contradiction but it is also not both honoured: the JSON branch
		// returns the handler's body and drops `--tools`' rows, which is a flag accepted and
		// read by nobody (dogfood round 16 M2). Named rather than silently ranked.
		if boolFlag(stmt, "json") && boolFlag(stmt, "tools") {
			return []envelope.Slot{badRequest(stmt, "`--json` and `--tools` answer the same question in two "+
				"bodies: `--json` is the handler's own JSON and carries no tool names, so `--tools` would be "+
				"dropped. Ask for one \u2014 `ls ext --tools` for the tool names, `ls ext --json` for the raw body.")}
		}
		return []envelope.Slot{s.directiveExtension(ctx, withFlags(stmt, map[string]string{"action": "list"}), win)}
	case "alias":
		return []envelope.Slot{s.directiveAlias(ctx, stmt, win)}
	case "forward":
		// A KEY HERE WOULD BE SILENTLY DROPPED. The handler lists every forward on the
		// session, so `ls <session> forward fw-1` would answer a full listing and the
		// caller would believe the key had scoped it. Saying so is cheaper than letting
		// them read a list that looks filtered and is not.
		if stmt.Key != "" {
			return []envelope.Slot{badRequest(stmt, "`ls` lists the whole collection; it does not take a "+
				"forward id. Use `ls "+stmt.Target+" forward` for all of them.")}
		}
		return []envelope.Slot{s.directiveForward(ctx, withFlags(stmt, map[string]string{"action": "list"}), win)}
	case "file":
		// THERE IS NO DIRECTORY LISTING, and this says so instead of guessing.
		//
		// `file --action find` was added and then reverted; the word `ls <session>
		// file <path>` survived in the usage line and here, wrapped around the fs group,
		// whose only members are truncate/realpath/statvfs. A caller asking to list a
		// directory got "file --action fs needs the sub-action", which names a layer
		// they never mentioned and says nothing about the capability being absent.
		//
		// The kind stays DECLARED so it can be refused by name: dropping it would make
		// `file` a stray positional argument and the command would silently list the
		// session instead — the same fall-through that closed a session from `close`.
		return []envelope.Slot{badRequest(stmt, "there is no directory listing here. `ls` enumerates "+
			"nodes termcp knows (sessions, channels, forwards, hosts, extensions), not files: a directory "+
			"is the target's own business, so ask the shell — `run "+stmt.Target+":1 $1` with args [\"ls -la "+
			stmt.Key+"\"]. For one path's metadata use `get "+stmt.Target+" file "+stmt.Key+"`.")}
	}
	if stmt.Target == "" {
		// Bare `ls`: every live link and every channel on it.
		return []envelope.Slot{s.directivePS(ctx, withFlags(stmt, map[string]string{"shells": "true"}), win)}
	}
	// `ls <peer>` ASKS THE PEER what hangs off it. For a browser those are tabs; the
	// question is the same one `ls <session>` asks about channels, so it is the same
	// verb — and it is answered by the peer rather than by the SSH side, which knows
	// nothing about tabs.
	if isPeerKind(stmt.Kind) {
		// `ls <session> cdp` NAMES THE CONNECTIONS; `ls <session> cdp:1` names the tabs
		// inside one. That is the tree rule — a listing shows a node's children — and it
		// is also the only way to discover that a second browser exists.
		if stmt.Key == "" {
			return []envelope.Slot{s.listPeers(ctx, stmt)}
		}
		h, _, bad := s.peerOf(ctx, stmt)
		if bad != nil {
			return []envelope.Slot{*bad}
		}
		return []envelope.Slot{s.cdpList(ctx, stmt, h)}
	}
	// `ls <session>`: that link's channels. directivePS lists everything, so the
	// statement is narrowed by pointing the handler at one session through --all and
	// filtering in psOne; see directivePS for the filter.
	//
	// A CHANNEL ADDRESS IS NOT A COLLECTION, AND IT USED TO BE ANSWERED AS ONE
	// (issue #148). The parser folds `ls s1 5` into the address `s1:5`, so the index
	// arrives on the target rather than in Key. Dropped here, `ls s1 5` answered the
	// whole listing — or, on a session with no live channels, the global "(nothing is
	// running)", which is a sentence about a different collection. A caller using a
	// stale index to ask "is my channel up" read that as "the session is dead".
	if idx := locator.SplitHandle(stmt.Target).Index; idx > 0 {
		sid := locator.SplitHandle(stmt.Target).SessionID
		return []envelope.Slot{badRequest(stmt, "`ls "+sid+"` lists every channel; for one of them "+
			"use `get "+sid+":"+strconv.Itoa(idx)+"`.")}
	}
	// A TARGET NAMES A COLLECTION, SO A TARGET THAT NAMES NOTHING MUST SAY SO.
	//
	// `ls nosuchthing` (and `ls <a session that was rm'd>`) fell through to the same
	// filtered listing a real session gets, the filter matched nothing, and the reply was
	// the GLOBAL sentence "(nothing is running)" plus the hint about `ls host`. That
	// sentence is about a different collection and answers a different question: a caller
	// asking "what is on this link" was told the machine has no sessions at all. Same
	// shape as #148 one branch up — a stale or mistyped target read as a fact about the
	// world (found by dogfooding).
	//
	// THE PREDICATE IS THE LISTING'S OWN. `ls <target>` narrows to a session by id OR by
	// profile name — `ls internal` is how a caller lists the session on the internal
	// profile — so a check that only knew about ids refused a spelling that had been
	// working, and the browser test caught it. A target that names neither is the one
	// case where the empty listing is a lie about the collection.
	// ONE TARGET, ONE LINK, THE SAME RULE EVERY OTHER VERB USES: a word that selects
	// several sessions is refused with the ids (dogfood round 27). `ls internal`
	// answered 200 with channels from dozens of sessions while `ls internal cdp` and
	// `get internal mcp:1 tools` refused the same word with the four sessions named
	// "internal" — so the refusal and the listing named different sets. Now an id, a
	// --name and a prefix resolve exactly as `read`/`get` resolve them, and only a word
	// none of them claimed falls back to the profile.
	matches, why := s.lsTargetSessions(stmt.Target)
	if why != "" {
		return []envelope.Slot{badRequest(stmt, why)}
	}
	switch len(matches) {
	case 0:
		msg := fmt.Sprintf("no session %q, so there is nothing to list for it. `ls` lists every live "+
			"link, `ls --all` includes the ones that have exited.", stmt.Target)
		// A POOL CONTAINER IS NOT ONE OF THE SESSIONS OPENED ON A PROFILE (dogfood
		// round 13): `ls internal` used to 400 naming the pool's own containers, while
		// the page said the pool's session is not one of them. Now the word names no
		// session of the caller's — so say where the pool's own record IS addressable.
		if host, ok := s.parseUseHost(stmt.Target); ok && host == stmt.Target {
			if recs := s.useHostRecords(host); len(recs) > 0 {
				msg += fmt.Sprintf(" The pool's own container is a session of its own: `ls use:%s`.", host)
			}
		}
		return []envelope.Slot{s.slotFromFailure(ctx, stmt, &toolFailure{
			code: CodeSessionNotFound,
			msg:  msg,
		})}
	case 1:
		return []envelope.Slot{s.directivePS(ctx, withFlags(stmt, map[string]string{
			"shells": "true", "only-session": matches[0].ID, "all": "true",
		}), win)}
	}
	ids := make([]string, 0, len(matches))
	for _, m := range matches {
		ids = append(ids, m.ID)
	}
	return []envelope.Slot{badRequest(stmt, fmt.Sprintf(
		"%d sessions were opened on the %q profile, so the name does not say which one: %s. "+
			"Address one by id (`ls %s`).",
		len(matches), stmt.Target, strings.Join(ids, ", "), ids[0]))}
}

// lsTargetSessions names every session a target selects: by the resolution every
// other verb uses (exact id, --name, unique prefix — with the ambiguity refusal they
// give), and failing that by the profile it was opened on (`ls internal`).
//
// Several is the case the caller cannot decide, so directiveLS refuses it.
func (s *Server) lsTargetSessions(target string) ([]api.Session, string) {
	// `use:<host>` IS A SESSION'S ADDRESS, NOT A DISPLAY NAME (dogfood round 28).
	//
	// Every other verb resolves the locator that way (`read use:internal file /x`), and
	// the peer 404's own Hint sends a caller here to read one — but this asked for a
	// session NAMED `use:internal`, and the pool gives every host's session exactly that
	// name: 24 of them, so the hint's `ls use:internal` answered 400 with 24 ids. The
	// locator now goes to the pool the same way `run` does, and the pool session is what
	// gets listed. A locator with no live pool session is no session at all, which is the
	// 404 below; the bare host name still means the profile's sessions.
	if host, ok := s.parseUseHost(target); ok && host != target {
		// THE LOCATOR REACHES THE POOL'S RECORD, NOT ONLY ITS LIVE CONTAINER (dogfood
		// round 13): a closed container keeps its record, and the page promised this is
		// the spelling that always reaches the pool. Several retained records is the
		// ambiguity 400 that names their ids, the same rule every other name gets.
		matches := s.useHostRecords(host)
		switch len(matches) {
		case 0:
			return nil, ""
		case 1:
			return []api.Session{matches[0].Info()}, ""
		default:
			return nil, useHostAmbiguity(host, matches)
		}
	}
	if sess, err := s.resolveSessionRef(target); err != nil {
		return nil, err.Error()
	} else if sess != nil {
		return []api.Session{sess.Info()}, ""
	}
	var out []api.Session
	for _, sess := range s.sessMgr.ListAll() {
		// A POOL CONTAINER IS NOT A SESSION OPENED ON THAT PROFILE (dogfood round
		// 13). `ls internal` listed the pool's `use:internal` container as if the
		// caller had opened a session on internal — and when two closed containers
		// were on record, the word went ambiguous and the 400 named them as the
		// caller's sessions. The pool is addressed by `use:<host>` only.
		if sess.SSHConfig == target && !sess.UseHost {
			out = append(out, sess)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, ""
}

// wantPTY decides whether a new channel gets a terminal.
//
// THE RULE IS SSH'S OWN, which is why it needs no explaining: `ssh host` gives you a
// terminal, `ssh host cmd` runs cmd with plain pipes, and `ssh -t host cmd` forces a
// terminal back on. So an --argv means pipe unless --pty asks otherwise, and no
// --argv means pty unless --pipe asks otherwise.
//
// It matters beyond bookkeeping. A pty has no "the command finished" signal, so an
// exit code is unreadable on one; a caller that asked for a single command and got a
// terminal would read an empty reply as "no output" instead of "it is still running".
func wantPTY(stmt directive.Statement) bool {
	if boolFlag(stmt, "pipe") {
		return false
	}
	if boolFlag(stmt, "pty") {
		return true
	}
	argv, _ := stmt.Flag("argv")
	return argv == ""
}

// aliasStatement rebuilds the payload the alias handler reads.
//
// The handler takes "<name> <expansion>" verbatim, so the expansion is never
// re-quoted: what the caller wrote is what the alias runs. The parser splits that
// into a key and positional words — `create alias ll ls a1f3` — and this puts them
// back together, with --off for a removal, so the handler keeps its one contract.
func aliasStatement(stmt directive.Statement, off bool) directive.Statement {
	out := stmt
	parts := append([]string{stmt.Key}, stmt.Args...)
	body := strings.Join(parts, " ")
	if off {
		body = stmt.Key + " --off"
	}
	out.Payload = body
	return out
}

// listPeers renders every connection of one kind under a session.
//
// IT IS A LISTING, NOT A RESOLUTION: with two browsers open, `ls internal cdp` must
// still answer — that is exactly the moment a caller needs the addresses. The verbs
// that act on one peer refuse an unqualified address in that case; this one hands
// them the names to qualify with.
func (s *Server) listPeers(ctx context.Context, stmt directive.Statement) envelope.Slot {
	sess, bad := s.resolveTunnelSession(ctx, stmt.Target)
	if bad != nil {
		// The resolver's own refusal, not a sentence that overwrites it: an ambiguous
		// name gets the list of ids, and a host with no live link gets `connect <host>`.
		return s.slotFromFailure(ctx, stmt, failureFromResult(bad))
	}
	addrs := liveAddrs(sess.ID, stmt.Kind)
	handles := make([]*jrpcHandle, 0, len(addrs))
	for _, addr := range addrs {
		if v, ok := jrpcChannels.Load(addr); ok {
			if h, _ := v.(*jrpcHandle); h != nil {
				handles = append(handles, h)
			}
		}
	}

	var b strings.Builder
	if len(handles) == 0 {
		hint := map[string]string{
			"cdp":  "a browser's devtools endpoint, http://host:port.",
			"mcp":  "an MCP endpoint, http(s):// or ws(s)://.",
			"jrpc": "any JSON-RPC endpoint over http(s):// or ws(s)://.",
		}[stmt.Kind]
		b.WriteString("no " + stmt.Kind + " connections on this session.\n\n")
		b.WriteString("Next: `open " + stmt.Target + " " + stmt.Kind + " <url>` — " + hint + "\n")
		return envelope.Slot{Code: 200, Headers: map[string]string{"Path": stmt.Path}, Body: b.String()}
	}
	b.WriteString(fmt.Sprint(len(handles)) + " " + stmt.Kind + " connection(s):\n")
	for _, h := range handles {
		b.WriteString("  " + peerAddress(h.sessionID, h.kind, h.index) + "\t" +
			h.ch.Transport().String() + "\t" + h.ch.URL())
		if h.cdp != nil {
			b.WriteString(fmt.Sprintf("\t%d target(s) attached", len(h.cdp.snapshot())))
		}
		b.WriteString("\n")
	}
	return envelope.Slot{Code: 200, Headers: map[string]string{"Path": stmt.Path}, Body: b.String()}
}

// --- task: the receipt side of an asynchronous transfer (#158) ---
