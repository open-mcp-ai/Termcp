package session

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/open-mcp-ai/termcp/internal/ansi"
	"github.com/open-mcp-ai/termcp/internal/buffer"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// NO LOCK HIERARCHY. Session metadata is an immutable snapshot (live); shell
// teardown use atomic flags and re-checks (see shells.go), so channel opens dial
// outside any lock (AGENTS.md rule 1). Callbacks and closed flags are atomics.

func (s *Session) readOutput(ctx context.Context, readerID int, timeout time.Duration, stripAnsi bool, maxLines int, persist bool, maxBytes int) (string, error) {
	data, err := s.buf.ReadLimited(ctx, readerID, timeout, maxBytes, maxLines, nil)
	if err != nil && err != io.EOF {
		return "", err
	}
	output := string(data)
	if stripAnsi {
		output = ansi.Strip(output)
		output = ansi.Compact(output)
	}
	// Output is recorded at the write source (pipeToBuffer), not here, so it is
	// recorded exactly once regardless of which reader consumes it.
	return output, nil
}

// ReadOutput reads new output using the default reader.
// maxBytes limits the returned output in bytes; 0 means no limit.
func (s *Session) ReadOutput(ctx context.Context, timeout time.Duration, stripAnsi bool, maxLines int, maxBytes int) (string, error) {
	return s.readOutput(ctx, s.readerID, timeout, stripAnsi, maxLines, true, maxBytes)
}

// ReadOutputForReader reads new output for a specific reader ID.
// maxBytes limits the returned output in bytes; 0 means no limit.
func (s *Session) ReadOutputForReader(ctx context.Context, readerID int, timeout time.Duration, stripAnsi bool, maxLines int, maxBytes int) (string, error) {
	return s.readOutput(ctx, readerID, timeout, stripAnsi, maxLines, true, maxBytes)
}

// ReadTerminalStream reads PTY output for a reader without appending to the byte log (high-frequency UI streaming).
// If maxBytes > 0, each call returns at most that many raw bytes (for WebSocket/SSE chunking); 0 means one full drain to end of buffer.
//
// The second return value is this read's RAW window (before any cleaning), so a
// caller that needs to select bytes by producer - stream filtering - works from
// the same read the cursor consumed; a cursor can only be read once. The third
// is the raw stream's partial tail: how many bytes at the end of THIS read
// follow the last '\n'. Both are properties of the raw window, computed before
// any cleaning, so line-protocol consumers know whether the chunk they received
// ends on a line boundary whatever stripping did to the text.
func (s *Session) ReadTerminalStream(ctx context.Context, readerID int, timeout time.Duration, stripAnsi bool, maxLines int, maxBytes int, trim buffer.TrimTail) (string, []byte, int64, error) {
	cs := s.PrimaryShell()
	if cs == nil {
		return "", nil, 0, fmt.Errorf("session shell has exited")
	}
	return cs.ReadTerminalStream(ctx, readerID, timeout, stripAnsi, maxLines, maxBytes, trim)
}

// OutputByteRange returns a copy of retained raw output bytes [start, start+max) and total retained length.
func (s *Session) OutputByteRange(start int64, max int) ([]byte, int64, error) {
	if s.buf == nil {
		return nil, 0, fmt.Errorf("output buffer unavailable")
	}
	data, total := s.buf.ByteRange(start, max)
	return data, total, nil
}

// OutputBaseOffset is the absolute offset of the earliest retained byte.
func (s *Session) OutputBaseOffset() int64 {
	if s.buf == nil {
		return 0
	}
	return s.buf.BaseOffset()
}

// BufferLen returns retained raw output length in bytes (for tail slicing).
func (s *Session) BufferLen() int64 {
	if s.buf == nil {
		return 0
	}
	return s.buf.Len()
}

// DefaultReaderID is the reader every channel mints first, and the one `read` uses when
// the caller names no reader_id. It is a convention between two packages (the channel
// creates it, the MCP layer reads it), so it is named once here instead of being the
// literal 0 in both.
const DefaultReaderID = 0

// DefaultOutputReaderID is the first ring-buffer reader created with the session.
// MCP read_output defaults to this ID. The Web UI loads older bytes via GET /output-range and streams new output with RegisterReader().
func (s *Session) DefaultOutputReaderID() int {
	return s.readerID
}

// RegisterReaderSeededFromDefault registers a new output reader seeded from the default reader
// (atomic under buffer lock) so the web stream does not compete with MCP read_output on reader 0.
func (s *Session) RegisterReaderSeededFromDefault() (int, error) {
	return s.buf.NewReaderSeededFrom(s.readerID)
}

// RegisterReaderFromBufferStart registers a reader at the start of the retained transcript
// so Web UI / SSE clients replay full in-memory scrollback after reconnect.
func (s *Session) RegisterReaderFromBufferStart() (int, error) {
	return s.buf.NewReaderFromStart()
}

// RegisterReader creates a new independent reader and returns its ID.
func (s *Session) RegisterReader() (int, error) {
	return s.buf.NewReader()
}

// UnregisterReader removes a reader by ID.
func (s *Session) UnregisterReader(id int) {
	s.buf.Unregister(id)
}

func (s *Session) HasMoreOutput(readerID int) bool {
	return s.buf.HasMore(readerID)
}

// OutputChanges is the channel that closes when this shell's stream changes: bytes
// arrived, the stream was sealed, or a reader moved. A caller waiting for output takes it
// before it measures the stream and then selects on it — see buffer.Wake.
//
// NIL MEANS "NO SUCH SIGNAL", which is a shell whose buffer is gone (a closed session read
// through the log). A caller selecting on a nil channel waits forever, so it must bound
// the wait with its own deadline.
func (cs *ChildShell) OutputChanges() <-chan struct{} {
	if cs.buf == nil {
		return nil
	}
	return cs.buf.Wake()
}

// ReaderCursor returns the reader's current byte position in the retained buffer.
func (s *Session) ReaderCursor(readerID int) int64 {
	if s.buf == nil {
		return -1
	}
	return s.buf.Cursor(readerID)
}

func (s *Session) IsBufferClosed() bool {
	return s.buf.IsClosed()
}

// RegisterReader creates a new output reader for this child shell.
func (cs *ChildShell) RegisterReader() (int, error) {
	return cs.buf.NewReader()
}

// RegisterReaderFromBufferStart creates a reader seeded at the start of the retained transcript.
func (cs *ChildShell) RegisterReaderFromBufferStart() (int, error) {
	return cs.buf.NewReaderFromStart()
}

// UnregisterReader removes a reader by ID.
func (cs *ChildShell) UnregisterReader(id int) {
	cs.buf.Unregister(id)
}

// ReadTerminalStream reads PTY output for a reader without appending to the byte log.
// The second return value is the raw window (before any cleaning) and the third
// its partial tail (bytes after the last '\n' of this read); see the Session
// wrapper above.
func (cs *ChildShell) ReadTerminalStream(ctx context.Context, readerID int, timeout time.Duration, stripAnsi bool, maxLines int, maxBytes int, trim buffer.TrimTail) (string, []byte, int64, error) {
	data, err := cs.buf.ReadLimited(ctx, readerID, timeout, maxBytes, maxLines, trim)
	if err != nil && err != io.EOF {
		return "", nil, 0, err
	}
	partial := int64(len(data))
	if idx := bytes.LastIndexByte(data, '\n'); idx >= 0 {
		partial -= int64(idx + 1)
	}
	output := string(data)
	if stripAnsi {
		output = ansi.Strip(output)
		output = ansi.Compact(output)
	}
	return output, data, partial, nil
}

// SeekReader moves one reader's cursor, backwards included.
//
// ReadTerminalStream commits as it hands bytes over: the cursor moves to the end of the
// window before the caller has decided whether those bytes can be DELIVERED. A caller
// that cannot use them — a render refusing a window that would not survive JSON, a
// charset the caller has not named yet — has to put them back, or the refusal destroys
// exactly the data whose remedy it names: the caller reads `pass --encoding gbk`, passes
// it, and gets 204 because the bytes are gone (issue #200).
//
// Backwards is allowed here and denied in AdvanceDefaultReader for a reason: that one
// exists so a positional read cannot forget bytes already SHOWN, and this one exists so
// a refusal cannot lose bytes never shown.
func (cs *ChildShell) SeekReader(readerID int, pos int64) error {
	if cs.buf == nil {
		return fmt.Errorf("output buffer unavailable")
	}
	return cs.buf.Seek(readerID, pos)
}

// HasMoreOutput returns whether the given reader has unread data.
func (cs *ChildShell) HasMoreOutput(readerID int) bool {
	return cs.buf.HasMore(readerID)
}

// ReaderCursor returns the reader's current byte position in the retained buffer.
func (cs *ChildShell) ReaderCursor(readerID int) int64 {
	if cs.buf == nil {
		return -1
	}
	return cs.buf.Cursor(readerID)
}

// AdvanceDefaultReader moves this channel's default reader (the one `read` uses when
// the caller names no reader_id) to pos, never backwards.
//
// A positional read does not move any cursor, so a caller whose flow is
// `run; run; run; read` got the whole channel replayed from byte zero on that last
// read — the bytes it had already been shown. Advancing here is what makes `read`'s
// documented default ("the new bytes since the last read") true for the flow callers
// actually use. Never backwards, because `run` showing a window that starts before the
// cursor is not a reason to forget bytes already shown.
func (cs *ChildShell) AdvanceDefaultReader(pos int64) {
	if cs.buf == nil {
		return
	}
	// Reader 0 is minted at channel creation for exactly this purpose (see
	// newShell: "default reader 0 for MCP read_output").
	if cur := cs.buf.Cursor(DefaultReaderID); cur >= pos {
		return
	}
	// A failed seek is not worth failing the call for: the bytes are in the reply
	// either way, and the worst case is the old behaviour of re-showing them.
	_ = cs.buf.Seek(DefaultReaderID, pos)
}

func (cs *ChildShell) IsBufferClosed() bool {
	return cs.buf.IsClosed()
}

// OutputByteRange returns a copy of retained raw output bytes [start, start+max) and total retained length.
func (cs *ChildShell) OutputByteRange(start int64, max int) ([]byte, int64, error) {
	if cs.buf == nil {
		return nil, 0, fmt.Errorf("output buffer unavailable")
	}
	data, total := cs.buf.ByteRange(start, max)
	return data, total, nil
}

// OutputBaseOffset is the absolute offset of the earliest retained byte.
func (cs *ChildShell) OutputBaseOffset() int64 {
	if cs.buf == nil {
		return 0
	}
	return cs.buf.BaseOffset()
}

// BufferLen returns retained raw output length in bytes.
func (cs *ChildShell) BufferLen() int64 {
	if cs.buf == nil {
		return 0
	}
	return cs.buf.Len()
}

// pipeDrainGrace bounds how long a shell waits for the transport to hand over
// the bytes still buffered after the process reported exit. The normal path
// finishes in microseconds (the channel EOF follows exit-status immediately);
// the grace only covers a peer that never closes its channel.
const pipeDrainGrace = 2 * time.Second

// pipeToBuffer pipes one of a child shell's output streams into the buffer.
//
// The stream source (stdout or stderr) rides along so the transcript can tell
// the two apart: the bytes land in the same log.bin either way - one stream,
// one offset space - but the stream-switch index records where stderr begins
// and ends, which is what lets a line-protocol consumer read stdout alone.
// On a pty shell the stderr reader never delivers: the terminal merges stderr
// at the source, so pty transcripts simply have no stderr ranges.
//
// The loop runs until the reader reports an error (normally io.EOF once the
// channel is closed after the process exits). It must NOT stop on cs.done: the
// SSH session reports exit-status as soon as the process is gone, while the
// trailing stdout may still be sitting unread in the channel buffer — bailing
// out on cs.done truncated the tail of fast commands.
func (cs *ChildShell) pipeToBuffer(r io.Reader, stderr bool) {
	p := cs.parent.Load()
	if p != nil {
		p.doneWG.Add(1)
	}
	cs.pipeWG.Add(1)
	go func() {
		if p != nil {
			defer p.doneWG.Done()
		}
		defer cs.pipeWG.Done()
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				// With a log attached, the log is written FIRST and the offset it
				// returns is the one the memory buffer is told to expect: a byte's
				// position is established by the durable log and the buffer only caches
				// it. If the two ever disagree, WriteAt reports it here instead of
				// letting every later read silently address the wrong byte.
				//
				// Order also matters for crash safety: a crash between the two writes
				// leaves a byte in the log that no reader saw, which is harmless. The
				// reverse would leave a reader positioned past the end of the durable
				// data.
				var werr error
				if p != nil && p.msgMgr != nil {
					var off int64
					var lerr error
					if stderr {
						off, lerr = p.msgMgr.AppendStderr(p.ID, cs.ID, chunk)
					} else {
						off, lerr = p.msgMgr.AppendOutput(p.ID, cs.ID, chunk)
					}
					if lerr != nil {
						// A failed append means the durable log did not take these bytes.
						// Keeping them only in memory would create exactly the drift this
						// design removes, so stop the transcript rather than serve a stream
						// that cannot be replayed.
						slog.Error("failed to append output to log; stopping transcript",
							"session_id", p.ID, "shell_id", cs.ID, "err", lerr)
						return
					}
					werr = cs.buf.WriteAt(chunk, off)
				} else {
					// No persistence configured: the buffer is the only record, so it
					// numbers its own bytes.
					werr = cs.buf.Write(chunk)
				}
				// A closed buffer means the shell was already sealed; nothing more can be
				// recorded, so stop rather than spin on a dead transcript.
				if werr != nil {
					slog.Error("output buffer rejected write; stopping transcript",
						"session_id", cs.ID, "err", werr)
					return
				}
				if p != nil {
					if fn := p.onOutput.Load(); fn != nil {
						(*fn)(cs.ID)
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()
}

// drainPipes waits for this shell's output pipe goroutines to consume the bytes
// buffered in the transport, so the transcript is complete before the buffer is
// sealed for readers. Callers must run it before cs.buf.Close().
//
// The wait stays bounded: a transport that never reports EOF gets its read side
// closed (which ends the stream as soon as the peer answers, and unblocks a
// reader stuck on a dead transport when the mux tears down).
func (cs *ChildShell) drainPipes() {
	drained := make(chan struct{})
	go func() {
		cs.pipeWG.Wait()
		close(drained)
	}()
	select {
	case <-drained:
		return
	case <-time.After(pipeDrainGrace):
	}
	slog.Debug("output pipe still open after process exit; closing readers", "child_shell_id", cs.ID)
	if cs.execSession != nil {
		cs.execSession.CloseReaders()
	}
	select {
	case <-drained:
	case <-time.After(pipeDrainGrace):
		slog.Debug("output pipe did not drain; sealing buffer anyway", "child_shell_id", cs.ID)
	}
}

// retainHistory keeps the shell's final metadata for the retained per-shell
// tabs. A CLOSED shell is deleted; an ARCHIVED one is kept.
//
// The distinction is the whole point of having two close paths. `closed` means the
// erase (CloseChildShell / DELETE): the caller asked for the record to go, so nothing
// is retained and the watcher below re-deletes anything that raced the purge.
// `archived` means the ordinary tab close (ArchiveChildShell): the channel stops, its
// tab goes, and the snapshot keeps the entry so the archive can still show the
// channel and resolve its transcript.
func (cs *ChildShell) retainHistory(p *Session) {
	if cs.closed.Load() && !cs.archived.Load() {
		return
	}
	p.shellHistory.Store(cs.ID, cs.Info())
}

// startChildReaders starts the stdout/stderr pipe goroutines and exit watcher for a child shell.
func (cs *ChildShell) startReaders() {
	cs.pipeToBuffer(cs.execSession.Stdout, false)
	cs.pipeToBuffer(cs.execSession.Stderr, true)

	if p := cs.parent.Load(); p != nil {
		p.watchWG.Add(1)
	}
	go func() {
		if p := cs.parent.Load(); p != nil {
			defer p.watchWG.Done()
		}
		<-cs.execSession.Done()
		// Drain the output still buffered in the transport (exit-status can
		// arrive ahead of the last stdout bytes) and seal the buffer BEFORE
		// publishing the exit. "exited" is the caller's signal that the stream
		// is complete: a read that sees it must find every byte, including the
		// tail of a command that ended as fast as it started.
		cs.drainPipes()
		cs.buf.Close()
		// A CODE THE FAR SIDE REPORTED IS A FACT; the absence of one is not zero. A
		// channel whose transport died — closed by us, dropped by the network — never
		// produced an exit status, and publishing 0 for it made `read` after `close`
		// assert a clean exit that nothing observed.
		if code, ok := cs.execSession.ExitStatus(); ok {
			// Exit code first: a reader that observes "exited" must also observe the
			// code, so the two stores cannot be seen in the wrong order.
			cs.setExitCode(code)
		}
		cs.setStatus(api.SessionExited)
		// Done is the finalization signal, not the process-exit signal: it
		// closes only after the output is drained and the exit code published,
		// so a waiter that wakes on it can read both without racing the watcher.
		cs.closeOnce.Do(func() { close(cs.done) })
		// Retain this shell's final metadata for the retained per-shell tabs —
		// unless the user explicitly closed it. Store-then-recheck: a manual close
		// racing this store re-deletes the entry below, so a closed shell can
		// never survive in the retained snapshot (no lock needed: CloseChildShell
		// always sets closed before its purge).
		if p := cs.parent.Load(); p != nil {
			cs.retainHistory(p)
			if cs.closed.Load() && !cs.archived.Load() {
				p.shellHistory.Delete(cs.ID)
			}
		}
		// Keep the exited ChildShell in the parent map until explicit close/Delete.
		// This preserves its closed buffer so shell_output and WebUI can drain
		// final output after a fast pipe command has already exited.
		deliberate := cs.deliberateClose.Load()
		reparent := cs.parent.Load()
		// Snapshot the exit code: a concurrent CloseChildShell/TerminateShell may
		// publish its own while this watcher runs.
		exitCode := cs.exitCodeValue()
		if reparent != nil {
			if fn := reparent.onShellExit.Load(); fn != nil {
				(*fn)(cs.ID, exitCode)
			}
			reparent.notifyChildChange()
		}
		// If the shell ended due to SSH disconnect (not deliberate close and not
		// clean process exit), tear down the session. exitOnce ensures once.
		// The session-level transport watcher reports the same loss from the
		// connection's own point of view; markDead is idempotent, so both firing is
		// harmless and the one that sees it first records the message.
		if reparent != nil && !deliberate && cs.execSession.Aborted() {
			slog.Debug("session DEAD via transport abort", "session_id", reparent.ID, "child_shell_id", cs.ID)
			reparent.markDeadWithMessage(transportLostMessage)
		}
		// A shell ending — cleanly or not — never ends the container. The session
		// owns the SSH transport, and that transport is what carries forwards, SFTP
		// and new shell channels; a run-to-exit pipe command finishing (or every
		// shell being closed) must leave all of those working. Only an aborted
		// transport, session_terminate, or manager shutdown flips a session DEAD --
		// unless the session was created as one-shot, which is the one case where
		// the caller said its work ends with this program.
		if reparent != nil {
			reparent.closeIfLastShellEnded()
		}
		slog.Debug("child shell exited", "child_shell_id", cs.ID, "exit_code", cs.exitCodeValue())
	}()
}
