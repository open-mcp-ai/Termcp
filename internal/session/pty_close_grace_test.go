package session

import (
	"runtime"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/internal/message"
	"github.com/open-mcp-ai/termcp/internal/sshserver"
	"github.com/open-mcp-ai/termcp/internal/storage"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// TestWindowsInternalPtyCloseSkipsTheGraceWait pins issue #239.
//
// ConPTY cannot deliver SIGTERM to a local child, so a graceful close of an
// internal Windows pty waited out the full grace period for a signal that would
// never be acted on: `close <session>` took 5 s on a machine where the process
// was already idle. The wait is only meaningful on a transport that can act on
// the signal, so this one drops it — and the test states the cost it removes
// rather than just that the call returned.
func TestWindowsInternalPtyCloseSkipsTheGraceWait(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the ineffective SIGTERM wait only exists on Windows ConPTY")
	}
	store := storage.New(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	mm := message.NewManager(store)
	srv := sshserver.New()
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop() })

	m := NewManager(mm, store, srv)
	sess, err := m.Create(Config{Mode: api.ModePTY})
	if err != nil {
		t.Fatalf("create pty session: %v", err)
	}
	/* Terminate does not join the exit watcher — it must not, since the watcher
	   itself drives the DEAD transition — so its final manifest persist can land
	   after this test returns and race t.TempDir's RemoveAll ("directory is not
	   empty"). Delete is the join point; see docs/agents/testing.md. */
	t.Cleanup(func() { _ = m.Delete(sess.ID) })
	if sess.SSHEndpoint != "internal" {
		t.Fatalf("this test needs the internal endpoint, got %q", sess.SSHEndpoint)
	}

	const grace = 5 * time.Second
	began := time.Now()
	sess.Terminate(false, grace)
	elapsed := time.Since(began)
	// THE BOUND IS THE GRACE PERIOD'S OWN SCALE, NOT A STOPWATCH.
	//
	// It used to be a flat 200ms, and a loaded runner measured 221ms: nothing was
	// wrong with the code, the assertion just called the machine's speed a bug. What
	// this test is about is one order of magnitude — the wait it removes is `grace`,
	// so anything under a fifth of it proves the signal was skipped.
	if elapsed > grace/5 {
		t.Fatalf("an internal Windows pty close waited %v for a SIGTERM ConPTY cannot deliver (grace %v)", elapsed, grace)
	}
	if status := sess.Info().Status; status != api.SessionExited {
		t.Fatalf("session status is %v, want exited", status)
	}
}
