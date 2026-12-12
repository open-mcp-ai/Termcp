package sshserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/charmbracelet/ssh"
	"github.com/open-mcp-ai/termcp/internal/shell"
	"github.com/pkg/sftp"
)

// CommandHandler runs one session in-process instead of spawning a process. args
// are the argv the client sent after the command name, and the returned code is
// the session's exit status. sess carries the channel's stdio, and its context
// is canceled when the client goes away — a handler that blocks must select on
// it or on a read returning EOF.
type CommandHandler func(ctx context.Context, sess ssh.Session, args []string) int

// Server wraps an internal SSH server.
type Server struct {
	server   *ssh.Server
	listener *inMemListener
	started  atomic.Bool
	// pending maps one-time username -> password in a sync.Map. Successful auth
	// consumes the entry with LoadAndDelete: lock-free, single-use.
	pending sync.Map // user string -> password string
	// builtins maps a command name to the in-process handler that serves it.
	builtins sync.Map // name string -> CommandHandler
}

// RegisterCommand teaches the server a command it serves in-process: a session
// whose first argv word is name is handed to h instead of being exec'd. It is
// how the extension layer carries an HTTP MCP server over the in-memory channel
// without starting a second process, and it is deliberately an explicit
// registration rather than a name the server knows on its own — the sshserver
// stays a transport, and the thing being carried stays in the package that owns
// it.
func (s *Server) RegisterCommand(name string, h CommandHandler) {
	if strings.TrimSpace(name) == "" || h == nil {
		return
	}
	s.builtins.Store(name, h)
}

// builtin returns the handler for a command name, or nil when the name is not a
// built-in and must be exec'd normally.
func (s *Server) builtin(name string) CommandHandler {
	v, ok := s.builtins.Load(name)
	if !ok {
		return nil
	}
	h, _ := v.(CommandHandler)
	return h
}

// BuiltinForTest exposes builtin to package-external tests, which need to assert
// what a registration did (or did not) install. It has no production caller.
func (s *Server) BuiltinForTest(name string) CommandHandler { return s.builtin(name) }

// ptyContextKey is the per-session context key under which the PTY allocated
// for a session is handed from the session request goroutine to the session
// handler. Keying by session keeps concurrent shells multiplexed on one SSH
// connection apart.
type ptyContextKey struct{ sess ssh.Session }

// ptyOp is one request for the goroutine that owns a PTY.
type ptyOp struct {
	start *exec.Cmd   // non-nil: fork this command onto the PTY
	close bool        // true: tear the PTY down; the owner then exits
	win   *ssh.Window // non-nil: apply this window size
	done  chan error  // nil for a best-effort op (a resize)
}

// sessionPTY owns one PTY through a goroutine, and is the only way to touch it.
//
// WHY AN OWNER GOROUTINE AND NOT A MUTEX. Two goroutines reach this object and
// nothing orders them: the handler forks the command onto the PTY, and the request
// loop tears the PTY down (the closer charmbracelet/ssh defers at session.go:365).
// Inside conpty those two share a heap structure — Spawn reads attrList while
// Close deletes it — so they must not overlap. Measured: without serialisation,
// -race reports conpty.Spawn reading the process thread-attribute list while
// conpty.Close deletes it.
//
// A mutex made that true for the two calls that existed when it was written. An
// owner goroutine makes it true for every call BY CONSTRUCTION, because the handle
// is a local variable inside the owner's closure: it is deliberately not a field of
// this struct, since a field is something a later caller can use without noticing
// the rule. Resizes join the same serialisation, which the mutex never covered.
//
// WHAT THIS CANNOT COVER: charmbracelet/ssh resizes the PTY itself from its own
// winch goroutine (session.go:368 → sess.pty.Resize), and reads the PTY struct
// unlocked in the handler (sess.pty.IsZero at :269/:276) while the request loop
// writes sess.pty.Window at :391. Both ends of that pair are inside the library;
// no arrangement of our code routes them through here.
type sessionPTY struct {
	// term is TERM, copied out at allocation so the command's environment can be
	// built without reaching into the handle.
	term string
	ops  chan ptyOp
	// quit is closed when the owner has served the close and returned, so a late
	// resize or a second close cannot park forever on a channel nobody reads.
	quit chan struct{}
}

// errPTYClosed reports a start attempted after the PTY was torn down: the client
// closed the channel before the command was forked.
var errPTYClosed = errors.New("sshserver: pty closed before the command started")

// newSessionPTY starts the owner and hands it the only two things that touch the
// PTY: the handle and the library's teardown.
func newSessionPTY(pty ssh.Pty, closer func() error) *sessionPTY {
	ps := &sessionPTY{
		term: pty.Term,
		ops:  make(chan ptyOp),
		quit: make(chan struct{}),
	}
	go func() {
		defer close(ps.quit)
		for op := range ps.ops {
			switch {
			case op.start != nil:
				op.done <- pty.Start(op.start)
			case op.close:
				err := closer()
				op.done <- err
				return
			case op.win != nil:
				// Best-effort: a resize the platform refuses is not a session error,
				// and there is nobody to report it to on this path.
				_ = applyWindow(pty, *op.win)
			}
		}
	}()
	return ps
}

// start forks cmd onto the PTY and reports what the platform said.
func (ps *sessionPTY) start(cmd *exec.Cmd) error {
	done := make(chan error, 1)
	select {
	case ps.ops <- ptyOp{start: cmd, done: done}:
	case <-ps.quit:
		return errPTYClosed
	}
	return <-done
}

// close tears the PTY down. Idempotent: after the owner has exited this reports
// success, because the thing the caller wanted is already true.
func (ps *sessionPTY) close() error {
	done := make(chan error, 1)
	select {
	case ps.ops <- ptyOp{close: true, done: done}:
	case <-ps.quit:
		return nil
	}
	return <-done
}

// resize applies a window size, or drops it if the PTY is already gone.
func (ps *sessionPTY) resize(win ssh.Window) {
	select {
	case ps.ops <- ptyOp{win: &win}:
	case <-ps.quit:
	}
}

// takePTY returns the PTY allocated for sess, if any, and clears the stash so the
// connection context does not retain the session.
func takePTY(sess ssh.Session) (*sessionPTY, bool) {
	key := ptyContextKey{sess}
	ps, _ := sess.Context().Value(key).(*sessionPTY)
	if ps == nil {
		return nil, false
	}
	sess.Context().SetValue(key, nil)
	return ps, true
}

// drainWindowChanges applies every window the library delivers on winch to the
// session's PTY.
//
// charmbracelet/ssh runs its own goroutine that consumes winch and applies
// resizes, but it is fire-and-forget: errors are swallowed and nothing revives
// it. If its application of a window silently stops (observed on macOS, where
// resizes stopped reaching the child tty mid-session while every other byte of
// traffic kept flowing), buffered window-changes sit unapplied forever and the
// request loop eventually blocks on the full channel — every later resize of
// the session dies with no error anywhere. This consumer makes resize
// application independent of that goroutine: each window it dequeues is applied
// to the same PTY. It must never discard windows: an earlier discard-only
// consumer (removed in a664a5d) dropped roughly half of all resizes. When both
// consumers are alive they race for each window, but both apply what they get,
// so no window can be lost. Applying is platform-routed (see applyWindow):
// Windows must not reach conpty's Resize, whose geometry cache is unlocked and
// which the library's consumer calls concurrently.
func drainWindowChanges(ps *sessionPTY, winch <-chan ssh.Window) {
	for win := range winch {
		ps.resize(win)
	}
}

// New creates an internal SSH server that communicates in-process via net.Pipe (no TCP port).
func New() *Server {
	s := &Server{}
	srv := &ssh.Server{
		Handler: func(sess ssh.Session) {
			s.handleSession(sess)
		},
		PasswordHandler: func(ctx ssh.Context, password string) bool {
			return s.passwordOK(ctx.User(), password)
		},
		LocalPortForwardingCallback: func(ctx ssh.Context, dHost string, dPort uint32) bool {
			return true
		},
		ChannelHandlers: map[string]ssh.ChannelHandler{
			"session":      ssh.DefaultSessionHandler,
			"direct-tcpip": ssh.DirectTCPIPHandler,
		},
		SubsystemHandlers: map[string]ssh.SubsystemHandler{
			"sftp": func(sess ssh.Session) {
				srv, err := sftp.NewServer(sess)
				if err != nil {
					slog.Error("sftp server start", "err", err)
					return
				}
				srv.Serve()
			},
		},
	}
	_ = srv.SetOption(ssh.AllocatePty())

	// tcpip-forward (ssh -R): the library ships the handler but no server installs
	// it by default, so without these two lines the request reaches a Server with
	// no handler and is answered "denied by peer" -- which reads to a caller as the
	// target's policy rather than as a feature that was never wired. The callback
	// is what the handler consults before binding, so leaving it nil denies
	// everything even with the handler present.
	//
	// The callback allows every address, and that is not a missing guard. The only
	// way to reach this server is Server.Dial, which is called by exactly one place
	// (session.dialClient) with a one-time credential this process minted -- so the
	// peer asking the server to listen is termcp itself, and there is no trust
	// boundary here to defend. Whether a bind address is acceptable is decided
	// where the decision can be seen: the forward.open capability puts the request
	// in the review queue, and the prompt names the address and says when it is
	// reachable from the network. Refusing 0.0.0.0 here would move that decision
	// into the transport, where nobody approving the operation could see it -- and
	// silently, because the caller reads the refusal as the target's sshd policy.
	fwdTCP := &ssh.ForwardedTCPHandler{}
	srv.RequestHandlers = map[string]ssh.RequestHandler{
		"tcpip-forward":        fwdTCP.HandleSSHRequest,
		"cancel-tcpip-forward": fwdTCP.HandleSSHRequest,
	}
	srv.ReversePortForwardingCallback = func(_ ssh.Context, _ string, _ uint32) bool {
		return true
	}
	// Wrap the allocator so the PTY it creates is closed under the same lock the
	// session handler holds while forking the command onto it (see sessionPTY).
	allocPty := srv.PtyHandler
	srv.PtyHandler = func(ctx ssh.Context, sess ssh.Session, pty ssh.Pty) (func() error, error) {
		key := ptyContextKey{sess}
		if allocPty == nil {
			// No allocator means nothing to own: the library's own PTY handling is
			// all there is, and no PTY is started through this server.
			return func() error { return nil }, nil
		}
		closer, err := allocPty(ctx, sess, pty)
		if err != nil {
			sess.Context().SetValue(key, nil)
			return nil, err
		}
		// THE HANDLE COMES FROM sess.Pty(), NOT FROM THE pty PARAMETER. The argument
		// is the CLIENT'S REQUEST (term, window, modes); the allocator above fills in
		// the actual handle on the session's own copy, so reading it back here is the
		// only place the two meet — on the request goroutine, which is also the one
		// that may be writing a window-change.
		p, winch, ok := sess.Pty()
		if !ok {
			// Nothing was allocated to own: there is no handle to fork onto and no
			// ordering to establish, so the closer goes back as the library gave it.
			return closer, nil
		}
		// The owner is created HERE, on the request goroutine at pty-req time, and
		// not in the handler. That anchoring is what makes the tear-down safe when
		// the handler never runs at all: a client may send pty-req and close the
		// channel without ever sending exec or shell, and the deferred closer still
		// reaches the owner.
		ps := newSessionPTY(p, closer)
		sess.Context().SetValue(key, ps)
		go drainWindowChanges(ps, winch)
		return ps.close, nil
	}
	s.server = srv
	return s
}

// Dial creates a new in-memory connection to this server. The returned net.Conn
// is the client side of a net.Pipe(); the server side is handed to the SSH server
// goroutine for handshake and session handling.
func (s *Server) Dial() (net.Conn, error) {
	if !s.started.Load() {
		return nil, net.ErrClosed
	}
	return s.listener.Dial()
}

// Start begins serving SSH connections on the in-memory listener.
func (s *Server) Start() error {
	pemBytes, err := generateHostKeyPEM()
	if err != nil {
		return fmt.Errorf("generate host key: %w", err)
	}
	if err := s.server.SetOption(ssh.HostKeyPEM(pemBytes)); err != nil {
		return fmt.Errorf("set host key: %w", err)
	}

	s.listener = newInMemListener()
	s.started.Store(true)

	go func() {
		if err := s.server.Serve(s.listener); err != nil {
			slog.Info("ssh server stopped", "err", err)
		}
	}()
	return nil
}

// Stop shuts down the SSH server.
//
// This does not wait for in-flight session handlers: Close() tears down the
// connections, which cancels each session's context, and handleSession uses that
// to kill the child it started. Nothing here needs to join the handlers — the
// goroutine count comes back down on its own — and a WaitGroup on this path would
// add an Add/Wait race (a panic, not an error) to satisfy a wait nobody needs.
func (s *Server) Stop() error {
	if !s.started.Load() {
		return nil
	}
	s.pending.Range(func(k, _ any) bool {
		s.pending.Delete(k)
		return true
	})
	_ = s.listener.Close()
	return s.server.Close()
}

func sshSignalToOSSig(sig ssh.Signal) os.Signal {
	switch sig {
	case "TERM":
		return syscall.SIGTERM
	case "INT":
		return syscall.SIGINT
	case "KILL":
		return syscall.SIGKILL
	case "HUP":
		return syscall.SIGHUP
	default:
		return nil
	}
}

func (s *Server) handleSession(sess ssh.Session) {
	// Interactive sessions get the detected default shell, spawned bare with
	// no injected flags: shell-specific options (e.g. bash's +o histexpand)
	// abort shells that do not implement them, e.g. dash/busybox /bin/sh
	// fails with "illegal option +o histexpand".
	cmdArgs := sess.Command()
	if len(cmdArgs) == 0 {
		sh, shArgs := shell.NewDetector().Argv()
		cmdArgs = append([]string{sh}, shArgs...)
	}

	// A built-in command is served in this process: no fork, no PATH lookup, and
	// the handler owns the channel for as long as the client keeps it open. It
	// needs none of the machinery below — there is no child to signal or to reap,
	// and the session's own context is what ends it.
	if h := s.builtin(cmdArgs[0]); h != nil {
		code := h(sess.Context(), sess, cmdArgs[1:])
		_ = sess.Exit(code)
		return
	}

	// AN EXEC REQUEST IS A COMMAND LINE, AND A COMMAND LINE IS THE SHELL'S JOB.
	//
	// OpenSSH hands an exec payload to the user's login shell: `login_shell -c
	// "<payload>"`. That expands pipes, redirects, variables and globs.
	//
	// A PTY request, by contrast, is an INTERACTIVE invocation — the user gave an
	// exact program to attach a terminal to (e.g. bash, vim, powershell.exe).
	// Wrapping that in `sh -c` puts an MSYS process tree between the PTY and the
	// command, which on Windows breaks ConPTY process reaping. So the wrapper
	// applies to PIPE mode only; PTY mode executes the program directly.
	ps, hasPty := takePTY(sess)
	var cmd *exec.Cmd
	if raw := sess.RawCommand(); len(cmdArgs) > 0 && raw != "" && !hasPty {
		sh, shArgs, extraEnv := shell.NewDetector().CommandLine(raw)
		cmd = exec.Command(sh, shArgs...)
		if len(extraEnv) > 0 {
			cmd.Env = append(append(os.Environ(), sess.Environ()...), extraEnv...)
		}
	} else {
		cmd = exec.Command(cmdArgs[0], cmdArgs[1:]...)
	}

	// Forward signals from client to local process.
	//
	// The channel is registered once and never unregistered. The library reads the
	// slot it lives in from two places — the request loop, under the session lock,
	// and a replay goroutine it starts when a signal arrived before a channel was
	// registered — and that replay goroutine reads it WITHOUT the lock
	// (charmbracelet/ssh session.go, Signals). So the sess.Signals(nil) this code
	// used to do at teardown had no ordering against the read at all, which is the
	// pair the detector reported. Buffering is routine, not exotic: a client can
	// send its signal between exec being accepted and this line.
	//
	// Since the slot is never rewritten, something must keep reading the channel or
	// the request loop blocks sending into it while holding the session lock. So the
	// forwarder starts here, before the child exists, and drains until the
	// connection is gone — the only moment the library stops sending. It receives
	// the process through an atomic because Start writes that field concurrently.
	sigCh := make(chan ssh.Signal, 8)
	sess.Signals(sigCh)

	var sigProc atomic.Pointer[os.Process]
	// THE TREE IS REACHED THROUGH AN ATOMIC FOR THE SAME REASON sigProc IS: the
	// forwarder runs before the process exists, and a TERM that arrives in between
	// must still be able to end it.
	//
	// A TERMINATION REQUEST MEANS THE WHOLE TREE, because on Windows it is the only
	// thing that reaches a child the shell spawned and then waited on (#293): the
	// session's connection context is not cancelled when a single CHANNEL closes, so
	// nothing else in this handler would ever notice `close <channel>`.
	var sigTree atomic.Pointer[processTree]
	// A SIGNAL THAT BEATS THE CHILD IS KEPT, NOT DROPPED.
	//
	// There is nothing to deliver it to yet — the fork has not happened — and the client
	// is entitled to send one as soon as its exec is accepted: a `sleep 60` signalled from
	// the line after `Start` landed before this handler reached exec.Command, and the TERM
	// went nowhere while the process it named ran to completion. That is the shape CI
	// reported on both POSIX legs (`process did not exit after signal`).
	//
	// sshd has no such window: its session loop forks before it reads the next request, so
	// the signal request is answered after the child exists. Here the handler is a
	// goroutine of its own, so the queue is what closes the gap. `ready` is closed once
	// the child is stored and is this goroutine's own cue to replay what it held.
	ready := make(chan struct{})
	go func() {
		deliver := func(sig ssh.Signal) {
			tree := sigTree.Load()
			switch sig {
			case ssh.SIGTERM, ssh.SIGKILL:
				if tree != nil {
					tree.close()
				}
			}
			if proc := sigProc.Load(); proc != nil {
				if osSig := sshSignalToOSSig(sig); osSig != nil {
					_ = proc.Signal(osSig)
				}
			}
		}
		// The goroutine keeps its own copy of the channel, because a closed channel in a
		// select is always ready: the replay has to disable its own case, and clearing the
		// variable the handler closes would be a race with the close itself.
		readyCh := ready
		var early []ssh.Signal
		for {
			select {
			case sig := <-sigCh:
				if sigProc.Load() == nil {
					// Before the child exists. Bounded by the channel's own capacity: sshd
					// buffers signals in a fixed slot too, and a client that sends more than
					// this many before its exec lands has nothing left to say.
					if len(early) < cap(sigCh) {
						early = append(early, sig)
					}
					continue
				}
				deliver(sig)
			case <-readyCh:
				for _, sig := range early {
					deliver(sig)
				}
				early, readyCh = nil, nil
			case <-sess.Context().Done():
				return
			}
		}
	}()

	// The PTY info comes from stashPTY rather than sess.Pty(): the request loop
	// writes sess.pty.Window for every window-change without holding the session
	// lock, so reading that struct here would race it. Window changes are applied
	// by drainWindowChanges plus the library's own drain goroutine.
	if !startProcess(cmd, sess, ps, hasPty) {
		return
	}

	sigProc.Store(cmd.Process)

	// THE SESSION OWNS A TREE, AND THE TREE DIES WITH IT (#293).
	//
	// A session runs one process, and that process runs others: `cmd.exe /c python …`
	// is the normal shape on Windows, where the shell never execs. Closing the channel
	// gives the session's streams an EOF and nothing else, so a program that does not
	// read stdin — a listening port, `ping`, an MCP server — kept running after `close`
	// answered 204. Killing cmd.Process ends the shell and leaves its children behind.
	//
	// So the child is put in a kill-on-close job object and the handle is released at
	// every exit from this function, which is the kernel's guarantee that the tree
	// cannot outlive the channel. On POSIX this is nil: `sh -c cmd` replaces itself
	// with cmd, so there is no tree to own (see process_tree_windows.go).
	tree := newProcessTree(cmd)
	sigTree.Store(tree)
	defer tree.close()
	// The child exists, so a signal no longer has to wait: this is the cue the forwarder
	// replays what it held for exactly this moment. Closed, never sent to — the replay
	// happens once and the case is disabled on the other side.
	close(ready)

	// Wait for the child, but never let a dead connection leave it running.
	//
	// cmd.Wait() blocks until the CHILD exits, and nothing else notices when the
	// client disappears: a dropped connection (server shutdown, a crashed agent, a
	// closed socket) left the shell running as an orphan with this handler blocked
	// on it forever — one leaked goroutine and one leaked process per dropped
	// session, and on Windows a held PTY that later teardowns then fail on. So the
	// wait is raced against the session context, which the library cancels when the
	// connection goes away, and the child is killed if the connection lost.
	//
	// How the wait is performed is platform-specific, and on Windows it matters:
	// waitChild owns that difference (see server_windows.go). The exit code
	// travels back over the channel, so it needs no shared field.
	waitDone := make(chan int, 1)
	go func() { waitDone <- waitChild(cmd, hasPty) }()
	var exitCode int
	select {
	case exitCode = <-waitDone:
	case <-sess.Context().Done():
		// Close the tree FIRST: on Windows it is the only thing that ends a child
		// that ignores its closed streams, and waitDone does not return until that
		// child is gone. cmd.Process.Kill is kept for the case where no job could be
		// made — it is what this path always did — and is redundant otherwise.
		tree.close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		exitCode = <-waitDone
	}

	sess.Exit(exitCode)
}

// describeStartError turns a failed exec into the sentence that names the mistake
// (issue #208.2).
//
// `--argv "cmd /c echo A"` is a COMMAND LINE quoted as one word. The shell grammar is
// right to keep it whole — that is what quoting does — so it reaches exec as a single
// program name, and exec answers `executable file not found in %PATH%`. The caller then
// goes looking in PATH for something that was never in PATH because it was never a
// program. The failure is the quoting, and this is the last layer that can see it: the
// argv arrives already split, so the parse cannot tell "one program whose path has
// spaces" from "a line somebody quoted".
//
// THE TWO READINGS ARE DISAMBIGUATED BY THE LOOKUP, not by the space. A real path with
// spaces (`C:\Program Files\…`) resolves and is left alone; a name that does not
// resolve and contains a space is a line, and the guess costs nothing when it is wrong
// because the suggestion names the form that always works.
func describeStartError(cmd *exec.Cmd, err error) string {
	msg := err.Error()
	name := strings.TrimSpace(cmd.Path)
	if name == "" || !strings.Contains(name, " ") {
		return msg
	}
	if _, lookErr := exec.LookPath(name); lookErr == nil {
		return msg
	}
	return msg + "\n" +
		"this is one word containing spaces, and no program by that name exists: --argv is an\n" +
		"argv, split into a program and its arguments. If you meant a command line, write the\n" +
		"words out (`--argv cmd /c echo A`), or hand the whole line to a shell as a value\n" +
		"(`--argv sh -c $1` with args=[\"echo A; exit 7\"])."
}

// startProcess launches cmd on the session and reports whether it started. On
// failure it has already written the reason to the client and ended the session
// with exit code 1, so the caller's only job is to return.
//
// The two modes are genuinely different, which is why they live together here
// rather than in the caller: with a PTY the process owns the terminal, and
// without one the SSH stream has to be wired up by hand.
func startProcess(cmd *exec.Cmd, sess ssh.Session, ps *sessionPTY, hasPty bool) bool {
	if hasPty {
		setPtySysProcAttr(cmd)
		cmd.Env = append(os.Environ(), "TERM="+ps.term)
		// Through the owner: the library may be tearing the PTY down on the request
		// goroutine at this very moment (see sessionPTY).
		startErr := ps.start(cmd)
		if startErr != nil {
			io.WriteString(sess, describeStartError(cmd, startErr)+"\n")
			sess.Exit(1)
			return false
		}
		return true
	}

	// Pipe mode (no TTY). Use StdinPipe so exec.Cmd does not spawn a stdin copy
	// goroutine that cmd.Wait() would block on forever. We copy the SSH stream to
	// the process stdin in our own goroutine, which unblocks only on client EOF -
	// independent of cmd.Wait(). Without this, any non-interactive command (echo,
	// ls, ...) deadlocks: cmd.Wait() waits for the stdin copy to finish, which
	// waits on sess.Read(), which never returns because the channel only closes
	// after sess.Exit() below (which never runs).
	in, err := cmd.StdinPipe()
	if err != nil {
		io.WriteString(sess, err.Error()+"\n")
		sess.Exit(1)
		return false
	}
	cmd.Stdout = sess
	cmd.Stderr = sess.Stderr()
	setPipeSysProcAttr(cmd)
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		io.WriteString(sess, describeStartError(cmd, err)+"\n")
		sess.Exit(1)
		return false
	}
	go func() {
		_, _ = io.Copy(in, sess)
		in.Close()
	}()
	return true
}
