package extensions

import (
	"testing"
	"time"
)

// Stop is the runtime half of "turn this off": it closes what is running and keeps
// the walk from bringing it back. The contract these tests pin:
//
//   - a resident template stays down across walks once stopped, which Release could
//     never promise (the walk brought it back on the very next pass)
//   - the next ASK undoes it — stop is "not now", not a file
//   - an EDIT does not undo it: a walk is not a caller, and an author fixing a typo
//     did not ask for the thing to run
//   - stop writes nothing to the package: it is not the enable switch

// residentExt is an extension the reconciler brings up on its own, which is the
// only kind where "stop" and "release" can be told apart: an on-demand template is
// already down until something asks.
func residentExt(t *testing.T, r *Reconciler, name string) {
	t.Helper()
	ext := Extension{Mode: "pipe"}
	ext.Name = name
	ext.Target = "internal"
	ext.Command = testShellCommand()
	// `resident = true` is what makes the reconciler bring it up without an ask —
	// the same promise a declared forward makes, without needing a tunnel to come
	// up in the test.
	ext.Resident = true
	mustSave(t, r.store, &ext)
}

// TestStoppingAResidentExtensionSurvivesTheWalk is the reason Stop exists at all.
//
// Before it, the only way to bring a resident extension down was Release, and the
// walk brought it straight back — so "stop" was a switch that sprang back, and the
// only thing that actually held it down was the enable switch, which also keeps it
// down after a restart. Those are two different intentions and a person pressing
// "stop" means the smaller one.
func TestStoppingAResidentExtensionSurvivesTheWalk(t *testing.T) {
	r := startReconciler(t)
	residentExt(t, r, "always")

	r.Sync(t.Context(), "")
	waitForStatus(t, r, "always", StatusAvailable)

	if _, err := r.StopNow("always"); err != nil {
		t.Fatalf("StopNow: %v", err)
	}
	st, ok := r.Status("always")
	if !ok {
		t.Fatal("a stopped extension is still listed: the card has to say what happened")
	}
	if st.Status != StatusIdle {
		t.Errorf("status after stop = %q, want %q", st.Status, StatusIdle)
	}
	if !st.Stopped {
		t.Error("the status must carry the pause, or the card cannot offer the way back")
	}
	if n := len(r.sessMgr.ListAll()); n != 0 {
		t.Errorf("stop closes the connection, got %d sessions left", n)
	}

	// Several walks, which is what used to be enough to bring it back.
	for i := 0; i < 3; i++ {
		r.Sync(t.Context(), "")
		time.Sleep(150 * time.Millisecond)
	}
	st, _ = r.Status("always")
	if st.Status == StatusAvailable {
		t.Fatal("the walk brought a stopped extension back up: stop would be indistinguishable from release")
	}
	if n := len(r.sessMgr.ListAll()); n != 0 {
		t.Errorf("the walk re-dialled a stopped extension, got %d sessions", n)
	}
	if !st.Stopped {
		t.Error("the pause was forgotten by a walk")
	}
}

// TestAnAskUndoesAStop pins the other half: stop is "not now", and the next caller
// that asks is the "now". A pause that only a person could lift would be the enable
// switch under another name.
func TestAnAskUndoesAStop(t *testing.T) {
	r := startReconciler(t)
	residentExt(t, r, "always")

	r.Sync(t.Context(), "")
	waitForStatus(t, r, "always", StatusAvailable)
	if _, err := r.StopNow("always"); err != nil {
		t.Fatalf("StopNow: %v", err)
	}

	// Asking is `open ext <name>` — the same door every caller uses.
	if _, err := r.Acquire("always", 0); err != nil {
		t.Fatalf("asking for a stopped extension should bring it back: %v", err)
	}
	waitForStatus(t, r, "always", StatusAvailable)
	st, _ := r.Status("always")
	if st.Stopped {
		t.Error("the ask must clear the pause, or the card would still offer Start")
	}
}

// TestAnEditDoesNotUndoAStop draws the line between a caller and a walk.
//
// An author who fixes a typo in config.toml did not ask for the extension to run;
// only an ask does. This is the difference between `RetryTarget` clearing the pause
// (a person pressed the button) and `Sync` clearing it (nobody did).
func TestAnEditDoesNotUndoAStop(t *testing.T) {
	r := startReconciler(t)
	residentExt(t, r, "always")

	r.Sync(t.Context(), "")
	waitForStatus(t, r, "always", StatusAvailable)
	if _, err := r.StopNow("always"); err != nil {
		t.Fatalf("StopNow: %v", err)
	}

	ext, err := r.store.Load("always")
	if err != nil {
		t.Fatal(err)
	}
	ext.Command = testShellCommand()
	mustSave(t, r.store, ext)

	for i := 0; i < 3; i++ {
		r.Sync(t.Context(), "")
		time.Sleep(150 * time.Millisecond)
	}
	st, _ := r.Status("always")
	if st.Status == StatusAvailable {
		t.Fatal("an edit brought a stopped extension back: only an ask may do that")
	}
	if !st.Stopped {
		t.Error("an edit cleared the pause")
	}
}

// TestStopIsNotTheEnableSwitch keeps the two answers apart on disk.
//
// Stopping is a runtime decision; it must not write the package's state file, or a
// person who wanted "not now" would find it still off tomorrow — and an extension
// they stopped to free a port would be gone after a restart with no one having
// asked for that.
func TestStopIsNotTheEnableSwitch(t *testing.T) {
	r := startReconciler(t)
	residentExt(t, r, "always")

	r.Sync(t.Context(), "")
	waitForStatus(t, r, "always", StatusAvailable)
	if _, err := r.StopNow("always"); err != nil {
		t.Fatalf("StopNow: %v", err)
	}

	st, err := r.store.State("always")
	if err != nil {
		t.Fatalf("reading state: %v", err)
	}
	if st.Enabled != nil {
		t.Errorf("stop wrote the enable switch (%v): a runtime pause must not survive a restart", *st.Enabled)
	}
}

// TestTheSwitchAndTheStopAreOrthogonal pins that the two answers do not cancel each
// other: a stopped extension that is parked and enabled again comes back ENABLED and
// still stopped.
//
// They answer different questions and one is not a statement about the other. The
// switch is a file — "do I want this installed here" — and covers every host and every
// later process. A stop is runtime — "should this run now" — and a restart forgets it.
// Making the switch resume a stop would mean the stop button lasted "until somebody
// flips an unrelated switch", and it would make the two keys argue: the walk would have
// to infer "the switch just came back on" from a state it also writes itself, which is
// a timing question, not a fact.
//
// The status word follows the switch, though: an enabled extension that is stopped
// reads as not-running, not as disabled, because the switch is no longer what is holding
// it down.
func TestTheSwitchAndTheStopAreOrthogonal(t *testing.T) {
	r := startReconciler(t)
	residentExt(t, r, "always")

	r.Sync(t.Context(), "")
	waitForStatus(t, r, "always", StatusAvailable)
	if _, err := r.StopNow("always"); err != nil {
		t.Fatalf("StopNow: %v", err)
	}

	// Park it: the walk marks it disabled.
	if err := r.store.SetEnabled("always", false); err != nil {
		t.Fatal(err)
	}
	r.Sync(t.Context(), "")
	waitForStatus(t, r, "always", StatusDisabled)

	// And back on — the switch says "installed here", and the stop is still a fact
	// about this run.
	if err := r.store.SetEnabled("always", true); err != nil {
		t.Fatal(err)
	}
	r.Sync(t.Context(), "")
	waitForStatus(t, r, "always", StatusIdle)
	if st, _ := r.Status("always"); !st.Stopped {
		t.Error("enabling the package resumed the run: the switch is not a statement about this run")
	}

	// An ASK is what resumes it, and then nothing reports a pause.
	if _, err := r.Acquire("always", 0); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	waitForStatus(t, r, "always", StatusAvailable)
	if st, _ := r.Status("always"); st.Stopped {
		t.Error("the extension is up but still reports the pause: the card would offer Start over a running extension")
	}
}

// TestAStopThatLandsDuringAnAttemptWins pins the race a person can actually hit:
// press Start, press Stop while it is still coming up.
//
// The attempt is the slower side — it is inside a dial and a fork — so it used to
// finish afterwards and mark the state available, leaving a card that said
// "running" over a pause nobody could see, with a channel no one had asked for.
// The status word is what tells the reader what the button will do next, so the
// older attempt must yield to the newer decision.
func TestAStopThatLandsDuringAnAttemptWins(t *testing.T) {
	r := startReconciler(t)
	residentExt(t, r, "always")

	// Start the attempt, and stop it from underneath without waiting for it.
	r.Sync(t.Context(), "")
	waitForStatus(t, r, "always", StatusProbing)
	if _, err := r.StopNow("always"); err != nil {
		t.Fatalf("StopNow: %v", err)
	}

	// THE ATTEMPT OUTLIVES THE PAUSE, so the settle is not a status word.
	//
	// StopNow marks the state stopped and idle and returns at once, while the dial the
	// attempt was already inside keeps going: for as long as that dial takes, both the
	// status and the session list say "nothing here", and the connection appears a
	// moment later. Polling those two as the settle read a moment as a state, and on a
	// loaded macOS runner the assertion below found the connection the loop had just
	// declared absent. What ends the attempt is its probe goroutine, and r.probes is
	// what the reconciler itself waits on (see Stop); startProbe counts a probe before
	// its status says probing, so having seen that status means it is in the counter.
	r.probes.Wait()

	st, _ := r.Status("always")
	if st.Status == StatusAvailable {
		t.Fatalf("an attempt that a Stop overtook marked the extension available: %+v", st)
	}
	if st.Status != StatusIdle {
		t.Errorf("status after a paused attempt = %q, want idle", st.Status)
	}
	if !st.Stopped {
		t.Error("the pause was lost")
	}
	if st.Instances != 0 {
		t.Errorf("the attempt left %d instance(s) running under a pause", st.Instances)
	}
	if all := r.sessMgr.ListAll(); len(all) != 0 {
		for _, sess := range all {
			t.Errorf("the attempt left a connection open under a pause: id=%s", sess.ID)
		}
	}
}
