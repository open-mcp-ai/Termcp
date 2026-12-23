package sftp

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	pkgsftp "github.com/pkg/sftp"

	"github.com/open-mcp-ai/termcp/internal/encoding"
)

// StreamReadTo reads from remotePath (optionally at offset for length bytes) and streams
// raw bytes into w. Uses io.CopyN for zero-buffer streaming — never loads the whole file
// into memory. For large files use offset=0, length<=0 to stream the entire file.
func (s *Client) StreamReadTo(w io.Writer, remotePath string, offset, length int64) (int64, error) {
	f, err := s.client.Open(remotePath)
	if err != nil {
		return 0, fmt.Errorf("open remote file: %w", err)
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat remote file: %w", err)
	}

	if offset < 0 {
		offset = 0
	}
	if length <= 0 || offset+length > fi.Size() {
		length = fi.Size() - offset
	}
	if length < 0 {
		length = 0
	}

	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return 0, fmt.Errorf("seek: %w", err)
		}
	}

	return io.CopyN(w, f, length)
}

// StreamWriteFrom reads raw bytes from r and writes them to remotePath at the given
// offset. A nil offset truncates the file; a pointer to 0 overwrites from the first
// byte without truncating. Uses io.Copy to stream without buffering in memory.
//
// A WHOLE-FILE WRITE GOES THROUGH A TEMPORARY SIBLING, the same rule
// WriteFromLocalProgress follows and for the same reason (#158): a stream that dies
// partway — the reader errored, the caller cancelled, the link dropped — must not
// leave a truncated file where the real one goes. This path had no such protection,
// so `read <a> file <x> | write <b> file <y>` where x could not be opened left an
// empty <y> behind: a copy that failed, reported failed, and destroyed the
// destination anyway.
//
// An explicit offset still patches in place: a patch cannot be assembled in a sibling
// without copying the rest of the file first.
func (s *Client) StreamWriteFrom(r io.Reader, remotePath string, offset *int64) (int64, error) {
	writePath := remotePath
	if offset == nil {
		writePath = siblingOf(remotePath, ".termcp-part-"+randomSuffix())
	}

	f, off, err := s.openForWrite(writePath, offset)
	if err != nil {
		return 0, err
	}
	// A failed or cancelled write must not leave the part file behind.
	success := false
	defer func() {
		_ = f.Close()
		if writePath != remotePath && !success {
			_ = s.RemoveFile(writePath)
		}
	}()

	if off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return 0, fmt.Errorf("seek: %w", err)
		}
	}

	n, err := io.Copy(f, r)
	if err != nil {
		return n, err
	}
	// The rename is the commit point: until it happens the target still holds the old
	// file, and after it the target holds all of the new one.
	if writePath != remotePath {
		if err := f.Close(); err != nil {
			return n, fmt.Errorf("close %s: %w", writePath, err)
		}
		if err := s.client.Rename(writePath, remotePath); err != nil {
			_ = s.RemoveFile(writePath)
			return n, fmt.Errorf("rename %s -> %s: %w", writePath, remotePath, err)
		}
	}
	success = true
	return n, nil
}

// maxInlineRead caps how many bytes a single text/hex read pulls into memory.
// The file is still fully reachable: callers page with offset + has_more.
// mode=file streams to a local file and is intentionally uncapped.
const maxInlineRead = 8 << 20 // 8 MiB

// normalizeReadRange clamps a requested byte window to [0, totalSize] and to an
// optional in-memory limit. It is overflow-safe by construction: it never
// computes offset+length, so an enormous length (or a huge/negative offset)
// can never yield a negative or out-of-range allocation in make([]byte, length).
// length <= 0 means "the rest of the file".
func normalizeReadRange(totalSize, offset, length, limit int64) (int64, int64) {
	if totalSize < 0 { // some SFTP servers report -1 for special files
		totalSize = 0
	}
	if offset < 0 {
		offset = 0
	}
	if offset > totalSize {
		offset = totalSize
	}
	remaining := totalSize - offset // >= 0
	if length <= 0 || length > remaining {
		length = remaining
	}
	if limit > 0 && length > limit {
		length = limit
	}
	if length < 0 {
		length = 0
	}
	return offset, length
}

// ReadFile reads a segment of a remote file and renders it for a reply.
//
// charset is the caller's --encoding: the bytes are decoded from it to UTF-8 BEFORE
// the text rendering, because rendering first is what turned a PowerShell log into
// `\xff\xfeP\x00S\x00...` — true, and unreadable (issue #177). Empty means UTF-8,
// which is what this file read assumed everywhere until the flag existed.
//
// raw skips the ESCAPE RENDERING and hands back the text as it is (issue #248).
// EncodeText turns every newline into the two characters `\n`, which is the right
// contract for a value a caller will feed back to `write --data` — and the wrong
// one for reading a config file to review it, where 946 bytes of nginx.conf arrived
// as one line and a missed line was a missed setting. Escaping exists so a reply can
// be a single-line value; raw says this reply is text, not a value.
//
// numbered prefixes each line with the line's position IN THE FILE, which needs
// newlines preserved too, so it implies raw. The number is counted, not assumed: a
// read that starts at an offset is not reading line 1 first.
func (s *Client) ReadFile(remotePath string, offset, length int64, mode string, localPath, charset string, raw, numbered bool) (*FileResult, error) {
	f, err := s.client.Open(remotePath)
	if err != nil {
		return nil, fmt.Errorf("open remote file: %w", err)
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat remote file: %w", err)
	}
	// A DIRECTORY IS A CALLER MISTAKE, NOT A TRANSPORT FAULT, and it has to be
	// caught HERE. Reading one through SFTP fails deep inside the reader and comes
	// back as `sftp: "read /tmp/x: is a directory" (SSH_FX_FAILURE)` — an
	// ErrSSHFxFailure indistinguishable from a genuine fault, complete with the
	// protocol's own wording. Stat already knows the answer, so say it in terms the
	// caller can act on.
	if fi.IsDir() {
		return nil, fmt.Errorf("%s: %w; `get <session> file <path> --op stat` lists it, and the shell can list it too", remotePath, ErrIsDirectory)
	}
	totalSize := fi.Size()

	inlineCap := int64(maxInlineRead)
	if mode == "file" {
		inlineCap = 0 // io.CopyN bounds itself to the file; no memory blow-up
	}
	offset, length = normalizeReadRange(totalSize, offset, length, inlineCap)

	result := &FileResult{
		Mode:      mode,
		TotalSize: totalSize,
		Offset:    offset,
		Length:    length,
		HasMore:   offset+length < totalSize,
	}

	// File mode: write to local file.
	if mode == "file" {
		if localPath == "" {
			return nil, fmt.Errorf("local_path required for file mode")
		}
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, fmt.Errorf("seek: %w", err)
		}
		localFile, err := os.Create(NativeLocalPath(localPath))
		if err != nil {
			return nil, fmt.Errorf("create local file: %w", err)
		}
		defer localFile.Close()
		n, err := io.CopyN(localFile, f, length)
		if err != nil {
			return nil, fmt.Errorf("copy to local: %w", err)
		}
		result.BytesRead = n
		result.LocalPath = localPath
		return result, nil
	}

	// Read the segment.
	buf := make([]byte, length)
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, fmt.Errorf("seek: %w", err)
	}
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, fmt.Errorf("read: %w", err)
	}
	segment := buf[:n]
	result.BytesRead = int64(n)
	result.Length = int64(n)

	// A NUL BYTE IN A TEXT READ IS A BINARY FILE, EXCEPT WHEN THE FILE DECLARES
	// AN ENCODING. Windows tools (PowerShell `>` redirect in particular) write
	// UTF-16 with a BOM (0xFF 0xFE / 0xFE 0xFF), where every ASCII character has a
	// high NUL byte. Sniff first: if the BOM confirms it, decode automatically
	// instead of rejecting a text file as binary (#291).
	if charset == "" && (mode == "text" || mode == "") {
		if encoding.BOMCharset(segment) != "" {
			// THE SUFFIX-LESS FORM, deliberately: `utf-16` reads the endianness from
			// those two bytes AND strips them, while `utf-16le` would leave the BOM in
			// the text as a leading U+FEFF.
			charset = "utf-16"
		}
	}
	if (mode == "text" || mode == "") && charset == "" && bytes.IndexByte(segment, 0) >= 0 {
		return nil, fmt.Errorf("%s: %w; if this is UTF-16 or a wide charset, pass `--encoding utf-16`; use `--mode hex` for bytes, or `get <session> file <path> --op urls` for a download", remotePath, ErrBinaryFile)
	}

	// Encode based on mode.
	switch mode {
	case "hex":
		body := fmt.Sprintf("%x", segment)
		result.Data = &body
	case "text", "":
		text := segment
		if charset != "" {
			decoded, err := encoding.Decode(charset, segment)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", remotePath, err)
			}
			text = decoded
		}
		body := string(text)
		if numbered {
			prefix, err := countLinesBefore(f, offset)
			if err != nil {
				return nil, fmt.Errorf("%s: count lines before offset: %w", remotePath, err)
			}
			body = numberLines(body, prefix+1)
		} else if !raw {
			body = encoding.EncodeText(text)
		}
		result.Data = &body
	default:
		return nil, fmt.Errorf("unknown mode %q (use text, hex, or file)", mode)
	}

	return result, nil
}

// countLinesBefore reads the file from its start to offset and counts the line
// endings it passes, so a window that begins mid-file can number its first line
// correctly. offset 0 — the ordinary case, and the whole-file read — therefore
// costs nothing extra, and the rescan only happens on a page that actually needs it.
//
// ponytail: O(offset) bytes re-read per numbered page. If paging a huge log ever
// matters, cache the (offset -> line) index the way the transcript keeps a sparse
// mark table; a config review never reaches that ceiling.
func countLinesBefore(f io.ReaderAt, offset int64) (int, error) {
	if offset <= 0 {
		return 0, nil
	}
	const chunk = 32 << 10
	buf := make([]byte, chunk)
	var count int
	for pos := int64(0); pos < offset; {
		want := int64(chunk)
		if remain := offset - pos; remain < want {
			want = remain
		}
		n, err := f.ReadAt(buf[:want], pos)
		count += bytes.Count(buf[:n], []byte{'\n'})
		pos += int64(n)
		if err == io.EOF || n == 0 {
			return count, nil
		}
		if err != nil {
			return 0, err
		}
	}
	return count, nil
}

// numberLines prefixes each line with its number and a tab, keeping the file's own
// line endings. A body that does not end in a newline gets its last line numbered
// without inventing an ending for it, and a body ending in one gets no phantom
// numbered blank — the newline terminated the last line, it is not a line itself.
func numberLines(body string, first int) string {
	var b strings.Builder
	n := first
	for {
		i := strings.IndexByte(body, '\n')
		if i < 0 {
			break
		}
		// A CARRIAGE RETURN IS NOT PART OF THE NUMBERED LINE (issue #208.6). A CRLF
		// file numbered by index put the '\r' at the end of every line, invisible in a
		// terminal and copied into the caller's next write as a stray byte. The
		// terminator is stripped, the number prefixed, and the line emitted with '\n'.
		fmt.Fprintf(&b, "%d\t%s\n", n, strings.TrimSuffix(body[:i], "\r"))
		body = body[i+1:]
		n++
	}
	if body != "" {
		fmt.Fprintf(&b, "%d\t%s", n, strings.TrimSuffix(body, "\r"))
	}
	return b.String()
}

// WriteReport carries the byte count and verification facts of a successful file write.
//
// WHY A STRUCT INSTEAD OF A BARE int64 (issue #302): writing a file was the only
// mutating operation whose reply looked byte-identical to a success that did not
// happen. Text mode decodes escapes (\n -> newline, \\ -> \), and the reply echoed the
// payload back with the escapes intact — so a caller comparing the echo to its input
// concluded the file was written as typed. The SHA256 and the decode summary are the
// two facts that break that circle: a caller with an expected hash can check it in one
// turn, and a caller whose text was rewritten is told which characters changed.
type WriteReport struct {
	BytesWritten int64
	SHA256       string // lowercase hex of the SHA256 digest of bytes actually written
	Decoded      string // summary of escapes expanded, or empty if none
}

// WriteFile writes data to a remote file, either inline or from a local file, and
// returns the receipt: the byte count plus what the payload's encoding did to it.
func (s *Client) WriteFile(remotePath string, offset *int64, data string, mode string, localPath string, localOffset, length int64) (WriteReport, error) {
	if localPath != "" {
		n, err := s.writeFromLocal(remotePath, offset, localPath, localOffset, length)
		if err != nil {
			return WriteReport{}, err
		}
		return WriteReport{BytesWritten: n}, nil
	}
	return s.writeInline(remotePath, offset, data, mode)
}

// DecodePayload is the ONE place that turns --data plus --mode into the bytes a write
// would send. It is separate from the write because the batch preview needs the same
// answer without a file: the dry run used len(data) and so counted a hex payload's
// CHARACTERS as the bytes it would write (dogfood round 12).
func DecodePayload(data, mode string) ([]byte, string, error) {
	var raw []byte
	var decodedSummary string
	switch mode {
	case "raw":
		// RAW IS WHAT YOU TYPE (issue #302). Every other mode interprets something:
		// text decodes \n and \\, hex decodes hex pairs. Raw passes data byte-for-byte
		// as UTF-8 with no escape decoding and no prefix sniffing, which is the mode
		// Dockerfiles, C source code, and scripts with inline \n needed all along.
		raw = []byte(data)
	case "hex":
		// A `hex:` PREFIX IS THE SAME REQUEST WRITTEN TWICE, not an error: writing
		// `--mode hex --data hex:00ff` said "hex" in both places and used to answer 500
		// "hex decode: invalid hex at position 0" — a 500 for a wording, with the fix
		// nowhere in the message (dogfood round 11).
		payload := strings.TrimPrefix(data, "hex:")
		decoded, err := encoding.HexDecode(payload)
		if err != nil {
			return nil, "", fmt.Errorf("hex decode: %w (--mode hex takes hex pairs; a `hex:` prefix is allowed and not required)", err)
		}
		raw = decoded
	case "text", "":
		// `hex:` IS A PREFIX, AND IT IS READ HERE BECAUSE THE DOCUMENTATION
		// PROMISES IT. `help write` says "--data hex:00ff" writes two bytes, but
		// nothing decoded the prefix: the seven characters `hex:00ff` went into the
		// file as text and the reply said 200 with an honest-looking byte count.
		//
		// That is the one failure mode worth spending code on, because it is
		// SILENT: every other bad argument in this surface is refused by name, while
		// this one produces a file that parses as neither hex nor the intended
		// bytes, and the caller has no reason to look.
		//
		// The hex mode trims the same prefix off its payload (see above), because
		// both spellings ask for the same bytes; the raw mode never looks at it.
		if hex, ok := strings.CutPrefix(data, "hex:"); ok {
			decoded, err := encoding.HexDecode(hex)
			if err != nil {
				return nil, "", fmt.Errorf("hex decode after the `hex:` prefix: %w", err)
			}
			raw = decoded
			break
		}
		var summary encoding.DecodeSummary
		raw, summary = encoding.DecodeTextSummary(data)
		if summary.Total() > 0 {
			decodedSummary = summary.String()
		}
	default:
		return nil, "", fmt.Errorf("unknown mode %q", mode)
	}
	return raw, decodedSummary, nil
}

func (s *Client) writeInline(remotePath string, offset *int64, data string, mode string) (WriteReport, error) {
	raw, decodedSummary, err := DecodePayload(data, mode)
	if err != nil {
		return WriteReport{}, err
	}

	f, off, err := s.openForWrite(remotePath, offset)
	if err != nil {
		return WriteReport{}, err
	}
	defer f.Close()

	// SEEK ONLY WHEN NEEDED, BUT ALWAYS KNOW WHERE WE ARE. The file's own offset
	// starts at 0, so writing at 0 needs no seek; writing anywhere else does. This
	// is the half of the offset-0 bug that made it invisible: the flag was right
	// and the position was right, so only the truncate decision was wrong.
	if off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return WriteReport{}, fmt.Errorf("seek: %w", err)
		}
	}
	n, err := f.Write(raw)
	if err != nil {
		return WriteReport{}, fmt.Errorf("write: %w", err)
	}
	sum := sha256.Sum256(raw)
	return WriteReport{
		BytesWritten: int64(n),
		SHA256:       hex.EncodeToString(sum[:]),
		Decoded:      decodedSummary,
	}, nil
}

// SHA256Range hashes a byte range of a remote file WITHOUT reading it into memory.
//
// IT IS THE VERDICT HALF OF A WRITE (#357 §1.4). The write receipt already carries the
// SHA256 of the bytes it sent; the only thing that turns that into a check is hashing what
// the far side actually holds, and a 2 GB file cannot be pulled into this process to be
// measured. length 0 hashes to end of file.
//
// The result also carries the size of the range, so a caller comparing it to what it wrote
// sees both facts that can differ: content and length.
func (s *Client) SHA256Range(remotePath string, offset, length int64) (string, int64, error) {
	f, err := s.client.Open(remotePath)
	if err != nil {
		return "", 0, fmt.Errorf("open: %w", err)
	}
	defer f.Close()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return "", 0, fmt.Errorf("seek: %w", err)
		}
	}
	var r io.Reader = f
	if length > 0 {
		r = io.LimitReader(f, length)
	}
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil {
		return "", n, fmt.Errorf("read: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// NativeLocalPath rewrites a POSIX-shell path into the spelling this host's file
// system API understands.
//
// The daemon is usually driven from a shell, and a shell reports paths in its own
// dialect: Git Bash hands out `/d/home/x` for `D:\home\x`, and os.Open on Windows
// has no idea what that is — it answers "The system cannot find the path
// specified", which names neither the path nor the problem (found by driving a
// real Windows daemon from Git Bash). Only a leading `/<letter>/` is rewritten:
// on Windows that spelling is never a native path, so nothing that used to work
// changes meaning.
func NativeLocalPath(p string) string {
	if runtime.GOOS != "windows" || len(p) < 3 || p[0] != '/' || p[2] != '/' {
		return p
	}
	c := p[1]
	if !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') {
		return p
	}
	return strings.ToUpper(string(c)) + ":" + filepath.FromSlash(p[2:])
}

// ProgressFunc receives incremental byte counts during a transfer.
type ProgressFunc func(n int64)

// progressReader wraps r and reports bytes read to onProgress.
type progressReader struct {
	r          io.Reader
	onProgress ProgressFunc
}

func (p progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 && p.onProgress != nil {
		p.onProgress(int64(n))
	}
	return n, err
}

func (s *Client) writeFromLocal(remotePath string, offset *int64, localPath string, localOffset, length int64) (int64, error) {
	return s.WriteFromLocalProgress(context.Background(), remotePath, offset, localPath, localOffset, length, nil)
}

// WriteFromLocalProgress streams a local file to remotePath, reporting progress.
//
// ATOMIC ON A FULL REWRITE. When offset == nil the caller is replacing the file,
// and a sync copy that gets interrupted (host watchdog, link reset) leaves a
// half-written file on the far side — which docker or a service then fails to run
// (#158). So a whole-file write streams to a temporary sibling (`.termcp-part-…`)
// and renames it over the target only on a clean exit. An aborted transfer deletes
// the part file: no half-written binaries are ever left behind.
//
// An explicit offset patches the target in place, because a patch cannot be
// assembled in a sibling without copying the rest of the file first.
func (s *Client) WriteFromLocalProgress(ctx context.Context, remotePath string, offset *int64, localPath string, localOffset, length int64, onProgress ProgressFunc) (int64, error) {
	localFile, err := os.Open(NativeLocalPath(localPath))
	if err != nil {
		return 0, fmt.Errorf("open local file: %w", err)
	}
	defer localFile.Close()

	fi, err := localFile.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat local file: %w", err)
	}
	if length <= 0 || localOffset+length > fi.Size() {
		length = fi.Size() - localOffset
	}
	if _, err := localFile.Seek(localOffset, io.SeekStart); err != nil {
		return 0, fmt.Errorf("seek local: %w", err)
	}

	// Choose the target: a temporary sibling for a full rewrite, the real path for a patch.
	isWholeRewrite := offset == nil
	writePath := remotePath
	if isWholeRewrite {
		writePath = siblingOf(remotePath, ".termcp-part-"+randomSuffix())
	}

	flag, off := writeOpenFlags(offset)
	remoteFile, err := s.client.OpenFile(writePath, flag)
	if err != nil {
		return 0, fmt.Errorf("open remote file: %w", err)
	}
	// A failed or cancelled write must not leave the part file behind.
	success := false
	defer func() {
		_ = remoteFile.Close()
		if isWholeRewrite && !success {
			_ = s.RemoveFile(writePath)
		}
	}()

	if off > 0 {
		if _, err := remoteFile.Seek(off, io.SeekStart); err != nil {
			return 0, fmt.Errorf("seek remote: %w", err)
		}
	}

	var reader io.Reader = io.LimitReader(localFile, length)
	if onProgress != nil {
		reader = progressReader{r: reader, onProgress: onProgress}
	}

	// Copy in chunks so ctx.Done() is observed during the transfer: io.CopyN
	// would otherwise block until EOF even after context cancellation.
	buf := make([]byte, 32<<10)
	var written int64
	for written < length {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		toRead := int64(len(buf))
		if remain := length - written; remain < toRead {
			toRead = remain
		}
		nr, rerr := reader.Read(buf[:toRead])
		if nr > 0 {
			nw, werr := remoteFile.Write(buf[:nr])
			if nw > 0 {
				written += int64(nw)
			}
			if werr != nil {
				return written, fmt.Errorf("write remote: %w", werr)
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return written, fmt.Errorf("read local: %w", rerr)
		}
	}

	if length >= 0 && written != length {
		return written, fmt.Errorf("%w: wrote %d of %d bytes", io.ErrUnexpectedEOF, written, length)
	}
	if isWholeRewrite {
		// Close before renaming: Windows rejects a rename while a handle is open.
		if err := remoteFile.Close(); err != nil {
			return written, fmt.Errorf("close temporary file: %w", err)
		}
		if err := s.commitRemoteFile(writePath, remotePath); err != nil {
			return written, err
		}
	}

	success = true
	return written, nil
}

// Servers that reject overwrites need a brief gap at the target name.
// Keep the original recoverable until the replacement is in place.
func (s *Client) commitRemoteFile(tmp, target string) error {
	firstErr := s.RenameFile(tmp, target)
	if firstErr == nil {
		return nil
	}
	// A file-to-directory rename also fails. Never move a directory aside.
	if fi, err := s.client.Lstat(target); err != nil || fi.IsDir() {
		return fmt.Errorf("rename temporary file over %s: %w", target, firstErr)
	}
	backup := target + ".termcp-bak"
	if err := s.RenameFile(target, backup); err != nil {
		return fmt.Errorf("rename temporary file over %s: %w (backup failed: %w)", target, firstErr, err)
	}
	if err := s.RenameFile(tmp, target); err != nil {
		if restoreErr := s.RenameFile(backup, target); restoreErr != nil {
			return fmt.Errorf("rename temporary file over %s: %w (restore from %s failed: %w)", target, err, backup, restoreErr)
		}
		return fmt.Errorf("rename temporary file over %s: %w", target, err)
	}
	if err := s.RemoveFile(backup); err != nil {
		slog.Warn("remote replacement succeeded but backup cleanup failed", "backup", backup, "err", err)
	}
	return nil
}

// writeOpenFlags decides how a write opens its target.
//
// A POINTER, NOT A SENTINEL: nil means the caller did not specify an offset (the
// file is truncated and rewritten from the start), while a pointer to 0 means
// "overwrite from the first byte, preserving the rest". They used to share the
// value 0 under `offset <= 0`, which made the destructive one the default.
//
// The returned offset is always non-negative: 0 for the truncate case, and
// whatever the caller passed otherwise.
func writeOpenFlags(offset *int64) (int, int64) {
	flag := os.O_RDWR | os.O_CREATE
	if offset == nil {
		return flag | os.O_TRUNC, 0
	}
	off := *offset
	if off < 0 {
		off = 0
	}
	return flag, off
}

// replaceChunk is how much of the file one read pulls in.
//
// IT IS NOT A LIMIT ON THE EDIT. The scan holds one chunk plus the pattern's own length
// minus one — the carry that makes a match straddling two reads visible — so the memory a
// replace costs is the same for a 4 KB config and a 4 GB log. "How large a file may be
// edited" is therefore not a number this package has an opinion about.
const replaceChunk = 256 << 10

// ReplaceInFile replaces exactly one occurrence of oldText with newText.
//
// THE UNIQUENESS CONSTRAINT IS THE FEATURE. A replace that "just replaces" is how
// an edit lands in the wrong place: an agent asked to change `timeout = 5` in a
// config with three such lines would silently pick the first, and the mistake is
// invisible until the wrong service misbehaves. Matching zero or several times is
// an error that names the count, so the caller narrows the pattern instead of
// guessing which one it got.
//
// ATOMIC ON POSIX: the result is written to a temporary file in the SAME directory
// and renamed over the original. rename(2) within a filesystem is atomic, so a
// reader either sees the old file or the new one — never a half-written one, which
// is what an in-place write produces if the process dies mid-way.
//
// Returns the number of bytes written (the new file's size).
func (s *Client) ReplaceInFile(remotePath, oldText, newText string) (int64, error) {
	rep, err := s.ReplaceInFileReport(remotePath, oldText, newText)
	return rep.Bytes, err
}

// ReplaceReport is what an exact replace did, beyond "it wrote N bytes".
//
// THE CALLER COULD NOT SEE ITS OWN EDIT (issue #357 §1.2). `--old-text/--new-text`
// answered with a byte count, so "did it change the line I meant" was answered by
// reading the whole file back — the exact cost this primitive exists to avoid. The
// report carries the line that changed, before and after, which is the smallest thing
// that answers the question without re-reading anything.
type ReplaceReport struct {
	// Bytes is the new file's size.
	Bytes int64
	// Line is the 1-based line the match started on, and Old/New are that whole line
	// before and after the edit — a diff hunk with no context, because one line is what
	// an exact replace of a unique pattern can change.
	Line int
	Old  string
	New  string
}

// ReplaceInFileReport is ReplaceInFile, reporting where the edit landed.
//
// IT STREAMS, AND THAT IS WHY THERE IS NO SIZE LIMIT. It used to read the whole file,
// refuse anything over 16 MiB and send the caller off to `file write --offset`: a ceiling
// on the caller's work, invented by this function's implementation and announced as if it
// were a property of the tool. The scan now runs over a bounded window and the rewrite is
// a copy, so reading, matching and writing happen in one pass and only the changed line is
// ever held in memory.
//
// THE PRICE OF ONE PASS IS THAT THE TEMPORARY FILE IS WRITTEN BEFORE THE PATTERN IS KNOWN
// TO BE UNIQUE. That is not a risk, it is what the temp-and-rename shape is for: a second
// match aborts the pass and removes the temporary file, and the target was never touched.
// A pattern found zero times removes it too.
func (s *Client) ReplaceInFileReport(remotePath, oldText, newText string) (ReplaceReport, error) {
	if oldText == "" {
		return ReplaceReport{}, fmt.Errorf("old_text must not be empty")
	}
	src, err := s.client.Open(remotePath)
	if err != nil {
		return ReplaceReport{}, fmt.Errorf("open remote file: %w", err)
	}
	fi, err := src.Stat()
	if err != nil {
		_ = src.Close()
		return ReplaceReport{}, fmt.Errorf("stat remote file: %w", err)
	}
	if fi.IsDir() {
		_ = src.Close()
		return ReplaceReport{}, fmt.Errorf("%s: %w; `get <session> file <path> --op stat` lists it, and the shell can list it too", remotePath, ErrIsDirectory)
	}

	// Temporary file in the same directory, so the rename stays within one
	// filesystem and is therefore atomic.
	tmpPath := siblingOf(remotePath, ".termcp-replace-"+randomSuffix())
	dst, err := s.client.Create(tmpPath)
	if err != nil {
		_ = src.Close()
		return ReplaceReport{}, fmt.Errorf("create temporary file: %w", err)
	}

	rep, replaceErr := StreamReplace(src, dst, oldText, newText)
	writeErr := dst.Close()
	// CLOSE BEFORE RENAMING OVER IT. An open handle does not block a rename on POSIX, and
	// on Windows it blocks both the rename and the remove that follows it.
	closeErr := src.Close()
	if replaceErr != nil {
		_ = s.RemoveFile(tmpPath)
		return ReplaceReport{}, replaceErr
	}
	if writeErr != nil {
		_ = s.RemoveFile(tmpPath)
		return ReplaceReport{}, fmt.Errorf("write temporary file: %w", writeErr)
	}
	_ = closeErr

	// Preserve the mode: a replace must not silently change permissions, which is
	// exactly what a freshly created temp file would otherwise do (0644).
	if err := s.client.Chmod(tmpPath, fi.Mode().Perm()); err != nil {
		_ = s.RemoveFile(tmpPath)
		return ReplaceReport{}, fmt.Errorf("preserve permissions on temporary file: %w", err)
	}
	if err := s.commitRemoteFile(tmpPath, remotePath); err != nil {
		_ = s.RemoveFile(tmpPath)
		return ReplaceReport{}, err
	}
	return rep, nil
}

// lineCap is how many bytes of the changed line the report carries: enough for a diff
// hunk, not enough to paste a 40 KB minified line into an agent's context.
const lineCap = 200

// streamReplace copies src to dst, replacing the single occurrence of oldText with
// newText, and reports where it landed. Zero occurrences and more than one are both
// errors; the scan keeps reading in the ambiguous case so the message can name the count,
// which is the one fact that tells the caller how to narrow the pattern.
//
// THE WINDOW IS ONE CHUNK PLUS THE PATTERN, and that is the whole reason this is written
// as a carry rather than a `bytes.Replace` on a chunk: a match that straddles a read
// boundary is the classic way a streaming replace silently misses its edit. The last
// len(needle)-1 bytes of every read are carried into the next one and searched again;
// everything before that carry has already been emitted, so it cannot hold an unseen match.
// StreamReplace is "replace exactly one place", and it is EXPORTED BECAUSE IT IS ONE RULE
// WITH TWO DOORS.
//
// `write <session> file <path> --op replace --old-text … --new-text …` is one of them. The
// other is `edit ext <name> --old-text … --new-text …`, which edits a stored document that
// lives in this process rather than behind SFTP. A caller who learned the rule from the
// first must get the same answer from the second — exactly one match, zero and several both
// refused — and the only way to guarantee that is to run the same code. A second
// implementation of the same rule is a second place for it to drift, and the drift would be
// invisible until someone relied on it.
//
// It takes an io.Reader because the SFTP door cannot assume a file fits in memory. The
// document door hands it a bytes.Reader, which is the same function with no ceremony.
func StreamReplace(src io.Reader, dst io.Writer, oldText, newText string) (ReplaceReport, error) {
	needle := []byte(oldText)
	if len(needle) == 0 {
		return ReplaceReport{}, fmt.Errorf("old_text must not be empty")
	}

	var (
		buf   = make([]byte, 0, replaceChunk+len(needle))
		chunk = make([]byte, replaceChunk)
		base  int64 // absolute offset of buf[0]
		pos   int64 // absolute offset to search from, and the first byte not yet emitted
		eof   bool

		written  int64
		matches  int
		line     = 1 // 1-based line at the reader's position
		prefix   []byte
		suffix   []byte
		tailing  bool
		repLine  int
		repPrefx []byte
	)

	// track keeps the line bookkeeping the report needs, from bytes that are about to be
	// written unchanged. It is the only place `line` and `prefix` advance.
	track := func(b []byte) {
		for _, c := range b {
			if tailing {
				if c == '\n' {
					tailing = false
				} else if len(suffix) < lineCap {
					suffix = append(suffix, c)
				}
			}
			if c == '\n' {
				line++
				prefix = prefix[:0]
				continue
			}
			if len(prefix) < lineCap {
				prefix = append(prefix, c)
			}
		}
	}
	emit := func(b []byte) error {
		if len(b) == 0 {
			return nil
		}
		n, err := dst.Write(b)
		if err != nil {
			return fmt.Errorf("write temporary file: %w", err)
		}
		// A SHORT WRITE IS A TRUNCATED FILE, AND A TRUNCATED FILE THAT REPORTS SUCCESS IS
		// THE WORST ANSWER THIS FUNCTION CAN GIVE: the target is replaced by a file that
		// parses, opens and is missing its tail. io.Writer's contract entitles a caller to
		// assume len(b) bytes were written unless an error says otherwise, but a writer
		// that returns n < len(b) with a nil error is not allowed to be treated as a
		// success — io.Copy does exactly this check, and this loop does its own copying.
		if n != len(b) {
			return fmt.Errorf("write temporary file: %w", io.ErrShortWrite)
		}
		written += int64(len(b))
		track(b)
		return nil
	}

	for {
		remaining := base + int64(len(buf)) - pos
		if remaining < int64(len(needle)) {
			if eof {
				break
			}
			n, err := src.Read(chunk)
			if n > 0 {
				buf = append(buf, chunk[:n]...)
			}
			if errors.Is(err, io.EOF) {
				eof = true
			} else if err != nil {
				return ReplaceReport{}, fmt.Errorf("read remote file: %w", err)
			}
			continue
		}

		idx := bytes.Index(buf[pos-base:], needle)
		if idx < 0 {
			// Nothing starts inside what we can see. Everything before the carry is final.
			safe := base + int64(len(buf)) - int64(len(needle)) + 1
			if safe > pos {
				if err := emit(buf[pos-base : safe-base]); err != nil {
					return ReplaceReport{}, err
				}
				pos = safe
			}
			if eof {
				break
			}
			buf, base = buf[pos-base:], pos
			continue
		}

		abs := pos + int64(idx)
		matches++
		if matches > 1 {
			// KEEP READING, STOP WRITING: the count is what makes the refusal actionable.
			pos = abs + int64(len(needle))
			buf, base = buf[pos-base:], pos
			continue
		}

		// The bytes before the match bring the line bookkeeping up to the match itself.
		if err := emit(buf[pos-base : abs-base]); err != nil {
			return ReplaceReport{}, err
		}
		repLine = line
		repPrefx = append([]byte(nil), prefix...)

		n, err := dst.Write([]byte(newText))
		if err != nil {
			return ReplaceReport{}, fmt.Errorf("write temporary file: %w", err)
		}
		if n != len(newText) {
			return ReplaceReport{}, fmt.Errorf("write temporary file: %w", io.ErrShortWrite)
		}
		written += int64(len(newText))
		// The replacement joins the line as far as the report is concerned, so whatever
		// follows is measured from the NEW line's start, not the old one's.
		if i := strings.IndexByte(newText, '\n'); i >= 0 {
			line++
			prefix = append(prefix[:0], newText[i+1:]...)
			if len(prefix) > lineCap {
				prefix = prefix[:lineCap]
			}
		} else if len(prefix) < lineCap {
			prefix = append(prefix, newText...)
			if len(prefix) > lineCap {
				prefix = prefix[:lineCap]
			}
		}
		tailing = true
		pos = abs + int64(len(needle))
		buf, base = buf[pos-base:], pos
	}

	// The tail that was too short to hold a match, and every byte after the last decision.
	if remaining := base + int64(len(buf)) - pos; remaining > 0 {
		if err := emit(buf[pos-base:]); err != nil {
			return ReplaceReport{}, err
		}
	}

	if matches == 0 {
		return ReplaceReport{}, fmt.Errorf("%w: %q does not appear", ErrPatternNotFound, previewForError(oldText))
	}
	if matches > 1 {
		return ReplaceReport{}, fmt.Errorf("%w: %q appears %d times; include more surrounding context so it matches once",
			ErrPatternAmbiguous, previewForError(oldText), matches)
	}
	return ReplaceReport{
		Bytes: written,
		Line:  repLine,
		Old:   changedLine(repPrefx, oldText, suffix),
		New:   changedLine(repPrefx, newText, suffix),
	}, nil
}

// changedLine renders the line the edit is on: what came before the change, the change
// itself, and what follows it on that line.
//
// THE CLIP KEEPS THE SEAM. Cutting the line at 200 bytes is what the old report did, and on
// a minified file — one 40 KB line — it returned the first 200 characters, which are the
// same before and after the edit: a diff hunk that says nothing about the diff. So the head
// is clipped from the LEFT and the tail from the RIGHT, and the pattern stays in the middle
// where the reader is looking. A pattern containing a newline ends the line itself, so
// nothing after it belongs to this line.
//
// EVERY CUT LANDS ON A CHARACTER. A byte-counted clip splits a multibyte character and the
// report reads as mojibake — the one thing worse than a short line, because it looks like
// the file was corrupted. Same rule as paging a frame: the window's edges are this code's
// decision, so they are this code's job to place.
func changedLine(prefix []byte, middle string, suffix []byte) string {
	const half = lineCap / 2
	head := tailBytes(prefix, half)
	tail := ""
	if i := strings.IndexByte(middle, '\n'); i >= 0 {
		middle = middle[:i]
	} else {
		tail = headBytes(string(suffix), half)
	}
	if len(middle) > 2*half {
		// The change itself is enormous (a pasted paragraph): show its two ends.
		middle = headBytes(middle, half) + "…" + tailBytes([]byte(middle), half)
	}
	return strings.TrimSuffix(head+middle+tail, "\r")
}

// tailBytes returns the last n bytes of b, starting on a character boundary (and saying so
// with a leading … when it kept less than everything).
//
// BOTH EDGES ARE THIS FUNCTION'S BUSINESS. The start is advanced to the next character
// start; the end may BE an incomplete character, because the buffer it comes from is capped
// by byte count, and a partial rune there prints as mojibake right where the reader is
// looking.
func tailBytes(b []byte, n int) string {
	if len(b) <= n {
		return trimIncompleteRune(b)
	}
	cut := len(b) - n
	for cut < len(b) && !utf8.RuneStart(b[cut]) {
		cut++
	}
	return "…" + trimIncompleteRune(b[cut:])
}

// trimIncompleteRune drops a trailing partial character: one to UTFMax-1 bytes at the end of
// a byte-capped buffer, which would otherwise render as replacement characters.
func trimIncompleteRune(b []byte) string {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				b = b[:i]
			}
			break
		}
	}
	return string(b)
}

// headBytes returns the first n bytes of s, ending on a character boundary.
func headBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// writeWholeFile creates (or truncates) remotePath and writes data.
func (s *Client) writeWholeFile(remotePath string, data []byte) error {
	f, err := s.client.Create(remotePath)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// previewForError shortens a pattern for an error message. A replace pattern can be
// a whole paragraph, and pasting it into an error would bury the count and the hint.
func previewForError(s string) string {
	const limit = 60
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}

// randomSuffix returns a short unique token for a temporary filename.
func randomSuffix() string {
	var b [8]byte
	if _, err := crand.Read(b[:]); err != nil {
		// crypto/rand failing is not a reason to refuse the edit; the pid is enough
		// to avoid a collision within one process.
		return fmt.Sprintf("%d", os.Getpid())
	}
	return hex.EncodeToString(b[:])
}

// openForWrite opens remotePath for writing, and says WHICH part is missing when
// the open fails because something does not exist.
//
// "open remote file: file does not exist" is a loop for a WRITE: the file is the
// thing the caller is creating, and creating a new file in an existing directory
// succeeds. The missing piece is the parent directory, and the caller cannot tell
// the two apart from the message — it reads as "the file you asked me to create
// does not exist", which is true of every file that is about to be created.
//
// Stat-ing the parent turns the same failure into the fact: the directory is
// named, and the path that cannot be created in it is named beside it.
//
// The original error is wrapped rather than replaced, so the classification the
// caller's status depends on (SSH_FX_NO_SUCH_FILE → 404) still travels with it.
func (s *Client) openForWrite(remotePath string, offset *int64) (*pkgsftp.File, int64, error) {
	flag, off := writeOpenFlags(offset)
	f, err := s.client.OpenFile(remotePath, flag)
	if err == nil {
		return f, off, nil
	}
	// Only the not-found case is worth a second round trip; a permission refusal or
	// a transport fault is already saying the right thing.
	if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, pkgsftp.ErrSSHFxNoSuchFile) {
		return nil, 0, fmt.Errorf("open remote file: %w", err)
	}
	if dir, ok := parentOf(remotePath); ok {
		if _, serr := s.client.Stat(dir); serr != nil {
			return nil, 0, fmt.Errorf("the directory %s does not exist, so %s cannot be created in it: %w", dir, remotePath, err)
		}
	}
	return nil, 0, fmt.Errorf("open remote file: %w", err)
}

// parentOf returns the containing directory of a REMOTE path, spelled the way the
// caller spelled it. See siblingOf for why the local path package cannot be used.
//
// ok is false when the path has no separator at all (a bare name, whose directory
// is the server's cwd and not something this can name).
func parentOf(remotePath string) (string, bool) {
	i := strings.LastIndexAny(remotePath, `/\`)
	if i < 0 {
		return "", false
	}
	if i == 0 {
		return remotePath[:1], true
	}
	return remotePath[:i], true
}

// siblingOf builds a hidden name beside a REMOTE path, keeping the path's own
// spelling.
//
// `path.Dir` is the wrong tool: it only knows "/". A Windows target hands over
// `C:\Users\x\agent.conf`, which path.Dir reports as ("." , whole-string) — so the
// temporary file came out as `.C:\Users\x\agent.conf.termcp-replace-…`, a name the
// server rejected. The remote path is not a local path and cannot be parsed with the
// local platform's rules.
//
// Both separators are honoured and the found one is reused, so the name is built the
// way the caller spelled it. Normalising to "/" would work for a POSIX server and
// break a Windows one; guessing from the string alone is the only option, and echoing
// the caller's own spelling back is the least surprising answer.
func siblingOf(remotePath, suffix string) string {
	i := strings.LastIndexAny(remotePath, `/\`)
	if i < 0 {
		return "." + remotePath + suffix
	}
	dir, base, sep := remotePath[:i], remotePath[i+1:], remotePath[i:i+1]
	if dir == "" {
		// "/x" -> the root; keep the separator so the path stays absolute.
		return sep + "." + base + suffix
	}
	return dir + sep + "." + base + suffix
}

// ReadToLocalProgress streams remotePath into a local file, reporting progress.
//
// THE LOCAL SIDE IS THE ONE THAT MUST NOT BE LEFT HALF-WRITTEN, for the same reason
// a remote target must not: whoever consumes the download — a build, a checksum, an
// installer — reads the name it asked for. So the bytes go to a unique sibling and the
// rename happens on a clean exit; an interrupted download deletes the part file.
func (s *Client) ReadToLocalProgress(ctx context.Context, remotePath, localPath string, offset, length int64, onProgress ProgressFunc) (int64, error) {
	localPath = NativeLocalPath(localPath)
	f, err := s.client.Open(remotePath)
	if err != nil {
		return 0, fmt.Errorf("open remote file: %w", err)
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat remote file: %w", err)
	}
	if fi.IsDir() {
		return 0, fmt.Errorf("%s: %w; `get <session> file <path> --op stat` lists it, and the shell can list it too", remotePath, ErrIsDirectory)
	}
	totalSize := fi.Size()
	offset, length = normalizeReadRange(totalSize, offset, length, 0)
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return 0, fmt.Errorf("seek: %w", err)
	}

	localFile, err := os.CreateTemp(filepath.Dir(localPath), ".termcp-part-*")
	if err != nil {
		return 0, fmt.Errorf("create local file: %w", err)
	}
	partPath := localFile.Name()
	success := false
	defer func() {
		_ = localFile.Close()
		if !success {
			_ = os.Remove(partPath)
		}
	}()

	var reader io.Reader = io.LimitReader(f, length)
	if onProgress != nil {
		reader = progressReader{r: reader, onProgress: onProgress}
	}

	// Chunked so ctx.Done() is observed: io.CopyN would run to EOF regardless.
	buf := make([]byte, 32<<10)
	var written int64
	for written < length {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		toRead := int64(len(buf))
		if remain := length - written; remain < toRead {
			toRead = remain
		}
		nr, rerr := reader.Read(buf[:toRead])
		if nr > 0 {
			nw, werr := localFile.Write(buf[:nr])
			written += int64(nw)
			if werr != nil {
				return written, fmt.Errorf("write local: %w", werr)
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return written, fmt.Errorf("read remote: %w", rerr)
		}
	}
	if length >= 0 && written != length {
		return written, fmt.Errorf("%w: wrote %d of %d bytes", io.ErrUnexpectedEOF, written, length)
	}
	if err := localFile.Close(); err != nil {
		return written, fmt.Errorf("close local file: %w", err)
	}
	if err := os.Rename(partPath, localPath); err != nil {
		return written, fmt.Errorf("rename into place: %w", err)
	}
	success = true
	return written, nil
}
