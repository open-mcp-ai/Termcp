package sftpengine

import (
	"bytes"
	"io"
	"net"
	"sync"
	"testing"
	"testing/synctest"

	pkgsftp "github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// eofChan answers the subsystem request, serves a valid VERSION, then reports
// EOF on the data stream — the state pkg/sftp reaches when the remote end closes
// the subsystem (or the server drops it) while the SSH transport stays up.
type eofChan struct {
	*bytes.Reader
	requests chan *ssh.Request
	once     sync.Once
}

func newEOFChan() *eofChan {
	return &eofChan{
		Reader:   bytes.NewReader([]byte{0, 0, 0, 5, 2, 0, 0, 0, 3}),
		requests: make(chan *ssh.Request),
	}
}

func (c *eofChan) SendRequest(string, bool, []byte) (bool, error) { return true, nil }
func (c *eofChan) Write(b []byte) (int, error)                    { return len(b), nil }
func (c *eofChan) Stderr() io.ReadWriter                          { return new(bytes.Buffer) }
func (c *eofChan) CloseWrite() error                              { return nil }
func (c *eofChan) Close() error {
	c.once.Do(func() { close(c.requests) })
	return nil
}

type eofConn struct {
	ssh.Conn
	next     ssh.Channel
	requests <-chan *ssh.Request
	opens    int
}

func (c *eofConn) OpenChannel(string, []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	c.opens++
	if c.opens == 1 {
		ch := newEOFChan()
		_ = ch.Close()
		return ch, ch.requests, nil
	}
	return c.next, c.requests, nil
}

type liveChan struct {
	net.Conn
}

func (c liveChan) SendRequest(string, bool, []byte) (bool, error) { return true, nil }
func (c liveChan) Stderr() io.ReadWriter                          { return new(bytes.Buffer) }
func (c liveChan) CloseWrite() error                              { return c.Close() }

func TestTerminatedSubsystemIsStillServedFromCache(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	server, err := pkgsftp.NewServer(peer)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve() }()
	requests := make(chan *ssh.Request)
	defer close(requests)
	conn := &eofConn{next: liveChan{client}, requests: requests}
	cli := &ssh.Client{Conn: conn}
	p := NewPool(nil)
	first, err := p.Get(t.Context(), "s1", cli)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.StatFile("."); err == nil {
		t.Fatal("expected connection loss")
	} else {
		t.Logf("first view reported: %v", err)
	}
	second, err := p.Get(t.Context(), "s1", cli)
	if err != nil {
		t.Fatal(err)
	}
	if second == first {
		t.Fatal("reused terminated engine")
	}
	if _, err := second.StatFile("."); err != nil {
		t.Fatalf("fresh stat: %v", err)
	}
	t.Log("stat succeeded on a fresh engine")
}

// rejectChan keeps its request stream open while answering NO to the subsystem.
// That is what a peer that refuses sftp but keeps the session alive looks like,
// and it is the case where pkg/sftp leaks the opened session.
type rejectChan struct {
	*bytes.Reader
	requests chan *ssh.Request
	once     sync.Once
}

func (c *rejectChan) SendRequest(string, bool, []byte) (bool, error) { return false, nil }
func (c *rejectChan) Write(b []byte) (int, error)                    { return len(b), nil }
func (c *rejectChan) Stderr() io.ReadWriter                          { return new(bytes.Buffer) }
func (c *rejectChan) CloseWrite() error                              { return nil }
func (c *rejectChan) Close() error {
	c.once.Do(func() { close(c.requests) })
	return nil
}

type rejectConn struct {
	ssh.Conn
	made *rejectChan
}

func (c *rejectConn) OpenChannel(string, []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	c.made = &rejectChan{
		Reader:   bytes.NewReader(nil),
		requests: make(chan *ssh.Request),
	}
	return c.made, c.made.requests, nil
}

// TestRejectedSubsystemLeavesChannelOpen pins the third defect: when the peer
// answers the subsystem request with NO, the session channel is never closed.
// Each retry opens another one, so a peer that rejects and holds keeps
// accumulating channels.
func TestRejectedSubsystemLeavesChannelOpen(t *testing.T) {
	// synctest waits for every SSH session goroutine to exit at the end.
	synctest.Test(t, func(t *testing.T) {
		conn := &rejectConn{}
		cli := &ssh.Client{Conn: conn}
		p := NewPool(nil)
		for i := range 10 {
			previous := conn.made
			if _, err := p.Get(t.Context(), "s1", cli); err == nil {
				t.Fatal("expected rejection")
			}
			if conn.made == previous {
				t.Fatal("retry did not open a new channel")
			}
			select {
			case <-conn.made.requests:
			default:
				t.Fatalf("rejected session %d left open", i)
			}
		}
	})
}
