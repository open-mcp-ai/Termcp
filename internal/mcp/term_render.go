package mcp

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/open-mcp-ai/termcp/internal/clock"
	"github.com/open-mcp-ai/termcp/internal/extensions"
	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/mcp"
	"github.com/open-mcp-ai/termcp/pkg/api"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// Generated replies.
//
// `ps`, `info`, `help` and the extension/profile listings are NOT byte streams:
// there is nothing to continue reading, so they carry no Content-Range and their
// body is terminal text — one line per object, columns, `key: value`. That is not
// cosmetic. A model reads `a1f3 running pipe go-build 12s` faster than the same
// facts nested in JSON, `grep`/`cut` work on it, and the handle in the first column
// can be copied straight into the next command. The format requirement that
// matters is that last one: every handle in `ps` must be usable verbatim as the
// target of another directive.

// directivePS lists what is running, one line per channel.

// Everything here renders. Nothing here talks to a session beyond reading a
// field off one, and nothing here needs a Server.

func usageLinesNaming(word string) string {
	word = strings.TrimSpace(word)
	if word == "" {
		return ""
	}
	var b strings.Builder
	seen := map[string]bool{}
	for _, op := range directive.Ops() {
		if seen[op.Usage] {
			continue
		}
		for _, field := range strings.FieldsFunc(op.Usage, func(r rune) bool {
			return !(r == '_' || r == '-' || r == ':' || unicode.IsLetter(r) || unicode.IsDigit(r))
		}) {
			if field == word {
				seen[op.Usage] = true
				b.WriteString(op.Usage + "\n")
				break
			}
		}
	}
	return b.String()
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// quoteOrDash renders a flag value for an error message.

func quoteOrDash(s string) string {
	if s == "" {
		return "(missing)"
	}
	return fmt.Sprintf("%q", s)
}

// handleOf renders a channel's short handle: <session>:<index>.
//
// IT ALWAYS INCLUDES THE INDEX, even for the primary channel (index 1). The old
// version returned bare sessionID for index <= 1, which made the primary channel's
// handle look identical to the session itself. That was the root cause of every
// ambiguity between "the container" and "its first channel":
//
//	close <session> --force   fell back to primary channel and became a no-op (#132)
//	run <session>             fell back to primary channel, silently guessing which
//	                          channel to use on a multi-channel session
//
// With `:1` always present, a channel handle and a session id have DIFFERENT
// shapes: `sid:1` is a channel, `sid` is the container. A directive that operates
// on a channel (run, read, type, key, resize) requires a channel shape, and a bare
// session id is refused at parse time.

func handleOf(sessionID string, index int) string {
	if index < 1 {
		index = 1
	}
	return fmt.Sprintf("%s:%d", sessionID, index)
}

// ageOf renders how long ago a timestamp was, in terminal units.

func ageOf(unixMilli int64) string {
	if unixMilli == 0 {
		return "-"
	}
	secs := (clock.Now() - unixMilli) / 1000
	if secs < 0 {
		secs = 0
	}
	switch {
	case secs < 60:
		return fmt.Sprintf("%ds", secs)
	case secs < 3600:
		return fmt.Sprintf("%dm", secs/60)
	default:
		return fmt.Sprintf("%dh", secs/3600)
	}
}

// writeKV writes one `key: value` line.

func writeKV(b *strings.Builder, key, value string) {
	b.WriteString(key)
	b.WriteString(": ")
	b.WriteString(value)
	b.WriteByte('\n')
}

// approvalSummaryText renders a session's review state in one field.

func approvalSummaryText(info api.Session) string {
	if !info.ApprovalMode {
		return "off"
	}
	scopes := info.ApprovalScopes
	if len(scopes) == 0 {
		return fmt.Sprintf("on (%d approver, all operations)", info.ApprovalNeed)
	}
	return fmt.Sprintf("on (%d approver, %s)", info.ApprovalNeed, strings.Join(scopes, ","))
}

// compactDocument renders a handler's JSON reply as `key: value` lines, one level
// deep. Nested structures are rendered as their JSON text, which keeps a generated
// reply readable without inventing a second rendering per document.

func compactDocument(doc map[string]any) string {
	if len(doc) == 0 {
		return ""
	}
	keys := make([]string, 0, len(doc))
	for k := range doc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString(": ")
		switch v := doc[k].(type) {
		case string:
			b.WriteString(v)
		case nil:
			b.WriteString("-")
		case bool:
			b.WriteString(fmt.Sprint(v))
		case float64:
			if v == float64(int64(v)) {
				b.WriteString(fmt.Sprintf("%d", int64(v)))
			} else {
				b.WriteString(fmt.Sprint(v))
			}
		default:
			raw, _ := jsonMarshalIndent(map[string]any{"v": v})
			b.WriteString(strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, "{\n  \"v\": "), "\n}")))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// listFromDoc renders a named list inside a handler's JSON reply as one entry per
// line: the shape a caller copies into the next command.

func listFromDoc(res *mcp.CallToolResult, listKey, field string) string {
	doc, ok := toolResultMap(res)
	if !ok {
		return toolResultText(res)
	}
	items, _ := doc[listKey].([]any)
	var b strings.Builder
	for _, raw := range items {
		// Some lists are plain names (ssh_configs), others are objects with a
		// description beside the name. Both shapes reach here, and a listing that
		// silently drops one of them reads as "there is nothing there".
		if name, ok := raw.(string); ok {
			b.WriteString(name)
			b.WriteByte('\n')
			continue
		}
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		b.WriteString(getString(item, field, ""))
		// WHERE IT IS, on the same line as the name. The kind column is the one that
		// separates "the machine I am on" from "a machine I reach over ssh" — the
		// first thing a reader of `ls host` is deciding — and `where` answers it
		// (a local OS, or the user@host:port a remote entry dials).
		if kind := getString(item, "kind", ""); kind != "" {
			b.WriteString("\t" + kind)
			b.WriteString("\t" + dash(getString(item, "where", "")))
		}
		if desc := getString(item, "description", ""); desc != "" {
			b.WriteString("\t" + desc)
		}
		// A BROKEN ENTRY SAYS WHY, on the same line as its name. The column exists
		// because a name alone cannot answer "can I connect to this?" — the reader of
		// a listing is deciding what to use, and the reason is the part that decides.
		if why := getString(item, "broken", ""); why != "" {
			b.WriteString("\tbroken: " + why)
		}
		b.WriteByte('\n')
	}
	if b.Len() == 0 {
		return "(none)\n"
	}
	return b.String()
}

// extensionListing renders `ext list` as the boot manifest: name, state, handle,
// and a one-line note. This is the call that gives a caller its toolset back after
// its context was cleared, so it must be one call and must be scannable.
//
// THE HANDLE IS THE ADDRESS, NOT THE RAW CHANNEL ID (#159 D2). The reconciler
// reports a shell id (`9ff338e1-68b`), which is a UUID fragment: it identifies the
// channel but is not what the rest of the surface takes. An address is
// `<session>:<index>` — the same spelling `ps` prints and every later command
// pastes — so a caller that copies this row can act on it directly instead of
// calling `get ext` to translate.

func (s *Server) extensionListing(ctx context.Context, stmt directive.Statement, win termArgs, res *mcp.CallToolResult, all, withTools bool) string {
	doc, ok := toolResultMap(res)
	if !ok {
		return toolResultText(res)
	}
	items, _ := doc["extensions"].([]any)
	// THE LIST CAPS ITSELF, AND NAMES WHAT IT WITHHELD (issue #185).
	//
	// The byte window would cut forty rows mid-line and report it in a header about
	// bytes: "Truncated: 900 bytes withheld" does not tell a caller whether it is
	// missing one extension or thirty, and the one it needs may be in the part it did
	// not see. A count plus a command is something it can act on; "and more" is a wall.
	//
	// This is a VIEW, not a limit on what can be reached: `ls ext --all` lists every
	// one, and an extension that is not shown is still addressable by name.
	const listed = 10
	hidden := 0
	if !all && len(items) > listed {
		hidden = len(items) - listed
		items = items[:listed]
	}
	var b strings.Builder
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name := getString(item, "name", "")
		state := getString(item, "status", "")
		handle := getString(item, "session_id", "")
		// A SHAPE WITHOUT A TOOL SURFACE HAS NO LIVE HANDLE TO OFFER, and it is the shape most
		// likely to be read from this list alone: a file window or a tunnel used to end its
		// row with a dash and no line, so the reader had to guess whether it was broken,
		// disabled, or simply not a tool server. The next call is the one that shape has.
		//
		// THE HINT COMES FROM THE DOCUMENT, so a row this instance cannot read gets none: a
		// promise made about an extension that is not there would be a guess. A tool server
		// that has not started yet is the common case on a fresh instance, and its call works
		// anyway — the name starts what it needs.
		shapeLine := ""
		if name != "" && s.extensions != nil {
			if ext, err := s.extensions.Store().Load(name); err == nil {
				if ch, ok := ext.ChannelNamed(""); !ok || !channelSpeaksTools(ch) {
					shapeLine = extShapeNextCall(name, ext, ch)
				} else if withTools {
					// THE CALLER ASKED FOR THE MAP, so the names replace the placeholder — whether
					// or not the extension was already running. Checking this only on the
					// not-running branch is how the flag first shipped doing nothing at all: a row
					// with a live handle took the branch below and printed the generic hint, so the
					// one call that was supposed to answer the question answered it only for
					// extensions nobody had used yet.
					names, why := s.extToolNames(ctx, stmt, name, win)
					shapeLine = extToolHintNames(name, names, why)
				} else {
					shapeLine = extToolHint(name, "")
				}
			}
		}
		// THE PEER ADDRESS WINS OVER THE SHELL'S, and the order is the fix: a
		// [[channel]] kind = "http" extension HAS a shell — termcp's own relay runs on
		// it — so taking the shell address first printed `session:1` and, one line
		// below, the raw-frame hint "a pipe: handshake first". `call <that> ping`
		// answers "the frame is not JSON": the row was pointing at the relay's pipe
		// instead of the MCP peer mounted the moment the channel came up.
		if peer := s.extPeerHandleOf(getString(item, "session_id", ""), name); peer != "" {
			// AN ENDPOINT EXTENSION HAS A PEER ADDRESS (issue #271).
			//
			// It is mounted as a real MCP peer, so the thing a caller types next is
			// `call <session> mcp:1 <tool> {…}` — and this column is the one place a
			// caller that lost its context can recover that address. Falling back to the
			// bare session id left the column claiming a handle that no `call` accepts,
			// so the only way back was to run `open ext` again.
			handle = peer
		} else if shell := getString(item, "shell_id", ""); shell != "" {
			// The address when it can be derived, the id otherwise: a shell-less
			// extension (an SFTP-only window) has no channel and reports its
			// session, which is exactly the address a file read takes.
			handle = s.addressOf(getString(item, "session_id", ""), shell)
		}
		notes := strings.ReplaceAll(getString(item, "notes", ""), "\n", " ")
		if len(notes) > 60 {
			notes = notes[:60] + "…"
		}
		b.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\n", name, dash(state), dash(handle), notes))
		// THE LIST ANSWERS "HOW DO I USE IT", not only "what is installed". A handle
		// has three shapes and they are not interchangeable — `mcp:1` takes `get … tools`
		// and `call … <tool>`, a bare `:1` takes a raw frame, a session takes a channel
		// index — so a column that prints the address and stops leaves the caller to
		// guess which of the three it is holding. That guess is where 14 of 17 address
		// mistakes in #356 happened, and every one of them was an address COPIED FROM AN
		// EARLIER `ls ext` and no longer valid.
		//
		// ONLY A ROW WITH A LIVE ADDRESS GETS THE LINE. An unmounted extension's next
		// call is `open ext <name>`, which is the name already in the row: printing it
		// again on forty rows would bury the rows that do carry something to copy. The
		// rule the line exists for is "this address is live, take it from here", and a
		// dash is not an address.
		if withTools && shapeLine != "" {
			// --tools ANSWERS THE QUESTION IT WAS ASKED even when the handle is live: the caller
			// wanted the names, and `call ext:<name> <tool>` is the one thing it already knew.
			b.WriteString("    → " + shapeLine + "\n")
		} else if isLiveHandle(handle) {
			if next := s.extNextCall(name, handle); next != "" {
				b.WriteString("    → " + next + "\n")
			}
		} else if shapeLine != "" {
			b.WriteString("    → " + shapeLine + "\n")
		}
	}
	if b.Len() == 0 {
		return "(no extensions installed)\n"
	}
	if hidden > 0 {
		b.WriteString(fmt.Sprintf("(%d more not shown; `ls ext --all` lists every extension)\n", hidden))
	}
	return b.String()
}

// addressOf turns a session id and a channel id into the address the rest of the
// surface speaks: `<session>:<index>`.
//
// It falls back to the channel id when the session is gone or the index is unknown
// — a restored manifest can predate the index — because a handle that is merely
// less convenient still lets the caller look the channel up, while an empty column
// says nothing at all.

func (s *Server) addressOf(sessionID, shellID string) string {
	if sessionID == "" || shellID == "" {
		return dash(shellID)
	}
	sess := s.sessMgr.Get(sessionID)
	if sess == nil {
		return shellID
	}
	for _, sh := range sess.ListChildShells() {
		if sh.ID == shellID && sh.Index > 0 {
			return handleOf(sessionID, sh.Index)
		}
	}
	return shellID
}

// capGenerated applies the byte and line windows to a generated reply, in that
// order, and reports whether it had to cut.
// generatedSlot renders a generated body through the caller's window: the same
// three axes that bound a stream bound a listing or a document.

func generatedSlot(stmt directive.Statement, win termArgs, body string) envelope.Slot {
	capped, code, cut, total, totalLines := capGeneratedCounted(body, win)
	headers := map[string]string{"Path": stmt.Path}
	noteTruncated(headers, code, cut, total, totalLines, win)
	return envelope.Slot{Code: code, Headers: headers, Body: capped}
}

func noteTruncated(headers map[string]string, code, cut, total, totalLines int, win termArgs) {
	if code != 200 && total > 0 {
		// The same Content-Range a streamed read uses, saying only how long the reply
		// would have been. A generated reply has no cursor, so `bytes */N` is the whole
		// of what it can say — but that N is what lets a caller price the page instead
		// of discovering the size by paying it. The documented cheap form
		// (`bytes_limit: 0`) used to answer with an empty 204 carrying no size at all,
		// while the same call on a channel answered `bytes */2593`.
		headers["Content-Range"] = envelope.UnsatisfiedRange(int64(total))
	}
	if cut <= 0 {
		return
	}
	// "RAISE THE WINDOW" SAYS WHY AND NOT HOW, and a caller that has just been told the
	// answer is incomplete is holding one turn to find out *what to type*. Both numbers
	// needed are already here: the whole reply's size (`total`) and the caller's own
	// `total_bytes_limit`, so the next call can be spelled out instead of described.
	// A generated reply has no cursor, so re-issuing is the only move — say it.
	//
	// BOTH WINDOWS HAVE TO BE NAMED, because either one can be the binding one and the
	// caller cannot tell which from the reply. Measured: `help ext --all` is 264 lines /
	// 18 KB, and a call that raised bytes_limit to 20000 still came back cut, because
	// lines_limit was 200 — the advice named only the byte window and re-issuing with it
	// changed nothing. So each axis is raised only if it is the one that cut, and the
	// arithmetic is done here rather than left to the caller.
	next := ""
	raiseBytes, raiseLines := 0, 0
	if win.BytesLimit > 0 && total > win.BytesLimit {
		raiseBytes = total
	}
	if win.LinesLimit > 0 && totalLines > win.LinesLimit {
		raiseLines = totalLines
	}
	if raiseBytes > 0 || raiseLines > 0 {
		parts := make([]string, 0, 2)
		if raiseBytes > 0 {
			parts = append(parts, fmt.Sprintf("bytes_limit=%d", raiseBytes))
		}
		if raiseLines > 0 {
			parts = append(parts, fmt.Sprintf("lines_limit=%d", raiseLines))
		}
		next = "re-issue with " + strings.Join(parts, " and ")
		if limit := win.TotalBytesLimit; limit > 0 && raiseBytes > 0 && raiseBytes > limit {
			next += fmt.Sprintf(" and total_bytes_limit=%d", raiseBytes)
		}
	} else {
		next = "re-issue with a larger window"
	}
	headers["Truncated"] = fmt.Sprintf("%d bytes withheld by this call's window (bytes_limit %d, lines_limit %d); next: %s — a generated reply has no cursor to continue from",
		cut, win.BytesLimit, win.LinesLimit, next)
}

func capGenerated(body string, win termArgs) (string, int) {
	capped, code, _, _, _ := capGeneratedCounted(body, win)
	return capped, code
}

// capGeneratedCounted is capGenerated plus HOW MUCH IT TOOK, because a listing cut by
// the caller's own byte window used to be indistinguishable from a complete one.
//
// A generated reply has no stream, so there is no cursor to page it with and no
// Content-Range to say where it stopped: `ls host` under `bytes_limit: 60` answered 200
// with three of six entries, and the only hint was that the reply was shorter than the
// limit — which a caller reading a table it has never seen cannot notice. The count is
// what a header can be built from.
//
// The unit is bytes, not entries: a fold ("too big, ask for less") withholds the whole
// body, and reporting a count there would suggest a partial answer that does not exist.
// foldOrTruncate already appends its own notice to a truncated body; this number is for
// the reply's headers, which is where a caller looks before reading the body at all.

func capGeneratedCounted(body string, win termArgs) (capped string, code, cut, total, totalLines int) {
	total = len(body)
	totalLines = strings.Count(body, "\n")
	if win.BytesLimit == 0 {
		// The schema's zero-byte window: streamed replies hand back a handle and
		// consume nothing; a generated reply has no stream, so it is simply empty.
		// The total still travels, because "how big is this page" is the one fact a
		// caller needs before deciding to spend a window on it.
		return "", 204, 0, total, totalLines
	}
	code = 200
	cut = 0
	if win.BytesLimit > 0 && len(body) > win.BytesLimit {
		before := len(body)
		body = foldOrTruncate(body, win.BytesLimit, win.OnBytesOverflow)
		code = 206
		if len(body) < before {
			cut = before - len(body)
		}
	}
	if win.LinesLimit > 0 {
		if lines := strings.Count(body, "\n"); lines > win.LinesLimit {
			before := len(body)
			body = foldOrTruncateLines(body, win.LinesLimit, win.OnLinesOverflow)
			code = 206
			if len(body) < before {
				cut += before - len(body)
			}
		}
	}
	return body, code, cut, total, totalLines
}

// setFlagString copies a string flag into a handler argument.
//
// It copies EVERY explicit value, including an empty one, and reports a flag written
// without a value instead of dropping it.
//
// The old `ok && v != ""` test is why an explicitly empty `--data` could not write
// an empty file: the caller's explicit empty value was discarded here, the handler
// saw no `data` key at all, and answered that no data had been given — for a flag
// that had been given. The other half of the same test was worse: `--remote-path`
// with no value was also discarded, so a fumbled flag looked identical to a
// forgotten one.

// hasOpFlag reports whether the verb itself declares the named flag. `ls --all` and
// `help ls --all` spell the same word, differently.
func hasOpFlag(op directive.Op, name string) bool {
	for _, f := range op.FlagNames() {
		if f == name {
			return true
		}
	}
	return false
}

func flagList(op directive.Op) string {
	if len(op.Flags) == 0 {
		return ""
	}
	// The names, not the declarations: the domain annotation is how the table records
	// what a flag accepts, and `--cursor:number` is not a flag a caller can pass.
	names := op.FlagNames()
	valueless := make(map[string]bool, len(op.Valueless))
	for _, v := range op.Valueless {
		valueless[v] = true
	}
	w := make([]string, 0, len(names))
	for _, f := range names {
		if valueless[f] {
			w = append(w, "--"+f)
			continue
		}
		w = append(w, "--"+f+" <value>")
	}
	sort.Strings(w)
	return "Flags: " + strings.Join(w, "  ")
}

// flagTable renders one line per declared flag: what it takes, and what happens if
// you get it wrong.
//
// It walks op.Flags rather than the summary map, for the reason flagList is derived
// too: a hand-kept list drifts the moment a flag is added, and the drift is silent —
// the flag simply stops being mentioned. Walking the declaration makes the table
// complete by construction.
//
// A verb with no summaries renders nothing, which is how it keeps its full page: the
// surface migrates one verb at a time, and a verb that has not migrated behaves
// exactly as it did before this existed.

func flagTable(op directive.Op) string {
	if !directive.HasSummaries(op.Name) {
		return ""
	}
	valueless := make(map[string]bool, len(op.Valueless))
	for _, v := range op.Valueless {
		valueless[v] = true
	}
	spellingOf := func(f string) string {
		if valueless[f] {
			return "--" + f
		}
		return "--" + f + " <value>"
	}
	// The names, not the declarations: the summary map is keyed by the name, so the raw
	// entries would render a column of `--cursor:number` with nothing beside it.
	names := op.FlagNames()
	// The column is measured, not guessed: a fixed width misaligns the moment a flag
	// spelling outgrows it, which is how `--from-line <value>` pushed its line out.
	width := 0
	for _, f := range names {
		if n := len(spellingOf(f)); n > width {
			width = n
		}
	}
	w := make([]string, 0, len(names))
	for _, f := range names {
		line, _ := directive.FlagSummary(op.Name, f)
		w = append(w, fmt.Sprintf("  %-*s  %s", width, spellingOf(f), line))
	}
	// A VERB WITH NO FLAGS HAS NO TABLE, and "\n" is not a table. `apply` declares no
	// flags at all, so this returned the bare newline the summary branch treats as
	// content: `help apply` printed the template, the empty "table", the example and a
	// price for a page it never showed — a blank page whose only way out was `--all`.
	// An empty render is no render, which is what puts `apply` back on its own page.
	if len(w) == 0 {
		return ""
	}
	sort.Strings(w)
	return strings.Join(w, "\n") + "\n"
}

// peerLines renders the open peers of the sessions in a listing.
//
// The address is `<session> <kind>` and is printed verbatim: it is what `call`,
// `read`, `get` and `close` accept, so a caller can copy a line out of `ls` into the
// next command without translating anything. The session half is the id in column 1
// of the session's own line, which is why the id is repeated rather than implied.

func peerLines(sessions []api.Session) string {
	if len(sessions) == 0 {
		return ""
	}
	want := make(map[string]bool, len(sessions))
	for _, sess := range sessions {
		want[sess.ID] = true
	}
	var handles []*jrpcHandle
	jrpcChannels.Range(func(_, v any) bool {
		if h := v.(*jrpcHandle); want[h.sessionID] {
			handles = append(handles, h)
		}
		return true
	})
	if len(handles) == 0 {
		return ""
	}
	sort.Slice(handles, func(i, j int) bool {
		if handles[i].sessionID != handles[j].sessionID {
			return handles[i].sessionID < handles[j].sessionID
		}
		return handles[i].kind < handles[j].kind
	})
	var b strings.Builder
	b.WriteString("\npeers (address, transport, endpoint, attached):\n")
	for _, h := range handles {
		b.WriteString("  " + peerAddress(h.sessionID, h.kind, h.index) + "\t" +
			h.ch.Transport().String() + "\t" + h.ch.URL())
		if h.cdp != nil {
			b.WriteString(fmt.Sprintf("\t%d page(s) attached", len(h.cdp.snapshot())))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// streamLen is one channel's stream length, asked of the record rather than of the
// cache in front of it.
//
// It falls back to the buffer when there is no log to ask (a session with persistence
// off), which is the same answer the cache gives and the only one available there.

func (s *Server) streamLen(cs *session.ChildShell) int64 {
	n := cs.BufferLen()
	if s.msgMgr == nil {
		return n
	}
	sessID := cs.ParentSessionID()
	if sessID == "" {
		return n
	}
	if m, err := s.msgMgr.OutputSize(sessID, cs.ID); err == nil && m > n {
		return m
	}
	return n
}

// isLiveHandle reports whether this column holds an address that can be used right now.
func isLiveHandle(handle string) bool {
	return handle != "" && handle != "-" && handle != "…"
}

// extNextCall derives the call a handle invites, from the handle alone.
//
// MECHANICAL, NOT CONFIGURED: every extension already reports what it is — a peer
// address, a channel index, or a session — and the shapes have different next calls.
// Asking each template to describe itself would be a second source of truth for a fact
// the state already holds, and the one template that forgot to answer would be the one
// a caller is stuck on.
//
// A BARE `<session>:<idx>` IS NOT ONE KIND. It is every channel that has no `mcp:`/`jrpc:`/
// `cdp:` suffix, and the two things living there want opposite instructions: an ordinary
// pipe takes a raw frame, while an extension process speaking MCP over a pipe is reached
// with `get … tools` / `call … <tool>`. The first version guessed from the string alone
// and told every bare channel to "handshake first", so a stdio MCP extension's own row
// invited the one call its notes say not to make. The kind is asked of the registry, which
// already answers this question for `call` and `get`.
// extShapeNextCall is the next step for an extension that is not a tool server. One
// sentence per shape, because "no tools" is not a repair on its own.
func extShapeNextCall(name string, ext *extensions.Extension, ch extensions.Channel) string {
	switch {
	case ch.Kind == extensions.ChannelPTY || strings.EqualFold(ch.Mode, "pty"):
		return "open ext " + name + "   (a terminal: then `input <channel> $1` and `read <channel> --tail 20`)"
	case len(ext.Paths) > 0:
		return "read <session> file ext:" + name + "/<path>   (a file window: `ls ext " + name + "` lists what it holds)"
	case len(ext.Exposes) > 0:
		return "get ext " + name + " --all   (publishes an HTTP surface; the target answers it)"
	default:
		return "get ext " + name + " --all   (a forward: `ls <session> forward` shows the live tunnels)"
	}
}

// extToolHint is what a tool-bearing row hands over: the name to keep, and the address
// that works right now, named as such. Both spellings appear because they answer different
// questions — "what do I write down" and "what can I type this second" — and the row that
// printed only the handle is the one a witness run followed into an address that expired
// on the next restart.
// extToolHintNames is extToolHint with the tool names in place of `<tool>`, which is the
// whole of `ls ext --tools`: the row already said where to call, this says what to call.
// extToolHintNames is the row for `ls ext --tools`: the names when the extension answered,
// and the reason when it did not. A reason replaces the whole hint, because a row that says
// "call ext:v1cat answered something that is not a tool table" reads as if the CALL failed —
// nothing was called, the extension was asked what it offers.
func extToolHintNames(name, names, why string) string {
	if strings.TrimSpace(names) == "" {
		if why == "" {
			return extToolHint(name, "")
		}
		return "no tools to list: " + why
	}
	return "call ext:" + name + " " + names + "   (args:[{…}]; `get ext:" + name + " tools` has the schemas)"
}

func extToolHint(name, handle string) string {
	if name == "" {
		return "get " + handle + " tools   ·   call " + handle + " <tool>   (args:[{…}])"
	}
	if handle == "" {
		// Nothing is running, so there is no live address to name — and the call still works,
		// because the name starts what it needs.
		return "get ext:" + name + " tools   ·   call ext:" + name + " <tool>   (args:[{…}]; " +
			"nothing to start by hand)"
	}
	return "get ext:" + name + " tools   ·   call ext:" + name + " <tool>   (args:[{…}]; " +
		"the live address " + handle + " is renumbered when the extension restarts, " +
		"so `ext:" + name + "` is the form to write down)"
}

func (s *Server) extNextCall(name, handle string) string {
	switch {
	case strings.Contains(handle, " mcp:") || strings.Contains(handle, " jrpc:") || strings.Contains(handle, " cdp:"):
		kind := "mcp"
		if i := strings.Index(handle, " jrpc:"); i >= 0 {
			kind = "jrpc"
		} else if i := strings.Index(handle, " cdp:"); i >= 0 {
			kind = "cdp"
		}
		if kind == "mcp" {
			// THE STABLE SPELLING FIRST, THE LIVE ADDRESS SECOND.
			//
			// This line used to hand out only the handle — a session id and a peer number —
			// which is exactly the address `help ext` tells the reader NOT to write down,
			// because a restart renumbers it. A witness run measured the cost: the page the
			// guide calls the capability hub taught the volatile form, the durable one lived
			// on a page the reader had to guess to ask for, and it took two extra turns to
			// find `ext:<name>` while holding a working-but-expiring address.
			//
			// The handle stays, because it works right now and this row is about right now —
			// it is named as the LIVE address rather than as the thing to remember.
			return extToolHint(name, handle)
		}
		if kind == "cdp" {
			return "ls " + handle + "   ·   call " + handle + "   (frame in args)"
		}
		return "call " + handle + " $FRAME   (a pipe: it answers only after the peer handshakes; pass the frame as args)"
	case strings.Contains(handle, ":"):
		if s.stdioMCPChannel(handle) != "" {
			return extToolHint(name, handle)
		}
		// A PTY EXTENSION HAS NO TOOL TABLE, so the name form does not exist for it: what
		// a caller does next is type into a channel, and only the handle says which.
		return "call " + handle + " $FRAME   (a pipe: handshake first; idle closes it and the index can drift; pass the frame as args)"
	default:
		return "run " + handle + " <idx> $1   ·   read " + handle + " <idx> --tail 40"
	}
}
