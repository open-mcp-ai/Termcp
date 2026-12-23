package extensions

import (
	"testing"
	"time"
)

// Restart is the one call that takes a channel away (#406). The contract these
// tests pin:
//
//   - the channel a resident extension was running on is GONE, and the one it
//     runs on afterwards is a different channel: that is what "restart" means,
//     and what a probe (#322) deliberately refuses to do
//   - the extension comes back on its own, with a handle the caller can use
//   - a neighbour on the same connection is left alone
func TestRestartDropsTheChannelAndBuildsAnother(t *testing.T) {
	r := startReconciler(t)
	residentExt(t, r, "wedged")

	r.Sync(t.Context(), "")
	before := waitForStatus(t, r, "wedged", StatusAvailable)
	if before.ShellID == "" {
		t.Fatal("a resident extension came up without a channel: nothing to restart")
	}

	after, err := r.RestartTarget("wedged", "", 30*time.Second)
	if err != nil {
		t.Fatalf("RestartTarget: %v", err)
	}
	if after.Status != StatusAvailable {
		t.Errorf("status after restart = %q, want %q", after.Status, StatusAvailable)
	}
	if after.ShellID == "" {
		t.Fatal("the reply names no channel: the caller has nothing to drive")
	}
	if after.ShellID == before.ShellID {
		t.Errorf("restart handed back the same channel %q: retry is the verb that does that", after.ShellID)
	}
	if sess := r.sessionOfRecord(r.stateFor("wedged", "internal")); sess == nil {
		t.Error("restart took the connection with it: only the channel and its tunnels go")
	}
}

// A restart must not reach across the connection and restart something else.
func TestRestartLeavesANeighbourOnTheSessionAlone(t *testing.T) {
	r := startReconciler(t)
	residentExt(t, r, "one")
	residentExt(t, r, "two")

	r.Sync(t.Context(), "")
	waitForStatus(t, r, "one", StatusAvailable)
	neighbour := waitForStatus(t, r, "two", StatusAvailable)

	if _, err := r.RestartTarget("one", "", 30*time.Second); err != nil {
		t.Fatalf("RestartTarget: %v", err)
	}
	still := waitForStatus(t, r, "two", StatusAvailable)
	if still.ShellID != neighbour.ShellID {
		t.Errorf("restarting `one` moved `two` from %q to %q", neighbour.ShellID, still.ShellID)
	}
}

// A lazy template is STARTED by being named, which is what the page promises.
func TestRestartStartsALazyTemplate(t *testing.T) {
	r := startReconciler(t)
	mustSave(t, r.store, &Extension{
		Name:    "on-demand",
		Target:  "internal",
		Mode:    "pipe",
		Command: testShellCommand(),
	})

	st, err := r.RestartTarget("on-demand", "", 30*time.Second)
	if err != nil {
		t.Fatalf("RestartTarget: %v", err)
	}
	if st.ShellID == "" {
		t.Errorf("restart of a lazy template left nothing running: %+v", st)
	}
}

// A restart is an ask, so it undoes a Stop the same way Acquire and Retry do.
func TestRestartResumesAStoppedExtension(t *testing.T) {
	r := startReconciler(t)
	residentExt(t, r, "paused")

	r.Sync(t.Context(), "")
	waitForStatus(t, r, "paused", StatusAvailable)
	if _, err := r.StopNow("paused"); err != nil {
		t.Fatalf("StopNow: %v", err)
	}

	st, err := r.RestartTarget("paused", "", 30*time.Second)
	if err != nil {
		t.Fatalf("RestartTarget: %v", err)
	}
	if st.Status != StatusAvailable || st.ShellID == "" {
		t.Errorf("restart of a stopped extension left it %q with shell %q", st.Status, st.ShellID)
	}
}

// A TUNNEL IS REBUILT BY A RESTART (issue #408). A forward that listens and no longer
// forwards anything cannot be probed from here — the listener answers, the far side does
// not — so the exit is taking it down on purpose: restart drops the tunnels with the
// channel and builds them from the declaration again, which is what `apply ext` cannot
// do because nothing in the document moved.
func TestRestartRebuildsTheTunnels(t *testing.T) {
	r := startReconciler(t)
	ext := Extension{}
	ext.Name = "tunnels"
	ext.Target = "internal"
	ext.Paths = []string{"/srv/"}
	ext.Forwards = []ForwardDecl{{DirectionKind: ForwardDynamic, LocalPort: 0}}
	mustSave(t, r.store, &ext)

	r.Sync(t.Context(), "")
	before := waitForStatus(t, r, "tunnels", StatusAvailable)
	if len(before.Forwards) == 0 || before.Forwards[0].ForwardID == "" {
		t.Fatalf("nothing was tunnelled, so there is no tunnel to rebuild: %+v", before)
	}

	after, err := r.RestartTarget("tunnels", "", 30*time.Second)
	if err != nil {
		t.Fatalf("RestartTarget: %v", err)
	}
	if len(after.Forwards) == 0 {
		t.Fatalf("restart left the template without its tunnels: %+v", after)
	}
	if after.Forwards[0].ForwardID == before.Forwards[0].ForwardID {
		t.Errorf("restart kept tunnel %q: that is the one that was listening and forwarding nothing",
			before.Forwards[0].ForwardID)
	}
}
