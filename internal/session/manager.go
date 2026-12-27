package session

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-mcp-ai/termcp/internal/approval"
	"github.com/open-mcp-ai/termcp/internal/clock"
	"github.com/open-mcp-ai/termcp/internal/message"
	"github.com/open-mcp-ai/termcp/internal/sshclient"
	"github.com/open-mcp-ai/termcp/internal/sshserver"
	"github.com/open-mcp-ai/termcp/internal/storage"
	"github.com/open-mcp-ai/termcp/pkg/api"
	"golang.org/x/crypto/ssh"
)

// Manager is a thread-safe registry of sessions with persistence.
type Manager struct {
	// approvalListeners fan approval transitions out to every interested
	// subsystem (the web UI hub, the notify wake-up).
	//
	// A LIST RATHER THAN A SLOT, because the subscribers are independent: main
	// installs the agent wake-up and the web UI installs its push, and neither
	// replaces the other. A single slot silently dropped one of them.
	//
	// THE LIST IS IMMUTABLE ONCE PUBLISHED. Add copies it and swaps the pointer;
	// notify reads it once. An append-only subscriber list published as an atomic
	// pointer is the copy-on-write shape: adding is rare and never rewrites what a
	// broadcast is iterating, so no lock has to be held while callbacks run.
	approvalListeners atomic.Pointer[[]func(sessionID string, req approval.Request)]

	// activityListeners report that a shell received input and from where. A
	// browser keystroke is known to the tab that sent it, but input an agent sends
	// over MCP happens entirely server-side, so without this signal a channel
	// driven by MCP would never show it.
	//
	// Same shape and same reason as approvalListeners above.
	activityListeners atomic.Pointer[[]func(shellID string, src InputSource, submit bool)]

	// persistTokens gives each session a ONE-SLOT CHANNEL TOKEN to serialize its
	// own persistOne (see AGENTS.md rule 4: "可取消的串行化用一槽 channel 令牌").
	//
	// PER SESSION, NOT A MANAGER MUTEX. An fsync takes ~7ms, and on a slow disk a
	// rename takes tens of milliseconds; a single manager-wide mutex made session A's
	// write block every unrelated session B from persisting or renaming.
	//
	// The channel token is self-contained: the token is in the channel when free,
	// acquired with <-tok, returned with tok <- struct{}{}. No mutex is held across
	// disk I/O, and independent sessions write concurrently without queuing behind
	// each other.
	persistTokens sync.Map // sessionID string -> chan struct{}

	// useHostFlights is SINGLE-FLIGHT PER HOST, and it closes a check-then-create
	// race in FindUseHost.
	//
	// THE BUG IT FIXES WAS A DUPLICATE CONTAINER. `run use:<host> $1` and the
	// `{"run": …, "session": "use:<host>"}` shortcut are two entry points to one
	// intent; fired together against a host with no container yet, both called
	// LiveUseHost, both got nil, and both created one — so `ls` showed two
	// `use:internal` records and the "one session per host" the front page promises
	// was false. Measured: two concurrent calls, two containers, every time.
	//
	// A BROADCAST, NOT A MUTEX OR A TOKEN (AGENTS.md rule 5). The critical section
	// contains a DIAL — the wait that must never be held under a lock — so the first
	// caller dials and everyone else waits on `done` with their own context: they
	// exit when the dial finishes or when their own window closes, whichever is
	// first, and none of them queues behind an unrelated host.
	useHostFlights sync.Map // host string -> *useHostFlight

	// persistHook, when set, runs inside persistOne between taking the snapshot and
	// writing it — the window the lock above closes. Nil in production; a test uses it to
	// hold that window open and prove a second persist cannot enter it, which a
	// probabilistic race test cannot do (measured: forty forced iterations of the real
	// interleaving still passed with the lock removed).
	//
	// An atomic pointer because persistOne reads it from whatever goroutine the session's
	// exit watcher happens to be on, while the test that installed it is writing it. A
	// plain field is a data race, and the race detector said so on the first CI run.
	persistHook atomic.Pointer[func()]

	sessions    sync.Map // string → *Session
	internalSSH *sshserver.Server
	msgMgr      *message.Manager
	store       *storage.Store
	// transports is where a short-lived operation uses a connection instead of
	// asking for a whole session (#237). A session is a USER-FACING record: it
	// shows up in the list and it archives when it ends, so a one-off `read prod
	// file /x` that created one would leave a dead tile behind for every call. The
	// pool holds the connection itself, ref-counted, and hands it out for the
	// duration of one operation.
	transports *sshclient.TransportPool

	// THE HOOKS ARE ATOMIC POINTERS, NOT A LOCKED GROUP. Each notifier reads exactly
	// one of them; the dead hooks are an additive list, so they use the same
	// copy-on-write append as the activity listeners. Nothing here is a transaction.
	onListChange atomic.Pointer[func()]
	onOutputHook atomic.Pointer[func(shellID string)]
	onExitHook   atomic.Pointer[func(shellID string, exitCode *int)]
	onCloseHook  atomic.Pointer[func(shellID string)]
	onDeadHooks  atomic.Pointer[[]func(sessionID string)]
}

// NewManager creates a Manager. internalSSH must be the built-in sshserver.Server (after Start) when using internal profiles; may be nil if only remote sessions are used in tests.
func NewManager(msgMgr *message.Manager, store *storage.Store, internalSSH *sshserver.Server) *Manager {
	return &Manager{
		internalSSH: internalSSH,
		msgMgr:      msgMgr,
		store:       store,
		transports:  sshclient.NewTransportPool(0),
	}
}

// Create starts a new session and registers it. A session stays in the registry
// until explicitly deleted; disconnect/terminate/abort only turn it DEAD.
//
// EVERY SESSION DIALS ITS OWN CONNECTION. The transport pool is for one-shot
// `use` operations only: a session that rode a pooled client would die with
// whichever other session held that client, and closing one session's transport
// would take its sibling's channels with it. So re-opening a host from the UI
// must never land on a client another session already holds — the dial below is
// what guarantees that.
func (m *Manager) Create(cfg Config) (*Session, error) {
	// A PROFILE THAT DECLARES keyboard_interactive IS ASKED FOR BY THE PROFILE, and that
	// is the only place the request can live: the question arrives while nobody is
	// looking, so "ask me" has to be a property of the host, not of the call that
	// happened to dial it. Without this a KI-only host fails its handshake for every
	// caller and the checkbox on the profile would be decoration.
	//
	// A caller may still supply its own bridge (the Web UI create route does), and then
	// that one is used: the caller is not asking any less than the profile.
	if cfg.InteractiveAuth == nil && cfg.Remote.KeyboardInteractiveWanted() {
		cfg.InteractiveAuth = NewAuthBridge(0)
	}
	// AN INTERACTIVE AUTH IS THE ONE THING THAT MAKES A SESSION PENDING. Every other
	// connect dials on this stack: it answers with a running session or with an error,
	// and never with a third state.
	if cfg.InteractiveAuth != nil {
		return m.CreatePending(cfg)
	}
	s, err := New(m.internalSSH, cfg, m.msgMgr)
	if err != nil {
		m.logCreateFailure(cfg, err)
		return nil, err
	}
	m.register(s, cfg)
	return s, nil
}

// CreatePending registers a session and dials it in the background, so a host
// that asks a keyboard-interactive question during the handshake can be answered
// by somebody who is not the goroutine that called Create.
//
// The record is complete the moment this returns — id, name, endpoint, status
// `awaiting_auth` — and the SAME id becomes `running` when the answer lands. It
// is not destroyed and replaced, so a caller that stored the id never has to
// look it up again.
func (m *Manager) CreatePending(cfg Config) (*Session, error) {
	// The dial is bound to a context the SESSION owns, not to the caller's
	// request: the request ends as soon as the question is reported, and a
	// half-open connection must not be cancelled by that. Closing the session
	// cancels this, which is what releases the socket the handshake is parked on.
	ctx, cancel := context.WithCancel(context.Background())
	cfg.Ctx = ctx

	s := NewPending(cfg, m.msgMgr)
	m.register(s, cfg)
	s.AttachCleanup(func() {
		if b := s.AuthBridge(); b != nil {
			b.Cancel(nil)
		}
		cancel()
	})

	s.StartDial(m.internalSSH, cfg)
	go func() {
		// The outcome is persisted and announced when it lands, not when it is
		// asked for: an agent that never polls still leaves a correct manifest and a
		// correct tile behind.
		if err := s.AwaitDial(context.Background()); err != nil {
			m.logCreateFailure(cfg, err)
		}
		m.persistOne(s.ID)
		m.notifyListChange()
	}()
	return s, nil
}

// register installs the per-session hooks and publishes the new session. It is
// shared by both create paths so a pending session is not a second-class record:
// approval, persistence and the list notification all behave the same.
func (m *Manager) register(s *Session, cfg Config) {
	m.sessions.Store(s.ID, s)

	// A profile can make review the default for the host. This runs after the
	// session is registered and has its change sink installed (below), so the
	// gate is on before the caller can send anything and the UI is told about it
	// through the same path a manual switch uses.
	//
	// One reviewer, no timeout: a profile says whether to review, not how many
	// people must. A queued request must not expire on its own either — a session
	// whose review mode silently lapsed while a command waited would be worse
	// than one that never gated it.
	if cfg.Approval {
		if err := s.EnableApproval(1, 0); err != nil {
			slog.Error("session approval default failed", "session_id", s.ID, "err", err)
		}
	}

	sid := s.ID
	// Exit watchers started by New() may already be reading these callbacks;
	// atomic stores make the assignment race-free (a watcher firing in the
	// assignment window sees nil, same observable behavior as before).
	onDead := func() {
		// DEAD keeps the object in the registry. Nothing is removed, forgotten,
		// or purged here — only the new state is persisted and the UI notified.
		// Transport-bound resources (forwards) are released through the dead hook.
		slog.Debug("session marked DEAD", "session_id", sid)
		m.persistOne(sid)
		m.notifyListChange()
		m.notifyDead(sid)
	}
	s.onDead.Store(&onDead)
	onChildChange := m.notifyListChange
	s.onChildChange.Store(&onChildChange)

	onOutput := m.notifyOutput
	s.onOutput.Store(&onOutput)
	onInput := m.notifyActivity
	s.onInput.Store(&onInput)
	onShellExit := m.notifyExit
	s.onShellExit.Store(&onShellExit)
	onShellClose := m.notifyClose
	s.onShellClose.Store(&onShellClose)

	// Approval is a session-scoped resource: when the session goes away, every
	// pending request is cancelled rather than left waiting for a decision that
	// can no longer be executed. Attached here so a session created before
	// approval mode is enabled is still covered.
	s.AttachCleanup(func() { s.DisableApproval() })
	// The change sink is installed per session at creation; approval mode may be
	// switched on much later, so the sink must be in place beforehand.
	s.SetApprovalChangeHandler(m.notifyApproval)

	m.persistOne(s.ID)
	m.notifyListChange()
}

// SessionsNamed returns every session whose display name is name (issue #247).
//
// IT RETURNS A SLICE, NOT "THE" SESSION, because a name is not unique and cannot be
// made unique without breaking the case it exists for: Name defaults to the profile
// name, so every session started from `internal` without an explicit --name is called
// "internal". A lookup that quietly picked one of them would let `close internal` kill
// a session the caller was not looking at — the worst kind of wrong answer, because it
// succeeds. The caller decides what an ambiguous name means; this only reports.
func (m *Manager) SessionsNamed(name string) []*Session {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	var out []*Session
	m.sessions.Range(func(_, v any) bool {
		sess := v.(*Session)
		if sess.Info().Name == name {
			out = append(out, sess)
		}
		return true
	})
	return out
}

// Get returns a session by ID.
func (m *Manager) Get(id string) *Session {
	v, ok := m.sessions.Load(id)
	if !ok {
		return nil
	}
	return v.(*Session)
}

// ListAll returns metadata for all sessions (running and DEAD).
func (m *Manager) ListAll() []api.Session {
	var result []api.Session
	m.sessions.Range(func(_, v any) bool {
		result = append(result, v.(*Session).Info())
		return true
	})
	return result
}

// logCreateFailure records why a session could not be started. Failure is
// invisible downstream (MCP tool error results are debug-levelled; the web UI
// handler only replies over HTTP), so it is logged for the terminal. Never logs
// credentials or command text; the error already carries the failing host:port.
func (m *Manager) logCreateFailure(cfg Config, err error) {
	attrs := []any{"err", err}
	if cfg.Mode != "" {
		attrs = append(attrs, "mode", cfg.Mode) // mode of the first shell
	}
	if cfg.Name != "" {
		attrs = append(attrs, "name", cfg.Name)
	}
	if isRemote(cfg) {
		attrs = append(attrs, "remote_addr", remoteDialAddr(cfg.Remote), "dial_timeout_s", cfg.Remote.DialTimeoutSeconds)
	} else {
		attrs = append(attrs, "endpoint", "internal")
	}
	// A cancel is the caller withdrawing its request, not a fault of the target.
	// Logging it at error level would report every closed pending window as a
	// failed connection attempt to a host that was never given a chance.
	if errors.Is(err, context.Canceled) {
		slog.Debug("session create canceled", attrs...)
		return
	}
	slog.Error("session create failed", attrs...)
}

// TransportLease holds one reference to a shared SSH transport. Release must be
// called once when the short operation completes; sessions release their own
// lease when they transition to DEAD or are purged.
type TransportLease struct {
	Client  *ssh.Client
	Release func()
}

// AcquireTransport uses the same host-scoped transport used by ordinary
// sessions. The effective remote config is hashed for the pool key; credentials
// never appear in that key or in logs.
func (m *Manager) AcquireTransport(ctx context.Context, cfg Config) (*TransportLease, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	key := "internal"
	if cfg.Remote != nil {
		data, err := json.Marshal(cfg.Remote)
		if err != nil {
			return nil, fmt.Errorf("encode SSH transport identity: %w", err)
		}
		key = fmt.Sprintf("remote:%x", sha256.Sum256(data))
	}
	cfg.Ctx = ctx
	client, release, err := m.transports.Acquire(ctx, key, func(dialCtx context.Context) (*ssh.Client, []io.Closer, error) {
		cfg.Ctx = dialCtx
		client, closers, _, err := DialClient(m.internalSSH, cfg)
		return client, closers, err
	})
	if err != nil {
		return nil, err
	}
	return &TransportLease{Client: client, Release: release}, nil
}

// Terminate closes a session's process/transport and turns it DEAD in place:
// the entry stays in the registry (and in the UI as a read-only tile) with its
// buffers and byte log retained, so shell_output/session_info keep working and
// a restart restores it as a DEAD tile. Use Delete to release resources for good.
func (m *Manager) Terminate(id string, force bool, gracePeriod time.Duration) {
	if s := m.Get(id); s != nil {
		s.Terminate(force, gracePeriod)
	}
}

// Shutdown delegates to Terminate during server shutdown; it still only DEADs
// the session (disconnect ≠ delete).
func (m *Manager) Shutdown(id string, force bool) {
	m.Terminate(id, force, 0)
}

// Delete permanently removes a session: it finalizes a running/DEAD session
// (stops remaining shells, closes buffers/transport, releases the session's
// ResourceScope), drops it from the registry, and removes its on-disk directory
// (manifests + log.bin + log.jsonl). Irreversible — use Terminate to merely close
// a session and keep it readable as a DEAD entry.
func (m *Manager) Delete(id string) error {
	if v, ok := m.sessions.Load(id); ok {
		s := v.(*Session)
		s.finalize()
		m.sessions.Delete(id)
		// No persist needed: the session is gone from the registry and its
		// directory is removed below, so there is nothing left to describe. The
		// previous persist() rewrote every *other* session's manifest, which is a
		// pure cost - deleting one session changes no other session's state.
		m.notifyListChange()
	}
	if m.store != nil {
		// Closing a session is a delete, not an archive: remove the session
		// directory so nothing is left behind.
		//
		// UNDER THE SESSION'S PERSIST TOKEN, because a persistOne that entered
		// before the registry dropped the session is still writing its manifests
		// — and SaveSession/SaveShell call MkdirAll, so the write that lost the
		// race recreated the directory this is removing. macOS CI reported it as
		// `TempDir RemoveAll cleanup: directory not empty` after
		// `shell manifest write failed … chmod …/.tmp-…: no such file or
		// directory`: the write landed on the far side of the removal. Waiting
		// for the token makes the removal the last thing to happen, which is what
		// "delete" means. A persist that arrives after the registry dropped the
		// session finds nothing to write (persistOne's m.Get returns nil), so it
		// cannot recreate what this removes.
		tok := m.persistToken(id)
		<-tok
		err := m.store.DeleteSession(id)
		tok <- struct{}{}
		if err != nil {
			return err
		}
	}
	return nil
}

// Rename updates the display name of a live session.
func (m *Manager) Rename(id, name string) error {
	s := m.Get(id)
	if s == nil {
		return fmt.Errorf("session %q not found", id)
	}
	s.updateLive(func(st *liveMeta) {
		st.name = name
		st.updatedAt = clock.Now()
	})
	m.persistOne(id)
	m.notifyListChange()
	return nil
}

// RenameSSHConfig rewrites the stored profile name on every session created
// from fromName. It is called when an ssh config is renamed, so a session's host
// attribution follows its profile instead of freezing on the old label.
// SSHConfig is only a profile name, never a secret; a missing value (a session
// created before profile attribution existed) is left alone.
func (m *Manager) RenameSSHConfig(fromName, toName string) {
	if fromName == "" || fromName == toName {
		return
	}
	m.sessions.Range(func(_, v any) bool {
		s := v.(*Session)
		// Rewrite, then persist: persistOne reads the session back through Info(),
		// so the record must be complete before it runs.
		s.updateLive(func(st *liveMeta) {
			if st.sshConfig != fromName {
				return
			}
			st.sshConfig = toName
			st.updatedAt = clock.Now()
		})
		m.persistOne(s.ID)
		return true
	})
	m.notifyListChange()
}

// EnableApproval turns on approval mode for one session and tells the UI about it.
//
// The broadcast is why this lives on the Manager rather than the Session: a
// session cannot notify the browser list on its own, and without the frame the
// open cards keep rendering the old state until something else happens to
// refresh them (the lock would appear not to have worked).
func (m *Manager) EnableApproval(id string, need int, timeout time.Duration) error {
	return m.EnableApprovalScoped(id, need, timeout, nil)
}

// EnableApprovalScoped is EnableApproval with an explicit set of gated kinds
// (see Session.EnableApprovalScoped). Nil scopes gate everything.
func (m *Manager) EnableApprovalScoped(id string, need int, timeout time.Duration, scopes []approval.Kind) error {
	s := m.Get(id)
	if s == nil {
		return fmt.Errorf("session %q not found", id)
	}
	if err := s.EnableApprovalScoped(need, timeout, scopes); err != nil {
		return err
	}
	s.touch()
	m.persistOne(id)
	m.notifyListChange()
	return nil
}

// DisableApproval turns approval mode off for one session and broadcasts the
// change. Anything still pending is cancelled by the session itself.
func (m *Manager) DisableApproval(id string) error {
	s := m.Get(id)
	if s == nil {
		return fmt.Errorf("session %q not found", id)
	}
	s.DisableApproval()
	s.touch()
	m.persistOne(id)
	m.notifyListChange()
	return nil
}

// FindActiveBySSHConfig returns the first running session that matches the
// profile name, endpoint, or legacy display name.
func (m *Manager) FindActiveBySSHConfig(sshConfig string) *Session {
	var found *Session
	m.sessions.Range(func(_, v any) bool {
		s := v.(*Session)
		info := s.Info()
		if info.Status != api.SessionRunning || info.UseHost {
			return true
		}
		if info.SSHConfig == sshConfig || info.SSHEndpoint == sshConfig || info.Name == sshConfig {
			found = s
			return false
		}
		return true
	})
	return found
}

// useHostFlight is one in-progress creation of a `use:<host>` container: the first
// caller owns it, everyone else waits on done and reads the result from it.
type useHostFlight struct {
	done chan struct{}
	sess *Session
	err  error
}

// FindUseHost returns the live `use:<host>` container for a host, creating it when
// there is none (issue #255).
//
// THE KEY IS THE HOST, not the session name: a use container is a per-host
// singleton, so ten callers asking for the same host share one visible record instead
// of producing ten windows and ten archive rows. A rename by a person would break a
// name-keyed lookup; the host is the fact the caller actually says.
//
// THE CALLER MUST ALREADY HAVE DECIDED that visible is wanted. Creating a container
// starts a real connection (no primary shell, so nothing runs on the target), which is
// more than the old short-circuit did - so the MCP layer only calls this after it has
// taken every refusal path it can.
//
// ONE CONTAINER PER HOST EVEN WHEN THE CALLS ARRIVE TOGETHER. The lookup and the
// create used to be two steps with nothing between them, so two callers that asked at
// the same instant both saw "none" and both dialed: the front page says "the pool
// keeps ONE session per host" and `ls` showed two. The flight below is what makes
// that sentence true — the winner dials, the others wait for the SAME session.
//
// THE WAIT IS THE CALLER'S OWN, and that is why this is a broadcast rather than a
// lock: `run use:prod` taking fifteen seconds must not make an unrelated `run
// use:staging` queue behind it, and a waiter whose window closes leaves instead of
// waiting for a container it can no longer use.
func (m *Manager) FindUseHost(ctx context.Context, host string, cfg Config) (*Session, error) {
	if found := m.LiveUseHost(host); found != nil {
		return found, nil
	}
	me := &useHostFlight{done: make(chan struct{})}
	// LoadOrStore's second result is "someone was already there", so the WAITER is
	// the `loaded` case and the LEADER is the other one. Naming it `leader` inverts
	// the branch: the leader waits on its own done channel forever, and every
	// waiter goes on to dial its own container.
	if actual, loaded := m.useHostFlights.LoadOrStore(host, me); loaded {
		theirs := actual.(*useHostFlight)
		select {
		case <-theirs.done:
			if theirs.err != nil {
				return nil, theirs.err
			}
			return theirs.sess, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	// THE LEADER RE-CHECKS, because the map is not the only way a container appears: an
	// earlier flight may have finished and been deleted between this caller's first
	// LiveUseHost and its LoadOrStore, and the container that flight created is the answer.
	// Creating a second one here would reintroduce exactly the duplicate this prevents.
	defer func() {
		m.useHostFlights.Delete(host)
		close(me.done)
	}()
	if found := m.LiveUseHost(host); found != nil {
		me.sess = found
		return found, nil
	}
	cfg.Name = UseHostSessionName(host)
	cfg.SSHConfig = host
	cfg.NoShell = true
	cfg.UseHost = true
	cfg.Mode = api.ModePipe
	// THE LEADER'S OWN WINDOW BOUNDS THE DIAL, the same way AcquireTransport's does: the
	// caller that owns the flight is the one that can cancel it, and a container nobody is
	// waiting for any more must not keep dialling on their behalf.
	cfg.Ctx = ctx
	me.sess, me.err = m.Create(cfg)
	return me.sess, me.err
}

// LiveUseHost returns the live `use:<host>` container without creating one, or nil.
//
// IT EXISTS SO A RECORD CAN BE WRITTEN WITHOUT DIALING. Recording a finished command
// must never be the reason a connection is opened - the command already ran on the
// pooled transport, and a container started just to hold a row would be a connection
// nobody asked for. The first run on a host creates the container; later runs find it.
func (m *Manager) LiveUseHost(host string) *Session {
	var found *Session
	m.sessions.Range(func(_, v any) bool {
		s := v.(*Session)
		info := s.Info()
		if info.Status != api.SessionRunning || !info.UseHost {
			return true
		}
		if info.SSHConfig == host {
			found = s
			return false
		}
		return true
	})
	return found
}

// UseHostSessionName is the display name every use container for a host carries.
//
// It is a name and not an id: the container is a record a person reads, and
// "use:prod" says what it is (a connection #237 `use`) and where (prod) in one
// token. The `UseHost` field is what anything programmatic keys on.
func UseHostSessionName(host string) string { return "use:" + host }

// MarkAllDead transitions every running session to DEAD (exited) at server
// shutdown, then persists and notifies. It never finalizes (does not kill
// remaining shells or purge history). Disconnect ≠ delete.
func (m *Manager) MarkAllDead() {
	var live []*Session
	m.sessions.Range(func(_, v any) bool {
		if v.(*Session).Info().Status == api.SessionRunning {
			live = append(live, v.(*Session))
		}
		return true
	})
	for _, s := range live {
		s.Terminate(true, 0)
	}
	m.persist(m.ListAll())
	m.notifyListChange()
}

// persistOne writes one session's manifest and its shells' manifests.
//
// This is the unit every per-session change needs, and it is per-session because
// the cost is dominated by the fsync each manifest does: measured 6.8ms of 7.0ms
// per manifest, so rewriting ten unchanged sessions to record one rename cost ten
// fsyncs and ~65ms. The previous code did exactly that at nine call sites, all but
// one of which change a single session.
func (m *Manager) persistToken(id string) chan struct{} {
	if v, ok := m.persistTokens.Load(id); ok {
		return v.(chan struct{})
	}
	ch := make(chan struct{}, 1)
	ch <- struct{}{}
	actual, _ := m.persistTokens.LoadOrStore(id, ch)
	return actual.(chan struct{})
}

func (m *Manager) persistOne(id string) {
	if m.store == nil || id == "" {
		return
	}
	tok := m.persistToken(id)
	<-tok
	defer func() { tok <- struct{}{} }()

	s := m.Get(id)
	if s == nil {
		return
	}
	// THE DIRECTORY LISTING IS TAKEN BEFORE THE SNAPSHOT, and the order is the whole
	// of what keeps this reconciliation from eating a live shell's transcript.
	//
	// A shell the session no longer knows about is a leftover to delete below, and
	// "no longer knows" is read off the snapshot. So a shell that APPEARS between the
	// two reads looks exactly like a leftover — and its directory is created by its own
	// first append, so the deletion that follows removes a live channel's log.bin. On
	// Windows the append that arrives after that gets ENOENT from initLogDir/OpenFile,
	// pipeToBuffer stops the transcript, and the channel answers `204` with
	// `bytes */0` while its process exited 0: that is windows-latest `run use internal
	// "echo beta"` failing on TestUseHostContainerIsPerHostSingleton, triggered by the
	// persistOne the PREVIOUS shell's exit had just started.
	//
	// Listing first closes it: a directory present in the listing belongs to a shell
	// that was already in shellHistory (the store is written before the first append,
	// which is what creates the directory), so the snapshot taken afterwards contains
	// it and it is kept; a shell created after the listing has no directory in that
	// listing at all, so it is never a candidate.
	onDisk, diskErr := m.store.ShellIDs(id)
	sess := s.Info()
	shells := s.SnapshotShells()

	if hook := m.persistHook.Load(); hook != nil {
		(*hook)()
	}

	live := make(map[string]bool, len(shells))
	for _, sh := range shells {
		live[sh.ID] = true
		if err := m.store.SaveShell(id, sh); err != nil {
			slog.Error("shell manifest write failed", "session_id", id, "shell_id", sh.ID, "status", sh.Status, "err", err)
		}
	}
	if s.incompleteShells {
		slog.Warn("skipping shell deletion after incomplete restore", "session_id", id)
	} else if diskErr == nil {
		for _, shellID := range onDisk {
			if live[shellID] {
				continue
			}
			if err := m.store.DeleteShell(id, shellID); err != nil {
				slog.Error("shell manifest delete failed", "session_id", id, "shell_id", shellID, "err", err)
			}
		}
	}
	sess.Shells = nil
	if err := m.store.SaveSession(sess); err != nil {
		slog.Error("session manifest write failed", "session_id", id, "err", err)
	}
}
func (m *Manager) persist(sessions ...[]api.Session) {
	if m.store == nil {
		return
	}
	var list []api.Session
	if len(sessions) > 0 && sessions[0] != nil {
		list = sessions[0]
	} else {
		list = m.ListAll()
	}
	// One manifest per session, and one per shell beneath it. There is no list
	// file: the session list is the directory tree, so it cannot disagree with
	// the data it describes.
	for i := range list {
		m.persistOne(list[i].ID)
	}
}

// PersistedSession returns the manifest on disk for a session id, or nil when there is
// none.
//
// It is the answer to a question the registry cannot answer about itself: a caller that
// failed to find a session wants to know whether this process never had it or whether the
// record is sitting on disk unloaded (issue #176). Two roads lead to the second: the id
// was `rm`'d after this process started, or the caller is talking to a different
// `--data-dir` / a different instance than the one that created the session.
func (m *Manager) PersistedSession(sessionID string) *api.Session {
	if m.store == nil || sessionID == "" {
		return nil
	}
	sess, err := m.store.ReadSession(sessionID)
	if err != nil || sess == nil {
		return nil
	}
	return sess
}

// RestoreDead loads persisted sessions into the registry as read-only DEAD
// sessions (no SSH connection), so previously disconnected sessions reappear as
// tiles after a restart and their history is viewable. Call once at boot.
func (m *Manager) RestoreDead() error {
	_, err := m.RestoreDeadIDs()
	return err
}

// RestoreDeadIDs reports only records inserted by this restore. Live sessions
// may already have written their manifests while startup was in progress.
func (m *Manager) RestoreDeadIDs() (map[string]bool, error) {
	if m.store == nil {
		return nil, nil
	}
	list, incomplete, err := m.store.LoadSessionsForRestore()
	if err != nil {
		return nil, err
	}
	restored := make(map[string]bool, len(list))
	/* Only the records this restore actually corrected are written back. The loop
	   below turns a "running" record into EXITED — the process that claimed to hold
	   an SSH connection is gone, so nothing else can be true — and that correction is
	   the only thing restore has to say to disk. Persisting the whole list rewrote
	   every archived manifest and every shell beneath it, with an fsync each, to
	   change nothing: 2000 archived sessions cost 19 s of background I/O that the
	   next restart repeated. */
	corrected := make([]api.Session, 0)
	for _, meta := range list {
		// A restarted process holds no live SSH connection, so any session left
		// "running" is really DEAD; never advertise a fake live tile.
		//
		// AWAITING_AUTH BECOMES ERROR, NOT EXITED. The half-open connection and the
		// challenge waiting on it died with the process, so nothing can ever answer it:
		// exited would claim a session that had been alive, and leave a tile that still
		// looks like it is waiting for input.
		//
		// BOTH CORRECTIONS ARE HELD UNTIL THE SESSION IS ACTUALLY OURS: a live session
		// that got here first already wrote its own manifest, and rewriting it from the
		// stale record this restore read would undo that.
		changed := false
		switch meta.Status {
		case api.SessionRunning:
			meta.Status = api.SessionExited
			changed = true
		case api.SessionAwaitingAuth:
			meta.Status = api.SessionError
			if meta.ExitReason == "" {
				meta.ExitReason = "❌ the challenge was lost when this instance restarted"
			}
			changed = true
		}
		// A RETAINED CHANNEL CANNOT BE RUNNING EITHER (dogfood round 21): the
		// session was corrected to exited above while its shells kept the status
		// they had in the manifest, so `ls` printed `41b8…:1 running` for a
		// channel whose session was exited, `get` printed both `status: running`
		// and "this channel has ENDED", and an empty `read` reported "still
		// alive, nothing new" instead of Status: exited. Nothing here runs: a
		// restored manifest holds no process at all.
		for i := range meta.Shells {
			if meta.Shells[i].Status == api.SessionRunning || meta.Shells[i].Status == api.SessionAwaitingAuth {
				meta.Shells[i].Status = api.SessionExited
				changed = true
			}
		}
		s := &Session{Session: meta, scope: newResourceScope(), incompleteShells: incomplete[meta.ID]}
		// Restored sessions never start a process, but they can still be deleted;
		// keep the message-manager cleanup on the same cascade as live sessions.
		if m.msgMgr != nil {
			sessionID := meta.ID
			s.AttachCleanup(func() { m.msgMgr.ForgetSession(sessionID) })
		}
		onDead := m.notifyListChange
		onChildChange := m.notifyListChange
		s.onDead.Store(&onDead)
		s.onChildChange.Store(&onChildChange)
		// Backfill the channel index on a manifest that predates the field, before
		// the entries are retained, so what answers a locator carries the same
		// numbering the live session would have given it.
		backfillShellIndexes(meta.Shells)
		for _, sh := range meta.Shells {
			s.shellHistory.Store(sh.ID, sh)
		}
		// Continue the channel numbering where the persisted shells left off. A
		// restored session has no live shells, but its retained ones still answer
		// termcp://#<session>:N, and a new channel opened on it must take a fresh N
		// rather than colliding with a retained one.
		s.nextShellIndex.Store(int64(maxShellIndex(meta.Shells)))
		if _, loaded := m.sessions.LoadOrStore(meta.ID, s); loaded {
			continue
		}
		restored[meta.ID] = true
		if changed {
			corrected = append(corrected, meta)
		}
		m.slogf("restored DEAD session", meta.ID)
	}
	if len(corrected) > 0 {
		m.persist(corrected)
	}
	m.notifyListChange()
	return restored, nil
}

func (m *Manager) slogf(msg, id string) {
	slog.Debug(msg, "session_id", id)
}

// maxShellIndex returns the highest channel index in a persisted shell
// snapshot, or 0 when none carries one. Callers backfill first (see
// backfillShellIndexes) so a snapshot written before Index existed still yields
// the numbering its creation order implies.
func maxShellIndex(shells []api.Session) int {
	max := 0
	for _, sh := range shells {
		if sh.Index > max {
			max = sh.Index
		}
	}
	return max
}

// backfillShellIndexes fills Index on a snapshot whose entries predate the
// field, using the order the snapshot is already in (storage sorts shells by
// creation time, which is exactly what the index counted before it was stored).
//
// The numbering is either wholly present or wholly absent: a manifest written by
// a build that had the field carries an index on every shell, and one written
// before it carries none on any. That makes the two cases distinguishable, and
// it is why a partially numbered snapshot is left alone rather than patched —
// renumbering it could hand two shells the same index, which is the very failure
// this numbering exists to prevent.
func backfillShellIndexes(shells []api.Session) {
	for _, sh := range shells {
		if sh.Index > 0 {
			return
		}
	}
	for i := range shells {
		shells[i].Index = i + 1
	}
}

// Resolve turns whatever a caller wrote for a session into the session it names
// (issue #320): the full id, the display name it was created with, or an id prefix that
// matches exactly one session.
//
// IT LIVES HERE, NOT IN THE CALLER, because three entrances need the same three rules:
// the tool handlers, the transcript reader (`run web:1`), and the listing (`ls web`).
// Each had learned a different subset — `read web:1` worked, `run web:1` answered
// `session "web" not found`, `ls web` listed nothing — and a spelling that works in one
// verb and not the next is indistinguishable from a session that disappeared.
//
// The answers are (session, nil) for one match, (nil, nil) for none, and
// (nil, candidates) for several: the caller has its own sentence for "not found", and an
// ambiguous prefix is the caller's chance to list the choices.
func (m *Manager) Resolve(ref string) (*Session, []*Session) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, nil
	}
	if sess := m.Get(ref); sess != nil {
		return sess, nil
	}
	// BY NAME BEFORE BY PREFIX: a name is a word the caller chose, and it should not lose
	// to an id that happens to start with the same characters.
	if named := m.SessionsNamed(ref); len(named) == 1 {
		return named[0], nil
	} else if len(named) > 1 {
		return nil, named
	}
	if len(ref) < minRefPrefix || len(ref) >= idLength {
		return nil, nil
	}
	var matches []*Session
	m.sessions.Range(func(_, v any) bool {
		sess := v.(*Session)
		if strings.HasPrefix(sess.ID, ref) {
			matches = append(matches, sess)
		}
		return true
	})
	switch len(matches) {
	case 0:
		return nil, nil
	case 1:
		return matches[0], nil
	}
	return nil, matches
}

const (
	// minRefPrefix is the shortest id prefix that resolves. Four characters name ~17 bits
	// of an id: long enough that a reader copying from a narrow `ps` column or a log line
	// means one session, short enough to be worth typing.
	minRefPrefix = 4
	// idLength is how long a full id is; a string that long is not a prefix.
	idLength = 12
)
