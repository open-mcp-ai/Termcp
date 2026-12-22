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

CODES
  200  bytes, or a document.
  202  ACCEPTED, NOT FINISHED. Three things answer it and each names its own next
       step in the body: a task was started (Task: <id>); a call is held for review
       (review_pending); or a session is parked on a keyboard-interactive question
       (status awaiting_auth plus a challenge) — that one is answered with ` + "`auth`" + `.
  204  NO CONTENT, and it means four different things: nothing new arrived (read), the
       command is still running (Still-Running: true), the window was 0 and the object
       was named only, or a session parked on an auth question has no bytes to give yet.
       Never "it failed" — a dead session answers 200 carrying Status: exited or error,
       not 204, so read Status whenever you need to know which of the four it is.
  206  PARTIAL: Content-Range says which bytes or lines this slot carries; the rest is
       still in the log, and read/span continues from there. A GENERATED reply (a help
       page, a listing, a tool table) is the exception: it is assembled on demand and has
       no log behind it, so the advice to raise the window travels in the Truncated header
       — re-issue with a bigger bytes_limit/lines_limit. Its Content-Range carries the
       'bytes */N' form, which says only how big the whole reply was: N is the whole size,
       nothing is parked for you, and that is also what a zero-byte window answers (204).
  400  a statement was refused. WHICH ONE MATTERS, and the reply says: a PARSE error
       (an unknown verb, a flag that verb does not have) refuses the whole cmd before
       anything runs, so the slot is the only one; a statement that parsed and was
       refused by its own handler carries its own 400 in its own slot, and the
       statements around it ran normally. Read the slots, not the single code.
  401  the REQUEST was not authenticated — this instance was started with --auth-token
       or --auth-hash, and this is
       the transport speaking, not a directive. Resend with the credential the operator
       gave you (Authorization: Bearer, or Basic with the token as password). A separate
       session can also answer 401 for a missing encrypt header: that one is about
       writing a sealed profile, and the header it names is the fix.
  403  a capability or a human valve said no.
  404  the object named does not exist; which collection was searched is in Error-Code.
  409  the object exists in the wrong state (already closing, sealed, busy).
  422  this server is not configured to do it.
  500  the far end failed, or this server did. Retrying is not implied.
  504  the wait ran out; the work may still be running on the far side.

HEADERS THAT CHANGE WHAT YOU DO NEXT
  Still-Running: true    bytes were arriving when the window ended. read again; do not
                         re-run, the command is still executing.
  Waited / Input-At      how long this window looked, and where its bytes start.
  Completion             the shell printed its prompt or newline: the line finished.
                         ONLY PRESENT WHEN SOMETHING ASKED FOR THE PROOF - a one-shot run
                         of a command, or --until - and a pty run never produces it. Its
                         ABSENCE says the state is unknown, not that the command is running:
                         the run page says what to do about that.
  Status / Exit-Code     how a one-shot ended (exited, stopped) and its code. A pty has no
                         exit signal, so a reply from one carries no Exit-Code, and its
                         absence is not a claim that the command succeeded.
  Expanded               what a dry_run call WOULD have sent, after variables and redirects
                         were resolved: the reply that proves the line was read before it
                         was refused.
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
  Hint                   why this reply looks the way it does (cancel, deadline, alt screen).
  Verdict                dry_run's answer: valid-syntax or invalid.
  Warning                an inference, not a rule: the line was sent and this is the doubt.
  Matches / Until        a --grep count, and which completion marker ended the wait.
  Batch                  which address a slot belongs to in a multi-target reply.

HEADERS ON EVERY REPLY OR EVERY REFUSAL
  Path                   the statement this slot belongs to, as EXPANDED (an alias or a
                         variable is shown filled in, which is what actually ran). A
                         refusal about the WHOLE cmd — a $value cmd never references, a
                         cmd the shell parser will not read — has no statement to name
                         and carries none.
  Dry-Run: true          the call was validated and not executed (Verdict: valid-syntax
                         or invalid, Usage/Example beside it on a refusal).
  Target                 the object the call resolved to, when it differs from what was
                         written.
  Usage / Example        on a parse refusal: the shape, and the shape already filled in.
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

WHAT IS GATED: a command line typed into a session (run/input on a shell), and the file
and forward operations. A ONE-SHOT ` + "`run use:<host> $1`" + ` has no session to hold a decision, so
with the profile's default_approval on it is REFUSED outright rather than held — use
` + "`connect`" + ` and run there when the command has to be reviewable.

ASKING A PERSON: notify reaches them (level, sticky, title, body) and returns at once —
there is no acknowledgement to wait on, so the wait is your turn ending with the ask in
it (see ''help notify''). A held call and a notify are two doors to the same person; the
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
