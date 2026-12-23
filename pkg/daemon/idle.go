package daemon

import (
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultIdleTimeout is how long a daemon instance stays alive without any
// activity before it exits on its own. The bridge's long-lived GET stream and
// the web UI's WebSocket keep it alive while someone is connected.
const DefaultIdleTimeout = 30 * time.Second

// IdleWatcher fires a callback once the wrapped handler has seen no in-flight
// requests for a given duration. "In flight" spans the whole request, so
// handlers that block for a connection's lifetime — the webui WebSocket, the
// MCP SSE and streamable-HTTP GET streams — count as activity until the peer
// disconnects.
type IdleWatcher struct {
	timeout time.Duration
	fire    func()

	// Exempt, when set, marks requests that are served without touching the
	// in-flight count at all. Daemon management probes are exempt: a status
	// query reports on idleness, so it must never count as activity and keep
	// the instance alive. The predicate is daemon.IsProbe, which matches the
	// probe's whole request set — the daemon route and the /api.md fingerprint
	// it falls back to — not just a path.
	//
	// SET WITH SetExempt, NOT BY ASSIGNMENT: the countdown is already running when
	// the caller sets it, so a plain field is a write the timer goroutine never
	// sees. Exempt and Busy were both plain fields, and TestIdleWatcherHolds-
	// WhileABusyClientIsAttached was the first to set one while the timer was
	// firing — reported as a data race on the field, not on the behaviour.
	exempt atomic.Pointer[func(*http.Request) bool]

	// Busy, when set, is the second kind of presence: attached but between
	// requests. The in-flight count only sees requests in progress, so a client
	// that holds a session and no open stream — a streamable MCP client between
	// two calls — looked idle, and the instance exited under it. Asked when the
	// countdown expires; a true answer re-arms the timer instead of firing. It
	// is asked outside the state swap (the caller reads another package's
	// registry), so it must be quick and non-blocking.
	busy atomic.Pointer[func() bool]

	// THE FOUR FIELDS ARE ONE VALUE, published atomically. inFlight, the timer, the
	// generation and fired only ever change together — arming is "stop the old timer,
	// bump the generation, install a new one", and expiring is "no; or mark fired and
	// drop the timer". A mutex is one way to say that; an immutable snapshot swapped by
	// CompareAndSwap is the other, and it removes the two obligations a lock carries
	// (unlock on every path, run the fire callback outside it).
	state    atomic.Pointer[idleState]
	fireOnce sync.Once
}

// idleState is the watcher's state, written once per transition.
type idleState struct {
	inFlight int
	timer    *time.Timer
	gen      uint64 // bumped on every arm, so a spent timer can't fire early
	fired    bool
}

// load returns the current state, never nil.
func (w *IdleWatcher) load() *idleState {
	if st := w.state.Load(); st != nil {
		return st
	}
	return &idleState{}
}

// swap applies fn to the current state and publishes the result, retrying when
// another goroutine got there first. fn returns the timer it created (if any) so a
// losing attempt can stop it rather than leak a stray callback.
func (w *IdleWatcher) swap(fn func(*idleState) *time.Timer) *idleState {
	for {
		cur := w.state.Load()
		next := idleState{}
		if cur != nil {
			next = *cur
		}
		stray := fn(&next)
		if w.state.CompareAndSwap(cur, &next) {
			return &next
		}
		if stray != nil {
			stray.Stop()
		}
	}
}

// NewIdleWatcher returns a watcher for the given idle timeout. A timeout <= 0
// disables firing entirely. The countdown starts right away — a fresh instance
// has seen no activity yet — so a daemon nobody ever connects to still exits
// on its own.
func NewIdleWatcher(timeout time.Duration, fire func()) *IdleWatcher {
	w := &IdleWatcher{timeout: timeout, fire: fire}
	if timeout <= 0 {
		return w
	}
	// PUBLISH, THEN ARM — and the order is the bug this comment used to get backwards.
	//
	// "Arm, then publish" looks like it protects the reader, and it loses the countdown:
	// with a window shorter than the scheduler's first tick (the test uses 1ns) the timer
	// fires BEFORE the Store runs, expire() finds no state, publishes a zero one (gen 0),
	// and the generation it was created with no longer matches — so it neither fires nor
	// leaves the watcher armed. A daemon created that way never exits on its own, which is
	// the one thing this type exists to do.
	//
	// Published first, expire(1) always finds gen 1 and can only do the right thing: fire,
	// or record that activity arrived.
	w.state.Store(&idleState{gen: 1})
	w.swap(func(st *idleState) *time.Timer {
		if st.fired || st.inFlight != 0 {
			// The window elapsed before it was armed: nothing left to count down.
			return nil
		}
		t := time.AfterFunc(timeout, func() { w.expire(1) })
		st.timer = t
		return t
	})
	return w
}

// SetExempt installs the predicate that marks requests served without counting as
// activity. Safe to call at any time: the countdown may already be running.
func (w *IdleWatcher) SetExempt(fn func(*http.Request) bool) {
	if fn == nil {
		w.exempt.Store(nil)
		return
	}
	w.exempt.Store(&fn)
}

// SetBusy installs the presence predicate asked when the countdown expires.
func (w *IdleWatcher) SetBusy(fn func() bool) {
	if fn == nil {
		w.busy.Store(nil)
		return
	}
	w.busy.Store(&fn)
}

func (w *IdleWatcher) exempts(r *http.Request) bool {
	if p := w.exempt.Load(); p != nil {
		return (*p)(r)
	}
	return false
}

func (w *IdleWatcher) isBusy() bool {
	if p := w.busy.Load(); p != nil {
		return (*p)()
	}
	return false
}

// Track wraps next with the in-flight count. Wrap the outermost handler so no
// request path bypasses the count; requests the Exempt predicate claims are
// passed through uncounted.
func (w *IdleWatcher) Track(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if w.exempts(r) {
			next.ServeHTTP(rw, r)
			return
		}
		w.enter()
		defer w.leave()
		next.ServeHTTP(rw, r)
	})
}

func (w *IdleWatcher) enter() {
	w.swap(func(st *idleState) *time.Timer {
		st.inFlight++
		if st.timer != nil {
			st.timer.Stop()
			st.timer = nil
		}
		return nil
	})
}

func (w *IdleWatcher) leave() {
	w.swap(func(st *idleState) *time.Timer {
		st.inFlight--
		if st.inFlight == 0 && !st.fired && w.timeout > 0 && st.timer == nil {
			st.gen++
			t := time.AfterFunc(w.timeout, func() { w.expire(st.gen) })
			st.timer = t
			return t
		}
		return nil
	})
}

func (w *IdleWatcher) expire(gen uint64) {
	// ASKED BEFORE THE SWAP: Busy reads another package's registry, and the swap is
	// a compare-and-swap retry loop that must hold memory operations only.
	busy := w.isBusy()
	st := w.swap(func(st *idleState) *time.Timer {
		// A SPENT TIMER IS RECOGNISED, NOT ASSERTED: the generation it was created
		// with no longer matches, or activity arrived, or it already fired. Reporting
		// that by leaving the state untouched is what makes the retry loop safe.
		if st.fired || st.inFlight != 0 || gen != st.gen {
			return nil
		}
		if busy {
			// ATTACHED BUT QUIET IS NOT IDLE: the window starts over.
			st.gen++
			t := time.AfterFunc(w.timeout, func() { w.expire(st.gen) })
			st.timer = t
			return t
		}
		st.timer = nil
		st.fired = true
		return nil
	})
	// THE CALLBACK RUNS OUTSIDE ANY LOCK, and only the transition that flipped
	// `fired` from false to true calls it: a losing attempt saw fired already true
	// or saw the generation bump, and neither sets this flag.
	if st.fired && st.gen == gen && st.inFlight == 0 {
		w.fireOnce.Do(w.fire)
	}
}
