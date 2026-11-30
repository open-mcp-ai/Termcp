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
		"rows":        "terminal height in rows",
		"cols":        "terminal width in columns",
		"size":        "terminal geometry as rows x columns, e.g. 24x80",
		"local-port":  "listening port of a forward; 0 picks a free port for local and dynamic forwards only",
		"remote-host": "destination host for a local or remote forward",
		"remote-port": "destination port for a local or remote forward",
		"bind-host":   "local forward: address to listen on here (default 127.0.0.1)",
		"local-host":  "remote forward: address to listen on at the target (default 127.0.0.1)",
		"remote":      "forward from a listener on the target instead of on this host",
		"dynamic":     "create a local SOCKS5 listener on loopback",
		"target":      "CDP: attach to the tab with this target ID on the named connection",
		"channel":     "open ext: start this declared channel of the template instead of the default one",
		"all":         "open ext: return the full template instead of the short description",
	},
	"read": {
		"from-line":  "start at a complete line; returned lines keep their real numbers",
		"tail":       "the last N lines of the window instead of the first",
		"cursor":     "byte offset to resume from (end+1 of the last Content-Range)",
		"grep":       "filter BEFORE the window; each match keeps its real line number",
		"grep-limit": "cap the matches (default 200); the reply reports the true total",
		"until": "wait for this regex or preset instead of returning at once. " +
			"`exit` reads the shell's own OSC 133 marker (bash/zsh/fish with shell integration; PowerShell does not send it). " +
			"`prompt` is a guess about a shape — line endings on $ # > % ❯ ➜ λ, powerline separators or box drawing, " +
			"optional colour reset — so a theme outside that set never matches and the call spends its whole window: " +
			"pass your own regex when the preset misses",
		"screen":   "the screen, not the log: rows as displayed, plus Cursor and Alt-Screen (valueless)",
		"top":      "with --screen: the first row of the page, in the model's row numbering",
		"rows":     "with --screen --top: how many rows the page holds (default: the screen height)",
		"stream":   "o = stdout only, e = stderr only; default is both, and the other is reported as omitted",
		"encoding": "the charset of these bytes; without it a non-UTF-8 window is refused rather than guessed",
		"raw":      "the bytes as they arrived: no ANSI stripping on a window, no escape-decoding on --at, no \\n escaping on a file read (valueless)",
		"lines":    "on a file read: number each line from the file's own first line (valueless)",
		"frame":    "read one JSON-RPC frame; advances only when the frame was complete (valueless)",
		"since":    "on a peer: the frame history after N — does not consume",
		"at":       "page inside one frame, named by its number",
		"offset":   "byte offset inside the frame named by --at",
		"bytes":    "page size for --at (4 KB default)",
		"reader":   "registered reader id to consume from; keeps its own cursor independent of the default reader",
		"mode":     "on a file read: text (default), hex for bytes, or file to download to --local-path",
		"local-path": "on a download: where the bytes land, on THIS machine; only with --mode file. `write` refuses it — " +
			"bytes going in come from --data or a pipeline",
		"wait":    "spend the whole timeout on an empty window instead of ending it when the stream goes quiet (valueless)",
		"verify":  "read the bytes back and compare their sha256 to what was written",
		"depth":   "on a directory read: levels to walk, 1 by default and 5 at most; a SEARCH defaults to 5",
		"limit":   "on a directory read: entries to return, 200 by default and 2000 at most",
		"name":    "search FILE NAMES: a glob matched against the base name at any depth (`*.log`)",
		"glob":    "limit which files --grep searches (`*.go`); a pattern with `/` matches the full path",
		"context": "lines kept around each match, like grep -C: 0 by default and 5 at most",
	},
}

// FlagSummary returns the one-line summary for one flag of one verb, if it has one.
func FlagSummary(op, flag string) (string, bool) {
	byFlag, ok := flagSummaries[op]
	if !ok {
		return "", false
	}
	line, ok := byFlag[flag]
	return line, ok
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
	"read":    "read a1f3:1 --grep 'error|fail' --tail 5        # the last 5 failures, with line numbers",
	"run":     `run a1f3:1 $1                                 # one line, one wait; args: ["ls -la"]`,
	"input":   `input a1f3:1 $1 -- args ["echo hi"]           # type without submitting`,
	"key":     "key a1f3:1 enter                              # submit what was typed",
	"send":    "send a1f3:1 {\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}",
	"call":    `call a1f3:1 mcp:1 ping {"a":1}                 # a tool on a mounted peer`,
	"open":    "open a1f3 --pty --argv bash                   # a second channel on a session",
	"connect": "connect internal --name build                 # a session, then `ls` shows it",
	"close":   "close a1f3:1                                  # one channel; the session stays",
	"write":   `write a1f3:1 file app.log --data "line\n"     # append bytes to a file`,
	"get":     "get a1f3:1 file app.log --tail 20             # read part of a file",
	"ls":      "ls                                           # everything this instance holds",
	// THE REST OF THE VOCABULARY, because an error is exactly where a caller who does not
	// know the shape ends up (issue #317): a verb with no example sent nothing at all, so
	// `run --bogus` was told "unknown flag" and left to guess the right line.
	"rm":     "rm a1f3 --dry-run                            # what would be erased; drop the flag to do it",
	"create": "create host prod --host 10.0.0.5 --user deploy   # a saved profile",
	"edit":   "edit host prod --port 2222                    # change one field",
	"help":   "help run --all                               # the whole page for one verb",
	"notify": `notify --level warn "deploy needs a key"      # reach the human in the Web UI`,
	"reader": "reader a1f3:1 --register                      # a cursor from now, no replay",
	"resize": "resize a1f3:1 --rows 40 --cols 120             # a pty follows the size",
	"span":   "span a1f3:1 --from 120 --to 480               # bytes between two cursors",
}

// SummaryExample returns the worked example for a verb, if it has one.
func SummaryExample(op string) (string, bool) {
	line, ok := summaryExamples[op]
	return line, ok
}
