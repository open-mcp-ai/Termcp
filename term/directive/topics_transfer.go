package directive

// filePage is `help file` — the transfer story.
//
// WHY A PAGE AND NOT MORE FLAGS: the dogfood runs found the one scenario a coding agent
// meets every day — "move a file between this machine and that one" — resolving to
// `base64 | run cat` because the interface never said it could do otherwise. `read …
// --mode file --local-path` answered 500 "local_path required for file mode" and no page
// named the flag, so the agent that tried it once went back to the shell. A capability
// nobody can find is not a capability; this page is the sentence that makes it findable,
// and it is written as a CHOICE ("you are here, so do this") rather than a reference.
const filePage = `file — moving bytes between a session, this machine, and another session

THE FOUR SHAPES, and which one the situation calls for:

  read <s> file <path>                        TEXT: a config, a log, a script. The reply is
                                              the value, which is what you paste into --data,
                                              grep, or your own reasoning. --raw keeps lines
                                              as lines; --lines numbers them so the next call
                                              can address line 14.
  read <s> file <path> --mode hex             BYTES as hex, inline. For a small binary you want
                                              to inspect, not move.
  read <s> file <path> --mode file \
       --local-path copy.bin                  A DOWNLOAD: the bytes land in that path on THIS
                                              machine (the one running termcp), the reply is a
                                              task you can watch. Use it when the file is big,
                                              binary, or both — hex would cost 2 bytes per byte
                                              and a text read would mangle it.
  write <s> file <path> --data …              AN UPLOAD: bytes come from the caller. text is
                                              the default, hex:00ff for binary, and a JSON
                                              object with --recursive writes a whole tree.
  read <a> file /src | write <b> file /dst    SESSION TO SESSION, byte for byte, without the
                                              bytes ever passing through you. The pipeline is
                                              the shortest path and the only one that is
                                              exact for a binary.
  call ext:<name> <tool> | write <s> file /dst  A TOOL'S ANSWER STRAIGHT TO A FILE: a
                                              screenshot, a DOM dump, a page of JSON.
                                              The answer never enters your context — you
                                              get the byte count, the type and the path.
                                              An image block is decoded, not described.

  get <s> file <path>                         NOT A READ: its STAT — size, mode, mtime,
                                              uid/gid, is_dir. It never returns the bytes,
                                              whatever flag you add; ` + "`read`" + ` is the verb
                                              that does. Use it to check whether the file is
                                              there and how big it is before spending a
                                              window on it.

'COPY THIS FILE TO THAT MACHINE' — read it as a choice:

  the same machine you already have a session on   run <s> $1 with cp/mv
  two sessions (or two hosts)                      read <a> file /src | write <b> file /dst
  a tool's answer, onto a session                  call ext:<name> <tool> | write <s> file /dst
  off the remote host, onto this one               read <s> file /src --mode file --local-path …
  from this machine, into a session                write <s> file /dst --data …  (text or hex:
                                                   — there is NO --local-path upload, because
                                                   the bytes have to come from somewhere you
                                                   gave me)
  inside one session, several files                write <s> file /dir --recursive --data
                                                   '{"a.txt":"hi","sub/b.txt":"yo"}'

DO NOT REACH FOR base64 OR A SHELL LOOP. Piping ` + "`base64`" + ` through ` + "`run`" + ` copies the bytes
through your own context at 4/3 the size, and a shell loop re-quotes paths into something
else on the way. The pipeline above moves bytes the interface already holds, and the
download runs as a task so a 200 MB file costs one reply, not one per chunk.

WHAT YOU DO NOT GET, SO YOU DO NOT HUNT FOR IT:
  no directory listing over ` + "`ls`" + ` — a directory is ` + "`read <s> file <dir>`" + ` (rows) or
    ` + "`read <s> file <dir> --name '*.log'`" + ` (matching names, --depth for levels)
  no upload from a local path — the caller supplies the bytes (--data), or you pipe them
  no progress bar in the reply — a transfer answers with a task id; ` + "`get task <id>`" + ` has
    the byte counts, and ` + "`close task <id>`" + ` cancels it
  no implicit chmod — ` + "`write … --mode 0644`" + ` is a permission change on its own, and
    ` + "`--op chmod|chown|chtimes|truncate|statvfs|replace`" + ` are the named ones

PATHS ARE THE TARGET'S, EXCEPT WHEN THEY ARE NOT. ` + "`<path>`" + ` is spelled the way the
session sees it (POSIX, so a Windows host wants /D:/dir/file). ` + "`--local-path`" + ` is on this
machine and may be Windows. When a Windows spelling reaches the wire, the reply says so
— ` + "`path_adapted: C:/x -> /C:/x`" + ` is the key a DOCUMENT reply carries (a ` + "`get … file …`" + `
receipt is one, so it prints as that ` + "`path_adapted:`" + ` line), and ` + "`Path-Adapted:`" + ` is the
line a reply that is NOT a document carries, and the line a refusal ends with WHEN A
SPELLING WAS ADAPTED — read it, do not guess twice. A path with no drive letter is not
adapted (` + "`/Windows/x`" + ` goes as written), so its 404 carries no such line; write
` + "`C:/Windows/x`" + ` or ` + "`/C:/Windows/x`" + `.
`

// cdpPage is `help cdp` — when to drive a real browser through termcp at all.
//
// The gap this closes is a CHOICE gap, not a syntax one: an agent that has its own
// browser tool has no reason to switch unless the page says what only this one gives —
// a browser somebody deliberately exposed, with its own cookies and logins, and a frame
// stream it can read back. Without that sentence the tool exists and is never reached for.
const cdpPage = `cdp — a real browser, and when to use this instead of your own

WHAT IT IS. ` + "`open <s> cdp http://127.0.0.1:9222`" + ` attaches to a Chrome already running with
--remote-debugging-port; ` + "`call <s> cdp:1@<target> $F`" + ` sends one DevTools method and returns
its result. It is the same protocol your own browser tool speaks — the difference is
WHOSE browser it is.

USE THIS ONE WHEN:
  the browser was deliberately exposed for this — the operator started it with
    --remote-debugging-port and told you the address. That browser has a profile with
    cookies and logins, and a tool that launches its own profile is logged out of
    everything, so whose profile it is decides what the answer means.

  you are debugging what that PROFILE sees: its extensions, its zoom, its cache — the
    one you started, or the one the operator handed you.
  the value is a real network stack: a site that fails behind your proxy works here.
  you need the tab to stay open between calls — a session outlives your turn.

WHEN NOTHING ANSWERS THERE: the reply is 500 connection_failed carrying the URL and the
far end's own dial error (dial tcp 127.0.0.1:9222: connect: connection refused) — the
same wording every peer door uses (help mcp) — so a browser that is not listening names
the port to check rather than blaming ssh.

WHAT THIS IS NOT: a door into the person's Web UI. The UI is theirs, it is going behind
its own authentication, and a browser you can drive is a browser whose session you are.
Never ask for their debug port, and never treat "read the page they are looking at" as a
capability you have — the words on that page come from help ui, which is checked
against the UI's own assets at build time.

USE YOUR OWN TOOL WHEN the browser is disposable: a page you only need to scrape once,
with no identity attached. Attaching to a person's browser is a privilege, not a
shortcut.

THE SHAPE THAT WORKS — the arguments ARE the frame, with no name and no quoting:

  connect internal                                    # use the returned session id for <s>
  open <s> cdp http://127.0.0.1:9222                   # ls <s> cdp:1 shows the targets
  open <s> cdp:1 --target <targetId>                   # pick one; it becomes cdp:1@<id>
  call <s> cdp:1@<id>   vars:{"method":"Runtime.evaluate",
                              "params":{"expression":"document.title","returnByValue":true}}

A call that writes no $ at all takes the table AS the frame, in ONE of two spellings: one object in
args is the frame itself (args:[{…}]), or the named entries (args as an
object, vars) merge into the frame key for key. They do not combine: an args array
holding one object IS the frame, so a name beside it has nowhere to go and is refused as
unreferenced. That is the whole reason the rule exists: a DevTools call is JSON, and JSON inside
a shell line has to be escaped against a grammar that also owns $ and |. Write the
arguments a client would send and stop there.

  call <s> cdp:1@<id> $F  vars:{"F":{…}}    the same, with a NAME — for one table reused
                                            across calls
  call <s> mcp:1 <tool>   args:[{…}]        an MCP tool's arguments, positional

A frame written as a quoted string ("{\"method\":…}") fails at the quote, and the reply
names the byte it choked on; that failure is 53 of the counted ones in
` + "`help best-practices --errors`" + `.

READING THE RESULTS: the reply is the method's result, and the frames themselves are a
peer stream — ` + "`read <s> cdp:1@<id>`" + ` walks them with a cursor (` + "`--since`" + ` for a position,
` + "`--at FRAME`" + ` to render one), so a chatty page does not have to fit in one reply.
`
