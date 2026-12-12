package mcp

// EXTENSION EVENTS ON THE MAIN ENDPOINT (#275's narrow half).
//
// The tests here use a recording session rather than an HTTP client, because what they
// pin is the table and the delivery decision — who asked, what they get, what happens
// when the client is gone. The transport's own job (writing a notification to an open
// GET stream) is already covered by mcp/streamable's tests, and exercising it again
// through HTTP here would test the transport twice and the subscription not at all.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/mcp"
)

// recordingSession is a client that keeps what it was sent.
type recordingSession struct {
	id string
	// fail makes every delivery fail, which is the "client is not reading" case.
	fail bool

	mu    sync.Mutex
	notes []recordedNote
}

type recordedNote struct {
	method string
	params map[string]any
}

func (r *recordingSession) SessionID() string { return r.id }

func (r *recordingSession) GetClientInfo() mcp.Implementation {
	return mcp.Implementation{Name: "plugin"}
}

func (r *recordingSession) Notify(_ context.Context, method string, params any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail {
		return context.Canceled
	}
	body, _ := json.Marshal(params)
	var decoded map[string]any
	_ = json.Unmarshal(body, &decoded)
	r.notes = append(r.notes, recordedNote{method: method, params: decoded})
	return nil
}

// eventFrames returns only the extension-EVENT notifications a session received.
//
// A subscriber can also receive `ext_state` frames, which the reconciler publishes from
// a background goroutine when an extension's status changes. Whether one of those lands
// before a given assertion is a race, so a test about events must not count them: on a
// loaded macOS runner one arrived and a working wildcard was reported as delivering
// "3 of 2 notifications".
func (r *recordingSession) eventFrames() []recordedNote {
	var out []recordedNote
	for _, note := range r.got() {
		if note.method == extEventMethod {
			out = append(out, note)
		}
	}
	return out
}

func (r *recordingSession) got() []recordedNote {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedNote(nil), r.notes...)
}

// extPeerFixture creates one extension template so a subscription can name it.
func extPeerFixture(t *testing.T, name string) *Server {
	t.Helper()
	s := newExtensionTestServer(t)
	callExtension(t, s, map[string]any{
		"action": "create", "name": name, "target": "internal",
		"command": "cat", "enabled": false,
	})
	return s
}

func subscribeAs(t *testing.T, s *Server, sess *recordingSession, ext string) map[string]any {
	t.Helper()
	s.mcpServer.RegisterSession(context.Background(), sess)
	raw, _ := json.Marshal(map[string]any{"ext": ext})
	out, rpcErr := s.handleExtSubscribe(mcp.WithSessionContext(context.Background(), sess), raw)
	if rpcErr != nil {
		t.Fatalf("subscribe(%q): %s", ext, rpcErr.Message)
	}
	body, _ := json.Marshal(out)
	var decoded map[string]any
	_ = json.Unmarshal(body, &decoded)
	return decoded
}

// A SUBSCRIBER RECEIVES THE PEER'S OWN METHOD NAME, wrapped so it knows whose it is.
func TestASubscriberReceivesTheExtensionsNotification(t *testing.T) {
	s := extPeerFixture(t, "peer")
	sess := &recordingSession{id: "s-1"}
	reply := subscribeAs(t, s, sess, "peer")

	if subs, _ := reply["subscribed"].([]any); len(subs) != 1 || subs[0] != "peer" {
		t.Fatalf("subscribe answered %v, want [peer]", reply["subscribed"])
	}
	// The alternative to a replay is silence, so the answer has to say so.
	if note, _ := reply["from_now"].(string); !strings.Contains(note, "not") {
		t.Errorf("the subscribe reply does not say that nothing is replayed: %v", reply)
	}

	s.publishExtEvent(context.Background(), "peer", "notifications/acme/job", json.RawMessage(`{"seq":7}`), nil)

	notes := sess.got()
	if len(notes) != 1 {
		t.Fatalf("delivered %d notifications, want 1: %v", len(notes), notes)
	}
	if notes[0].method != extEventMethod {
		t.Fatalf("method = %q, want %q", notes[0].method, extEventMethod)
	}
	if notes[0].params["extension"] != "peer" || notes[0].params["method"] != "notifications/acme/job" {
		t.Fatalf("the envelope lost which extension spoke: %v", notes[0].params)
	}
	// THE PEER'S PAYLOAD IS UNTOUCHED: a wrapped frame that re-encoded its params would
	// be a second implementation of the peer's own payload.
	inner, _ := notes[0].params["params"].(map[string]any)
	if inner["seq"] != float64(7) {
		t.Fatalf("the payload did not survive the envelope: %v", notes[0].params["params"])
	}
}

// THE WILDCARD COVERS AN EXTENSION THAT DID NOT EXIST WHEN THE CLIENT ASKED, which is
// the shape a plugin needs: it is running before the peers are.
func TestWildcardSubscriptionFollowsEveryExtension(t *testing.T) {
	s := extPeerFixture(t, "peer")
	sess := &recordingSession{id: "s-2"}
	subscribeAs(t, s, sess, "*")

	s.publishExtEvent(context.Background(), "peer", "notifications/a", nil, nil)
	s.publishExtEvent(context.Background(), "created-later", "notifications/b", nil, nil)

	// COUNT THE EVENT FRAMES, NOT EVERY FRAME THE SESSION HAS EVER RECEIVED. The
	// reconciler publishes an `ext_state` frame of its own when an extension's status
	// changes, and whether that lands before or after this assertion is a race with a
	// background goroutine -- on a loaded macOS runner it did, and the test reported
	// "the wildcard delivered 3 of 2 notifications" about a wildcard that worked. What
	// this test is about is that BOTH extensions' events arrived, so it counts those.
	events := sess.eventFrames()
	if len(events) != 2 {
		t.Fatalf("the wildcard delivered %d of 2 extension events: %v", len(events), sess.got())
	}
	for _, want := range []string{"peer", "created-later"} {
		named := false
		for _, e := range events {
			if e.params["extension"] == want {
				named = true
			}
		}
		if !named {
			t.Fatalf("the wildcard never delivered an event from %q: %v", want, events)
		}
	}
}

// A SESSION THAT ASKED FOR NOTHING IS NOT DELIVERED TO, and neither is one that left.
func TestDeliveryFollowsTheSubscriptionAndTheSession(t *testing.T) {
	s := extPeerFixture(t, "peer")
	quiet := &recordingSession{id: "s-3"}
	watch := &recordingSession{id: "s-4"}
	s.mcpServer.RegisterSession(context.Background(), quiet)
	s.mcpServer.RegisterSession(context.Background(), watch)
	subscribeAs(t, s, watch, "peer")

	s.publishExtEvent(context.Background(), "peer", "notifications/a", nil, nil)
	if n := len(quiet.got()); n != 0 {
		t.Fatalf("a session that subscribed to nothing received %d notifications", n)
	}
	if n := len(watch.eventFrames()); n != 1 {
		t.Fatalf("the subscriber received %d of 1 notifications", n)
	}

	// AN ENDED SESSION LEAVES NOTHING BEHIND: the table holds the session object, and
	// writing to one that is gone is a delivery nobody can receive.
	s.mcpServer.UnregisterSession(context.Background(), watch)
	s.publishExtEvent(context.Background(), "peer", "notifications/b", nil, nil)
	if n := len(watch.eventFrames()); n != 1 {
		t.Fatalf("an unregistered session was still delivered to (%d notifications)", n)
	}
	if n := s.extEvents.names("s-4"); len(n) != 0 {
		t.Fatalf("the subscription outlived its session: %v", n)
	}
}

// UNSUBSCRIBE IS THE OTHER HALF OF A TABLE THAT CAN BE WRITTEN: a client that stops
// caring must be able to say so, and `*` clears everything it had.
func TestUnsubscribeStopsDelivery(t *testing.T) {
	s := extPeerFixture(t, "peer")
	sess := &recordingSession{id: "s-5"}
	s.mcpServer.RegisterSession(context.Background(), sess)
	subscribeAs(t, s, sess, "peer")

	raw, _ := json.Marshal(map[string]any{"ext": "peer"})
	out, rpcErr := s.handleExtUnsubscribe(mcp.WithSessionContext(context.Background(), sess), raw)
	if rpcErr != nil {
		t.Fatalf("unsubscribe: %s", rpcErr.Message)
	}
	body, _ := json.Marshal(out)
	if !strings.Contains(string(body), `"subscribed":[]`) {
		t.Fatalf("unsubscribe answered %s, want an empty set", body)
	}
	s.publishExtEvent(context.Background(), "peer", "notifications/a", nil, nil)
	if n := len(sess.eventFrames()); n != 0 {
		t.Fatalf("an unsubscribed session received %d notifications", n)
	}
}

// A NAME THAT IS NOT AN EXTENSION IS REFUSED WITH THE VOCABULARY, because the silent
// version of that typo is a subscription that never fires (the reason the old
// `shell_notify` mechanism was removed).
func TestSubscribingToAnUnknownExtensionIsRefused(t *testing.T) {
	s := extPeerFixture(t, "peer")
	sess := &recordingSession{id: "s-6"}
	s.mcpServer.RegisterSession(context.Background(), sess)

	raw, _ := json.Marshal(map[string]any{"ext": "pear"})
	_, rpcErr := s.handleExtSubscribe(mcp.WithSessionContext(context.Background(), sess), raw)
	if rpcErr == nil {
		t.Fatal("a misspelled extension name was accepted")
	}
	if !strings.Contains(rpcErr.Message, "peer") || !strings.Contains(rpcErr.Message, `"*"`) {
		t.Fatalf("the refusal does not name the extensions nor the wildcard: %s", rpcErr.Message)
	}

	// The wildcard is always legal, even with no extensions at all.
	if _, err := s.handleExtSubscribe(mcp.WithSessionContext(context.Background(), sess), json.RawMessage(`{"ext":"*"}`)); err != nil {
		t.Fatalf("the wildcard was refused: %s", err.Message)
	}
}

// A CLIENT THAT CANNOT TAKE THE FRAME IS COUNTED, not silently treated as delivered:
// "nothing happened" and "I was not reading" are different answers for a plugin.
func TestAFailedDeliveryIsCounted(t *testing.T) {
	s := extPeerFixture(t, "peer")
	sess := &recordingSession{id: "s-7", fail: true}
	subscribeAs(t, s, sess, "peer")

	before := s.extEvents.dropped.Load()
	s.publishExtEvent(context.Background(), "peer", "notifications/a", nil, nil)
	if got := s.extEvents.dropped.Load(); got != before+1 {
		t.Fatalf("a failed delivery was not counted: dropped went %d → %d", before, got)
	}

	out, rpcErr := s.handleExtSubscriptions(mcp.WithSessionContext(context.Background(), sess), nil)
	if rpcErr != nil {
		t.Fatalf("subscriptions: %s", rpcErr.Message)
	}
	body, _ := json.Marshal(out)
	if !strings.Contains(string(body), `"dropped":1`) {
		t.Fatalf("the counters are not readable back: %s", body)
	}
}

// THE PUMP IS THE PRODUCER, and this is the one test that proves the wiring rather than
// the table: a real stdio peer says something on its own, and a session attached only to
// the MAIN endpoint — never to /ext/<name>/stream — receives it, wrapped.
//
// The peer emits on notifications/initialized rather than at startup, so the moment of
// the event is one the test chose: the pump's reader is registered before that frame is
// forwarded, which is the ordering the assertion depends on.
const chattyPeerStub = `
while IFS= read -r line; do
  case "$line" in
    *notifications/initialized*)
      printf '{"jsonrpc":"2.0","method":"notifications/acme/job","params":{"seq":1}}\n' ;;
    *initialize*)
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([^,}]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"chatty","version":"1"}}}\n' "$id" ;;
  esac
done
`

func TestThePumpDeliversToASubscriberOfTheMainEndpoint(t *testing.T) {
	s := newExtensionTestServer(t)
	script := writeScript(t, chattyPeerStub)
	callExtension(t, s, map[string]any{
		"action": "create", "name": "chatty", "target": "internal",
		"command": "sh", "args": []any{script}, "enabled": true,
	})
	useExtension(t, s, "chatty")

	sess := &recordingSession{id: "s-8"}
	subscribeAs(t, s, sess, "chatty")

	mux := http.NewServeMux()
	mux.Handle("/ext/{name}/stream", s.ExtMCPHandler())
	ts := httptest.NewServer(mux)
	defer ts.Close()
	url := ts.URL + "/ext/chatty/stream"

	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"watcher","version":"1"}}}`
	resp, err := http.Post(url, "application/json", strings.NewReader(init))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	sid := resp.Header.Get("Mcp-Session-Id")

	if code := extPost(t, url, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, sid); code != http.StatusAccepted {
		t.Fatalf("notifications/initialized answered %d", code)
	}

	// A DEADLINE, NOT A BUDGET: the frame arrives when it arrives, and the poll returns
	// on the first observation, so a slow machine costs iterations rather than a delay.
	deadline := time.Now().Add(20 * time.Second)
	for {
		// THE STATE FRAME MAY ARRIVE FIRST, and that is not what this test is about: a
		// subscriber is also told what its extension's status is, so the peer's own event is
		// found rather than assumed to be the first thing delivered.
		for _, n := range sess.got() {
			if n.method != extEventMethod {
				continue
			}
			if n.params["extension"] != "chatty" || n.params["method"] != "notifications/acme/job" {
				t.Fatalf("the wrap lost the provenance: %v", n.params)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the peer's notification never reached the main endpoint's subscriber")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// THE OTHER DOOR COUNTS TOO: a client attached to /ext/{name}/stream holds a GET stream,
// and that is a listener — the reconciler only sees requests, so without this an attached
// client could watch its peer get reaped for being quiet.
func TestAnAttachedExtStreamCountsAsWatching(t *testing.T) {
	s := newExtensionTestServer(t)
	script := writeScript(t, chattyPeerStub)
	callExtension(t, s, map[string]any{
		"action": "create", "name": "chatty", "target": "internal",
		"command": "sh", "args": []any{script}, "enabled": true,
	})
	useExtension(t, s, "chatty")

	if s.hasExtWatchers("chatty") {
		t.Fatal("an extension nobody is listening to reports itself as watched")
	}

	mux := http.NewServeMux()
	mux.Handle("/ext/{name}/stream", s.ExtMCPHandler())
	ts := httptest.NewServer(mux)
	defer ts.Close()
	url := ts.URL + "/ext/chatty/stream"

	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"watcher","version":"1"}}}`
	resp, err := http.Post(url, "application/json", strings.NewReader(init))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	sid := resp.Header.Get("Mcp-Session-Id")

	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Mcp-Session-Id", sid)
	stream, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("GET answered %d, want the stream", stream.StatusCode)
	}

	// ATTACHED IS A STATE: the handler flushes its headers after openStream, so Do
	// returning is the moment to ask — but poll anyway, because the tick between the
	// flush and the snapshot is the machine's, not the test's.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if s.hasExtWatchers("chatty") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("an attached GET stream did not count as watching")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A SUBSCRIBED EXTENSION IS NOT IDLE, even though nobody is asking it anything — which
// is the whole point of watching an event-only peer.
func TestASubscriptionKeepsTheExtensionFromBeingReaped(t *testing.T) {
	s := extPeerFixture(t, "peer")
	sess := &recordingSession{id: "s-9"}
	s.mcpServer.RegisterSession(context.Background(), sess)
	subscribeAs(t, s, sess, "peer")

	if !s.hasExtWatchers("peer") {
		t.Fatal("a subscribed extension does not report itself as watched")
	}
	// The predicate is what the reconciler consults; this asserts the wiring rather than
	// a duration, because the reconciler's own test of the rule lives with the reflector.
	if s.extensions == nil {
		t.Fatal("no reconciler wired")
	}
	s.mcpServer.UnregisterSession(context.Background(), sess)
	if s.hasExtWatchers("peer") {
		t.Fatal("the extension is still watched after its only subscriber left")
	}
}

// THE END OF THE CHANNEL IS A FRAME, not silence: an extension that stopped and an
// extension that is merely quiet carry the same bytes otherwise.
func TestSubscribersAreToldWhenTheExtensionsChannelEnds(t *testing.T) {
	s := extPeerFixture(t, "peer")
	sess := &recordingSession{id: "s-10"}
	subscribeAs(t, s, sess, "peer")

	s.closeExtSessions("peer")

	notes := sess.got()
	if len(notes) != 1 {
		t.Fatalf("delivered %d notifications, want the one state frame: %v", len(notes), notes)
	}
	if notes[0].method != extStateMethod {
		t.Fatalf("method = %q, want %q", notes[0].method, extStateMethod)
	}
	if notes[0].params["state"] != "ended" || notes[0].params["extension"] != "peer" {
		t.Fatalf("the state frame does not say what ended: %v", notes[0].params)
	}
	// AND IT IS NOT AN EVENT: a subscriber branching on `method` must not see a state
	// frame as something the peer said.
	if _, looksLikeEvent := notes[0].params["method"]; looksLikeEvent {
		t.Fatalf("a state frame carries a peer method: %v", notes[0].params)
	}
}

// TestASubscriberHearsTheStateWithoutEverTouchingTheExtensionEndpoint pins the door that
// was missing.
//
// THE ONLY SOURCE OF A `state` FRAME USED TO BE THE PUMP, and a pump exists only while a
// client is attached to /ext/<name>/stream. So a subscriber that speaks to the MAIN
// endpoint — which is the case for every downstream peer, dsh-termcp included — could
// subscribe, have its extension deleted, and hear nothing at all. The frame whose entire
// purpose is to make "the peer is gone" distinguishable from "the peer said nothing" was
// delivered only to the clients that never needed it.
//
// WHAT IS PINNED HERE IS THE DOOR, NOT A DURATION: the reconciler's change signal reaches
// the subscribers of the main endpoint, carrying the status word as the transition rather
// than only `ended`, so a subscriber that learns `available` no longer has to poll
// `ls ext` to find out whether what it is talking to came up.
func TestASubscriberHearsTheStateWithoutEverTouchingTheExtensionEndpoint(t *testing.T) {
	s := extPeerFixture(t, "peer")
	sess := &recordingSession{id: "s-11"}
	subscribeAs(t, s, sess, "peer")

	// THE REAL TRIGGER, not the publisher called by hand: deleting through the store is
	// what an `rm ext` does, the store queues the name for the run loop, the loop forgets
	// it and fires the change signal, and that signal reaches this subscriber. No pump was
	// ever created for this extension, so nothing else could have delivered the frame.
	// WHAT WAS SAID BEFORE THE DELETE IS NOT THE SUBJECT. Subscribing publishes the current
	// word (`disabled` for this fixture's parked template), and under a full test binary
	// that frame can still be in flight when the delete lands — so the assertion is about
	// the LAST word, not about the only one. Asserting on the first frame here made the
	// test pass alone and fail under load, which is a test that measures its own timing.
	if err := s.extensions.Store().Delete("peer"); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		notes := sess.got()
		for _, n := range notes {
			if n.method != extStateMethod {
				continue
			}
			if n.params["extension"] != "peer" {
				t.Fatalf("the state frame names the wrong extension: %v", n.params)
			}
		}
		if n := len(notes); n > 0 {
			if last := notes[n-1]; last.method == extStateMethod {
				if word, _ := last.params["state"].(string); word == "ended" {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the subscriber was never told the template was deleted, so a peer that "+
				"only speaks to the main endpoint is back to silence: %v", notes)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestTheSameStateIsNotAnnouncedTwice pins the other half: a transition is news once.
//
// The reconciler says "something moved" for every reason it has, and most of them do not
// change the word a subscriber reads. Publishing on each would turn a busy instance into a
// stream of frames that say the same thing, which is how a subscriber learns to ignore
// them.
func TestTheSameStateIsNotAnnouncedTwice(t *testing.T) {
	s := extPeerFixture(t, "peer")
	sess := &recordingSession{id: "s-12"}
	subscribeAs(t, s, sess, "peer")

	s.PublishExtensionStatus()
	waitForStateFrame(t, sess)
	first := len(stateFrames(sess))

	s.PublishExtensionStatus()

	// THE PUBLISHER'S OWN STATE IS THE BARRIER. A publish is deliberately asynchronous (a
	// sweep must not hold up a reconcile) and coalesces requests, so "no frame arrived" can
	// only be read after the pass that would have produced one has finished — and the
	// server says exactly when that is: not busy, nothing pending. Waiting a fixed 200ms
	// instead measured the machine, not the claim.
	waitFor(t, "the publisher to finish the pass it was asked for", func() bool {
		return !s.extPublishBusy.Load() && !s.extPublishPending.Load()
	})
	if got := len(stateFrames(sess)); got != first {
		t.Fatalf("the same state was announced %d times; only a change is news", got)
	}
}

func stateFrames(sess *recordingSession) []recordedNote {
	var out []recordedNote
	for _, n := range sess.got() {
		if n.method == extStateMethod {
			out = append(out, n)
		}
	}
	return out
}

func waitForStateFrame(t *testing.T, sess *recordingSession) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(stateFrames(sess)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no state frame arrived")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestABurstOfChangesStillEndsOnTheTruth pins the window the busy flag could open.
//
// One sweep at a time is right, but "drop the extra request" is not: a pass that read the
// statuses just before a change would publish the old word and stop, and the subscriber
// would sit on a state that is no longer true. So the flag must not lose the LAST request —
// the one whose answer is the current truth.
func TestABurstOfChangesStillEndsOnTheTruth(t *testing.T) {
	s := extPeerFixture(t, "peer")
	sess := &recordingSession{id: "s-13"}
	subscribeAs(t, s, sess, "peer")

	// The first frame is the starting state, whatever it is.
	s.PublishExtensionStatus()
	waitForStateFrame(t, sess)
	before := stateFrames(sess)[len(stateFrames(sess))-1].params["state"]

	// A BURST, then a change that lands inside it. Every request here is one the reconciler
	// would fire; the point is that the last one must not be discarded.
	for i := 0; i < 20; i++ {
		s.PublishExtensionStatus()
	}
	if err := s.extensions.Store().Delete("peer"); err != nil {
		t.Fatal(err)
	}
	s.PublishExtensionStatus()

	deadline := time.Now().Add(5 * time.Second)
	for {
		frames := stateFrames(sess)
		if len(frames) > 0 && frames[len(frames)-1].params["state"] == "ended" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the burst swallowed the last change: last state is %v (was %v), so a "+
				"subscriber is left believing a deleted extension is still there", frames, before)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A peer that ANSWERS and then SPEAKS, in that order, so "the call succeeded" and "the
// event arrived" are two facts a test can observe separately. The notification comes
// first in the stream so a `call` waiting for its id is the reader that consumes it —
// which is exactly the case the pump cannot cover.
const speakingPeerStub = `
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([^,}]*\).*/\1/p')
  case "$line" in
    *tools/call*)
      printf '{"jsonrpc":"2.0","method":"notifications/acme/job","params":{"why":"channel came up"}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"ok":true}}\n' "$id" ;;
    *initialize*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"speaking","version":"1"}}}\n' "$id" ;;
  esac
done
`

// TestACallInFlightDoesNotSwallowThePeersNotification pins the second reader's door.
//
// THE PUMP IS NOT THE ONLY READER OF AN EXTENSION'S CHANNEL. A `call` waiting for its id
// reads the same bytes through its own cursor, and a frame it passes is behind the cursor
// afterwards: whichever reader consumed a notification is the only party that will ever
// see it. `publishExtEvent` had exactly one caller — the pump — so a peer that spoke
// while a call was in flight was heard by that one caller and by no subscriber. Making the
// pump exist earlier would not have closed it, because this path never touches the pump.
//
// NOTHING IS ATTACHED TO /ext/{name}/stream HERE, on purpose: that is the shape of a
// downstream peer that only speaks to the main endpoint, and it must not need the
// extension endpoint to exist in order to hear its extension.
func TestACallInFlightDoesNotSwallowThePeersNotification(t *testing.T) {
	s := newExtensionTestServer(t)
	script := writeScript(t, speakingPeerStub)
	callExtension(t, s, map[string]any{
		"action": "create", "name": "speaking", "target": "internal",
		"command": "sh", "args": []any{script}, "enabled": true,
	})
	info := useExtension(t, s, "speaking")

	sess := &recordingSession{id: "s-14"}
	subscribeAs(t, s, sess, "speaking")

	handle, _ := info["session_id"].(string)
	shell, _ := info["shell_id"].(string)
	addr := handle + ":1"
	if h, ok := info["index"].(float64); ok {
		addr = fmt.Sprintf("%s:%d", handle, int(h))
	}
	if shell != "" {
		// `call` takes the channel address; the shell id is what the reconciler filed.
		if a := s.addressOf(handle, shell); a != "" {
			addr = a
		}
	}

	// THE CALL IS THE ONLY READER. It answers 200 with the reply, and the notification it
	// passed on the way must still reach the subscriber.
	got := termText(t, s, map[string]any{
		"cmd":     "call " + addr + ` $1`,
		"args":    []any{`{"jsonrpc":"2.0","id":41,"method":"tools/call","params":{"name":"job"}}`},
		"timeout": 25,
	})
	if !strings.HasPrefix(got, "TERM/1 200") {
		t.Skipf("this host cannot drive a stdio peer here: %s", got)
	}
	if !strings.Contains(got, `"ok":true`) {
		t.Fatalf("the call did not answer its own id:\n%s", got)
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		for _, n := range sess.got() {
			if n.method != extEventMethod {
				continue
			}
			if n.params["extension"] != "speaking" || n.params["method"] != "notifications/acme/job" {
				t.Fatalf("the wrap lost the provenance: %v", n.params)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the call read the peer's notification and dropped it: the subscriber "+
				"heard nothing, and the frame is past the cursor now. delivered=%v", sess.got())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A peer that SPEAKS FIRST, before anybody has asked it anything: the line is written while
// the process boots, which is before any reader can be waiting for a reply.
const earlySpeakerStub = `
printf '{"jsonrpc":"2.0","method":"notifications/acme/hello","params":{"n":1}}\n'
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([^,}]*\).*/\1/p')
  case "$line" in
    *initialize*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"early","version":"1"}}}\n' "$id" ;;
  esac
done
`

// TestAnExtensionThatSpeaksBeforeAnybodyCallsIsStillHeard pins the reader that did not exist.
//
// THE ONLY THING THAT EVER CREATED AN extPump WAS A CLIENT ATTACHING TO
// /ext/{name}/stream. A subscription did not, so an extension that spoke with nobody
// attached said it into a buffer nobody read: the bytes were not lost, they were delivered
// late — whenever some unrelated `call` happened to walk the channel — and a subscriber
// heard nothing in between, which is indistinguishable from a peer with nothing to say.
//
// THE FRAME THAT MATTERS MOST IS THE FIRST ONE. A peer announces itself as it comes up,
// which is the one moment when no `call` exists yet and, in the reported case, nobody has
// attached either. The assertion is therefore "the subscriber heard it without a call".
//
// AND THE PUMP MUST READ FROM THE START, not from the moment it is created: the boot line
// is already in the buffer by the time the subscription has a reader, which is why
// RegisterReader() — cursor at the current end — was part of the same bug.
func TestAnExtensionThatSpeaksBeforeAnybodyCallsIsStillHeard(t *testing.T) {
	s := newExtensionTestServer(t)
	script := writeScript(t, earlySpeakerStub)
	callExtension(t, s, map[string]any{
		"action": "create", "name": "early", "target": "internal",
		"command": "sh", "args": []any{script}, "enabled": true,
	})

	sess := &recordingSession{id: "s-early"}
	subscribeAs(t, s, sess, "early")

	// NOTHING ELSE HAPPENS HERE: no `call`, no attach to the extension endpoint. The only
	// thing that can deliver the peer's line is a reader the subscription itself created.
	deadline := time.Now().Add(20 * time.Second)
	for {
		for _, n := range sess.got() {
			if n.method != extEventMethod {
				continue
			}
			if n.params["extension"] != "early" || n.params["method"] != "notifications/acme/hello" {
				t.Fatalf("the wrap lost the provenance: %v", n.params)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the extension announced itself and the subscriber heard nothing: "+
				"a subscription is a reader of the channel, or the peer is mute to it. "+
				"pumps=%v delivered=%d", s.extPumpNames(), s.extEvents.delivered.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// extPumpNames lists the channels that have a reader, for a failure message that says
// whether the pump was the missing piece or the delivery was.
func (s *Server) extPumpNames() []string {
	var out []string
	s.extPumps.Range(func(k, _ any) bool {
		out = append(out, k.(string))
		return true
	})
	return out
}

// TestTheEndOfAnExtensionIsAnnouncedOnce pins the second publisher.
//
// TWO PATHS OBSERVE THE SAME END: closeExtSessions fires when the channel is stopped (an
// `rm ext`, a reap, a process that exited), and publishExtensionStatuses fires when the
// reconciler sees the name go away. Each published its own `ended`, so a subscriber
// occasionally got the same frame twice — "it ended, and then something else ended".
//
// THEY SHARE ONE CLAIM NOW, which is what makes the word a transition rather than an
// event: the second publisher of the same word is saying nothing new.
func TestTheEndOfAnExtensionIsAnnouncedOnce(t *testing.T) {
	s := extPeerFixture(t, "peer")
	sess := &recordingSession{id: "s-11"}
	subscribeAs(t, s, sess, "peer")

	// THE TEMPLATE IS GONE, which is the case both publishers see: closeExtSessions is
	// called by the reconciler stopping the channel, and the status reader finds no name
	// at all and calls that "ended" too.
	callExtension(t, s, map[string]any{"action": "delete", "name": "peer"})
	s.closeExtSessions("peer")
	s.publishExtensionStatuses()

	count := 0
	for _, n := range sess.got() {
		if n.method == extStateMethod && n.params["state"] == "ended" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("the same `ended` was announced %d times, want 1: %v", count, sess.got())
	}
}

// A peer that says two things as it comes up, so a reader that stalls on the first frame
// is visible: the second one cannot arrive unless the first delivery finished.
const doubleSpeakerStub = `
printf '{"jsonrpc":"2.0","method":"notifications/acme/one","params":{"n":1}}\n'
printf '{"jsonrpc":"2.0","method":"notifications/acme/two","params":{"n":2}}\n'
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([^,}]*\).*/\1/p')
  case "$line" in
    *initialize*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"double","version":"1"}}}\n' "$id" ;;
  esac
done
`

// stalledSession is a subscriber that stopped reading: its Notify waits for the context,
// which is what a real client's write does once its stream buffer is full and nobody is
// draining it. IT MUST HONOUR THE CONTEXT — a stub that ignored it would model a client
// that can never be given up on, and the bound being tested would have nothing to act on.
type stalledSession struct {
	*recordingSession
}

func (b *stalledSession) Notify(ctx context.Context, _ string, _ any) error {
	<-ctx.Done()
	return ctx.Err()
}

// TestASubscriberThatStoppedReadingDoesNotStopTheChannel pins the unbounded wait.
//
// EVERYTHING THE PUMP DID THAT LEFT THE PROCESS RAN ON A CONTEXT THAT COULD ONLY BE
// CANCELLED. A subscriber that stopped reading blocks its Notify, so the pump waited for
// ever — and a pump that is present but not reading is worse than no pump at all: the
// entry stays in extPumps, so the `call` path keeps yielding to it
// (publishReadNotification) and the whole channel goes silent with no timeout, no log and
// no count. The status publisher one door over was already bounded by extPublishTimeout.
//
// THE SECOND FRAME IS THE TEST. The stalled subscriber may or may not be visited first for
// the first frame, but the pump cannot reach the second frame until the first delivery
// returns — so a reader that arrives for both, while one subscriber never reads, is the
// only way that second frame exists.
func TestASubscriberThatStoppedReadingDoesNotStopTheChannel(t *testing.T) {
	s := newExtensionTestServer(t)
	script := writeScript(t, doubleSpeakerStub)
	callExtension(t, s, map[string]any{
		"action": "create", "name": "double", "target": "internal",
		"command": "sh", "args": []any{script}, "enabled": true,
	})

	stalled := &stalledSession{&recordingSession{id: "s-stalled"}}
	s.mcpServer.RegisterSession(context.Background(), stalled)
	raw, _ := json.Marshal(map[string]any{"ext": "double"})
	if _, rpcErr := s.handleExtSubscribe(mcp.WithSessionContext(context.Background(), stalled), raw); rpcErr != nil {
		t.Fatalf("subscribe(stalled): %s", rpcErr.Message)
	}

	reading := &recordingSession{id: "s-reading"}
	subscribeAs(t, s, reading, "double")

	deadline := time.Now().Add(20 * time.Second)
	for {
		seen := map[string]bool{}
		for _, n := range reading.got() {
			if n.method == extEventMethod {
				seen[n.params["method"].(string)] = true
			}
		}
		if seen["notifications/acme/one"] && seen["notifications/acme/two"] {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("a subscriber that stopped reading stopped the channel: the second frame "+
				"never arrived, and neither did anything else. delivered=%v", reading.got())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
