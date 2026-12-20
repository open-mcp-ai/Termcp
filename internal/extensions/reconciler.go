package extensions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-mcp-ai/termcp/internal/forward"
	"github.com/open-mcp-ai/termcp/internal/message"
	"github.com/open-mcp-ai/termcp/internal/ns"
	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
	"github.com/open-mcp-ai/termcp/pkg/mcpbridge"
)

// Reconciler keeps every enabled extension's session warm. It is the half of the
// extension layer that has a lifecycle: the Store answers "what did the author
// ask for" and this answers "is it actually working right now".
//
// A session is not per extension but per host and capability set: extensions with
// the same target and the same whitelist are served by one connection — the
// singleton, created when the first of them comes up, reused by the rest and
// rebuilt if it dies — and each of them drives its own channel inside it, or its
// own SFTP view, or its own tunnels. That is what makes one extension per tool
// affordable: an MCP server, a read-only skill window and a tunnel to the same
// machine cost one connection rather than three.
//
// The loop is deliberately passive about how an extension is used once it is up.
// Bringing an extension to available means having the group's connection and
// proving the extension's own channel (or, for a template that declares no shell,
// the connection alone) can stay up; nothing else. An agent then drives it with
// the ordinary shell/SFTP tools, gated by the session's Restriction. The
// reconciler never reads a skill or speaks JSON-RPC on the agent's behalf.
type Reconciler struct {
	store         *Store
	sessMgr       *session.Manager
	msgMgr        *message.Manager
	sshConfigs    *sshconfig.Store
	forwardMgr    *forward.ForwardManager
	exposeHandler func() http.Handler

	// NoInternal refuses the built-in loopback profile as an extension target,
	// mirroring the flag the MCP server exposes.
	NoInternal bool

	// probeGrace is how long a start waits for the process to prove it is alive.
	// A field rather than only the constant so a test can set it to nothing: the
	// answer to "is this program here" must not depend on how long the wait is.
	probeGrace time.Duration

	// mu guards the two maps; a group's own session and an extension's own
	// attachment are behind their own locks, because a probe goroutine writes them
	// while the walk reads them. It also guards cancel, so Start and Stop can be
	// called from different goroutines.
	// states and groups are sync.Maps: every lookup, insert and delete touches one
	// entry, and whole-map walks (status lists, garbage collection) Range over a
	// snapshot. ZERO LOCKS ON THE RECONCILER.
	states sync.Map // key string -> *extState
	groups sync.Map // key string -> *extGroup

	// onChange is atomic so the callback fires without any lock held.
	onChange atomic.Pointer[func(string)]

	// onState is a second, independent subscriber to the same "something moved" signal.
	//
	// IT IS A SEPARATE SLOT BECAUSE onChange HOLDS ONE CALLBACK, and it is already taken:
	// the Web UI's panel stores itself there. A layer that overwrote it would silently
	// stop the panel from updating, which is the kind of second-writer bug that shows up
	// as "the UI is stale sometimes".
	onState atomic.Pointer[func()]

	// watched answers "is somebody listening to this extension's events" (see
	// SetWatched). Nil means nobody set one, and then the idle window is the whole rule.
	//
	// AN ATOMIC POINTER, NOT A FIELD: SetWatched is called once at wiring time from the
	// wiring goroutine, and the predicate is called from the timer and from the walk —
	// different goroutines, no lock between them, which is exactly the shape that made the
	// race detector speak. Published as a whole value, like onChange below.
	watched atomic.Pointer[func(name string) bool]

	syncs  chan string
	revive chan struct{}

	runCtx atomic.Pointer[context.Context]
	cancel atomic.Pointer[context.CancelFunc]
	done   chan struct{}

	// started closes once the startup pass HAS READ THE STORE — the list it is going to work
	// from is fixed at that moment, so a template written afterwards is one no pass has seen.
	//
	// IT IS A TEST SEAM, AND IT IS HERE BECAUSE THE RACE IS REAL. The pass runs in its own
	// goroutine, so a test that writes a template a moment after Start can have it picked up
	// by the pass instead of by the walk it is testing — and that walk then reports
	// `unchanged` for something it never looked at, which is the correct answer to a race the
	// test invented. It never happens on an idle machine; it happened under `go test ./...`.
	started chan struct{}

	// probes tracks the connection attempts the run loop has launched and not yet
	// heard back from. Stop waits on it so a reconciler that has been told to stop
	// cannot leave a session behind that it is no longer tracking — a probe that
	// dials after Stop returns would create exactly that.
	probes sync.WaitGroup
}

// Status names the reconciler's report on one extension. An extension that has
// never been tried, one whose dial is in flight, and one whose process exited
// five minutes ago are all reported distinctly, because the caller's next move
// differs for each.
const (
	StatusDisabled    = "disabled"    // enabled=false: the reconciler will not touch it
	StatusIdle        = "idle"        // nothing is running because nothing has asked; the next use starts it
	StatusUnavailable = "unavailable" // not up; either not yet tried or down after a failure
	StatusProbing     = "probing"     // a connection attempt is in flight
	StatusAvailable   = "available"   // session established, process alive, forwards up
)

// Status is the runtime half of an extension. The template half stays in the
// Store; the two are merged for whoever asks (the MCP tool, the Web UI).
type Status struct {
	Name string `json:"name"`
	// Status is one of the five above.
	Status string `json:"status"`
	// Lazy is true for an extension the reconciler starts on demand rather than at
	// startup (every enabled template that declares no forward).
	Lazy bool `json:"lazy,omitempty"`
	// SessionID is the connection this extension is served by. Extensions that
	// share a host and a capability set report the same one.
	SessionID string `json:"session_id,omitempty"`
	// ShellID is the channel this extension runs on, and the handle an agent
	// drives it through. It is empty for a template that declares no shell: a
	// read-only file window has no channel of its own.
	ShellID string `json:"shell_id,omitempty"`
	// Channels reports every channel of a v2 template separately (issue #331): its
	// name, the host it runs on and the handle that drives it. Empty for a template
	// with a single channel, whose handle is ShellID — the surface a caller that never
	// asked about channels keeps reading.
	Channels []ChannelStatus `json:"channels,omitempty"`
	Forwards []ForwardStatus `json:"forwards,omitempty"`
	Failures []Failure       `json:"failures,omitempty"`
	// NextRetry is when the reconciler tries again (Unix ms); 0 = no retry
	// scheduled.
	NextRetry int64 `json:"next_retry,omitempty"`
	// IdleTimeoutMs is how long a lazy extension stays up after its last use, and
	// IdleForMs is how long ago that was; both are reported so "why is this not
	// up" and "how long have I got" are facts rather than guesses.
	IdleTimeoutMs int64 `json:"idle_timeout_ms,omitempty"`
	IdleForMs     int64 `json:"idle_for_ms,omitempty"`
	// Stopped is true when a person pressed Stop on this installation and nothing has
	// asked for it since.
	//
	// IT IS NOT ENABLED'S OPPOSITE, and a panel that treats the two as one switch
	// cannot express what a human meant. Enabled is a file — "do I want this installed
	// here" — and it covers every host and every future process. Stopped is the running
	// installation saying "not now": it closes what was running, it survives nothing
	// (a restart forgets it), and the next ask undoes it. A resident extension is the
	// case that makes the difference impossible to ignore: parking it was the only way
	// to stop it, and parking also stops it coming back tomorrow.
	Stopped bool `json:"stopped,omitempty"`
	// PendingChange is true when config.toml says something the running extension is not
	// doing yet.
	//
	// THE FILE IS WRITABLE FROM MORE THAN ONE PLACE. `edit ext` goes through the store and
	// the reconciler is told, so nothing is ever pending through that door. But the
	// extension's directory is a directory: `write <session> file ext:<name>/config.toml`
	// puts bytes there, and so does an editor, a git pull or a script. None of those can
	// notify this process, and a caller that changed a document and saw 200 has no way to
	// know whether what it is talking to is the old one.
	//
	// IT COMPARES, RATHER THAN REMEMBERING WHO WROTE. The reconciler already records the
	// fingerprint of the template each extension was brought up from, so "is something
	// waiting" is that value against the file as it is now — which covers every way the
	// file could have changed, including ones nobody has thought of. A warning attached to
	// the write path would only cover writes that went through that path.
	//
	// ONLY WHILE IT IS UP. An extension that is not running has nothing holding the old
	// template: the next ask reads the file and gets the new one, so nothing is out of date
	// and saying otherwise would train a caller to ignore the field. The fact reported here
	// is narrow and worth trusting — a live thing is running yesterday's configuration.
	PendingChange bool `json:"pending_change,omitempty"`

	// Instances is how many callers this extension is currently serving: one
	// channel each, all on the group's connection (issue #183).
	Instances int `json:"instances,omitempty"`
	// ClosedAt and ClosedSessionID describe the instance the reconciler took away:
	// a caller holding the old handle is told what happened to it instead of
	// reading "not found".
	ClosedAt        int64  `json:"closed_at,omitempty"`
	ClosedSessionID string `json:"closed_session_id,omitempty"`
	ClosedShellID   string `json:"closed_shell_id,omitempty"`
	ClosedReason    string `json:"closed_reason,omitempty"`

	// Targets reports the per-host breakdown when the extension declares multiple
	// targets. Omitted on single-target templates so the wire format stays small.
	Targets []TargetStatus `json:"targets,omitempty"`

	// LastActiveAt is when anything last asked for or drove this extension (Unix ms);
	// 0 = never. Reported for every extension, not only the lazy ones whose idle timer
	// needed it: "when was this last used" is how a caller separates an unused instance
	// from a broken one.
	LastActiveAt int64 `json:"last_active_at,omitempty"`
	// Restarts counts the times this extension CAME BACK UP after going down, in this
	// process. A large number is a fact about the target (a flapping tunnel, a program
	// that exits on start), and it is not derivable from `failures` — those are capped
	// and only record the most recent few.
	Restarts int `json:"restarts,omitempty"`
	// Liveness is a MEASUREMENT, not the status string (issue #325): the process was
	// looked at just now. `status` is the reconciler's belief, which is what a caller
	// cannot tell apart from "the channel died and nothing noticed yet".
	Liveness *Liveness `json:"liveness,omitempty"`
}

// Liveness is the answer to "is the process actually there", taken from the transport
// rather than from a stored status string (issue #325).
//
// THE PID IS REPORTED ONLY WHEN SOMETHING REALLY KNOWS IT. A channel runs on the
// target host over SSH, and SSH has no place in the protocol for "the pid of the
// process I just started" — so inventing one (or worse, reporting this daemon's own)
// would be a number a caller can check and find wrong. `pid_unknown` says which host
// it is running on instead, and `alive` is the fact the caller actually wanted: a pid
// by itself does not answer "is it still running" without a second, racier query.
type Liveness struct {
	// CheckedAt is when this was measured (Unix ms): a probe has a time, a status
	// string does not, and a caller comparing two replies needs to know which is newer.
	CheckedAt int64 `json:"checked_at"`
	// Alive is read from the channel's own process/transport signal.
	Alive bool `json:"alive"`
	// SessionStatus is the parent connection's published status, so "the process is
	// gone" and "the connection is gone" are distinguishable.
	SessionStatus string `json:"session_status,omitempty"`
	// ExitCode is present once the process has exited, so a crash is recognizable.
	ExitCode *int `json:"exit_code,omitempty"`
	// Pid and PidUnknown are exclusive: a number when the OS told this daemon, and the
	// reason when it did not.
	Pid        int    `json:"pid,omitempty"`
	PidUnknown string `json:"pid_unknown,omitempty"`
}

// maxFailures caps the history. Enough to see a pattern, not so much that a
// flapping extension makes the status unbounded.
const maxFailures = 8

// backoffSteps spaces the automatic retries. The steps are short on purpose:
// most extension failures are a wrong command or a sleeping laptop, and either
// is fixed by a human, so a retry exists to recover the moment the underlying
// condition clears.
var backoffSteps = []time.Duration{
	2 * time.Second,
	5 * time.Second,
	15 * time.Second,
}

// maxAutoRetries is how many times the reconciler brings an extension back up on
// its own. It is one per backoff step on purpose: the ladder and the budget are
// the same length, so a spent extension is one that has climbed the whole
// ladder. Three covers a transient (a laptop waking, a briefly missing profile,
// a slow listener); past it the extension waits for a nudge — the panel's retry
// key or the agent's extension(action=retry) — rather than hammering a host that
// is not coming back.
const maxAutoRetries = 3

// probeGrace is how long a started process gets to prove it can stay alive. A
// stdio MCP server with a bad command dies within milliseconds; a healthy one
// blocks on its first read forever, so the wait costs nothing for it.
//
// IT IS A DEFAULT, NOT THE ANSWER. How long a bad command takes to die depends on
// how fast this machine starts a shell, and no duration can carry a promise about
// that — the case it was leaning on (a program that is not there) is answered by
// reading whether the program exists (checkLocalProgram), and the rest is answered
// by asking the channel whether the process is still there. The field exists so a
// test can take the wait away entirely and check that the answer does not change.
const probeGrace = 700 * time.Millisecond

// failureTailBytes is the slice of output captured as the failure reason when a
// process exits during its grace window. It is short because it is a reason, not
// a transcript: the agent that wants the whole output reads the session itself.
const failureTailBytes = 512

// NewReconciler wires the reconciler to the stores and managers it drives. It
// subscribes to the extension store's change callback itself, so a saved
// extension is reconciled without the caller remembering to poke anything.
func NewReconciler(store *Store, sessMgr *session.Manager, msgMgr *message.Manager, sshConfigs *sshconfig.Store, forwardMgr *forward.ForwardManager) *Reconciler {
	r := &Reconciler{
		store:      store,
		sessMgr:    sessMgr,
		msgMgr:     msgMgr,
		sshConfigs: sshConfigs,
		forwardMgr: forwardMgr,

		syncs:      make(chan string, 64),
		revive:     make(chan struct{}, 1),
		done:       make(chan struct{}),
		started:    make(chan struct{}),
		probeGrace: probeGrace,
	}
	if store != nil {
		// The write names the template, so the runtime does that one and nothing
		// else. This is the whole of "the store changed" — there is no listing to
		// diff and no tick to wait for.
		store.AddOnChange(r.syncNamed)
	}
	if sshConfigs != nil {
		// A profile rewritten by hand is the fix a failing extension was waiting for.
		// It has no name to give (it is not an extension), so the extensions that gave
		// up on a missing target get one more attempt.
		sshConfigs.SetOnChange(func() {
			select {
			case r.revive <- struct{}{}:
			default:
			}
		})
	}
	if sessMgr != nil {
		sessMgr.AddOnDeadHook(r.onSessionDead)
	}
	return r
}

// Store returns the extension store the reconciler reconciles. Callers that
// write extensions (the MCP extension tool) go through it rather than keeping a
// second handle, so a save still reaches this reconciler through the store's
// own change subscription.
func (r *Reconciler) Store() *Store { return r.store }

// SSHConfigs returns the profile store the templates resolve against. A profile
// created after an extension that needed it is the recovery the walk is waiting
// for, and writing it through this handle notifies the reconciler at once.
func (r *Reconciler) SSHConfigs() *sshconfig.Store { return r.sshConfigs }

// SetOnChange subscribes to status transitions (the Web UI's panel and its push
// frames). The callback fires after the state has been written, so a reader sees
// what it is being told about.
// SetWatched installs the "somebody is listening" predicate: a watched extension is
// never reaped, however long it stays quiet.
//
// WHY THIS EXISTS. An idle window answers "does anybody still need this process" with
// "nobody has asked recently", and asking means a request. An event-only peer breaks that
// equation: its normal state IS silence, and the party that needs it never sends a
// request — it waits to be told something. No keepalive counts as use either, so a
// subscriber could watch a healthy peer and have it reaped between two events, with
// nothing said to the subscriber.
//
// A predicate rather than a count, so the reconciler keeps knowing nothing about MCP
// sessions: the layer that owns subscriptions decides what "watched" means.
func (r *Reconciler) SetWatched(fn func(name string) bool) {
	if fn == nil {
		r.watched.Store(nil)
		return
	}
	r.watched.Store(&fn)
}

// SetOnChange subscribes to "something moved", naming the extension it was.
//
// THE NAME IS THE POINT, and it is the same argument the store makes one layer down:
// without it the only thing a subscriber can do with a signal is rebuild everything it
// might have described. With it, the page can repaint the one card that changed. An
// empty name means the caller could not attribute the move to one extension, and the
// subscriber MUST read as if every one of them moved.
func (r *Reconciler) SetOnChange(fn func(name string)) {
	r.onChange.Store(&fn)
}

// SetOnState subscribes to the same signal as SetOnChange, in its own slot.
//
// It carries no payload on purpose: a transition has many shapes (a probe that failed, an
// instance that was reaped, a template that was deleted) and threading one through every
// path that can move a status is how a new path gets added without its notification. A
// subscriber that is told "something moved" and reads the status itself cannot miss one.
func (r *Reconciler) SetOnState(fn func()) {
	r.onState.Store(&fn)
}

func (r *Reconciler) notifyChange(name string) {
	if p := r.onChange.Load(); p != nil && *p != nil {
		(*p)(name)
	}
	if p := r.onState.Load(); p != nil && *p != nil {
		(*p)()
	}
}

// Start loads every extension and begins maintaining them. Returning an error
// only for a store that cannot be walked: one broken extension is reported in
// its own status, not as a failure to start the reconciler.
func (r *Reconciler) Start(ctx context.Context) error {
	cctx, cancel := context.WithCancel(ctx)
	if !r.cancel.CompareAndSwap(nil, &cancel) {
		cancel()
		return nil
	}
	if _, err := r.store.List(); err != nil {
		r.cancel.Store(nil)
		cancel()
		return err
	}
	go r.run(cctx)
	return nil
}

// SweepRestored removes what a previous process left behind. An extension's
// session serves the run that created it: this process builds its own from the
// templates, so a restored placeholder — a connection nothing can be driven
// through — is dropped rather than kept as an entry that can never be reopened.
//
// It is EXPORTED and no longer called from Start: the session restore moved to the
// background (issue #353), so at the moment Start runs there are no restored
// sessions to sweep yet. core calls this after the restore finishes, which is the
// first moment there is anything to drop.
func (r *Reconciler) SweepRestored() {
	if r.sessMgr == nil {
		return
	}
	for _, s := range r.sessMgr.ListAll() {
		if ns.IsExtensions(s.Namespace) {
			slog.Debug("dropping restored extension session", "session_id", s.ID, "namespace", s.Namespace)
			_ = r.sessMgr.Delete(s.ID)
		}
	}
}

// Stop cancels the loop, waits for it to exit, and waits again for any probe it
// had in flight. Sessions that are already up stay where they are: they are
// ordinary sessions, and their own teardown follows process exit or the caller's
// shutdown.
func (r *Reconciler) Stop() {
	p := r.cancel.Swap(nil)
	if p == nil || *p == nil {
		return
	}
	(*p)()
	<-r.done
	r.probes.Wait()
}

// probe is one attempt to bring an extension to available. The connection is the
// group's — reused when it is up, created when it is not — and everything else
// belongs to this extension: its channel, its tunnels, its failure history.
func (r *Reconciler) probe(ctx context.Context, name, target string) {
	ext, err := r.loadTarget(name, target)
	if err != nil || !ext.IsEnabled() {
		// Removed or parked between the scheduling and the attempt.
		return
	}
	st := r.stateFor(name, target)
	// A STOPPED STATE IS NOT PROBED. A stop that lands mid-attempt closes the channel
	// the attempt was about to use, so the attempt finishes as a failure and arms a
	// retry — which fires, is stopped again, fails again, and climbs the ladder for as
	// long as the pause lasts. The pause is a person's decision about this run; it is
	// not a fault to retry through.
	if st.isStopped() {
		return
	}
	if r.groupFor(st) == nil {
		return
	}
	// The reconciler's own attempt: it reuses the channel the extension already has,
	// because a retry after a tunnel failure must not restart the process.
	_, _, _, _, _ = r.bringUp(ctx, ext, st, false)
}

// fail records a reason, marks the extension unavailable, and arms the backoff
// ladder. It is the shape of every failure a redial or a reopened channel might
// clear — a dial that timed out, a process that exited, a port that was taken —
// so the four things that must happen together happen in one place.
func (r *Reconciler) fail(st *extState, stage, reason string) {
	// AN ATTEMPT A STOP OVERTAKES IS NOT A FAILURE. Its channel was closed by the stop,
	// so "process exited during startup" describes the person's decision, not a fault —
	// and recording it would put a red line under a card whose owner did exactly what
	// they meant, then arm a retry that undoes the pause.
	if st.isStopped() {
		st.mark(StatusIdle)
		r.notifyChange(st.name())
		return
	}
	st.recordFailure(stage, reason)
	st.mark(StatusUnavailable)
	// ON DEMAND, AN ATTEMPT IS A CALLER'S ASK (issue #183). Arming a retry here
	// would print a NextRetry the timer then declines to honour — the timer's
	// callback goes through retryNow, which returns immediately for a lazy
	// extension. A field that promises a retry nobody scheduled is worse than no
	// field: the caller waits for something that is not coming.
	if st.isLazy() {
		r.notifyChange(st.name())
		return
	}
	if wait, ok := st.scheduleBackoff(); ok {
		// THE LADDER IS A TIMER, NOT A POLL (issue #183). The walk used to re-read
		// "has the backoff elapsed" every five seconds, which made a retry due at
		// 1.5s fire somewhere between 1.5 and 6.5 — and it made the reconciler the
		// owner of a deadline it could not keep. One timer per extension keeps the
		// deadline it printed.
		r.armRetry(st, wait)
	}
	r.notifyChange(st.name())
}

// failForGood is fail for a failure no retry can fix: the ladder is spent rather
// than climbed, so the walk stops re-probing a condition the probe cannot change
// and the extension waits for an edit, the panel's retry key, or the agent's.
func (r *Reconciler) failForGood(st *extState, stage, reason string) {
	st.recordFailure(stage, reason)
	st.mark(StatusUnavailable)
	st.exhaustRetryBudget()
	r.notifyChange(st.name())
}

// rebuildable reports whether the template resolves to a connection at all. It is
// the recovery check the walk makes once the automatic budget is spent: nothing
// dials, nothing is created, and the answer costs a store lookup. A template that
// failed to resolve and now resolves is a fix (a profile recreated by hand), so
// the extension gets its retries back; one that still does not resolve keeps
// waiting for a nudge.
func (r *Reconciler) rebuildable(ext *Extension) bool {
	_, err := r.resolve(ext)
	return err == nil
}

// resolve reads the template's target profile and turns the pair into a plan. It
// is the one place an extension's fields are interpreted, so a session created by
// the reconciler and one created by hand from the same profile are the same
// session.
func (r *Reconciler) resolve(ext *Extension) (hostPlan, error) {
	return r.resolveChannel(ext, ext.EffectiveChannels(), "")
}

// resolveChannel builds the plan for ONE channel of a template (issue #331).
//
// `chs` is the effective channel list and `name` picks from it; an empty name means
// the default channel, which is what every pre-v2 caller asks for. The connection is
// chosen per channel: a stdio or pty channel is carried by the host its process runs
// on, an http channel by the loopback connection (its target only says where the
// relay's requests leave from), and a template with no channel at all still needs the
// plan for its connection — a file window, a card that is only forwards.
func (r *Reconciler) resolveChannel(ext *Extension, chs []Channel, channelName string) (hostPlan, error) {
	if r.sshConfigs == nil {
		return hostPlan{}, errors.New("no ssh config store configured")
	}
	extName := strings.TrimSpace(ext.Target)
	ch := Channel{}
	isDefault := true
	if len(chs) > 0 {
		c, ok := pickChannel(chs, channelName)
		if !ok {
			return hostPlan{}, fmt.Errorf("no channel named %q (the channels are %s)", channelName, strings.Join(channelNameList(chs), ", "))
		}
		ch, isDefault = c, c.Default
	}
	// WHICH PROFILE THIS CHANNEL'S CONNECTION DIALS. A url channel dials the loopback
	// connection and names its real host as `--via`; everything else dials the host it
	// runs on.
	dialHost := extName
	if ch.Kind != "" {
		dialHost = ch.DialHost(extName)
	}
	ent, err := r.sshConfigs.Load(dialHost)
	if err != nil {
		if errors.Is(err, sshconfig.ErrNotFound) {
			return hostPlan{}, fmt.Errorf("target profile %q does not exist", dialHost)
		}
		return hostPlan{}, fmt.Errorf("cannot read target profile %q: %w", dialHost, err)
	}
	if ent.Kind == sshconfig.KindInternal && r.NoInternal {
		return hostPlan{}, fmt.Errorf("target profile %q is the built-in loopback profile, which is disabled", dialHost)
	}
	var remote *session.RemoteSSH
	if ent.Kind != sshconfig.KindInternal {
		remote, err = sshconfig.RemoteFromEntry(ent, r.sshConfigs.ConfigDir(dialHost))
		if err != nil {
			return hostPlan{}, fmt.Errorf("target profile %q: %w", dialHost, err)
		}
	}
	restriction, err := session.NewRestriction(ext.Allow, ext.Paths)
	if err != nil {
		return hostPlan{}, fmt.Errorf("restriction: %w", err)
	}

	cmd, args := sshconfig.EffectiveCommand(ent, ch.Command, ch.Args)
	// THE TARGET OF A url TEMPLATE IS THE MACHINE THE CONNECTION LEAVES FROM (#233).
	// It is not where the process runs: what runs on the channel is termcp's own
	// bridge, an in-process command only the built-in loopback server knows. So the
	// session stays internal and the far host rides as `--via`, where the relay dials
	// its requests inside that host's SSH connection.
	//
	// The profile is still loaded above, and still has to exist: a template naming a
	// host nothing has configured should fail as "no such profile", not as a
	// connection to somewhere else. What changes is only which machine CARRIES the
	// channel.
	bridgeVia := ""
	if ch.Kind == ChannelHTTP && !sshconfig.IsInternalName(dialHost) {
		bridgeVia = dialHost
	}
	// A url TEMPLATE'S SESSION IS ALWAYS THE LOOPBACK ONE, because the thing that
	// runs on its channel is termcp's built-in relay and nothing else serves it.
	// The far host travels as `--via` instead, so the session is not "where the
	// process is" but "where the relay stands" — which is this machine.
	sessionHost := dialHost
	if ch.Kind == ChannelHTTP {
		sessionHost = "internal"
		switch {
		case r.NoInternal:
			return hostPlan{}, fmt.Errorf("url requires the built-in loopback profile, which is disabled on this instance")
		case bridgeVia != "":
			// The remote profile was loaded and validated above; drop its transport,
			// because the session itself no longer dials it. `--via` re-dials it from
			// the relay side, through the same pool.
			ent = sshconfig.InternalEntry()
			remote = nil
		default:
			// target = "internal" with a url: the loopback entry already loaded above.
		}
		cmd, args = bridgeCommand(ext, ch, bridgeVia)
	}
	mode := sshconfig.EffectiveMode(ent, ch.Mode)
	rows, cols := ch.Rows, ch.Cols
	if len(chs) == 0 {
		rows, cols = ext.Rows, ext.Cols
	}
	if rows == 0 {
		rows = 24
	}
	if cols == 0 {
		cols = 80
	}
	// The container's name is the namespace it carries, so a leftover is
	// recognizable in a manifest listing or a log line rather than being a session
	// with a generated name and no owner.
	name := ns.ForExtensions(sessionHost)
	return hostPlan{
		local: sshconfig.IsInternalName(sessionHost),
		config: session.Config{
			Name:      name,
			SSHConfig: sessionHost,
			// The container has no terminal: rows and cols are the channel's, and the
			// session record merely carries the conventional defaults.
			Rows:         24,
			Cols:         80,
			Remote:       remote,
			DefaultShell: sshconfig.EffectiveDefaultShell(ent),
			// An extension is pre-authorised by whoever wrote its template; the
			// profile's review default would gate an unattended MCP server behind an
			// approval queue nothing is watching.
			Approval: false,
			// The connection outlives any one extension's process: a pipe command
			// that finishes says nothing about the transport, and the group's next
			// member may be about to open its channel on it.
			OnExit: session.OnExitKeep,
			// No channel of its own: an extension brings its own, and one opened here
			// would be a process on the target that nothing drives and nothing
			// watches.
			NoShell:     true,
			Restriction: restriction,
			Namespace:   name,
		},
		channel: ch.Label(ext.Name, isDefault),
		command: cmd,
		args:    args,
		shell:   chMode(ch) != "",
		pty:     mode == "pty",
		rows:    rows,
		cols:    cols,
	}, nil
}

// bridgeCommand renders a URL template as the argv that carries it: the built-in
// relay's name, then the endpoint and its headers. Rendering happens here rather
// than being stored because a stored argv is a second copy of the URL that can
// drift from it — an edit would have to remember to rewrite both.
//
// via names the machine the connection leaves from; empty means this one, which
// is what `target = "internal"` says (#233).
func bridgeCommand(ext *Extension, ch Channel, via string) (string, []string) {
	url := ch.URL
	if url == "" {
		url = ext.URL
	}
	headers := ch.Headers
	if headers == nil {
		headers = ext.Headers
	}
	args := []string{url}
	if via != "" {
		args = append(args, "--via", via)
	}
	for _, name := range sortedKeys(headers) {
		args = append(args, "--header", name+"="+headers[name])
	}
	return mcpbridge.BuiltinCommand, args
}

// TargetStatus is one host of an extension, as the reconciler runs it. An
// extension with a single target reports the same fields at the top level, so a
// caller that never asked about targets keeps working unchanged.
type TargetStatus struct {
	Target string `json:"target"`
	Status string `json:"status"`
	// SessionID/ShellID are this host's handles. Extensions on the same host and
	// whitelist share a session, so the same session id can appear on several hosts'
	// rows of different extensions — address work by shell_id.
	SessionID string          `json:"session_id,omitempty"`
	ShellID   string          `json:"shell_id,omitempty"`
	Forwards  []ForwardStatus `json:"forwards,omitempty"`
	Failures  []Failure       `json:"failures,omitempty"`
	NextRetry int64           `json:"next_retry,omitempty"`
	// IdleTimeoutMs/IdleForMs describe this host's on-demand window.
	IdleTimeoutMs   int64  `json:"idle_timeout_ms,omitempty"`
	IdleForMs       int64  `json:"idle_for_ms,omitempty"`
	Instances       int    `json:"instances,omitempty"`
	Stopped         bool   `json:"stopped,omitempty"`
	ClosedAt        int64  `json:"closed_at,omitempty"`
	ClosedSessionID string `json:"closed_session_id,omitempty"`
	ClosedShellID   string `json:"closed_shell_id,omitempty"`
	ClosedReason    string `json:"closed_reason,omitempty"`
}

// Status reports the runtime state of one extension. ok is false for a name the
// store does not hold.
// livenessOf measures one state's process, using the reconciler's own managers.
//
// NIL WHEN THERE IS NOTHING TO MEASURE WITH: a Reconciler built without a session
// manager (a unit test, a read-only harness) has no channels, and a probe that reported
// "not alive" for every one of them would be an answer about the harness, not about the
// extension.
func (r *Reconciler) livenessOf(st *extState) *Liveness {
	if r.sessMgr == nil {
		return nil
	}
	return st.probeLiveness(
		func(shellID string) *session.ChildShell { return r.sessMgr.GetChildShell(shellID) },
		func(sessionID string) string {
			if sessionID == "" {
				return ""
			}
			if sess := r.sessMgr.Get(sessionID); sess != nil {
				return string(sess.Info().Status)
			}
			return ""
		})
}

func (r *Reconciler) Status(name string) (Status, bool) {
	// ONE STAT, NOT A DIRECTORY LISTING. This used to call store.List() — a ReadDir
	// plus a Stat per entry — to answer "is this name configured", so a caller
	// asking about every extension did N×(N+1) filesystem calls. `ls ext` with 80
	// templates was 6480 of them (issue #152); the reply was correct either way, and
	// on a machine that scans each one it was slower than the whole rest of the call.
	if !r.store.Exists(name) {
		return Status{}, false
	}
	ext, err := r.store.Load(name)
	if err != nil {
		// A template that no longer parses has no targets to walk; the state the
		// reconciler recorded on it is the whole answer.
		ext = nil
	}
	return r.StatusFor(name, ext), true
}

// StatusFor reports a name's runtime state, reusing a template the caller has already
// read. A nil extension means the template did not load, and the answer is whatever the
// reconciler recorded for it.
//
// IT IS STATUS MINUS THE FILE READS, and that is the whole reason it is exported: the
// panel's listing needs the template and the status together, for every extension, on
// every frame. Asking Status and then Load read the same two files twice, and the
// listing read them a third time again for the holes: 150 templates was 450 file pairs
// per frame, 76ms of a box's whole frame budget spent re-reading what one pass answers.
//
// AND IF NOTHING WAS RECORDED, IT WAS NEVER TOLD. A file that arrived by editor,
// git pull or scp raised no event, so its row would read `unavailable` with no reason
// for as long as the daemon ran — the same gap statusOf closes for a file that does
// parse, closed the same way.
func (r *Reconciler) StatusFor(name string, ext *Extension) Status {
	if ext == nil {
		st := r.state(name)
		if st.askOnce() {
			r.syncNamed(name)
		}
		return st.snapshot()
	}
	return r.statusOf(name, ext, true)
}

// SnapshotFor reads cached runtime state without scheduling discovery or repairs.
// A metadata search can encounter an unobserved template with resident forwards.
func (r *Reconciler) SnapshotFor(name string, ext *Extension) Status {
	if ext == nil {
		return r.state(name).snapshot()
	}
	return r.statusOf(name, ext, false)
}

// statusOf folds the per-host states of one extension into the single row its
// callers read.
//
// ONE TARGET REPORTS ITSELF. A template that names one host fills the top-level
// fields from that host, so every caller written before targets existed — the
// panel, `ls ext`, the MCP list — sees exactly what it saw then. A template that
// names several reports the fold at the top and the per-host truth in `targets`:
// a row that said "available" because one of three machines answered would be a
// lie about the other two.
func (r *Reconciler) statusOf(name string, ext *Extension, reconcile bool) Status {
	targets := ext.EffectiveTargets()
	parts := make([]Status, 0, len(targets))
	for _, t := range targets {
		st := r.stateFor(name, t.Host)
		// A TEMPLATE NOBODY HAS RECONCILED IS PICKED UP BY THE FIRST CALLER THAT ASKS
		// ABOUT IT. The walk is event-driven on purpose (see run), and every event is a
		// write that went through the store — but an extension's directory is a directory:
		// config.toml can arrive by editor, by git pull, by scp, by `write <session> file
		// ext:<name>/config.toml`. None of those raise an event.
		//
		// UNTIL THIS, the row for such a template said `probing`, which is a promise that
		// an attempt is in flight. Nothing was in flight and nothing was coming, so the
		// word was false for as long as the daemon ran. Asking here is the same shape as
		// reapEnded above and startWatchedExtension elsewhere: the read that finds the
		// gap is the read that closes it, and no timer had to be added to do it.
		//
		// IT REUSES THE STORE'S QUEUE, so the work still happens serialized in the run
		// loop: a read never reconciles inline, and two readers cannot race into two
		// passes.
		if reconcile {
			if st.askOnce() {
				r.syncNamed(name)
			}
			r.reapEnded(name, st)
		}
		parts = append(parts, st.snapshot())
	}
	if len(parts) == 1 {
		out := parts[0]
		// DOCUMENT ONLY, and the empty argument is that decision: this runs once per row per
		// panel frame, and a ReadDir here is a price every repaint would pay. The walk asks
		// about the directory (`apply ext`), the status answers about the document.
		out.PendingChange = parts[0].Status == StatusAvailable && r.stateFor(name, targets[0].Host).pending(ext, "")
		out.Lazy = ext.Lazy()
		out.Channels = r.channelStatuses(ext, r.stateFor(name, targets[0].Host))
		out.Liveness = r.livenessOf(r.stateFor(name, targets[0].Host))
		return out
	}
	out := foldStatus(parts)
	for i, t := range targets {
		if parts[i].Status == StatusAvailable && r.stateFor(name, t.Host).pending(ext, "") {
			out.PendingChange = true
			break
		}
	}
	out.Lazy = ext.Lazy()
	out.Channels = r.channelStatuses(ext, r.stateFor(name, targets[0].Host))
	for i, t := range targets {
		row := TargetStatus{
			Target:          t.Host,
			Status:          parts[i].Status,
			SessionID:       parts[i].SessionID,
			ShellID:         parts[i].ShellID,
			Forwards:        parts[i].Forwards,
			Failures:        parts[i].Failures,
			NextRetry:       parts[i].NextRetry,
			IdleTimeoutMs:   parts[i].IdleTimeoutMs,
			IdleForMs:       parts[i].IdleForMs,
			Instances:       parts[i].Instances,
			Stopped:         parts[i].Stopped,
			ClosedAt:        parts[i].ClosedAt,
			ClosedSessionID: parts[i].ClosedSessionID,
			ClosedShellID:   parts[i].ClosedShellID,
			ClosedReason:    parts[i].ClosedReason,
		}
		out.Targets = append(out.Targets, row)
	}
	return out
}

// foldStatus is the one-word verdict for an extension spread over several hosts.
//
// PROBING OUTRANKS EVERYTHING: something is being tried right now, and that is the
// most useful thing to say. Otherwise "available" requires ALL of them up, "idle"
// and "disabled" require all of them so, and any mixture is "unavailable" — the
// honest answer to "is this extension usable" when half its machines are down.
func foldStatus(parts []Status) Status {
	out := Status{Status: StatusUnavailable}
	if len(parts) == 0 {
		return out
	}
	all := func(word string) bool {
		for _, p := range parts {
			if p.Status != word {
				return false
			}
		}
		return true
	}
	for _, p := range parts {
		if p.Status == StatusProbing {
			out.Status = StatusProbing
			return out
		}
	}
	switch {
	case all(StatusAvailable):
		out.Status = StatusAvailable
	case all(StatusIdle):
		out.Status = StatusIdle
	case all(StatusDisabled):
		out.Status = StatusDisabled
	}
	// The retry countdown is the soonest one: it is what the reader is waiting for.
	for _, p := range parts {
		if p.NextRetry == 0 {
			continue
		}
		if out.NextRetry == 0 || p.NextRetry < out.NextRetry {
			out.NextRetry = p.NextRetry
		}
	}
	// STOPPED IS TRUE ONLY WHEN EVERY HOST IS, which is the same rule the status word
	// above uses: the folded row answers "is this paused", and one machine still
	// running is not a pause. Idle alone cannot say it — idle is also "nothing has
	// asked yet" — which is why the flag is carried rather than inferred.
	out.Stopped = true
	for _, p := range parts {
		if !p.Stopped {
			out.Stopped = false
			break
		}
	}
	return out
}

// TargetStatus reports the runtime state of one host of an extension. ok is false
// when the name is unknown or the host is not one this extension declares.
func (r *Reconciler) TargetStatus(name, target string) (Status, bool) {
	if !r.store.Exists(name) {
		return Status{}, false
	}
	ext, err := r.store.Load(name)
	if err != nil {
		st := r.state(name)
		return st.snapshot(), true
	}
	t, ok := ext.TargetFor(target)
	if !ok {
		return Status{}, false
	}
	st := r.stateFor(name, t.Host)
	r.reapEnded(name, st)
	out := st.snapshot()
	out.Liveness = r.livenessOf(st)
	return out, true
}

// List reports every extension's runtime state, sorted the way the store sorts
// names.
func (r *Reconciler) List() []Status {
	names, err := r.store.List()
	if err != nil {
		return nil
	}
	out := make([]Status, 0, len(names))
	for _, n := range names {
		st, ok := r.Status(n)
		if !ok {
			continue
		}
		out = append(out, st)
	}
	return out
}

// Retry forces an immediate attempt on an extension, clearing its backoff. Both
// the human and the agent reach for the same thing after fixing the underlying
// problem, and either should be served at once rather than at the next step. The
// connection the extension shares is kept: what a retry re-establishes is the
// extension's own channel and tunnels, and a session that is gone is rebuilt by
// the attempt itself.
func (r *Reconciler) Retry(name string) error {
	return r.RetryTarget(name, "")
}

// RetryTarget forces an immediate attempt on one host of an extension, clearing
// its backoff. Empty target defaults to the single declared target.
func (r *Reconciler) RetryTarget(name, target string) error {
	ext, err := r.loadTarget(name, target)
	if err != nil {
		return err
	}
	if !ext.IsEnabled() {
		return errors.New("extension is disabled; enable it before retrying")
	}
	st := r.stateFor(name, ext.Target)
	// RETRY UNDOES A STOP, for the same reason Acquire does: the person asking for it
	// again is the newest statement about whether it should be running.
	st.clearStopped()
	if ext.Lazy() {
		_, err := r.AcquireTarget(name, ext.Target, 0)
		return err
	}
	st.want()
	// THE PROBE REUSES WHAT STILL WORKS (#322). Detaching here closed the extension's
	// channel and its tunnels before the probe could ask, so a retry of a healthy target
	// killed the process it was about to find and threw away the transcript that explained
	// the first failure. The probe archives an exited channel itself.
	st.resetRetryBudget()
	r.retryTargetNow(name, ext.Target)
	return nil
}

// retryNow starts one attempt for an extension's default/first target.
func (r *Reconciler) retryNow(name string) {
	r.retryTargetNow(name, "")
}

// retryTargetNow starts one attempt on one host of an extension.
func (r *Reconciler) retryTargetNow(name, target string) {
	parent, err := r.store.Load(name)
	if err != nil || !parent.IsEnabled() {
		return
	}
	host, ok := resolveTarget(parent, target)
	if !ok {
		return
	}
	view := forTarget(parent, host)
	if view.Lazy() {
		return
	}
	st := r.stateFor(name, host)
	if st.statusOf() == StatusProbing {
		return
	}
	if _, autoRetry := st.flags(); !autoRetry {
		if st.lastStage() != "target" || !r.rebuildable(&view) {
			return
		}
		st.resetRetryBudget()
		r.notifyChange(name)
	}
	if wait, ok := st.backoffPending(); ok && wait > 0 {
		r.armRetry(st, wait)
		return
	}
	// A STATE THAT LOST ITS GROUP GETS IT BACK HERE. probe refuses a state with no
	// group, and everything that takes a resident extension down — a stop, an edit, a
	// delete — calls leaveGroup. So a caller that asked straight after a stop used to
	// hand the ask to a probe that returned without a word, leaving the extension
	// `probing` forever.
	//
	// ONLY WHEN IT HAS NONE. A state that still names a group may be naming the WRONG
	// one, and noticing that is the walk's job — it is what tears the old channel down
	// and rebuilds. Filling the hole here is not the same as overwriting an answer.
	if st.groupOf() == "" {
		st.setGroup(groupKey(&view))
	}
	r.group(groupKey(&view), &view)
	ctx := st.runContext()
	if ctx == nil {
		return
	}
	r.startProbe(ctx, name, host)
}

// backoffPending reports how much of the current backoff window is left.
func (st *extState) backoffPending() (time.Duration, bool) {
	d := st.load()
	if d.readyAt.IsZero() {
		return 0, false
	}
	return time.Until(d.readyAt), true
}

// runContext returns the reconciler's run context, or nil before Start.
func (r *Reconciler) runContext() context.Context {
	if p := r.runCtx.Load(); p != nil {
		return *p
	}
	return nil
}

// runContext is the run this state belongs to, for calls that start an attempt.
func (st *extState) runContext() context.Context { return st.load().ctx }

// name is the extension this state is filed under: identity, written once.
func (st *extState) name() string { return st.extName }

// host is the target this state runs on: identity, written once.
func (st *extState) host() string { return st.target }

// forTarget projects a template onto one of its hosts: the fields the whole
// extension shares, with Target and Forwards taken from that host's own entry.
//
// THIS IS THE WHOLE MULTI-TARGET MECHANISM. Everything downstream — resolve,
// fingerprint, groupKey, Lazy, ensureForwards — already worked on one host, so
// narrowing the template here leaves all of it unchanged: each target gets its own
// connection key, its own forward set (and therefore its own local ports), and its
// own resident/on-demand decision.
func forTarget(ext *Extension, target string) Extension {
	out := *ext
	out.Targets = nil
	if t, ok := ext.TargetFor(target); ok {
		out.Target = t.Host
		out.Forwards = t.Forwards
	}
	return out
}

// resolveTarget finds the host name for an ask. An empty target accepts the
// single declared host and refuses an ambiguous multi-target extension.
func resolveTarget(ext *Extension, target string) (string, bool) {
	t, ok := ext.TargetFor(target)
	if !ok {
		return "", false
	}
	return t.Host, true
}

// loadTarget reads the template and narrows it to one host.
func (r *Reconciler) loadTarget(name, target string) (*Extension, error) {
	ext, err := r.store.Load(name)
	if err != nil {
		return nil, err
	}
	host, ok := resolveTarget(ext, target)
	if !ok {
		return nil, fmt.Errorf("target %q not found in extension %q", target, name)
	}
	view := forTarget(ext, host)
	return &view, nil
}

// stateKey is the identity of one runtime state: an extension plus the host it
// runs on. A template that names one host keeps the bare name, so every existing
// state map, timer and test addresses it exactly as before.
func stateKey(name, target string) string {
	if target == "" {
		return name
	}
	return name + "@" + target
}

// state returns the state for name, creating it on first sight. An extension
// starts unavailable by design: termcp has to prove an extension works before it
// reports it as ready to use.
func (r *Reconciler) state(name string) *extState {
	return r.stateFor(name, "")
}

// stateFor returns the state for one extension on one host. An empty target
// resolves to the first host the template declares, so every pre-existing caller
// that knows only a name lands on the same state the reconciler uses.
func (r *Reconciler) stateFor(name, target string) *extState {
	if target == "" {
		if ext, err := r.store.Load(name); err == nil {
			if host, ok := resolveTarget(ext, ""); ok {
				target = host
			}
		}
	}
	key := stateKey(name, target)
	if v, ok := r.states.Load(key); ok {
		return v.(*extState)
	}
	st := &extState{extName: name, target: target}
	st.data.Store(&extStateData{status: StatusUnavailable, autoRetry: true})
	actual, _ := r.states.LoadOrStore(key, st)
	return actual.(*extState)
}

// statesNamed returns every state filed under one extension name, in the order
// its targets were declared. One entry for a single-target template.
func (r *Reconciler) statesNamed(name string, targets []TargetDecl) []*extState {
	out := make([]*extState, 0, len(targets))
	for _, t := range targets {
		out = append(out, r.stateFor(name, t.Host))
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
