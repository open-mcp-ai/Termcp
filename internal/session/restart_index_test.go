package session

import (
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/internal/storage"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// awaitPersistedShells waits until the session's manifest ON DISK carries want shells.
//
// TERMINATE RETURNS BEFORE THE DISK IS FINISHED. It ends the process; the final shell
// manifests are written by the exit watcher that outlives it, so a manager restored
// immediately afterwards can read the manifest from before the last channel closed —
// and then number its channels from a state the dead session had already left behind.
// That is a race, not a slow machine: on a loaded runner the first test to hit it read
// `nextShellIndex = 1` for a session that had reached 3.
//
// Polling the DISK is the state the restore is about. The deadline is a hang detector,
// not a budget: the loop returns on the first observation, so a slow machine costs
// extra iterations and nothing else.
func awaitPersistedShells(t *testing.T, store *storage.Store, id string, want int) {
	t.Helper()
	// THE HIGHEST INDEX, NOT THE COUNT: a closed channel is removed from the manifest,
	// so a session that reached index 3 and closed 2 holds two shells. What the restore
	// continues from is the numbering, and that is what this waits for.
	held := func() bool {
		list, err := store.LoadSessions()
		if err != nil {
			return false
		}
		for _, s := range list {
			if s.ID == id && maxShellIndex(s.Shells) >= want {
				return true
			}
		}
		return false
	}
	if !waitFor(t, 10*time.Second, held, "shell manifests") {
		t.Fatalf("the session manifest on disk never reached channel index %d", want)
	}
}

// TestChannelIndexSurvivesRestart pins that restarting termcp does NOT reset the
// channel numbering: a session restored from disk reads the highest index among its
// persisted shells and continues from there, so new channels never collide with
// closed ones.
func TestChannelIndexSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	store := storage.New(dir)
	srv := startTestServer(t)

	// Instance 1: create session, create child 2 and child 3, close child 2.
	mgr1 := NewManager(nil, store, srv)
	s, err := mgr1.Create(testConfig(testShell(), testInteractiveShellArgs(), api.ModePTY, "persisted"))
	if err != nil {
		t.Fatal(err)
	}
	sid := s.ID

	c2, err := s.CreateChildShell(testShell(), testInteractiveShellArgs(), true, 24, 80, "c2")
	if err != nil {
		t.Fatal(err)
	}
	// c3 exists only to take index 3; its identity is not otherwise used.
	if _, err := s.CreateChildShell(testShell(), testInteractiveShellArgs(), true, 24, 80, "c3"); err != nil {
		t.Fatal(err)
	}
	mgr1.CloseChildShell(c2.ID)

	// Purge through the manager before the temp dir goes away.
	//
	// A shell's exit watcher writes its final manifest AFTER Terminate returns, so
	// t.TempDir's RemoveAll can race that write and fail on Windows with "The
	// directory is not empty" -- reported against whichever test happened to own the
	// directory. Delete joins the watcher and removes the session directory, and
	// t.Cleanup is LIFO, so registering it here runs it before TempDir's own cleanup.
	// Same remedy as history_lifecycle_test.go.
	t.Cleanup(func() { _ = mgr1.Delete(sid) })

	mgr1.Terminate(sid, false, 0)
	// The three channels are in the manifest before a second manager is allowed to
	// read it: Terminate ended the process, the watcher writes the record.
	awaitPersistedShells(t, store, sid, 3)

	// Instance 2: reconstruct manager over the same store directory.
	mgr2 := NewManager(nil, store, srv)
	if err := mgr2.RestoreDead(); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	restored := mgr2.Get(sid)
	if restored == nil {
		t.Fatalf("session %s not restored", sid)
	}

	// Verify nextShellIndex is at least 3 (max of 1, 2, 3), not reset to 1.
	if n := restored.nextShellIndex.Load(); n < 3 {
		t.Errorf("restored nextShellIndex = %d, want >= 3", n)
	}

	// The restored manager sees only persisted state, so it holds no writer; the
	// directory is already gone by the time this cleanup pair runs.
}
