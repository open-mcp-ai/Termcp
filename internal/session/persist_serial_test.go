package session

import (
	"sync"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/internal/message"
	"github.com/open-mcp-ai/termcp/internal/sshserver"
	"github.com/open-mcp-ai/termcp/internal/storage"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// TestTwoPersistsCannotInterleave pins the lock around persistOne.
//
// persistOne takes its snapshot at the top and writes it at the bottom, with the shell
// manifests in between (an fsync each, measured ~7ms). Two concurrent persists are
// therefore a read-modify-write race whose loser is the NEWER state: a persist that
// started before a session died can finish after the one that recorded why it died, and
// the manifest on disk goes back to the older copy with the reason gone.
//
// That is not a test-only race. `get` after a restart is where a user asks why their
// session disappeared (issue #176), and the answer was being overwritten — observed as
// `TestWhyASessionDiedIsRecordedAndSurvivesARestart` failing on CI with the reason live
// in memory and empty on disk, about once in sixty runs, reproduced locally at -cpu=1.
//
// THE WINDOW IS HELD OPEN RATHER THAN RACED FOR. Forty iterations of the real
// interleaving still passed with the lock removed (measured), so the test drives the hook
// inside persistOne instead: the first persist stops between snapshot and write, and the
// second must not get in. Without the lock it walks straight through and the assertion
// fires.
func TestTwoPersistsCannotInterleave(t *testing.T) {
	store := storage.New(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	mm := message.NewManager(store)
	srv := sshserver.New()
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop() })

	m := NewManager(mm, store, srv)
	sess, err := m.Create(Config{Command: testShell(), Mode: api.ModePipe, Name: "brief"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	id := sess.ID

	inside := make(chan struct{})
	release := make(chan struct{})
	var holdOnce sync.Once
	hook := func() {
		holdOnce.Do(func() {
			close(inside)
			<-release
		})
	}
	m.persistHook.Store(&hook)
	defer m.persistHook.Store(nil)

	firstDone := make(chan struct{})
	go func() { m.persistOne(id); close(firstDone) }()
	<-inside // the first persist is inside the window, snapshot taken, write pending

	secondDone := make(chan struct{})
	go func() { m.persistOne(id); close(secondDone) }()
	select {
	case <-secondDone:
		close(release)
		t.Fatalf("a second persist ran inside the first one's window. The snapshot read and " +
			"the write are one operation: whichever finishes last wins, so a persist that " +
			"started before a fact changed can put the older state back on disk after the " +
			"persist that recorded the new one")
	case <-time.After(300 * time.Millisecond):
		// Still blocked, which is the invariant.
	}
	close(release)
	<-firstDone
	<-secondDone

	// LET THE SESSION DIE AND ITS WRITE LAND BEFORE CLEANUP. A session's exit watcher
	// persists on the way out, and a write landing while t.TempDir removes the directory
	// fails the CLEANUP — reported as this test's failure, after the assertion that
	// matters had already passed (seen on macOS: "unlinkat …: directory not empty").
	// Waiting for the persisted status is the same settle the sibling test does, and it
	// is the only thing that says the writer is done rather than merely quiet.
	_ = srv.Stop()
	settle := time.Now().Add(10 * time.Second)
	for time.Now().Before(settle) {
		if rec, err := store.ReadSession(id); err == nil && rec != nil && rec.Status != api.SessionRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestDeleteWaitsForAnInFlightPersist pins that a delete is the LAST writer.
//
// Delete dropped the session from the registry and removed its directory, while a
// persistOne that had entered a moment earlier was still writing manifests — and
// SaveSession/SaveShell call MkdirAll, so the write that lost the race put the
// directory back. macOS CI reported it as `TempDir RemoveAll cleanup: directory not
// empty`, preceded by `shell manifest write failed … chmod …/.tmp-…: no such file
// or directory`: the manifest write landed on the far side of the removal.
//
// THE WINDOW IS HELD OPEN WITH THE HOOK, for the same reason the sibling test does
// it: the real interleaving is a few milliseconds wide and would pass most runs
// with the token removed.
func TestDeleteWaitsForAnInFlightPersist(t *testing.T) {
	store := storage.New(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	mm := message.NewManager(store)
	srv := sshserver.New()
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop() })

	m := NewManager(mm, store, srv)
	// A shell-less container: this test is about the manifest writes, and a shell
	// would add an exit watcher whose own persist could land after the delete.
	sess, err := m.Create(Config{NoShell: true, Name: "brief"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	id := sess.ID

	inside := make(chan struct{})
	release := make(chan struct{})
	var holdOnce sync.Once
	hook := func() {
		holdOnce.Do(func() {
			close(inside)
			<-release
		})
	}
	m.persistHook.Store(&hook)
	defer m.persistHook.Store(nil)

	persisted := make(chan struct{})
	go func() { m.persistOne(id); close(persisted) }()
	<-inside // the write is in its window: snapshot taken, manifests pending

	deleted := make(chan error, 1)
	go func() { deleted <- m.Delete(id) }()
	select {
	case err := <-deleted:
		close(release)
		t.Fatalf("Delete returned (%v) while a persist was still writing. The write creates the "+
			"directory it was removing, so the session is gone in memory and back on disk", err)
	case <-time.After(300 * time.Millisecond):
		// Still blocked, which is the invariant.
	}
	close(release)
	<-persisted
	if err := <-deleted; err != nil {
		t.Fatalf("delete: %v", err)
	}

	// The removal was the last thing to happen: nothing was recreated behind it.
	shells, err := store.ShellIDs(id)
	if err != nil {
		t.Fatalf("ShellIDs: %v", err)
	}
	if len(shells) != 0 {
		t.Fatalf("the deleted session still has shell directories on disk: %v", shells)
	}
	if _, err := store.ReadSession(id); err == nil {
		t.Fatal("the deleted session is still readable on disk: a persist recreated it")
	}
}

// TestAPersistKeepsAShellItSawAppearWhileRunning pins the ORDER of the two reads
// persistOne reconciles against: the shell directories on disk are listed BEFORE the
// snapshot that says which shells the session knows.
//
// The reconciliation deletes a directory no shell answers for any more, and "answers
// for" is read off the snapshot. With the snapshot first, a shell that appears in
// between looks exactly like a leftover: its directory is created by its own first
// append, so the deletion removes the log.bin of a live channel and every later append
// into it meets ENOENT on Windows — which is windows-latest
// `TestUseHostContainerIsPerHostSingleton`: `run use internal "echo beta"` answered
// 204 with `bytes */0` and Status: exited because the persistOne that the PREVIOUS
// shell's exit had started was still reconciling against an older snapshot.
//
// THE WINDOW IS HELD OPEN WITH THE HOOK, as the two tests above do: the real
// interleaving is a few milliseconds wide and would pass most runs.
func TestAPersistKeepsAShellItSawAppearWhileRunning(t *testing.T) {
	store := storage.New(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	mm := message.NewManager(store)
	srv := sshserver.New()
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop() })

	m := NewManager(mm, store, srv)
	sess, err := m.Create(Config{NoShell: true, Name: "pool"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	id := sess.ID

	// The shell that appears between the snapshot and the listing. It is retired the
	// way createChildShell retires one — into shellHistory, which is what the snapshot
	// reads and what makes the shell live as far as the disk is concerned — and its
	// directory is the one its first append would have created.
	const shellID = "appears12345"
	hook := func() {
		sh := api.Session{ID: shellID, Status: api.SessionRunning}
		sess.shellHistory.Store(shellID, sh)
		if err := store.SaveShell(id, sh); err != nil {
			t.Errorf("SaveShell: %v", err)
		}
	}
	m.persistHook.Store(&hook)
	defer m.persistHook.Store(nil)

	m.persistOne(id)
	m.persistHook.Store(nil)

	shells, err := store.ShellIDs(id)
	if err != nil {
		t.Fatalf("ShellIDs: %v", err)
	}
	found := false
	for _, s := range shells {
		if s == shellID {
			found = true
		}
	}
	if !found {
		t.Fatalf("the persist deleted the shell that appeared while it ran: on disk %v, want %s kept", shells, shellID)
	}

	// And a persist that starts AFTER it is known keeps it for the ordinary reason,
	// so the assertion above is about the order and not about the shell being special.
	m.persistOne(id)
	if shells, err := store.ShellIDs(id); err != nil || len(shells) != 1 || shells[0] != shellID {
		t.Fatalf("a later persist dropped the known shell: %v (%v)", shells, err)
	}

	// LET THE SESSION DIE AND ITS WRITE LAND BEFORE CLEANUP, as the sibling test does:
	// a write landing while t.TempDir removes the directory fails the CLEANUP on
	// Windows ("The directory is not empty"), after the assertions had passed.
	_ = srv.Stop()
	settle := time.Now().Add(10 * time.Second)
	for time.Now().Before(settle) {
		if rec, err := store.ReadSession(id); err == nil && rec != nil && rec.Status != api.SessionRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
}
