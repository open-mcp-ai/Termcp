package directive

// The three pages that answer "what did that reply mean", "what happens when a human
// has to decide", and "how do events arrive". They are separate from topics.go only
// because each is long enough to be read on its own.

// replyPage is the protocol half: what a code or a header means.
//
// A caller that knows the directives still cannot read the answer, and the failures
// that follow from that are not shape errors — they are misread states: a 204 treated
// as "gone", a 202 treated as "done", a Still-Running treated as a timeout, and an
// `Idempotent: no` printed on every failure with nothing saying what it promises.
const replyPage = `reply — what the status line and the headers mean

EVERY REPLY IS ONE OR MORE SLOTS, and each slot carries its own code and headers: a cmd
with three statements answers three slots, in order, and the Path header names the
statement each one belongs to.

THE TOOL RESULT IS FLAGGED AN ERROR WHEN ANY SLOT IS, and a client may print that flag
as an ` + "`Error:`" + ` prefix in front of the FIRST slot's status line — even a ` + "`200 OK`" + ` one,
because the flag describes the whole result and not that slot: ` + "`Error: TERM/1 200 OK`" + ` is a
200 slot followed by a slot that failed. Read each slot's own status line and headers,
not the prefix and not one code for the reply.

CODES
  200  bytes, or a document. A ONE-SHOT THAT EXITED NON-ZERO STILL ANSWERS 200 — when it
       printed something: the call ran and its output was read, so the failing child is
       a fact about the slot — Exit-Code, plus Error-Code: command_failed on a one-shot
       run and child_exit on a read of the same channel — not a failed request. One that
       printed NOTHING answers 204 carrying the same Exit-Code — and an Error-Code only
       when the exit was non-zero, so exit 0 + no Error-Code is a silent success (see
       below).
       Status says exited or error. Do not read the status line alone for whether it
       worked.
  202  ACCEPTED, NOT FINISHED. Three things answer it and each names its own next
       step in the body: a task was started (Task: <id>); a call is held for review
       (review_pending); or a session is parked on a keyboard-interactive question
       (status awaiting_auth plus a challenge) — that one is answered with ` + "`auth`" + `.
  204  NO CONTENT, and it means several different things: nothing new arrived (read), the
       command is still running (Still-Running: true), the window was 0 and the object
       was named only, a session parked on an auth question has no bytes to give yet, a
       one-shot printed nothing, a reader or forward was dropped (a delete that has
       nothing to hand back), or the bytes were read but empty. Never "it failed" — and
       never "still alive" either. READ THE HEADERS THAT SAY WHICH ONE:
         Status: exited/error + Exit-Code + NO Error-Code
                      the command succeeded silently (exit 0) and printed nothing NEW
                      — including a channel you have already read: Content-Range's N
                      says how many bytes the channel HOLDS, and */3 on a 204 means
                      those three were shown already (a run advances the cursor too)
         Status + Exit-Code + Error-Code: command_failed (a run) / child_exit (a read)
                      it printed nothing and exited NON-ZERO (a closed channel that exited 0
                      carries no Error-Code either, exactly like a live silent success)
         Still-Running: true (no Status)
                      the window ended while it was still going
       So Error-Code marks a FAILURE, and its absence on a 204 with Exit-Code 0 is the
       silent success: read Status and Exit-Code to tell which of these it is.
  206  PARTIAL: Content-Range says which bytes or lines this slot carries, and the rest
       is still in the log — it was not dropped, and you fetch it BY POSITION
       (--cursor at end+1 of the range, the byte its last one is followed by): a
       window that was SHOWN also moves the default read cursor to its end, so a plain
       read continues after it (help read --all). A GENERATED reply (a help page, a
       listing, a tool table) is the exception: it is assembled on demand and has no log
       behind it, so the advice to raise the window travels in the Truncated header —
       re-issue with a bigger bytes_limit/lines_limit. Its Content-Range carries the
       'bytes */N' form, which says only how big the whole reply was: N is the whole
       size, nothing is parked, and a zero-byte window answers the same form (204).
       "a generated reply has no cursor to continue from" is that sentence in a header:
       there is no --cursor and no --offset that pages a help page or a listing, because
       nothing stored it — the two ways on are to ask again with a bigger window
       (bytes_limit=N, lines_limit=N — the header names the exact numbers) or to ask a
       narrower question. A FRAME is a different case and IS pageable: its bytes are in
       the peer's frame log, so the receipt a cut frame answers with names the offset to
       continue at:
         read <peer> --at 24                        the frame, cut at the 8 KiB window
         read <peer> --at 24 --offset 8192 --bytes 8192   the next 8 KiB
         ... --offset counts the frame's bytes as rendered text; add --raw for bytes
         as they arrived (JSON escapes still in place), and --grep RE to keep only the
         lines that match instead of the bytes.
  208  NOT RUN — a && or || branch the chain skipped still answers as its own slot
       (Error-Code: short_circuited): slots are addressed by position, so a cmd whose
       second statement did not run must not come back one slot shorter. && runs the
       next statement while every slot of the last was below 300, || while one was not.
       A semicolon or a newline starts a fresh chain and never skips. A SKIPPED BRANCH
       IS NOT A FAILURE SLOT: it carries no Idempotent header.
  400  a statement was refused. WHICH ONE MATTERS, and the reply says: a PARSE error
       (an unknown verb, a flag that verb does not have) refuses the whole cmd before
       anything runs, so the slot is the only one; a statement that parsed and was
       refused by its own handler carries its own 400 in its own slot, and the
       statements around it ran normally. Read the slots, not the single code. Both
       kinds carry Error-Code: invalid_argument — a flag the parser does not know and a
       word the verb would not act on share the one code, so read the body to tell them
       apart. An UNKNOWN VERB is the third kind: Error-Code: unknown_directive (help
       names the same absence the same way; a Hint names the closest verb when one is
       that close, and stays silent otherwise).
  401  the REQUEST was not authenticated — start this instance with --auth-token or
       --auth-hash. Resend with the credential the operator gave you (Authorization:
       Bearer, or Basic with the token as password). A session can also answer 401 for a
       missing encrypt header: that one is about writing a sealed profile, and the
       header it names is the fix.
  403  a capability or a human valve said no.
  404  the object named does not exist; which collection was searched is in Error-Code.
  409  the object exists in the wrong state (already closing, sealed, busy). The
       Error-Code refines the state: session_not_running for a DEAD session — its
       channel, or a file call on it — host_locked for a profile sealed to a key
       (help ui), conflict for the rest.
  422  this server is not configured to do it.
  500  the far end failed, or this server did. Retrying is not implied.
  504  the wait ran out; the work may still be running on the far side.

HEADERS THAT CHANGE WHAT YOU DO NEXT
  Still-Running: true    the command had not finished when the window ended — bytes were
                         arriving (200), or none had arrived yet (204). read again; do not
                         re-run, the command is still executing.
  Waited / Input-At      how long this window looked, and where its bytes start.
  Completion             a named fact about the end of the line, present ONLY WHEN
                         there is evidence to name: matched (your --until pattern was
                         seen), exit (observed WITH A STATUS — a shell's OSC 133 report
                         on a pty, or a one-shot's process exit), quiet (a read that
                         ended on the quiet window). A pty has no exit signal, so a pty
                         run without shell integration and without --until never has
                         one; a shell that emits OSC 133 reports whether or not you
                         asked (help run). A ONE-SHOT's end is its Status line, and it
                         adds Completion: exit ONLY when --until did not match but the
                         exit code was seen. Its ABSENCE says the state is UNKNOWN.
  Status / Exit-Code     how a channel ended (exited, error) and its code. A pty has no
                         exit signal, so a reply from one carries no Exit-Code — absence
                         is not a claim that the command succeeded.
  Expanded               what a dry_run call WOULD have sent, after variables and
                         redirects were resolved: the reply that proves the line was
                         read. Present only where dry_run ACCEPTED the statement
                         (Verdict: valid-syntax); a refusal shows no payload.
  Content-Range          bytes a-b/N of this slot, or */N for a generated reply and a
                         zero-byte window: N is the whole size, nothing is parked.
  Truncated / Folded /   the window or a limit cut the body; the reply says by how much
  Trimmed / Omitted      and what was dropped.
  Channel / Host         the handle the command owns (a one-shot run answers this).
  Task                   a transfer that outlives the call: get task <id>, close task <id>.
  Error-Code             a stable machine name for the failure; the body is the prose.
  Idempotent: no         THIS REPLY IS NOT PROOF THE WORK DID NOT HAPPEN. The call was
                         not completed as written, and for a mutating verb the far side
                         may have acted before the failure. Read state before retrying.
                         It rides EVERY failure slot, a read's 404 included — there it is
                         about retrying safely, not a claim that something changed.
  Hint                   why this reply looks the way it does: cancel, deadline, alt
                         screen, the closest verb on an unknown_directive, or the flags a
                         verb does take on a flag it does not.
  Verdict                dry_run's answer: valid-syntax or invalid.
  Target                 a dry_run answer to WHERE, and only there: the address the
                         statement acts on, with the pair folded into the handle —
                         a1f3 1 and a1f3:1 both answer Target: a1f3:1. Present
                         whether or not it differs from what was written. No refusal
                         and no real reply carries it; Path names the statement there.
  Warning                an inference, not a rule: the line was sent and this is the doubt.
  Matches / Until        a --grep count, and which completion marker ended the wait.
  Batch / Count          Batch says which address a slot belongs to in a multi-target
                         reply; Count how many objects an answer covered. It rides
                         the answer ` + "`rm --dead --dry-run`" + ` DISPATCHES as its own
                         dry run; the TOOL's ` + "`dry_run:true`" + ` stops before dispatch,
                         so it answers Verdict (and no Target) and never Count.

HEADERS ON EVERY REPLY OR EVERY REFUSAL
  Path                   the statement this slot belongs to, as EXPANDED (an alias or a
                         variable is shown filled in, which is what actually ran). A
                         refusal about the WHOLE cmd — a $value cmd never references, a
                         cmd the shell parser will not read — has no statement to name
                         and carries none.
  Dry-Run: true          the call was validated and not executed (Verdict: valid-syntax
                         or invalid; Usage/Example only where the refusal carries them,
                         and a refusal the HANDLER makes only a real call answers —
                         help dry_run).
  Usage / Example        on a refusal the PARSER raised: the shape, and the shape already
                         filled in. EITHER CAN BE ABSENT, and the absence is the honest
                         answer: a refusal about the ` + "`file`" + ` form carries no Example, because
                         the verb's example is a channel read (a different statement to
                         reconcile), and a refusal a verb makes about a word it did parse
                         (` + "`help --errors`" + ` with no page) carries neither. A verb's OWN
                         refusal in its own slot (ls host --json) appends its Example:
                         as the LAST LINE OF THE BODY instead — a header pair is the
                         parser's mark that the whole cmd is the one slot.
  Trimmed / Sampled /    what a window dropped, and how the remainder was sampled.
  Folded / Omitted

THE ONE RULE BEHIND ALL OF IT: a reply describes what the server OBSERVED. A silent
success and a silent failure look different here (Completion, Still-Running, Exit-Code),
so read the headers before concluding anything about the far end.`

// reviewPage is the approval gate: the state between "asked" and "done".
//
// Review mode, once on, changes what a call MEANS: it does not fail, it waits — and a
// caller that retries it queues a second request instead of releasing the first. That
// rule lived only in one sentence of the MCP server instructions, which is not where a
// caller holding a 202 looks.
const reviewPage = `review — a call a person decides

Review mode can be on for a session (` + "`get <session>`" + ` shows approval: on or off). With it on,
an operation that changes state does not run on your word: it becomes a REQUEST that a
person approves or rejects in the Web UI, and your call answers 202 with a JSON body:

  {"ok": true, "approved": false, "review_pending": true, "message": "…",
   "approval_id": "<id>", "session_id": "<id>", "expires_at": <unix ms>}

  waiting is not failing     the call has not been refused and has not run; the state
                             changes when the person acts, not on your next attempt.
  DO NOT RESUBMIT            resubmitting queues a SECOND request and leaves this one
                             waiting: two pending entries for one intention.
  approval_id is for         correlating this reply with the request a harness can see
  CORRELATION, not polling   in GET /api/approvals. It is not a handle you can decide
                             with — deciding is a human's act.
  expires_at (when present)  when the queued request stops being decidable.

WHAT IS GATED: every capability whose gate reads ` + "`review`" + ` in ` + "`help capability`" + ` — that is the whole list, and it is longer than "run and file":
  - a command line typed into a session: shell.input, shell.key
  - the file operations that change something: write, delete, rename, link, mkdir, perm, fs
  - the forward operations: forward.open, forward.close
  - the ones that change what you can reach from then on: ext.create, ext.update,
    ext.call, cdp.open, mcp.open, jrpc.open, profile.create, profile.copy, profile.edit
Everything else is NOT reviewed, in two groups: ` + "`operator`" + ` (reads, listings, session.info — the
human's own surface) and ` + "`device`" + ` (authorised by the assignment, never reviewed: shell.open,
shell.close, shell.resize, session.start, session.terminate, session.delete, ext.delete,
ext.retry, profile.delete). Check ` + "`help capability`" + ` for which gate a name has; what matters
here is that neither group asks a person.
A ONE-SHOT ` + "`run use:<host> $1`" + ` has no session to hold a decision, so
with the profile's default_approval on it is REFUSED outright rather than held — use
` + "`connect`" + ` and run there when the command has to be reviewable.

ASKING A PERSON: notify reaches them (level, sticky, title, body) and returns at once —
there is no acknowledgement to wait on, so the wait is your turn ending with the ask in
it (see ` + "`help notify`" + `). A held call and a notify are two doors to the same person; the
held call is the one that does the work once it is approved.

WHAT THE PERSON SEES: a pending queue with a count badge, each row naming the session,
the operation and what it would do, and two buttons. Their decision is recorded with
their name; the queue never decides itself.`

// eventsPage is the push half: extension events, and the one thing a term-only surface
// cannot do.
//
// ` + "`help ui`" + ` says "termcp/subscribe for events", which reads like a directive and is
// not one: it is a METHOD on the MCP endpoint, so an agent whose surface is the ` + "`term`" + `
// tool alone cannot call it. Saying that plainly is the point of this page.
const eventsPage = `events — extension events, and what a term-call surface can and cannot do

WHAT EXISTS. An extension — a stdio MCP server, a URL MCP server, a skills tree — emits
notifications while it runs. They are delivered to whoever SUBSCRIBED, as MCP
notifications, on the endpoint that peer is attached to:

  termcp/subscribe    {"ext": "<name>"} or {"ext": "*"}   → {subscribed, from_now}
  termcp/unsubscribe  the same                            → {subscribed}
  termcp/subscriptions                                    → {subscribed, delivered, dropped}

  delivery             notifications/termcp/ext        {extension, method, params}
  the ending           notifications/termcp/ext_state  {extension, state: "ended"}

NO REPLAY, NO QUEUE. A subscription starts from now: what happened before it is not
delivered, and a subscriber that does not collect is counted in dropped — so "nothing
happened" and "I lost events" are different facts.
SUBSCRIBING IS USING. A watched extension is not reaped while you watch it, and
subscribing to a lazy one starts it in the background. Attaching the /ext/<name>/stream
GET channel counts as watching too.

WHAT THIS SURFACE CANNOT DO: those are methods on the MCP endpoint. If your only tool is
` + "`term`" + `, you cannot call them — that is a property of your client, not of the server. From
here: ` + "`open ext <name>`" + ` takes a channel to the extension and ` + "`read <channel>`" + ` returns the
frames it emitted, as bytes rather than as notifications.

WHAT ENDS. When the extension's channel ends, an attached /ext stream's MCP session is
ended (the next request answers 404 and you re-initialize) and subscribers get the
ext_state notification. Two doors, one fact: the extension is gone. Never retry a
subscription expecting the old one's events.`

// topicNames is the index the bare `help` prints, in the order a caller meets them.
//
// It is generated FROM this list rather than written out, so adding a topic cannot leave
// the index pointing at a page that is gone.
var topicNames = []string{"ui", "file", "cdp", "review", "events", "reply", "practice"}
