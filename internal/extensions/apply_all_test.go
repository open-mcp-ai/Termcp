package extensions

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeTemplate puts a template on disk behind the store's back, which is how these
// arrive: an editor, a git pull, an scp, `write <session> file ext:<name>/config.toml`.
// None of them raise an event, so none of them queue a pass.
func writeTemplate(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, "extensions", name, "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// waitForStartupPass returns once the reconciler's first pass has TAKEN THE LIST it is
// going to work from, so a template written afterwards is one no pass has ever seen.
//
// WITHOUT IT THE TEST RACES THE PASS, and loses on a loaded runner: the pass runs in its
// own goroutine, so a file written a moment after Start can be picked up by it, and the walk
// the test is about then reports `unchanged` for something it never looked at — which is the
// correct answer to a race the test invented. Reproduced with -count=200 -race; the barrier
// is the same one the code uses to say the list is fixed.
func waitForStartupPass(t *testing.T, r *Reconciler) {
	t.Helper()
	select {
	case <-r.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the startup pass never read the store")
	}
}

// lazy is an ENABLED template that still needs no connection, no dial and no process: an
// on-demand extension starts nothing until a caller asks (#183). So the fingerprint is
// compared — which is what these assertions are about — and nothing else happens.
func lazy(command string) string {
	return "target = \"internal\"\nmode = \"pty\"\nenabled = true\ncommand = \"" + command + "\"\n"
}

// TestApplyAllReportsWhichTemplateMoved is the walk that has no other door.
//
// A CHANGED DOCUMENT IS INVISIBLE TO EVERY READ. `ls ext` brings up a template it has
// never seen, but a name it already knows is never re-read: the status belongs to the
// running instance, and a read that rebuilt what it was describing would make the answer
// depend on who asked. So the runtime drifted from the store with nothing to say so, and
// the caller had to name every template by hand to close it.
//
// WHAT THE GROUPS ARE FOR. A single `success: true` cannot answer "did it pick up my
// edit": rebuilt and unchanged are the same word to it, and a template that left the disk
// is not in the store's list at all, so nothing else would ever mention it.
func TestApplyAllReportsWhichTemplateMoved(t *testing.T) {
	dir := t.TempDir()
	r := newTestReconcilerIn(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitForStartupPass(t, r)

	// WRITTEN AFTER START, so nothing has read them: the store's writer is the only thing
	// that notifies the reconciler, and these never went through it.
	writeTemplate(t, dir, "kept", lazy("true"))
	writeTemplate(t, dir, "moved", lazy("true"))

	first, err := r.ApplyAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(first.Rebuilt, []string{"kept", "moved"}) {
		t.Fatalf("a first pass has to bring in what it has never seen: %+v", first)
	}

	// THE THREE CHANGES THAT HAPPEN WITHOUT THE STORE: one document edited, one directory
	// deleted, one file that no longer parses. A startup pass already read the two that
	// were there, so what moves below is the difference between the store and the runtime.
	writeTemplate(t, dir, "moved", lazy("false"))
	if err := os.RemoveAll(filepath.Join(dir, "extensions", "kept")); err != nil {
		t.Fatal(err)
	}
	writeTemplate(t, dir, "half", "target = = broken\n")

	rep, err := r.ApplyAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(rep.Rebuilt, []string{"moved"}) {
		t.Errorf("rebuilt: got %v, want [moved]", rep.Rebuilt)
	}
	if !equalStrings(rep.Removed, []string{"kept"}) {
		t.Errorf("removed: got %v, want [kept]", rep.Removed)
	}
	if len(rep.Broken) != 1 || rep.Broken[0].Name != "half" || rep.Broken[0].Reason == "" {
		t.Errorf("broken: got %+v, want one named entry with a reason", rep.Broken)
	}

	// THE DIRECTORY THAT LEFT THE DISK IS THE ONE NO OTHER PATH MENTIONS. `Forget` is
	// reachable only from a pass over a name, the store stops listing a name it does not
	// have, and status folds over the store — so before this walk a template deleted by
	// hand kept its process running with nothing left to say it existed.
	if _, ok := r.Status("kept"); ok {
		t.Error("the forgotten template is still listed, so its state survived the walk")
	}

	// A SECOND PASS SAYS NOTHING MOVED, which is the other half of the report: the word
	// the caller reads has to change when the state does, and stay put when it does not.
	again, err := r.ApplyAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Rebuilt) != 0 || len(again.Removed) != 0 {
		t.Errorf("a second pass found work that was already done: %+v", again)
	}
}

// TestApplyAllCallsAParkedTemplateParked pins the group that is not "unchanged".
//
// A disabled or stopped template is not compared at all: the pass returns before the
// fingerprint, because nothing runs and nothing is going to. Reporting that as "unchanged"
// would say the file still reads the same, which is a thing nobody checked.
func TestApplyAllCallsAParkedTemplateParked(t *testing.T) {
	dir := t.TempDir()
	r := newTestReconcilerIn(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitForStartupPass(t, r)

	writeTemplate(t, dir, "off", "target = \"internal\"\nmode = \"pty\"\nenabled = false\ncommand = \"true\"\n")
	writeTemplate(t, dir, "held", lazy("true"))

	// A STOP NEEDS A STATE TO LAND ON, so the template is brought in first.
	if _, err := r.ApplyAll(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.StopNow("held"); err != nil {
		t.Fatalf("StopNow: %v", err)
	}

	rep, err := r.ApplyAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(rep.Parked, []string{"held", "off"}) {
		t.Errorf("parked: got %v, want [held off] (disabled and stopped)", rep.Parked)
	}
	if len(rep.Unchanged) != 0 {
		t.Errorf("a template nobody compared was reported as read: %+v", rep.Unchanged)
	}

	// AND THE STOP SURVIVES. `apply ext <name>` is an ask about that extension, so
	// RetryTarget clears its Stop; `apply ext` is a statement about the store, and a store
	// is not a person. Otherwise a caller could resume every parked extension on the
	// machine by asking whether any of their files had changed.
	if st, _ := r.Status("held"); !st.Stopped {
		t.Error("apply-all undid a Stop, so asking about the store resumed a run the person ended")
	}
}

// equalStrings is the assertion the report groups need: order is part of the answer,
// because the walk reads the store in the order it lists names.
func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestApplyAllLeavesTheStateObservable is the deadline-as-a-hang-detector shape: the pass
// is synchronous, so this only guards against it returning before the state it reports can
// be read. Written as a poll rather than a sleep, because a loaded runner must cost
// iterations and not a flake.
func TestApplyAllLeavesTheStateObservable(t *testing.T) {
	dir := t.TempDir()
	r := newTestReconcilerIn(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitForStartupPass(t, r)
	writeTemplate(t, dir, "late", lazy("true"))

	rep, err := r.ApplyAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(rep.Rebuilt, []string{"late"}) {
		t.Fatalf("the pass did not report the template it brought in: %+v", rep)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if st, ok := r.Status("late"); ok && st.Status == StatusIdle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the pass reported a rebuild whose state is not observable afterwards")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestApplyAllNoticesAFileBesideTheTemplate is the case the document cannot see.
//
// config.toml names a command; the files beside it are what that command reads, and a git
// pull replaces them without touching the document. While only the document was compared,
// such an extension read as unchanged and went on running the script it was started from —
// with `apply ext` as its only door and no way to walk through it.
func TestApplyAllNoticesAFileBesideTheTemplate(t *testing.T) {
	dir := t.TempDir()
	r := newTestReconcilerIn(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitForStartupPass(t, r)

	writeTemplate(t, dir, "scripted", lazy("sh"))
	script := filepath.Join(dir, "extensions", "scripted", "run.sh")
	if err := os.WriteFile(script, []byte("echo one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first, err := r.ApplyAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(first.Rebuilt, []string{"scripted"}) {
		t.Fatalf("the first pass has to bring it in: %+v", first)
	}

	// THE DOCUMENT IS UNTOUCHED. Only the file beside it moved — and it is a different
	// size as well as a different mtime, so the test does not lean on clock granularity.
	if err := os.WriteFile(script, []byte("echo two, and a longer line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := r.ApplyAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(rep.Rebuilt, []string{"scripted"}) {
		t.Errorf("a rewritten script is a change to what runs: %+v", rep)
	}

	// And it settles: the walk that has just read the directory is the one that records it.
	again, err := r.ApplyAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Rebuilt) != 0 {
		t.Errorf("the same files read as changed twice: %+v", again)
	}
}

// TestPendingIsAboutTheDocumentAndTheWalkIsAboutTheDirectory pins the asymmetry, which is
// a cost decision rather than an accident: the status is read once per row per panel frame,
// so it compares the document alone, and the walk — once per pass — compares the directory.
func TestPendingIsAboutTheDocumentAndTheWalkIsAboutTheDirectory(t *testing.T) {
	st := &extState{}
	st.data.Store(&extStateData{status: StatusUnavailable})
	ext := Extension{Name: "probe", Target: "internal"}

	// Nothing applied yet: nothing can be pending, or every extension would look stale the
	// moment the process started.
	if st.pending(&ext, "") || st.pending(&ext, "run.sh:9:1,") {
		t.Fatal("an extension that was never brought up has nothing to be out of date with")
	}

	st.changed(&ext, "run.sh:9:1,")
	if st.pending(&ext, "") {
		t.Error("the document did not move")
	}
	if st.pending(&ext, "run.sh:9:1,") {
		t.Error("the same files read as changed")
	}
	if !st.pending(&ext, "run.sh:31:2,") {
		t.Error("a file beside the document moved and the walk did not see it")
	}
	if st.pending(&ext, "") {
		t.Error(`an empty directory print is "do not compare", not "it changed"`)
	}
}
