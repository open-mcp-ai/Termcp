package mcpbridge

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// flakyDialer refuses the first failures dials, then hands over to a real one —
// a host that spawns the bridge before the instance has bound its port.
func flakyDialer(failures int) (func(ctx context.Context, network, addr string) (net.Conn, error), *atomic.Int64) {
	var attempts atomic.Int64
	inner := &net.Dialer{}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if attempts.Add(1) <= int64(failures) {
			return nil, errors.New("dial tcp: connect: connection refused")
		}
		return inner.DialContext(ctx, network, addr)
	}, &attempts
}

// A bridge started before its instance must wait for the endpoint instead of
// dying on the first message: the first message a stdio client sends is always
// initialize, and a bridge that answers "connection refused" and exits leaves
// the client with a server that never comes back.
func TestReadyTimeoutWaitsForEndpoint(t *testing.T) {
	baseURL, _ := newMCPEndpoint(t)
	dial, attempts := flakyDialer(3)

	h := startBridge(t, Config{URL: baseURL, ReadyTimeout: 5 * time.Second, DialContext: dial})
	h.send(initMessage)
	reply := h.next(10 * time.Second)
	if reply["error"] != nil {
		t.Fatalf("initialize was answered with an error: %v", reply)
	}
	if got := attempts.Load(); got < 4 {
		t.Fatalf("the bridge dialled %d times; it never waited for the endpoint", got)
	}
}

// Without the wait the old behaviour stands: the first refused connection is
// terminal, so an embedder that has already checked readiness pays nothing.
func TestNoReadyTimeoutFailsFast(t *testing.T) {
	dial, _ := flakyDialer(1 << 30)

	h := startBridge(t, Config{URL: "http://127.0.0.1:1/stream", DialContext: dial})
	h.send(initMessage)
	reply := h.next(5 * time.Second)
	if reply["error"] == nil {
		t.Fatalf("a refused endpoint should answer with an error, got %v", reply)
	}
	if err := h.waitDead(5 * time.Second); err == nil {
		t.Fatal("a refused endpoint should end the bridge")
	}
}

// The deadline bounds how long a FAILURE takes to report. Nothing ever answers
// here, so the bridge must still give up and report, not wait forever.
func TestReadyTimeoutIsBounded(t *testing.T) {
	dial, _ := flakyDialer(1 << 30)

	h := startBridge(t, Config{URL: "http://127.0.0.1:1/stream", ReadyTimeout: 200 * time.Millisecond, DialContext: dial})
	h.send(initMessage)
	if err := h.waitDead(10 * time.Second); err == nil {
		t.Fatal("an endpoint that never answers should end the bridge")
	}
}
