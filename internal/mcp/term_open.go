package mcp

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/open-mcp-ai/termcp/mcp"

	"github.com/open-mcp-ai/termcp/internal/capability"
	"github.com/open-mcp-ai/termcp/internal/transcript"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// pipe and pty — the two primitives, as directives.
//
// The mode is the directive, not a parameter: there is no `--mode` flag, no
// default, no `open`. The reason is that the difference is a TTY, and a TTY
// cannot be added after the fact. Choosing wrong is unfixable: a channel that
// should have been a pty and was made a pipe can never run a TUI or a password
// prompt, and one that should have been a pipe and was made a pty has echo and
// control sequences permanently mixed into its read cursor. Making the caller say
// which one it means is the only honest option.
//
// One primitive covers both cases the old surface split in two: a target that is
// an ENTRY starts a connection plus its first channel, and a target that is a
// SESSION HANDLE adds a channel to the connection that already exists. That is
// exactly what session_start and shell_open did; this does not change the
// behaviour, it changes how you ask for it.

// directiveOpen implements `pipe <target>` and `pty <target>`.
func (s *Server) directiveOpen(ctx context.Context, stmt directive.Statement, win termArgs, pty bool) []envelope.Slot {
	mode := "pipe"
	if pty {
		mode = "pty"
	}
	if stmt.Target == "internal" && s.NoInternal {
		return []envelope.Slot{{Code: 409, Headers: map[string]string{"Path": stmt.Path, "Error-Code": CodeConflict},
			Body: "the internal profile is disabled on this instance (it was started with --no-internal)"}}
	}
	// CONNECT ALWAYS STARTS A NEW LINK; OPEN MAY REUSE ONE (issue #247).
	//
	// `connect` was distinguished from `open` by whether its target resolved to a live
	// session: unresolvable meant "this is a profile, start one". That test breaks the
	// moment a session can be addressed BY NAME, because the second `connect internal`
	// then resolves to the first session called "internal" and silently adds a channel
	// to a connection somebody else owns — a different connection than the caller asked
	// for, reported as success. The verb says which it means, so the verb decides.
	capID := capability.SessionStart
	if stmt.Op == "open" {
		capID = capability.ShellOpen
		if _, bad := s.requireSession(stmt.Target); bad != nil {
			// The target is not an existing session, so this call creates one.
			capID = capability.SessionStart
		}
	}
	if slot, refused := s.refuseAction(ctx, stmt, capID); refused {
		return []envelope.Slot{slot}
	}

	argv, _ := stmt.Flag("argv")
	args := argsOf("mode", mode)
	if argv != "" {
		cmd, argvParts, err := directive.SplitArgv(argv)
		if err != nil {
			usage := ""
			if op, ok := directive.Lookup(stmt.Op); ok {
				usage = "\n" + op.Usage
			}
			return []envelope.Slot{badRequest(stmt, err.Error()+usage)}
		}
		if cmd == "" {
			return []envelope.Slot{badRequest(stmt, "--argv needs a command, e.g. pipe internal --argv sleep 5")}
		}
		args["command"] = cmd
		if len(argvParts) > 0 {
			list := make([]any, 0, len(argvParts))
			for _, p := range argvParts {
				list = append(list, p)
			}
			args["args"] = list
		}
	}
	if name, ok := stmt.Flag("name"); ok {
		// AN EMPTY LABEL IS NOT A LABEL, and accepting it would be the silent kind of
		// help: a caller that computed a name and got "" opens an unnamed channel and
		// believes it is labelled (issue #188). Leaving the flag off is how a caller says
		// "no label".
		if strings.TrimSpace(name) == "" {
			return []envelope.Slot{badRequest(stmt,
				"`--name` was given an empty value. A channel either has a label or it does not — "+
					"pass a name, or leave the flag off.")}
		}
		args["name"] = name
	}
	if onExit, ok := stmt.Flag("on-exit"); ok {
		args["on_exit"] = onExit
	}
	// KEYBOARD-INTERACTIVE RIDES `connect` ONLY, and the TABLE enforces it: `open` does
	// not declare these flags, so `open <session> --auth` is refused by the parser with
	// the list of what it does take. That is the right layer — a handler check here
	// would be a second copy of a declaration, and the copy is the one that drifts.
	//
	// WHETHER A HOST ASKS IS NOT A FLAG. The question arrives during the handshake, so
	// "ask me" is a property of the profile (keyboard_interactive = true); what is left
	// for the call is the answer, when the caller already holds it.
	if answer, ok := stmt.Flag("answer"); ok {
		args["answer"] = answer
	}
	if size, ok := stmt.Flag("size"); ok {
		rows, cols := parseSize(size)
		if rows > 0 {
			args["rows"] = float64(rows)
		}
		if cols > 0 {
			args["cols"] = float64(cols)
		}
	}
	// --rows AND --cols ARE THE SAME SIZE, SAID SEPARATELY, and they were declared
	// without being read: `connect internal --cols 20` answered 200 and the terminal
	// stayed 80 wide, so a caller who set the geometry was talking to a screen that
	// wrapped somewhere else. Only `--size` was wired up, and only because the same
	// line served `open`. Two spellings of one thing must both work, or one of them
	// must go: the flag is the contract.
	if v, ok := stmt.Flag("rows"); ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			args["rows"] = float64(n)
		}
	}
	if v, ok := stmt.Flag("cols"); ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			args["cols"] = float64(n)
		}
	}

	// An existing session takes a new channel on its connection; anything else
	// starts a connection. The distinction is the caller's target, not a flag.
	var res *mcp.CallToolResult
	var fail *toolFailure
	if capID == capability.SessionStart {
		// `connect use:<host>` IS THE SAME HOST AS `<host>`, and it used to be a 500:
		// every other verb resolves the locator through parseUseHost, and this one handed
		// the raw string to the profile store, which rejected the colon in a name. A
		// caller that learned `use:` in `run use:<host>` types it here too, and the
		// interface's job is to accept the spelling it taught.
		name := stmt.Target
		if host, ok := s.parseUseHost(name); ok && host != name {
			name = host
		}
		args["ssh_config"] = name
		res, fail = s.callTool(ctx, "session_start", args)
	} else {
		args["session_id"] = stmt.Target
		res, fail = s.callTool(ctx, "shell_open", args)
	}
	if fail != nil {
		return []envelope.Slot{s.slotFromFailure(ctx, stmt, fail)}
	}
	doc, ok := toolResultMap(res)
	if !ok {
		return []envelope.Slot{s.slotFromFailure(ctx, stmt, &toolFailure{code: CodeOperationFailed, msg: toolResultText(res)})}
	}
	// A CONNECT THAT CAME BACK WITH A QUESTION INSTEAD OF A SHELL is neither the
	// 200 below nor an error: there is no handle yet, and the caller's next move is
	// to answer. It gets its own receipt for that reason — printing the empty handle
	// a missing shell_id would produce is the one answer that teaches nothing.
	if body, pending := authPendingBody(doc); pending {
		return []envelope.Slot{{Code: 202, Headers: map[string]string{"Path": stmt.Path}, Body: body}}
	}
	headers := map[string]string{"Path": stmt.Path}
	// The handle is NEWS here — the whole reason this call exists — so it is the
	// one reply that always carries it.
	handle := shortHandle(doc)
	headers["Handle"] = handle
	// A PTY SHELL EXISTS BEFORE IT IS READY, AND TYPING INTO IT BEFORE THEN IS LOST
	// (issue #156). The handle is created as soon as the process is; the line editor
	// inside it — PSReadLine, readline, zle — is still starting up, and input that
	// arrives before it takes over the terminal is DISCARDED rather than buffered.
	// Nothing reports that: `run` answers 200 and the command simply never happens, on
	// every channel of that session, forever.
	//
	// So a pty open waits for the shell to speak before answering, and the wait is a bound
	// rather than a claim: a shell that never prints anything (an empty PS1) is handed
	// over when the budget runs out, because a silent shell is not a broken one.
	//
	// WAITING FOR THE SHELL TO GO QUIET WAS TRIED AND REJECTED. It reads like the better
	// signal — a shell that has stopped talking has finished its startup files — and it
	// is not: measured on a themed PowerShell, startup pauses for longer than any quiet
	// threshold short enough to afford (a second wait after the open returned still found
	// the shell talking, 505ms later), while every open paid 1.8s instead of 0.1s. It made
	// the terminal slower for everyone and left the same gap, so the honest state is that
	// this is a heuristic with a ceiling — see issue #162, S1, which is the part a human
	// has to decide: the only reliable readiness probe is a round trip, and a round trip
	// writes a line into the caller's transcript.
	//
	// PIPE opens do not wait: their bytes go into the process's own stdin, which the OS
	// buffers, and `--argv sleep 30` prints nothing for thirty seconds by design.
	if mode == "pty" {
		s.awaitShellReady(ctx, handle, shellReadyBudget)
	}
	return []envelope.Slot{{Code: 200, Headers: headers, Body: createdBody(doc, mode)}}
}

// shellReadyBudget bounds how long an open waits for the shell to say something.
//
// Generous enough for a profile that draws a prompt (a themed PowerShell on a cold
// machine is the slow case observed), short enough that a caller notices nothing when the
// shell is silent.
//
// A VAR RATHER THAN A CONST, because the tests shorten it. The wait's result is one the
// caller ignores — `open` hands over the handle whether or not the shell spoke, and a
// shell too slow to answer inside the budget is still the caller's shell — so no test
// needs the real three seconds to prove anything. It was paying them once per open that
// never speaks, which came to 87s of this package's 240s runtime. The default is what
// ships; only the suite changes it.
var shellReadyBudget = 3 * time.Second

// awaitShellReady waits until the channel has produced its first byte, or the budget runs
// out. It returns whether the shell spoke, which the caller currently ignores: the handle
// is worth handing over either way, and a shell too slow to answer inside the budget is
// still the caller's shell.
func (s *Server) awaitShellReady(ctx context.Context, handle string, budget time.Duration) bool {
	src, err := transcript.Resolve(s.sessMgr, s.msgMgr, handle)
	if err != nil || src.Live == nil {
		return false
	}
	deadline := time.Now().Add(budget)
	for {
		// THE WAKE IS TAKEN BEFORE THE LOOK, or a chunk landing between them would be
		// waited out until the budget expired (buffer.Wake states the ordering rule).
		wake := src.Live.OutputChanges()
		// THE SOURCE'S LENGTH, so the wait sees the byte as soon as the RECORD does.
		// The buffer is a cache of the log; the length it reports here is the larger of
		// the two, so a wake from the cache cannot arrive before the RECORD has the byte
		// shell_output.go writes the log first, and the log is what Content-Range counts.
		if n, err := src.Len(); err == nil && n > 0 {
			return true
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return false
		}
		// THE SHELL SAYS SO ITSELF, rather than being asked every 10ms: its output buffer
		// closes a channel on every write (buffer.Wake), which is the signal the wait
		// wants and the one `read`'s cursor already uses. The previous version polled a
		// counter instead, on the reasoning that a blocking read would need a registered
		// reader cursor — true of ReadTerminalStream, but a wake channel is not a reader
		// and costs no state.
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Until(deadline)):
			return false
		case <-wake:
		}
	}
}

// createdBody renders the two facts a caller needs about a new channel: its
// handle and whether stdout/stderr are separable. The latter is news for a pipe
// and false for a pty, so it is stated once, here, instead of being learned by
// reading a stream that never separates them.
func createdBody(doc map[string]any, mode string) string {
	handle := shortHandle(doc)
	// THE HANDLE IS TWO ADDRESSES IN ONE WORD, and the first reply is where that has
	// to be said: `a1f3:1` looks like one opaque id, so a caller carries it into
	// every command — until a verb wants the session (`rm` deletes a session, not a
	// channel) and answers "that is a channel". Spelling the parts once, here, is
	// what makes the difference visible at the moment the word is new.
	split := ""
	if i := strings.LastIndex(handle, ":"); i > 0 {
		split = fmt.Sprintf(" (session %s, channel %s)", handle[:i], handle[i+1:])
	}
	// THE LABEL IS PRINTED NEXT TO THE ADDRESS IT LABELS, and only when the caller chose
	// one. A caller that asked for a name gets to see that the server took it, and one
	// that did not gets the reply it always got — an empty column teaches nothing. The
	// generated default (`shell-<id>`) is not a label the caller chose, so it is not
	// shown as one (issue #188).
	label := ""
	if name := getString(doc, "name", ""); name != "" && !strings.HasPrefix(name, "shell-") {
		label = " [" + name + "]"
	}
	if mode == "pty" {
		// A pty is where a human is asked to type something, so the call that puts
		// them in front of it belongs next to the handle they just got.
		return fmt.Sprintf("%s pty%s%s\n", handle, label, split) +
			"  to bring this session in front of the person: notify --on <session> --show <why>\n"
	}
	return fmt.Sprintf("%s pipe (stderr separable: --stream e)%s%s\n", handle, label, split)
}

// shortHandle renders `<session>:N` from a handler reply.
//
// N COMES FROM THE REPLY OR IS NOT INVENTED. The positional form is a shorthand for a
// locator the caller will hand back, so a number made up here is not cosmetic: it is a
// promise the resolver does not have to keep. An extension reply carries
// session_id + shell_id and used to carry no index, so every `open ext` advertised
// `<session>:1` — right by accident for the first channel, and a guaranteed 404 for the
// one the reconciler had rebuilt as `:2` (issue #211).
//
// A bare shell id is a locator too, and every directive resolves it, so its absence costs
// the caller a few characters and costs the reply nothing. That is the trade this makes
// in one direction only.
func shortHandle(doc map[string]any) string {
	shellID := getString(doc, "shell_id", "")
	sessionID := getString(doc, "session_id", "")
	if sessionID == "" {
		return shellID
	}
	if _, known := doc["index"]; !known {
		return shellID
	}
	index := int(getFloatAny(doc, "index", 1))
	if index <= 0 {
		return shellID
	}
	return handleOf(sessionID, index)
}

// parseSize reads the `--size 24x80` form: rows x cols, the order a terminal
// reports them.
func parseSize(raw string) (rows, cols int) {
	parts := strings.SplitN(strings.ToLower(strings.TrimSpace(raw)), "x", 2)
	if len(parts) != 2 {
		return 0, 0
	}
	fmt.Sscanf(parts[0], "%d", &rows)
	fmt.Sscanf(parts[1], "%d", &cols)
	return rows, cols
}
