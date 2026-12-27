package extensions

import (
	"context"
	"log/slog"
	"sort"
)

// syncNamed is the store's subscriber, and it only queues: it runs inside another
// component's write, holding that component's lock, so anything it did here would
// have to be deadlock-free against a lock it does not own. The run loop does the
// work, serialized, one template at a time.
func (r *Reconciler) syncNamed(name string) {
	select {
	case r.syncs <- name:
	default:
		// The queue is full, which means the loop is behind by dozens of writes. Drop
		// the oldest instead of losing this one: the newest state of a name is the one
		// that matters, and a dropped name would leave a template never re-read.
		select {
		case <-r.syncs:
		default:
		}
		select {
		case r.syncs <- name:
		default:
		}
	}
}

// reviveTargets is the profile store's subscriber: a rewritten profile is the fix
// an extension that could not resolve its target was waiting for, so every
// extension whose budget is spent on that stage gets one more attempt. It runs one
// pass over the states, dials nothing, and is caused by a write — the same shape as
// every other reaction here.
func (r *Reconciler) reviveTargets(ctx context.Context) {
	var pairs []*extState
	r.states.Range(func(_, v any) bool {
		pairs = append(pairs, v.(*extState))
		return true
	})
	for _, st := range pairs {
		if _, autoRetry := st.flags(); autoRetry || st.lastStage() != "target" {
			continue
		}
		ext, err := r.loadTarget(st.name(), st.host())
		if err != nil || !r.rebuildable(ext) {
			continue
		}
		st.resetRetryBudget()
		r.notifyChange(st.name())
		r.retryTargetNow(st.name(), st.host())
	}
}

// Sync makes the runtime match one template: the write that changed it says which,
// so nothing is listed, nothing is diffed, and no walk is needed to find out what
// might have moved.
//
// It is called for the name a save or a delete named, and once per stored template
// at startup. Everything a periodic walk used to do now happens here, for the one
// extension the event was about.
func (r *Reconciler) Sync(ctx context.Context, name string) {
	_, _ = r.syncName(ctx, name)
}

// applyOutcome is what one template's pass found, because the caller's real question
// is "did it pick up my edit" — and "nothing rebuilt" and "everything rebuilt" are
// the same word to a caller that only gets success.
type applyOutcome int

const (
	applyUnchanged applyOutcome = iota
	applyRebuilt
	applyRemoved
	applyBroken
	// applyParked is a template that is disabled or stopped: nothing runs, so nothing was
	// rebuilt and the document was not even compared. Calling that "unchanged" would say
	// the file still reads the same, which is a thing nobody checked.
	applyParked
)

// syncName is Sync with an answer: the same pass, reporting what it found instead of
// returning nothing. `Sync` keeps the old shape for the run loop, which acts on the
// extension regardless of what the answer would have said.
func (r *Reconciler) syncName(ctx context.Context, name string) (applyOutcome, string) {
	ext, err := r.store.Load(name)
	if err != nil {
		// A file that no longer exists is a delete; one that no longer validates is
		// reported through its own status rather than dropped, because silently
		// forgetting a broken extension leaves "unavailable forever, reason unknown".
		if r.store.Exists(name) {
			for _, st := range r.statesOfName(name) {
				st.answered()
				st.leaveGroup()
				st.mark(StatusUnavailable)
				st.recordFailure("target", "extension config is no longer valid: "+err.Error())
			}
			r.notifyChange(name)
			return applyBroken, err.Error()
		}
		r.Forget(name)
		return applyRemoved, ""
	}
	idleLimit, idleErr := ext.IdleTimeoutDuration()
	if idleErr != nil {
		for _, st := range r.statesOfName(name) {
			st.answered()
			st.leaveGroup()
			st.mark(StatusUnavailable)
			st.recordFailure("target", idleErr.Error())
		}
		r.notifyChange(name)
		return applyBroken, idleErr.Error()
	}
	targets := ext.EffectiveTargets()
	// READ ONCE FOR THE WHOLE PASS, not once per target: the files beside the document
	// belong to the extension, not to any one host it names.
	dirPrint := r.store.DirPrint(name)
	// A HOST THAT LEFT THE TEMPLATE TAKES ITS STATE WITH IT. Nothing else would ever
	// mention it again: the status folds over the declared targets, so an orphan
	// state would keep a connection open that no row accounts for.
	keep := make(map[string]bool, len(targets))
	for _, t := range targets {
		keep[stateKey(name, t.Host)] = true
	}
	for _, st := range r.statesOfName(name) {
		if keep[stateKey(name, st.host())] {
			continue
		}
		r.dropState(st)
	}

	changed := false
	active := false
	for _, t := range targets {
		view := forTarget(ext, t.Host)
		st := r.stateFor(name, t.Host)
		// THE RECONCILER HAS NOW READ THIS TEMPLATE, so a reader that finds the state
		// afterwards must not enqueue the same pass again. Without this, the first `ls ext`
		// of a running instance would queue one redundant Sync per template.
		st.answered()
		st.setRun(ctx)
		st.setLazy(view.Lazy(), idleLimit)

		if !ext.IsEnabled() {
			// A parked extension holds nothing: its channels and its tunnels are closed,
			// and the connection it shared is left to the extensions that are still
			// enabled. Its retry budget is handed back too, so enabling it again is an
			// immediate attempt rather than a resumed wait.
			had := st.leaveGroup()
			st.stopIdle()
			if had || st.statusOf() != StatusDisabled {
				r.detach(st)
				st.mark(StatusDisabled)
				st.resetRetryBudget()
				r.notifyChange(name)
			}
			continue
		}

		// A STOPPED EXTENSION IS ONE A PERSON PRESSED STOP ON, and this walk is the
		// thing that would otherwise undo it: a resident or forwarding template is
		// brought up here on every pass, so a stop that only closed the channels
		// looked like a switch that sprang back the moment anything re-read the file.
		//
		// THE CLEARING IS A CALLER'S, NEVER THIS LOOP'S. Acquire and Retry undo it, and
		// nothing here does — including an edit, which is about the document and not a
		// request to run it. A walk that decided for itself when to forget the stop
		// would make the button's meaning depend on timing.
		//
		// THE SWITCH IS NOT AN ASK EITHER, and this is where that is enforced. The two
		// answers are orthogonal: the switch says whether this package is installed here
		// — a file, a restart survives it, it covers every host — and Stop says whether
		// this run should continue — runtime only, and a restart forgets it. Neither is
		// a statement about the other, so re-enabling a package does NOT resume a stopped
		// extension. It comes back installed and available and still down, which is what
		// the person asked for; only an ask starts it. Making the switch resume a run
		// would give Stop the meaning "until somebody flips an unrelated switch", and
		// this loop would have to infer that a switch moved from state it writes itself —
		// a timing question rather than a fact.
		if st.isStopped() {
			// The status word follows the switch: an enabled extension that is stopped is
			// "not running", even if the last thing the state saw was the switch being
			// off. Without the second half a stop that outlived a disable would come
			// back showing `disabled` over an enabled template — the card would offer
			// nothing because it believed the switch was still off.
			if had := st.leaveGroup(); had || st.statusOf() != StatusIdle {
				r.detach(st)
				st.mark(StatusIdle)
				r.notifyChange(name)
			}
			st.stopIdle()
			continue
		}

		// Both readings happen unconditionally and are combined after: setGroup answers
		// "did the connection move", changed answers "is this a different template", and
		// chaining them with || was the bug — a template that moved groups short-circuited
		// the fingerprint update, so the next pass saw a stale fingerprint, called it a
		// change, and tore down the channel it had just built.
		active = true
		moved := st.setGroup(groupKey(&view))
		differed := st.changed(&view, dirPrint)
		if moved || differed {
			// SAVING A TEMPLATE STOPS WHAT IT STARTED. A process running the old command
			// is not what the file now describes, and leaving the two disagreeing means
			// every later question ("why is it behaving like that") has two answers. The
			// channels go, the tunnels go, and the file is read again for whatever comes
			// next — for a lazy extension that is the next ask, for a resident one it is
			// the attempt below.
			r.closeInstances(st, fingerprint(&view), "the template was edited")
			r.detach(st)
			st.stopIdle()
			st.mark(StatusUnavailable)
			st.resetRetryBudget()
			r.notifyChange(name)
			changed = true
		}

		// The connection is not a caller's to hold: a channel belongs to the caller that
		// asked for it, and the connection under it is the install's, kept for whoever
		// asks next. Registering the group is what keeps it alive.
		r.group(groupKey(&view), &view)

		if view.Lazy() {
			// ON DEMAND: NOTHING IS STARTED HERE (issue #183). A channel exists because a
			// caller asked for one; this only keeps what exists honest — drop the ones
			// that ended, close the ones whose silence has run out — and re-arms the
			// window from the template as it is now.
			r.sweepInstances(name, &view, st, idleLimit)
			r.armIdle(name, st)
			continue
		}
		// A resident extension declares a forward: a listener has no caller whose
		// absence could mean "idle", so it is brought up and kept.
		st.setIdleLimit(idleLimit)
		r.retryTargetNow(name, t.Host)
	}
	if changed {
		return applyRebuilt, ""
	}
	if !active {
		return applyParked, ""
	}
	return applyUnchanged, ""
}

// A broken template is named with the reason it stopped validating, because a report
// that says only "2 broken" leaves the reader to hunt for which two and why.
type BrokenTemplate struct {
	Name   string
	Reason string
}

// ApplyReport is `apply ext` answering name by name. A single `success: true` cannot:
// a rebuilt template and an unchanged one would say the same word, and the caller's
// actual question is which of the two happened.
type ApplyReport struct {
	Rebuilt   []string
	Unchanged []string
	Parked    []string
	Removed   []string
	Broken    []BrokenTemplate
}

// Empty says this pass found nothing to talk about: no templates on disk at all, which
// is a different sentence from "every template already matched".
func (rep ApplyReport) Empty() bool {
	return len(rep.Rebuilt) == 0 && len(rep.Unchanged) == 0 && len(rep.Parked) == 0 &&
		len(rep.Removed) == 0 && len(rep.Broken) == 0
}

// ApplyOne re-reads one extension and says whether anything moved — the document, or the
// files beside it.
//
// IT IS NOT CONDITIONAL ON A BELIEF. A caller that re-reads only when it already thinks
// something is waiting cannot notice the case the directory is in the fingerprint for: a
// script replaced by a git pull, where no document moved. The read costs a ReadDir, and it
// rebuilds only when something actually differs.
func (r *Reconciler) ApplyOne(ctx context.Context, name string) (bool, error) {
	if _, err := r.store.Load(name); err != nil {
		return false, err
	}
	outcome, _ := r.syncName(ctx, name)
	return outcome == applyRebuilt, nil
}

// ApplyAll makes the runtime match the whole store: a template that changed is rebuilt,
// one that arrived is brought up, one that left the disk is forgotten.
//
// A STOP IS NOT A CHANGE, and this is where that shows. Naming one extension is a
// statement about THAT extension, so RetryTarget clears its stop; naming none is a
// statement about the store, so an extension somebody stopped or disabled stays where
// they put it. Only an ask starts a run, and "make everything match the files" is not
// an ask about any one of them.
//
// A TEMPLATE THAT LEFT THE DISK IS FOUND HERE AND NOWHERE ELSE. `Forget` is reachable
// only from a pass over a name, the store no longer lists a name it does not have, and
// status folds over the store — so a directory deleted by hand kept its process running
// with nothing left to mention it. The walk below starts from the names this instance
// still holds state for, which is what closes that.
func (r *Reconciler) ApplyAll(ctx context.Context) (ApplyReport, error) {
	names, err := r.store.List()
	if err != nil {
		// The store could not be read, which is NOT "everything was deleted": forgetting
		// every extension because a directory did not open would close what is running.
		return ApplyReport{}, err
	}
	var rep ApplyReport
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		seen[name] = true
		switch outcome, reason := r.syncName(ctx, name); outcome {
		case applyRebuilt:
			rep.Rebuilt = append(rep.Rebuilt, name)
		case applyUnchanged:
			rep.Unchanged = append(rep.Unchanged, name)
		case applyParked:
			rep.Parked = append(rep.Parked, name)
		case applyRemoved:
			rep.Removed = append(rep.Removed, name)
		case applyBroken:
			rep.Broken = append(rep.Broken, BrokenTemplate{Name: name, Reason: reason})
		}
	}
	for _, name := range r.namesWithState() {
		if seen[name] {
			continue
		}
		r.Forget(name)
		rep.Removed = append(rep.Removed, name)
	}
	return rep, nil
}

// namesWithState lists every extension this instance still holds state for, whatever the
// store says today. It is the other half of a walk that starts from the store: the names
// on disk say what should exist, these say what still believes it does.
func (r *Reconciler) namesWithState() []string {
	seen := make(map[string]bool)
	r.states.Range(func(_, v any) bool {
		if st, ok := v.(*extState); ok {
			seen[st.name()] = true
		}
		return true
	})
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// statesOfName returns every state filed under one extension name, whatever
// hosts it currently declares.
func (r *Reconciler) statesOfName(name string) []*extState {
	var out []*extState
	r.states.Range(func(_, v any) bool {
		if st := v.(*extState); st.name() == name {
			out = append(out, st)
		}
		return true
	})
	return out
}

// dropState releases one host's state and forgets it.
func (r *Reconciler) dropState(st *extState) {
	st.stopIdle()
	st.leaveGroup()
	r.closeInstances(st, "", "the target was removed from the template")
	r.detach(st)
	r.states.Delete(stateKey(st.name(), st.host()))
	r.closeUnnamedGroups()
}

// Forget drops an extension that is no longer stored: its channels, its tunnels,
// its state, and the connection nothing else names.
func (r *Reconciler) Forget(name string) {
	for _, st := range r.statesOfName(name) {
		st.stopIdle()
		st.leaveGroup()
		r.closeInstances(st, "", "the extension was removed")
		r.detach(st)
		r.states.Delete(stateKey(name, st.host()))
	}
	r.closeUnnamedGroups()
	r.notifyChange(name)
	slog.Debug("extension removed", "name", name)
}

// closeUnnamedGroups closes every connection no state names any more.
//
// A GROUP MID-DIAL IS MARKED, NOT CLOSED AND NOT FORGOTTEN. It names no session yet,
// so there is nothing here to close; deleting it is what leaked the connection the
// dial was about to make. The attempt closes what it built instead.
func (r *Reconciler) closeUnnamedGroups() {
	var groups []*extGroup
	r.groups.Range(func(_, v any) bool {
		groups = append(groups, v.(*extGroup))
		return true
	})
	for _, g := range groups {
		if r.groupNamed(g.key) {
			continue
		}
		if g.dialing.Load() != nil {
			g.abandoned.Store(true)
			continue
		}
		r.closeGroup(g)
		r.groups.Delete(g.key)
		slog.Debug("extension session closed", "group", g.key, "target", g.target)
	}
}

// run reconciles on events, not on a clock. Every write that can change the
// runtime — saving a template, deleting one, parking one, a profile a failing
// extension was waiting for — arrives through Trigger, so the work happens when
// something happened and never because a timer ticked.
//
// THE PERIODIC WALK IS GONE ON PURPOSE (issue #183). Its jobs went to the thing
// that owns each deadline: an idle channel closes on its own timer, a failed
// attempt is retried on its own timer, and a channel whose process ended is
// noticed by whoever reads it next. What is left is "the store says something
// different from what I hold", which is exactly what an event means.
func (r *Reconciler) run(ctx context.Context) {
	defer close(r.done)
	r.runCtx.Store(&ctx)
	// The startup pass: resident extensions are established here, because a
	// template that declares a forward has no caller whose ask could start it.
	//
	// THE LIST IS FIXED BEFORE THE FIRST SYNC, and closing `started` right here is what
	// says so: a template that arrives while these are being brought up is not in it, and a
	// caller waiting on the channel knows the pass is no longer looking at anything new.
	if names, err := r.store.List(); err == nil {
		close(r.started)
		for _, name := range names {
			r.Sync(ctx, name)
		}
	} else {
		close(r.started)
		slog.Warn("extension start failed", "err", err)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case name := <-r.syncs:
			r.Sync(ctx, name)
		case <-r.revive:
			r.reviveTargets(ctx)
		}
	}
}

// startProbe marks the extension probing and runs the attempt in its own
// goroutine, because a dial to an unreachable host blocks for its timeout and
// must not delay the other extensions or the walk.
func (r *Reconciler) startProbe(ctx context.Context, name, target string) {
	st := r.stateFor(name, target)
	// THE PROBE IS IN THE COUNTER BEFORE THE STATE SAYS "PROBING".
	//
	// r.probes is how the reconciler waits for an attempt to end (Stop does), so a
	// caller that has just seen StatusProbing is entitled to wait on it. Registering
	// after the claim published that status left a window in which the state said an
	// attempt was running and the counter said there was nothing to wait for — so
	// `r.probes.Wait()` returned while the dial was still going to happen.
	r.probes.Add(1)
	// ONE ATOMIC STEP: claim the probe. A second caller that finds it already
	// probing returns without starting a second dial.
	claimed := st.updateClaim(func(d *extStateData) bool {
		if d.status == StatusProbing {
			return false
		}
		d.status = StatusProbing
		return true
	})
	if !claimed {
		r.probes.Done()
		return
	}
	r.notifyChange(name)
	go func() {
		defer r.probes.Done()
		r.probe(ctx, name, target)
	}()
}
