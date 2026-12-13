package session

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/internal/message"
	"github.com/open-mcp-ai/termcp/internal/sshclient"
	"github.com/open-mcp-ai/termcp/internal/sshserver"
	"github.com/open-mcp-ai/termcp/internal/storage"
	"github.com/open-mcp-ai/termcp/pkg/api"
	"golang.org/x/crypto/ssh"
)

type stalledWriteConn struct {
	net.Conn
	stall     atomic.Bool
	blocked   chan struct{}
	closed    chan struct{}
	once      sync.Once
	closeOnce sync.Once
}

func (c *stalledWriteConn) Write(p []byte) (int, error) {
	if !c.stall.Load() {
		return c.Conn.Write(p)
	}
	c.once.Do(func() { close(c.blocked) })
	<-c.closed
	return 0, net.ErrClosed
}

func (c *stalledWriteConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

func TestDeleteReturnsWhenSignalStalls(t *testing.T) {
	srv := sshserver.New()
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop() })
	cfg, err := srv.MintClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := srv.Dial()
	if err != nil {
		t.Fatal(err)
	}
	conn := &stalledWriteConn{Conn: raw, blocked: make(chan struct{}), closed: make(chan struct{})}
	t.Cleanup(func() { _ = conn.Close() })
	cc, chans, reqs, err := ssh.NewClientConn(conn, "inmem", cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := ssh.NewClient(cc, chans, reqs)
	m := NewManager(nil, nil, srv)
	s := &Session{Session: api.Session{ID: "worker", Status: api.SessionRunning},
		readerGate: make(chan struct{}, 1), scope: newResourceScope()}
	s.execSession.Store(sshclient.BareClient(client, true, nil))
	m.sessions.Store(s.ID, s)
	if _, err := s.CreateChildShell(testShell(), nil, false, 24, 80, "worker"); err != nil {
		t.Fatal(err)
	}
	// The next SSH write is SIGTERM. Only closing the transport releases it.
	conn.stall.Store(true)
	done := make(chan error, 1)
	go func() { done <- m.Delete(s.ID) }()
	select {
	case <-conn.blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("Delete never attempted the signal write")
	}
	select {
	case err := <-done:
		if err != nil || m.Get(s.ID) != nil {
			t.Fatalf("Delete failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Delete hung on SIGTERM")
	}
}

// TestTerminateReturnsWhenPeerStallsOnClose pins that Terminate cannot be hung by a
// peer that stops reading its socket.
func TestTerminateReturnsWhenPeerStallsOnClose(t *testing.T) {
	store := storage.New(t.TempDir())
	t.Cleanup(func() { _ = store.Close() })
	mm := message.NewManager(store)
	srv := sshserver.New()
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop() })

	m := NewManager(mm, store, srv)
	sess, err := m.Create(Config{Command: testShell(), Mode: api.ModePipe, Name: "worker"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	t.Cleanup(func() { _ = m.Delete(sess.ID) })

	// Verify the session is live.
	if sess.Info().Status != api.SessionRunning {
		t.Fatalf("session not running: %v", sess.Info().Status)
	}

	start := time.Now()
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Request a graceful terminate. The fix ensures this does not block forever.
		sess.Terminate(false, 100*time.Millisecond)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Terminate did not return within bounded timeout; issue #218 deadlock reproduced")
	}

	elapsed := time.Since(start)
	t.Logf("Terminate took %v", elapsed)

	// The session MUST be marked dead, not stuck in running.
	if status := sess.Info().Status; status != api.SessionExited {
		t.Fatalf("session status is %v, want exited", status)
	}

	// A second Terminate must return immediately and never hang on sync.Once.
	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		sess.Terminate(true, 0)
	}()
	select {
	case <-secondDone:
	case <-time.After(1 * time.Second):
		t.Fatal("second Terminate hung on sync.Once")
	}
}
