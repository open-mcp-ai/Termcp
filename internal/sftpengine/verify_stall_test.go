package sftpengine

import (
	"bytes"
	"context"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
)

// A fake SSH channel that can be told to stall the subsystem request.
//
// The point of this fixture is to hold the handshake open at the ONE place
// pkgsftp.NewClient cannot time out: the reply to `subsystem sftp` never
// arrives. A real peer does exactly this when it is wedged.
type stallChan struct {
	*bytes.Reader
	requests chan *ssh.Request
	once     sync.Once
	unblock  chan struct{}
}

func newStallChan() *stallChan {
	// A well-formed SFTP v3 VERSION packet, so a peer that DOES answer gets a
	// working client. The stall is in the request reply, not in the data.
	return &stallChan{
		Reader:   bytes.NewReader([]byte{0, 0, 0, 5, 2, 0, 0, 0, 3}),
		requests: make(chan *ssh.Request),
		unblock:  make(chan struct{}),
	}
}

func (c *stallChan) SendRequest(string, bool, []byte) (bool, error) {
	<-c.unblock // never answers until cleanup
	return true, nil
}
func (c *stallChan) Write(b []byte) (int, error) { return len(b), nil }
func (c *stallChan) Stderr() io.ReadWriter       { return new(bytes.Buffer) }
func (c *stallChan) CloseWrite() error           { return nil }
func (c *stallChan) Close() error {
	c.once.Do(func() { close(c.requests) })
	return nil
}

type stallConn struct {
	ssh.Conn
	made *stallChan
}

func (c *stallConn) OpenChannel(string, []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	return c.made, c.made.requests, nil
}

// Wait until both callers are parked before cancelling. The virtual clock
// separates the cancellation bound from SSH setup and machine load.
func TestCancelledCallerStuckBehindStalledHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := &stallConn{made: newStallChan()}
		cli := &ssh.Client{Conn: conn}
		p := NewPool(nil)
		first := make(chan error, 1)
		go func() { _, err := p.Get(t.Context(), "s1", cli); first <- err }()
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		got := make(chan error, 1)
		go func() { _, err := p.Get(ctx, "s1", cli); got <- err }()
		synctest.Wait()
		cancel()
		select {
		case err := <-got:
			if err != context.Canceled {
				t.Errorf("second caller returned %v", err)
			}
		case <-time.After(100 * time.Millisecond):
			t.Error("cancelled waiter still blocked")
		}
		close(conn.made.unblock)
		if err := <-first; err != nil {
			t.Fatal(err)
		}
		_ = conn.made.Close()
	})
}

func TestSharedHandshakeDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := &stallConn{made: newStallChan()}
		p := NewPool(nil)
		start := time.Now()
		_, err := p.Get(t.Context(), "s1", &ssh.Client{Conn: conn})
		if err != context.DeadlineExceeded || time.Since(start) != 15*time.Second {
			t.Errorf("handshake returned %v after %v", err, time.Since(start))
		}
		if _, ok := p.m.Load("s1"); ok {
			t.Error("timeout stayed cached")
		}
		synctest.Wait()
		select {
		case <-conn.made.requests:
		default:
			t.Error("deadline left the SSH channel open")
		}
		close(conn.made.unblock)
		_ = conn.made.Close()
	})
}
