package extensions

import (
	"context"
	"errors"
	"fmt"
	"github.com/open-mcp-ai/termcp/internal/clock"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/internal/sshclient"
)

// reapEnded drops the channels whose process is gone, and says so.
//
// THIS IS A PULL, NOT A PUSH (issue #183). No walk ticks behind the reconciler
// any more, so a channel whose process exited is noticed by whoever asks about it
// next — which is the caller that was about to drive it. Nothing is lost by the
// delay: a caller reading the status gets the truth, and a caller reading the
// channel gets the exit reason from the read itself. The alternative was a
// goroutine polling every extension every five seconds to keep a line in a
// listing fresh.
func (r *Reconciler) reapEnded(name string, st *extState) {
	d := st.load()
	sess := r.attachedSession(st)
	if sess == nil {
		// THE CONNECTION IT NAMES IS GONE. The DEAD hook (onSessionDead) is the push,
		// and it fires once at the transition: a state whose instance was recorded
		// after it — or one whose session was restored from disk already dead — sat
		// here saying `available` over a session that no longer runs, handing out
		// handles to nothing (`liveness.alive:false` beside `session_status:running`).
		// The read that finds the gap closes it, the same as the shell check below.
		if id := st.sessionOf(); id != "" {
			r.sessionGone(id) // records the drop and notifies; nothing else to say here
		}
		return
	}
	changed := false
	// THE EXTENSION'S OWN CHANNEL IS TESTED FOR EVERY TEMPLATE, and a read that finds it
	// gone asks the walk to look. This function used to return immediately unless the
	// template was lazy and held on-demand instances, so the channel the RECONCILER brought
	// up — a resident template, or one that declares a forward — was never tested at all.
	// After its process died the row kept saying `available` for as long as the daemon ran,
	// while the very same reply carried `alive: false`: the word is remembered, the
	// liveness is measured, and nothing made them meet.
	//
	// THE READ ASKS, IT DOES NOT RETIRE. Archiving the channel, keeping the labels straight
	// and bringing up a replacement is the walk's job, and a reader doing it by hand left
	// the state in a shape the recovery path could not use (a dead process still owning its
	// label, or a snapshot erased by a hand-rolled close). Same shape as the unreconciled
	// template above: the read that finds the gap is the read that closes it.
	if shellID := d.shellID; shellID != "" && liveShell(sess, shellID) == nil {
		r.syncNamed(name)
	}
	empty, lazy := len(d.extra) == 0, d.lazy
	if empty || !lazy {
		if changed {
			r.settle(name, st)
			r.notifyChange(name)
		}
		return
	}
	for _, shellID := range st.extraShells() {
		if shellID == "" || liveShell(sess, shellID) != nil {
			// A template with no shell (a read-only file window) is served by the
			// connection itself, so its instance has no channel to test and no
			// process to outlive. Its liveness is the session's, which is the hook's
			// news — not this loop's.
			continue
		}
		reason := r.instanceEndReason(sess, shellID)
		if !st.retireExtra(sessIDOf(sess), shellID, reason) {
			continue
		}
		slog.Debug("extension instance ended", "name", name, "shell_id", shellID, "reason", reason)
		changed = true
	}
	if changed {
		r.settle(name, st)
		r.notifyChange(name)
	}
}

// Acquire is how a caller asks for an instance of an on-demand extension: it
// reuses one that has been silent long enough to be nobody's, or brings up a new
// one, and returns the handles (issue #183). It is the whole of `open ext <name>`.
//
// THREE BRANCHES, and they are the caller's rule verbatim:
//
//	one of the instances has been silent for the whole idle window
//
// t                            -> nobody is using it; take it
//
//	there is no instance at all   -> bring one up
//	they were all used recently   -> bring up another one
//
// A template that declares a forward is not on demand and has exactly one
// instance, so its callers all get that one; the reconciler owns its lifecycle
// and there is nothing to choose between.
//
// The wait bounds how long the caller waits for a DIAL, not whether it gets an
// instance: a host that is slow to answer returns `probing` with what to poll
// rather than a failure the caller would have to guess was not one.
func (r *Reconciler) Acquire(name string, wait time.Duration) (Status, error) {
	return r.AcquireTarget(name, "", wait)
}

// AcquireTarget brings up an instance on a specific host of an extension. An
// empty target is accepted only when the extension declares exactly one host.
func (r *Reconciler) AcquireTarget(name, target string, wait time.Duration) (Status, error) {
	ext, err := r.store.Load(name)
	if err != nil {
		return Status{}, err
	}
	tDecl, ok := ext.TargetFor(target)
	if !ok {
		targets := ext.EffectiveTargets()
		if len(targets) > 1 && strings.TrimSpace(target) == "" {
			names := make([]string, 0, len(targets))
			for _, t := range targets {
				names = append(names, t.Host)
			}
			return Status{}, fmt.Errorf("extension %q declares multiple targets (%s): specify target", name, strings.Join(names, ", "))
		}
		if strings.TrimSpace(target) != "" {
			return Status{}, fmt.Errorf("extension %q has no target %q", name, target)
		}
		return Status{}, fmt.Errorf("extension %q has no targets configured", name)
	}
	targetHost := tDecl.Host
	view := forTarget(ext, targetHost)
	// The status is still read first: "not found" and "disabled" are different news, and a
	// template that does not validate is reported through its own status rather than as a
	// missing extension.
	if _, ok := r.Status(name); !ok {
		return Status{}, fmt.Errorf("extension %q not found", name)
	}
	// A DISABLED EXTENSION IS REFUSED, NOT ANSWERED WITH A STATUS.
	//
	// It used to `return st, nil` — a SUCCESS carrying status=disabled and no handle — and
	// that is the one reply shape a caller cannot act on: 200 says something happened, so
	// the reader looks for the handle it did not get, guesses it is in the notes, and spends
	// turns finding out that the extension is parked. Enabling an extension is a PERSON's
	// action (it changes the file, so it survives a restart), and a model can only relay it
	// if the reply says so in words. Same sentence as Retry's, because it is the same fact.
	if !ext.IsEnabled() {
		return Status{}, ErrDisabled
	}
	limit, err := ext.IdleTimeoutDuration()
	if err != nil {
		return Status{}, err
	}
	state := r.stateFor(name, targetHost)
	// AN ASK UNDOES A STOP. Stop is a pause, not a second switch: a caller that
	// wants this extension now outranks the person's "not right now", and leaving
	// the flag set would make the next walk put it straight back down after this
	// call had already handed out a handle.
	state.clearStopped()
	if !view.Lazy() {
		state.want()
		r.retryTargetNow(name, targetHost)
		return r.awaitTarget(name, targetHost, wait)
	}

	state.want()
	state.setIdleLimit(limit)
	sid, shellID, _, _, err := r.bringUp(context.Background(), &view, state, true)
	if err != nil {
		// A FAILED BRING-UP HANDS OUT NO HANDLE. The refusal is a status, not an error —
		// the caller reads why out of failures[] — but the handle fields are cleared:
		// returning the remembered status as it stood named the LAST instance this
		// extension had, over a call that had just failed to build one, so `open ext`
		// answered success with an address to something already gone.
		got, _ := r.TargetStatus(name, targetHost)
		got.SessionID, got.ShellID = "", ""
		return got, nil
	}
	return r.instanceStatusFor(name, targetHost, sid, shellID), nil
}

// closeInstances closes every instance of an on-demand extension, recording why.
// It is what an edit and a delete have in common: the processes that were running
// no longer match what the template says, so they go, and the handles that named
// them answer with the reason.
func (r *Reconciler) closeInstances(st *extState, keepFP, reason string) {
	sess := r.sessionOfRecord(st)
	for _, stale := range st.extraShellsNotBuiltFrom(keepFP) {
		if st.dropExtra(stale) {
			if sess != nil {
				_ = sess.CloseChildShell(stale)
			}
			st.recordClosed(sessIDOf(sess), stale, reason)
		}
	}
}

// sessionOfRecord returns the session object this extension names, live or not.
// Closing a channel is about the channel, not about the connection's health: a
// session that has gone DEAD still holds the shells that were in it, and a label
// held by a channel nobody closed is a label the next instance cannot have.
func (r *Reconciler) sessionOfRecord(st *extState) *session.Session {
	if id := st.sessionOf(); id != "" && r.sessMgr != nil {
		return r.sessMgr.Get(id)
	}
	return nil
}

// instanceEndReason reads why a channel ended, for the failure a caller sees. It
// is channelEndReason for a shell id the extension no longer reports as its own.
func (r *Reconciler) instanceEndReason(sess *session.Session, shellID string) string {
	if sess != nil {
		if shell := sess.GetChildShell(shellID); shell != nil {
			if reason := exitReason(r.msgMgr, r.sessMgr, shell); reason != "" {
				return reason
			}
		}
	}
	return "the instance's process is no longer running"
}

// errStoppedWhileStarting is a bringUp answer, not a failure: a person pressed
// Stop while the attempt was in flight, so there is nothing to hand out.
var errStoppedWhileStarting = errors.New("the extension was stopped while it was starting")

// errGroupAbandoned is the same answer one layer down: the connection came up, but a
// sweep had already found that nothing names the group it belongs to, so it was closed
// on the spot rather than handed out. Like errStoppedWhileStarting it is not a fault.
var errGroupAbandoned = errors.New("the connection came up after nothing named it any more")

// settlePause undoes an attempt that a Stop overtook.
//
// STOP AND A PROBE RACE, AND THE PROBE IS THE SLOWER ONE. Pressing Stop closes what
// is running and marks the state idle; a dial that started a moment earlier finishes
// afterwards and used to mark the same state available — leaving the card saying
// "running" over a pause the person had just set, with a channel nobody asked for.
// The status word is how the reader knows what the button will do, so the older
// attempt must yield: it closes what it built and leaves the state where the person
// put it.
func (r *Reconciler) settlePause(st *extState) bool {
	if !st.isStopped() {
		return false
	}
	st.leaveGroup()
	r.closeInstances(st, "", "stopped by a person")
	r.detach(st)
	st.mark(StatusIdle)
	// The connection this attempt dialled belongs to nobody now: the state that
	// registered it just left the group, so the group is unnamed and goes with it.
	r.closeUnnamedGroups()
	r.notifyChange(st.name())
	return true
}

// bringUp is the only way an extension is brought to available: resolve the
// template, make sure the connection exists, open the channel it needs, and record
// what happened.
//
// FRESH ASKS FOR A NEW CHANNEL RATHER THAN THE EXTENSION'S OWN (issue #183). An
// on-demand caller gets a process nobody else is driving; the reconciler's own
// extension reuses the channel it already has, so a retry after a tunnel failure
// does not restart the process. Everything else — the resolve, the dial, the
// failure stages, the budget, the status — is the same work, which is why it is one
// function: two copies of it is how the two paths start disagreeing about what
// "dial failed" means.
func (r *Reconciler) bringUp(ctx context.Context, ext *Extension, st *extState, fresh bool) (sessionID, shellID, label, stage string, err error) {
	name := st.name()
	plan, err := r.resolve(ext)
	if err != nil {
		// The stage is the diagnosis: a template that does not resolve is fixed by
		// editing it, not by waiting, so the budget is spent rather than climbed.
		r.failForGood(st, "target", err.Error())
		return "", "", "", "target", err
	}
	// A PROGRAM THAT IS NOT THERE IS ANSWERED BEFORE A CONNECTION IS DIALED. Whether
	// it exists is a fact about the machine the channel runs on; the grace that would
	// otherwise carry the answer is a bet on how fast that machine starts a shell.
	if perr := checkLocalProgram(plan); perr != nil {
		r.failForGood(st, "start", perr.Error())
		return "", "", "", "start", perr
	}
	g := r.groupFor(st)
	if g == nil {
		// Nothing has registered this extension's group yet: the first ask can arrive
		// before the first sync.
		g = r.group(groupKey(ext), ext)
	}
	sess, err := r.ensureGroupSession(ctx, g, plan.config)
	if err != nil {
		reason := sshclient.DescribeDialError(err)
		r.fail(st, "dial", reason)
		return "", "", "", "dial", errors.New(reason)
	}

	if fresh {
		label = ""
		if plan.shell {
			label = st.nextLabel(ext)
			shell, cerr := sess.CreateChildShell(plan.command, plan.args, plan.pty, plan.rows, plan.cols, label)
			if cerr != nil {
				r.fail(st, "start", cerr.Error())
				return "", "", "", "start", cerr
			}
			shellID = shell.ID
			// A FRESH CHANNEL GETS THE SAME GRACE THE RECONCILER'S OWN DOES.
			//
			// This branch used to mark the extension available the instant the fork
			// returned, so a template whose program does not exist answered
			// `available` with a handle to a process that had already exited — and the
			// caller found out on the next read, or, worse, sent its first JSON-RPC
			// frame into an empty stream. `--command nosuchprogram` is a typo a reader
			// makes on the first day (dogfood on #183).
			if serr := r.waitForStart(sess, shell); serr != nil {
				r.fail(st, "start", serr.Error())
				st.recordClosed(sess.ID, shellID, serr.Error())
				return "", "", "", "start", serr
			}
		}
		// A template with no shell is served by the connection alone: a read-only file
		// window has no channel to hand out, and its instance is the session.
		st.addExtra(sess.ID, shellID, label, fingerprint(ext))
		// THE OTHER CHANNELS COME UP HERE TOO (issue #331). This branch returns, so
		// putting them below would leave a resident template with its first channel
		// running and the rest declared but never opened — a listing that quietly
		// disagrees with the file.
		if cerr := r.ensureSideChannels(ctx, ext, st); cerr != nil {
			r.fail(st, "start", cerr.Error())
			return sess.ID, shellID, "", "start", cerr
		}
		r.armIdle(name, st)
		if r.settlePause(st) {
			return "", "", "", "stopped", errStoppedWhileStarting
		}
		st.mark(StatusAvailable)
		st.resetRetryBudget()
		r.notifyChange(name)
		slog.Debug("extension instance up", "name", name, "session_id", sess.ID, "shell_id", shellID)
		return sess.ID, shellID, label, "", nil
	}

	shellID, err = r.ensureMemberShell(plan, st, sess, "")
	if err != nil {
		// The connection is up and shared; only this extension's process failed to
		// start, so the retry is a channel open rather than a redial.
		r.fail(st, "start", err.Error())
		return "", "", "", "start", err
	}
	st.attach(sess.ID, shellID)
	// A fresh instance starts with a fresh clock, or the first sync after it came up
	// reads the moment of the ASK as its last use and reaps it early.
	st.touch()

	if err := r.ensureForwards(ctx, ext, st); err != nil {
		// The session is up and usable; only the tunnel is missing, so the retry
		// targets the forward alone instead of tearing the connection down.
		r.fail(st, "forward", err.Error())
		return sess.ID, shellID, "", "forward", err
	}
	// THE TEMPLATE'S OTHER CHANNELS (issue #331). Each is opened once per session —
	// not once per caller — on the connection its own host names, so a card can hold an
	// endpoint on the loopback connection and a worker on the far host at the same time.
	// A channel that fails is recorded and named; the rest stay up, because they were
	// never one process.
	if err := r.ensureSideChannels(ctx, ext, st); err != nil {
		r.fail(st, "start", err.Error())
		return sess.ID, shellID, "", "start", err
	}
	if err := r.ensureExposes(ext, st); err != nil {
		r.fail(st, "expose", err.Error())
		return sess.ID, shellID, "", "expose", err
	}
	// THE EXTENSION IS UP; A TUNNEL ON ANOTHER HOST MAY NOT BE (issue #330). The status
	// says available — the endpoint or the channel answers — while the failure stays in
	// `failures[]` naming the tunnel and its via host. Reporting the whole extension as
	// down would take away a capability that works, which is the isolation this field
	// exists for.
	//
	// THE BUDGET IS NOT RESET IN THAT CASE. Resetting it here would restart the ladder
	// on every walk — the extension is "up", so every walk reaches this line — and an
	// unreachable via host would then be dialled at the first backoff step for ever.
	tunnelsDown := st.tunnelFailures() > 0
	if tunnelsDown {
		if wait, ok := st.scheduleBackoff(); ok {
			r.armRetry(st, wait)
		}
	} else {
		// Proven up: the budget is whole again, so a later failure starts the ladder over
		// rather than resuming a count from before the extension was working.
		st.resetRetryBudget()
	}
	if r.settlePause(st) {
		return "", "", "", "stopped", errStoppedWhileStarting
	}
	st.mark(StatusAvailable)
	slog.Debug("extension available", "name", name, "session_id", sess.ID, "shell_id", shellID)
	r.notifyChange(name)
	return sess.ID, shellID, "", "", nil
}

// nextLabel names an instance's channel. The label has to be unique inside the
// session (#188 refuses a duplicate), and it is what a human reading `ls <session>`
// sees, so the first instance keeps the extension's own name and the rest count up
// from there. The counter never goes back, for the reason it exists.
func (st *extState) nextLabel(ext *Extension) string {
	n := 0
	st.update(func(d *extStateData) {
		d.labels++
		n = d.labels
	})
	if n == 1 {
		return ext.Name
	}
	return fmt.Sprintf("%s#%d", ext.Name, n)
}

// instanceStatus renders a status for the instance just handed out: the
// extension's own state with THIS caller's handles on it, which is what the
// reply needs and what `Status` alone cannot say when there is more than one.
func (r *Reconciler) instanceStatusFor(name, target, sessionID, shellID string) Status {
	got, _ := r.TargetStatus(name, target)
	got.SessionID, got.ShellID = sessionID, shellID
	return got
}

// await polls until the extension has an answer: up, or down with a reason. Used
// by the resident path, where the walk owns the dial.
func (r *Reconciler) await(name string, wait time.Duration) (Status, error) {
	return r.awaitTarget(name, "", wait)
}

// awaitTarget is await for one host of an extension.
func (r *Reconciler) awaitTarget(name, target string, wait time.Duration) (Status, error) {
	deadline := time.Now().Add(wait)
	for {
		got, ok := r.TargetStatus(name, target)
		if !ok {
			return Status{}, fmt.Errorf("extension %q not found", name)
		}
		switch got.Status {
		case StatusAvailable, StatusDisabled:
			return got, nil
		case StatusUnavailable:
			// Down WITH a reason is an answer; down without one is still the first
			// attempt. The distinction is what the caller does next: report the
			// failure, or keep waiting.
			if len(got.Failures) > 0 {
				return got, nil
			}
		}
		if time.Now().After(deadline) {
			return got, nil
		}
		time.Sleep(acquirePoll)
	}
}

// acquirePoll is how often Acquire re-reads the status. The walk itself runs on
// the loop interval; this only decides how quickly the answer is noticed, and a
// dial to a healthy host answers in tens of milliseconds.
const acquirePoll = 25 * time.Millisecond

// sweepInstances is the walk's whole job for an on-demand extension: check that
// the channels it handed out are still there, close the ones whose silence has run
// out, and say what the extension is holding (issue #183).
//
// It never opens anything. An instance exists because a caller asked for one, and
// the only thing that can happen to it here is that it ends — because its process
// died, or because nobody has touched it for the whole idle window.
func (r *Reconciler) sweepInstances(name string, ext *Extension, st *extState, limit time.Duration) {
	// THE CHANNELS THAT ENDED ARE DROPPED, NOT REOPENED. That is the difference
	// between an extension's own channel — infrastructure the reconciler repairs —
	// and a caller's instance, which is a lease it lets lapse. The body is
	// reapEnded's: a status read does the same thing, and one of them having a
	// special case the other lacks is how a listing starts lying.
	r.reapEnded(name, st)
	if r.reapDue(name, st, limit) > 0 {
		r.notifyChange(name)
	}
	r.settle(name, st)
}

// reapDue closes the channels whose silence has run out and reports how many it
// closed. Both the timer and the walk call it: the timer because the window is a
// promise, the walk because a promise kept only by a timer is one missed callback
// away from a process nobody will ever close.
func (r *Reconciler) reapDue(name string, st *extState, limit time.Duration) int {
	// A WATCHED EXTENSION IS IN USE even though nobody has asked it anything (SetWatched).
	// This is the one seam the timer and the walk both pass through, so the rule cannot
	// hold on one road and not the other.
	if fn := r.watched.Load(); fn != nil && (*fn)(name) {
		return 0
	}
	reason := "idle for " + limit.Round(time.Second).String() + " with nothing asked of it"
	// dueExtras records the close with the removal (see its comment): by the time
	// this returns, the instance is gone AND the reason is readable.
	due := st.dueExtras(limit, reason)
	if len(due) == 0 {
		return 0
	}
	sess := r.sessionOfRecord(st)
	for _, shellID := range due {
		if sess != nil {
			_ = sess.CloseChildShell(shellID)
		}
		slog.Info("extension instance idled out", "name", name, "shell_id", shellID)
	}
	return len(due)
}

// armIdle points the extension's timer at its earliest silence deadline. Called
// wherever a channel is opened, renewed or dropped, because those are the only
// moments the answer changes.
func (r *Reconciler) armIdle(name string, st *extState) {
	// NOTHING HERE IS CAPTURED ACROSS A RETRY. extState.update re-runs this closure when
	// another goroutine changes the state underneath it, so a value declared outside it
	// (the deadline, the context) would be written a second time while the timer the first
	// run already started is reading it — a data race the race detector reported on CI
	// (instances.go:439 vs :441), and a real one: the timer can fire while the re-arm is
	// in flight.
	//
	// attempt is the timer this CALL created and could not publish, because its CAS lost.
	// Only this goroutine touches it (update retries in this frame), so it needs no
	// atomic; stopping it at the top of the next run is what keeps a lost attempt from
	// firing later against state somebody else owns.
	var attempt *time.Timer
	st.update(func(d *extStateData) {
		if attempt != nil {
			attempt.Stop()
			attempt = nil
		}
		if d.timer != nil {
			d.timer.Stop()
			d.timer = nil
		}
		limit := d.idleLimit
		if limit <= 0 || len(d.extra) == 0 {
			return
		}
		var next time.Time
		for _, ex := range d.extra {
			if when := ex.lastUse.Add(limit); next.IsZero() || when.Before(next) {
				next = when
			}
		}
		if next.IsZero() {
			return
		}
		ctx := d.ctx
		attempt = time.AfterFunc(time.Until(next), func() {
			if ctx != nil && ctx.Err() != nil {
				return
			}
			r.idleFired(name, st.host())
		})
		d.timer = attempt
	})
}

// stopIdle disarms the timer for a state that is going away.
func (st *extState) stopIdle() {
	st.update(func(d *extStateData) {
		if d.timer != nil {
			d.timer.Stop()
			d.timer = nil
		}
	})
}

// idleFired is the window running out. It closes what is due and re-arms for the
// next channel, rather than closing everything: channels opened at different
// moments run out at different moments.
func (r *Reconciler) idleFired(name, target string) {
	ext, err := r.loadTarget(name, target)
	if err != nil || !ext.Lazy() {
		return
	}
	limit, err := ext.IdleTimeoutDuration()
	if err != nil {
		return
	}
	st := r.stateFor(name, ext.Target)
	if r.reapDue(name, st, limit) > 0 {
		r.settle(name, st)
		r.notifyChange(name)
	}
	r.armIdle(name, st)
}

// settle makes the reported status follow what is actually held: something up is
// available, nothing up is idle ("nothing is running because nothing asked"), and
// a recorded failure outranks both.
func (r *Reconciler) settle(name string, st *extState) {
	if st.settle() {
		r.notifyChange(name)
	}
}

// sessIDOf is the session id of a live session, or empty for none.
func sessIDOf(sess *session.Session) string {
	if sess == nil {
		return ""
	}
	return sess.ID
}

// Touch renews the idle clock of whichever instance this call addressed. It is
// called wherever a tool call resolves a session or a channel, because that is the
// only moment the daemon learns that somebody is still driving an on-demand
// extension — the alternative is reaping a channel in the middle of a read.
//
// The shell id is the precise answer and is tried first; a call that named only
// the session renews every instance on it, which is the honest reading of "this
// connection is in use". A session that serves no extension, or one that is not
// on demand, is a no-op.
func (r *Reconciler) Touch(shellID, sessionID string) {
	if shellID == "" && sessionID == "" {
		return
	}
	// The name comes along because renewing has to re-arm that extension's timer,
	// and the timer goes back through the store by name.
	var pairs []*extState
	r.states.Range(func(_, v any) bool {
		pairs = append(pairs, v.(*extState))
		return true
	})

	// A CHANNEL ID NAMES ONE INSTANCE, and only that one is in use.
	//
	// This used to be a single loop trying shellID then sessionID per extension,
	// returning at the first hit — and every extension on the same connection
	// matches the session, so renewing A's channel could land on a sibling B and
	// stop there, leaving A's timer to fire on schedule while its channel was being
	// read. With one extension it looked perfect; with ten on one connection it
	// reaped the channel being used almost every time (dogfood on #183).
	if shellID != "" {
		for _, st := range pairs {
			if st.renew(shellID) {
				r.armIdle(st.name(), st)
				return
			}
		}
	}
	if sessionID != "" {
		// The session IS in use, and every extension hanging off it is being used
		// with it — so all of them are renewed, not just whichever came first.
		for _, st := range pairs {
			if st.renewSession(sessionID) {
				r.armIdle(st.name(), st)
			}
		}
	}
}

// Release hands back an instance a caller is done with. It is the explicit half of
// the idle window: the caller that knows it has finished says so, and the instance
// stops costing a process on the target immediately instead of when its silence
// runs out (issue #183).
//
// The shell id names which instance; an empty one releases every instance of the
// extension, which is what "I am done with this extension" means when the caller
// did not keep the handle. It reports how many were released, so the reply can say
// whether the caller's handle was one of them.
func (r *Reconciler) Release(name, shellID string) (int, error) {
	return r.ReleaseTarget(name, "", shellID)
}

// ReleaseTarget is Release narrowed to one host of a multi-target extension. An
// empty target means every host, which is what a single-target template has.
func (r *Reconciler) ReleaseTarget(name, target, shellID string) (int, error) {
	ext, err := r.store.Load(name)
	if err != nil {
		return 0, err
	}
	states := r.statesOfName(name)
	if target != "" {
		t, ok := ext.TargetFor(target)
		if !ok {
			return 0, fmt.Errorf("extension %q declares no target %q", name, target)
		}
		states = []*extState{r.stateFor(name, t.Host)}
	}
	if len(states) == 0 {
		return 0, fmt.Errorf("extension %q not found", name)
	}
	total := 0
	found := false
	for _, st := range states {
		var ids []string
		if shellID != "" {
			if !st.hasExtra(shellID) {
				continue
			}
			found = true
			ids = []string{shellID}
		} else {
			ids = st.extraShells()
		}
		sess := r.sessionOfRecord(st)
		for _, id := range ids {
			if !st.dropExtra(id) {
				continue
			}
			if sess != nil {
				_ = sess.CloseChildShell(id)
			}
			st.recordClosed(sessIDOf(sess), id, "released by the caller")
			total++
		}
		if st.instanceCount() == 0 && st.statusOf() == StatusAvailable {
			st.mark(StatusIdle)
		}
		r.armIdle(name, st)
		if shellID != "" && found {
			break
		}
	}
	if shellID != "" && !found {
		// THE RECONCILER'S OWN CHANNEL IS NOT A CALLER'S INSTANCE (#406). Answering "not
		// running an instance with shell id X" about the handle `get ext` had just
		// printed read as a contradiction: the row said available and named that handle.
		for _, st := range states {
			if st.shellOf() == shellID {
				return 0, fmt.Errorf("%s is the channel the reconciler runs this extension on, not an "+
					"instance a caller holds: `restart ext %q` drops it and builds it again", shellID, name)
			}
		}
		return 0, fmt.Errorf("extension %q is not running an instance with shell id %q", name, shellID)
	}
	r.notifyChange(name)
	return total, nil
}

// hasExtra reports whether this shell id names one of the extension's instances.
// anyInstanceOn reports whether one of this extension's instances runs on the
// session, which is what "this call is about this extension" means for a lazy one.
func (st *extState) anyInstanceOn(sessionID string) bool {
	return anyInstanceOn(st.load(), sessionID)
}

// anyInstanceOn answers the same question about one snapshot.
func anyInstanceOn(d *extStateData, sessionID string) bool {
	for _, ex := range d.extra {
		if ex.sessionID == sessionID {
			return true
		}
	}
	return false
}

func (st *extState) hasExtra(shellID string) bool {
	for _, ex := range st.load().extra {
		if ex.shellID == shellID {
			return true
		}
	}
	return false
}

// StopNow brings an extension down and KEEPS IT DOWN: a person pressed Stop.
//
// IT IS NOT Release. Releasing is a caller giving its own instance back, and the walk
// is free to bring the extension up again the moment anything asks — which for a
// resident or forwarding template is the very next pass, so "stop" spelled as a
// release looked like a switch that springs back. This one clears the state's ask
// (`stopped`), so the walk leaves it alone until Acquire or Retry undoes it.
//
// IT IS NOT DISABLE EITHER. Disable is a file, and it covers every host and every
// later process; this is the running installation saying "not now", and a restart
// forgets it. Both refusals exist because the questions differ: "do I want this
// installed here" versus "is this running right now".
func (r *Reconciler) StopNow(name string) (int, error) {
	if _, err := r.store.Load(name); err != nil {
		return 0, err
	}
	states := r.statesOfName(name)
	if len(states) == 0 {
		return 0, fmt.Errorf("extension %q not found", name)
	}
	closed := 0
	for _, st := range states {
		closed += st.instanceCount()
		st.setStopped(true)
		st.stopIdle()
		st.leaveGroup()
		r.closeInstances(st, "", "stopped by a person")
		r.detach(st)
		st.mark(StatusIdle)
		st.resetRetryBudget()
	}
	r.closeUnnamedGroups()
	r.notifyChange(name)
	return closed, nil
}

// RestartTarget drops what an extension is running — its channel, its tunnels and any
// instance a caller asked for — and brings it up again from the document.
//
// IT IS NOT RetryTarget, and the channel is the difference. A retry is a probe, and a
// probe reuses a channel that still answers (#322): right for "is it up", wrong for "it
// answers, and what it answers is wrong". A resident extension wedged behind its own
// output answers — that is what keeps the probe from rebuilding it — so the only way to
// a fresh process is to take the channel away first (#406).
//
// IT IS NOT AN EDIT EITHER. apply ext re-reads the document and rebuilds only when the
// file moved; here the file is fine and the PROCESS is what is wrong, so the fingerprint
// that would say "nothing changed" is beside the point.
func (r *Reconciler) RestartTarget(name, target string, wait time.Duration) (Status, error) {
	ext, err := r.loadTarget(name, target)
	if err != nil {
		return Status{}, err
	}
	if !ext.IsEnabled() {
		return Status{}, ErrDisabled
	}
	st := r.stateFor(name, ext.Target)
	// A RESTART IS AN ASK, so it undoes a stop for the same reason Retry and Acquire do.
	st.clearStopped()
	// THE INSTANCES GO TOO. "Drop what it is running" is not only the reconciler's own
	// channel: an on-demand instance is a process of this extension, and keeping it alive
	// across a restart would hand the caller back the very process it asked to be rid of.
	r.closeInstances(st, "", "restarted by a caller")
	// THE CONNECTION IS KEPT. detach closes this extension's channel and its tunnels and
	// leaves the group's session alone: another extension may be on it, and restarting
	// this one must not restart its neighbour.
	r.detach(st)
	st.stopIdle()
	st.mark(StatusUnavailable)
	st.resetRetryBudget()
	r.notifyChange(name)
	st.want()
	if ext.Lazy() {
		// A LAZY TEMPLATE IS STARTED BY BEING NAMED, which is what the page promises.
		return r.AcquireTarget(name, ext.Target, wait)
	}
	r.retryTargetNow(name, ext.Target)
	return r.awaitTarget(name, ext.Target, wait)
}

// ExplainClosed answers "what happened to the handle I was using" for a session
// an on-demand extension gave up. It is what turns the bare not-found reply into
// the fact and the way forward (issue #183).
func (r *Reconciler) ExplainClosed(sessionID, shellID string) (name, reason string, at time.Time, ok bool) {
	if sessionID == "" && shellID == "" {
		return "", "", time.Time{}, false
	}
	var states []*extState
	r.states.Range(func(_, v any) bool {
		states = append(states, v.(*extState))
		return true
	})
	for _, st := range states {
		d := st.load()
		match := (sessionID != "" && d.closedSessionID == sessionID) ||
			(shellID != "" && d.closedShellID == shellID)
		reason, at = d.closedReason, d.closedAt
		if match {
			return st.name(), reason, at, true
		}
	}
	return "", "", time.Time{}, false
}

// ensureSideChannels opens the template's channels beyond the default one, each on
// the connection its own host names (issue #331).
//
// IT IS PER SESSION, NOT PER CALLER. The default channel is what `open ext` hands out
// copies of (issue #183); a worker declared once must run once, or a template with a
// background process would grow a new copy for every caller. So these are opened the
// first time the connection comes up and reused afterwards — and a channel that is
// already running is not restarted, which is what keeps a tunnel retry from forking a
// second worker.
func (r *Reconciler) ensureSideChannels(ctx context.Context, ext *Extension, st *extState) error {
	chs := ext.EffectiveChannels()
	if len(chs) <= 1 {
		// One channel is the default one, already running; none means the template has
		// no process at all.
		st.setSideRuns(nil)
		return nil
	}
	defaultCh, _ := pickChannel(chs, "")
	runs := make([]channelRun, 0, len(chs))
	var failures []string
	for _, ch := range chs {
		if ch.Name == defaultCh.Name && ch.Default == defaultCh.Default {
			continue
		}
		plan, err := r.resolveChannel(ext, chs, ch.Name)
		if err != nil {
			failures = append(failures, fmt.Sprintf("channel %q: %v", ch.Name, err))
			continue
		}
		g := r.group(pickGroupKey(plan, ext), ext)
		sess, err := r.ensureGroupSession(ctx, g, plan.config)
		if err != nil {
			failures = append(failures, fmt.Sprintf("channel %q: %s", ch.Name, sshclient.DescribeDialError(err)))
			continue
		}
		shellID, err := r.ensureMemberShell(plan, st, sess, ch.Name)
		if err != nil {
			failures = append(failures, fmt.Sprintf("channel %q: %v", ch.Name, err))
			continue
		}
		runs = append(runs, channelRun{
			name:      ch.Name,
			label:     plan.channel,
			target:    ch.Host(strings.TrimSpace(ext.Target)),
			sessionID: sess.ID,
			shellID:   shellID,
		})
	}
	// A channel the template no longer declares (or whose host changed) is closed
	// rather than left running: an edit is what removed it, and a process nobody
	// declared any more is a leak with a name.
	for _, stale := range st.setSideRuns(runs) {
		if sess := r.findSessionOfShell(stale); sess != nil {
			_ = sess.CloseChildShell(stale)
		}
	}
	if len(failures) > 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}

// findSessionOfShell returns the session that holds a shell, looking only at the
// connections this extension is attached to.
func (r *Reconciler) findSessionOfShell(shellID string) *session.Session {
	if shellID == "" || r.sessMgr == nil {
		return nil
	}
	for _, info := range r.sessMgr.ListAll() {
		sess := r.sessMgr.Get(info.ID)
		if sess == nil {
			continue
		}
		if shell := sess.GetChildShell(shellID); shell != nil {
			return sess
		}
	}
	return nil
}

// AcquireChannel brings an extension up and returns the handles of ONE of its
// channels (issue #331).
//
// THE DEFAULT CHANNEL IS THE INSTANCE MACHINERY; the others are not. `open ext` with
// no --channel hands out a caller's own copy of the default channel (issue #183),
// because that is the shape of "give me a process to drive". A named channel is
// declared once and runs once, so the answer here is the channel that is already
// running — forking a second worker per caller would run N processes where the file
// declared one.
func (r *Reconciler) AcquireChannel(name, target, channel string, wait time.Duration) (Status, error) {
	ext, err := r.store.Load(name)
	if err != nil {
		return Status{}, err
	}
	channel = strings.TrimSpace(channel)
	if channel == "" {
		return r.AcquireTarget(name, target, wait)
	}
	chs := ext.EffectiveChannels()
	ch, ok := pickChannelNamed(chs, channel)
	if !ok {
		return Status{}, fmt.Errorf("extension %q has no channel %q; the channels are %s",
			name, channel, strings.Join(channelNameList(chs), ", "))
	}
	if def, hasDef := pickChannel(chs, ""); hasDef && def.Name == ch.Name {
		return r.AcquireTarget(name, target, wait)
	}
	// Bringing the extension up opens every channel it declares, so this is the ask
	// that makes the named one exist.
	if _, err := r.AcquireTarget(name, target, wait); err != nil {
		return Status{}, err
	}
	st := r.stateFor(name, targetHostOf(ext, target))
	for _, run := range st.sideRunsSnapshot() {
		if run.name != ch.Name {
			continue
		}
		got, ok := r.Status(name)
		if !ok {
			return Status{}, fmt.Errorf("extension %q not found", name)
		}
		got.SessionID, got.ShellID = run.sessionID, run.shellID
		if run.shellID == "" {
			got.Status = StatusUnavailable
			got.Failures = append(got.Failures, Failure{
				At:     clock.Now(),
				Stage:  "start",
				Reason: fmt.Sprintf("channel %q is not running", ch.Name),
			})
		}
		return got, nil
	}
	got, _ := r.Status(name)
	got.Failures = append(got.Failures, Failure{
		At:     clock.Now(),
		Stage:  "start",
		Reason: fmt.Sprintf("channel %q has not been opened: %s", ch.Name, channelReason(got)),
	})
	return got, nil
}

// pickChannelNamed resolves a channel by its exact name, without the empty-means-
// default shortcut.
func pickChannelNamed(chs []Channel, name string) (Channel, bool) {
	for _, ch := range chs {
		if ch.Name == name {
			return ch, true
		}
	}
	return Channel{}, false
}

// channelReason turns a status into a sentence a caller can act on.
func channelReason(st Status) string {
	if len(st.Failures) > 0 {
		return st.Failures[len(st.Failures)-1].Reason
	}
	if st.Status == StatusProbing {
		return "it is still coming up; ask again in a moment"
	}
	return "the extension is " + statusOrEmpty(st.Status)
}

func statusOrEmpty(s string) string {
	if s == "" {
		return "not started"
	}
	return s
}

// targetHostOf is the host a status read should use for an extension whose target was
// not named: the single one it declares.
func targetHostOf(ext *Extension, target string) string {
	if t, ok := ext.TargetFor(target); ok {
		return t.Host
	}
	return strings.TrimSpace(ext.Target)
}

// ExtensionOf names the extension a session or channel belongs to (issue #323).
//
// WHY THE REFUSAL NEEDS IT. A whitelist refusal says what this session may not do; a
// caller that reads only that knows the wall and not the door. Naming the extension turns
// the sentence into one action — `get ext <name>`, or `edit ext <name> --allow …` — and it
// is the one fact the refusing layer does not have, because it holds a session and the
// session holds a capability list, not a template.
//
// ONE SESSION MAY SERVE SEVERAL EXTENSIONS: a group shares a connection when the host and
// the whitelist match (#331), so the answer is the FIRST extension attached to it in a
// stable order. That is enough for a hint and honest about being a hint: the refusal tells
// the caller which template to look at, and `get ext` is where the whole list is.
func (r *Reconciler) ExtensionOf(sessionID, shellID string) (string, bool) {
	if sessionID == "" && shellID == "" {
		return "", false
	}
	states := make([]*extState, 0)
	r.states.Range(func(_, v any) bool {
		states = append(states, v.(*extState))
		return true
	})
	sort.Slice(states, func(i, j int) bool { return states[i].name() < states[j].name() })
	for _, st := range states {
		name := st.name()
		// ONE SNAPSHOT FOR THE WHOLE TEST: the row is a value now, so the four fields are
		// read at one moment instead of under a lock the walk also takes.
		d := st.load()
		match := sessionID != "" && (d.sessionID == sessionID || d.closedSessionID == sessionID)
		if !match && shellID != "" {
			match = d.shellID == shellID || d.closedShellID == shellID
		}
		if !match && sessionID != "" {
			for _, ex := range d.extra {
				if ex.sessionID == sessionID {
					match = true
					break
				}
			}
		}
		if !match && shellID != "" {
			for _, ex := range d.extra {
				if ex.shellID == shellID {
					match = true
					break
				}
			}
		}
		if match {
			return name, true
		}
	}
	return "", false
}
