package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/capability"
	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/pkg/api"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
	"github.com/open-mcp-ai/termcp/term/locator"
)

// The directive handlers: one function per verb, each turning a parsed
// statement into one envelope slot.
//
// This file used to carry three unrelated jobs — the handlers, the rendering
// helpers, and the generated-reply caps — which is why it was 2 300 lines and
// why reading a handler meant scrolling past two screens of formatting code.
// The rendering half is term_render.go now. The handlers that remain are the
// ones that need a Server; what moved is mostly pure formatting, which can be
// read and tested on its own.

func (s *Server) directivePS(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	headers := map[string]string{"Path": stmt.Path}

	sessions := s.sessMgr.ListAll()
	callerNS := callerNamespace(ctx)
	hiddenSessions := 0
	if !boolFlag(stmt, "all") {
		hiddenSessions = countHiddenSessions(sessions, callerNS)
		sessions = listableSessions(sessions, callerNS)
	}
	// `ls <session>` narrows the same listing to one link. Done here rather than in a
	// second function because the columns, the caps and the emptiness message must
	// stay identical: two listings of the same tree that disagree are worse than one
	// that needs a flag.
	if only, ok := stmt.Flag("only-session"); ok && only != "" {
		// THE FILTER ACCEPTS EVERY SPELLING THE CALLER CAN WRITE (issue #320): an id, the
		// profile name, and a session's own --name. It matched only the first two, so
		// `ls web` passed the "does this name something" check and then listed nothing —
		// an empty answer about a session that was running.
		narrowed := sessions[:0]
		for _, sess := range sessions {
			if sess.ID == only || sess.SSHConfig == only || sess.Name == only {
				narrowed = append(narrowed, sess)
			}
		}
		if len(narrowed) == 0 {
			if resolved, _ := s.sessMgr.Resolve(only); resolved != nil {
				for _, sess := range sessions {
					if sess.ID == resolved.ID {
						narrowed = append(narrowed, sess)
					}
				}
			}
		}
		sessions = narrowed
	}

	var b strings.Builder
	// A FINISHED CHANNEL IS NOT THE DEFAULT VIEW (issue #193).
	//
	// `open --argv` per command is an ordinary way to work, and each of those leaves a
	// channel behind that stays addressable for reading — so a session ends up with one
	// live channel and thirty-eight dead ones, and `ls --shells` becomes a wall the
	// caller has to read past to find the one it is using. Measured in the report: 42
	// rows, 38 of them exited pipes.
	//
	// Folding is a VIEW, not reclamation: the bytes are still there and the address still
	// reads. Which is exactly why it has to be SAID — a listing that quietly drops 38
	// rows reads as "those channels are gone", and a caller that believes that will not
	// look for output it still has.
	hidden := 0
	for _, sess := range sessions {
		live := s.sessMgr.Get(sess.ID)
		if live == nil {
			continue
		}
		shells := live.ListChildShells()
		// A REAPED SESSION'S CHANNELS ARE IN THE SNAPSHOT, and `read <s>:<n>` serves
		// them — so a listing that showed only the session row made `ls <s> --all`
		// (which the page promises lists every channel, exited included) deny channels
		// the very next call reads (dogfood round 20).
		if len(shells) == 0 && sess.Status != api.SessionRunning {
			// A FINISHED SESSION WHOSE CHANNELS ARE GONE STILL GETS ITS OWN ROW: the fold
			// says "N finished session(s) not shown; `ls --all` lists them", and a session
			// with no channels printed NOTHING — so the promise the listing made was the one
			// thing the flag did not do (dogfood round 30).
			rows := 0
			for _, sh := range live.SnapshotShells() {
				b.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\t%s\n",
					handleOf(sess.ID, sh.Index), sh.Status, dash(string(sh.Mode)),
					dash(sh.Name), ageOf(sh.CreatedAt)))
				rows++
			}
			if rows == 0 {
				b.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\n",
					sess.ID, sess.Status, dash(sess.SSHConfig), ageOf(sess.CreatedAt)))
			}
			continue
		}
		if len(shells) == 0 {
			b.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\n",
				sess.ID, sess.Status, dash(sess.SSHConfig), ageOf(sess.CreatedAt)))
			continue
		}
		// A SESSION IS A CONTAINER, AND ITS STATUS IS THE CONTAINER'S. When every channel
		// has exited the session is still `running` — and that is TRUE: `open` adds a
		// channel to it, forwards and SFTP still work. What was missing is the other half
		// of the sentence, which is why `ls` and `get` looked like they disagreed about the
		// same object: one named the container, the other the channels.
		liveChannels := 0
		for _, sh := range shells {
			if sh.Status == api.SessionRunning {
				liveChannels++
			}
		}
		shown := 0
		for _, sh := range shells {
			if !boolFlag(stmt, "shells") && len(shells) > 1 && sh.Index > 1 {
				// Without --shells, one line per session: the primary channel names
				// the session, and the extra channels are one flag away. Listing all
				// of them by default would make a fleet's ps unreadable.
				continue
			}
			if sh.Status != api.SessionRunning && !boolFlag(stmt, "all") {
				hidden++
				continue
			}
			b.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s\t%s\n",
				handleOf(sess.ID, sh.Index), sh.Status, dash(string(sh.Mode)),
				dash(sh.Name), ageOf(sh.CreatedAt)))
			shown++
		}
		// A SESSION WHOSE CHANNELS ARE ALL HIDDEN MUST NOT VANISH: its own line is what
		// keeps it addressable from this listing, and the channels are one flag away.
		if shown == 0 && hidden > 0 {
			b.WriteString(fmt.Sprintf("%s\t%s\t%s\t%s",
				sess.ID, sess.Status, dash(sess.SSHConfig), ageOf(sess.CreatedAt)))
			if liveChannels == 0 {
				b.WriteString("\t(no live channel; `open` still works)")
			}
			b.WriteString("\n")
		}
	}
	// ZERO LIVE ROWS IS A STATE THE LISTING HAS TO NAME (dogfood round 14 M3). The
	// guide's "running now" block points a new caller at `ls`, and `ls` answered only
	// the fold note — `(2 finished session(s) not shown; …)` — which counts what was
	// HIDDEN and never says nothing is running. The `(nothing is running)` next-move
	// sentence below only fires when the body is blank, which the fold note makes
	// untrue; so the state is said here, next to the count that hid the rows.
	rowsPrinted := b.Len() > 0
	if hidden > 0 {
		b.WriteString(fmt.Sprintf("(%d finished channel(s) not shown; `ls --all` lists them, and their output is still readable)\n", hidden))
	}
	if hiddenSessions > 0 {
		// WHAT `ls --all` SHOWS FOR A FINISHED SESSION IS ITS CHANNELS (the rows a caller
		// reads by), and the session row itself when it has none — so the fold names both
		// rather than promising a row shape it does not print (dogfood round 30).
		b.WriteString(fmt.Sprintf("(%d finished session(s) not shown; `ls --all` lists them — as their "+
			"channels, or the session row when a session has none — and their output is still readable)\n", hiddenSessions))
	}
	body := b.String()
	if !rowsPrinted && strings.TrimSpace(body) != "" {
		body = "(no live session or channel)\n" + body
	}
	// PEERS ARE NODES ON THE SAME LISTING. `ls <session>` is the only place a caller
	// can find out what an instance is holding without having memorised a reply, and a
	// peer that exists but is invisible there is an address lost the moment you look
	// away. They are printed with the address that addresses them, so column 1 is
	// copyable for either kind of node.
	if peers := peerLines(sessions); peers != "" {
		body += peers
	}
	if strings.TrimSpace(body) == "" {
		// AN EMPTY LISTING HAS TO SAY WHAT TO DO NEXT, or it reads as "there is
		// nothing here" when the truth is "nothing is RUNNING yet". The reporting
		// caller's first move was `ls`, it said only "nothing is running", and
		// `ls host` -- the one command that answers "what could I connect to" -- was a
		// guess it had to make from the guide (issue #161, P2-5).
		body = "(nothing is running)\n`ls host` shows the saved targets; `connect <host>` opens one.\n"
	}
	// PS IS THE STATE, SO ITS learn_mode TEACHES THE STATE VERBS.
	//
	// `learn_mode` attaches the CURRENT directive's usage line, which is right for a
	// reply about one command and useless here: a caller that just ran `ps` is holding
	// addresses and wondering what can be done with them. The verbs that consume an
	// address are exactly the ones worth naming at that moment — and they are not
	// discoverable from the listing, which shows ids and states but never says that
	// `close a1f3:1` archives one and `rm a1f3` erases the other.
	//
	// This is the manual's own ordering: learn what exists, then what can be done to
	// it. One `ps learn_mode:true` replaces four `help` round trips.
	if win.LearnMode {
		body += "\nwhat an address in column 1 can be used for:\n"
		for _, name := range []string{"get", "close", "rm", "read", "resize", "span", "open", "run"} {
			if op, ok := directive.Lookup(name); ok {
				body += "  " + op.Usage + "\n"
			}
		}
	}
	// A generated reply is capped by the same window as a byte stream: a listing is
	// exactly as capable of flooding a context as a log is, and the directives with
	// no stream to continue are the ones with no other protection.
	body, code, cut, total, totalLines := capGeneratedCounted(body, win)
	noteTruncated(headers, code, cut, total, totalLines, win)
	return envelope.Slot{Code: code, Headers: headers, Body: body}
}

// getNodeFormRefusal answers a node word `get` has no form for, naming the verb that does.
//
// `get alias nosuch` answered 404 session_not_found / "Session 'alias' not found" — the
// one 404 whose Error-Code names a collection the caller never asked about, about a node
// `help alias` documents. It is a 400, not a 404: the address is malformed for this verb.
func getNodeFormRefusal(target string) string {
	sess := locator.SplitHandle(target).SessionID
	for _, n := range []struct{ word, verb string }{
		{"alias", "ls alias"},
		{"forward", "ls <session> forward"},
		{"peer", "ls <session>"},
	} {
		if sess != n.word {
			continue
		}
		return "`get` has no " + n.word + " form: " + n.word + " is a node of the tree, and these are read " +
			"with `" + n.verb + "`. `get` describes a session, a channel (`get <session>:<index>`), a host, " +
			"an ext, a task, or a file — `help get` has the usage line."
	}
	return ""
}

// directiveInfo describes one session or channel as `key: value` lines.

func (s *Server) directiveInfo(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	sess, bad := s.infoSession(ctx, stmt.Target)
	if bad != nil {
		slot := s.slotFromFailure(ctx, stmt, failureFromResult(bad))
		// A BARE WORD THAT IS A SAVED PROFILE IS NOT A TYPO. `get internal` answers
		// "session not found" — true, and silent about the road that works, because a
		// saved profile is a host and a host is read with the `host` keyword. `run`
		// already says this on its own 404; the same sentence here keeps one address
		// from having two explanations depending on which verb reached it.
		// A NODE WORD IS NOT A SESSION NAME (dogfood round 21): `get alias nosuch` answered
		// 404 session_not_found / "Session 'alias' not found" — the one 404 whose
		// Error-Code names a collection the caller never asked about. `get` has no form
		// for these nodes, so the refusal names the verb that does read them.
		if slot.Code == 404 {
			if msg := getNodeFormRefusal(stmt.Target); msg != "" {
				return envelope.Slot{Code: 400, Headers: map[string]string{
					"Path": stmt.Path, "Error-Code": CodeInvalidArgument}, Body: msg}
			}
		}
		if slot.Code == 404 && stmt.Target != "" && s.sshConfigs != nil {
			if entry, err := s.sshConfigs.Load(stmt.Target); err == nil && entry != nil {
				slot.Body += "\nThat name IS a saved host profile: `get host " + stmt.Target +
					"` reads it, and `get " + stmt.Target + " file <path>` reads a file over it."
			}
		}
		return slot
	}
	// A CHANNEL ADDRESS IS A DIFFERENT NODE, AND IT USED TO BE ANSWERED WITH ITS
	// PARENT (issue #142/#148).
	//
	// `get a1f3:2` returned the session record — byte-for-byte the same reply as
	// `get a1f3`, with only `Path` differing. Nothing in it described channel 2, and
	// `get a1f3:99` returned the same 200, so a mistyped index was indistinguishable
	// from a hit. That is the worst shape for an answer: it looks like confirmation.
	if idx := locator.SplitHandle(stmt.Target).Index; idx > 0 {
		cs, ok := sess.ShellByIndex(idx)
		if ok {
			return s.channelSlot(stmt, win, cs)
		}
		// A REAPED CHANNEL IS STILL A CHANNEL: its index lives on in the snapshot, and
		// `read <s>:<n>` serves its bytes — so "it has no channels" was a 404 about a
		// channel the next call reads (dogfood round 20). Report the retained record
		// instead, and say where the bytes come from.
		if sh, ok := sess.SnapshotShellByIndex(idx); ok {
			return s.snapshotChannelSlot(stmt, win, sess.ID, sh)
		}
		// ONE SENTENCE FOR AN OUT-OF-RANGE CHANNEL (dogfood round 22): this said
		// "no channel 9 on s; it has :1" while `read s:9` said
		// "shell index 9 out of range (session \"s\" has 1 shell(s))" — same absence, same
		// 404, two vocabularies. Both now come from session.ShellIndexOutOfRangeError.
		// The count is where this session keeps its channels: live ones, or the retained
		// snapshot for a reaped session (round 21: it said "no channels" for one that had
		// :1).
		count := len(sess.ListChildShells())
		if count == 0 {
			count = len(sess.SnapshotShells())
		}
		return s.slotFromFailure(ctx, stmt, &toolFailure{
			code: CodeShellNotFound,
			msg:  session.ShellIndexOutOfRangeError(sess.ID, idx, count).Error(),
		})
	}
	info := sess.Info()
	var b strings.Builder
	writeKV(&b, "id", info.ID)
	writeKV(&b, "name", dash(info.Name))
	writeKV(&b, "status", string(info.Status))
	writeKV(&b, "ssh_config", dash(info.SSHConfig))
	writeKV(&b, "endpoint", dash(info.SSHEndpoint))
	// WHAT SHELL IS ON THE OTHER SIDE (issue #208.1). A caller writing the next command
	// has to know whether `ls -la` means a listing or a PowerShell alias failure, and
	// until now the only way to find out was to run something and read the error.
	writeKV(&b, "shell_family", dash(info.DetectedShell))
	if info.UseHost {
		// A POOLED SESSION'S DETECTED SHELL IS THE PTY'S (dogfood round 32): its one-shot
		// commands run through the platform's POSIX sh, so an agent reading this field
		// alone would send PowerShell cmdlets to `run use:<host>` and collect syntax
		// errors. Naming the difference where the field is printed is the one line that
		// says it at the moment the question is asked.
		writeKV(&b, "shell_family_note", "the PTY shell; `run use:<host>` one-shots run through the platform's POSIX sh (sh.exe on Windows, /bin/sh elsewhere)")
	}
	osVal := info.OS
	if osVal == "" {
		osVal = "unknown"
	}
	if info.OSSource != "" {
		osVal += " (" + info.OSSource + ")"
	}
	writeKV(&b, "os", osVal)
	if info.ExitCode != nil {
		writeKV(&b, "exit_code", fmt.Sprint(*info.ExitCode))
	}
	writeKV(&b, "created", ageOf(info.CreatedAt))
	// THE QUESTION IS PART OF THE RECORD WHILE IT IS STILL OPEN. A session parked on
	// keyboard-interactive auth was described only by its status, so the one thing the
	// caller needs — what the host is asking — lived in the 202 body alone: lose that
	// (a compaction, a long turn, a reconnect) and the question was gone, leaving
	// `close` and start over as the only way out. A bridge that is still waiting holds
	// the questions, so they are printed here too, in the same shape the 202 used.
	if br := sess.AuthBridge(); br != nil && info.Status == api.SessionAwaitingAuth {
		if st := br.State(); !st.Done && st.Questions != nil {
			writeKV(&b, "challenge_round", fmt.Sprint(st.Round))
			if st.Name != "" {
				writeKV(&b, "challenge_name", st.Name)
			}
			if st.Instruction != "" {
				writeKV(&b, "challenge_instruction", st.Instruction)
			}
			for i, q := range st.Questions {
				echo := "masked"
				if i < len(st.Echos) && st.Echos[i] {
					echo = "visible"
				}
				writeKV(&b, fmt.Sprintf("question_%d", i+1), q+"  ["+echo+"]")
			}
			// THE NAMED FORM, because $1 is the positional spelling of `args` and
			// `answer_with` is billed as the exact call: a caller following it would put a
			// one-time code in `args`, which the server log records verbatim. The 202 body
			// uses the secrets spelling, and this line has to agree with it.
			writeKV(&b, "answer_with", "auth "+info.ID+" --answer $CODE (secrets: {\"CODE\": \"<the answer>\"})")
		}
	}
	// WHY IT IS NOT RUNNING, right after the state it explains. A session that is
	// `exited` with no reason is the shape issue #176 reported: every surface agreed it
	// was gone and none said why. Deliberate closes record their reason too, so the line
	// never has to be guessed at.
	if info.ExitReason != "" {
		writeKV(&b, "exit_reason", info.ExitReason)
	}
	writeKV(&b, "approval", approvalSummaryText(info))
	for _, sh := range sess.ListChildShells() {
		writeKV(&b, "shell", fmt.Sprintf("%s %s %s %s",
			handleOf(info.ID, sh.Index), sh.Status, dash(string(sh.Mode)), dash(sh.Name)))
	}
	body, code, cut, total, totalLines := capGeneratedCounted(b.String(), win)
	headers := map[string]string{"Path": stmt.Path}
	noteTruncated(headers, code, cut, total, totalLines, win)
	return envelope.Slot{Code: code, Headers: headers, Body: body}
}

// channelSlot renders one channel's own state.
//
// The fields are the ones a caller can act on and cannot get anywhere else: the
// index (which channel this is), the mode (a pty has no exit code, a pipe has no
// size), the status, the exit code when there is one, and where the transcript
// currently ends. `ls` shows the first three for every channel at once; this is the
// one address that answers about a single one, which is what a caller has after
// copying a handle out of a reply.
//
// The byte count is the transcript length, not a reader's cursor: a cursor belongs
// to a reader, and there is no reader here. It is the number that answers "is there
// anything new since I last looked", which is the question this address is for.

func (s *Server) channelSlot(stmt directive.Statement, win termArgs, cs *session.ChildShell) envelope.Slot {
	info := cs.Info()
	var b strings.Builder
	writeKV(&b, "channel", handleOf(cs.ParentSessionID(), info.Index))
	writeKV(&b, "index", fmt.Sprint(info.Index))
	writeKV(&b, "name", dash(info.Name))
	writeKV(&b, "mode", dash(string(info.Mode)))
	writeKV(&b, "status", string(info.Status))
	// A pty has a size; a pipe does not, and printing 24x80 for one would invent a
	// fact about a channel that has no terminal.
	if info.Mode == api.ModePTY {
		writeKV(&b, "size", fmt.Sprintf("%dx%d", info.Rows, info.Cols))
	}
	if info.ExitCode != nil {
		writeKV(&b, "exit_code", fmt.Sprint(*info.ExitCode))
	}
	// THE SOURCE'S LENGTH, NOT THE BUFFER'S. `bytes` answers "is there anything new
	// since I last looked", and the buffer is a CACHE of the log (see
	// transcript.Source.Len): for a few microseconds per chunk it is behind, and
	// `get <channel>` reported a smaller number than `read` would deliver. One
	// address cannot describe a stream two ways.
	writeKV(&b, "bytes", fmt.Sprint(s.streamLen(cs)))
	writeKV(&b, "created", ageOf(info.CreatedAt))
	body, code, cut, total, totalLines := capGeneratedCounted(b.String(), win)
	headers := map[string]string{"Path": stmt.Path}
	noteTruncated(headers, code, cut, total, totalLines, win)
	return envelope.Slot{Code: code, Headers: headers, Body: body}
}

// snapshotChannelSlot renders a channel whose shell is no longer live: the record the
// session retained, plus where its bytes still come from.
func (s *Server) snapshotChannelSlot(stmt directive.Statement, win termArgs, sessID string, sh api.Session) envelope.Slot {
	var b strings.Builder
	writeKV(&b, "channel", handleOf(sessID, sh.Index))
	writeKV(&b, "index", fmt.Sprint(sh.Index))
	writeKV(&b, "name", dash(sh.Name))
	writeKV(&b, "mode", dash(string(sh.Mode)))
	writeKV(&b, "status", string(sh.Status))
	if sh.ExitCode != nil {
		writeKV(&b, "exit_code", fmt.Sprint(*sh.ExitCode))
	}
	if s.msgMgr != nil {
		if n, err := s.msgMgr.OutputSize(sessID, sh.ID); err == nil {
			writeKV(&b, "bytes", fmt.Sprint(n))
		}
	}
	writeKV(&b, "created", ageOf(sh.CreatedAt))
	b.WriteString("\nThis channel has ENDED and left the live map, so its record is the retained one. Its output is still readable: `read " + handleOf(sessID, sh.Index) + "`.\n")
	body, code, cut, total, totalLines := capGeneratedCounted(b.String(), win)
	headers := map[string]string{"Path": stmt.Path}
	noteTruncated(headers, code, cut, total, totalLines, win)
	return envelope.Slot{Code: code, Headers: headers, Body: body}
}

// directiveResize changes a pty's size.
//
// Both operands are parsed HERE and a bad one is a 400. Before, `resize abc xyz`
// reached the handler as rows=0/cols=0 and came back 204: the typo was converted
// into a resize by the handler's own 24x80 default, so the caller was told a resize
// happened that never did.
//
// Zero and negative sizes are refused for the same reason: a terminal with zero rows
// is not a thing a caller can want, and passing it through makes every later
// dimension report meaningless.

func (s *Server) directiveResize(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	if len(stmt.Args) < 2 {
		return badRequest(stmt, "resize needs rows and cols: `resize a1f3:1 40 120`")
	}
	rows, err := flagNumber(stmt.Args[0])
	if err != nil {
		return numericFlagProblem(stmt, "rows", err)
	}
	cols, err := flagNumber(stmt.Args[1])
	if err != nil {
		return numericFlagProblem(stmt, "cols", err)
	}
	res, fail := s.callTool(ctx, "shell_resize", argsOf(
		"shell_id", stmt.Target,
		"rows", rows,
		"cols", cols,
	))
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	_ = res
	return noContent(stmt)
}

// directiveClose closes a channel or a whole session.
//
// TWO DIFFERENT ACTIONS SHARE ONE SUCCESS CODE, which is what made issue #132 a
// silent failure: `close <handle>` closes one channel, `close <session> --force`
// terminates the container. Both answer 204, so the caller cannot tell which one
// happened — and the old routing always picked the first, because requireShell
// falls back to a session's primary shell when handed a session id. The
// `session_terminate` branch was therefore unreachable, and `--force` was dropped
// on the floor.
//
// On an internal session that was a total no-op: closing an internal primary shell
// is deliberately a no-op (the loopback process outlives a browser tab), so
// `close <session> --force` returned 204 while the session kept running.
//
// The fix is to route on INTENT before resolving anything, because resolution
// cannot tell the two apart (both spellings resolve):
//
//	the caller asked for a session   --force or --grace, or a target that names a
//	                                session and not one of its channels
//	otherwise                       one channel: shell_close
//
// Routing on intent FIRST is the point. Asking "is this resolvable as a shell?"
// first is exactly the question that answers yes for a session id and buries the
// caller's --force.

func (s *Server) directiveClose(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	// THE TARGET DECIDES WHAT IS CLOSED. NOTHING ELSE.
	//
	// This used to route on INTENT recovered from the flags — `--force` or `--grace`
	// meant "a session" — to escape issue #132, where `close <session> --force` was a
	// silent no-op because requireShell resolved a session id to its primary channel.
	// Reading intent out of a flag is the wrong lever: a flag modifies HOW an action
	// happens, never WHICH object it happens to. `close a1f3:1 --force` therefore
	// terminated the whole session and answered 204, taking every other channel down
	// with it — a caller naming one channel had no way to see the blast radius.
	//
	// So: a `sid:N` handle names a channel, a bare session id names the container, and
	// the two vocabularies belong to their own object. `--grace` is a session's
	// deadline; `--force` is gone entirely (see below).
	h := locator.SplitHandle(stmt.Target)
	isChannel := h.Index > 0

	if isChannel {
		if boolFlag(stmt, "later") {
			return badRequest(stmt, "`--later` marks a whole session to stop accepting new channels and close when existing work ends.\n"+
				"`"+stmt.Target+"` is a channel — close it now with `close "+stmt.Target+"`, or defer the session with `close "+h.SessionID+" --later`.")
		}
		// `--grace` has no meaning for a channel: closing one closes one SSH channel,
		// which has no SIGTERM-then-wait protocol. Refusing is better than ignoring it,
		// because a caller who wrote it expects a deadline that will never exist.
		if stmt.FlagState("grace") != directive.FlagAbsent {
			return badRequest(stmt, "`--grace` is a session deadline; `"+stmt.Target+
				"` is a channel, and closing a channel has no SIGTERM-then-wait phase.\n"+
				"To close the whole connection use `close "+h.SessionID+" --grace N`.")
		}
		if boolFlag(stmt, "force") {
			return badRequest(stmt, "`--force` is gone: `close` stops a session and keeps it readable, `rm` erases it.\n"+
				"`"+stmt.Target+"` is a channel — `close "+stmt.Target+"` stops just that channel and keeps its output.")
		}
		if _, bad := s.requireShell(stmt.Target); bad != nil {
			return s.slotFromFailure(ctx, stmt, failureFromResult(bad))
		}
		// The channel's own name, when the caller gave it one with --name: a bare `:1`
		// says which slot closed and nothing about what was in it. Read BEFORE the
		// archive, because a shell that has just been archived is exactly the thing
		// this handle may no longer resolve — and a close must not turn its own
		// confirmation into a 404.
		name := ""
		if sh, bad := s.requireShell(stmt.Target); bad == nil && sh != nil {
			name = sh.Info().Name
		}
		// ARCHIVE, NOT ERASE. shell_close deletes the shell's metadata, which leaves
		// the transcript on disk with nothing that addresses it: the caller reads 404
		// afterwards and cannot tell a closed channel from one that never existed.
		// Closing a channel is not asking for its record to be destroyed — `rm` is.
		if _, fail := s.callTool(ctx, "shell_archive", argsOf("shell_id", stmt.Target)); fail != nil {
			return s.slotFromFailure(ctx, stmt, fail)
		}
		// A CHANNEL'S PEER STATE GOES WITH IT. If a stdio peer was being read through
		// this channel, its cursor is keyed by the handle and would otherwise outlive
		// the channel: handles are minted monotonically, so nothing ever reclaims the
		// entry and a long-lived instance grows one per channel it ever opened.
		s.dropRecvCursor(stmt.Target)
		// The learned quiet threshold goes with the channel too: it describes a
		// process that no longer exists.
		s.dropQuietTracker(stmt.Target)
		return closedSlot(stmt, stmt.Target, name)
	}

	// A bare session id, or a locator naming one: terminate the container.
	//
	// EXISTENCE IS CHECKED BEFORE THE HANDLER, because Terminate is a no-op for an id
	// it cannot see — and the handler reports that as an operation failure, which
	// reads like "the terminate broke" rather than "there is nothing by that name".
	// Every other close path answers 404 for an unknown target (rm, fwd close,
	// profile delete); this one has to agree.
	sess, bad := s.requireSession(stmt.Target)
	if bad != nil {
		return s.slotFromFailure(ctx, stmt, failureFromResult(bad))
	}
	if boolFlag(stmt, "force") {
		return badRequest(stmt, "`--force` is gone. `close` stops a session and leaves it readable;\n"+
			"`rm "+stmt.Target+"` erases it (and needs --force while it is running).")
	}

	// DEFERRED CLOSE (--later): wait for bounded work to end on its own (#255).
	if boolFlag(stmt, "later") {
		sid := sess.Info().ID
		if s.forwardMgr != nil {
			if fwList := s.forwardMgr.ListBySession(sid); len(fwList) > 0 {
				return badRequest(stmt, fmt.Sprintf(
					"close --later requires a bounded workload (pipe shell or active file transfer). "+
						"This session holds active port forward %q, which does not end by itself. "+
						"Close the forward first with `close %s forward %s`, or drop --later to close now.",
					fwList[0].ForwardID, stmt.Target, fwList[0].ForwardID))
			}
		}
		if err := sess.CloseLater(); err != nil {
			return badRequest(stmt, err.Error())
		}
		slot := envelope.Slot{
			Code: 200,
			Headers: map[string]string{
				"Path":    stmt.Path,
				"Status":  "closing",
				"Closing": "true",
				"Hint": fmt.Sprintf(
					"session %s will close and archive when its running work finishes; it is no longer accepting new channels",
					sess.Info().Name),
			},
		}
		return slot
	}

	args := argsOf("session_id", stmt.Target)
	if slot, bad := numericFlags(args, stmt, [2]string{"grace", "grace_period"}); bad {
		return slot
	}
	// The handler resolves the id itself (including a locator) and reports a session
	// it cannot find as session_not_found rather than succeeding silently —
	// Terminate is a no-op for an id it cannot see, which is the same class of lie
	// this function exists to stop telling.
	if _, fail := s.callTool(ctx, "session_terminate", args); fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	// A SESSION'S PEERS GO WITH IT, for the same reason its channels' cursors do: the
	// transport they talk through is this session's SSH channel, so a peer that outlives
	// it is a socket to nowhere that still holds its frame ring. Doing it HERE rather
	// than only on the DEAD hook is deliberate — a graceful close is not a dead
	// transition, and this function already releases what it releases by name.
	if sess != nil {
		closePeersBySession(sess.Info().ID)
		return closedSlot(stmt, sess.Info().ID, sess.Info().Name)
	}
	return closedSlot(stmt, stmt.Target, "")
}

// directiveRemove deletes a session and its logs.

func (s *Server) directiveRemove(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	// --dry-run ANSWERS WHAT WOULD HAPPEN WITHOUT DOING IT, and it runs FIRST.
	//
	// FIRST, because a preview that can itself be refused is not a preview: the
	// running-session guard below answered 409 to a `--dry-run` call, which is
	// exactly the call a cautious caller makes BEFORE deciding whether to pass
	// --force. The preview is the place where "it is running, you will need --force"
	// is stated, not the place where it is enforced.
	//
	// The shape exists now, before review mode does: a destructive directive either
	// supports a preview or it does not, and leaving it for later means the calls
	// written today cannot use it.
	if boolFlag(stmt, "dry-run") {
		what := "session '" + stmt.Target + "' does not exist, so nothing would be erased"
		// A --dry-run ON A LIVE SESSION answers the same question the real call would
		// meet: naming the status and what --force would do is the whole point of a
		// preview (issue #241).
		if sess, bad := s.requireSession(stmt.Target); bad == nil && sess != nil {
			info := sess.Info()
			what = "would erase session '" + stmt.Target + "' (status " + string(info.Status) +
				"): manifests, transcript and every trace. This cannot be undone."
			if info.Status == api.SessionRunning {
				what += "\nIt is running, so the real call needs --force."
			}
		}
		return envelope.Slot{
			Code:    200,
			Headers: map[string]string{"Path": stmt.Path, "Dry-Run": "true"},
			Body:    what,
		}
	}

	// A RUNNING SESSION NEEDS --force.
	//
	// The distinction rm draws is not "is it alive" but "is the record recoverable",
	// and it is the one difference between rm and close: close stops a session and
	// leaves it readable, rm erases manifests, transcript and every trace. Without this
	// guard, `rm <session>` on a live session erased work that was still happening and
	// answered 204, which reads exactly like the harmless case.
	//
	// The status is read here rather than inside session_delete because the handler
	// deletes whatever it is given — the decision belongs to the directive whose name
	// promises permanence.
	if !boolFlag(stmt, "force") {
		if sess, bad := s.requireSession(stmt.Target); bad == nil && sess != nil {
			if st := sess.Info().Status; st == api.SessionRunning {
				return envelope.Slot{
					Code: 409,
					Headers: map[string]string{
						"Path":       stmt.Path,
						"Error-Code": "session_running",
					},
					Body: "session '" + stmt.Target + "' is running; rm erases it permanently (manifests, transcript, every trace).\n" +
						"Stop it first with `close " + stmt.Target + "` if you only want it stopped, or pass --force to erase it now.",
				}
			}
		}
	}
	res, fail := s.callTool(ctx, "session_delete", argsOf("session_id", stmt.Target))
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	_ = res
	return noContent(stmt)
}

// directiveSpan lists a channel's transcript spans.

func (s *Server) directiveSpan(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	args := argsOf("action", "list", "session_id", stmt.Target)
	// `span` names a CHANNEL (the parser enforces it: TargetChannel), so there is no
	// session-vs-channel guessing left to do here. This used to omit shell_id for a
	// session target and let the handler pick the primary shell — the same implicit
	// fallback #132 was about, one directive over.
	args["shell_id"] = stmt.Target
	res, fail := s.callTool(ctx, "message", args)
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	doc, ok := toolResultMap(res)
	if !ok {
		return s.slotFromFailure(ctx, stmt, &toolFailure{code: CodeOperationFailed, msg: toolResultText(res)})
	}
	// One span per line: status, time, byte range, line range, and the byte where
	// the line range starts.
	//
	// THE FOURTH AND FIFTH COLUMNS ANSWER DIFFERENT QUESTIONS. `start` is where the
	// command began; `line_start` is where `read --from-line <from>` begins, which is
	// earlier by the width of the prompt on that line (37 bytes in the case that
	// surfaced this). A caller paging by position needs the second one, and showing
	// only the first next to a line number is what made the two look interchangeable.
	var b strings.Builder
	spans, _ := doc["spans"].([]any)
	for _, raw := range spans {
		span, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		lineStart := int64(getFloatAny(span, "line_start", -1))
		lineStartCell := "-"
		if lineStart >= 0 {
			lineStartCell = fmt.Sprintf("%d", lineStart)
		}
		b.WriteString(fmt.Sprintf("%s\t%d\t%d-%d\tL%d-%d\t@%s\n",
			getString(span, "status", ""),
			int64(getFloatAny(span, "time", 0)),
			int64(getFloatAny(span, "start", 0)), int64(getFloatAny(span, "end", 0)),
			int64(getFloatAny(span, "from_line", 0)), int64(getFloatAny(span, "to_line", 0)),
			lineStartCell))
	}
	// One line per span, and a busy channel has thousands of them: this is the reply
	// most able to flood a context, so it obeys the same window as everything else.
	return generatedSlot(stmt, win, b.String())
}

// directiveReader registers or drops an output reader.

func (s *Server) directiveReader(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	// `--drop` WITHOUT A NUMBER IS A MISTAKE, NOT A REGISTRATION.
	//
	// The old test was `if v, ok := stmt.Flag("drop"); ok`, and a valueless flag
	// reports ok=true with v="". flagNumber("") then failed, the failure was
	// DISCARDED, and control fell through to the register branch — so
	// `reader h:1 --drop` created a new reader and answered 200 with its id. A typo
	// that leaves a resource behind is the one kind of typo that must not be quiet.
	//
	// FlagState separates the three cases the boolean could not: absent (register),
	// present without a value (this refusal), and present with a value (unregister).
	switch stmt.FlagState("drop") {
	case directive.FlagAbsent:
		// fall through to register below
	case directive.FlagNoValue:
		return badRequest(stmt, "reader --drop needs a reader id: `reader <channel> --drop <id>`")
	default:
		v, _ := stmt.Flag("drop")
		readerID, err := flagNumber(v)
		if err != nil {
			return numericFlagProblem(stmt, "drop", err)
		}
		res, fail := s.callTool(ctx, "shell_reader_unregister", argsOf(
			"shell_id", stmt.Target, "reader_id", readerID))
		if fail != nil {
			return s.slotFromFailure(ctx, stmt, fail)
		}
		_ = res
		return noContent(stmt)
	}
	res, fail := s.callTool(ctx, "shell_reader_register", argsOf("shell_id", stmt.Target))
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	doc, ok := toolResultMap(res)
	if !ok {
		return s.slotFromFailure(ctx, stmt, &toolFailure{code: CodeOperationFailed, msg: toolResultText(res)})
	}
	// The new reader id IS news: the caller did not know it before this call.
	return envelope.Slot{
		Code:    200,
		Headers: map[string]string{"Path": stmt.Path, "Handle": stmt.Target},
		Body:    fmt.Sprintf("reader %d\n", int64(getFloatAny(doc, "reader_id", 0))),
	}
}

// directiveNotify posts a notification to the human.

func (s *Server) directiveNotify(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	args := argsOf("message", stmt.Payload)
	if v, ok := stmt.Flag("level"); ok {
		args["level"] = v
	}
	if v, ok := stmt.Flag("title"); ok {
		args["title"] = v
	}
	if v, ok := stmt.Flag("on"); ok {
		args["session_id"] = v
	}
	if boolFlag(stmt, "show") {
		args["show"] = true
	}
	if boolFlag(stmt, "quiet") {
		args["quiet"] = true
	}
	if boolFlag(stmt, "sticky") {
		args["sticky"] = true
	} else if v, ok := stmt.Flag("for"); ok {
		secs, err := flagNumber(v)
		if err != nil {
			return numericFlagProblem(stmt, "for", err)
		}
		args["duration_seconds"] = secs
	}
	res, fail := s.callTool(ctx, "notify_user", args)
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	doc, _ := toolResultMap(res)
	return generatedSlot(stmt, win, compactDocument(doc))
}

// directiveAuth answers a keyboard-interactive challenge.
//
// THE ANSWER IS A FLAG BECAUSE IT IS A CREDENTIAL, and this is where that is not
// cosmetic: the directive's own text (`$1`) is what the server log records, and a
// value substituted into a flag is what a caller can supply from `secrets`. Reading
// a positional word here would work and would teach the wrong habit.
func (s *Server) directiveAuth(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	answer, ok := stmt.Flag("answer")
	if !ok || strings.TrimSpace(answer) == "" {
		return badRequest(stmt, "`auth` needs the answer: auth <session> --answer $1, with the value in `secrets`")
	}
	if slot, refused := s.refuseAction(ctx, stmt, capability.SessionStart); refused {
		return slot
	}
	args := argsOf("session_id", stmt.Target, "answer", answer)
	res, fail := s.callTool(ctx, "session_auth", args)
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	doc, ok := toolResultMap(res)
	if !ok {
		return s.slotFromFailure(ctx, stmt, &toolFailure{code: CodeOperationFailed, msg: toolResultText(res)})
	}
	if body, pending := authPendingBody(doc); pending {
		// 202 IS THE WHOLE POINT: another round is not a failure and not a success, it
		// is one more question — and a caller branching on 200/4xx would read it as one
		// of the two if it were sent as either.
		return envelope.Slot{Code: 202, Headers: map[string]string{"Path": stmt.Path}, Body: body}
	}
	headers := map[string]string{"Path": stmt.Path, "Handle": shortHandle(doc)}
	return envelope.Slot{Code: 200, Headers: headers, Body: createdBody(doc, "pty")}
}

// authPendingBody renders a session that is still waiting for an answer, and
// reports whether it was one.
//
// IT SAYS WHAT THE HOST ASKED, in the host's own words: a caller that has to relay a
// question to a person cannot do it from "authentication required".
func authPendingBody(doc map[string]any) (string, bool) {
	if getString(doc, "status", "") != string(api.SessionAwaitingAuth) {
		return "", false
	}
	sid := getString(doc, "session_id", "")
	ch, _ := doc["challenge"].(map[string]any)
	if ch == nil {
		return fmt.Sprintf("202  session %s %s\n  the host has not asked anything yet; nothing can be read or run until it does.\n", sid, api.SessionAwaitingAuth), true
	}
	round := int(getFloatAny(ch, "round", 0))
	name := getString(ch, "name", "")
	instruction := getString(ch, "instruction", "")
	questions := stringList(ch["questions"])
	echos := boolList(ch["echos"])

	var b strings.Builder
	fmt.Fprintf(&b, "202  session %s %s\n", sid, api.SessionAwaitingAuth)
	asked := questions
	if len(asked) == 0 {
		asked = []string{"(no question text)"}
	}
	fmt.Fprintf(&b, "     this host asked: round %d — %s\n", round, strings.Join(asked, " / "))
	// NAME AND INSTRUCTION ARE TWO LINES. They are the host's own words and the
	// first one is a heading ("Two-factor"), so joining them makes the reply read
	// as one garbled sentence — which is what the smoke test caught.
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		fmt.Fprintf(&b, "     %s\n", trimmed)
	}
	if trimmed := strings.TrimSpace(instruction); trimmed != "" {
		fmt.Fprintf(&b, "     %s\n", trimmed)
	}
	// THE ECHO FLAG IS PER QUESTION and it is the one thing a caller cannot guess: a
	// hidden answer is a password or a code, an echoed one is a value shown back.
	if len(echos) > 0 {
		hidden := make([]string, 0, len(echos))
		for i, e := range echos {
			if !e {
				hidden = append(hidden, fmt.Sprintf("question %d", i+1))
			}
		}
		if len(hidden) > 0 {
			fmt.Fprintf(&b, "     input hidden for %s\n", strings.Join(hidden, ", "))
		}
	}
	fmt.Fprintf(&b, "\n     ask the human for it, then:\n       term(cmd: \"auth %s --answer $CODE\", secrets: {\"CODE\": \"<the answer>\"})\n", sid)
	fmt.Fprintf(&b, "\n     next time, if you already have THIS round's answer, connect can carry it:\n")
	fmt.Fprintf(&b, "       term(cmd: \"connect <host> --answer $CODE\", secrets: {\"CODE\": \"<the answer>\"})\n")
	fmt.Fprintf(&b, "     --answer covers ONE round: a host that asks twice still parks here, so the\n")
	fmt.Fprintf(&b, "     saving is real only for a single-question host.\n")
	fmt.Fprintf(&b, "\n     no channel exists yet: nothing to read or run until this is answered.\n")
	fmt.Fprintf(&b, "     close %s cancels it; unanswered it expires in %ds.\n", sid, session.DefaultAuthTimeoutSeconds)
	return b.String(), true
}

func stringList(v any) []string {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		if str, ok := it.(string); ok {
			out = append(out, str)
		}
	}
	return out
}

func boolList(v any) []bool {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]bool, 0, len(items))
	for _, it := range items {
		out = append(out, it == true)
	}
	return out
}

// directiveForward maps `fwd` onto the forward tool.

func (s *Server) directiveForward(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	args := map[string]any{}
	action, _ := stmt.Flag("action")
	if action == "" {
		action = "list"
	}
	// THE DIRECTION DECIDES WHICH ADDRESS FLAG EXISTS, and the check runs here for
	// two reasons. It is the only place that knows both the flag the caller wrote
	// and the direction it selected, and it is ahead of the review gate — a call
	// whose address could never take effect must not reach a human as a prompt that
	// renders it (the summary shows bind_host, so a dropped local_host would be
	// approved as "127.0.0.1").
	if msg := forwardAddressConflict(stmt, action); msg != "" {
		return badRequest(stmt, msg)
	}
	args["action"] = action
	if slot, bad := stringFlags(args, stmt,
		[2]string{"session", "session_id"},
	); bad {
		return slot
	}
	if stmt.Target != "" {
		args["session_id"] = stmt.Target
	}
	if slot, bad := stringFlags(args, stmt,
		[2]string{"bind-host", "bind_host"},
		[2]string{"remote-host", "remote_host"},
	); bad {
		return slot
	}
	if slot, bad := numericFlags(args, stmt,
		[2]string{"remote-port", "remote_port"},
		[2]string{"local-port", "local_port"},
	); bad {
		return slot
	}
	if slot, bad := stringFlags(args, stmt,
		[2]string{"local-host", "local_host"},
		[2]string{"forward-id", "forward_id"},
	); bad {
		return slot
	}

	// The capability is decided by the action: a listing is a read, opening is a
	// reviewed change, closing is a change. Asking the table here (rather than
	// gating the whole directive) is what keeps `fwd --action list` out of the
	// review queue.
	if slot, refused := s.refuseAction(ctx, stmt, forwardCapability(action)); refused {
		return slot
	}

	res, fail := s.callTool(ctx, "forward", args)
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	if held := reviewPendingFrom(res); held != nil {
		return held.slot(stmt.Path)
	}
	doc, _ := toolResultMap(res)
	return generatedSlot(stmt, win, compactDocument(doc))
}

// forwardAddressConflict names the flag that cannot mean anything in this
// direction, or "" when the call is consistent.
//
// TWO ADDRESSES, TWO MACHINES. `--bind-host` is where THIS host listens (local,
// and the loopback-only dynamic); `--local-host` is where the TARGET listens
// (remote). Both were declared on `open`, so the wrong one parsed, was forwarded,
// and then read by nobody: `open s forward --local-port 8080 --local-host 0.0.0.0`
// answered 200 while the listener stayed on 127.0.0.1. A caller cannot tell that
// from a working forward — the reply names an address, it is just not the one it
// asked for — so the answer is a refusal that names the right flag, not a guess at
// what was meant.
func forwardAddressConflict(stmt directive.Statement, action string) string {
	named := func(flag string) bool {
		v, ok := stmt.Flag(flag)
		return ok && strings.TrimSpace(v) != ""
	}
	switch action {
	case "remote":
		if named("bind-host") {
			return "`--bind-host` is the address THIS host listens on; a remote forward opens the port on the TARGET, so its address is `--local-host`.\n" +
				"Example: open " + forwardTarget(stmt) + " forward --remote --local-port 9090 --local-host 0.0.0.0 --remote-host db --remote-port 5432"
		}
	case "dynamic":
		if named("local-host") {
			return "`--local-host` is the address a remote forward's TARGET listens on; a SOCKS5 forward has no target side.\n" +
				"It listens on this host only (loopback: the handshake carries no authentication), which is `--bind-host`.\n" +
				"Example: open " + forwardTarget(stmt) + " forward --dynamic --local-port 1080"
		}
		if named("remote-host") || named("remote-port") {
			return "a SOCKS5 forward has no fixed target: the client names the destination on every connection, so `--remote-host`/`--remote-port` would do nothing.\n" +
				"Drop them, or publish one service with a local forward.\n" +
				"Example: open " + forwardTarget(stmt) + " forward --local-port 8080 --remote-host db --remote-port 5432"
		}
	case "local":
		if named("local-host") {
			return "`--local-host` is the address the TARGET listens on, which only a remote forward (`--remote`) binds; a local forward listens on THIS host, so its address is `--bind-host`.\n" +
				"Example: open " + forwardTarget(stmt) + " forward --local-port 8080 --bind-host 0.0.0.0 --remote-host db --remote-port 5432"
		}
	}
	// ONLY THE THREE CREATING ACTIONS ARE CHECKED, and the others cannot reach an
	// address flag at all: `ls` and `close` do not declare them, so the parser answers
	// "unknown flag for close" before this function is called.
	return ""
}

// forwardTarget is the session a forward statement names, for the copyable line a
// refusal carries. A statement without one keeps the placeholder `help` uses, so
// the line stays a shape the caller completes rather than one that points nowhere.
func forwardTarget(stmt directive.Statement) string {
	if stmt.Target != "" {
		return stmt.Target
	}
	return "<session>"
}

// forwardCapability maps a forward action onto its capability.

func forwardCapability(action string) string {
	c, _ := capability.ForCall("forward", action)
	return c.ID
}

// directiveFile maps `file` onto the file tools, one per action.

func (s *Server) directiveFile(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	action, _ := stmt.Flag("action")
	// A FILE STATEMENT NAMES ONE PATH, and a second word used to be dropped in
	// silence: `write s file /a /b --data hi` answered 200 having written /a alone,
	// which is the one shape the caller cannot detect. `read`, `rm` and `ls` are
	// refused in the parser (NoPositional), so the wording comes from there — one
	// function for both so the four verbs cannot describe one mistake differently.
	if len(stmt.Args) > 0 {
		extra := strings.Join(stmt.Args, " ")
		body := directive.FilePathIsSingular(stmt.Op, stmt.Key, extra)
		if stmt.Key != "" && (action == "write" || action == "replace") {
			body += "or one batch payload — `write <session> file <dir> --recursive --data '{\"a.txt\":\"hi\",\"sub/b.txt\":\"yo\"}'`"
		}
		return badRequest(stmt, body)
	}
	tool, capID, ok := fileToolForAction(action)
	if !ok {
		return badRequest(stmt, "file needs --action read|write|replace|stat|delete|rename|mkdir|urls|perm|link|fs|getwd, got "+quoteOrDash(action))
	}
	if slot, refused := s.refuseAction(ctx, stmt, capID); refused {
		return slot
	}
	// `--op sha256` IS NOT A stat: it reveals the CONTENT of a file one whole-file hash at
	// a time, so a session granted `file_fs` (which can empty or truncate a file) must not
	// get it without `file_read` as well. The pair is asked for in the same place the
	// capability was chosen, so the gate cannot be forgotten by a new op in the same group.
	if action == "fs" {
		if op, _ := stmt.Flag("op"); op == "sha256" {
			if slot, refused := s.refuseAction(ctx, stmt, capability.FileRead); refused {
				return slot
			}
		}
	}

	args := argsOf("session_id", stmt.Target)
	// --local-path IS THE OTHER END OF A TRANSFER, and without it `--mode file` was a
	// 500 "local_path required for file mode": the one operation a caller reaches for
	// when it wants bytes OFF a machine could not be spelled at all, so an agent with
	// files to move gave up on termcp and shelled out to base64. A missing argument the
	// caller can supply is its own refusal, not a server fault.
	if slot, bad := stringFlags(args, stmt, [2]string{"local-path", "local_path"}); bad {
		return slot
	}
	modeWord, _ := stmt.Flag("mode")
	localWord, _ := stmt.Flag("local-path")
	if localWord != "" && modeWord != "file" {
		if action == "write" {
			return badRequest(stmt,
				"`write --local-path` is DECLARED and REFUSED, not unknown: bytes going INTO a session come from `--data` "+
					"(text, hex:… for binary, or a pipeline `read a1f3 file /src | write b2c4 file /dst`). "+
					"`--local-path` only names where a download LANDS, on this machine.")
		}
		return badRequest(stmt,
			"`--local-path` names where a DOWNLOAD lands, so it goes with `--mode file`: "+
				"`read <session> file <path> --mode file --local-path <local path>`")
	}
	if modeWord == "file" && localWord == "" {
		return badRequest(stmt,
			"`--mode file` writes the bytes to a file on THIS machine, so it needs the name: "+
				"`read <session> file <path> --mode file --local-path copy.bin`. "+
				"Text without a destination is `--mode text` (or `--raw`), and bytes inline are `--mode hex`.")
	}
	if slot, bad := stringFlags(args, stmt,
		[2]string{"remote-path", "remote_path"},
		[2]string{"from-path", "from_path"},
		[2]string{"to-path", "to_path"},
		[2]string{"data", "data"},
		[2]string{"grep", "pattern"},
		[2]string{"name", "name"},
		[2]string{"glob", "glob"},
	); bad {
		return slot
	}
	// --mode is a STRING for read/write (text|hex|file) and a NUMBER for
	// `perm --op chmod` (decimal permission bits). Sending it as a string in both
	// cases is not a type error the handler can catch: chmod reads it with
	// getFloat64, which returns its default for anything that is not a number, so
	// the mode silently became 0 (---------- ) while the call reported success.
	// A file the caller then could not read looked like a permissions problem on
	// the target, not a lost argument here.
	if action == "perm" {
		if slot, bad := numericFlags(args, stmt, [2]string{"mode", "mode"}); bad {
			return slot
		}
	} else if slot, bad := stringFlags(args, stmt, [2]string{"mode", "mode"}); bad {
		return slot
	}
	// --encoding IS THE SAME FLAG THE CHANNEL READ USES, and on a file read it names the
	// interpretation of the file's bytes. It was declared for `read`, accepted on a file
	// read, and never passed on — so a caller who named an encoding was handed a
	// rendering of the bytes as if they were UTF-8, with no way to tell (issue #177: a
	// PowerShell log is UTF-16LE with a BOM by default).
	if slot, bad := stringFlags(args, stmt, [2]string{"encoding", "charset"}); bad {
		return slot
	}
	// --raw IS THE SAME FLAG THE CHANNEL READ USES, and on a file read it says the reply
	// is TEXT, not a value: no \n escaping (issue #248). It was declared for `read`, so
	// `read <session> file <path> --raw` parsed and was dropped, which is the one shape
	// this project refuses to ship — a flag accepted and ignored answers a different
	// question than the one asked.
	if boolFlag(stmt, "raw") {
		args["raw"] = true
	}
	if boolFlag(stmt, "lines") {
		args["lines"] = true
	}
	// A DIRECTORY READ'S CAPS AND A DIRECTORY WRITE'S SWITCHES (#340). Both are read by
	// the handlers, so they have to arrive: a flag that parses and is never passed on
	// answers a different question than the one asked.
	if slot, bad := numericFlags(args, stmt,
		[2]string{"depth", "depth"}, [2]string{"limit", "limit"},
		[2]string{"context", "context"}, [2]string{"grep-limit", "grep_limit"},
	); bad {
		return slot
	}
	if boolFlag(stmt, "recursive") {
		args["recursive"] = true
	}
	// --dry-run PREVIEWS THE DIRECTORY BATCH AND NOTHING ELSE. Without --recursive the
	// handler never reads it, so `write s file /x --data HELLO --dry-run` ANSWERED 200
	// AND WROTE THE FILE — a flag whose whole promise is "nothing happened" made the
	// mutation it was asked to preview (dogfood round 11). Refused by name instead.
	if boolFlag(stmt, "dry-run") && !boolFlag(stmt, "recursive") {
		return badRequest(stmt, "`--dry-run` previews the directory batch (`write <session> file <dir> "+
			"--recursive --data '{...}' --dry-run`), and a single-file write has nothing to preview: "+
			"it WOULD write. Nothing was written here. To check the line without running it use the "+
			"`term` tool's `dry_run: true` argument.")
	}
	if boolFlag(stmt, "dry-run") {
		args["dry_run"] = true
	}
	// --verify asks the far side to prove the write (#357 §1.4): the handler reads the
	// bytes back and compares their SHA256 to the one it just computed.
	if boolFlag(stmt, "verify") {
		args["verify"] = true
	}
	if slot, bad := stringFlags(args, stmt,
		[2]string{"target", "target"},
		[2]string{"link-path", "link_path"},
		[2]string{"existing-path", "existing_path"},
		[2]string{"new-path", "new_path"},
		[2]string{"old-text", "old_text"},
		[2]string{"new-text", "new_text"},
	); bad {
		return slot
	}
	if slot, bad := numericFlags(args, stmt,
		[2]string{"offset", "offset"},
		[2]string{"length", "length"},
		[2]string{"size", "size"},
		[2]string{"local-offset", "local_offset"},
		[2]string{"uid", "uid"},
		[2]string{"gid", "gid"},
		[2]string{"atime", "atime"},
		[2]string{"mtime", "mtime"},
		[2]string{"size", "size"},
	); bad {
		return slot
	}
	if action != "read" && action != "write" && action != "getwd" {
		// perm/link/fs each dispatch on their OWN action field (chmod, symlink,
		// realpath …), so the sub-action overwrites the verb that selected the
		// tool.
		//
		// A missing flag yields "", not nil — the previous `== nil` test therefore
		// never fired and the sub-action was silently empty, which is what made
		// these three reachable only as "action must be chmod, chown, or chtimes".
		//
		// THERE IS NO --action-verb FALLBACK HERE ANY MORE, and there never needed
		// to be: the parser refuses a flag the directive does not declare, so a call
		// carrying --action-verb died at parse time and this branch was unreachable.
		// It read as a supported spelling and was not one. The name is in the
		// directive's RetiredFlags now, so the refusal says what to write instead.
		switch action {
		case "perm", "link", "fs":
			sub, _ := stmt.Flag("op")
			if sub == "" {
				return badRequest(stmt, "file --action "+action+" needs the sub-action: --op "+fileSubActions(action))
			}
			args["action"] = sub
		}
	}

	res, fail := s.callTool(ctx, tool, args)
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	if held := reviewPendingFrom(res); held != nil {
		return held.slot(stmt.Path)
	}
	doc, ok := toolResultMap(res)
	if !ok {
		text := toolResultText(res)
		return envelope.Slot{Code: 200, Headers: map[string]string{"Path": stmt.Path}, Body: text}
	}
	// A DIRECTORY LISTING IS A TABLE, NOT A JSON BLOB (#340). The document shape is
	// right for a program and wrong for the caller that asked "what is in this
	// directory": eleven lines of `{"name":…,"size":…}` is the same information with
	// the columns unaligned, and it costs more tokens than the table it replaces.
	//
	// ONLY A DOCUMENT THAT CARRIES entries IS A LISTING. `get <session> file <dir>`
	// goes through file_stat, which answers is_dir without reading the directory —
	// and rendering that as a listing printed "(empty)" over a directory with
	// fourteen entries in it. A stat is a field list, so it is rendered as one.
	if isDir, _ := doc["is_dir"].(bool); isDir {
		if _, listed := doc["entries"]; listed {
			return generatedSlot(stmt, win, renderDirListing(doc))
		}
		// A STAT OF A DIRECTORY IS NOT A LISTING, and both wrong answers were worse
		// than this one: rendering it as a listing printed "(empty)" over a directory
		// with fourteen entries, and falling through printed the whole children array
		// as JSON. Name the directory, count what stat saw, and point at the verb that
		// lists it.
		n := 0
		if ch, ok := doc["children"].([]any); ok {
			n = len(ch)
		}
		path := getString(doc, "path", stmt.Key)
		body := path + "  (directory"
		if n > 0 {
			body += fmt.Sprintf(", %d entries", n)
		}
		body += ")\n"
		// THE FIELDS ARE REPLACED BY A SUMMARY, NOT THROWN AWAY (dogfood round 15 W4):
		// `help get` promises the pooled stat carries `use_host: true`, and this branch
		// renders the directory without the field list — so the one marker a caller
		// checks to know the answer came over a `use` connection vanished for
		// directories while a file stat still printed it.
		if v, _ := doc["use_host"].(bool); v {
			body += "use_host: true\n"
		}
		body += "`read " + stmt.Target + " file " + path + "` lists them\n"
		return generatedSlot(stmt, win, body)
	}
	if taskID := getString(doc, "task_id", ""); taskID != "" {
		// A TRANSFER IS A RECEIPT (202 Accepted). The transfer has started in the
		// background; the reply names the task id and tells the caller how to wait
		// for it. A watchdog of 30s can now move a 30 MB binary without being killed.
		v, err := s.tasks.Get(taskID)
		body := ""
		if err == nil {
			body = renderTask(v) + "\n`get task " + taskID + "` waits for it (the wait is the call's `timeout`)."
		} else {
			body = "started " + taskID + "\n`get task " + taskID + "` waits for it."
		}
		return envelope.Slot{
			Code: 202,
			Headers: map[string]string{
				"Path": stmt.Path, "Task": taskID, "Status": "running",
			},
			Body: body,
		}
	}
	return generatedSlot(stmt, win, compactDocument(doc))
}

// fileSubActions names the sub-actions of a multi-action file verb, for the
// error that has to teach the shape without a second call.

func fileSubActions(action string) string {
	switch action {
	case "perm":
		return "chmod|chown|chtimes"
	case "link":
		return "readlink|symlink|link"
	case "fs":
		return "truncate|realpath|statvfs"
	}
	return ""
}

// fileToolForAction maps a `file --action` onto the tool that implements it and
// the capability it needs.

func fileToolForAction(action string) (tool, capID string, ok bool) {
	switch action {
	case "read":
		return "file_read", capability.FileRead, true
	case "write":
		return "file_write", capability.FileWrite, true
	case "replace":
		return "file_replace", capability.FileWrite, true
	case "stat":
		return "file_stat", capability.FileStat, true
	case "delete":
		return "file_delete", capability.FileDelete, true
	case "rename":
		return "file_rename", capability.FileRename, true
	case "mkdir":
		return "file_mkdir", capability.FileMkdir, true
	case "urls":
		return "file_urls", capability.FileURLs, true
	case "perm":
		return "file_perm", capability.FilePerm, true
	case "link":
		return "file_link", capability.FileLink, true
	case "fs":
		return "file_fs", capability.FileFs, true
	case "getwd":
		return "file_getwd", capability.FileGetwd, true
	}
	return "", "", false
}

// directiveHost maps `host` onto the stored connection targets.

func (s *Server) directiveHost(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	action, rest := resolveAction(stmt, "list")
	if action == "get" {
		// Reading one entry needs no capability: it is the same information as the
		// listing, with the secrets redacted.
		name := strings.TrimSpace(stmt.Key)
		if name == "" && len(rest) > 0 {
			name = rest[0]
		}
		if name == "" {
			return badRequest(stmt, "get host needs a name: `get host <name>`")
		}
		res, fail := s.callTool(ctx, "ssh_config", map[string]any{"action": "get", "name": name})
		if fail != nil {
			return s.slotFromFailure(ctx, stmt, fail)
		}
		doc, _ := toolResultMap(res)
		return generatedSlot(stmt, win, compactDocument(doc))
	}
	capID, ok := profileCapability(action)
	if !ok {
		return badRequest(stmt, "host needs --action list|get|create|edit|copy|delete, got "+quoteOrDash(action))
	}
	if slot, refused := s.refuseAction(ctx, stmt, capID); refused {
		return slot
	}
	args := map[string]any{"action": action}
	if slot, bad := stringFlags(args, stmt,
		[2]string{"name", "name"},
	); bad {
		return slot
	}
	if _, ok := args["name"]; !ok && len(rest) > 0 {
		args["name"] = rest[0]
	}
	if slot, bad := stringFlags(args, stmt,
		[2]string{"host", "host"},
		[2]string{"user", "user"},
	); bad {
		return slot
	}
	if slot, bad := numericFlags(args, stmt, [2]string{"port", "port"}); bad {
		return slot
	}
	if slot, bad := stringFlags(args, stmt,
		[2]string{"password", "password"},
		[2]string{"private-key", "private_key"},
		[2]string{"key-passphrase", "key_passphrase"},
		[2]string{"known-hosts", "known_hosts"},
		[2]string{"proxy", "proxy"},
		[2]string{"description", "description"},
		[2]string{"default-shell", "default_shell"},
		[2]string{"default-mode", "default_mode"},
		[2]string{"jump-host", "jump_host"},
		[2]string{"jump-user", "jump_user"},
	); bad {
		return slot
	}
	if slot, bad := numericFlags(args, stmt,
		[2]string{"jump-port", "jump_port"},
		[2]string{"dial-timeout-seconds", "dial_timeout_seconds"},
	); bad {
		return slot
	}
	// A BASTION CARRIES ITS OWN CREDENTIAL. validateDialSpec requires one, and until
	// these flags existed every jump `create host` could express was refused — the
	// three jump flags above were reachable only in theory.
	if slot, bad := stringFlags(args, stmt,
		[2]string{"jump-password", "jump_password"},
		[2]string{"jump-private-key", "jump_private_key"},
		[2]string{"jump-key-passphrase", "jump_key_passphrase"},
	); bad {
		return slot
	}
	// COPY SPEAKS `--source`, THE HANDLER SPEAKS `source_name`/`target_name`.
	//
	// The directive used to forward `--source` verbatim and the handler read
	// `source_name`, so copy failed with "source_name and target_name are required"
	// no matter what the caller wrote — the two names never met. The rename happens
	// here, at the boundary between the two vocabularies, rather than in the handler:
	// the handler's argument names are part of the MCP tool's own schema and other
	// callers (the Web UI) already use them.
	if slot, bad := stringFlags(args, stmt,
		[2]string{"source", "source_name"},
	); bad {
		return slot
	}
	if _, ok := args["target_name"]; !ok {
		if v, ok := args["name"]; ok {
			args["target_name"] = v
		}
	}
	if boolFlag(stmt, "keyboard-interactive") {
		args["keyboard_interactive"] = true
	}
	if boolFlag(stmt, "trust-unknown-host") {
		args["trust_unknown_host"] = true
	}
	if boolFlag(stmt, "default-approval") {
		args["default_approval"] = true
	}
	res, fail := s.callTool(ctx, "ssh_config", args)
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	if held := reviewPendingFrom(res); held != nil {
		return held.slot(stmt.Path)
	}
	if action == "list" {
		// The profile listing is a set of names, one per line: copy-pasteable into
		// the next `pty`/`pipe`.
		//
		// THROUGH THE WINDOW, like every other generated reply. It used to build its own
		// slot, so `bytes_limit: 60` on a six-entry table answered 200 with the whole
		// thing: a parameter accepted and then not applied, which is the same failure as
		// a flag with no effect.
		return generatedSlot(stmt, win, listFromDoc(res, "ssh_configs", "name"))
	}
	doc, _ := toolResultMap(res)
	return generatedSlot(stmt, win, compactDocument(doc))
}

// profileCapability maps a profile action onto its capability.

func profileCapability(action string) (string, bool) {
	switch action {
	case "list":
		return capability.ProfileList, true
	case "create":
		return capability.ProfileCreate, true
	case "edit":
		return capability.ProfileEdit, true
	case "copy":
		return capability.ProfileCopy, true
	case "delete":
		return capability.ProfileDelete, true
	}
	return "", false
}

// directiveExtension maps `ext` onto the extension tool.

func (s *Server) directiveExtension(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	action, rest := resolveAction(stmt, "list")
	capID, ok := extensionCapability(action)
	if !ok {
		return badRequest(stmt, "ext needs --action list|get|create|update|set|delete|retry|restart|apply, got "+quoteOrDash(action))
	}
	if slot, refused := s.refuseAction(ctx, stmt, capID); refused {
		return slot
	}
	args := map[string]any{"action": action}
	if slot, bad := stringFlags(args, stmt,
		[2]string{"name", "name"},
	); bad {
		return slot
	}
	if _, ok := args["name"]; !ok && len(rest) > 0 {
		args["name"] = rest[0]
	}
	/* THE DOCUMENT AND ITS HOLES, AND NOTHING ELSE.
	   Every field an extension has is a key in config.toml, and the flags that used to
	   name them here are gone from the grammar (see the create/edit flag lists). What
	   remains is the pair that carries a document whole: --template (the bytes, or @path
	   to read them from) and --values (what fills its holes on this machine).

	   THE FIELD MAPPING WAS NOT WRONG, IT WAS THE WRONG WRITE. Each of these flags went
	   through ApplyArgs into the struct and back out through toml.Marshal, so the file
	   was rewritten from its values: a comment or a key order did not survive, and a key
	   this build does not model was one bad write from being deleted. An author keeps
	   notes in that file, so the only writer it can have is one that writes what it was
	   given. */
	if slot, bad := stringFlags(args, stmt, [2]string{"template", "template"}); bad {
		return slot
	}
	/* --old-text/--new-text EDIT ONE PLACE instead of sending the whole file back. The
	   same pair the file verbs take, with the same rule: the old text must appear exactly
	   once. It is the shorter way to change a line in a document you have already read,
	   and it saves through the store, so the document is validated and the reconciler is
	   told — which pointing the file verbs at the extension directory would not do. */
	var editedLine int
	oldText, hasOld := stmt.Flag("old-text")
	newText, hasNew := stmt.Flag("new-text")
	if hasOld || hasNew {
		if action != "update" {
			return badRequest(stmt, "--old-text/--new-text edit a stored document, so they go with `edit ext`, "+
				"not `"+action+"`")
		}
		if !hasOld {
			return badRequest(stmt, "--new-text needs --old-text: the pair names the place and what replaces it")
		}
		if _, lerr := s.extensions.Store().Load(stmt.Key); lerr != nil {
			return envelope.Slot{Code: 404, Headers: map[string]string{
				"Path": stmt.Path, "Error-Code": CodeExtensionNotFound},
				Body: "extension " + quoteOrDash(stmt.Key) + " not found"}
		}
		rep, err := s.editDocument(stmt.Key, oldText, newText)
		if err != nil {
			// THE REFUSALS COME FROM THE SHARED RULE, so their wording is the file verbs'
			// wording — it names what did not match or how many times it did. What this
			// door adds is the promise the other one cannot make so plainly: nothing was
			// stored. The document is edited in a buffer and saved only when the rule
			// holds, so a refused edit leaves the file exactly as it was.
			return badRequest(stmt, err.Error()+
				"\nNothing was changed: `get ext "+stmt.Key+" --template` returns the bytes, and what you "+
				"copy out of them matches exactly."+
				"\nExample: get ext "+stmt.Key+" --template   # the bytes; what you copy out of them matches exactly")
		}
		// THE ANSWER IS THE STORED TEMPLATE, exactly as `edit ext --template` answers, so
		// the two ways of changing a line are read back the same way. The line the edit
		// landed on is a header rather than a body prefix: the body has to stay the
		// document, or a caller that wanted to read the result back would have to strip a
		// sentence off it first.
		editedLine = rep.Line
		action = "get"
		args["action"] = "get"
	}
	/* --values fills the template's holes. It is the installation step, and the
	   one place a caller names what goes into the recipe. JSON, because a value is
	   a TOML value — a number, a list of host tables — not a word. */
	for _, flag := range []string{"values", "template"} {
		if v, ok := stmt.Flag(flag); ok && strings.HasPrefix(strings.TrimSpace(v), "@") {
			if bad := s.refuseLocalFile(); bad != nil {
				return s.slotFromFailure(ctx, stmt, failureFromResult(bad))
			}
		}
	}
	if err := setFlagJSONObject(args, stmt, "values", "values"); err != nil {
		return badRequest(stmt, err.Error())
	}
	/* --template IS VALUELESS ON A GET AND A DOCUMENT ON A CREATE, so it is read by the
	   action rather than by the flag. On `get` it selects the answer (the bytes on disk);
	   on `create`/`update` the value was already taken above by stringFlags. Passing it
	   here as a boolean is what lets one word mean the same door in both directions. */
	if action == "get" && boolFlag(stmt, "template") {
		args["template"] = true
	}
	res, fail := s.callTool(ctx, "extension", args)
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	if held := reviewPendingFrom(res); held != nil {
		return held.slot(stmt.Path)
	}
	if action == "apply" {
		// A REPORT, NOT A DOCUMENT. Every other branch here unpacks a map and renders it
		// through compactDocument; this reply is the prose paragraph plus the four lists,
		// and the map reader would find nothing to unpack in it and answer empty.
		return generatedSlot(stmt, win, toolResultText(res))
	}
	if action == "list" {
		if boolFlag(stmt, "json") {
			// THE TABLE IS FOR READING, AND ITS COLUMNS ARE NOT SPLITTABLE. The handle column
			// holds an address, which may itself contain a space (`<session> mcp:2`), so a
			// caller that parsed the tab-separated form with a regex was reading it wrong and
			// would sometimes cut a handle in half. This is the same reply as the tool's,
			// unchanged — the reason `--json` exists is that the shape was already right and
			// only the rendering stood between the caller and it.
			return envelope.Slot{Code: 200, Headers: map[string]string{"Path": stmt.Path}, Body: toolResultText(res)}
		}
		// The boot manifest: one extension per line, with its state and handle, so
		// a caller that lost its context gets its toolset back in one call. Capped like
		// the rest: a host with twenty installed extensions is a reply, not a receipt.
		//
		// --tools ADDS THE TOOL NAMES, which is what makes the manifest answer "which of
		// these publishes the tool I was told about" without one call per extension. It
		// starts the lazy ones, so it is opt-in: `ls ext` stays a cheap read.
		return generatedSlot(stmt, win, s.extensionListing(ctx, stmt, win, res, boolFlag(stmt, "all"), boolFlag(stmt, "tools")))
	}
	if action == "get" && boolFlag(stmt, "template") {
		// THE DOCUMENT IS NOT A DOCUMENT-SHAPED REPLY. Every other branch here renders a
		// map of fields through compactDocument, and TOML is not JSON: the map reader
		// found nothing to unpack and the answer came back empty with a 200. The bytes
		// are the answer, exactly as `--template` on create accepts them.
		//
		// NOT toolResultText: it joins blocks with "; " and unwraps a "{...}" envelope, and
		// a TOML document may legitimately begin with one. The first block is the document.
		doc := ""
		if len(res.Content) > 0 {
			doc = res.Content[0].Text
		}
		return generatedSlot(stmt, win, doc)
	}
	doc, _ := toolResultMap(res)
	slot := generatedSlot(stmt, win, compactDocument(extDocSummary(doc, "", boolFlag(stmt, "all"))))
	if editedLine > 0 {
		slot.Headers["Edited-Line"] = strconv.Itoa(editedLine)
	}
	return slot
}

// directiveExtensionUse is `open ext <name>`: the ask that starts an on-demand
// extension and hands back its handles (issue #183).
//
// It renders the same document `ext get` does — template plus runtime — because
// the caller that just started an extension needs both halves in one reply: the
// notes are the operating instructions, and the handles are what they are for.
// The handle is also a header, which is how `open` answers everywhere else.

func (s *Server) directiveExtensionUse(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	name := strings.TrimSpace(stmt.Key)
	if name == "" {
		return badRequest(stmt, "open ext needs a name: open ext <name> [--target <host>]")
	}
	target := ""
	if v, ok := stmt.Flag("target"); ok && strings.TrimSpace(v) != "" {
		target = strings.TrimSpace(v)
	}
	// WORDS THIS FORM CANNOT HONOR ARE REFUSED, NOT IGNORED.
	if stmt.Target != "" {
		return badRequest(stmt, "open ext names no session: the extension's connection belongs to the reconciler. "+
			"Write `open ext "+name+"` or `open ext "+name+" --target <host>`, and drive the handles it returns.")
	}
	if len(stmt.Args) > 0 {
		return badRequest(stmt, "open ext takes one name, got extra word "+quoteOrDash(stmt.Args[0]))
	}
	if slot, refused := s.refuseAction(ctx, stmt, capability.ExtGet); refused {
		return slot
	}
	args := map[string]any{"action": "use", "name": name}
	if target != "" {
		args["target"] = target
	}
	// --channel picks among a template's channels (issue #331). Absent means the
	// default one, which is what every request before this flag meant.
	if v, ok := stmt.Flag("channel"); ok && strings.TrimSpace(v) != "" {
		args["channel"] = strings.TrimSpace(v)
	}
	res, fail := s.callTool(ctx, "extension", args)
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	doc, _ := toolResultMap(res)
	// An extension whose template declares an endpoint is an MCP server, and termcp
	// speaks MCP natively (issue #271): mount it as a real peer and hand back the
	// peer's address, not a pipe channel. A caller that previously had to type the
	// handshake, then `tools/list`, then a hand-built `tools/call` frame and match
	// ids off a byte stream now types `call <peer> <tool> {…}` and reads text.
	//
	// The mount happens BEFORE the document is rendered, because the peer's address
	// is what the caller acts on and the template's notes say the same thing without
	// it: the summary drops the abstract half only when the concrete one is present.
	var peerHandle string
	var peerSlot envelope.Slot
	// The mount's own session id, kept so the declaration recorded with the
	// mount can be looked up again for the note below without re-deriving it
	// from the peer address.
	var peerSession string
	if sessID, _ := doc["session_id"].(string); sessID != "" {
		// AN ENDPOINT IS THE DEFAULT CHANNEL'S (issue #331), not the top-level url: a
		// template written as a [[channel]] list has none, and reading that empty field
		// hid its peer from the very reply that was supposed to hand its handle over.
		if ext, err := s.extensions.Store().Load(name); err == nil {
			if _, isEndpoint := ext.Endpoint(); isEndpoint {
				_, handle, slot, ok := s.mountExtPeer(ctx, ext, sessID, name)
				if ok && slot.Code >= 400 {
					return slot
				}
				peerHandle, peerSlot, peerSession = handle, slot, sessID
			}
		}
	}
	slot := generatedSlot(stmt, win, compactDocument(extDocSummary(doc, peerHandle, boolFlag(stmt, "all"))))
	// THE HANDLE IS THE NEWS, SO IT GETS THE FIRST LINE. It used to arrive only as a
	// header, with the body a single compacted document (allow/enabled/liveness/notes
	// run together) — a caller reading the body for "where do I type" found a JSON line
	// and an address buried in the notes. `createdBody` already answers the same moment
	// for a channel in two human lines; this is that shape for an extension.
	handle := shortHandle(doc)
	if peerHandle != "" {
		handle = peerHandle
	}
	if handle != "" {
		slot.Headers["Handle"] = handle
		slot.Body = "Handle: " + handle + "\n" + slot.Body
	}
	if peerHandle != "" {
		slot.Body = strings.TrimRight(slot.Body, "\n") + "\n" + extPeerNote(peerHandle)
		// The declaration, when there is one, belongs here: it changes what the
		// caller can type at this peer, so it has to arrive with the handle.
		if note := extTermcpNote(name, s.extTermcpOf(peerSession, name)); note != "" {
			slot.Body += note + "\n"
		}
		// The peer's own discovery text names the tools it advertises; the
		// extension document cannot, because it describes a template.
		if body := strings.TrimSpace(peerSlot.Body); body != "" {
			slot.Body += "\n" + body + "\n"
		}
	}
	return slot
}

// directiveExtensionRelease is `close ext <name> [<channel>]`: the caller giving an
// instance back (issue #183).
//
// It exists because the idle window is a backstop, not the plan. A caller that has
// finished with an MCP server or a prompt extension knows that a moment after the
// daemon could infer it, and saying so stops the process on the target now instead
// of ten minutes from now.

func (s *Server) directiveExtensionRelease(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	name := strings.TrimSpace(stmt.Key)
	if name == "" {
		return badRequest(stmt, "close ext needs a name: close ext <name> [--channel <shell_id>]")
	}
	if slot, refused := s.refuseAction(ctx, stmt, capability.ExtGet); refused {
		return slot
	}
	args := map[string]any{"action": "release", "name": name}
	// The channel id arrives in the key position after the name, or as --channel:
	// both are spellings of the same thing, and the second exists for a caller that
	// pasted a long id.
	handle := stmt.Target
	if v, ok := stmt.Flag("channel"); ok && v != "" {
		handle = v
	}
	if len(stmt.Args) > 0 && handle == "" {
		handle = stmt.Args[0]
	}
	if handle != "" {
		args["shell_id"] = handle
	}
	res, fail := s.callTool(ctx, "extension", args)
	if fail != nil {
		return s.slotFromFailure(ctx, stmt, fail)
	}
	// THE PEER GOES WITH THE INSTANCE. An endpoint extension's peer is this
	// package's, not the reconciler's, so releasing the instance has to close it
	// here or a closed extension would keep a live MCP session and a registry entry
	// (issue #271). Every instance of the name is released when no channel is named,
	// which is what the release itself just did.
	s.releaseExtPeers(name, handle)
	doc, _ := toolResultMap(res)
	return generatedSlot(stmt, win, compactDocument(doc))
}

// releaseExtPeers closes the peers mounted for one extension name, optionally
// narrowed to the instance a channel handle belongs to.
//
// THE SCAN IS A SNAPSHOT, AND THE CLOSES HAPPEN OUTSIDE IT. Range holds no lock,
// and closing a peer is a network operation — so the keys are collected first and
// the unmounting runs afterwards, one entry at a time.

func (s *Server) releaseExtPeers(name, handle string) {
	type doomed struct{ sessionID, name string }
	var list []doomed
	extPeers.Range(func(k, v any) bool {
		key, _ := k.(string)
		if !strings.HasSuffix(key, "\x00"+name) {
			return true
		}
		entry, _ := v.(*extPeerEntry)
		if entry == nil {
			return true
		}
		if handle != "" {
			h := entry.handle
			if h == nil || peerKey(h.sessionID, h.kind, h.index) != handle {
				return true
			}
		}
		sessionID, _, _ := strings.Cut(key, "\x00")
		list = append(list, doomed{sessionID: sessionID, name: name})
		return true
	})
	for _, d := range list {
		s.unmountExtPeer(d.sessionID, d.name)
		// `close ext` FORGETS THE ADDRESS TOO: the same word in the same command.
		forgetPeersOfExtension(d.name)
	}
}

// extensionCapability maps an extension action onto its capability.

func extensionCapability(action string) (string, bool) {
	switch action {
	case "list":
		return capability.ExtList, true
	case "get":
		return capability.ExtGet, true
	case "create":
		return capability.ExtCreate, true
	case "update":
		return capability.ExtUpdate, true
	case "set":
		return capability.ExtSet, true
	case "delete":
		return capability.ExtDelete, true
	case "retry", "restart", "apply":
		return capability.ExtRetry, true
	case "use":
		// Starting an extension is the way to reach it, so the capability that
		// already governs reaching it is the one that governs starting it. A
		// separate bit would be a second place to grant the same access.
		return capability.ExtGet, true
	}
	return "", false
}

func capabilityRefusal(capID string) string {
	return "this session's template does not grant " + capID + ".\n" + session.ExtensionAllowHint("<name>", capID)
}

// refuseAction applies a capability decision to a directive whose capability came
// from a flag.

func (s *Server) refuseAction(ctx context.Context, stmt directive.Statement, capID string) (envelope.Slot, bool) {
	if capID == "" {
		return envelope.Slot{}, false
	}
	sess := s.sessionForStatement(stmt)
	if sess == nil {
		return envelope.Slot{}, false
	}
	if sess.Restriction().Allows(capID) {
		return envelope.Slot{}, false
	}
	return envelope.Slot{
		Code: 403,
		Headers: map[string]string{
			"Path":       stmt.Path,
			"Error-Code": CodeForbidden,
		},
		Body: capabilityRefusal(capID),
	}, true
}

// unquoteWord strips one layer of matching shell quotes, so `'{"a":1}'` and
// `"{\"a\":1}"` both hand the same text to the JSON parser. An unquoted word is
// returned unchanged.
// unquoteWord removes one layer of the caller's own quoting.
//
// That is ALL it does, and the restraint is the point. It is tempting to unescape
// while it is here — inside double quotes a shell would read `\"` as `"` — but
// unescaping is EXPANSION, and this layer is forbidden from evaluating. The parser
// agrees: its Lit.Value for a double-quoted part is the raw bytes, backslashes
// included, because turning them back into the bytes they stand for is the
// interpreter's job (mvdan.cc/sh/v3/expand), which would also expand the `$` in a
// perfectly ordinary JSON body like `{"$schema":"..."}`.
//
// So a backslash is a byte here, exactly as it is everywhere else in a payload, and
// a caller whose frame needs quotes writes it the way the JSON grammar wants it.
// Single quotes have no escapes, which is the shell's rule as well and is why the
// single-quoted spelling is the safe one to recommend.

func unquoteWord(s string) string {
	if len(s) >= 2 {
		if (s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// directiveHelp prints the directive table, or one directive's syntax.

func (s *Server) directiveHelp(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	// `help --errors` WITH NO PAGE NAME IS THE SAME SILENT NO-OP: the index has no
	// failure half either, and answering it with the plain index reads as "the
	// failure notes are in here somewhere" (dogfood round 20).
	if len(stmt.Args) == 0 && boolFlag(stmt, "errors") {
		return envelope.Slot{Code: 400, Headers: map[string]string{
			"Path": stmt.Path, "Error-Code": "invalid_argument"},
			Body: "`--errors` only applies to `help best-practices` (also reachable as `help practice`): it appends " +
				"the failure each working shape replaces. The index has no failure half; drop the flag to read it."}
	}
	if len(stmt.Args) > 0 {
		// --errors BELONGS TO ONE PAGE. Accepting it everywhere meant `help run
		// --errors` returned the same page as `help run`: a flag that silently does
		// nothing is worse than one that says where it works, because the caller reads
		// the identical reply as "the failures are in here somewhere".
		if boolFlag(stmt, "errors") && !directive.TopicTakesFailures(stmt.Args[0]) {
			return envelope.Slot{Code: 400, Headers: map[string]string{
				"Path": stmt.Path, "Error-Code": "invalid_argument"},
				Body: "`--errors` only applies to `help best-practices` (also reachable as `help practice`): it appends the failure each working " +
					"shape replaces. `help " + stmt.Args[0] + "` has no failure half; drop the flag to read it."}
		}
		op, ok := directive.Lookup(stmt.Args[0])
		if !ok {
			// A TOPIC IS A WORD IN THE GRAMMAR TOO, AND THE FIRST ONE A NEW CALLER ASKS.
			//
			// `help ui` answered "unknown directive: ui" on an instance whose whole browser
			// surface — approvals, keychain, sharing, activity — an agent cannot see and
			// cannot otherwise describe. `help practice` failed the same way, and the two
			// are the pages a caller needs BEFORE it has a question the grammar can
			// index: what the person sees, and which shapes actually work.
			//
			// They are dispatched here, before the node and argument branches, so a topic
			// cannot be shadowed by a node that happens to share its name.
			// THE CAPABILITY LIST IS A PAGE TOO, and it is generated rather than written:
			// it is the table the gates consult (help_capability.go).
			// THE BUILD IS NOT GRAMMAR, SO IT IS ANSWERED BEFORE THE GRAMMAR BRANCHES: the
			// value belongs to this process, and a constant page would go stale the first
			// time a binary was rebuilt.
			if name := stmt.Args[0]; name == "version" || name == "about" {
				// THE ADDRESS IS PER-REQUEST, so the page is built where the request is
				// (dogfood round 12: nothing in the interface ever filled `<origin>` in).
				body := versionPage(s.version, s.originFor(ctx))
				capped, code, cut, total, totalLines := capGeneratedCounted(body, win)
				headers := map[string]string{"Path": stmt.Path}
				noteTruncated(headers, code, cut, total, totalLines, win)
				return envelope.Slot{Code: code, Headers: headers, Body: capped}
			}
			if name := stmt.Args[0]; name == "capability" || name == "capabilities" || name == "allow" {
				body := capabilityPage()
				capped, code, cut, total, totalLines := capGeneratedCounted(body, win)
				headers := map[string]string{"Path": stmt.Path}
				noteTruncated(headers, code, cut, total, totalLines, win)
				return envelope.Slot{Code: code, Headers: headers, Body: capped}
			}
			if page, ok := directive.TopicPage(stmt.Args[0], boolFlag(stmt, "errors")); ok {
				// A WORD THAT IS BOTH A TOPIC AND A NODE (`file`, `cdp`) ANSWERS BOTH: the
				// index lists it in the node column too, and that column promises "help <word>
				// lists the verbs that act on it" — the topic page answered alone, so a caller
				// sent there for the verbs had to open `read`, `write`, `get`, `create`, `rm`
				// one by one (dogfood round 14 W4). Derived from the usage lines exactly as
				// the node page derives them, so it cannot drift.
				if directive.IsNodeName(stmt.Args[0]) {
					if lines := usageLinesNaming(stmt.Args[0]); lines != "" {
						page = strings.TrimRight(page, "\n") + "\n\nThese verbs act on the " + stmt.Args[0] + " node:\n" + lines
					}
				}
				capped, code, cut, total, totalLines := capGeneratedCounted(page, win)
				headers := map[string]string{"Path": stmt.Path}
				noteTruncated(headers, code, cut, total, totalLines, win)
				return envelope.Slot{Code: code, Headers: headers, Body: capped}
			}
			// A NOUN IS NOT A VERB, BUT IT IS A WORD IN THE GRAMMAR.
			//
			// `help file` answered "unknown directive: file" — true, and useless to a
			// caller holding that word from `ls <session> file`. The tree's nouns
			// (file, host, session, channel, forward, peer) are how a caller thinks
			// about the surface, while help is indexed by verb, so the word that sends
			// them here is the one word this page could not answer.
			//
			// The answer is DERIVED from the usage lines, not tabulated: every line that
			// names the word is a page of it. A hand-kept map would drift the first time
			// a verb was added, which is the same reason the flag list is derived.
			// A WORD THAT APPEARS IN A USAGE LINE IS NOT THEREBY A NODE. `open <session>
			// --argv <cmd>` made `cmd` a node, so `help cmd` answered "cmd is a node, not a
			// verb" about the argument every caller passes. The set of nodes is the tree's
			// own vocabulary; the verbs on the page stay derived.
			if lines := usageLinesNaming(stmt.Args[0]); lines != "" && directive.IsNodeName(stmt.Args[0]) {
				// A NODE'S VERBS ARE NOT ALWAYS ITS WHOLE STORY. They are derived from the
				// usage lines, which is right; but a capability spelled as a flag on an
				// existing verb has no line to be derived from. `ext` has one — an extension
				// can be rebuilt — and this page listed five verbs, none of which said so,
				// which is how an agent ended up with no way to refresh one after a deploy.
				body := stmt.Args[0] + " is a node, not a verb. These act on it:\n" + lines
				// `session` IS A NODE AND A TOOL ARGUMENT (the one-shot shortcut's target).
				// The node page is right; omitting the argument half left the argument with no
				// reachable page at all, while its sibling `shell` had one.
				if decl, ok := termArgDeclFor(stmt.Args[0]); ok {
					body += "\n`" + decl.Name + "` is ALSO an argument of the `term` tool:\n" + decl.Desc + "\n"
				}
				if note, ok := directive.NodeNote(stmt.Args[0]); ok {
					body += "\n" + note + "\n"
				}
				// A KIND IS A CHILD, NOT A VERB, SO ITS PAGE IS NOT REACHABLE THIS WAY
				// ON ITS OWN. `forward`, `mcp`, `cdp` and `jrpc` are what `open` makes,
				// and each has a page that the usage lines cannot imply. They live in
				// kindDetails; reading it here means `help forward` answers with the 54
				// lines that say which flag belongs to which direction, instead of five
				// usage lines and nothing else.
				if page, ok := directive.KindDetail(stmt.Args[0]); ok {
					body += "\n" + page + "\n"
				}
				// A NODE'S FLAGS ARE ITS REAL SURFACE, AND THEY HAD NO WORD THAT REACHED
				// THEM. `hostDetail` and `extDetail` were written and left unreferenced, so
				// `help host --all` and `help ext --all` answered the short page twice while
				// the flag map — --target as egress, --paths narrowing the file capabilities,
				// `via` naming a second host — was in the binary and unreachable.
				if page, ok := directive.NodeDetail(stmt.Args[0]); ok && boolFlag(stmt, "all") {
					body += "\n" + page + "\n"
					body += "\n(--all answered this node's reference; without it this page is the verbs above.)"
				} else if page, ok := directive.NodeDetail(stmt.Args[0]); ok {
					// THE PRICE TRAVELS WITH THE POINTER: `help ext` is 5 KB and the full page
					// is 26 KB, so "--all exists" without a number is a decision made blind —
					// and a caller who re-issues blind hits the window again (dogfood round 19).
					full := body + "\n" + page + "\n" +
						"\n(--all answered this node's reference; without it this page is the verbs above.)"
					// THE WINDOW TRAVELS WITH THE PRICE (dogfood round 22): `help ext --all` at the
					// default window came back 206 with 17824 bytes withheld, so the price named a
					// call that did not deliver it. Naming both numbers makes the sentence
					// followable in one call — and round 23 found the mirror defect: a node page
					// that FITS the default window (host) still said the default window cuts it.
					if lines := strings.Count(full, "\n"); len(full) > defaultBytesLimit || lines > defaultLinesLimit {
						body += fmt.Sprintf("\nThe flags each action uses: `help %s --all` — the full page is %d bytes, and the default window cuts it: pass bytes_limit=%d and lines_limit=%d with it.\n",
							stmt.Args[0], len(full), len(full), lines)
					} else {
						body += fmt.Sprintf("\nThe flags each action uses: `help %s --all` — the full page is %d bytes (it fits the default window).\n",
							stmt.Args[0], len(full))
					}
				}
				return envelope.Slot{Code: 200, Headers: map[string]string{"Path": stmt.Path},
					Body: body}
			}
			// AN ARGUMENT IS A WORD IN THIS GRAMMAR TOO.
			//
			// The guide names `args`, `vars` and `secrets` in its first screen, so the next
			// thing a caller types is `help secrets` — which answered "unknown directive:
			// secrets" while the page already existed, in the argument table that the tool
			// schema and the generated docs are both rendered from. Deriving this page from
			// that table is the same rule the flag list follows: a hand-kept copy would
			// drift the first time an argument was added, and the one that matters most is
			// the one a caller reads BEFORE typing a credential.
			if decl, ok := termArgDeclFor(stmt.Args[0]); ok {
				body := decl.Name + " is an argument of the `term` tool, not a directive.\n\n" + decl.Desc + "\n"
				if decl.DocNote != "" {
					body += "\n" + decl.DocNote + "\n"
				}
				capped, code, cut, total, totalLines := capGeneratedCounted(body, win)
				headers := map[string]string{"Path": stmt.Path}
				noteTruncated(headers, code, cut, total, totalLines, win)
				return envelope.Slot{Code: code, Headers: headers, Body: capped}
			}
			// 400, NOT 404 — AND THE SAME 400 THE BARE WORD GETS.
			//
			// Typing the word directly answered 400 ("this line is malformed"), while
			// asking `help <word>` answered 404 ("this resource does not exist"). Same
			// body, same situation, two answers: a caller that branches on the status
			// concludes opposite things about the same missing verb depending on
			// whether it asked for help first. Nothing is a resource here; the caller
			// named a directive this build does not have, which is a bad request.
			//
			// THE SUGGESTION COMES FROM THE SAME PLACE, which is the point: `conect`
			// answered "Hint: did you mean connect?" while `help conect` — the line a
			// caller types exactly BECAUSE it is unsure of the spelling — answered
			// nothing but the word back. Asking the parser rather than growing a second
			// matcher here is what keeps the two answers from disagreeing later.
			headers := map[string]string{"Path": stmt.Path, "Error-Code": "unknown_directive"}
			if _, perr := directive.Parse(stmt.Args[0]); perr != nil {
				var derr *directive.Error
				if errors.As(perr, &derr) && derr.Hint != "" {
					headers["Hint"] = derr.Hint
				}
			}
			return envelope.Slot{Code: 400, Headers: headers,
				Body: "unknown directive: " + stmt.Args[0] +
					"\n(you asked help, which also answers nodes, tool arguments and topic pages — none of them is \"" +
					stmt.Args[0] + "\"; `help` alone lists them.)"}
		}
		body := op.Usage + "\n"
		// A WORD CAN BE BOTH A VERB AND A TOOL ARGUMENT. `run` is the verb AND the
		// one-line shortcut ({"run": …, "session": …}), which the schema names by the
		// same word — so `help run` answered only the DSL and the shortcut, the shape most
		// callers want, had no page reachable by the word they see in the schema.
		//
		// IT IS BUILT BEFORE THE PRICE IS QUOTED, because the price is for the page that
		// `--all` returns and this footer is part of that page: `help run` quoted 17119
		// bytes and `help run --all` at 17119 came back 206 with 164 bytes withheld —
		// those were this footer.
		footer := ""
		if decl, ok := termArgDeclFor(stmt.Args[0]); ok {
			// --all IS ONLY MENTIONED WHEN IT CHANGES THE PAGE (dogfood round 22). A verb
			// with no flag table returns one page either way, so "(--all for the whole
			// contract)" sent `help run` back for the page it already had — and at the
			// default window that second call returns the same cut reply.
			also := "."
			if directive.HasSummaries(stmt.Args[0]) {
				also = " (--all for the whole contract)."
			}
			footer = "\n`" + decl.Name + "` is ALSO an argument of the `term` tool:\n" + decl.Desc + "\n" +
				"`help " + decl.Name + "` is its own page" + also + "\n"
		}
		// THE FLAG LIST IS DERIVED, NOT WRITTEN. A verb with twenty-five flags cannot
		// spell them out in a usage line, and a hand-kept list drifts the moment one is
		// added — the check that each flag is documented somewhere then fails late and
		// vaguely. Printing the declared set makes the page true by construction.
		if flags := flagList(op); flags != "" {
			body += "\n" + flags + "\n"
		}
		// THE PAGE IS OPT-IN. `help read` was 10683 bytes with no smaller question to
		// ask, so a caller who wanted to know what `--grep` takes paid for the essay —
		// and the verbs with the longest pages are the ones with the most flags to ask
		// about. The summary answers "which flag does what" and names the page,
		// including its size, so spending it is a decision rather than a discovery.
		table := flagTable(op)
		// THE AIDE THE SUMMARY PRINTS IS PART OF THE PAGE --all RETURNS (dogfood round 16
		// W1): the table and the example were added ONLY on the summary branch, so for a
		// verb whose Detail is shorter than its flag table (`edit`) `help edit` quoted
		// "the full page is 1988 bytes: help edit --all" while the page in hand was 3158
		// and held the per-flag rows the quoted page had none of. The tail rides both.
		tail := ""
		if table != "" {
			tail = "\n" + table
			if example, ok := directive.SummaryExample(op.Name); ok {
				tail += "\n" + example + "\n"
			}
		}
		if table != "" && !boolFlag(stmt, "all") {
			// The page is what the template, the flag list, the detail and `tail` render
			// to — measured from the body BEFORE the table is appended, or the summary
			// quotes a price that includes itself.
			//
			// BOTH "+ 1"s ARE THE NEWLINES: the page is the template, a newline, the detail
			// and a final newline, and dropping either one quotes a price one byte off the
			// bill. The test only catches this when the reply under test is WHOLE — under the
			// default lines_limit it is cut, and then the quoted size and the delivered
			// body differ by the cut, which looks like the same off-by-one and is not.
			page := body + "\n" + op.Detail + "\n" + tail + footer
			pageSize := len(page)
			pageLines := strings.Count(page, "\n")
			// THE WINDOW IS PART OF THE INSTRUCTION (dogfood round 22), BUT ONLY WHEN IT
			// CUTS: the sentence quoted a call that came back 206 with the second half
			// withheld, so an agent following it believed it had read the whole contract.
			// Round 23 found the other half of the defect — `help host` (3568 bytes, 54
			// lines) carried "the default window cuts it" while fitting entirely inside
			// 8192/200. The window is named exactly when the default one would cut.
			if pageSize > defaultBytesLimit || pageLines > defaultLinesLimit {
				body += fmt.Sprintf("\nThe full page is %d bytes: `help %s --all`, which the default window cuts — pass bytes_limit=%d and lines_limit=%d with it.\n",
					pageSize, op.Name, pageSize, pageLines)
			} else {
				body += fmt.Sprintf("\nThe full page is %d bytes: `help %s --all` (it fits the default window).\n",
					pageSize, op.Name)
			}
			body += tail
		} else if op.Detail != "" {
			// The detail is a page, so it follows the one-line template instead of
			// replacing it: the template is what a caller scans, the page is what it
			// reads once it has decided to produce the thing.
			//
			// NO PRICE LINE HERE (dogfood round 21): the summary branch quotes `--all`
			// because the two pages DIFFER (the table is only in one of them). A verb
			// with no table has the same page either way, so a pointer added to it made
			// the default page 49 bytes BIGGER than the "full page" it quoted — every
			// number on the reply then disagreed with every other. What is left is the
			// cut itself, whose advice header names the window that delivers it whole.
			body += "\n" + op.Detail + "\n" + tail
			// --all ON A VERB WITH NO TABLE CHANGED NOTHING AND SAID NOTHING (dogfood
			// round 23): `help apply --all` returned the page it already had, so a caller
			// could not tell a no-op from a dropped flag. One line answers it.
			if table == "" && boolFlag(stmt, "all") {
				// --all HERE IS help's OWN FLAG, not the verb's: the rule that a verb with no
				// --all refuses the word is about the verb, so saying whose flag it is keeps
				// the reply from reading like an exception to it (dogfood round 24).
				//
				// IT SAYS "NO PER-FLAG TABLE", NOT "NO FLAG TABLE": the page above prints a
				// `Flags:` line whenever the verb declares any, and round 33 read the old
				// wording as contradicting the very line three rows up.
				// AND WHEN THE VERB ITSELF TAKES --all (`ls --all` widens a listing), the
				// note used to say the word changed nothing AT ALL — round 34 read that as
				// contradicting the `--all MEANS "THE WHOLE COLLECTION"` section right above
				// it. Naming whose --all it is settles which of the two the caller typed.
				if hasOpFlag(op, "all") {
					body += "\n(--all here is help's own flag: the page above is complete with it or without it. `" +
						op.Name + " --all` is the VERB's flag, and the page above describes what it does.)\n"
				} else {
					body += "\n(--all changed nothing here: it is help's own flag, and this verb has no per-flag table to unfold, so the page above — including the `Flags:` line of the verb's own flags — is the whole page with the flag or without it.)\n"
				}
			}
		}
		if footer != "" {
			body += footer
		}
		capped, code, cut, total, totalLines := capGeneratedCounted(body, win)
		headers := map[string]string{"Path": stmt.Path}
		noteTruncated(headers, code, cut, total, totalLines, win)
		return envelope.Slot{Code: code, Headers: headers, Body: capped}
	}
	var b strings.Builder
	for _, op := range directive.Ops() {
		b.WriteString(op.Usage)
		b.WriteByte('\n')
	}
	// HOW TO GET THE GUIDE BACK IS ON THE INDEX (dogfood round 13): the guide is printed
	// once, by a call with NO `cmd`, and a reader whose window clipped it had no page to
	// ask — `help guide` and `cmd: "{}"` are both unknown directives. The guide itself
	// is at its byte budget, so the sentence lives where a lost reader looks next.
	b.WriteString("\nCall term with no `cmd` to print the guide again; a `cmd` of `{}` is read as a " +
		"directive.\n")
	// THE REST SURFACE HAS A PAGE NOWHERE ELSE (dogfood round 14 M5): a caller asking
	// `help api` got `unknown directive: api`, and the routes were named one at a time on
	// five different pages while the one complete list (`GET /api.md`) was mentioned only on
	// `help ui` — the page a caller with no browser access never opens.
	b.WriteString("There is no `help api` page: the REST route table is `GET /api.md` " +
		"(`run ... curl -s <origin>/api.md`).\n")
	// THE PAGE LIST IS PART OF THE INDEX. `help <verb>` is discoverable by reading a
	// usage line; a topic page has no such line, so an index that lists only verbs is an
	// index of one of the two kinds of page this answers.
	b.WriteString("\ntopic pages — each answers a job, not a word:\n")
	// `help version` belongs in this block and not in directive's list: its body is this
	// process's build, so the page lives here, but a caller scanning the index reads one
	// column. The pad is computed from that column, not chosen.
	versionLine := "  help version"
	b.WriteString(versionLine + strings.Repeat(" ", 2+len("help ")+directive.TopicNameWidth()+2-len(versionLine)) +
		"which build this instance is serving\n")
	b.WriteString(directive.TopicList() + "\n")
	// THE NODE PAGES ARE PAGES TOO (dogfood round 12). `help channel` answers, and nothing
	// told a reader so: the index named the topic pages, and the node pages are the words
	// a caller actually holds (the ones printed in a refusal, in `ls`, in a column name).
	// The list is DERIVED from the directive package, so a node added there appears here
	// the day it exists rather than the day someone remembers this line.
	b.WriteString("\nnode pages — a node is not a verb; help <word> lists the verbs that act on it:\n")
	b.WriteString("  " + strings.Join(directive.NodeNames(), " ") + "\n")
	b.WriteString("  (help daemon | keychain | share | activity | clients | theme | language print the\n")
	b.WriteString("  same ui page too: each is a row of it, which `help ui` prints.)\n")
	capped, code, cut, total, totalLines := capGeneratedCounted(b.String(), win)
	headers := map[string]string{"Path": stmt.Path}
	noteTruncated(headers, code, cut, total, totalLines, win)
	return envelope.Slot{Code: code, Headers: headers, Body: capped}
}

// termGuide is the empty-call answer: where am I, what can I do, and what is here.
//
// A caller that has just been woken up knows nothing, so this call has to be legal,
// cheap, and dense — never an error. It is the first move of every recovery, and
// the recovery path must not depend on remembering anything.

func (s *Server) termGuide(ctx context.Context, win termArgs) termReply {
	var b strings.Builder

	b.WriteString("termcp — a shell-like DSL controlling hosts over SSH.\n")
	b.WriteString("Local (\"internal\", built in) and remote targets are treated identically.\n\n")

	// THE SHORTEST PATH COMES FIRST. This page used to open on the whole worldview —
	// six node kinds, two centres, nineteen verbs — which is the right reference and
	// the wrong first screen: a caller who only wants a shell and one command read
	// it, then asked "so what do I type first?". Three lines answer that before the
	// grammar arrives; everything below is for the second visit.
	b.WriteString("SHORTEST PATH — `run` does the whole loop, one call:\n")
	b.WriteString("  ls host                      what is there (local and ssh, in columns)\n")
	// STEP ONE HAS A NAME THE READER ALREADY HAS. `connect <host>` is a template, and the
	// one page a blank session reads gave no filled-in version of it anywhere: `ls host`
	// lists names, but a reader who has not called it yet has nothing to type. The local
	// machine is a built-in entry, so it is always the answer to "which name?" — and saying
	// so costs one parenthetical instead of one round trip.
	b.WriteString("  connect internal             opens a channel on THIS machine; answers its\n")
	b.WriteString("                               address (a1f3:1). `internal` is built in; --no-internal\n")
	b.WriteString("                               refuses it. `ls host` lists it with your profiles.\n")
	b.WriteString("  run a1f3:1 $1                types the line, presses Enter, reads what came back\n")
	// THE SHORT-CIRCUIT FORM, one line after the channel form so the two are read
	// together: most calls are one command whose only product is its output, and
	// connect + run + close both costs two extra turns and leaves an archive tile.
	b.WriteString("  run use:internal $1          or, with no session of yours: a pooled connection\n")
	b.WriteString("                               runs one command; the reply has its output and exit\n")
	b.WriteString("                               code — ONE session per host, in ls until you close it.\n")
	// THE ONE LINE THAT PREVENTS THE WHOLE CLASS OF `run` MISREADING: the bytes go to
	// whoever owns the channel's input, not to a queue. A caller that thinks it is
	// submitting a job reads an eaten command as a successful one.
	b.WriteString("                               But `run a1f3:1` types into the TERMINAL: whoever owns the input\n")
	b.WriteString("                               reads it (a program waiting for an answer TAKES your line).\n")
	// State the missing signal, then the practical reading: a pty reports bytes,
	// while pipe mode also reports process exit.
	b.WriteString("                               A terminal has no exit signal, so its reply is an\n")
	b.WriteString("                               output sample: read it as a screen, or use a pipe\n")
	b.WriteString("                               (--argv) for an observable exit.\n")
	b.WriteString("  args: [\"make && test\"]\n")
	// THE ONE-KEY SHORTCUT, named where the shortest path is named: a single shell line
	// is the most common request a caller has, and the DSL shape for it costs a
	// placeholder, an args array and a parse it did not ask for.
	b.WriteString("  {" + "\"run\": \"df -h\", \"session\": \"a1f3\"}       skips the DSL: one shell line,\n")
	b.WriteString("                               verbatim, no placeholders/flags (shell: <ch> for a\n")
	b.WriteString("                               live shell that keeps cd/env).\n")
	b.WriteString("  input/key/read are those steps separately, for a TUI or a long-running\n")
	b.WriteString("  command you watch between calls.\n")
	b.WriteString("  connect when the job is interactive; `run <host>` when it is one command.\n\n")
	b.WriteString("cmd = the DSL.  run = one shell line, verbatim (the {\"run\": \"...\"} shortcut)." + "\n")
	// THE TOOL'S OWN ARGUMENTS ARE A SURFACE TOO, AND NOTHING NAMED THE WAY IN. Each one
	// has a page — `help run`, `help session`, `help shell`, `help args` all answer — but a
	// caller that has only ever seen `cmd` in an example does not know to ask, and the
	// difference between `cmd` and `run` is the one mistake this tool costs a turn on.
	b.WriteString("An argument with no verb or node of the same name has a page of its own:\n")
	b.WriteString("  help shell | cmd | args | vars | secrets | encoding | timeout | dry_run" + "\n")
	b.WriteString("  help bytes_limit | lines_limit | total_bytes_limit | content | structured_content" + "\n")
	b.WriteString("  help on_bytes_overflow | on_lines_overflow | learn_mode — each answers with" + "\n")
	b.WriteString("  its default and its range." + "\n")
	b.WriteString("`help run` and `help session` answer the VERB and the NODE of those names. A" + "\n")
	b.WriteString("target's SHAPE has a page too: `help use` (the use:<host> form)." + "\n")
	// THE RULE A CALLER CANNOT DERIVE, because both halves look like `$` substitution:
	// a `$` written in cmd is termcp's reference (or the shell's), and a `$` written
	// INSIDE a value is a character the remote shell sees as typed.
	b.WriteString("Shell text reaches the shell as ONE value via args ($1, $2) or vars\n")
	b.WriteString("($NAME); a $ INSIDE a value is DATA, sent as typed, never substituted.\n")
	// THE OTHER HALF, AND THE ONE A READER CANNOT DERIVE (dogfood round 9 §6.5): a `$`
	// in cmd is a reference ONLY WHILE ITS OWN TABLE IS IN USE, so the same line means
	// two things depending on whether the caller passed a table at all.
	b.WriteString("In cmd a $ is a reference only while its own table holds something; with no\n")
	b.WriteString("table the word passes through as typed ($HOME) — `help args` has the rules.\n")
	b.WriteString("cmd supports &&, ||, ;, and &.\n")
	// State where each value flows: the server log records the DSL call, while the
	// remote process may echo its input into the channel transcript.
	b.WriteString("A credential goes in secrets, which records names only. cmd, args and vars are\n")
	b.WriteString("recorded verbatim in the server log, so a password in one of them is written\n")
	b.WriteString("down. The remote shell echoes what it runs — the channel is the other copy.\n")
	b.WriteString("  run a1f3:1 $1   args: [\"make && test\"]   one sh line, operators live\n")
	b.WriteString("  run a1f3:1 $1 && notify done             two cmd directives\n\n")

	// THE TREE IS THE GRAMMAR. Every statement is a verb plus the address of the
	// node it works on, so learning the tree teaches the whole surface: a caller who
	// knows `host -> session -> child` can read any usage line without being told
	// which word is a verb and which is a noun.
	b.WriteString("STRUCTURE — one tree, and every verb names the node it acts on:\n")
	b.WriteString("  host     a saved connection target. `ls host` shows them.\n")
	b.WriteString("  session  one SSH link. `connect <host>` makes one; `ls` lists live ones.\n")
	b.WriteString("  channel  one shell on that link, <session>:<index> (e.g. a1f3:1).\n")
	b.WriteString("           `open <session>` adds one; the mode follows ssh — --argv means\n")
	b.WriteString("           a command with no terminal, no --argv means a terminal.\n")
	b.WriteString("  file     <session|use:<host>> file <path> — read/write carry BYTES; get\n")
	b.WriteString("           metadata and upload/download URLs exist only for sessions.\n")
	b.WriteString("  forward  <session> forward <id>     — open/close/ls\n")
	b.WriteString("  peer     <session> mcp|cdp|jrpc <url> — open once, then call/read/close.\n")
	b.WriteString("           mcp peers: call <peer> <tool> runs tools, args:[{…}]\n")
	b.WriteString("           cdp peers: call <peer> speaks DevTools, frame in args\n")
	b.WriteString("           All reach the peer through that session's network.\n")
	b.WriteString("  Copy addresses from `ls`; `run use:<host> $1` or `read|write use:<host> file`" + "\n")
	b.WriteString("  needs no session of your own. While the pool's session runs, `ls` prints its row:" + "\n")
	b.WriteString("  the profile column is the host plus the \"no live channel\" note once its channels" + "\n")
	b.WriteString("  fold away; `get` prints `name: use:<host>` (several retained = the 400 naming ids).\n\n")

	// A TASK INDEX, BECAUSE A VERB LIST ANSWERS "WHAT CAN I TYPE" AND NOT "CAN IT DO MY
	// JOB". Driving the product with a task in hand — copy a file, read a page somebody
	// has open, talk to my own service — showed the same failure each time: the empty call
	// was read as "a shell over SSH", the task did not look like a shell command, and the
	// caller concluded the capability was absent while a page for it sat one call away.
	// Each line is a need and the door, and every door is a help page, so nothing here is a
	// claim the caller has to take on faith.
	b.WriteString("WHEN THE JOB IS NOT \"RUN A COMMAND\":\n")
	for _, row := range []struct{ need, door string }{
		{"move a file, or copy one onto THIS machine", "help file   (pipe, or --mode file --local-path)"},
		{"several files, or a whole directory", "help file   (--recursive --data '{…}')"},
		{"drive a browser you start (never the person's)", "help cdp    (open <s> cdp <debug-url>)"},
		{"call another MCP server, or use a skill", "ls ext, then open <s> mcp <url>"},
		{"your own JSON-RPC or websocket API", "open <s> jrpc <url>, then call"},
		{"reach a service on the far machine", "open <s> forward (local, remote, SOCKS)"},
		{"read a session that is already over", "ls --all, then read <s>:<n>"},
		{"a person must decide or type a password", "notify --level warn …  (help review)"},
		{"a long job you should not block on", "replies carry a task: get task <id>"},
		{"an extension is running but answering wrong", "restart ext <name>   (help restart)"},
		{"the same command line, often", "create alias <name> '<line>'"},
		{"know what any of these answers with", "help <page>  — every door above is one"},
	} {
		b.WriteString("  " + row.need + "\n      -> " + row.door + "\n")
	}
	b.WriteString("\n")

	// THE POINTER IS CONDITIONAL, and that is the fix a first-time caller asked for:
	// the guide used to open this section with "`ls ext` CAPABILITY HUB — start here",
	// so the loudest instruction in the whole reply led to "(no extensions installed)"
	// on an instance that has none. A recommendation that reads as "start here" has to
	// be true on the instance answering, and this function already looks up live state
	// (the `ls` block below), so it can look this up too.
	ext := s.directiveExtension(ctx, directive.Statement{Op: "ls", Kind: "ext", Target: "ext", Path: "ls ext"}, win)
	if ext.Code >= 200 && ext.Code < 300 && !strings.Contains(ext.Body, "no extensions") {
		b.WriteString("TWO CENTRES:\n")
		b.WriteString("  ls ext  CAPABILITY HUB — start here. Lists resident, capability-trimmed\n")
		// ITS LENGTH IS PART OF THE 8192-BYTE BUDGET: with an extension installed the\n		// guide was 8398 B and answered 206 over its own first page (measured with\n		// the extension fixture). The event boundary stayed (it is the one place\n		// saying `term` cannot subscribe) and the repetition of `help events` went.\n		b.WriteString("          extensions: mcp servers, skills (SFTP), prompts; notes in one are\n")
		b.WriteString("          its operating manual. EVENTS are MCP-endpoint-only.\n")
		b.WriteString("  ls      SSH STATE & LIFECYCLE — every link, channel, forward and peer.\n")
		b.WriteString("          learn_mode:true names the verbs that take those addresses.\n\n")
	} else {
		b.WriteString("WHERE TO LOOK:\n")
		b.WriteString("  ls host  every saved connection target.\n")
		b.WriteString("  ls       SSH STATE & LIFECYCLE — every link, channel, forward and peer.\n")
		b.WriteString("           learn_mode:true names the verbs that take those addresses.\n")
		b.WriteString("  ls ext   extensions (mcp servers, skills, prompts). None are installed\n")
		b.WriteString("           yet. When a multi-step job repeats, add one: `create ext` or\n")
		b.WriteString("           `open <session> mcp <url>` wraps it in a named tool call.\n\n")
	}

	// THE VERB LIST IS NAMES, NOT SHAPES, BECAUSE `help` ALREADY PRINTS THE SHAPES.
	// Printing all nineteen usage lines here duplicated 1.3 KB of that page on the one
	// reply every cold session pays for — and a caller that has this list is one call from
	// the shapes, while a caller that has neither is guessing. What has to be here is
	// WHICH verbs exist; the shape is `help <verb>`, or learn_mode:true on any call.
	// THE CORE VERBS CARRY THEIR SHAPE, AND THE REST ARE ONE CALL AWAY — a decision this
	// file's tests pin, with the measurement behind it: printing all of them once cost
	// 1.2 KB on every wake-up for capability the caller has no use for at that moment.
	// What the reply must not do is under-report the vocabulary, so the count is printed
	// beside the pointer (`help` prints all of them, with shapes).
	b.WriteString("ACTIONS (the ones to start with; help prints all " + strconv.Itoa(len(directive.Ops())) + "):\n")
	for _, op := range directive.Ops() {
		if !op.Core {
			continue
		}
		b.WriteString("  " + op.Usage + "\n")
	}
	// NOT "then wait": notify has no acknowledgement, so a caller that reads "then
	// wait" blocks on an answer that never comes (dogfood round 10).
	b.WriteString("  notify <text>           reach a human before sudo/password/choice; it does NOT wait" + "\n")
	b.WriteString("                          for an answer (no ack) — ask in your reply too (help notify)" + "\n\n")

	b.WriteString("`help <verb>` is a page.\n")
	// THE TWO PAGES A NEW CALLER NEEDS AND CANNOT GUESS: the human's surface, and the
	// shapes that work. Both are on-demand, so naming them costs this line and nothing
	// per turn — while a caller that never learns they exist describes the browser half
	// of this instance by inference, or not at all.
	b.WriteString("`help ui` — what a person sees in the browser, and which of it is human-only.\n")
	b.WriteString("`help reply` — what a status code or header means; `help review` — a call a person decides;\n")
	b.WriteString("`help events` — extension events, and what a term-only surface cannot call.\n")
	b.WriteString("`help best-practices` — the shapes that work; `--errors` adds the counted\n")
	b.WriteString("                  failures behind each rule.\n")
	// Live state: ps listing
	// THE STATE IS NOT THE CALLER'S WINDOW: `learn_mode` attaches `ls`'s own teaching
	// block to the listing (nine usage lines), and the guide then counted them as
	// "11 more line(s) of this instance's `ls` did not fit" while a plain `ls` has two
	// (dogfood round 15 W5). The block below is a READING of the state, so it is built
	// with a window that carries no learn_mode: what it prints must be what the `ls` it
	// tells the caller to call returns.
	lsWin := win
	lsWin.LearnMode = false
	ps := s.directivePS(ctx, directive.Statement{Op: "ls", Path: "ls"}, lsWin)
	b.WriteString("\nrunning now (from ls):\n")
	if strings.TrimSpace(ps.Body) == "" {
		b.WriteString("  (nothing — `connect internal` opens a local shell; `ls host` shows targets)\n")
	} else {
		// THIS BLOCK IS BOUNDED BECAUSE IT IS THE ONE PART OF THE PAGE WHOSE LENGTH IS
		// NOT A CONSTANT. `ls` output grows with the instance — every channel, every
		// fold notice — and the guide is priced at the default window, so an unbounded
		// block ends with the empty call answering 206 over its own first page (dogfood
		// round 9: one finished session, +76 bytes, 8250 total). Fixed budget, cut on a
		// line boundary, the rest is one `ls` away.
		// The value leaves ~110 bytes of slack under the 8192-byte window for a head
		// that grows (measured: 8082 worst case with 12 sessions, 8032 with extensions).
		const stateBudget = 128
		lines := strings.Split(strings.TrimRight(ps.Body, "\n"), "\n")
		used := 0
		more := 0
		for i, line := range lines {
			if used+len(line)+3 > stateBudget {
				more = len(lines) - i
				break
			}
			used += len(line) + 3
			b.WriteString("  " + line + "\n")
		}
		if more > 0 {
			b.WriteString(fmt.Sprintf("  … %d more line(s) of this instance's `ls` did not fit: call `ls`\n", more))
		}
	}
	body, code, cut, total, totalLines := capGeneratedCounted(b.String(), win)
	headers := map[string]string{}
	noteTruncated(headers, code, cut, total, totalLines, win)
	return termReply{win: win, slots: []envelope.Slot{{Code: code, Headers: headers, Body: body}}}
}

// usageLinesNaming returns every usage line that names word as a word, or "".
//
// Matching is on WORD BOUNDARIES: `help session` must not match `sessions`, and a
// noun that happens to be a substring of another verb's argument (`host` inside
// `--host`) is not what the caller typed. A line that names the word twice is still
// printed once — the caller wants the verbs, not the count.

func setFlagString(args map[string]any, stmt directive.Statement, flag, arg string) (string, error) {
	switch stmt.FlagState(flag) {
	case directive.FlagAbsent:
		return "", nil
	case directive.FlagNoValue:
		return flag, fmt.Errorf("needs a value")
	}
	v, _ := stmt.Flag(flag)
	args[arg] = v
	return "", nil
}

// stringFlags fills every listed string flag, refusing the first one written without
// a value.
//
// Same shape as numericFlags and for the same reason: 38 call sites cannot each
// decide for themselves what `--remote-path` with nothing after it means.

func stringFlags(args map[string]any, stmt directive.Statement, pairs ...[2]string) (envelope.Slot, bool) {
	for _, p := range pairs {
		name, err := setFlagString(args, stmt, p[0], p[1])
		if err != nil {
			return missingFlagValueProblem(stmt, name, err), true
		}
	}
	return envelope.Slot{}, false
}

// missingFlagValueProblem renders the 400 for a flag written without a value.
//
// It is a distinct error code from "required", because they are distinct mistakes:
// the caller who wrote `--remote-path` meant to give one and lost it to a quoting or
// line-continuation slip, while the caller who wrote nothing has not tried yet.

func missingFlagValueProblem(stmt directive.Statement, flag string, err error) envelope.Slot {
	return envelope.Slot{
		Code: 400,
		Headers: map[string]string{
			"Path":       stmt.Path,
			"Error-Code": "flag_needs_value",
		},
		Body: "--" + flag + " " + err.Error() + "; write --" + flag + " <value>, or --" + flag + "='' for an explicit empty one",
	}
}

// numericFlags fills every listed numeric flag, stopping at the first one that does
// not parse.
//
// It returns (slot, true) when the statement must be refused: the alternative —
// letting each call site ignore the error — is how `--port abc` became port 0 and a
// successful reply. Every numeric flag a directive forwards goes through here, so
// "a typo is a 400" is one rule instead of seventeen opportunities to forget it.

func numericFlags(args map[string]any, stmt directive.Statement, pairs ...[2]string) (envelope.Slot, bool) {
	for _, p := range pairs {
		name, err := setFlagNumber(args, stmt, p[0], p[1])
		if err != nil {
			return numericFlagProblem(stmt, name, err), true
		}
	}
	return envelope.Slot{}, false
}

// setFlagNumber copies a numeric flag into a handler argument, reporting a value
// that is not a number instead of substituting one.
//
// It returns the flag name so the caller's 400 can say which word was wrong. The
// old version wrote flagNumber(v) — which used to be 0 on a parse failure — straight
// into the map, so `--port abc`, `--uid abc`, `--offset abc` all became 0 and then a
// handler default, and the reply said the operation succeeded.

func setFlagNumber(args map[string]any, stmt directive.Statement, flag, arg string) (string, error) {
	switch stmt.FlagState(flag) {
	case directive.FlagAbsent:
		return "", nil
	case directive.FlagNoValue:
		return flag, fmt.Errorf("needs a value")
	}
	v, _ := stmt.Flag(flag)
	n, err := flagNumber(v)
	if err != nil {
		return flag, err
	}
	args[arg] = n
	return "", nil
}

// setFlagJSONObject copies a flag written as a JSON object into a handler's map
// argument (--headers). An HTTP template's headers are a map with caller-chosen
// keys, which neither a comma list nor an argv can express.
//
// THE VALUE IS READ AS DATA: a `@path` names a file (see jsonFlagValue), and the
// literal form is refused by the parser before this runs.

func setFlagJSONObject(args map[string]any, stmt directive.Statement, flag, arg string) error {
	v, ok := stmt.Flag(flag)
	if !ok || strings.TrimSpace(v) == "" {
		return nil
	}
	v, err := jsonFlagValue(v)
	if err != nil {
		return fmt.Errorf("--%s: %w", flag, err)
	}
	var out map[string]any
	if jerr := json.Unmarshal([]byte(v), &out); jerr != nil {
		return fmt.Errorf("--%s must be a JSON object, e.g. --%s $F with vars:{\"F\":{\"X-Api-Key\":\"...\"}}, "+
			"or --%s @/tmp/v.json (got %d bytes)", flag, flag, flag, len(v))
	}
	args[arg] = out
	return nil
}

// resolveAction reads the action the dispatcher put on the statement, and returns
// whatever positional words are left over.
//
// IT USED TO GUESS. Two spellings existed — `profile create demo` (action as the
// first positional word) and `profile demo --action edit` (action as a flag) — so
// "which word is the name" depended on which spelling was used, and the old code
// hardcoded one of them. The dispatcher now derives the action from the resource
// tree rather than from the caller's word order, so there is nothing left to guess:
// the action is always a flag, always set, and the words that remain are data.

func resolveAction(stmt directive.Statement, fallback string) (action string, rest []string) {
	if v, ok := stmt.Flag("action"); ok && v != "" {
		return v, stmt.Args
	}
	return fallback, stmt.Args
}

// flagList renders a verb's declared flags, marking the ones that take no value.
//
// It reads the SAME table the parser reads, so a flag that appears here is a flag
// that parses: there is no second list to keep in step.
