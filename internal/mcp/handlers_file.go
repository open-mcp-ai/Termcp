package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/open-mcp-ai/termcp/mcp"
	pkgsftp "github.com/pkg/sftp"

	"github.com/open-mcp-ai/termcp/internal/clock"
	filesftp "github.com/open-mcp-ai/termcp/internal/sftp"
	"github.com/open-mcp-ai/termcp/internal/task"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

func (s *Server) handleFileRead(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	remotePath := getString(args, "remote_path", "")
	offset := int64(getFloat64(args, "offset", 0))
	length := int64(getFloat64(args, "length", 0))
	mode := getString(args, "mode", "text")
	localPath := getString(args, "local_path", "")
	// `--encoding` ON A FILE READ WAS ACCEPTED AND IGNORED, which is worse than refused:
	// the caller named the interpretation and was handed a different one. A PowerShell
	// 5.1 log is UTF-16LE with a BOM by default, so this was the ordinary case on
	// Windows and not an edge one (issue #177).
	charset := getString(args, "charset", "")
	// --raw answers "read me this file" instead of "give me a value". Text mode escapes
	// newlines so the reply survives being pasted back into `--data`; that is wrong for
	// reviewing a config, where the whole file became one line (issue #248).
	raw := getBool(args, "raw", false)
	// --lines NUMBERS EACH LINE, which is what a caller reviewing a config needs before
	// it can say "change line 14" — a line number is an address the next `--from-line`
	// or `replace` call can use, and counting them by hand is the error it prevents.
	numbered := getBool(args, "lines", false)

	if remotePath == "" {
		return toolError(CodeInvalidArgument, "%s", remotePathRequired), nil
	}
	if mode != "text" && mode != "hex" && mode != "file" {
		return toolError(CodeInvalidArgument, "%s", `mode must be "text", "hex", or "file"`), nil
	}
	if getBool(args, "lines", false) && (mode == "hex" || mode == "file") {
		return toolError(CodeInvalidArgument, "%s", "lines applies to text reads; hex counts bytes and file mode writes a local file"), nil
	}
	if sessionID == "" {
		return toolError(CodeInvalidArgument, "%s", "session_id required"), nil
	}

	sftpCli, releaseTransport, bad := s.sftpClientContext(ctx, sessionID)
	if bad != nil {
		return bad, nil
	}

	// A DOWNLOAD TO A LOCAL PATH IS A TRANSFER, AND A TRANSFER IS ASYNC (#158). The
	// reply cannot carry the bytes — they go to a file — so there is nothing lost by
	// answering with a receipt, and a caller behind a watchdog gets to keep its turn.
	if mode == "file" && localPath != "" {
		taskCtx, cancel := context.WithCancel(context.Background())
		t := s.tasks.Start(task.Download, sessionID, remotePath, localPath, cancel)
		go func() {
			defer sftpCli.Close()
			defer releaseTransport()
			if info, statErr := sftpCli.StatFile(remotePath); statErr == nil {
				t.SetTotal(info.Size)
			}
			n, err := sftpCli.ReadToLocalProgress(taskCtx, remotePath, localPath, offset, length, t.Add)
			if err == nil {
				t.SetTotal(n)
			}
			s.tasks.Finish(t.ID(), err)
		}()
		return jsonResult(map[string]any{
			"ok":          true,
			"accepted":    true,
			"task_id":     t.ID(),
			"status":      string(task.Running),
			"kind":        string(task.Download),
			"bytes_total": getFloat64(args, "length", 0),
			"remote_path": remotePath,
			"local_path":  localPath,
			"next":        "get task " + t.ID() + "   (give the call a `timeout` and it waits)",
		}), nil
	}

	defer sftpCli.Close()
	defer releaseTransport()

	// CROSS-FILE SEARCH (#357 §1.1). `--grep` on a file read used to parse and then be
	// dropped: the caller named a filter and the whole file came back, which is the one
	// answer shape this project refuses to ship. It now means the same thing on a file as
	// on a directory — match the lines, render `path:line:text` — and `--name` answers the
	// other question, "which paths are called this".
	if slot, searched := s.fileSearch(ctx, sftpCli, args, sessionID, remotePath, charset, mode); searched {
		return slot, nil
	}

	result, err := sftpCli.ReadFile(remotePath, offset, length, mode, localPath, charset, raw, numbered)
	if err != nil {
		// A DIRECTORY IS A LISTING, NOT A FAILED READ (#340).
		//
		// `read <session> file <path>` is how a caller asks "what is at this path", and
		// it does not always know whether the path is a file: the answer used to be a
		// 400 that said "is a directory" and named `run ls` as the alternative, which
		// is a text the caller then has to parse. The listing is the answer to the
		// question that was asked — with the entry cap and depth the caller passed, so
		// a repository with a checked-in dependency tree does not arrive whole.
		if errors.Is(err, filesftp.ErrIsDirectory) {
			// ONE LEVEL BY DEFAULT, because "what is in this directory" is the question a
			// listing answers; a SEARCH is the one that walks (see searchDepth).
			listing, lerr := sftpCli.ListDir(remotePath, dirLimit(args), dirDepth(args))
			if lerr != nil {
				return fileErr(lerr, remotePath), nil
			}
			out := toMap(listing)
			out["is_dir"] = true
			out["ok"] = true
			return jsonResult(out), nil
		}
		return fileErr(err, remotePath), nil
	}
	return jsonResult(toMap(result)), nil
}

// fileSearch answers a `--grep`/`--name` file read, or reports that this read is not one.
//
// THE MODE IS CHECKED FIRST: a search answers with TEXT, so `--mode hex` or `--mode file`
// beside it is two different requests in one call, and the refusal names the flag that has
// to go. Silently ignoring the mode would answer the search and drop the mode, which is the
// failure this function exists to end.
func (s *Server) fileSearch(ctx context.Context, cli *filesftp.Client, args map[string]any,
	sessionID, remotePath, charset, mode string) (*mcp.CallToolResult, bool) {
	pattern := getString(args, "pattern", "")
	nameGlob := getString(args, "name", "")
	fileGlob := getString(args, "glob", "")
	// PRESENT-BUT-EMPTY IS NOT ABSENT, and the difference matters here: an empty pattern
	// matches every line, so `--grep ''` would return the whole file while looking like a
	// filter. The DSL keeps the two apart (an explicit `--grep ''` sets the argument, an
	// omitted flag does not), so this is the one place that can refuse it.
	if v, ok := args["pattern"]; ok && v == "" {
		return toolError(CodeInvalidArgument, "%s",
			"`--grep ''` is an empty pattern, and an empty pattern matches every line — it would return the "+
				"whole file dressed as a search. Give it a regular expression, or read the file without --grep."), true
	}
	if v, ok := args["name"]; ok && v == "" {
		return toolError(CodeInvalidArgument, "%s",
			"`--name ''` is an empty glob, and an empty glob matches every path — it would list the tree dressed as "+
				"a search. Give it a pattern (`--name '*.log'`), or read the directory without --name."), true
	}
	if pattern == "" && nameGlob == "" {
		// `--glob`/`--context` WITHOUT a question are refused too: they select what to
		// search, and there is nothing to select for. Accepting them here would repeat
		// the exact bug this change fixes, one flag over.
		if fileGlob != "" || int(getFloat64(args, "context", 0)) > 0 || int(getFloat64(args, "grep_limit", 0)) > 0 {
			return toolError(CodeInvalidArgument, "%s",
				"`--glob`, `--context` and `--grep-limit` select or shape a SEARCH, and this call names neither: "+
					"add `--grep RE` to search contents, or `--name GLOB` to search paths. Without one they would "+
					"be accepted and change nothing."), true
		}
		return nil, false
	}
	if mode != "" && mode != "text" {
		return toolError(CodeInvalidArgument, "%s",
			"a search answers with text, so `--mode "+mode+"` and `--grep`/`--name` cannot ride in one call. "+
				"Drop the mode to search, or drop the search to read the "+mode+"."), true
	}
	info, statErr := cli.StatFile(remotePath)
	if statErr != nil {
		return fileErr(statErr, remotePath), true
	}
	f, bad := parseFileSearch(pattern, nameGlob, fileGlob,
		int(getFloat64(args, "context", 0)), int(getFloat64(args, "grep_limit", 0)), !info.IsDir)
	if bad != nil {
		return bad, true
	}
	var (
		lines   []string
		trailer *searchTrailer
		err     error
	)
	if info.IsDir {
		lines, trailer, err = s.searchRemoteTree(ctx, cli, sessionID, remotePath, charset, f, dirLimit(args), searchDepth(args))
	} else {
		lines, trailer, err = s.searchRemoteFile(cli, remotePath, charset, f)
	}
	if err != nil {
		return fileErr(err, remotePath), true
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l)
		b.WriteString("\n")
	}
	// THE TRAILER IS ALWAYS PRESENT, even with no matches: "0 match(es) in 12 files, depth
	// 2" is the difference between searching and not looking, and the caller cannot
	// derive it from an empty body.
	b.WriteString(trailer.line())
	return &mcp.CallToolResult{Content: []mcp.Content{mcp.NewTextContent(b.String())}}, true
}

// dirLimit and dirDepth read the two sizes a directory LISTING takes.
//
// THEY ARE THE CALLER'S, WITH A DEFAULT AND NO CEILING. `--limit` bounds how many rows
// come back and `--depth` how many levels are walked; a caller that names a number gets
// that number. The clamps that used to be here (2000 rows, 5 levels) were this server
// deciding how much of a tree a caller could look at, and the collision they prevented is
// already handled twice over: the reply says what was withheld (`truncated`,
// `directories_not_walked`), and the slot's byte window bounds what lands in a context.
// A ceiling on top of a report is a second opinion the caller cannot argue with.
//
// A SEARCH IS THE OTHER SHAPE and keeps its own default and ceiling (searchDepth): it is
// asked to find something, so stopping at one level would answer "0 matches" about a tree
// that has them. Two shapes, two functions — passing one of them for both is what made
// `read <dir>` walk five levels while the help page promised one.
func dirLimit(args map[string]any) int {
	n := int(getFloat64(args, "limit", 0))
	if n <= 0 {
		return 200
	}
	return n
}

func dirDepth(args map[string]any) int {
	n := int(getFloat64(args, "depth", 0))
	if n <= 0 {
		return 1
	}
	return n
}

func (s *Server) handleFileWrite(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	remotePath := getString(args, "remote_path", "")
	// A POINTER ALL THE WAY DOWN, because absence and 0 are different requests:
	// "no offset" means replace the file, "offset 0" means overwrite from the first
	// byte. They shared the value 0 once, and the destructive one was the default.
	offset := int64PtrFromArgs(args, "offset")
	data := getString(args, "data", "")
	mode := getString(args, "mode", "")

	switch mode {
	case "", "text", "hex", "raw":
	default:
		return toolError(CodeInvalidArgument, "%s",
			"unknown mode "+strconv.Quote(mode)+": it is the ENCODING of --data, one of text, hex, raw. "+
				"(Permissions are not this flag: use --op chmod --mode 0755.)"), nil
	}

	if remotePath == "" {
		return toolError(CodeInvalidArgument, "%s", remotePathRequired), nil
	}
	if rawSrc, ok := args["copy_src"].(map[string]any); ok {
		return s.replayApprovedCopy(ctx, sessionID, remotePath, rawSrc)
	}
	if data == "" {
		return toolError(CodeInvalidArgument, "%s", "data required"), nil
	}

	sftpCli, releaseTransport, bad := s.sftpClientContext(ctx, sessionID)
	if bad != nil {
		return bad, nil
	}
	defer sftpCli.Close()
	defer releaseTransport()

	// A DIRECTORY TARGET IS A DIFFERENT OPERATION, and it has to say so (#340).
	//
	// `write` carries ONE payload: --data is the bytes of one file, and a directory
	// has no bytes of its own. So a directory is refused BY NAME rather than opened
	// and failed deep inside the write, and the refusal names the two ways to write
	// several files — one statement per file in a single cmd (one call, one slot
	// each), or --recursive with a JSON object of path→content.
	if fi, serr := sftpCli.StatFile(remotePath); serr == nil && fi.IsDir && !getBool(args, "recursive", false) {
		return toolError(CodeInvalidArgument, "%s", dirWriteRefusal(remotePath)), nil
	}
	if getBool(args, "recursive", false) {
		return s.writeTree(ctx, sftpCli, sessionID, remotePath, data, mode, getBool(args, "dry_run", false), getBool(args, "verify", false)), nil
	}

	rep, err := sftpCli.WriteFile(remotePath, offset, data, mode, "", 0, 0)
	if err != nil {
		if errors.Is(err, filesftp.ErrIsDirectory) {
			return toolError(CodeInvalidArgument, "%s", dirWriteRefusal(remotePath)), nil
		}
		return fileErr(err, remotePath), nil
	}
	// THE RECEIPT HAS TO PROVE THE BYTES (issue #302). `bytes_written: 542` next to an
	// echo of the payload as typed was indistinguishable from `bytes_written: 541` next
	// to a text mode that turned one `\n` into a newline, and a caller cannot compare an
	// echo to its own input when the echo re-escapes what it wrote. So the reply carries
	// the SHA256 of the bytes that actually landed, and — only when text mode rewrote
	// something — a count of what it rewrote.
	out := map[string]any{"ok": true, "bytes_written": rep.BytesWritten}
	if rep.SHA256 != "" {
		out["sha256"] = rep.SHA256
	}
	if rep.Decoded != "" {
		out["decoded"] = rep.Decoded + "; the file holds these bytes, not the payload as typed — --mode raw writes the characters verbatim"
	}
	// --verify MAKES THE FAR SIDE PROVE IT (#357 §1.4). A byte count next to a hash the
	// caller cannot check is still a claim: the file could have been truncated by the
	// transfer, written to a different path, or changed by something else on the host
	// between the write and the read. Only reading the bytes back settles it, and the
	// value of that is exactly the case a caller cannot do locally — "did the copy arrive
	// intact on the other machine".
	if getBool(args, "verify", false) {
		verified, detail := s.verifyRemoteWrite(sftpCli, remotePath, offset, rep)
		for k, v := range detail {
			out[k] = v
		}
		if !verified {
			// A FAILED VERIFICATION IS NOT A 200. The write did happen — which is why the
			// refusal is a distinct status and not "the write failed": the caller has to
			// know that the bytes are already on the host and that they do not match.
			return toolError(CodeOperationFailed, "%s",
				"the write landed but the read-back does not match it: "+getString(detail, "_mismatch", "the bytes differ")+
					". The file was written, so treat its contents as unknown rather than absent — re-read it with "+
					"`read <session> file "+remotePath+"` before deciding what to do."), nil
		}
	}
	return jsonResult(out), nil
}

// verifyRemoteWrite reads the file back and compares it, byte for byte, to what was just
// written.
//
// THE COMPARISON IS THE HASH, NOT THE LENGTH: two files can share a byte count and differ
// in content, and a length check would report success for a file filled with the right
// number of zeroes. The digest comes from the same helper the write used, so the two sides
// of the comparison cannot drift into different algorithms.
func (s *Server) verifyRemoteWrite(cli *filesftp.Client, remotePath string, offset *int64, rep filesftp.WriteReport) (bool, map[string]any) {
	detail := map[string]any{}
	info, err := cli.StatFile(remotePath)
	if err != nil {
		detail["_mismatch"] = "the file cannot be read back: " + firstLineOf(err.Error())
		return false, detail
	}
	detail["total_size"] = info.Size
	// THE SAME RANGE THAT WAS WRITTEN. A partial write (`--offset`) hashes only its own
	// block — the receipt's SHA256 is that block's, not the file's — so comparing against
	// the whole file would report a mismatch for a correct partial write. The hash is
	// streamed from the far side, so verifying a 2 GB file costs no memory here.
	start := int64(0)
	if offset != nil && *offset > 0 {
		start = *offset
	}
	got, n, err := cli.SHA256Range(remotePath, start, rep.BytesWritten)
	if err != nil {
		detail["_mismatch"] = "the file cannot be read back: " + firstLineOf(err.Error())
		return false, detail
	}
	detail["verified"] = got == rep.SHA256
	detail["sha256_on_host"] = got
	detail["bytes_on_host"] = n
	if got != rep.SHA256 {
		detail["_mismatch"] = fmt.Sprintf("wrote %s (%d bytes), the host has %s (%d bytes)",
			rep.SHA256, rep.BytesWritten, got, n)
	}
	return got == rep.SHA256, detail
}

// handleFileReplace performs an exact, unique, atomic replacement inside a file.
//
// WHY THIS EXISTS AT ALL: without it, changing one line of a config means reading the
// whole file and writing it back, which is both token-expensive and dangerous — the
// round trip loses anything that changed in between, and a partial write leaves a
// truncated file. The uniqueness rule is what makes it safe: the caller must describe
// the target precisely enough to match once.
func (s *Server) handleFileReplace(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	remotePath := getString(args, "remote_path", "")
	oldText := getString(args, "old_text", "")
	newText := getString(args, "new_text", "")

	if sessionID == "" {
		return toolError(CodeInvalidArgument, "%s", "session_id required"), nil
	}
	if remotePath == "" {
		return toolError(CodeInvalidArgument, "%s", remotePathRequired), nil
	}
	if oldText == "" {
		return toolError(CodeInvalidArgument, "%s", "old_text required; it must identify exactly one location"), nil
	}

	sftpCli, releaseTransport, bad := s.sftpClientContext(ctx, sessionID)
	if bad != nil {
		return bad, nil
	}
	defer sftpCli.Close()
	defer releaseTransport()

	rep, err := sftpCli.ReplaceInFileReport(remotePath, oldText, newText)
	if err != nil {
		return fileErr(err, remotePath), nil
	}
	// WHAT CHANGED, NOT ONLY HOW MANY BYTES (issue #357 §1.2). `bytes_written` confirms a
	// file was rewritten; `line` / `old` / `new` confirms which line landed without
	// re-reading the whole file to look.
	out := map[string]any{
		"ok":            true,
		"bytes_written": rep.Bytes,
		"remote_path":   remotePath,
		"line":          rep.Line,
	}
	if rep.Old != "" || rep.New != "" {
		out["diff"] = fmt.Sprintf("L%d: - %s | + %s", rep.Line, rep.Old, rep.New)
	}
	return jsonResult(out), nil
}

// remotePathRequired is the one refusal for a file request with no path: it names
// the missing word and shows the shape of a complete call, because "remote_path
// required" alone leaves the caller to guess where the path goes in the DSL.
const remotePathRequired = "remote_path is required: name the file after `file`, e.g. `read <session|host> file /tmp/app.log`"

func (s *Server) handleFileStat(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	remotePath := getString(args, "remote_path", "")

	if remotePath == "" {
		return toolError(CodeInvalidArgument, "%s", remotePathRequired), nil
	}

	sftpCli, releaseTransport, bad := s.sftpClientContext(ctx, sessionID)
	if bad != nil {
		return bad, nil
	}
	defer sftpCli.Close()
	defer releaseTransport()
	result, err := sftpCli.StatFile(remotePath)
	if err != nil {
		return fileErr(err, remotePath), nil
	}
	m := toMap(result)

	// A `USE:` HOST HAS NO SESSION TO BUILD A URL FROM (#237). The stat is a
	// property of the connection, so it answers; the download/upload urls are
	// addresses in the session REST surface, and inventing one for a target that has
	// no session would hand the caller a URL that 404s. Omitting them says what is
	// true: this answer came from a `use` connection.
	if _, isUse := s.parseUseHost(sessionID); isUse {
		m["use_host"] = true
		return jsonResult(m), nil
	}

	// Resolve for the echoed id and URLs; the SFTP client above already proved the
	// session exists and is running, so a failure here is only about the spelling.
	sess, bad := s.requireSession(sessionID)
	if bad != nil {
		return bad, nil
	}
	// Build the URLs and the echoed id from the RESOLVED session, never the
	// argument: a locator here would produce
	// /api/sessions/termcp://#<sid>/files/download, a URL containing '#' and '://'
	// that addresses nothing.
	sessID := sess.ID
	m["download_url"] = s.baseURL + "/api/sessions/" + sessID + "/files/download?path=" + url.QueryEscape(remotePath)
	m["upload_url"] = s.baseURL + "/api/sessions/" + sessID + "/files/upload"
	m["session_id"] = sessID
	return jsonResult(m), nil
}

// withFileSession resolves `session_id`, leases that session's SFTP engine and
// hands it to fn.
//
// The handlers in this file open with the same lines: read the session, refuse
// an empty one, lease the engine, and give back both the engine and the
// transport lease. Only the operation after that differs. Writing the set-up
// once is not about the line count — a handler that lost one of the two
// defers would leak a transport lease for the life of the connection, and the
// way to make that impossible is to have one place that writes them.
func (s *Server) withFileSession(ctx context.Context, args map[string]any,
	fn func(cli *filesftp.Client) (*mcp.CallToolResult, error)) (*mcp.CallToolResult, error) {
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	if sessionID == "" {
		return toolError(CodeInvalidArgument, "%s", "session_id required"), nil
	}
	cli, releaseTransport, bad := s.sftpClientContext(ctx, sessionID)
	if bad != nil {
		return bad, nil
	}
	defer cli.Close()
	defer releaseTransport()
	return fn(cli)
}

func (s *Server) handleFileDelete(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.withFileSession(ctx, request.GetArguments(), func(cli *filesftp.Client) (*mcp.CallToolResult, error) {
		remotePath := getString(request.GetArguments(), "remote_path", "")
		if remotePath == "" {
			return toolError(CodeInvalidArgument, "%s", remotePathRequired), nil
		}
		if err := cli.RemoveFile(remotePath); err != nil {
			return fileErr(err, remotePath), nil
		}
		return successResult(), nil
	})
}

func (s *Server) handleFileRename(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.withFileSession(ctx, request.GetArguments(), func(cli *filesftp.Client) (*mcp.CallToolResult, error) {
		args := request.GetArguments()
		fromPath := getString(args, "from_path", "")
		toPath := getString(args, "to_path", "")
		if fromPath == "" || toPath == "" {
			return toolError(CodeInvalidArgument, "%s", "from_path and to_path required"), nil
		}
		if err := cli.RenameFile(fromPath, toPath); err != nil {
			return fileErr(err, fromPath), nil
		}
		return successResult(), nil
	})
}

func (s *Server) handleFileMakeDir(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.withFileSession(ctx, request.GetArguments(), func(cli *filesftp.Client) (*mcp.CallToolResult, error) {
		remotePath := getString(request.GetArguments(), "remote_path", "")
		if remotePath == "" {
			return toolError(CodeInvalidArgument, "%s", remotePathRequired), nil
		}
		if err := cli.MakeDir(remotePath); err != nil {
			return fileErr(err, remotePath), nil
		}
		return successResult(), nil
	})
}

func (s *Server) handleGetFileURLs(_ context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	remotePath := getString(args, "remote_path", "")
	if sessionID == "" {
		return toolError(CodeInvalidArgument, "%s", "session_id required"), nil
	}
	if remotePath == "" {
		return toolError(CodeInvalidArgument, "%s", remotePathRequired), nil
	}
	// THE URLS ADDRESS A SESSION, so a `use` host cannot have them: they are
	// routes in the session REST surface. Saying so is the answer; resolving the
	// target as a session first would report "not found" about a host that exists.
	if host, isUse := s.parseUseHost(sessionID); isUse {
		return toolError(CodeInvalidArgument, "%s", "the download/upload urls are session routes, and "+
			quoteOrDash(host)+" is a host used through a `use` connection, so it has no session to address. "+
			"Use `read "+host+" file "+remotePath+"` for the bytes, or connect to the host if you need the HTTP surface."), nil
	}
	if _, bad := s.requireRunningSession(sessionID); bad != nil {
		return bad, nil
	}
	sess, bad := s.requireSession(sessionID)
	if bad != nil {
		return bad, nil
	}
	// sess.ID, not the argument: these URLs are meant to be opened, and a locator
	// would put '#' and '://' into the path.
	//
	// Requested response headers ride inside the download URL (see
	// api.AppendResponseHeaders): the caller's list is folded into the query, so
	// whoever opens it later — curl, a browser — gets the headers without
	// anything else passing them along.
	q := url.Values{"path": {remotePath}}
	headers, bad := responseHeadersArg(args)
	if bad != nil {
		return bad, nil
	}
	if err := api.AppendResponseHeaders(q, headers); err != nil {
		return toolError(CodeInvalidArgument, "%s", err.Error()), nil
	}
	return jsonResult(map[string]any{
		"download_url": s.baseURL + "/api/sessions/" + sess.ID + "/files/download?" + q.Encode(),
		"upload_url":   s.baseURL + "/api/sessions/" + sess.ID + "/files/upload",
		"session_id":   sess.ID,
		"remote_path":  remotePath,
	}), nil
}

// responseHeadersArg reads the response_headers argument: a map of header name
// to value, the shape an MCP client sends for an object-typed property. A value
// that is not a string is refused rather than dropped: the caller would get a
// URL that looks like it carries the header and does not.
func responseHeadersArg(args map[string]any) (map[string]string, *mcp.CallToolResult) {
	v, ok := args["response_headers"]
	if !ok || v == nil {
		return nil, nil
	}
	raw, ok := v.(map[string]any)
	if !ok {
		return nil, toolError(CodeInvalidArgument, "%s", "response_headers must be an object of header name to string value")
	}
	headers := make(map[string]string, len(raw))
	for name, value := range raw {
		s, ok := value.(string)
		if !ok {
			return nil, toolError(CodeInvalidArgument, "response header %q must be a string, got %T", name, value)
		}
		headers[name] = s
	}
	return headers, nil
}

// handleFilePerm dispatches chmod, chown, chtimes.
func (s *Server) handleFilePerm(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	action := getString(args, "action", "")

	if sessionID == "" {
		return toolError(CodeInvalidArgument, "%s", "session_id required"), nil
	}
	sftpCli, releaseTransport, bad := s.sftpClientContext(ctx, sessionID)
	if bad != nil {
		return bad, nil
	}
	defer sftpCli.Close()
	defer releaseTransport()

	switch action {
	case "chmod":
		remotePath := getString(args, "remote_path", "")
		if remotePath == "" {
			return toolError(CodeInvalidArgument, "%s", "chmod requires remote_path and mode (decimal, e.g. 493 = 0755)"), nil
		}
		if _, ok := args["mode"]; !ok {
			return toolError(CodeInvalidArgument, "%s", "chmod requires remote_path and mode (decimal, e.g. 493 = 0755)"), nil
		}
		mode := os.FileMode(getFloat64(args, "mode", 0))
		if err := sftpCli.ChmodFile(remotePath, mode); err != nil {
			return fileErr(err, remotePath), nil
		}
	case "chown":
		remotePath := getString(args, "remote_path", "")
		uid := intPtrFromArgs(args, "uid")
		gid := intPtrFromArgs(args, "gid")
		// POINTERS, NOT -1: uid 0 IS root, so a sentinel drawn from inside the valid
		// range cannot say "not given". The old check collapsed three outcomes into one
		// sentence — a missing uid, a missing gid, and a negative one all answered
		// "chown requires remote_path, uid, and gid" — so a caller who passed
		// `--uid 0` and forgot gid could not tell which field was actually wrong.
		if remotePath == "" {
			return toolError(CodeInvalidArgument, "%s", "chown requires remote_path"), nil
		}
		if uid == nil || gid == nil {
			return toolError(CodeInvalidArgument, "%s", "chown requires uid and gid"), nil
		}
		if *uid < 0 || *gid < 0 {
			return toolError(CodeInvalidArgument, "%s", "uid and gid must be >= 0"), nil
		}
		if err := sftpCli.ChownFile(remotePath, *uid, *gid); err != nil {
			return fileErr(err, remotePath), nil
		}
	case "chtimes":
		remotePath := getString(args, "remote_path", "")
		if remotePath == "" {
			return toolError(CodeInvalidArgument, "%s", "chtimes requires remote_path, atime, and mtime"), nil
		}
		if _, ok := args["atime"]; !ok {
			return toolError(CodeInvalidArgument, "%s", "chtimes requires remote_path, atime, and mtime"), nil
		}
		if _, ok := args["mtime"]; !ok {
			return toolError(CodeInvalidArgument, "%s", "chtimes requires remote_path, atime, and mtime"), nil
		}
		// Unix milliseconds, like every other timestamp the API accepts or returns.
		atime := clock.Time(int64(getFloat64(args, "atime", 0)))
		mtime := clock.Time(int64(getFloat64(args, "mtime", 0)))
		if err := sftpCli.ChtimesFile(remotePath, atime, mtime); err != nil {
			return fileErr(err, remotePath), nil
		}
	default:
		return toolError(CodeInvalidArgument, "%s", "action must be chmod, chown, or chtimes"), nil
	}
	return successResult(), nil
}

// handleFileLinkOp dispatches readlink, symlink, link.
func (s *Server) handleFileLinkOp(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	action := getString(args, "action", "")
	// readlink changes nothing, so it is not gated: putting a read behind a
	// decision teaches a reviewer to click Accept without reading.
	if action != "readlink" {
	}

	if sessionID == "" {
		return toolError(CodeInvalidArgument, "%s", "session_id required"), nil
	}
	sftpCli, releaseTransport, bad := s.sftpClientContext(ctx, sessionID)
	if bad != nil {
		return bad, nil
	}
	defer sftpCli.Close()
	defer releaseTransport()

	switch action {
	case "readlink":
		remotePath := getString(args, "remote_path", "")
		if remotePath == "" {
			return toolError(CodeInvalidArgument, "%s", "readlink requires remote_path"), nil
		}
		target, err := sftpCli.ReadLink(remotePath)
		if err != nil {
			return fileErr(err, remotePath), nil
		}
		return jsonResult(map[string]any{"target": target}), nil
	case "symlink":
		target := getString(args, "target", "")
		linkPath := getString(args, "link_path", "")
		if target == "" || linkPath == "" {
			return toolError(CodeInvalidArgument, "%s", "symlink requires target and link_path"), nil
		}
		if err := sftpCli.SymlinkFile(target, linkPath); err != nil {
			return fileErr(err, linkPath), nil
		}
	case "link":
		existingPath := getString(args, "existing_path", "")
		newPath := getString(args, "new_path", "")
		if existingPath == "" || newPath == "" {
			return toolError(CodeInvalidArgument, "%s", "link requires existing_path and new_path"), nil
		}
		if err := sftpCli.LinkFile(existingPath, newPath); err != nil {
			return fileErr(err, newPath), nil
		}
	default:
		return toolError(CodeInvalidArgument, "%s", "action must be readlink, symlink, or link"), nil
	}
	return successResult(), nil
}

// handleFileFsOp dispatches truncate, realpath, statvfs.
func (s *Server) handleFileFsOp(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	action := getString(args, "action", "")

	if sessionID == "" {
		return toolError(CodeInvalidArgument, "%s", "session_id required"), nil
	}
	sftpCli, releaseTransport, bad := s.sftpClientContext(ctx, sessionID)
	if bad != nil {
		return bad, nil
	}
	defer sftpCli.Close()
	defer releaseTransport()

	switch action {
	case "sha256":
		// THE HASH A CALLER CAN CHECK AGAINST ITS OWN COPY (#357 §1.4). `--op sha256` was
		// refused, so "the file on that host is the file I have" could only be answered by
		// length — and length is the one fact a truncated write preserves.
		//
		// STREAMED, not read into memory: this is the operation a 2 GB artifact needs.
		remotePath := getString(args, "remote_path", "")
		if remotePath == "" {
			return toolError(CodeInvalidArgument, "%s", "sha256 requires remote_path"), nil
		}
		offset := int64(getFloat64(args, "offset", 0))
		length := int64(getFloat64(args, "length", 0))
		sum, n, err := sftpCli.SHA256Range(remotePath, offset, length)
		if err != nil {
			return fileErr(err, remotePath), nil
		}
		return jsonResult(map[string]any{
			"sha256": sum, "bytes_hashed": n, "offset": offset,
			"path": remotePath, "ok": true,
		}), nil
	case "truncate":
		remotePath := getString(args, "remote_path", "")
		// SIZE IS REQUIRED, AND ZERO IS A REAL SIZE. The old check demanded
		// remote_path and then used whatever size happened to be there — defaulting
		// to 0 — so `--action fs --op truncate --remote-path f` with no --size
		// EMPTIED THE FILE and answered success. A missing size and a size of 0 are
		// different requests, and the destructive one must not be the default.
		sizeVal, hasSize := args["size"]
		if remotePath == "" || !hasSize {
			return toolError(CodeInvalidArgument, "%s", "truncate requires remote_path and size (use --size 0 to empty a file)"), nil
		}
		size := int64(getFloat64(map[string]any{"size": sizeVal}, "size", 0))
		if err := sftpCli.TruncateFile(remotePath, size); err != nil {
			return fileErr(err, remotePath), nil
		}
	case "realpath":
		remotePath := getString(args, "remote_path", "")
		if remotePath == "" {
			return toolError(CodeInvalidArgument, "%s", "realpath requires remote_path"), nil
		}
		canonical, err := sftpCli.RealPath(remotePath)
		if err != nil {
			return fileErr(err, remotePath), nil
		}
		// TWO SERVERS, TWO MEANINGS OF "REAL PATH".
		//
		// SSH_FXP_REALPATH is only specified to make a path absolute and clean it.
		// OpenSSH goes further and resolves symlinks; pkg/sftp's server does not —
		// it calls filepath.Abs and stops. So `realpath symlink` answered the link's
		// own path on the internal profile and the target's path on a real host: the
		// same directive, two answers, and the caller cannot tell which one it got.
		//
		// The internal profile's filesystem IS this process's filesystem, so the
		// missing step can be taken here. A remote host keeps whatever its server
		// does: resolving its symlinks would mean walking them over SFTP, and
		// inventing a second answer for a host that already answered is worse than
		// reporting the answer it gave.
		// Resolved here rather than up front: only this branch needs the session
		// record, and sftpClient already proved the session exists and is running.
		if sess, serr := s.requireRunningSession(sessionID); serr == nil && canonical != "" &&
			sess.Info().SSHEndpoint == "internal" {
			// pkg/sftp's server normalises a Windows path to "/C:/dir/file", because
			// the SFTP wire form is POSIX-shaped. EvalSymlinks cannot read that: the
			// leading slash makes it a rooted path on the current volume, so the call
			// fails and the link is reported unresolved -- the bug this block exists
			// to fix, surviving on one platform. Strip the slash before asking the OS,
			// and put the wire shape back afterwards so the reply keeps one format.
			lookup := canonical
			prefixed := false
			if isWindowsDrivePrefixedPath(lookup) {
				lookup = lookup[1:]
				prefixed = true
			}
			if resolved, rerr := filepath.EvalSymlinks(lookup); rerr == nil {
				if prefixed {
					resolved = "/" + filepath.ToSlash(resolved)
				}
				canonical = resolved
			}
		}
		return jsonResult(map[string]any{"canonical_path": canonical}), nil
	case "statvfs":
		remotePath := getString(args, "remote_path", "")
		if remotePath == "" {
			return toolError(CodeInvalidArgument, "%s", "statvfs requires remote_path"), nil
		}
		result, err := sftpCli.StatVFS(remotePath)
		if err != nil {
			return fileErr(err, remotePath), nil
		}
		return jsonResult(toMap(result)), nil
	default:
		return toolError(CodeInvalidArgument, "%s", "action must be truncate, realpath, statvfs, or sha256"), nil
	}
	return successResult(), nil
}

// handleFileGetwd returns the remote working directory via SSH/SFTP.
func (s *Server) handleFileGetwd(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.withFileSession(ctx, request.GetArguments(), func(cli *filesftp.Client) (*mcp.CallToolResult, error) {
		dir, err := cli.Getwd()
		if err != nil {
			// No caller path is involved: the working directory is the server's own.
			return fileErr(err, ""), nil
		}
		return jsonResult(map[string]any{"directory": dir}), nil
	})
}

// fileErr turns a filesystem failure into the tool error that describes it.
//
// EVERY FILE FAILURE USED TO BE CodeOperationFailed, which renders as 500. That
// flattened three different situations into one: a path that does not exist (the
// caller's typo, or a file that was moved), a permission refusal (policy), and a
// genuine transport fault. A caller cannot retry intelligently or fix a path it is
// told only "operation failed".
//
// The not-found case is also the one a caller hits most: stat/read/delete on a
// missing path is an ordinary answer, not a server fault.
// resolveLocalPath makes a caller's local path absolute, so the error and the task
// record name the file that was tried rather than the one that was typed (#192).
//
// IT CANNOT FAIL USEFULLY. filepath.Abs only fails when the working directory cannot
// be determined, and a daemon that cannot ask for its own cwd has a problem this
// handler is not the place to report: returning the caller's spelling keeps the
// behaviour it had, and the error from opening the file still says something true.
func resolveLocalPath(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}

// fileErr renders a file-operation failure.
//
// THE ERRORS CARRY NO PATHS, SO THIS TAKES THE ONE THAT WAS ASKED FOR. A Windows
// absolute path has a second spelling on the wire, and a caller who does not know
// that gets a system error about the file name — see wireSpellingHint. The hint
// needs the caller's own path to be useful, so it is passed in rather than
// recovered from the error text (which is the server's, and may be rewritten).
func fileErr(err error, remotePath string) *mcp.CallToolResult {
	code, msg := classifyFileErr(err)
	if code == CodeFileNotFound {
		msg = fmt.Sprintf("%s. Check that the host and remote path are correct before retrying", msg)
	}
	// THE HINT GOES FIRST WHEN THE PATH SPELLING IS WRONG (#357 §1.5).
	//
	// It used to be appended, so the first line of a failure — the line a log shows and a
	// reader skims — was the server's error text, and the one sentence that says what to
	// write instead came after it. A caller who read only the top concluded the file name
	// was bad. Putting the fix first costs nothing and answers that in the same bytes.
	//
	// STILL ONLY ON CodeOperationFailed: a 404 or a 403 is a verdict about a path the
	// server COULD resolve, and spelling advice there is noise on the common case (see
	// TestTheSpellingHintIsNotAddedToAPlainMiss).
	if code == CodeOperationFailed {
		if hint := strings.TrimPrefix(wireSpellingHint(remotePath), "\n\n"); hint != "" {
			msg = hint + "\n\n" + msg
		}
	}
	return toolError(code, "%s", msg)
}

func classifyFileErr(err error) (string, string) {
	switch {
	case err == nil:
		return CodeOperationFailed, "unknown file error"
	case errors.Is(err, os.ErrNotExist), errors.Is(err, pkgsftp.ErrSSHFxNoSuchFile):
		return CodeFileNotFound, err.Error()
	case errors.Is(err, os.ErrPermission), errors.Is(err, pkgsftp.ErrSSHFxPermissionDenied):
		return CodeForbidden, err.Error()
	case errors.Is(err, filesftp.ErrIsDirectory), errors.Is(err, filesftp.ErrBinaryFile):
		// A directory, or a binary the caller asked to see as text: both are a request
		// for a rendering these bytes do not have, so 400 rather than 500, and the
		// message names the modes that do work.
		return CodeInvalidArgument, err.Error()
	}
	return CodeOperationFailed, err.Error()
}

// wireSpellingHint names the second spelling of a Windows absolute path.
//
// SFTP IS A POSIX-SHAPED PROTOCOL, so the wire form of `C:/tc/x` is `/C:/tc/x`.
// A server that resolves relative paths against a working directory applies
// path.IsAbs — which is POSIX and therefore says `C:/tc/x` is RELATIVE — and joins
// it onto that directory. Measured on a relay-backed Windows session (issue #186):
//
//	C:/tc/Diana/go.mod  ->  open C:\Users\Administrator\C:\tc\Diana\go.mod: ...
//	                        The filename, directory name, or volume label syntax is incorrect.
//
// That sentence is about the file NAME, so the caller reads it as "my path is wrong"
// with no way to learn that the path is fine and the SPELLING is not. And it arrives
// AFTER the extension whitelist admitted the path, because the whitelist compares the
// caller's own string — so the failure looks like it came from the layer above.
//
// The hint is offered on a 500 only: a 404 or 403 is an answer about a path the
// server could resolve, and appending "maybe your spelling" to it would be noise on
// the common case (a file that really is not there).
//
// It names the extension whitelist too, because `paths` is matched against the same
// string the caller passes: a caller who fixes the request but not the declaration
// gets a 403 next, which is the same confusion one step later.
func wireSpellingHint(remotePath string) string {
	if !looksLikeWindowsDrivePath(remotePath) {
		return ""
	}
	return "\n\nHint: this path is a Windows drive path, and SFTP carries paths in POSIX form, " +
		"where the absolute spelling is " + "/" + remotePath + ". A server that resolves relative " +
		"paths against a working directory treats " + remotePath + " as relative and joins it onto " +
		"that directory — which is why the error above names a doubled path. Write " + "/" + remotePath +
		" in the request and in the extension's declared paths, since the whitelist matches the same " +
		"spelling. (A drive path WITH a separator after the colon is adapted automatically, either " +
		"separator, and the reply says so via path_adapted; what still reaches this hint is the " +
		"drive-RELATIVE form with no separator, which this layer cannot resolve.)"
}

// looksLikeWindowsDrivePath reports whether p is a drive path as a caller would type
// it: `C:/x`, `C:\x`, or `c:x`. Not the wire form (/C:/x) — that one is already right.
func looksLikeWindowsDrivePath(p string) bool {
	if len(p) < 2 {
		return false
	}
	c := p[0]
	if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
		return false
	}
	return p[1] == ':'
}

// isWindowsDrivePrefixedPath reports whether p looks like "/C:/..." or "/C:\...",
// the POSIX-shaped wire form pkg/sftp emits for a Windows absolute path.
func isWindowsDrivePrefixedPath(p string) bool {
	if len(p) < 4 || p[0] != '/' {
		return false
	}
	c := p[1]
	if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
		return false
	}
	if p[2] != ':' {
		return false
	}
	return p[3] == '/' || p[3] == '\\'
}

// searchDepth defaults to 5 for recursive searches (plain directory listings stay at 1)
// and caps at 10, so `read <session> file /repo --grep …` walks a real source tree
// without being told a flag.
func searchDepth(args map[string]any) int {
	n := int(getFloat64(args, "depth", 0))
	if n <= 0 {
		return 5
	}
	if n > 10 {
		return 10
	}
	return n
}
