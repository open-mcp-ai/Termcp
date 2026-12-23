package extensions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/open-mcp-ai/termcp/internal/ns"
	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/pkg/api"
	"github.com/open-mcp-ai/termcp/pkg/mcpbridge"
)

// extGroup is the connection one or more extensions share: the singleton. It is
// keyed by what has to agree for two extensions to be served by the same session
// — the profile they dial and the capability set they were granted — and it holds
// nothing but that session until the last of its members goes away.
type extGroup struct {
	// mu guards the fields below, and NOTHING ELSE. It used to be held across
	// sessMgr.Create — a full SSH dial and handshake — so one member rebuilding the
	// connection stalled every other operation on the same group for as long as the
	// network took (issue #222). A lock around a network call is the same bug as
	// #218 through #221 in a different place.
	//
	// "Two extensions coming up at once must open ONE connection" is still the rule;
	// it is now expressed by dialing, which a caller can leave.
	key       string
	target    string
	namespace string
	// dialing is the connection currently being established, if any. Callers that
	// find it set wait for it instead of starting a second dial, and wait somewhere
	// their own context can release them.
	dialing atomic.Pointer[groupDial]
	// created is when this group was first resolved. The sweep uses it to leave
	// alone a connection that appeared while the walk was running: the walk's
	// picture of who wants what was taken at the top, and a group that did not exist
	// then exists precisely because somebody asked for it in the meantime.
	created time.Time
	// sessionID is the session the group is served by. A DEAD one stays named
	// here until the next attempt replaces it, so the corpse can be finalized
	// rather than left in the registry; "does this group have a session" is a
	// liveness question, which is what liveSession answers.
	sessionID atomic.Pointer[string]
	// abandoned marks a group that a sweep found nobody naming while its dial was
	// still in flight.
	//
	// THE SWEEP CANNOT CLOSE WHAT DOES NOT EXIST YET. It closes a group by taking the
	// session the group names, and a group mid-dial names none — so it used to delete
	// the group instead, and the dial then completed into a group no map holds and no
	// state names. The connection stayed in the session manager for the life of the
	// process, holding a channel nobody asked for, because a sweep only runs when
	// something happens and there is no walk to run it again.
	//
	// The attempt that opened the connection closes it instead, which is the only
	// place that knows the moment it started existing. Cleared when a new dial claims
	// the group: that claim is an ask, and an ask is what makes a group wanted again.
	abandoned atomic.Bool
}

// hostPlan is one template resolved into what it actually needs: the connection
// its group dials, and the channel this extension runs on that connection.
type hostPlan struct {
	// config builds the group's container — a connection with no channel of its
	// own, since every extension brings its own.
	config  session.Config
	channel string // the channel's name, so a shared session says which extension a shell belongs to
	command string
	args    []string
	shell   bool // the template declares a shell (false = SFTP/forwards only)
	pty     bool
	// local says the channel runs on THIS machine (the built-in loopback profile),
	// which is the only case where this process can look at the program before
	// spawning it. See checkLocalProgram.
	local bool
	rows  int
	cols  int
}

// session returns the session the group is served by, or "" when it has none.
func (g *extGroup) session() string {
	if p := g.sessionID.Load(); p != nil {
		return *p
	}
	return ""
}

// takeSession clears and returns the group's session id.
func (g *extGroup) takeSession() string {
	if p := g.sessionID.Swap(nil); p != nil {
		return *p
	}
	return ""
}

// groupNamed reports whether any state still resolves to this connection.
func (r *Reconciler) groupNamed(key string) bool {
	named := false
	r.states.Range(func(_, v any) bool {
		if v.(*extState).groupOf() == key {
			named = true
			return false
		}
		return true
	})
	return named
}

// groupKey is the identity of the connection an extension is served by: the host
// it dials, and the capability set it was granted. Extensions that agree on both
// are served by one session — the second one adds a channel to a connection that
// already exists rather than dialing the host again.
//
// The capability set is part of the identity rather than merely a property of the
// session because the two travel together: a session enforces one whitelist, so
// two extensions with different whitelists sharing a session would each be able
// to do what the other was allowed. Sharing is therefore exactly coincident with
// "the same calls are permitted", and no extension can reach past its own
// template — which is the whole promise of the layer.
func groupKey(ext *Extension) string {
	// A CHANNEL LIST GROUPS BY ITS DEFAULT CHANNEL'S CONNECTION (issue #331): the group
	// a state names is the one its own instance lives on, and the other channels open
	// their own groups below.
	return strings.TrimSpace(ext.SessionHost()) + "\x00" + restrictionKey(ext.Allow, ext.Paths)
}

// pickGroupKey is the key for one channel's connection: same host, same restriction,
// same connection. Two channels of one template that share a host therefore share a
// session — one dial, two shells — and two that do not are two connections.
func pickGroupKey(plan hostPlan, ext *Extension) string {
	return plan.config.SSHConfig + "\x00" + restrictionKey(ext.Allow, ext.Paths)
}

// restrictionKey renders a whitelist pair as a comparable string. Entries are
// sorted and trimmed first: two templates that list the same tools in a different
// order, or with stray whitespace, describe the same capability set and must land
// on the same connection.
func restrictionKey(allow, paths []string) string {
	var b strings.Builder
	// NIL AND EMPTY ARE DIFFERENT SETS: one is "nobody said" (an unrestricted session) and
	// the other is "nothing allowed". They render identically through writeSet, so the
	// distinction is written here — otherwise two extensions with opposite gates would be
	// pooled onto one connection.
	if allow == nil {
		b.WriteByte('-')
	}
	writeSet(&b, allow)
	b.WriteByte('\x01')
	writeSet(&b, paths)
	return b.String()
}

// sortedKeys returns a map's keys in order, so a rendering that walks them is
// deterministic (two runs of one template must produce one argv, and a
// fingerprint over it must not depend on map iteration order).
func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func writeSet(b *strings.Builder, list []string) {
	sorted := make([]string, 0, len(list))
	for _, s := range list {
		sorted = append(sorted, strings.TrimSpace(s))
	}
	sort.Strings(sorted)
	for _, s := range sorted {
		b.WriteString(s)
		b.WriteByte('\x00')
	}
}

// group returns the group a key names, creating it on first sight. Its target and
// namespace come from the extension that created it, which the key already fixes:
// members of a group dial the same profile under the same namespace.
func (r *Reconciler) group(key string, ext *Extension) *extGroup {
	if v, ok := r.groups.Load(key); ok {
		return v.(*extGroup)
	}
	g := &extGroup{key: key, target: ext.Target, namespace: ns.ForExtensions(ext.Target), created: time.Now()}
	actual, _ := r.groups.LoadOrStore(key, g)
	return actual.(*extGroup)
}

// groupFor returns the group an extension's state names, or nil when it has none
// (a parked extension, or one whose template no longer loads).
func (r *Reconciler) groupFor(st *extState) *extGroup {
	key := st.groupOf()
	if key == "" {
		return nil
	}
	if v, ok := r.groups.Load(key); ok {
		return v.(*extGroup)
	}
	return nil
}

func (r *Reconciler) groupList() []*extGroup {
	var out []*extGroup
	r.groups.Range(func(_, v any) bool {
		out = append(out, v.(*extGroup))
		return true
	})
	return out
}

// ensureGroupSession returns the connection the group is served by: the one it
// already has when that is still running, a new one otherwise.
// groupDial is one in-flight connection attempt. Its done channel is closed when
// the attempt finishes, and the outcome is read from sess/err afterwards.
type groupDial struct {
	done chan struct{}
	sess *session.Session
	err  error
}

func (r *Reconciler) ensureGroupSession(ctx context.Context, g *extGroup, base session.Config) (*session.Session, error) {
	// SINGLE-FLIGHT BY COMPARE-AND-SWAP, WITH THE DIAL OUTSIDE IT.
	//
	// Two fields and no transaction between them, so the group needs no lock: `dialing`
	// names the attempt in flight (CAS nil -> mine is what decides who dials), and
	// `sessionID` names the connection. The slow half — finalising the dead session and
	// dialling a new one — is a network wait and happens after both are settled, which
	// is the rule the previous lock existed to honour (issue #222).
	var d *groupDial
	for {
		if sess := r.liveSession(g.session()); sess != nil {
			return sess, nil
		}
		if d := g.dialing.Load(); d != nil {
			// Somebody else is already opening this group's connection. Wait for THEIR
			// result, in a place this caller's context can end the wait.
			select {
			case <-d.done:
				return d.sess, d.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		d = &groupDial{done: make(chan struct{})}
		if g.dialing.CompareAndSwap(nil, d) {
			// A NEW CLAIM IS AN ASK, and an ask is what makes a group wanted. A sweep
			// that ran against an earlier dial marked this group abandoned because
			// nothing named it THEN; that judgement is about a connection that never
			// came up, and a caller is waiting for this one now.
			g.abandoned.Store(false)
			deadID := g.takeSession()
			if deadID == "" {
				break
			}
			// The previous session is DEAD and has served its purpose — it held the
			// failure's output for anyone watching — and the group is about to be
			// served by a new one. Finalizing it here keeps a failing group from
			// leaving one dead connection per attempt behind.
			_ = r.sessMgr.Delete(deadID)
			break
		}
		// Lost the race: another goroutine claimed the attempt between the load and
		// the swap. Loop once more; its `dialing` is now visible and we wait for it.
	}
	// THE SLOW HALF: a full SSH dial and handshake, with no lock to hold and none taken.
	cfg := base
	cfg.Ctx = ctx
	sess, err := r.sessMgr.Create(cfg)

	// PUBLISH BEFORE CLEARING THE ATTEMPT, in this order: a waiter parked on d.done
	// reads d.sess/d.err after the close, and a caller arriving after the clear finds
	// the new session in sessionID. Clearing first would open a window in which
	// neither is true and the group would dial a second connection for one request.
	if err == nil {
		g.sessionID.Store(&sess.ID)
		// THE SWEEP MAY HAVE PASSED WHILE THIS DIAL WAS IN FLIGHT. It marked the
		// group rather than deleting it — see abandoned — so the connection this
		// attempt just made is closed here, before it can be handed to anyone. The
		// error is not a fault: `fail` reads the stop that caused it and records
		// nothing, so the card a person just paused stays paused and grey.
		if g.abandoned.Swap(false) {
			r.sessMgr.Terminate(sess.ID, true, 0)
			_ = r.sessMgr.Delete(sess.ID)
			g.sessionID.Store(nil)
			sess, err = nil, errGroupAbandoned
		}
	}
	d.sess, d.err = sess, err
	close(d.done) // broadcast: every waiter re-reads the outcome
	g.dialing.Store(nil)

	if err != nil {
		return nil, err
	}
	slog.Debug("extension session up", "group", g.key, "target", g.target, "session_id", sess.ID)
	return sess, nil
}

// liveSession returns a session that is still running. DEAD sessions stay in the
// registry (their output stays readable), so presence is not liveness.
func (r *Reconciler) liveSession(id string) *session.Session {
	if id == "" || r.sessMgr == nil {
		return nil
	}
	sess := r.sessMgr.Get(id)
	if sess == nil || sess.Info().Status != api.SessionRunning {
		return nil
	}
	return sess
}

// attachedSession returns the running session this extension is attached to, or
// nil when the connection it was served by is gone or it is not attached yet.
func (r *Reconciler) attachedSession(st *extState) *session.Session {
	return r.liveSession(st.sessionOf())
}

// ensureMemberShell returns the extension's own channel in the session, opening
// one when it has none. A template that declares no shell (a read-only file
// window) is served by the connection alone and reports no channel; one whose
// channel is still running keeps it, so a retry after a tunnel failure does not
// restart the process.
func (r *Reconciler) ensureMemberShell(plan hostPlan, st *extState, sess *session.Session, channelName string) (string, error) {
	if !plan.shell {
		return "", nil
	}
	// WHICH SHELL IS ALREADY THIS CHANNEL'S. The default channel keeps the v1
	// bookkeeping (st.shellOf); the others are looked up by name, so a retry after a
	// tunnel failure reuses the worker it started instead of forking a second one
	// (issue #331).
	// A NAMED CHANNEL LOOKS ITS SHELL UP BY NAME AND NOTHING ELSE. Falling back to the
	// default channel's shell here made the two one process: the second channel found
	// the first one's shell "already running" and never forked its own, so a template
	// declaring an endpoint and a worker ran the endpoint twice.
	existing := st.shellOf()
	if channelName != "" {
		existing = st.sideShell(channelName)
	}
	// A CHANNEL THAT EXITED STILL OWNS ITS LABEL (#322). It is kept, with its output, so
	// that the handle the caller was given can still be drained — which is right until the
	// resident needs to start again, because a resident's label is FIXED. Without this the
	// replacement failed to start with "label already in use" and `open ext <name>` could
	// never recover a resident whose process had died.
	if previous := sess.GetChildShell(existing); previous != nil {
		if previous.Info().Status == api.SessionRunning {
			return previous.ID, nil
		}
		// Archiving keeps the transcript reachable by id; it only frees the label. A
		// channel another caller already removed is not an error: the label is free either
		// way.
		_, _ = r.sessMgr.ArchiveChildShell(previous.ID)
	}
	shell, err := sess.CreateChildShell(plan.command, plan.args, plan.pty, plan.rows, plan.cols, plan.channel)
	if err != nil {
		return "", err
	}

	if err := r.waitForStart(sess, shell); err != nil {
		return "", err
	}
	return shell.ID, nil
}

// waitForStart is the grace every channel gets, whoever forked it: the reconciler's
// own path and a caller's on-demand ask share one implementation, because they are
// asking the same question and a second copy is a second answer.
//
// A process that cannot start says so immediately, and waiting a beat turns "the
// extension is unavailable" from a bare fact into the actual error line. The window
// can also close in the same instant the process ends, and a slow starter that dies
// on its own schedule would otherwise be reported as up for one pass and as a
// mystery afterwards — one more look is what keeps "started" honest.
func (r *Reconciler) waitForStart(sess *session.Session, shell *session.ChildShell) error {
	select {
	case <-shell.Done():
		return r.memberExit(sess, shell, "process exited during startup")
	case <-time.After(r.probeGrace):
	}
	// TWO READS, BOTH OF THE PROCESS RATHER THAN OF A CLOCK. The channel's own
	// transport is asked first (Alive), because the session's published status is a
	// belief that the exit watcher updates — a process that died in the last few
	// milliseconds is gone whether or not anything has written that down yet.
	if liveShell(sess, shell.ID) == nil || !shell.Alive() {
		return r.memberExit(sess, shell, "process exited during startup")
	}
	return nil
}

// checkLocalProgram refuses a channel whose program is not on this machine.
//
// IT IS A FACT, NOT A RACE. The grace above is how long a started process gets to
// prove it can stay alive, and every profile of that answer is a bet on the
// machine: a pipe-mode channel runs through a shell (`sh -c "<program> <args>"`),
// so a program that does not exist still takes as long as the shell takes to start,
// and on a loaded box that is longer than the grace. The extension then answered
// `available` with a handle to a process that had already died — the exact reply
// dogfood on #183 was about — and it did so once every five runs while the test suite
// was competing with a browser, a game and an editor. Whether a program exists is
// readable before anything is spawned, so it is read there.
//
// ONLY A BARE NAME, AND ONLY HERE. A command with a path separator is a path the
// shell resolves by its own rules (an msys `/usr/bin` is not a path this process can
// see on Windows), and a channel on another host is that host's business — for both,
// the grace is all there is, and saying nothing beats guessing wrong.
func checkLocalProgram(plan hostPlan) error {
	if !plan.local || !plan.shell || plan.command == "" {
		return nil
	}
	// IN-PROCESS COMMANDS ARE NOT PROGRAMS. The loopback server answers a few names
	// itself, and a url channel runs mcpbridge.BuiltinCommand: a function in this
	// process, on no PATH anywhere, and present exactly as long as the binary is. The
	// list is one name long; if it ever grows, it grows here.
	if plan.command == mcpbridge.BuiltinCommand {
		return nil
	}
	if strings.ContainsAny(plan.command, `/\`) {
		return nil
	}
	if _, err := exec.LookPath(plan.command); err != nil {
		return fmt.Errorf("no such program: %q is not on this machine's PATH, so the channel would have "+
			"nothing to run — the template's command has to name a program that exists where the channel runs", plan.command)
	}
	return nil
}

// memberExit closes a channel whose process ended before the extension could use
// it and returns the failure to record: what the process printed, which is the
// part that tells an author what to fix. The channel is closed rather than left
// behind because a failing extension retries, and one dead tab per attempt is how
// a shared session fills up with corpses.
func (r *Reconciler) memberExit(sess *session.Session, shell *session.ChildShell, fallback string) error {
	reason := exitReason(r.msgMgr, r.sessMgr, shell)
	_ = sess.CloseChildShell(shell.ID)
	if reason == "" {
		return errors.New(fallback)
	}
	return errors.New(reason)
}

// channelEndReason describes a channel that ended after the extension was up. The
// exit line is read from the channel itself — a shell that has exited keeps its
// transcript for exactly this kind of read — so a process that dies later is
// reported as informatively as one that dies during startup.
func (r *Reconciler) channelEndReason(sess *session.Session, st *extState) string {
	if sess != nil {
		if shell := sess.GetChildShell(st.shellOf()); shell != nil {
			if reason := exitReason(r.msgMgr, r.sessMgr, shell); reason != "" {
				return reason
			}
		}
	}
	return "the extension's process is no longer running"
}

// liveShell returns the extension's channel when it is still a running channel: a
// shell id that no longer resolves in this session, or one whose process has
// ended, is not a handle the extension can be driven through.
func liveShell(sess *session.Session, shellID string) *session.ChildShell {
	if sess == nil || shellID == "" {
		return nil
	}
	shell := sess.GetChildShell(shellID)
	if shell == nil || shell.Info().Status != api.SessionRunning {
		return nil
	}
	return shell
}

// detach closes what this extension holds on its group's session — its own
// channel and its tunnels — and forgets the handles. The session itself is left
// alone: it belongs to the group, another member may be using it, and one nobody
// is using is closed by the walk when the group loses its last member.
func (r *Reconciler) detach(st *extState) {
	runs := st.sideRunsSnapshot()
	sid, shellID, forwards := st.takeAttachment()
	if shellID != "" {
		if sess := r.sessMgr.Get(sid); sess != nil {
			_ = sess.CloseChildShell(shellID)
		}
	}
	// THE OTHER CHANNELS GO WITH IT (issue #331). They are this extension's processes
	// on this extension's connections; leaving them behind would keep a stopped
	// template running until its host noticed.
	for _, run := range runs {
		if run.shellID == "" {
			continue
		}
		if sess := r.sessMgr.Get(run.sessionID); sess != nil {
			_ = sess.CloseChildShell(run.shellID)
		}
	}
	r.closeForwards(forwards)
}

// closeForwards releases tunnels that a detach or a teardown is taking away.
func (r *Reconciler) closeForwards(forwards []ForwardStatus) {
	if r.forwardMgr == nil {
		return
	}
	for _, fw := range forwards {
		if fw.ForwardID != "" {
			r.forwardMgr.Close(fw.ForwardID)
		}
	}
}

// closeGroup closes the connection a group keeps and forgets it: the teardown for
// "nothing is served by this any more". The session is finalized rather than left
// DEAD — it is infrastructure, not a transcript anyone asked for, and a hidden
// dead session only accumulates on disk while the next member dials a fresh one.
func (r *Reconciler) closeGroup(g *extGroup) {
	sid := g.takeSession()
	if sid == "" || r.sessMgr == nil {
		return
	}
	r.sessMgr.Terminate(sid, true, 0)
	_ = r.sessMgr.Delete(sid)
}

// onSessionDead is the DEAD subscription. A session that dies on its own — the
// transport dropped, the far end went away — takes every extension it was serving
// with it, and the reason is recorded so each status explains the drop instead of
// merely showing it.
func (r *Reconciler) onSessionDead(sessionID string) { r.sessionGone(sessionID) }

// sessionGone drops every extension that a connection was serving, recording why.
//
// ONE BODY, TWO CALLERS: the DEAD hook (onSessionDead) is the push, and reapEnded is
// the read that catches a session which was already dead when the state learned of
// it — the hook runs once, at the transition, and a state whose instance was
// recorded after that moment kept saying `available` and naming a session that no
// longer exists. `open ext` then handed the dead handles out again.
func (r *Reconciler) sessionGone(sessionID string) {
	var states []*extState
	r.states.Range(func(_, v any) bool {
		states = append(states, v.(*extState))
		return true
	})

	reason := "session ended"
	if sess := r.sessMgr.Get(sessionID); sess != nil {
		if info := sess.Info(); info.ExitCode != nil {
			reason = fmt.Sprintf("process exited with code %d", *info.ExitCode)
		}
	}
	for _, st := range states {
		// THE INSTANCES GO WITH THE CONNECTION, AND THEY SAY SO. They are channels
		// in it, so a handle to one of them is a handle to nothing — and an
		// on-demand extension has no attachment of its own for detachFrom to find,
		// so dropping the instances is the ONLY news this hook has for it. Leaving
		// the drop silent sent it to `idle` with no reason and no failure: the
		// caller's handle answered "not found", and the panel showed a healthy
		// on-demand card for a connection that had died.
		dropped := st.dropInstancesOnSession(sessionID)
		if !st.detachFrom(sessionID) && len(dropped) == 0 {
			// Not one of this session's extensions: the hook fans out to every
			// state, and only the ones attached have anything to say about it.
			continue
		}
		for _, shellID := range dropped {
			st.recordClosed(sessionID, shellID, reason)
		}
		r.fail(st, "session", reason)
	}
	// The group keeps the dead session's id rather than clearing it: the next
	// attempt replaces the corpse with a live connection, and resolving "does this
	// group have a session" is a liveness question everywhere else.
}
