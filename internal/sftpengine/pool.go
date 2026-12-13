// Package sftpengine keeps one SFTP subsystem per session so a file operation does
// not pay for a new one on every call.
package sftpengine

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	pkgsftp "github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/internal/sftp"
)

// Pool keeps one SFTP engine per session, keyed by the canonical session id.
//
// WHY THIS EXISTS (issue #244). Every file handler on both entrances — the MCP/REST
// tool surface and the Web UI's file panel — used to call `sftp.NewClient` and close it
// when the handler returned. That pays three round trips before the operation sends a
// single byte of its own: the SSH channel open, the subsystem request, and the SFTP
// INIT/VERSION handshake. Measured against an in-process server with a 350ms round trip
// injected, the engine costs 526ms and an 894-byte upload costs 879ms — so on the small
// writes the issue reports, opening the pipe was most of the wall clock, and it was paid
// again on every call.
//
// WHAT THIS DOES NOT FIX, because the measurement says so rather than the issue's
// hypothesis: the per-operation round trips. A whole-file write is OPEN (a temporary
// sibling), WRITE, CLOSE, RENAME — five requests measured, the price of an atomic
// write. And the chunking the issue blames never applied below 32 KiB: an 894-byte body
// is already ONE WRITE. Pipelining is not available either — UseConcurrentWrites splits
// by 32 KiB packet, so a sub-packet file has one request to overlap (measured: 1 MiB
// sequential 5.45s, concurrent 4.94s, over a 100ms round trip). Bulk transfer over a
// high-latency link belongs on the upload URL or scp, not the control channel.
//
// SCOPE. A `use` target's transport is NOT pooled: its lease is request-scoped, so a
// cached engine would hand a later call a transport that has already been released — a
// correctness bug traded for a latency win. A `use` file call still opens and closes
// its own engine.
// ZERO MUTEXES (AGENTS.md rule 5: "并发单飞用 channel 广播"). One entry per key in
// a sync.Map, and the single-flight is the entry's own `ready` channel.
type Pool struct {
	m sync.Map // sessionID string -> *entry
}

// entry is one session's engine, or the attempt to build one. `ready` closes when that
// attempt finishes, so concurrent calls for the same session share a single handshake
// instead of racing two — the single-flight shape TransportPool uses.
//
// The view is cached beside the SSH client it rides: handing out the SAME view is what
// makes "did these calls share one engine" a pointer comparison rather than an
// inference from a clock.
type entry struct {
	terminated atomic.Bool
	ready      chan struct{}
	sshCli     *ssh.Client
	view       *sftp.Client
	err        error
}

// NewPool returns a pool that evicts a session's engine when the session goes DEAD —
// the same hook forwards and peers use, and what keeps the map bounded: a daemon that
// has served a thousand sessions holds none of their subsystems.
func NewPool(mgr *session.Manager) *Pool {
	p := &Pool{}
	if mgr != nil {
		mgr.AddOnDeadHook(p.Forget)
	}
	return p
}

// Get returns the session's SFTP engine as a shared view, opening it once.
//
// The returned Client MUST NOT be relied on as owned: its Close is a no-op (see
// sftp.Shared), because the engine's lifetime is the session's, not the call's. That is
// deliberate — a dozen call sites already say `defer sftpCli.Close()`, and the dangerous
// version of this change (one caller closing an engine another is using) is made
// impossible to write rather than merely discouraged.
func (p *Pool) Get(ctx context.Context, sessionID string, sshCli *ssh.Client) (*sftp.Client, error) {
	if p == nil {
		return sftp.NewClient(sshCli)
	}
	retried := false
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v, loaded := p.m.Load(sessionID)
		if !loaded {
			candidate := &entry{ready: make(chan struct{}), sshCli: sshCli}
			v, loaded = p.m.LoadOrStore(sessionID, candidate)
			if !loaded {
				go p.connect(sessionID, candidate)
			}
		}
		e := v.(*entry)
		if e.sshCli != sshCli {
			p.m.CompareAndDelete(sessionID, e)
			continue
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-e.ready:
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if loaded && e.err == nil && e.terminated.Load() {
				p.m.CompareAndDelete(sessionID, e)
				if retried {
					return nil, pkgsftp.ErrSSHFxConnectionLost
				}
				retried = true
				continue
			}
			return e.view, e.err
		}
	}
}

// The attempt belongs to the session. Even the caller that installed the
// entry can stop waiting without cancelling other callers' handshake.
func (p *Pool) connect(id string, e *entry) {
	// Stop elects one publisher. A late constructor owns only its local result.
	conn := &attemptConn{Conn: e.sshCli.Conn, terminated: &e.terminated}
	timer := time.AfterFunc(15*time.Second, func() {
		e.err = context.DeadlineExceeded
		p.m.CompareAndDelete(id, e)
		close(e.ready)
		conn.abort()
	})
	engine, err := pkgsftp.NewClient(&ssh.Client{Conn: conn})
	if !timer.Stop() {
		if engine != nil {
			_ = engine.Close()
		}
		return
	}
	if err != nil {
		e.err = err
		p.m.CompareAndDelete(id, e)
	} else {
		e.view = sftp.Shared(engine)
	}
	close(e.ready)
}

// attemptConn observes only the session opened by NewClient. The transport
// stays usable by other channels even when this attempt times out.
type attemptConn struct {
	ssh.Conn
	terminated *atomic.Bool
	channel    atomic.Pointer[engineChannel]
	expired    atomic.Bool
}

func (c *attemptConn) OpenChannel(kind string, data []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	ch, requests, err := c.Conn.OpenChannel(kind, data)
	if err != nil {
		return nil, nil, err
	}
	tracked := &engineChannel{Channel: ch, terminated: c.terminated}
	c.channel.Store(tracked)
	if c.expired.Load() {
		c.abort()
		return nil, nil, context.DeadlineExceeded
	}
	return tracked, requests, nil
}

func (c *attemptConn) abort() {
	c.expired.Store(true)
	if ch := c.channel.Swap(nil); ch != nil {
		_ = ch.Close()
	}
}

// pkg/sftp's receive loop closes stdin before broadcasting connection
// loss. Observe that edge synchronously so a retry cannot outrun Wait.
type engineChannel struct {
	ssh.Channel
	terminated *atomic.Bool
}

func (ch *engineChannel) CloseWrite() error {
	ch.terminated.Store(true)
	return ch.Channel.CloseWrite()
}

// Forget drops a session's engine. The SSH transport is closed by the same shutdown and
// the subsystem dies with it; closing the engine here would race a call still using it.
func (p *Pool) Forget(sessionID string) {
	if p == nil {
		return
	}
	p.m.Delete(sessionID)
}
