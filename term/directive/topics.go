package directive

import "strings"

// Topic pages are the help entries that are neither a verb, a node nor an
// argument: the things a caller needs that the grammar cannot express — what the
// human sees (ui), what a reply means (reply), the gate that can hold a call
// (review), how events arrive (events), and which shapes actually work (practice).
//
// THEY ARE PAGES, NOT OPS. `ops` is the grammar; a verb with no execution
// meaning would touch the parser, the context budget and four tests that iterate
// the verb table, to say what a document says. directiveHelp's dispatch reaches
// these before the node and argument branches, so `help ui` cannot be shadowed by
// a node that happens to share a name.
const (
	// uiPage is what a person does in the browser, panel by panel, and which of
	// it has an agent's counterpart. Written from the page's own DOM ids and
	// routes: the point is that an agent can describe the human's surface without
	// seeing it, and knows which panels are valves it must never turn.
	uiPage = `ui — what a person sees in the browser, and which of it you can touch
(also answers help daemon, keychain, share, activity, clients, theme, language —
each is a row below)

TEACHING A PERSON — read this part out, in their words, not yours.

They never see this text or type a directive: a person has a browser and
a session list. So the job is translation, and the translation is short — say it in clicks
and in the words printed on their screen:

  "Open the URL your instance is on. The top bar says Hosts — click it, then Add Host.
   Fill in the address, the user, and either a password or a key, press Test, and if the
   test passes press Save. Then click Connect: a terminal opens in the middle of the
   page, and that is the same terminal I am working in."

Then what they must know before the first task:

  1. A SAVED HOST IS NOT A WORKING ONE. Test before Save, and Connect after.
  2. REVIEW IS THEIR SWITCH. With Review on, a write you send does not run: it becomes a
     request in a queue with Accept / Reject buttons, your call answers 202 at once
     (review_pending), and nothing runs until they click. That is where they supervise
     you — tell them to leave it on.
  3. THINGS ONLY THEY CAN DO, and you must ask rather than try. Four you will meet
     first:
       provide a password      (if you have none: notify, then use secrets)
       answer a one-time code a host asks for mid-handshake — their window shows the
                              question and a box; ` + "`auth`" + ` needs their value
       unlock a host          (Keychain in the top bar; a host encrypted at rest answers
                              you 409 host_locked until they unlock it)
       decide a queued write  (Accept / Reject — nobody else can answer it)
     And the rest are in the table below. A person's Stop is yours to undo: a NAMED
     ` + "`apply ext`" + ` / ` + "`restart ext`" + ` clears it (` + "`ls ext --json`" + ` says stopped: true; status stays idle).

The panels, in the words on screen — the table below is the inventory: Hosts, Extensions, Sessions,
Archive, Port Forwardings ("Add forwarding"), Clients, Keychain, Review (the queue, with a
count badge when something waits).

And what a refusal means to THEM, said plainly:
  409 / locked       "that machine is sealed — unlock it in Keychain"
  403 / forbidden    "whoever started this instance switched that off; I cannot"
  AI asks something  "it needs you: a password, an unlock, or a decision"

Do not read them usage lines, do not paste a cmd, do not tell them to run one.

WHEN THEY DISAGREE ABOUT WHAT IS ON THEIR SCREEN, DO NOT GO LOOK YOURSELF. The Web UI is
theirs — a browser you drive is a browser whose session you are — so quote the words below
and ask what their top bar says. The labels are checked against the assets.
A browser YOU started is a different thing (help cdp), not a door into theirs.

The Web UI is the same instance you are talking to: one page at /, sharing state with the
directives, so a change there shows up in your ` + "`ls`" + ` and vice versa. GET /api.md
is the WHOLE REST surface behind it — the panels no directive reaches — readable without a token.
It is an HTTP route, not a directive: ` + "`run use:internal $1`" + ` args ["curl -s <origin>/api.md"]
(<origin>: help version prints it).

PANEL              A PERSON CAN                                        YOU
hosts (nethub)     add/edit/delete a profile, test it before saving,  ls host, get host <name>,
                   tick several and act on the set (export or share,  create|edit|rm host, connect <host>,
                   lock/unlock = encrypt at rest, activate/deactivate, run <host> $1
                   delete), import one, add a jump host, keep a
                   "Temporary host" (gone when the page is), and
                   "Filter hosts..." to find one in a long list
extensions         create/edit/preview a template, retry a failed     ls ext, get ext <name>,
(ext-plate)        start, Stop a running one, Enable/Disable a         create|edit|rm ext, open ext <name>,
                   package (switch writes state.toml), batch          apply|restart ext <name> (a NAMED one
                   delete/export/import, filter the list              clears a Stop), ls ext: available/
                                                                      idle/probing/unavailable/disabled
sessions (sessdock) switch tabs, arrange panes (auto/rows/cols/      ls, connect, open, run, read,
                   pairs), tile or float, minimize, restore, close    input, key, close
                   ticked, close archived, "Rename session", start one
                   from "Start session" (name, mode, command), open a
                   "New shell channel" (pty - interactive terminal, or
                   pipe - run one command) and "Close shell"
archive (archive-grid)  read the sessions that are OVER, export or        ls --all, read <s>:<n>,
                   delete them in bulk                               rm <s>
forward (modal-forward)  add a local / remote / dynamic forward, with a    open <s> forward …, ls <s> forward,
                   jump target                                       close <s> forward <id>
files (in a tab)   browse, upload, download, mkdir, rename, delete   read|write <s> file,
                                                                     create|rm <s> file
clients (clients-menu)  who is attached right now, agent or person        no directive; get <s> shows the
                                                                     approval state of your own calls
review / approvals the queue of agent actions waiting for a person,  a gated call answers 202 + review_pending:
                   approve or reject each, with a count badge        it has NOT run, and retrying queues
                                                                     a second request (help review).
                                                                     notify reaches the person; no ack
keychain (config-storage-open)  add a key, write down its 24 words, insert/       NOTHING. Human-only by design
config at rest     remove it, lock or unlock selected profiles,      (those routes answer 403 to
                   activate or deactivate them, export a public key  ` + "`X-Termcp-Role: agent`" + `; the key list
                                                                     still answers 200; editing a host's
                                                                     FIELDS is create|edit host. A locked
                                                                     host answers 409 host_locked;
                                                                     notify is the move)
share              seal one profile to the recipient's public key    nothing — same road as
                   and paste the text; import what was sealed for you  keychain
activity           what ran, when, across every session — derived   your calls are what it records;
                   from the marks your calls leave in the transcript  nothing to call
daemon/appearance  version, stop the daemon, theme, language         help version (the string
                                                                     GET /api/version answers);
                                                                     stop/appearance are theirs

TWO THINGS THE TABLE IMPLIES.

1. A panel can say no before you can act. A host ENCRYPTED AT REST cannot be opened
   until a person activates it — ` + "`ls host`" + ` prints that as the entry's own line ("… is
   encrypted at rest and is not activated; activate it in the keychain panel"). The move
   is ` + "`notify --level warn`" + ` naming the host, not a retry.

2. notify — level, sticky, title, body — is the one directive that reaches a person. It
   does NOT wait: the reply's delivered count says how many open pages the toast reached,
   and there is no acknowledgement signal, so a blocking ask belongs in your own reply
   too (help notify).

To read a DOM, start a browser: open <session> cdp http://127.0.0.1:9222,
then … Page.navigate to this instance's URL. Never target their Web UI or ask for its debug port.`

	// practicePage is the shapes that WORK, first, because a caller reads this
	// before writing a call: the successful form of each shape that a large sample
	// of real calls got wrong most often. The failures live in practiceFailures,
	// reached with --errors, so the page leads with what to do rather than with
	// what not to do.
	practicePage = `best-practices — the shapes that work, and three whole jobs (aka practice, examples)

THIS PAGE IS ONE SUBJECT IN THREE PARTS — a caller arrives with one of these questions:
  "which spelling actually works?"   -> the shapes below, each measured, not invented
  "show me a whole job"              -> THREE JOBS, START TO FINISH, at the bottom
  "what goes wrong, and how often?"  -> --errors. Anti-patterns ARE part of best practice;
                                        they are kept behind the flag because they cost
                                        bytes and the default reply has to stay short.

The shapes below are measured over 4625 calls (654 failed): each pair is what a caller
meant, and the spelling that does it. The failures themselves are behind ` + "`--errors`" + `, so
this half stays what to do.

ONE SHELL LINE, NO DSL — the shortest path, and the one that never needs quoting:
  {"run": "df -h", "session": "<session>"}                 one-shot pipe: exit_code + stdout
  {"run": "cd /srv && ls", "shell": "<session>:<n>"}       into an existing shell: state kept
  One command with no state to keep also takes ` + "`run use:<host> $1`" + ` inside cmd; the
  shortcut above is for when the line is the whole request.

RUN A COMMAND ON A CHANNEL — the payload is a REFERENCE, the text is in args/vars:
  cmd: "run a1f3:1 $1"        args: ["systemctl status nginx"]
  cmd: "run use:<host> $1"    args: ["ps aux | head"]      one-shot, no session of yours
  && ; > cd belong to the shell and live in the VALUE; && ; || join statements; | is not a pipe.

CALL A PEER — the frame is ONE value, never spliced into cmd:
  mcp:   cmd: "call a1f3 mcp:1 <tool> $F"    args: {"F": {"user_id": "1"}}
  cdp:   cmd: "call a1f3 cdp:1 $F"           args: {"F": {"method": "Page.navigate", "params": {"url": "…"}}}
  A PEER IS <session> <kind>:<n>; write the SESSION id (a1f3) — a1f3:1 resolves too, but
  ` + "`ls`" + ` refuses it. A string is verbatim, an object compact JSON; no $1.
  The method is inside a cdp frame; only mcp names the tool as a word.

FIND A NAME BEFORE USING IT — guessing is the most expensive habit:
  get a1f3 mcp:1 tools                 every tool the server declares
  get a1f3 mcp:1 tools <name>          one input schema
  get a1f3 mcp:1 prompts <name>        its prompts, or one expanded into messages
  help <verb>|<noun>|args                   the local grammar
  ls | ls host | ls ext | ls <session>      live state

READ, DO NOT RE-RUN — an unfinished reply is not a failure:
  Still-Running: true means the command is still going (204 with no output yet, 200 with
  some); ` + "`read <session>:<n>`" + ` is how the rest comes back — re-running does the work
  twice. A pooled ` + "`run use:<host>`" + ` answers with a Channel header for exactly this.

ASK A PERSON WHEN THE ANSWER IS A PERSON'S — notify (no ack), then wait in your reply:
  notify --level warn --title "key locked" "host 1111 needs activation in Keychain"
THREE JOBS, START TO FINISH — the shapes above composed. Each is the same 2–4 calls
every time; nothing here is a special mode.

  a build on a remote machine, and its exit code
    connect mybox                        -> 200, answers a channel (a1f3:1)
    run a1f3:1 $1  args:["make -j4"]     -> Still-Running while it works (204 or 200)
    read a1f3:1 --until exit             -> the log, then Exit-Code
    (one command only? run use:mybox $1 does it in ONE call: Exit-Code when it ends
     in the window, else Still-Running: true plus a Channel. Reach for the
     three-step form when you want to watch.)

  a file off that machine, onto this one
    read a1f3:31 file /var/log/app.log --mode file --local-path app.log
                                         -> 202 with a task id; the bytes are not in the
                                            reply, and that is the point
    get task <id>                        -> bytes done / total, then status
    read a1f3:31 file /var/log/app.log --grep ERROR  to look inside without downloading
    read a1f3:31 file /var/log/app.log --offset 4096 --bytes 512   a slice of it

  a browser EXPOSED for you (help cdp)
    open mybox cdp http://127.0.0.1:9222 -> 200, and ls <s> cdp:1 lists the targets
    open mybox cdp:1 --target <id>       -> attached; the handle becomes cdp:1@<id>
    call mybox cdp:1@<id>  vars:{"method":"Runtime.evaluate","params":{"expression":"document.title","returnByValue":true}}

A CALL THAT ANSWERS A TASK IS NOT FINISHED: 202 meant "accepted, working", and
Still-Running: true — 200 or 204 alike — meant "read again". help reply is the whole
table, shorter than guessing.

Reached as help best-practices, practice or examples: one page. --errors appends the
failure each shape replaces, with its count.`

	// practiceFailures is the other half, spent only on request: the same shapes as
	// failures, so the page leads with what works.
	practiceFailures = `best-practices --errors — the failures those shapes replace

Counts are from the same 4625 calls.

  command= instead of cmd                                     68
    Refused then with "unknown argument command; term takes cmd, …" — measured
    before the alias: ` + "`command`" + ` is accepted as an alias when cmd is absent now,
    so the habit costs nothing, but the argument's name is cmd.

  a shell line where a directive goes                          75
    "run use:<host> ls /" (38) or a bare "ps" / "cd" / "cat" as the first word (37).
    A shell line is a payload: run <channel> $1 with args ["ls /"].

  a JSON frame that stopped being JSON                          53
    written literally, wrapped in single quotes, or with $1 spliced into the middle
    ({"text":$1}). The reply names the byte it choked on. Use the object form above —
    there the object IS the frame and a $ inside a value is just a character.

  an upstream tool or field name that does not exist            66
    Two thirds of peer-call failures. ` + "`get … tools`" + ` is one call and answers it.

  a non-UTF-8 console that refused the whole reply               22
    --encoding gbk on the tool call (or ` + "`read <s>:1 --encoding gbk`" + `), not a retry.
`
)

// usePage explains the pooled target, because it is not a node of your own: the session
// behind it belongs to the pool, and a caller that reads it as one of its sessions looks
// for a handle it must not close.
const usePage = `A TARGET SHAPE, NOT A NODE: ` + "`use:<host>`" + ` names the pool's own session for
that host, for the calls that need no channel of yours.

  run use:internal $1              one command, answered with its output
  read use:internal file /etc/hosts   a file, without opening a session
  write use:internal file /tmp/x
  get use:internal file /tmp

WHY IT EXISTS. connect + open + read + close is four calls for one file, and most of
what a caller does with a host is one line whose only product is its output. The pool
holds ONE session per host, reused across callers (so a second call skips the
handshake) and it stays until you close it or the instance restarts — no timer reaps
it. What IS idled out is the connection behind a one-shot ` + "`read`/`write use:<host> file`" + `:
the pooled transport lingers 15s after the last call and the next one dials again. That session's name is ` + "`use:<host>`" + ` (get prints it
as ` + "`name: use:<host>`" + `; its profile column is the host), and WHILE IT RUNS its
` + "`ls`" + ` row carries the note ` + "`(no live channel; `open` still works)`" + ` once its channels
are folded away — the one-line session row ` + "`ls`" + ` prints (its 3rd column is the
host); ` + "`ls --all`" + ` prints its channels instead (` + "`<id>:<n>  exited  pipe  ...`" + `,
where column 3 is the mode) and a container that has exited prints only as those rows.
` + "`ls use:<host>`" + ` and ` + "`get use:<host>`" + ` address the record by that name in every
state — the live container, or the retained record(s) after it exited; several
retained records are the 400 that names their ids, and ` + "`close use:<host>`" + ` on
several is refused the same way. Each retained record is one container from one run:
nothing marks the newest, so two of them differ only by ` + "`created`" + ` and by the
channels ` + "`ls <id>`" + ` lists — compare ` + "`created`" + ` and pick the id you mean.
` + "`ls <host>`" + ` without the prefix
is about the sessions opened on that profile, and
the pool's session is not one of them. ` + "`close use:<host>`" + `
(or ` + "`close`" + ` on its id) DOES close it — the container is shared, so it ends for every
caller at once and the next ` + "`run use:<host>`" + ` makes a fresh one (dogfood round 12: it
answered 404 about a session ` + "`ls use:<host>`" + ` was listing).

THE POOL'S SESSION EXISTS ONLY ONCE ` + "`run use:<host>`" + ` HAS MADE IT. ` + "`read`" + `, ` + "`write`" + `, ` + "`get`" + `
and ` + "`rm`" + ` on ` + "`use:<host> file`" + ` dial the pooled transport directly and leave no session
record, so ` + "`ls use:<host>`" + ` and ` + "`get use:<host>`" + ` answer 404 until a
` + "`run use:<host> $1`" + ` has created it (get names the missing pool).

WHEN NOT TO USE IT. Anything interactive or long: the pooled session is shared, so
two callers typing into it interleave, and there is no handle of your own to come
back to. Use ` + "`connect <host>`" + ` for that. A host whose profile declares
` + "`keyboard_interactive = true`" + ` cannot be pooled safely either: it parks on a question
that the caller who happens to be dialling has to answer. Such a host is refused by
name (400 invalid_argument) rather than pooled: ` + "`connect <host>`" + ` answers 202 with the
question, ` + "`auth <session> --answer $1`" + ` finishes it, and that session's channels then run
the commands you would have sent through the pool.

A PIPE IS NOT THE SHELL ` + "`ls host`" + ` NAMES. The shell column on a local host is the one a
PTY gets (pwsh.exe on Windows); a one-shot pipe runs through a POSIX sh instead
(Git's sh.exe there, /bin/sh elsewhere), so ` + "`run use:internal`" + ` takes POSIX syntax and
not PowerShell cmdlets. Where the two disagree the reply says which one ran
(` + "`/usr/bin/sh: …`" + `), and a pty is the way to get the shell the profile names.
`

// statesPage names every session status, because a caller that branches on
// `Status:` needs the whole set: the pages that mention one state each are read
// separately, and a reader holding two of the four had nowhere to ask for the rest.
const statesPage = `A session is in exactly one of these, and ` + "`get <session>`" + ` prints it as ` + "`status:`" + `.

  running        the link is up. Channels open and close inside it; the session
                 stays running when the last one exits, because ` + "`open`" + ` still works.
  awaiting_auth  a pending connect parked on a keyboard-interactive question. Live,
                 listed, addressable, and with NO channel yet. ` + "`get`" + ` prints the
                 question and ` + "`auth <session> --answer $1`" + ` finishes it; unanswered
                 for 120s it turns ` + "`error`" + `.
  exited         the command finished. The record and its output stay readable.
  error          the dial or the handshake failed, and ` + "`exit_reason`" + ` (or the error
                 on ` + "`get`" + `) says why. A pending connect whose question was never
                 answered lands here.

CHANNELS HAVE THEIR OWN STATE, and it is the same word with a narrower meaning: a
channel is ` + "`running`" + ` while its process lives and ` + "`exited`" + ` after. ` + "`awaiting_auth`" + `
never applies to a channel, because a channel does not exist until the answer lands.

A WRONG ANSWER IS NOT A STATE. Whether a rejected code gets another question is the
server's decision, so the second question arrives as another park, and a host that
gives one attempt drops the connection and the session turns ` + "`error`" + `.

` + "`ls`" + ` shows only ` + "`running`" + ` and ` + "`awaiting_auth`" + ` without ` + "`--all`" + `; the archive is the rest.
`

// TopicPage answers a help topic that is not a verb, a node or an argument.
//
// withFailures is the `--errors` flag: only `practice` has a second half, and a
// topic without one ignores it rather than pretending to have it.
func TopicPage(name string, withFailures bool) (string, bool) {
	switch name {
	case "ui", "webui":
		return uiPage, true
	case "review", "approval", "approvals", "queue":
		return reviewPage, true
	case "events", "event", "subscribe", "subscriptions":
		return eventsPage, true
	case "reply", "responses", "status", "headers", "error-codes":
		return replyPage, true
	// THE SET OF STATES IS A PAGE, because a caller branching on `Status:` needs the
	// whole vocabulary and every other page names them one at a time. `help states`
	// used to be a 400, so a reader holding two of the four had nowhere to ask for
	// the rest.
	case "states", "statuses", "state", "lifecycle", "awaiting_auth", "awaiting-auth", "parked":
		return statesPage, true
	// `use:<host>` IS AN ADDRESS THE PAGES USE CONSTANTLY (run, read, write, get), and
	// `help use` answered 400 with the suggestion "did you mean ls?" — a wrong turn for
	// the prefix a caller reads second-most after `<session>:<index>`.
	case "use", "pool", "pooled":
		return usePage, true
	// THE HUMAN-ONLY WORDS HAVE PAGES TOO, and they are the `help ui` page: a caller that
	// types `help keychain` or `help daemon` is asking what that thing is and who may turn
	// it, which is exactly the row it lands on. A 400 for a word the interface itself uses
	// (in `ls host`'s broken line, in `help ui`) sends that caller to the wrong place.
	case "keychain", "config-storage", "share", "activity", "clients", "daemon", "theme", "language":
		return uiPage, true
	// THE TWO SCENARIOS A CODING AGENT MEETS DAILY, and the two where it most often
	// reaches for something else because nobody said this worked: moving bytes, and
	// driving a browser. Both pages are written as a choice ("use this one when …").
	case "file", "files", "sftp", "transfer", "download", "upload", "copy":
		return filePage, true
	// THE NUMBERS A CALLER HITS ARE A PAGE TOO: they were scattered across a dozen help
	// entries, and the caller that needs one is the one that just ran into it.
	case "limits", "limit", "ceiling", "ceilings", "quota", "quotas", "budget", "budgets":
		return limitsPage, true
	case "cdp", "browser", "chrome", "devtools":
		return cdpPage, true
	// `prompts` IS A WORD THE INTERFACE USES AND A CALLER ASKS ABOUT BY NAME, and it has no
	// page of its own because it is not a surface: it is the third thing an MCP address
	// answers, next to `tools`, and the page that explains an MCP address explains it.
	// `help prompt` used to be a 400, so the caller holding "this extension offers two
	// prompts" had to guess that the answer lived under a different word.
	case "prompt", "prompts":
		return mcpDetail, true
	// `stdio` IS PART OF THE VOCABULARY THE PAGES USE (`help mcp`, `help call`, `help ext`
	// all name a stdio MCP server or channel) and a caller who read them asks for it by
	// name; the page that explains it is the mcp one.
	case "stdio":
		return "stdio — the stdio form of an MCP server; the mcp page below explains it\n\n" + mcpDetail, true
	// `examples` IS THE WORD PEOPLE AND MODELS REACH FOR, and "practice" in English reads
	// as rehearsal before it reads as "practices" — so the page answers to both, plus the
	// names a caller would try on the way (usage, cookbook, patterns). An alias costs one
	// switch line; a 404 for the obvious word costs a turn and teaches the wrong lesson.
	case "practice", "practices", "rules", "best-practice", "best-practices",
		"example", "examples", "usage", "cookbook", "recipes", "patterns", "tutorial":
		if withFailures {
			return practicePage + "\n" + practiceFailures, true
		}
		return practicePage, true
	}
	return "", false
}

// TopicList is the index of the topic pages, one per line with what each answers.
//
// IT USED TO BE ONE LINE OF NAMES, and that is an index of words rather than of
// capabilities: a caller that came with a job — move a file, read somebody's browser,
// subscribe to an extension — could read `help file | help cdp | help events` and still not
// know that its job was on the list. A page nobody opens is the same as a page that does
// not exist, so each line says what the page is FOR.
//
// The canonical name is printed, not every alias: an index that lists four spellings of
// one page is a list a reader has to decode.
func TopicList() string {
	width := TopicNameWidth()
	var b strings.Builder
	for _, t := range topicLines {
		b.WriteString("  help " + t.name + strings.Repeat(" ", width-len(t.name)+2) + t.what + "\n")
	}
	b.WriteString("  (--errors on best-practices appends the failure each rule replaces;\n" +
		"   help practice and help examples are that same page)")
	return strings.TrimRight(b.String(), "\n")
}

// TopicNameWidth is the width of the index's name field: the longest page name, not a
// constant. Exported because a page that belongs in the same column but not in this list —
// `help version` answers the process, not the grammar — still has to line up with it: its
// description starts at 2 + len("help ") + TopicNameWidth() + 2.
func TopicNameWidth() int {
	width := 0
	for _, t := range topicLines {
		if len(t.name) > width {
			width = len(t.name)
		}
	}
	return width
}

// topicLines is the index rendered above. The names duplicate the switch in TopicPage on
// purpose: a test asserts that every name here answers a page and that every page appears
// here, which is the property a generated index has and this one has to be checked for.
var topicLines = []struct{ name, what string }{
	{"ui", "what a person sees in the browser; which panels are human-only"},
	{"file", "move bytes: text, hex, a download to this machine, session to session"},
	{"cdp", "drive a real browser over CDP — one you start, never the person's"},
	{"review", "the gate that can hold your call until a person decides"},
	{"events", "extension events — what a term-only surface cannot subscribe to"},
	{"reply", "what a status code or a header means for your next move"},
	{"limits", "the numbers this server enforces — which are walls, which are defaults"},
	{"best-practices", "the shapes that work, measured, + three whole jobs (aka practice, examples)"},
	{"capability", "the names a gate is written in — an extension's allow and a session's template"},
}

// TopicTakesFailures reports whether a topic has a `--errors` half. Only practice does:
// its second half is the counted failures the first half's shapes replace, and spending
// them is the caller's decision.
func TopicTakesFailures(name string) bool {
	switch name {
	case "practice", "practices", "rules", "best-practice", "best-practices",
		"example", "examples", "usage", "cookbook", "recipes", "patterns", "tutorial":
		return true
	}
	return false
}
