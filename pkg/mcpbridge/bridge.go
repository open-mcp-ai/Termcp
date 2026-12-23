// Package mcpbridge relays MCP JSON-RPC messages between a stdio client and an
// MCP HTTP endpoint: termcp's streamable-HTTP /stream (the default) or its SSE
// transport (/sse), or any other MCP server speaking either one.
//
// It is deliberately a dumb relay: every stdin line is POSTed verbatim, every
// reply is written to stdout verbatim, and no MCP semantics are interpreted —
// the client sees exactly what the server answers. stdout therefore carries
// nothing but MCP messages; diagnostics go to stderr.
package mcpbridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	sessionHeader  = "Mcp-Session-Id" // set on the initialize reply; required afterwards
	cleanupTimeout = 5 * time.Second
)

// Config describes one bridge run. In and Out are required.
type Config struct {
	// URL is the full URL of the MCP HTTP endpoint, e.g.
	// http://127.0.0.1:18765/stream, or .../sse with SSE set.
	URL string
	// SSE selects the SSE transport: one GET event stream carries the message
	// endpoint (its first `endpoint` event), every reply, and server-initiated
	// messages; stdin lines are POSTed to the discovered message URL.
	SSE   bool
	Token string    // optional bearer credential: a plaintext token, or the hash string a hash-configured instance accepts
	In    io.Reader // MCP stdio input: newline-delimited JSON
	Out   io.Writer // MCP stdio output: MCP messages only
	Err   io.Writer // diagnostics; never carries protocol messages

	// Headers are extra request headers sent on every request. Token is the
	// conventional Authorization: Bearer case and stays a field of its own
	// because the command line has a flag for it; this is for the servers that
	// want something else (X-Api-Key, a tenant header). A name given here is
	// applied after the transport's own headers, so an explicit value wins.
	Headers map[string]string

	// ReadyTimeout, when > 0, is how long the bridge waits for the endpoint to
	// accept a connection before it relays the first message. A stdio host spawns
	// the bridge and the instance at the same moment and cannot order them, so
	// without the wait the first message — always an initialize — dies of
	// "connection refused" and takes the whole bridge with it. The wait ends on
	// the first successful connection; the deadline only bounds how long a
	// failure takes to report, and once it passes the bridge relays anyway and
	// lets the first POST report what is wrong.
	ReadyTimeout time.Duration

	// KeepAlive, when > 0 on the streamable transport, is how often the bridge
	// pings the instance while it has no MCP session yet. The bridge process
	// itself is a client presence: an instance behind an idle countdown must
	// see an attached-but-silent bridge as a connection, or it exits under a
	// bridge that has simply not sent a message yet. Once initialize has
	// minted a session the listening GET stream is the presence and the pings
	// stop. The SSE transport needs none — its event stream is opened before
	// anything else.
	//
	// What the ping hits is PresencePath: an instance counts activity however it
	// counts it, and termcp's own answer is GET /api/version on the endpoint's
	// origin, which any client may call and which mints nothing.
	KeepAlive time.Duration

	// PresencePath is the keep-alive target's path, defaulting to "/api/version"
	// (see KeepAlive). An embedder whose instance counts a different route as
	// activity — /health, say — names it here instead of being pinged on a path
	// that instance does not serve.
	PresencePath string

	// Revive, when set, is how the bridge asks whoever launched it to make the
	// endpoint answer again after the instance behind it has gone: `termcp daemon
	// stdio` owns the instance it fronts, and that instance exits on its idle
	// countdown, is killed, or crashes. The bridge then re-establishes the MCP
	// session itself — replaying the initialize frame the client already sent,
	// because the client will not send it again on a pipe that never closed — and
	// retries the message that failed. Nil keeps failures terminal: an endpoint this
	// process did not start is not one it may bring back. The streamable transport
	// only — the SSE transport's single event stream keeps its terminal failures.
	Revive func(ctx context.Context) error

	// DialContext, when set, is the network dialer used for HTTP and SSE requests.
	// Used when the endpoint is reached through a remote host's network via an
	// SSH client dialer, rather than dialed directly from this machine.
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)

	// Via, when set, is the SSH profile name whose network carries the requests.
	// Parsed from `--via <profile>` on BuiltinCommand's argv.
	Via string
}

// Run bridges Config.In to the MCP endpoint until stdin reaches EOF, the
// server fails, or ctx is canceled. A nil return is a clean shutdown (stdin
// EOF, once in-flight replies have been flushed, or ctx cancellation); any
// other error is terminal for the bridge process.
func Run(ctx context.Context, cfg Config) error {
	if cfg.URL == "" {
		return errors.New("mcpbridge: empty endpoint URL")
	}
	if cfg.Err == nil {
		cfg.Err = io.Discard
	}
	ctx, cancel := context.WithCancel(ctx)
	// THE DIALER IS THE EGRESS MACHINE (#233). With a default client, every
	// request leaves from this process's own network, so a URL naming 127.0.0.1
	// means the machine termcp happens to run on. An extension whose target is a
	// remote host asks for the request to leave from THERE instead: same URL, same
	// HTTP, but dialled inside that host's SSH connection. That is the whole
	// semantic difference between `target = "internal"` and `target = "<host>"` for
	// a url extension — and it costs no listening port, so two extensions pointing
	// at the same endpoint cannot collide.
	client := &http.Client{}
	if cfg.DialContext != nil {
		client.Transport = &http.Transport{DialContext: cfg.DialContext}
	}
	b := &bridge{
		cfg:       cfg,
		ctx:       ctx,
		cancel:    cancel,
		client:    client,
		fatal:     make(chan error, 1),
		outTok:    make(chan struct{}, 1),
		errTok:    make(chan struct{}, 1),
		reviveTok: make(chan struct{}, 1),
	}

	b.outTok <- struct{}{}
	b.errTok <- struct{}{}
	b.reviveTok <- struct{}{}
	wake := make(chan struct{})
	b.pendingWake.Store(&wake)
	if cfg.ReadyTimeout > 0 {
		b.waitReachable()
	}
	if !cfg.SSE && cfg.KeepAlive > 0 {
		go b.keepAliveLoop()
	}
	readDone := make(chan error, 1)
	if cfg.SSE {
		// The stdin reader starts only once the stream's endpoint event names
		// where messages go; runSSE does that.
		go b.runSSE(readDone)
	} else {
		go func() { readDone <- b.readStdin() }()
	}
	return b.settle(readDone)
}

// settle waits for the first terminal event — a fatal relay error, stdin EOF,
// or ctx cancellation — and tears the bridge down. On stdin EOF, replies to
// messages already read may still be in flight: the bridge outlives the pipe
// until the answers are on stdout.
func (b *bridge) settle(readDone <-chan error) error {
	var err error
	select {
	case err = <-b.fatal:
	case err = <-readDone:
		if err == nil {
			b.wg.Wait() // every forwarded message has been handed to the server
			if b.cfg.SSE {
				b.waitPendingReplies() // SSE replies ride the event stream, not the POST
			}
			select {
			case err = <-b.fatal:
			default:
			}
		}
	case <-b.ctx.Done():
	}
	b.cancel()  // stop in-flight POSTs and unblock the listening stream
	b.cleanup() // streamable mode: best-effort session teardown over HTTP
	return err
}

const (
	// readyProbeTimeout bounds ONE dial while waiting for the endpoint. It is a
	// hang detector, not a share of the wait: the probe returns the moment the
	// endpoint answers.
	readyProbeTimeout = 500 * time.Millisecond
	readyPollEvery    = 100 * time.Millisecond
)

// waitReachable blocks until the endpoint's host accepts a connection, the
// deadline passes, or the bridge is canceled. It is a poll with a deadline, not
// a sleep: the first successful dial returns immediately, so a slow machine
// costs extra iterations and nothing else.
func (b *bridge) waitReachable() {
	addr, ok := dialAddr(b.cfg.URL)
	if !ok {
		return
	}
	dial := b.cfg.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	deadline := time.Now().Add(b.cfg.ReadyTimeout)
	warned := false
	for {
		probeCtx, cancel := context.WithTimeout(b.ctx, readyProbeTimeout)
		conn, err := dial(probeCtx, "tcp", addr)
		cancel()
		if err == nil {
			_ = conn.Close()
			return
		}
		if b.ctx.Err() != nil {
			return
		}
		if !warned {
			warned = true
			b.errf("mcpbridge: waiting up to %s for %s to accept a connection", b.cfg.ReadyTimeout, addr)
		}
		if !time.Now().Before(deadline) {
			b.errf("mcpbridge: %s has not accepted a connection within %s; relaying anyway", addr, b.cfg.ReadyTimeout)
			return
		}
		select {
		case <-b.ctx.Done():
			return
		case <-time.After(readyPollEvery):
		}
	}
}

// dialAddr is the host:port a URL's requests go to, with the scheme's default
// port when the URL names none.
func dialAddr(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "", false
	}
	if u.Port() != "" {
		return u.Host, true
	}
	port := "80"
	if u.Scheme == "https" {
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port), true
}

type bridge struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	client *http.Client

	sessionID  atomic.Pointer[string] // streamable mode: captured from initialize reply; nil until then
	messageURL atomic.Pointer[string] // SSE mode: POST target learned from endpoint event; nil until then
	initMsg    atomic.Pointer[[]byte] // the client's initialize frame, replayed by revive
	streamSID  atomic.Pointer[string] // the session whose listening GET stream is running

	// outTok and errTok serialise writes to stdout and stderr, with different
	// waiting policies because the two streams fail differently. stdout has a door
	// and a timeout: a client that stops reading must not park every writer forever
	// (issue #220), and the writer gives up and reports it. stderr is serialised
	// best-effort only: a diagnostic must never wait behind the failure it describes.
	outTok chan struct{}
	errTok chan struct{}
	// reviveTok is the one-slot gate that keeps a revival single-flight; it is taken
	// with a select on ctx so no caller waits on it without a way out.
	reviveTok chan struct{}
	fatal     chan error     // buffered(1): first terminal error wins
	wg        sync.WaitGroup // in-flight forwards, drained when stdin closes

	// pending counts replies still owed per forwarded request id. A sync.Map of
	// atomic counters: each entry is one id's whole state, and the only cross-entry
	// question — "is anything still owed?" — is a Range, which is a snapshot rather
	// than an invariant.
	pending      sync.Map                      // id string -> *atomic.Int64
	fatalPending atomic.Bool                   // SSE mode: a fatal error fired while EOF waits
	pendingWake  atomic.Pointer[chan struct{}] // rotated on queue empty / fatal
}

// readStdin forwards every newline-delimited message. Malformed lines are NOT
// rejected here — the relay is dumb; the MCP server answers parse errors.
//
// On the streamable transport the first message is forwarded in order and
// awaited: the session id every later POST must present rides on the
// initialize reply, and a pipelined batch (a script, unlike interactive
// clients that wait for the reply) would race it. The SSE transport gets the
// same ordering for free — its stdin reader only starts once the stream has
// named the message endpoint.
func (b *bridge) readStdin() error {
	r := bufio.NewReader(b.cfg.In)
	first := true
	for {
		line, err := r.ReadBytes('\n')
		if msg := bytes.TrimSpace(line); len(msg) > 0 {
			if first && !b.cfg.SSE {
				first = false
				b.rememberInit(msg)
				b.forward(msg)
			} else {
				first = false
				b.wg.Go(func() { b.forward(msg) })
			}
		}
		if err == nil {
			continue
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("mcpbridge: reading stdin: %w", err)
	}
}

// forward dispatches one MCP message over the configured transport.
func (b *bridge) forward(msg []byte) {
	if b.cfg.SSE {
		b.forwardSSE(msg)
		return
	}
	b.forwardStreamable(msg)
}

// forwardStreamable POSTs one MCP message to the streamable-HTTP endpoint and
// relays the reply. Failures are terminal — a client waiting on a bridge whose
// session is gone must be told, not hung — except the two a launcher can repair
// (see Revive): the instance is unreachable, or the server answered 404 "unknown
// session", which is the protocol's "start over" that the client cannot act on
// because the session id is a header the bridge owns.
func (b *bridge) forwardStreamable(msg []byte) {
	used := b.getSession()
	resp, err := b.postStreamable(msg)
	if why := deadEndpoint(resp, err); why != "" && b.cfg.Revive != nil {
		if resp != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			resp = nil
		}
		if rerr := b.revive(why, used); rerr != nil {
			err = rerr
		} else {
			// ONE RETRY, on the session the revival just minted.
			resp, err = b.postStreamable(msg)
		}
	}
	if err != nil {
		b.fail(msg, fmt.Sprintf("POST %s: %v", b.cfg.URL, err))
		return
	}
	defer resp.Body.Close()
	if sid := resp.Header.Get(sessionHeader); sid != "" {
		b.startServerStream(sid)
	} else if sid := b.getSession(); sid != "" {
		// THE CARRIER IS NOT THE SESSION. A GET stream can die while the session it
		// watched is still alive (a proxy timeout, a half-closed connection), and a
		// later POST succeeds on the session regardless — which used to leave the
		// bridge with no stream at all and nothing saying so. A POST that just
		// worked is proof the session exists; reopen the carrier for it. No-op while
		// that session's stream is running.
		b.openServerStream(sid)
	}
	switch resp.StatusCode {
	case http.StatusAccepted:
		// Notification or response: the protocol expects no reply.
		_, _ = io.Copy(io.Discard, resp.Body)
	case http.StatusOK:
		if err := b.relayBody(resp); err != nil {
			b.fail(msg, err.Error())
		}
	default:
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		b.fail(msg, fmt.Sprintf("the server answered %s: %s", resp.Status, bytes.TrimSpace(snippet)))
	}
}

// forwardSSE POSTs one MCP message to the message endpoint named by the event
// stream. The reply (if any) arrives on that stream, not in the POST response.
func (b *bridge) forwardSSE(msg []byte) {
	target := b.getMessageURL()
	if target == "" {
		b.fail(msg, "the server has not named a message endpoint")
		return
	}
	// Recorded before the POST: the reply can reach the relay goroutine as
	// soon as the server accepts it, and the answer would be missed as owed.
	if id, ok := requestKey(msg); ok {
		b.recordPending(id)
	}
	// A POST gets its own deadline (#158): a remote server that accepts the TCP
	// connection and sits silently would otherwise hold the goroutine until the
	// entire bridge shuts down.
	postCtx, cancelPost := context.WithTimeout(b.ctx, 30*time.Second)
	defer cancelPost()
	req, err := http.NewRequestWithContext(postCtx, http.MethodPost, target, bytes.NewReader(msg))
	if err != nil {
		b.fail(msg, fmt.Sprintf("POST %s: %v", target, err))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	b.authorize(req)
	resp, err := b.client.Do(req)
	if err != nil {
		b.fail(msg, fmt.Sprintf("POST %s: %v", target, err))
		return
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusAccepted, http.StatusOK:
		// The reply travels over the event stream.
		_, _ = io.Copy(io.Discard, resp.Body)
	default:
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		b.fail(msg, fmt.Sprintf("the server answered %s: %s", resp.Status, bytes.TrimSpace(snippet)))
	}
}

// relayBody writes one streamable-HTTP POST reply to stdout. Replies arrive
// either as a single JSON object or as an SSE stream: once any notification
// has been delivered to this session, the peer answers every POST with
// text/event-stream.
func (b *bridge) relayBody(resp *http.Response) error {
	switch ct := resp.Header.Get("Content-Type"); {
	case strings.HasPrefix(ct, "application/json"):
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return fmt.Errorf("reading reply: %w", err)
		}
		b.writeOut(body)
		return nil
	case strings.HasPrefix(ct, "text/event-stream"):
		return b.relaySSE(resp.Body)
	default:
		return fmt.Errorf("unexpected reply content type %q", ct)
	}
}

// relaySSE forwards every `data:` payload of an SSE stream to stdout as one
// MCP message per event (the streamable transport frames POST replies and
// server messages this way).
func (b *bridge) relaySSE(r io.Reader) error {
	return readEvents(r, func(_ string, data []byte) { b.writeOut(data) })
}

// resolveEndpoint resolves the endpoint event's URL against the stream's URL
// (servers typically send a relative path like /message?sessionId=...).
func resolveEndpoint(streamURL, endpoint string) string {
	base, err := url.Parse(streamURL)
	if err != nil {
		return endpoint
	}
	ref, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	return base.ResolveReference(ref).String()
}

func (b *bridge) postStreamable(msg []byte) (*http.Response, error) {
	return b.postMCP(msg, b.getSession())
}

// postFresh POSTs a frame with no session header: initialize is the only frame that
// may arrive without one, and a revival has no session to present yet.
func (b *bridge) postFresh(msg []byte) (*http.Response, error) { return b.postMCP(msg, "") }

func (b *bridge) postMCP(msg []byte, sid string) (*http.Response, error) {
	// NO DEADLINE HERE, deliberately: this POST's response body IS the tool's answer,
	// so a fixed cap would cut a legitimately slow call at 30s. The wait is the
	// caller's to bound, and the bridge's own context ends it at shutdown.
	req, err := http.NewRequestWithContext(b.ctx, http.MethodPost, b.cfg.URL, bytes.NewReader(msg))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sid != "" {
		req.Header.Set(sessionHeader, sid)
	}
	b.authorize(req)
	return b.client.Do(req)
}

// deadEndpoint reports why a POST needs the session re-established, or "" when the
// answer is usable.
func deadEndpoint(resp *http.Response, err error) string {
	switch {
	case err != nil:
		return err.Error()
	case resp.StatusCode == http.StatusNotFound:
		return "the server no longer knows this session"
	}
	return ""
}

// rememberInit keeps the client's initialize frame: it is the only frame that mints
// a session, so reviving the endpoint means sending it again.
func (b *bridge) rememberInit(msg []byte) {
	if b.cfg.Revive == nil {
		return
	}
	frame := append([]byte(nil), msg...)
	b.initMsg.CompareAndSwap(nil, &frame)
}

// revive re-establishes the session after the instance behind the endpoint went
// away: Revive brings the instance back, then the client's own initialize frame is
// replayed to mint a new session. THE REPLY IS READ FOR ITS HEADER ONLY and
// dropped — the client did its handshake once, over a pipe that never closed, and a
// second initialize result would be a message the bridge invented.
//
// failedSID is the session the failing call used: when it is no longer the current
// one, another caller has already revived and this call only has to retry.
func (b *bridge) revive(why, failedSID string) error {
	if b.reviveTok != nil {
		select {
		case <-b.reviveTok:
			defer func() { b.reviveTok <- struct{}{} }()
		case <-b.ctx.Done():
			return b.ctx.Err()
		}
	}
	if b.getSession() != failedSID {
		return nil
	}
	b.errf("mcpbridge: %s: %s; re-establishing the session", b.cfg.URL, why)
	if err := b.cfg.Revive(b.ctx); err != nil {
		return fmt.Errorf("re-establishing the instance: %w", err)
	}
	if failedSID == "" {
		// NOTHING TO RE-ESTABLISH: the call that failed was the initialize itself, so
		// the retry mints the session — it is the only frame that may arrive without
		// one, and replaying it here would mint a second session the client never saw.
		return nil
	}
	frame := b.initMsg.Load()
	if frame == nil {
		return errors.New("no initialize frame was relayed, so there is nothing to re-initialize with")
	}
	resp, err := b.postFresh(*frame)
	if err != nil {
		return fmt.Errorf("initialize on the new instance: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("initialize on the new instance: the server answered %s", resp.Status)
	}
	sid := resp.Header.Get(sessionHeader)
	if sid == "" {
		return errors.New("initialize on the new instance named no session")
	}
	b.sessionID.Store(&sid)
	b.openServerStream(sid)
	b.errf("mcpbridge: session re-established; the relay continues")
	return nil
}

func (b *bridge) getSession() string {
	if p := b.sessionID.Load(); p != nil {
		return *p
	}
	return ""
}

func (b *bridge) getMessageURL() string {
	if p := b.messageURL.Load(); p != nil {
		return *p
	}
	return ""
}

func (b *bridge) authorize(req *http.Request) {
	if b.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.Token)
	}
	for name, value := range b.cfg.Headers {
		req.Header.Set(name, value)
	}
}

// fail records a terminal error: diagnostics to stderr, a JSON-RPC error to
// the client when the failed message expects a reply, and a signal to Run.
func (b *bridge) fail(msg []byte, text string) {
	b.errf("mcpbridge: %s", text)
	if id := requestID(msg); id != nil {
		payload, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]any{"code": -32000, "message": "termcp bridge: " + text},
		})
		if err == nil {
			b.writeOut(payload)
		}
	}
	select {
	case b.fatal <- errors.New("mcpbridge: " + text):
	default:
	}
	// Waking waitPendingReplies: the owed replies it waits for may never arrive
	// after a failure.
	b.fatalPending.Store(true)
	b.wakePending()
}

// writeOutWait is how long a write to stdout may wait for the prior write to finish.
//
// BOUNDED, NOT UNBOUNDED (issue #220). The comment above outTok documents the
// danger: a client that stops reading stdout leaves the write stuck in the OS.
// Five seconds is far longer than any working pipe needs and short enough that a
// caller gets an answer rather than waiting forever.
const writeOutWait = 5 * time.Second

func (b *bridge) writeOut(msg []byte) {
	timer := time.NewTimer(writeOutWait)
	defer timer.Stop()
	select {
	case <-b.outTok:
	case <-timer.C:
		b.errf("mcpbridge: dropping output because a prior write has not finished in %s; the client is probably not reading stdout", writeOutWait)
		return
	case <-b.ctx.Done():
		return
	}
	defer func() {
		select {
		case b.outTok <- struct{}{}:
		default:
		}
	}()

	_, _ = b.cfg.Out.Write(bytes.TrimRight(msg, "\r\n"))
	_, _ = b.cfg.Out.Write([]byte{'\n'})
}

func (b *bridge) errf(format string, args ...any) {
	// BEST-EFFORT SERIALISATION, NEVER A WAIT. A diagnostic is often the report of a
	// write that is already stuck, so waiting for the token before printing it would
	// delay the very failure being announced — and a bridge with no errTok at all
	// (a literal in a test) must not block here either.
	took := false
	select {
	case <-b.errTok:
		took = true
	default:
	}
	if took {
		defer func() { b.errTok <- struct{}{} }()
	}
	fmt.Fprintf(b.cfg.Err, format+"\n", args...)
}

// pendingWakeGen returns the generation a waiter should park on, creating the first
// one for a bridge built as a literal (tests do, and a nil generation would make the
// wait loop spin instead of blocking).
func (b *bridge) pendingWakeGen() chan struct{} {
	if p := b.pendingWake.Load(); p != nil {
		return *p
	}
	fresh := make(chan struct{})
	if b.pendingWake.CompareAndSwap(nil, &fresh) {
		return fresh
	}
	return *b.pendingWake.Load()
}

func (b *bridge) wakePending() {
	fresh := make(chan struct{})
	if old := b.pendingWake.Swap(&fresh); old != nil {
		close(*old)
	}
}
