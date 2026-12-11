package extensions

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestATemplateDroppedOnDiskIsPickedUpByTheFirstRead pins the fix for a row that stayed
// wrong for as long as the daemon ran.
//
// THE WALK IS EVENT-DRIVEN ON PURPOSE (issue #183): every event is a write that went
// through the store. An extension's directory is still a directory, though — config.toml
// arrives by editor, by git pull, by scp, by `write <session> file ext:<name>/config.toml`
// — and none of those raise one. The row for such a template used to read `probing`,
// which promises that an attempt is in flight. Nothing was in flight and nothing was
// coming, so the word was false forever — the only directive that could ask for a reconcile
// was `edit ext <name> --apply`, and it needed the name to already be known.
//
// THE READ THAT FINDS THE GAP CLOSES IT, which is the same shape as reapEnded: no timer,
// no directory watch, no periodic walk. This test writes a file behind the store's back
// and requires a status read to be enough to bring it in.
//
// A DISABLED TEMPLATE IS THE OBSERVABLE: reconciling it marks it `disabled` and needs no
// connection, no dial and no process, so the assertion is about the read triggering the
// reconcile rather than about anything the network did.
func TestATemplateDroppedOnDiskIsPickedUpByTheFirstRead(t *testing.T) {
	dir := t.TempDir()
	r := newTestReconcilerIn(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	// THE PREMISE IS "NOTHING HAS READ IT YET", and the startup pass is a reader: without
	// the barrier it can list the template this test is about to write, and the read under
	// test would then be confirming work the pass had already done.
	waitForStartupPass(t, r)

	// BEHIND THE STORE'S BACK: the file is written directly, so no subscriber fires and
	// the reconciler is never told this name exists.
	path := filepath.Join(dir, "extensions", "dropped", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "target = \"internal\"\nmode = \"pty\"\nenabled = false\ncommand = \"true\"\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, ok := r.Status("dropped"); !ok {
		t.Fatalf("the template on disk is not even listed")
	}

	// A DEADLINE THAT BOUNDS A FAILURE, NOT THE EVENT: the poll returns on the first
	// observation, so a loaded machine costs extra iterations and nothing else.
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, _ := r.Status("dropped")
		if st.Status == StatusDisabled {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the template was never reconciled: status is still %q after 10s, "+
				"so nothing is going to try it and the row says something untrue", st.Status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
