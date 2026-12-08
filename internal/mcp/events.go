package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-mcp-ai/termcp/internal/extensions"
	"github.com/open-mcp-ai/termcp/mcp"
)

// SUBSCRIBING TO WHAT THE EXTENSIONS SAY.
//
// The main endpoint could push exactly two frames before this: progress for the call in
// flight, and cancellation. Everything a downstream peer says on its own stopped at the
// pump, because /ext/<name>/stream is the only door that delivers it — so a client that
// wants to watch several extensions needed one MCP session per extension, and one that
// wants to know when ANY of them speaks had no way to say so.
//
// Here is the way to say so, and it is the narrow half of #275: an explicit subscription
// over the existing endpoint, no replay and no queue, so that a plugin can hold ONE
// session and be told what the extensions said.
//
//	termcp/subscribe    {ext: "<name>"}  or {ext: "*"}   → {subscribed: [...]}
//	termcp/unsubscribe  {ext: "<name>"}  or {ext: "*"}
//	termcp/subscriptions                                 → {subscribed: [...], delivered, dropped}
//
// Delivery is notifications/termcp/ext with {extension, method, params}: the peer's own
// method name stays visible, so a subscriber filters by what the peer called it rather
// than by parsing a payload it has to guess was relayed.
//
// WHY AN OBJECT AND NOT THE PEER'S FRAME VERBATIM. A subscriber can be attached to
// several extensions at once, so the frame must say which one spoke; and a client that
// receives `notifications/resources/updated` for a URI it never subscribed to has been
// told something false about its own subscriptions. The envelope is three fields and
// the payload is untouched inside it.
//
// WHAT IS DELIBERATELY ABSENT:
//   - no replay. A subscriber that was not attached missed it, which the subscribe reply
//     says in words; the alternative is a queue per subscriber that outlives the client
//     and a memory bill nobody asked for.
//   - no server-initiated requests. A peer's request frame is answered with an error at
//     the extension endpoint (nothing there accepts one), so it never reaches this path.
//   - no capability claim. Custom methods need none, and claiming `resources.subscribe`
//     here would promise the spec's semantics (a resource document behind the update)
//     which is not what this delivers.
//
// WHY THE SUBSCRIPTION IS KEYED BY SESSION AND HOLDS THE *SESSION*: the delivery is
// per-client by definition, and the session object is the only thing that can write to
// one. It is dropped by the unregister hook, so a client that disconnects leaves nothing
// behind.

const (
	// extEventMethod is the notification a subscriber receives.
	extEventMethod = "notifications/termcp/ext"
	// extSubscribeMethod, extUnsubscribeMethod and extListSubsMethod are the three
	// inbound methods that manage the table.
	extSubscribeMethod   = "termcp/subscribe"
	extUnsubscribeMethod = "termcp/unsubscribe"
	extListSubsMethod    = "termcp/subscriptions"
	// extStateMethod is what a subscriber receives when the extension's channel ends —
	// it has `state` and no `method`, so "the peer said something" and "the peer is gone"
	// cannot be confused for one another.
	extStateMethod = "notifications/termcp/ext_state"
	// extSubWildcard subscribes to every extension, including ones created later —
	// which is the shape a plugin wants: it starts before the peers do.
	extSubWildcard = "*"
)

// extEventSubs is the subscription table.
//
// NO MUTEX (AGENTS.md): each entry's name list is an immutable snapshot behind an atomic
// pointer, published with CompareAndSwap, and the map itself is a sync.Map. A subscribe
// and a delivery therefore cannot block each other, and a delivery never holds anything
// while it writes to a client.
type extEventSubs struct {
	// last is the status word each name was last announced with, so a change is
	// published once rather than on every reconcile.
	last sync.Map // name -> string

	sessions sync.Map // session id → *extEventSub
	// delivered and dropped are counters, so they are atomics. A drop is a client that
	// was not reading (the transport's own bound) or has just gone; a subscriber reading
	// these numbers can tell "nothing happened" from "I was not keeping up".
	delivered atomic.Int64
	dropped   atomic.Int64
}

// extEventSub is one session's subscriptions.
type extEventSub struct {
	sess  mcp.Session
	names atomic.Pointer[[]string]
}

func newExtEventSubs() *extEventSubs { return &extEventSubs{} }

// extStateEnded is the word for a subscriber whose extension is no longer configured: the
// template was deleted. A live-but-down extension reports its own status word, because
// "the file is gone" and "the process is gone" are different news with different repairs.
const extStateEnded = "ended"

// extPublishTimeout bounds the sweep. A subscriber that cannot be told does not get to
// hold the pass open: its failure is counted, and the next change tries again.
const extPublishTimeout = 5 * time.Second

// names is the snapshot for one session (nil when it has no subscription).
func (t *extEventSubs) names(sessionID string) []string {
	if v, ok := t.sessions.Load(sessionID); ok {
		return *v.(*extEventSub).names.Load()
	}
	return nil
}

// subscribe adds one name to a session's set and returns the new snapshot.
func (t *extEventSubs) subscribe(sess mcp.Session, name string) []string {
	v, _ := t.sessions.LoadOrStore(sess.SessionID(), &extEventSub{sess: sess})
	sub := v.(*extEventSub)
	for {
		cur := sub.names.Load()
		var list []string
		if cur != nil {
			list = *cur
		}
		next := append(append([]string(nil), list...), name)
		sort.Strings(next)
		// DEDUPE AFTER SORT: subscribing twice is legal and must not deliver twice.
		next = compactNames(next)
		if sub.names.CompareAndSwap(cur, &next) {
			return next
		}
	}
}

// unsubscribe removes one name (or every name, for the wildcard) and reports what is
// left.
func (t *extEventSubs) unsubscribe(sessionID, name string) []string {
	v, ok := t.sessions.Load(sessionID)
	if !ok {
		return nil
	}
	sub := v.(*extEventSub)
	for {
		cur := sub.names.Load()
		if cur == nil {
			return nil
		}
		var next []string
		if name != extSubWildcard {
			for _, n := range *cur {
				if n != name {
					next = append(next, n)
				}
			}
		}
		if sub.names.CompareAndSwap(cur, &next) {
			return next
		}
	}
}

// forget drops a session's subscriptions, called from the unregister hook.
func (t *extEventSubs) forget(sessionID string) { t.sessions.Delete(sessionID) }

// targets returns the sessions that asked for this extension's events.
//
// THE WILDCARD IS MATCHED HERE, not expanded at subscribe time, so an extension created
// after the subscription is covered — which is the difference between "watch everything"
// and "watch what existed when I asked".
func (t *extEventSubs) targets(extName string) []*extEventSub {
	var out []*extEventSub
	t.sessions.Range(func(_, v any) bool {
		sub := v.(*extEventSub)
		if list := sub.names.Load(); list != nil {
			for _, n := range *list {
				if n == extName || n == extSubWildcard {
					out = append(out, sub)
					break
				}
			}
		}
		return true
	})
	return out
}

// subscribedNames is every name somebody asked about, with the wildcard left out: it
// stands for "all of them", and the names it covers are read from the store.
func (t *extEventSubs) subscribedNames() (names []string, wildcard bool) {
	seen := map[string]bool{}
	var out []string
	t.sessions.Range(func(_, v any) bool {
		sub := v.(*extEventSub)
		if list := sub.names.Load(); list != nil {
			for _, n := range *list {
				if n == extSubWildcard {
					wildcard = true
					continue
				}
				if !seen[n] {
					seen[n] = true
					out = append(out, n)
				}
			}
		}
		return true
	})
	sort.Strings(out)
	return out, wildcard
}

// claimStatus reports whether this word is news for this name.
func (t *extEventSubs) claimStatus(name, word string) bool {
	if v, ok := t.last.Load(name); ok && v.(string) == word {
		return false
	}
	t.last.Store(name, word)
	return true
}

// publishExtEvent hands one notification from an extension to every subscriber.
//
// IT IS CALLED FROM THE PUMP, with the channel's context: the frame's own bytes are
// forwarded to the extension endpoint unchanged (see ext_pump.route), and this is the
// second destination — the same event, wrapped so the receiver knows whose it is.
// `only`, when it is not nil, narrows the delivery to the sessions named in it. It is how a
// replay reaches the subscribers that were already waiting and nobody else: the frames in
// the buffer when a pump starts were written for them, and a subscriber that arrives
// afterwards is owed `from_now`, not a back catalogue.
func (s *Server) publishExtEvent(ctx context.Context, extName, method string, params json.RawMessage, only map[string]bool) {
	if s.extEvents == nil || extName == "" || method == "" {
		return
	}
	targets := s.extEvents.targets(extName)
	var out []*extEventSub
	for _, sub := range targets {
		if only != nil && !only[sub.sess.SessionID()] {
			continue
		}
		out = append(out, sub)
	}
	if len(out) == 0 {
		return
	}
	body := map[string]any{"extension": extName, "method": method}
	if len(params) > 0 {
		body["params"] = params
	}
	for _, sub := range out {
		if err := sub.sess.Notify(ctx, extEventMethod, body); err != nil {
			s.extEvents.dropped.Add(1)
			continue
		}
		s.extEvents.delivered.Add(1)
	}
}

// handleExtSubscribe answers termcp/subscribe.
func (s *Server) handleExtSubscribe(ctx context.Context, raw json.RawMessage) (any, *mcp.RPCError) {
	sess := mcp.SessionFromContext(ctx)
	if sess == nil {
		return nil, &mcp.RPCError{Code: mcp.CodeInternalError, Message: "no session on this request, so there is nothing to subscribe"}
	}
	name, rpcErr := s.extSubscriptionTarget(raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	names := subNames(s.extEvents.subscribe(sess, name))
	// AND THE PEER IS BROUGHT UP, because a subscription to an extension that is not
	// running hears nothing and says nothing (see startWatchedExtension).
	if name == extSubWildcard {
		for _, known := range s.knownExtensionNames() {
			go s.startWatchedExtension(known)
		}
	} else {
		go s.startWatchedExtension(name)
	}
	// THE NOTE IS PART OF THE ANSWER, because the alternative to a replay is silence:
	// a client that assumes it will receive what happened while it was away waits for
	// events that will never come, which is the failure this whole area keeps producing.
	return map[string]any{
		"subscribed": names,
		"from_now":   "events are delivered from now on; nothing that happened before this call is replayed",
	}, nil
}

// handleExtUnsubscribe answers termcp/unsubscribe.
func (s *Server) handleExtUnsubscribe(ctx context.Context, raw json.RawMessage) (any, *mcp.RPCError) {
	sess := mcp.SessionFromContext(ctx)
	if sess == nil {
		return nil, &mcp.RPCError{Code: mcp.CodeInternalError, Message: "no session on this request, so there is nothing to unsubscribe"}
	}
	name, rpcErr := s.extSubscriptionTarget(raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return map[string]any{"subscribed": subNames(s.extEvents.unsubscribe(sess.SessionID(), name))}, nil
}

// handleExtSubscriptions answers termcp/subscriptions: the set, plus the two counters
// that make "nothing happened" and "I lost events" different answers.
func (s *Server) handleExtSubscriptions(ctx context.Context, _ json.RawMessage) (any, *mcp.RPCError) {
	sess := mcp.SessionFromContext(ctx)
	if sess == nil {
		return nil, &mcp.RPCError{Code: mcp.CodeInternalError, Message: "no session on this request"}
	}
	return map[string]any{
		"subscribed": subNames(s.extEvents.names(sess.SessionID())),
		"delivered":  s.extEvents.delivered.Load(),
		"dropped":    s.extEvents.dropped.Load(),
	}, nil
}

// extSubscriptionTarget reads the one argument these methods take, and refuses a name
// that is not an extension.
//
// VALIDATED HERE, NOT AT DELIVERY. A typo would otherwise be a subscription that never
// fires and never says so — the exact silent failure that made the old `shell_notify`
// mechanism useless (see the CHANGELOG entry that removed it). An extension created
// later is fine as long as the name is right, which is what the wildcard is for.
func (s *Server) extSubscriptionTarget(raw json.RawMessage) (string, *mcp.RPCError) {
	var p struct {
		Ext string `json:"ext"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return "", &mcp.RPCError{Code: mcp.CodeInvalidParams,
				Message: "invalid params: " + err.Error() + `; send {"ext":"<name>"} or {"ext":"*"}`}
		}
	}
	name := strings.TrimSpace(p.Ext)
	if name == "" {
		return "", &mcp.RPCError{Code: mcp.CodeInvalidParams,
			Message: `ext is required: name one extension ({"ext":"my-peer"}) or every one of them ({"ext":"*"})`}
	}
	if name == extSubWildcard {
		return name, nil
	}
	if s.extensions == nil {
		return "", &mcp.RPCError{Code: mcp.CodeInvalidParams, Message: "extensions are not available on this instance"}
	}
	if _, ok := s.extensions.Status(name); !ok {
		known := s.knownExtensionNames()
		if len(known) == 0 {
			return "", &mcp.RPCError{Code: mcp.CodeInvalidParams,
				Message: "no extension is named " + quoteOrDash(name) + ", and this instance has none: `ls ext` is empty until one is created"}
		}
		return "", &mcp.RPCError{Code: mcp.CodeInvalidParams,
			Message: "no extension is named " + quoteOrDash(name) + "; this instance has " + strings.Join(known, ", ") +
				`. Use {"ext":"*"} to follow every extension, including ones created later`}
	}
	return name, nil
}

// subNames renders a snapshot for a reply. A nil snapshot is "nothing subscribed", which
// belongs in JSON as [] rather than null: a client reading `subscribed` should not have
// to treat two spellings of the empty set differently.
func subNames(names []string) []string {
	if names == nil {
		return []string{}
	}
	return names
}

// hasExtEventSubscribers reports whether anybody is watching this extension's events.
//
// IT IS THE RECONCILER'S "watched" PREDICATE (extensions.SetWatched), which is what keeps
// a silent peer up: an event-only extension is never "used" in the sense the idle window
// measures, so without this the window would reap it between two events and the
// subscriber would simply stop hearing anything.
func (s *Server) hasExtEventSubscribers(name string) bool {
	return s.extEvents != nil && len(s.extEvents.targets(name)) > 0
}

// hasExtWatchers answers the reconciler's question in full: is anybody WATCHING this
// extension, by either door.
//
// TWO DOORS, ONE ANSWER, and they used to differ. A subscriber on the main endpoint says
// so in the table; a client attached to /ext/{name}/stream says so by holding a GET
// stream — and that stream is invisible to the reconciler, which only sees requests. So a
// client could sit on an extension endpoint, receive nothing for an idle window (a quiet
// peer is not a broken one), and have the peer reaped out from under it; the death is
// visible since the session ends, but it should not have happened. An attached stream is
// the strongest evidence of use there is: somebody is waiting for the next frame.
func (s *Server) hasExtWatchers(name string) bool {
	if s.hasExtEventSubscribers(name) {
		return true
	}
	v, ok := s.extTransports.Load(name)
	if !ok {
		return false
	}
	return v.(*mcpStreamable).HasAttachedStream()
}

// publishExtState tells subscribers that an extension's channel ended.
//
// A SEPARATE METHOD FROM THE EVENT, and a frame with `state` instead of `method`: a
// subscriber that received "the peer is gone" as an ordinary notification of a method
// the peer never sent would have to guess, which is the class of silence this whole area
// exists to remove. The extension endpoint's own clients get the same news by having
// their MCP session ended (closeExtSessions); this is the main endpoint's version.
func (s *Server) publishExtState(ctx context.Context, extName, state string) {
	if s.extEvents == nil || extName == "" {
		return
	}
	// THE WORD IS CLAIMED HERE TOO, not only in publishExtensionStatuses. Two publishers
	// observe the same end — this one from closeExtSessions, that one from the reconciler
	// seeing the name disappear — and without a shared claim a subscriber got the same
	// `ended` frame twice, which reads as "it ended, and then something else ended".
	if !s.extEvents.claimStatus(extName, state) {
		return
	}
	for _, sub := range s.extEvents.targets(extName) {
		body := map[string]any{"extension": extName, "state": state}
		if err := sub.sess.Notify(ctx, extStateMethod, body); err != nil {
			s.extEvents.dropped.Add(1)
			continue
		}
		s.extEvents.delivered.Add(1)
	}
}

// PublishExtensionStatus is the reconciler's subscriber: it fires whenever the runtime
// changed, which is the moment a status word a subscriber was told could have become
// untrue.
//
// WHY THIS EXISTS AT ALL. The `state: ended` frame was published from the extension
// endpoint's pump, and the pump is created by a client POSTing to /ext/<name>/stream. So
// a subscriber that only speaks to the MAIN endpoint — which is what dsh-termcp is —
// never got one: it subscribed, the extension ended, and it heard nothing. The one frame
// that exists to make "the peer is gone" distinguishable from "the peer said nothing"
// was only delivered to clients that did not need it.
//
// IT COMPARES INSTEAD OF BEING TOLD. The reconciler knows it changed, not what changed,
// so this asks for the current status of each subscribed name and publishes the
// difference against the last one sent. That is one status read per watched extension per
// event, which is the price of not threading a transition through every path that can
// move a status — and a status read is a memory snapshot, not a probe.
//
// THE WORD IS THE TRANSITION, not only "ended": a subscriber that learns `available` no
// longer has to poll `ls ext` to find out whether what it is talking to came up.
func (s *Server) PublishExtensionStatus() {
	if s.extensions == nil || s.extEvents == nil {
		return
	}
	// NOT ON THE CALLER'S GOROUTINE: this runs from the reconciler, and a subscriber's
	// Notify must not be able to hold up a reconcile. It is the same shape as
	// startWatchedExtension's background start, for the same reason.
	// THE LAST REQUEST MUST BE SERVED, not merely dropped as a duplicate. A sweep that
	// read the statuses a moment before a change would otherwise publish the old word and
	// stop, and the subscriber would be left on a state that is no longer true — the same
	// silence this whole path exists to remove, in a smaller window. So: claim the right to
	// run, and keep running while anybody still wants a pass.
	s.extPublishPending.Store(true)
	if !s.extPublishBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.extPublishBusy.Store(false)
		for s.extPublishPending.Swap(false) {
			s.publishExtensionStatuses()
		}
	}()
}

func (s *Server) publishExtensionStatuses() {
	ctx, cancel := context.WithTimeout(context.Background(), extPublishTimeout)
	defer cancel()
	names, wildcard := s.extEvents.subscribedNames()
	if wildcard {
		// "EVERY EXTENSION" INCLUDES ONE CREATED AFTER THE SUBSCRIPTION, so the names it
		// covers come from the store rather than from the subscription.
		if all, err := s.extensions.Store().List(); err == nil {
			seen := map[string]bool{}
			for _, n := range names {
				seen[n] = true
			}
			for _, n := range all {
				if !seen[n] {
					names = append(names, n)
				}
			}
			sort.Strings(names)
		}
	}
	for _, name := range names {
		st, ok := s.extensions.Status(name)
		// BEFORE THE CLAIM, because the claim is about what the subscriber is TOLD and this
		// is about somebody reading the channel at all: an unchanged word is not news, but
		// a channel that has no reader is still mute.
		if ok {
			s.watchExtChannel(name, st)
		}
		word := ""
		if ok {
			word = st.Status
		} else {
			// THE NAME IS GONE, which is the "ended" the pump used to be the only source
			// of: the template was deleted, and a subscriber that hears nothing would keep
			// talking to a peer that is not there.
			word = extStateEnded
		}
		if !s.extEvents.claimStatus(name, word) {
			continue
		}
		body := map[string]any{"extension": name, "state": word}
		for _, sub := range s.extEvents.targets(name) {
			if err := sub.sess.Notify(ctx, extStateMethod, body); err != nil {
				s.extEvents.dropped.Add(1)
				continue
			}
			s.extEvents.delivered.Add(1)
		}
	}
}

// startWatchedExtension makes a subscribed extension exist.
//
// SUBSCRIBING IS ASKING FOR ITS EVENTS, so a lazy template that is not running has to be
// started or the subscription is a promise nothing keeps — the peer would say nothing
// because it is not there. It runs on its own goroutine and its failure is not the
// subscriber's answer: the connect can take seconds (a dial, a process, a handshake) and
// the reply to a subscribe must not wait for it. A peer that cannot come up is visible
// where peers always are — `ls ext`, the extension endpoint, its retry state.
func (s *Server) startWatchedExtension(name string) {
	if s.extensions == nil || name == extSubWildcard || name == "" {
		return
	}
	if st, ok := s.extensions.Status(name); !ok || st.Status == extensions.StatusAvailable {
		return
	}
	started, err := s.extensions.Acquire(name, extWatchStartWait)
	if err != nil {
		return
	}
	// THE SUBSCRIPTION IS WHAT MAKES SOMEBODY READ THE CHANNEL. Acquiring brings the
	// process up; without this the peer's notifications land in a buffer no reader walks
	// until some unrelated `call` happens to pass through it.
	s.watchExtChannel(name, started)
}

// watchExtChannel gives a subscribed extension a reader of its channel.
//
// A SUBSCRIBER IS A READER, and it used not to be one. The only thing that ever created
// an extPump was a client POSTing to /ext/{name}/stream, so an extension that spoke with
// nobody attached said it into a buffer nobody read: the frames were not lost, they were
// delivered late — whenever the next `call` happened to read the channel — and a
// subscriber heard nothing in the meantime, which is indistinguishable from a peer with
// nothing to say. The frame that matters most is the first one: a peer that comes up says
// so immediately, before any state callback has run.
//
// THE SHELL COMES FROM THE CALLER. Status() reads the store and enqueues a reconcile pass,
// which is not something an event callback should be doing to a status it already has.
func (s *Server) watchExtChannel(name string, st extensions.Status) {
	if s.extensions == nil || !s.hasExtEventSubscribers(name) {
		return
	}
	shell := extMCPChannelShell(st)
	if shell == "" {
		return
	}
	if _, err := s.extPumpFor(shell); err != nil {
		slog.Debug("a subscribed extension's channel cannot be read yet",
			"name", name, "shell", shell, "err", err)
	}
}

// extWatchStartWait bounds the background start, not the subscribe reply.
const extWatchStartWait = 20 * time.Second

// knownExtensionNames lists the CONFIGURED names for a refusal, bounded so a big store
// cannot turn one typo into a wall of text.
//
// THE STORE, NOT THE RUNTIME STATES: a disabled or never-started template is still a
// name a caller can subscribe to (and the one it is most likely to have got wrong), so
// answering "this instance has nothing" while `ls ext` shows a row would be false.
func (s *Server) knownExtensionNames() []string {
	const limit = 20
	names, err := s.extensions.Store().List()
	if err != nil {
		return nil
	}
	if len(names) > limit {
		return append(names[:limit:limit], "…")
	}
	return names
}

// compactNames removes adjacent duplicates from a sorted list.
func compactNames(sorted []string) []string {
	out := sorted[:0]
	for i, n := range sorted {
		if i > 0 && n == sorted[i-1] {
			continue
		}
		out = append(out, n)
	}
	return out
}
