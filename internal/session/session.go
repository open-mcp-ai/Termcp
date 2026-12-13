package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-mcp-ai/termcp/internal/approval"
	"github.com/open-mcp-ai/termcp/internal/buffer"
	"github.com/open-mcp-ai/termcp/internal/clock"
	"github.com/open-mcp-ai/termcp/internal/message"
	"github.com/open-mcp-ai/termcp/internal/shell"
	"github.com/open-mcp-ai/termcp/internal/sshclient"
	"github.com/open-mcp-ai/termcp/internal/sshserver"
	"github.com/open-mcp-ai/termcp/internal/uid"
	"github.com/open-mcp-ai/termcp/pkg/api"
	"golang.org/x/crypto/ssh"
)

// NO LOCK HIERARCHY. Session metadata is an immutable snapshot (live); shell
// teardown use atomic flags and re-checks (see shells.go), so channel opens dial
// outside any lock (AGENTS.md rule 1). Callbacks and closed flags are atomics.

// OnExitPolicy decides what a session does when its last shell channel ends by
// itself (the user typing `exit`, or a run-to-exit pipe command finishing).
//
// It exists because the container contract and the one-shot use case pull in
// opposite directions: the SSH connection outliving its shells is what keeps
// forwards/SFTP/new channels usable, but an agent that started a session only to
// run one command has nothing left to reuse and leaves a "running" tile behind.
// The policy is per session, so both behaviours coexist.
type OnExitPolicy string

const (
	// OnExitKeep (default) leaves the container running after its last shell ends.
	OnExitKeep OnExitPolicy = "keep"
	// OnExitClose terminates the container once its last shell ends: the session
	// goes DEAD and moves to the archive, and its output stays readable.
	OnExitClose OnExitPolicy = "close"
)

// Config holds parameters for creating a new Session.
type Config struct {
	Command string
	Args    []string
	// Mode applies to the first shell only. Mode is per shell channel; a session
	// is a connection container and owns no mode of its own.
	Mode api.SessionMode
	Name string
	// SSHConfig is the profile name that established this session. It is kept
	// separately from Name because the display name is user-editable.
	SSHConfig string
	Rows      int
	Cols      int
	Remote    *RemoteSSH
	// DefaultShell is the profile's default_shell, kept so shells opened later on
	// this connection resolve their shell the same way the first one did: the
	// caller's command, then this, then the server's own login shell.
	DefaultShell string
	// Approval turns review mode on as the session is created, so a profile can
	// make "every write to this host is reviewed" the default rather than a
	// switch someone has to remember after launching.
	Approval bool
	// OnExit decides what happens to the container when its last shell channel
	// ends by itself. "" or "keep" (the default) leaves it running: an interactive
	// shell the user typed `exit` in, or a pipe command that finished, says
	// nothing about the SSH connection, which still carries forwards, SFTP and
	// new channels. "close" terminates the container when that last shell exits,
	// which is what a one-shot command wants -- it was started to run one program,
	// and leaving the session "running" in the list forever is the cost of
	// treating it like a reusable connection.
	OnExit OnExitPolicy
	// Ctx, when non-nil, cancels the dial: a browser that closed its pending
	// window (or an agent whose request was aborted) stops the connect it started
	// instead of having a session it can no longer reach appear in the list. It
	// applies to establishing the transport only — a created session outlives the
	// request that asked for it, so the caller's request context must NOT be kept.
	Ctx context.Context
	// NoShell creates the container without a primary shell channel. The session
	// then exists to carry SFTP and forwards, which an extension whose purpose is
	// a read-only file window or a declared tunnel wants without paying for a
	// shell nobody will drive. Mode is ignored when NoShell is set.
	NoShell bool
	// Restriction trims which tools may act on this session. It is the mechanism
	// behind extensions: a zero value leaves an ordinary session unrestricted,
	// and a session created from an extension template carries the whitelist the
	// template's author defined.
	Restriction Restriction
	// Namespace marks the session as owned by a subsystem rather than requested
	// by a user. It travels into the session record and the manifest, so the Web
	// UI's cards, the node cards' session counts and the agent's session_list can
	// leave it out while its terminal stays openable by whoever holds its id (see
	// internal/ns). Empty means an ordinary session.
	Namespace string
	// UseHost marks the per-host container `run use:<host>` records into
	// (issue #255). It is copied to api.Session and stored on the manifest.
	UseHost bool
	// InteractiveAuth offers SSH keyboard-interactive to a remote target and makes
	// the session start ASYNCHRONOUSLY: Create returns a session in `awaiting_auth`
	// with no transport yet, and the dial finishes when the questions are answered
	// (or fails on timeout). Nil — the default for every caller that does not ask —
	// keeps the synchronous shape: success or error, never a third state.
	InteractiveAuth *AuthBridge
}

// liveMeta is the mutable half of a session record: the facts that change while the
// session lives. It is replaced as a whole through an atomic pointer, so a reader
// always sees one consistent version — a name that belongs with the status next to it,
// never half of a rename.
//
// WHY A SNAPSHOT AND NOT A LOCK. Every write here is a small, whole-value transition
// (rename, status change, exit code), and there is no invariant that spans two of them.
// The read side is the WebUI list, the agent's `ls session` and the manifest writer:
// they want one coherent record and never want to block a terminal.
type liveMeta struct {
	name       string
	sshConfig  string
	status     api.SessionStatus
	updatedAt  int64
	exitReason string
	// os/osSource are the measured target OS and how it was decided (#318). They
	// belong to the mutable half because a reconnect probes again: the fact expires
	// with the connection it was measured on.
	os       string
	osSource string
}

// loadLive returns the current mutable half, initializing it on first use so a
// zero-value Session cannot return nil.
func (s *Session) loadLive() *liveMeta {
	if st := s.live.Load(); st != nil {
		return st
	}
	st := &liveMeta{
		name:       s.Session.Name,
		sshConfig:  s.Session.SSHConfig,
		status:     s.Session.Status,
		updatedAt:  s.Session.UpdatedAt,
		exitReason: s.Session.ExitReason,
		os:         s.Session.OS,
		osSource:   s.Session.OSSource,
	}
	if s.live.CompareAndSwap(nil, st) {
		return st
	}
	return s.live.Load()
}

// updateLive applies one transition. fn gets a private copy and must not keep it; a
// failed CAS retries with a fresher copy, so a check inside fn is check-and-set.
func (s *Session) updateLive(fn func(*liveMeta)) {
	for {
		cur := s.loadLive()
		next := *cur
		fn(&next)
		if s.live.CompareAndSwap(cur, &next) {
			return
		}
	}
}

// touch records that the session's metadata changed now.
func (s *Session) touch() {
	s.updateLive(func(st *liveMeta) { st.updatedAt = clock.Now() })
}

// liveStatus is the session's status. Every internal read goes through here; the
// embedded copy is deliberately blank (see the struct comment).
func (s *Session) liveStatus() api.SessionStatus { return s.loadLive().status }

// Session wraps an interactive process session managed over SSH.
// Session is a connection container; terminal I/O is addressed by shell_id via ChildShell.
type Session struct {
	// api.Session holds the IMMUTABLE half of the record: id, command, mode, sizes,
	// namespace, endpoint. It is written once at construction and never again.
	//
	// The mutable half lives in live, below, and the same fields here are
	// DELIBERATELY LEFT EMPTY — name, ssh config, status, timestamps, exit code and
	// reason. A field read that bypasses live therefore yields "" or 0 rather than a
	// plausible stale value, so the mistake shows up in the first test instead of at
	// 3am. Info() is what rebuilds one complete record for readers.
	api.Session
	incompleteShells bool // immutable after restore, protects unreadable shell logs

	live          atomic.Pointer[liveMeta]
	closing       atomic.Bool // blocks new child channels and approval reconfiguration
	closeLater    atomic.Bool // a deferred close was requested (#255); fulfilled by closeIfLastShellEnded
	terminateOnce sync.Once
	deadOnce      sync.Once
	exitOnce      sync.Once
	// execSession is the transport. It is an atomic pointer rather than a plain field
	// because a PENDING session is visible before its dial finishes: the write happens
	// in the dial goroutine while the list, the Web UI and the locator may already be
	// reading the session. Readers that need to know whether a transport exists check
	// liveStatus first; Load() is what makes that check sound.
	execSession atomic.Pointer[sshclient.ExecSession]
	buf         *buffer.Buffer
	readerID    int
	msgMgr      *message.Manager
	// authBridge is the keyboard-interactive bridge this session answers challenges
	// through, nil when the session was not created for one. Written once at
	// construction.
	authBridge *AuthBridge
	// settled is closed once a background dial (NewPending) has finished, and
	// dialErr says how it went. A synchronous session leaves settled nil — it has
	// already settled. Both are written by the dial goroutine before the close, so
	// a reader that observed the close needs no lock.
	settled chan struct{}
	dialErr error
	// scope owns the session's lifecycle resources (forwards, notification rules,
	// minted credentials, readers). Subsystems attach themselves at creation;
	// Release() in finalize cascades the teardown in LIFO order.
	scope          *ResourceScope
	onDead         atomic.Pointer[func()] // invoked once when the session turns DEAD; assigned by the manager right after New(), while exit watchers may already be reading
	onChildChange  atomic.Pointer[func()] // invoked when child shells are added/removed; assigned under the same constraint
	onOutput       atomic.Pointer[func(shellID string)]
	onInput        atomic.Pointer[func(shellID string, src InputSource, submit bool)] // invoked when a shell receives input
	onShellExit    atomic.Pointer[func(shellID string, exitCode *int)]
	onShellClose   atomic.Pointer[func(shellID string)]
	enterCRLF      bool         // line-ending for pipe-mode enter (\r\n for cmd/powershell, \n for unix)
	defaultShell   string       // profile default_shell, applied to shells opened later
	onExit         OnExitPolicy // what to do when the last shell ends by itself
	primaryShellID string       // first shell id (≠ session id); addressed by session-level helpers; empty when NoShell
	primaryMode    api.SessionMode
	nextShellIndex atomic.Int64 // monotonically assigns channel indexes; no lock, no field beside it
	restriction    Restriction  // the zero value is unrestricted; see Config.Restriction

	shells sync.Map // *ChildShell by ID
	// approval gates input for the whole session when non-nil (see approval.go).
	// It is session-scoped because production access is per-target: one
	// deployment can hold a scratch host and a prod host at the same time.
	approval atomic.Pointer[approvalState]
	// retainedQueue holds the closed queue after approval mode is disabled or the
	// session closes, so /api/approvals can still report the terminal cancelled
	// state to a harness or an auditor (issue #217). It gates nothing.
	retainedQueue atomic.Pointer[approval.Queue]
	// approvalSink is the change handler installed before approval mode is
	// enabled, so a handler set at startup is not lost.
	approvalSink atomic.Pointer[func(sessionID string, req approval.Request)]

	// shellHistory retains the last-known per-shell metadata (id, name, status)
	// so a DEAD session can still render per-shell tabs after shells leave the
	// live map on exit. Also persisted to the shell manifests for restart restore.
	shellHistory sync.Map // string → api.Session
	// doneWG tracks live output pipe goroutines so markDead can flush their final
	// log writes before the session is observed as exited.
	doneWG sync.WaitGroup
	// watchWG tracks per-shell exit-watcher goroutines. The watcher performs the
	// final log writes and persist() after the transport closes, so finalize must
	// wait for them: otherwise Delete could return (and a caller could purge/remove
	// the data dir) while a watcher is still appending log.bin. The watcher is
	// deliberately not in doneWG: markDead (called *by* the watcher on a pipe exit)
	// waits on doneWG, so adding the watcher there would self-deadlock.
	watchWG sync.WaitGroup
	// readerGate is a ONE-SLOT CHANNEL TOKEN, not a mutex: holding the token means
	// "I am inside the registration-or-DEAD decision". It orders "a shell starts its
	// readers" against "the DEAD transition begins waiting for them", which a
	// WaitGroup cannot do by itself — Add must happen before Wait, and
	// createChildShell's re-check and the Add that follows are two steps, so
	// markDead could store closing and sample the counter in between. That leaves
	// an Add on the far side of a Wait that already saw zero: undefined, and what
	// the race detector reports. Both sides hold the token across their store/Add;
	// the sections are memory only and the Wait itself stays outside.
	readerGate chan struct{}
}

// newResourceID mints one resource id. Session and shell ids are the same kind
// of value — a short opaque token that names an object in a URL and on disk — so
// they come from one place rather than two copies of the same expression. The
// 12-hex-character form keeps ids short enough to read out of a URL while
// staying collision-free in practice; storage.validateID accepts it (lowercase
// hex is within [a-zA-Z0-9_-]).
func newResourceID() string {
	// Six bytes, twelve hex characters. The previous spelling sliced a UUID
	// string, which kept its dash — an id that is 11 hex characters and one
	// separator, for no reason a reader could recover.
	return uid.Hex(6)
}

// New creates and starts a new Session.
// internal must be the built-in sshserver.Server (after Start) when cfg.Remote is nil; it may be nil for remote-only callers.
func New(internal *sshserver.Server, cfg Config, msgMgr *message.Manager) (*Session, error) {
	s := newSessionRecord(cfg, msgMgr, api.SessionRunning)
	if err := s.startTransport(internal, cfg); err != nil {
		return nil, err
	}
	return s, nil
}

// NewPending creates a session record WITHOUT opening a connection, so the
// session is addressable — listable, closable, and the thing a challenge is
// answered through — while its handshake is still in flight. StartDial finishes
// it; until then it is `awaiting_auth` and has no channel.
//
// It exists for keyboard-interactive authentication and nothing else: a question
// the host asks DURING the handshake cannot be answered from the profile, so the
// caller has to be told about it before the dial can finish. Every other connect
// uses New, where "created" and "connected" are the same instant and a failure
// leaves no session behind.
func NewPending(cfg Config, msgMgr *message.Manager) *Session {
	s := newSessionRecord(cfg, msgMgr, api.SessionAwaitingAuth)
	s.settled = make(chan struct{})
	return s
}

// StartDial begins the background dial of a session made by NewPending and
// settles the record in place: the same id moves to running (or to error, with
// the reason), so a caller holding the id never has to look it up again.
//
// THE DIAL IS INSIDE THE CLOSURE, not an argument to it: `go f(g())` evaluates g()
// in the CALLING goroutine, so the one-line version of this would have blocked the
// caller for the whole handshake — a function whose name says "start" that waits.
func (s *Session) StartDial(internal *sshserver.Server, cfg Config) {
	go func() { s.settleDial(s.startTransport(internal, cfg)) }()
}

// AwaitDial blocks until a background dial has settled and reports why it failed
// (nil on success). A session created by New has already settled, so this returns
// at once: a caller never has to know which kind it holds.
func (s *Session) AwaitDial(ctx context.Context) error {
	if s.settled == nil {
		return nil
	}
	select {
	case <-s.settled:
		return s.dialErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// AuthBridge is the keyboard-interactive bridge this session answers challenges
// through, or nil when it was not created for one.
func (s *Session) AuthBridge() *AuthBridge { return s.authBridge }

// settleDial publishes the outcome of a background dial.
//
// ORDER MATTERS: the bridge is told LAST, because "the handshake finished" is
// what releases a caller waiting on `connect --auth` or `auth`, and that caller
// then reads the channel the handshake produced. Publishing before the shell
// exists would answer "authenticated" with no shell id to give.
func (s *Session) settleDial(err error) {
	if err == nil {
		s.updateLive(func(st *liveMeta) { st.status = api.SessionRunning; st.updatedAt = clock.Now() })
	} else if !s.closing.Load() {
		// A session closed while its handshake was in flight is already DEAD; the
		// close is the reason, and the dial's error is a consequence of it.
		s.updateLive(func(st *liveMeta) {
			st.status = api.SessionError
			st.updatedAt = clock.Now()
			if st.exitReason == "" {
				st.exitReason = "❌ " + err.Error()
			}
		})
	}
	s.dialErr = err
	if s.settled != nil {
		close(s.settled)
	}
	if s.authBridge != nil {
		s.authBridge.Finish(err)
	}
}

// newSessionRecord assembles the half of a session that needs no connection: its
// identity, its immutable record and its live metadata. startTransport adds the
// rest.
//
// THE SPLIT IS AT THE DIAL, and everything the record owns is decided from the
// config alone. That is why a pending session is a COMPLETE record rather than a
// placeholder rewritten in place: a field written after the session is visible to
// other goroutines would need a lock around every reader, and the readers are the
// whole product (the list, the Web UI, the locator).
func newSessionRecord(cfg Config, msgMgr *message.Manager, status api.SessionStatus) *Session {
	sessionID := newResourceID()
	name := cfg.Name
	if name == "" {
		name = fmt.Sprintf("session-%s", sessionID)
	}

	// WHICH WAY THIS SESSION GOES IN IS A PROPERTY OF THE CONFIG, not of the dial:
	// the two values are "internal" (this process's own loopback sshd) and
	// "remote", and DialClient answers with the same word. Deciding it here is what
	// lets a pending session carry a complete record before the connection exists.
	sshEndpointPublic := "internal"
	if isRemote(cfg) {
		sshEndpointPublic = "remote"
	}

	// Determine the target shell family so press_enter sends the right line
	// ending. For internal sessions the target is the local host, so we probe
	// it via the shell detector. For remote sessions the target OS is unknown
	// without an extra round-trip; unix (\n) is the safe default for SSH targets.
	enterCRLF := false
	detectedShell := cfg.DefaultShell
	if sshEndpointPublic == "internal" {
		if path, family, _ := shell.NewDetector().Detect(); family != "unix" {
			enterCRLF = true
			detectedShell = family + " (" + filepath.Base(path) + ")"
		} else if path != "" {
			detectedShell = family + " (" + filepath.Base(path) + ")"
		}
	}

	s := &Session{
		readerGate: make(chan struct{}, 1),
		Session: api.Session{
			ID:            sessionID,
			Name:          name,
			SSHConfig:     cfg.SSHConfig,
			Command:       cfg.Command,
			Args:          cfg.Args,
			Status:        status,
			CreatedAt:     clock.Now(),
			UpdatedAt:     clock.Now(),
			Rows:          cfg.Rows,
			Cols:          cfg.Cols,
			SSHEndpoint:   sshEndpointPublic,
			DetectedShell: detectedShell,
			Namespace:     cfg.Namespace,
			UseHost:       cfg.UseHost,
		},
		enterCRLF:    enterCRLF,
		defaultShell: cfg.DefaultShell,
		onExit:       normalizeOnExit(cfg.OnExit),
		restriction:  cfg.Restriction,
		msgMgr:       msgMgr,
		scope:        newResourceScope(),
		authBridge:   cfg.InteractiveAuth,
	}
	s.live.Store(&liveMeta{
		name:       name,
		sshConfig:  cfg.SSHConfig,
		status:     status,
		updatedAt:  s.Session.UpdatedAt,
		exitReason: "",
	})
	// Blank what live owns, so the embedded copy can never be mistaken for the
	// authoritative one (see the struct comment).
	s.Session.Name = ""
	s.Session.SSHConfig = ""
	s.Session.Status = ""
	s.Session.UpdatedAt = 0

	// Message-manager session state is a session-scoped resource: release it
	// through the same cascade that closes forwards and notification rules.
	if msgMgr != nil {
		s.AttachCleanup(func() { msgMgr.ForgetSession(sessionID) })
	}

	// THE PRIMARY CHANNEL'S IDENTITY IS MINTED BEFORE THE TRANSPORT, for the same
	// reason the endpoint is: it is a property of what was asked for, not of what
	// answered. A shell-less container skips it (and skips the buffer), because it
	// will never have a channel — the id would only be an id nobody can use.
	if !cfg.NoShell {
		shellID := newResourceID()
		buf := buffer.New(1024 * 1024)
		rid, _ := buf.NewReader()
		s.buf = buf
		s.readerID = rid
		s.primaryShellID = shellID
		s.primaryMode = cfg.Mode
		s.nextShellIndex.Store(1)
	}
	return s
}

// startTransport dials the transport and attaches it: the primary channel, the
// transport watcher, the measured OS. On return the session has a connection.
func (s *Session) startTransport(internal *sshserver.Server, cfg Config) error {
	es, _, err := dialTransport(internal, cfg, cfg.Mode == api.ModePTY)
	if err != nil {
		return err
	}
	// The dial can also finish in the same instant the caller gives up. Dropping
	// the transport here rather than registering it keeps the promise the cancel
	// makes: after a cancelled request, no session exists to be listed. Without
	// this the race is small but real -- a fast host completes the dial just as
	// the window closes, and the session appears with nobody attached to it.
	if cfg.Ctx != nil && cfg.Ctx.Err() != nil {
		_ = es.Close()
		return cfg.Ctx.Err()
	}
	s.execSession.Store(es)

	// A shell-less container is a connection that exists to carry SFTP and
	// forwards. It skips the primary channel entirely, so the first shell opened
	// on it later still becomes channel 1 — the public numbering a locator
	// (termcp://#<sid>:1) refers to. Only the transport is watched, which is the
	// one observer that survives having no shells at all.
	if cfg.NoShell {
		s.watchTransport(es)
		slog.Debug("session started without a shell", "session_id", s.ID, "ssh_endpoint", s.SSHEndpoint)
		return nil
	}

	root := &ChildShell{
		ID:          s.primaryShellID,
		Index:       1,
		Name:        s.loadLive().name,
		execSession: es,
		buf:         s.buf,
		done:        make(chan struct{}),
		CreatedAt:   clock.Now(),
		enterCRLF:   s.enterCRLF,
		mode:        cfg.Mode,
	}
	root.setStatus(api.SessionRunning)
	root.rows.Store(int32(cfg.Rows))
	root.cols.Store(int32(cfg.Cols))

	// "Process started" is a session lifecycle event, not shell output. It used to
	// be stored as a system message; the new layout has no message records, so it
	// is logged rather than persisted as a transcript entry. Session lifecycle is
	// still visible in the session manifest's status and timestamps.
	slog.Debug("session ready", "session_id", s.ID, "shell_id", root.ID)
	// Attach the root to the session BEFORE starting its readers so the output
	// pipe and exit watcher see a live parent + message manager from the first
	// byte. Starting readers first used to drop early output (never persisted).
	root.parent.Store(s)
	s.shells.Store(root.ID, root)
	s.shellHistory.Store(root.ID, root.Info())
	root.startReaders()
	// Watch the transport itself, not just its channels. A shell's exit watcher
	// only reports a lost connection while that shell is alive; once every shell
	// has ended (a user typing `exit`, a run-to-exit command finishing) nothing
	// else observes the connection, and a session whose SSH peer went away kept
	// reporting "running" forever -- listed as a live session, refusing to move to
	// the archive, while every operation on it failed with "new session: EOF".
	//
	// This is the only signal that survives having no shells, and it does not
	// duplicate the per-shell path: markDead is idempotent, so whichever watcher
	// notices first wins and the message is recorded once.
	s.watchTransport(es)
	s.DetectOS()

	slog.Debug("session started", "session_id", s.ID, "shell_id", root.ID, "command", cfg.Command, "ssh_endpoint", s.SSHEndpoint)

	return nil
}

// watchTransport marks the session DEAD when its SSH connection shuts down.
//
// It exists because connection loss is otherwise only noticed by a running
// shell's watcher. A shell ending — cleanly or not — never ends the container
// (the transport still carries forwards, SFTP and new channels), so the
// session legitimately has states with no live shell to watch anything; in
// those states an SSH peer that disappears used to go unnoticed and the session
// stayed "running" for the life of the process.
//
// WaitTransport blocks until the connection is down, so this goroutine costs
// nothing while the transport lives. finalize() closes the transport before
// waiting on watchWG, which is what releases it.
func (s *Session) watchTransport(es *sshclient.ExecSession) {
	if es == nil {
		return // restored placeholder with no live transport
	}
	s.watchWG.Add(1)
	go func() {
		defer s.watchWG.Done()

		waitDone := make(chan error, 1)
		go func() { waitDone <- es.WaitTransport() }()
		var err error
		select {
		case err = <-waitDone:
		case <-s.Context().Done():
			// This session owns its transport, so its resource scope cancel means
			// the connection is closing; do not wait for a `use` client's lease
			// to expire (short-circuit operations do not create Sessions).
			return
		}

		message := transportClosedMessage
		if err != nil {
			slog.Warn("session transport lost", "session_id", s.ID, "err", err)
			message = transportLostMessage + ": " + err.Error()
		} else {
			slog.Info("session transport closed", "session_id", s.ID)
		}
		s.markDeadWithMessage(message)
	}()
}

// dialTransport establishes the transport a session runs on and reports which
// kind it is ("internal" or "remote", the two values published to MCP and the
// JSON API - never a host or a credential).
//
// It is the branch that decides between the process's own loopback sshd and a
// real remote target, which are the two ways a session can exist; separating it
// keeps the session constructor about assembling a Session rather than about
// dialing. The internal branch revokes its one-time credential on every failure
// path: the credential is minted before the dial, and leaving it pending would
// grow the server's map by one dead entry per failed attempt for the life of the
// process.
func dialTransport(internal *sshserver.Server, cfg Config, usePty bool) (*sshclient.ExecSession, string, error) {
	client, closers, endpoint, err := DialClient(internal, cfg)
	if err != nil {
		return nil, "", err
	}
	if cfg.NoShell {
		// A shell-less container is the connection and nothing more: SFTP and
		// forwards need the client, and a channel would start a process on the
		// target that nothing drives and nothing watches — a container's liveness
		// is the connection's.
		return sshclient.BareClient(client, true, closers), endpoint, nil
	}
	es, err := sshclient.StartWithChain(cfg.Ctx, client, closers, cfg.Command, cfg.Args, usePty, cfg.Rows, cfg.Cols)
	if err != nil {
		return nil, "", err
	}
	return es, endpoint, nil
}

// DialClient acquires the SSH connection a session runs on and reports which
// kind it is ("internal" or "remote", the two values published to MCP and the
// JSON API - never a host or a credential). It opens no channel: what the
// connection then carries is dialTransport's business.
//
// It is the branch that decides between the process's own loopback sshd and a
// real remote target, which are the two ways a session can exist; separating it
// keeps the session constructor about assembling a Session rather than about
// dialing. The internal branch revokes its one-time credential on every failure
// path: the credential is minted before the dial, and leaving it pending would
// grow the server's map by one dead entry per failed attempt for the life of the
// process.
func DialClient(internal *sshserver.Server, cfg Config) (*ssh.Client, []io.Closer, string, error) {
	ctx := cfg.Ctx
	// The bridge is offered to the TARGET only, and only when it was asked for.
	// Its callback is `func(...)` with no ctx: the wait it does is bounded by the
	// bridge's own per-round timer and by the session closing, not by this ctx.
	var interactive sshclient.KeyboardInteractive
	if cfg.InteractiveAuth != nil {
		interactive = cfg.InteractiveAuth.Callback
	}
	if !isRemote(cfg) {
		if internal == nil {
			return nil, nil, "", errors.New("internal ssh server is not configured")
		}
		minted, err := internal.MintClientConfig()
		if err != nil {
			return nil, nil, "", err
		}
		conn, err := internal.Dial()
		if err != nil {
			// The credential was never used: drop it instead of leaving a dead
			// entry in the server's pending map for the process lifetime.
			internal.RevokeClientConfig(minted.User)
			return nil, nil, "", err
		}
		client, err := sshclient.Handshake(ctx, conn, "inmem", minted)
		if err != nil {
			// A failed handshake consumes nothing, so the one-time credential is
			// still pending; revoke it to keep the map bounded by live sessions.
			internal.RevokeClientConfig(minted.User)
			return nil, nil, "", err
		}
		return client, nil, "internal", nil
	}

	r := cfg.Remote
	port := r.Port
	if port == 0 {
		port = 22
	}
	if port < 1 || port > 65535 {
		return nil, nil, "", fmt.Errorf("ssh_port must be between 1 and 65535, got %d", port)
	}
	if r.Jump != nil {
		client, closers, err := buildChainClient(ctx, r, interactive)
		if err != nil {
			return nil, nil, "", err
		}
		return client, closers, "remote", nil
	}
	clientCfg, err := remoteClientConfig(r, interactive)
	if err != nil {
		return nil, nil, "", err
	}
	addr := remoteDialAddr(r)
	conn, err := sshclient.DialConn(ctx, addr, r.Proxy, clientCfg.Timeout)
	if err != nil {
		return nil, nil, "", fmt.Errorf("ssh dial: %w", err)
	}
	client, err := sshclient.Handshake(ctx, conn, addr, clientCfg)
	if err != nil {
		return nil, nil, "", fmt.Errorf("ssh handshake %s: %w (%s)", addr, err, authSummary(r, interactive != nil))
	}
	return client, nil, "remote", nil
}

// PrimaryShellID returns the first shell created with this session. It is empty
// for a shell-less container (Config.NoShell), which carries SFTP and forwards
// but no channel to drive; callers that address the primary shell must treat
// empty as "no terminal here".
func (s *Session) PrimaryShellID() string {
	return s.primaryShellID
}

// PrimaryShell returns the first shell if still registered.
func (s *Session) PrimaryShell() *ChildShell {
	return s.GetChildShell(s.primaryShellID)
}

// Restriction reports what the tool surface may do to this session. The zero
// value is unrestricted; a session created from an extension template carries
// the whitelist that template defined. Tool handlers consult it before acting.
func (s *Session) Restriction() Restriction {
	return s.restriction
}

// Terminate ends the remote process/transport and marks the session DEAD
// (exited) in place. The session object, its shells' metadata and retained
// buffers, and its byte log are all kept for read-only viewing; nothing
// is removed from the registry or purged. Only Manager.Delete/finalize release
// resources.
//
// IT IS BOUNDED, AND THAT IS THE WHOLE POINT (issue #218). Every step below used to
// be a synchronous call into x/crypto, and each one writes a packet: `Signal` writes a
// "signal" request, `CloseSessionOnly` writes a channel-close. When the far side stops
// reading its socket -- a target pinned in userspace with the kernel still answering
// handshakes, or a peer whose receive window never grows again -- that write never
// returns, and it holds the SSH channel's write mutex while it waits. Three
// consequences followed from one stuck write:
//
//   - Terminate never returned, so `close` never answered;
//   - the grace period never even started, because Signal ran BEFORE the timer;
//   - markDead never ran, so the session reported `status: running` forever;
//   - and sync.Once made it everyone's problem: a second caller BLOCKS inside Do
//     rather than skipping it, so every later close queued behind the first.
//
// So the graceful half runs in its own goroutine and the caller waits on a deadline.
// On expiry the only move that actually helps is closing the underlying connection:
// x/crypto's writes are blocked in the OS, and net.Conn.Close is what makes them
// return. The goroutine then unwinds on its own -- nothing is left parked.
func (s *Session) Terminate(force bool, gracePeriod time.Duration) {
	s.terminateOnce.Do(func() {
		s.beginClosing()
		// A PENDING SESSION'S DIAL IS PARKED ON A QUESTION NOBODY WILL ANSWER NOW.
		// Cancelling the bridge is what releases it — otherwise the goroutine and the
		// half-open socket would sit there until the round timed out. Harmless on a
		// session that already authenticated: the handshake is over and nobody waits.
		if b := s.authBridge; b != nil {
			b.Cancel(nil)
		}
		// DEFERRED, so the state transition happens on every path including the one
		// where the graceful close never comes back. A session that cannot be marked
		// dead is a session the caller keeps trying to close.
		defer s.markDead()

		es := s.execSession.Load()
		if es == nil {
			// Restored (restart) placeholder with no live transport.
			return
		}

		// Windows ConPTY does not support SIGTERM delivery to local child processes
		// (#239): waiting here would be a pure sleep, so close the internal pty
		// directly. Other transports still get the requested signal and grace period.
		skipGrace := runtime.GOOS == "windows" && s.SSHEndpoint == "internal" && s.primaryMode == api.ModePTY
		if skipGrace {
			gracePeriod = 0
		}

		// THE BUDGET. A graceful close gets the caller's grace period plus a little
		// room for the round trip; a forced one gets a short fixed window, because
		// there is nothing to wait for. Either way this call returns within it.
		timeout := gracePeriod + terminateSlack
		if force || gracePeriod <= 0 {
			timeout = terminateSlack
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		// THE GRACEFUL PATH, OFF THE CALLER'S STACK. Everything in here can block on a
		// write that will never complete; none of it may block the deadline below.
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			if !force && !skipGrace {
				_ = es.Signal(ssh.SIGTERM)
				select {
				case <-es.Done():
					return
				case <-time.After(gracePeriod):
				case <-ctx.Done():
					return
				}
			}
			// A session owns its connection (Create dials one per session), so
			// closing it here steals nothing from a sibling: it releases the TCP
			// connection and the remote sshd's slot for this session.
			_ = es.Close()
		}()

		select {
		case <-closed:
		case <-ctx.Done():
			// THE PEER IS NOT READING. Dropping the connection is the only thing that
			// unblocks a write already stuck in the kernel: it makes every parked
			// writePacket return an error, which is what lets the goroutine above
			// finish instead of leaking.
			if client := es.SSHClient(); client != nil {
				_ = client.Close()
			}
			_ = es.Close()
		}
	})
}

// terminateSlack is how much longer than the grace period a close may take before the
// connection is dropped instead of asked politely.
//
// A ROUND TRIP, NOT A SECOND GRACE PERIOD: the grace period is time for the remote
// process to exit after SIGTERM, and this is time for the messages that request and
// report that exit to cross the network. Two seconds is generous for a healthy link
// and irrelevant for a dead one, where the point is to stop waiting.
const terminateSlack = 2 * time.Second

// transportLostMessage is the system message recorded when a session's SSH
// connection dies under it (network loss, remote sshd gone). The per-shell
// watcher and the session-level transport watcher report the same event, so the
// text lives here rather than at either call site.
//
// It names no cause: "— network disconnected" used to be appended here and was a
// diagnosis this code is not in a position to make. The watcher that HAS the error
// appends it; the per-shell watcher, which does not, leaves it at this sentence.
const transportLostMessage = "❌ SSH connection lost"

// transportClosedMessage is the same event with NO error behind it: the transport
// ended cleanly, which is what a far side that shut down on purpose looks like. It is
// a separate sentence because the transcript is the only record the caller has, and
// "network disconnected" is a diagnosis this code is not in a position to make from a
// nil error.
const transportClosedMessage = "❌ the session's transport closed"

// exitReasonRequested is why a session the CALLER closed says it is gone. It is
// recorded rather than left empty because "no reason" and "nobody asked" are
// different states, and `get` prints whichever it was (issue #176).
const exitReasonRequested = "❌ closed on request"

// normalizeOnExit maps anything that is not the explicit "close" to the default
// behaviour. An unknown value must not silently end a user's connection: the
// safe reading of a typo is "keep it alive".
func normalizeOnExit(p OnExitPolicy) OnExitPolicy {
	if p == OnExitClose {
		return OnExitClose
	}
	return OnExitKeep
}

// closeIfLastShellEnded implements Config.OnExit for the one-shot case: when a
// shell ends by itself and it was the last live channel, a session configured
// with OnExitClose is terminated, moving it to the archive with its output still
// readable.
//
// It is called by the exit watcher, after the shell has left Running. "Last" is
// decided by the live map: a shell being opened concurrently either lands before
// the check (and the session stays) or finds closing set afterwards and is torn
// down by createChildShell's re-check.
func (s *Session) closeIfLastShellEnded() {
	// A DEFERRED CLOSE IS FULFILLED HERE (issue #255). `close <session> --later`
	// promised "this ends without me touching it again", and the last work item
	// ending is that promise coming due. It has to be checked BEFORE the OnExit
	// policy: a session whose OnExit is "keep" is exactly the one a caller defers,
	// because it would otherwise stay up forever.
	deferred := s.closeLater.Load()
	if s.onExit != OnExitClose && !deferred {
		return
	}
	live := false
	s.shells.Range(func(_, v any) bool {
		cs := v.(*ChildShell)
		if cs.statusValue() == api.SessionRunning {
			live = true
			return false
		}
		return true
	})
	// A live channel (or a session already going down via Terminate/finalize)
	// means this was not the end of the session's work.
	//
	// CRITICAL CONCURRENCY INVARIANT (AGENTS.md rule 1): `s.terminateOnce` in
	// Terminate bounds the entry, but two callers running Terminate concurrently
	// still race on es.Close() and channel state before the winner takes the lock.
	// `s.closing` set by beginClosing is the early-exit gate that prevents a second
	// caller from starting another teardown goroutine.
	if live || (!deferred && s.closing.Load()) {
		return
	}
	if deferred {
		// Only one deferred teardown fires: clear the bit atomically.
		if !s.closeLater.CompareAndSwap(true, false) {
			return
		}
		slog.Debug("deferred close: the last shell ended", "session_id", s.ID)
		s.Terminate(true, 0)
		return
	}
	slog.Debug("one-shot session closing after its last shell exited", "session_id", s.ID)
	s.Terminate(true, 0)
}

// markDead transitions a Running session to exited (DEAD) in place, retaining
// the object in the registry, its retained buffers, and its byte log.
// Idempotent (runs once). It never removes the registry entry, forgets logs,
// or closes retained buffers; only Manager.Delete → finalize do that.
func (s *Session) markDead() {
	s.markDeadWithMessage("")
}

func (s *Session) markDeadWithMessage(systemMessage string) {
	// NO LOCK. Run-once is deadOnce's job, and the two things the old lock serialised
	// here were both worse for it: the flush wait below is up to 500 ms,
	// and the onDead callback is other people's code — a session that held a lock
	// across either would park every channel open behind a dying session.
	//
	// A deliberate close may race with an exit watcher that already observed
	// the transport error. Do not turn that intentional close into a network-loss
	// notification.
	if systemMessage != "" && s.closing.Load() {
		return
	}
	// A session the CALLER closed has a reason too, and "no reason" is not it: whoever
	// asks `get` after a close wants to be told the close was theirs, not left to guess
	// between that and something breaking. beginClosing() sets s.closing before the
	// deliberate paths call here, which is exactly what distinguishes them.
	if systemMessage == "" && s.closing.Load() {
		systemMessage = exitReasonRequested
	}
	s.markDeadLocked(systemMessage)
}

// enterReaders takes the reader-gate token; leaveReaders gives it back. They are
// the two halves of ONE decision — "may a shell still register its readers?" — and
// they exist as a pair so no caller has to remember which direction the channel
// runs in.
//
// A NIL GATE IS A NO-OP, not a hang: a Session built by a struct literal (a test, a
// restored placeholder) has no live transport and therefore no readers to order
// against, so there is nothing to serialise. New() installs a real one before the
// session is visible to any other goroutine.
func (s *Session) enterReaders() {
	if s.readerGate == nil {
		return
	}
	s.readerGate <- struct{}{}
}

func (s *Session) leaveReaders() {
	if s.readerGate == nil {
		return
	}
	<-s.readerGate
}

// markDeadLocked is the once-only DEAD transition; deadOnce is what makes it once.
func (s *Session) markDeadLocked(systemMessage string) {
	// The token: storing closing under it is what makes every later registration
	// refuse, so no reader can be added once the release happens — which is what
	// makes the Wait below safe outside it.
	s.enterReaders()
	s.closing.Store(true)
	s.leaveReaders()
	s.deadOnce.Do(func() {
		// Flush output pipe goroutines so the last bytes are appended to the
		// byte log before DEAD becomes observable.
		flushDone := make(chan struct{})
		go func() { s.doneWG.Wait(); close(flushDone) }()
		select {
		case <-flushDone:
		case <-time.After(500 * time.Millisecond):
		}

		if systemMessage != "" {
			// Session lifecycle, not shell output: it has no bytes and therefore no
			// place in the byte log. Recorded in the log stream instead.
			slog.Debug("session exit", "session_id", s.ID, "message", systemMessage)
		}

		s.updateLive(func(st *liveMeta) {
			// Awaiting_auth ends here too: closing a session whose handshake never
			// finished is the cancel the caller asked for, and the half-open connection is
			// released by the same cleanup that cancels the bridge.
			if st.status == api.SessionRunning || st.status == api.SessionAwaitingAuth {
				st.status = api.SessionExited
				st.updatedAt = clock.Now()
			}
			// WHY, not just THAT. This is the only record of the reason that outlives the
			// process: the caller asks precisely when the session is no longer live, and by
			// then the transcript (which carries the same sentence) may be gone with the
			// directory (issue #176). A deliberate close passes "" and keeps the field empty
			// rather than claiming a cause.
			if systemMessage != "" && st.exitReason == "" {
				st.exitReason = systemMessage
			}
		})

		slog.Debug("session DEAD", "session_id", s.ID)
		if fn := s.onDead.Load(); fn != nil {
			(*fn)()
		}
	})
}

// finalize releases the session's resources: remaining shells, buffers, and
// transport. Its only caller is Manager.Delete. Runs once.
func (s *Session) finalize() {
	s.exitOnce.Do(func() {
		s.beginClosing()
		s.terminateChildren()
		if s.buf != nil {
			s.buf.Close()
		}
		if es := s.execSession.Load(); es != nil {
			_ = es.Close()
		}
		// Release the scope FIRST: it cancels the session context, which is what
		// tells transport watchers to stop waiting on a connection that may now be
		// shared with somebody else (#237). Waiting for them before this cancel was
		// the deadlock: a `use` client outlives its session, so WaitTransport
		// never returned and finalize blocked on watchWG forever.
		if s.scope != nil {
			s.scope.Release()
		}
		// Wait for exit watchers to finish their post-transport writes (final
		// system message + persist) before releasing the session, so a caller
		// that purges the data directory afterwards cannot race a writer.
		s.watchWG.Wait()
	})
}

// Context returns the session's lifecycle context. It is canceled when the
// session is finalized (deleted/purged), so long-lived loops or network dialers
// bound to this session exit automatically without a coordinator polling them.
func (s *Session) Context() context.Context {
	if s.scope == nil {
		return context.Background()
	}
	return s.scope.Context()
}

// AttachCleanup binds an arbitrary teardown function to the session's
// ResourceScope. When the session is finalized (deleted), fn is invoked in
// LIFO order alongside other attached resources. If the session has already
// finalized, fn runs immediately.
func (s *Session) AttachCleanup(fn func()) {
	if s.scope == nil {
		if fn != nil {
			fn()
		}
		return
	}
	s.scope.Add(fn)
}

// AttachCloser registers an io.Closer to be closed when the session is finalized.
func (s *Session) AttachCloser(c io.Closer) {
	if s.scope == nil {
		if c != nil {
			_ = c.Close()
		}
		return
	}
	s.scope.AddCloser(c)
}

// TerminateShellOnly closes the primary shell channel by shell id. For internal sessions this is a
// no-op — the process outlives the tab (like detaching from screen/tmux). For remote sessions only
// that SSH session channel is closed; other shells on the same TCP connection are unaffected.
func (s *Session) TerminateShellOnly() {
	if s.SSHEndpoint == "internal" {
		return // tab close doesn't kill the process
	}
	if cs := s.PrimaryShell(); cs != nil {
		cs.TerminateShell()
	}
}

// Disconnect closes the session transport and marks the session DEAD in place,
// preserving the object, buffers, and history for read-only viewing.
func (s *Session) Disconnect() {
	s.beginClosing()
	if es := s.execSession.Load(); es != nil {
		es.Close()
	}
	s.markDead()
}

func (s *Session) beginClosing() {
	s.enterReaders()
	s.beginClosingWithReaderToken()
}

// beginClosingWithReaderToken consumes the caller's token. CloseLater already
// holds it across the workload decision, so entering it again would deadlock.
func (s *Session) beginClosingWithReaderToken() {
	first := s.closing.CompareAndSwap(false, true)
	s.leaveReaders()
	if !first {
		return
	}
	s.shells.Range(func(_, v any) bool {
		v.(*ChildShell).deliberateClose.Store(true)
		return true
	})

	// A closing session can no longer execute anything, so its pending requests
	// must not stay decidable. Without this, Terminate (which does not run the
	// scope cascade) left them pending: a later approve succeeded and recorded a
	// grant, while the bytes were refused because the process was already gone.
	// The decision then read as effective in the audit trail when nothing ran.
	//
	// Called outside any lock: DisableApproval takes s.mu, and a session transitioning
	// to DEAD must not hold anything a channel open would wait on.
	s.DisableApproval()
}

// terminateChildren closes all child shells. Called during parent session termination.
//
// The sweep needs no lock: a sync.Map Range plus Delete is safe, a create that lands
// afterwards is refused (the session is closing by this point) and tears itself down,
// and a shell deleted here cannot be resurrected by CloseChildShell's purge.
func (s *Session) terminateChildren() {
	var children []*ChildShell
	s.shells.Range(func(k, v any) bool {
		s.shells.Delete(k)
		children = append(children, v.(*ChildShell))
		return true
	})
	for _, cs := range children {
		cs.TerminateShell()
	}
}

// Info returns a deep copy of the session metadata.
func (s *Session) Info() api.Session {
	live := s.loadLive()
	approvalState := s.approval.Load()
	cp := s.Session
	cp.Name = live.name
	cp.SSHConfig = live.sshConfig
	cp.Status = live.status
	cp.UpdatedAt = live.updatedAt
	cp.ExitReason = live.exitReason
	cp.OS = live.os
	cp.OSSource = live.osSource

	// Approval fields are derived from live state rather than stored on the
	// embedded api.Session, so a manifest written before approval mode existed
	// cannot claim the session is gated (or ungated).
	if approvalState != nil {
		cp.ApprovalMode = true
		cp.ApprovalNeed = approvalState.queue.Need()
		// Empty for "every kind": the JSON key is omitted then, so an older
		// reader sees exactly the manifest it always did.
		for _, k := range approvalState.scopeList() {
			cp.ApprovalScopes = append(cp.ApprovalScopes, string(k))
		}
	} else {
		cp.ApprovalMode = false
		cp.ApprovalNeed = 0
		cp.ApprovalScopes = nil
	}
	return cp
}

// HasMoreOutput returns whether the given reader has unread data.
// SSHClient returns the underlying SSH client. All sessions (including internal/loopback)
// use SSH transport, so this never returns nil for a running session.
func (s *Session) SSHClient() *ssh.Client {
	if es := s.execSession.Load(); es != nil {
		return es.SSHClient()
	}
	return nil
}
