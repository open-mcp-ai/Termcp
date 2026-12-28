package directive

// The summary table: one line per flag, for the verbs that have a page.
//
// WHY IT EXISTS. `help <verb>` answered with the whole page — `help read` is 10683
// bytes — and there was no way to ask a smaller question. A caller who wants to know
// what `--grep` takes pays for the essay, every time, and the verbs whose pages are
// longest are the ones with the most flags to ask about.
//
// The page is not the problem: it is the best writing in this codebase, and the
// reason a caller can learn the surface from `help` alone. What was missing was a way
// to make it opt-in. So `help <verb>` is the template plus this table, and
// `help <verb> --all` is the page, unchanged.
//
// A FLAG WITH NO LINE HERE IS NOT AN ERROR. The table falls back to the full page
// when a verb has no entries at all, so a verb migrates one at a time and a verb that
// has not migrated behaves exactly as it did. What must not happen is a verb that
// renders a table with holes in it, which is why the test asserts that every flag of a
// verb WITH entries has one: the failure mode of a hand-kept list is silence.
//
// Each line is the answer to "what does this flag take, and what happens if I get it
// wrong", not a restatement of the flag's name.
var flagSummaries = map[string]map[string]string{
	"open": {
		"argv":        "command and arguments; put this last, or later flags may become program arguments",
		"pty":         "allocate a terminal even with --argv; a PTY does not report a command exit code",
		"pipe":        "open a pipe (the default with --argv) instead of an interactive terminal",
		"name":        "label the new channel; the label must not already be in use",
		"on-exit":     "pipe process exit: keep its output readable (default) or close the channel",
		"rows":        "terminal height in rows (1-4096)",
		"cols":        "terminal width in columns (1-4096)",
		"size":        "terminal geometry as rows x columns, e.g. 24x80",
		"local-port":  "listening port (1-65535). Omit for a free port on local and dynamic forwards",
		"remote-host": "destination host for a local or remote forward",
		"remote-port": "destination port for a local or remote forward (1-65535)",
		"bind-host":   "local forward: address to listen on here (default 127.0.0.1)",
		"local-host":  "remote forward: address to listen on at the target (default 127.0.0.1)",
		"remote":      "forward from a listener on the target instead of on this host",
		"dynamic":     "create a local SOCKS5 listener on loopback",
		"target":      "CDP: attach to the tab with this target ID on the named connection",
		"channel":     "open ext: start this declared channel of the template instead of the default one",
		"all":         "open ext: return the whole reference instead of the short description — after the extension name (`open ext <name> --all`); not the template: that is get ext <name> --template",
	},
	"read": {
		"from-line":  "start at a complete line; returned lines keep their real numbers",
		"tail":       "the last N lines of the window instead of the first",
		"cursor":     "byte offset to resume from (end+1 of the last Content-Range)",
		"grep":       "filter BEFORE the window; each match keeps its real line number",
		"grep-limit": "cap matches (default 200, range 1-5000 for file searches)",
		"until": "wait for this regex or preset instead of returning at once. " +
			"`exit` reads the shell's own OSC 133 completion marker, which a shell emits only with integration — `help run` lists the emitters and what a shell without one does. " +
			"`prompt` is a guess about a shape — line endings on $ # > % ❯ ➜ λ, powerline separators or box drawing, " +
			"optional colour reset — so a theme outside that set never matches and the call spends its whole window: " +
			"pass your own regex when the preset misses",
		"screen":   "the screen, not the log: rows as displayed, plus Cursor and Alt-Screen (valueless)",
		"top":      "with --screen: the first row of the page, in the model's row numbering",
		"rows":     "with --screen --top: how many rows the page holds (default: the screen height)",
		"stream":   "which bytes: o = stdout only, e = stderr only, all = both (the default), and the other is reported as omitted",
		"encoding": "the charset of these bytes; without it a non-UTF-8 window is refused rather than guessed",
		"raw":      "the bytes as they arrived: no ANSI stripping on a window, no escape-decoding on --at, no \\n escaping on a file read (valueless)",
		"lines":    "on a file read: number each line from the file's own first line (valueless)",
		"frame":    "read one JSON-RPC frame; advances only when the frame was complete (valueless)",
		"since":    "on a peer: the frame history after N — does not consume",
		"at":       "page inside one frame, named by its number",
		"offset":   "where to start: a channel's byte position (the same as --cursor), a file read's bytes, or the frame named by --at",
		"bytes":    "how many bytes this call reads: the frame paged by --at (4 KB default), a file read, or a pipe source",
		"reader":   "registered reader id to consume from; keeps its own cursor independent of the default reader",
		"mode":     "on a file read: text (default), hex for bytes, or file to download to --local-path",
		"local-path": "on a download: where the bytes land, on THIS machine; only with --mode file. `write` refuses it — " +
			"bytes going in come from --data or a pipeline",
		"wait":    "spend the whole timeout on an empty window instead of ending it when the stream goes quiet (valueless)",
		"depth":   "directory levels to walk (1-10, default 1 for listings and 5 for searches)",
		"limit":   "directory entries to return (1-10000, default 200)",
		"name":    "search FILE NAMES: a glob matched against the base name at any depth (`*.log`)",
		"glob":    "limit which files --grep searches (`*.go`); a pattern with `/` matches the full path",
		"context": "lines on each side of a file match (0-20, default 0)",
	},
	// THE PROFILE FIELDS ARE SHARED BETWEEN create AND edit, so their tables are empty on
	// purpose: every flag is answered from sharedFlagSummaries below, and marking the verb
	// as migrated is what makes `help create` print a table instead of a bare name list.
	"create": {},
	"edit":   {},
	// apply has NO flags at all — its two forms differ by naming an extension or not —
	// so the table is empty on purpose, which is not the same as not migrated yet.
	"apply": {},
	// write's own table. It holds --verify because that is the verb that accepts it: the
	// line lived under `read`, where a caller looking for "did my bytes land" would never
	// find it and `help read` advertised a flag it refuses.
	//
	// EVERY OTHER FLAG IS ANSWERED HERE TOO, and that is a correction: the table used to
	// hold --verify alone, so `help write` printed eleven flags with a blank beside each
	// one — the reply said nothing where a caller was asking what to type. Two of the
	// blanks were worse than blank: --mode and --op were answered from the shared table
	// with their `read` and `create` meanings ("pipe (a program), pty (a terminal)" and
	// "`create <session> file`: link"), describing a verb this one is not.
	"write": {
		"verify": "read the bytes back and compare their sha256 to what was written",
		"data":   "the bytes to write; escapes decode by --mode. Refused on the right of a | — the left side supplies the bytes there",
		"mode": "how --data is decoded: text (default), hex (hex pairs, an optional hex: prefix " +
			"trimmed), or raw",
		"offset":    "where in the file to start writing",
		"length":    "how many bytes to write from --data",
		"size":      "with --op truncate: the size to cut the file to",
		"uid":       "with --op chown: the owner to set",
		"gid":       "with --op chown: the group to set",
		"atime":     "with --op chtimes: the access time",
		"mtime":     "with --op chtimes: the modification time",
		"op":        "what to do instead of writing bytes: chmod, chown, chtimes, truncate, statvfs or replace",
		"old-text":  "with --op replace: the text to find; must match EXACTLY once, or nothing is written",
		"new-text":  "with --op replace: what --old-text becomes; an empty value deletes the match",
		"recursive": "with --data holding a JSON object of path to content: write a whole directory tree, up to the declared caps",
		"dry-run": "with --recursive: answer what the batch would write and write nothing. " +
			"A single-file write refuses it, since it has nothing to preview — the `term` tool's " +
			"`dry_run: true` argument checks the line instead",
		"local-path": "REFUSED here by name: bytes going IN come from --data or a pipeline. " +
			"It is `read --mode file`'s flag, and calling it an unknown flag would send a " +
			"caller looking for a typo instead of at the rule",
	},
}

// FlagSummary returns the one-line summary for one flag of one verb, if it has one.
func FlagSummary(op, flag string) (string, bool) {
	if byFlag, ok := flagSummaries[op]; ok {
		if line, ok := byFlag[flag]; ok {
			return line, true
		}
	}
	line, ok := sharedFlagSummaries[flag]
	return line, ok
}

// sharedFlagSummaries is the table for flags that mean the same thing on more than one
// verb. `create` and `edit` take the same forty profile fields — a host's `--jump-host`
// does not change meaning because the entry already existed — and two copies of forty
// lines is the kind of duplication that ends with one of them being wrong.
//
// A VERB'S OWN TABLE STILL WINS, so a verb that means something else by a shared name
// (`read --grep`, `open --target`) keeps its own line. A verb renders this table only
// after it has been marked as migrated (an entry in flagSummaries), which is why `create`
// and `edit` have empty ones.
var sharedFlagSummaries = map[string]string{
	// a host profile
	"name":                 "what it is called: letters, digits, `_` and `-`, up to 64 bytes",
	"host":                 "address or name of the machine to dial",
	"user":                 "login user on that machine",
	"port":                 "SSH port (1-65535, default 22)",
	"password":             "login password; write-only, never echoed back by ls or get",
	"private-key":          "key file on THIS machine to authenticate with",
	"key-passphrase":       "passphrase for --private-key; write-only",
	"keyboard-interactive": "the host asks during the handshake (a one-time code); connect parks at 202 until `auth` answers (valueless)",
	"trust-unknown-host":   "accept a host key on first sight (valueless). Without it an unknown key is refused",
	"known-hosts":          "a known_hosts file to verify the host key against",
	"dial-timeout-seconds": "seconds to wait for the connection and handshake (1-600, default 30)",
	"proxy":                "SOCKS5 proxy URL to dial the SSH connection through",
	"description":          "free text for the person reading the host list",
	"default-shell":        "shell to assume for channels on this host",
	"default-mode":         "pty or pipe for channels on this host",
	"default-approval":     "start sessions here with Review on (valueless)",
	"source":               "copy an existing profile: --source prod --name staging",
	// a bastion
	"jump-host":           "a bastion in front of the target; deeper hops exist only in the file shape",
	"jump-user":           "login user on the bastion",
	"jump-port":           "SSH port on the bastion (1-65535, default 22)",
	"jump-password":       "password on the bastion; write-only",
	"jump-private-key":    "key file for the bastion",
	"jump-key-passphrase": "passphrase for --jump-private-key; write-only",
	// an extension
	//
	// THE FIELD FLAGS ARE NOT HERE ANY MORE, and their absence is the record: --command,
	// --allow, --resident and the rest were deleted when the extension became a document,
	// and a summary line for a flag no verb accepts describes something that cannot be typed.
	// The same names live on as TOML keys, documented in `help ext --all`, which is where a
	// caller writing a document looks.
	"target":   "the connection everything it does travels through; internal = this machine",
	"mode":     "pipe (a program), pty (a terminal), or a template's own shape",
	"template": "the TOML a repository ships, holes and all; --values fills them",
	"values":   "JSON that fills the template's holes; replacing the template keeps them",
	// --apply IS GONE with the verb it became: `apply ext [<name>]`. A flag summary for a flag
	// no verb accepts is a description of something that cannot be typed.
	"old-text": "edit ext: the text to find in the document; must match EXACTLY once, or nothing is written",
	"new-text": "edit ext: what --old-text becomes; an empty value deletes the match",
	// the file shapes
	"op":        "`create <session> file`: link, and nothing else (mkdir is the default action)",
	"link-path": "declared and REFUSED: the path you type IS the link (`--target` is what it points at)",
}

// HasSummaries reports whether a verb has a summary table at all, which is the
// difference between "render the table" and "this verb has not migrated yet".
func HasSummaries(op string) bool {
	_, ok := flagSummaries[op]
	return ok
}

// SummaryExample is the one line a caller copies to get started, per verb. It is
// separate from the table because an example is not a flag and does not belong in a
// column of them.
var summaryExamples = map[string]string{
	"read":  "read a1f3:1 --grep 'error|fail' --tail 5        # the last 5 failures, with line numbers",
	"run":   `run a1f3:1 $1                                 # one line, one wait; args: ["ls -la"]`,
	"input": `input a1f3:1 $1                               # type without submitting; args: ["echo hi"]`,
	"key":   "key a1f3:1 enter                              # submit what was typed",
	// THE EXAMPLE IS THE SPELLING THAT WORKS: a frame written into the line is refused, so
	// both peer examples carry the arguments the way they actually travel.
	"call": `call a1f3 mcp:1 ping                          # a tool; args: [{"a":1}]` + "\n" +
		`call a1f3:1 $1                                # a raw frame, from args`,
	"open":    "open a1f3 --pty --argv bash                   # a second channel on a session",
	"connect": "connect internal --name build                 # a session, then `ls` shows it",
	"close":   "close a1f3:1                                  # one channel; the session stays",
	"write":   `write a1f3:1 file app.log --data "line\n"     # overwrite the file from byte 0`,
	"get":     "get a1f3:1 file app.log                          # its stat, not its bytes; `read` is the windowed one",
	"ls":      "ls                                           # everything this instance holds",
	// THE REST OF THE VOCABULARY, because an error is exactly where a caller who does not
	// know the shape ends up (issue #317): a verb with no example sent nothing at all, so
	// `run --bogus` was told "unknown flag" and left to guess the right line.
	"rm":     "rm a1f3 --dry-run                            # what would be erased; drop the flag to do it",
	"create": "create host prod --host 10.0.0.5 --user deploy   # a saved profile",
	"edit":   "edit host prod --port 2222                    # change one field",
	"apply": "apply ext                              # every template: rebuild what moved, forget what left\n" +
		"apply ext myserver                      # one template, and that one is asked to come up again",
	"help":   "help run --all                               # the whole page for one verb",
	"notify": `notify --level warn "deploy needs a key"      # reach the human in the Web UI`,
	"auth":   `auth a1f3 --answer $1                          # the code a keyboard-interactive connect asked for`,
	"reader": "reader a1f3:1                                 # a cursor from now, no replay",
	"resize": "resize a1f3:1 40 120                          # a pty follows the size",
	"span":   "span a1f3:1                                   # byte and line ranges of channel output",
}

// SummaryExample returns the worked example for a verb, if it has one.
func SummaryExample(op string) (string, bool) {
	line, ok := summaryExamples[op]
	return line, ok
}
