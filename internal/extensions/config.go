// Package extensions implements termcp's extension layer: named, persisted
// templates for sessions whose capabilities are trimmed to what the template's
// author decided.
//
// The layer is deliberately thin. An extension does not add a second tool
// surface or a new transport — it is an ordinary session created from a stored
// template (command, mode, target profile) plus a Restriction (which tools the
// session accepts, which remote paths the file tools may touch) plus a note the
// agent reads as its operating instructions. The reconciler keeps each enabled
// extension's session warm and reports its state; everything else is the same
// session/shell/SFTP machinery an unrestricted session offers.
package extensions

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/open-mcp-ai/termcp/internal/forward"
	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
)

// Forward kinds name a port-forward's direction, after the OpenSSH flags. A
// forward declared on an extension is set up by the reconciler when its session
// comes up and torn down with it, so the author describes the tunnel once and
// the lifecycle follows the session.
const (
	ForwardDynamic = "dynamic" // -D: termcp listens on a local SOCKS5 port
	ForwardLocal   = "local"   // -L: termcp listens locally, target dials remote_host:remote_port
	ForwardRemote  = "remote"  // -R: the target listens, connections reach remote_host:remote_port
)

// MaxConfigSize caps a single extension file. Templates are small; a cap keeps
// a runaway write from filling the data directory.
const MaxConfigSize = 1 << 20

// THERE IS NO DEFAULT IDLE WINDOW, and that is a reversal worth stating.
//
// Ten minutes used to be the answer for a template that named no idle_timeout. It is the
// wrong default for the caller this product has: the extension is reached through a
// NUMBERED address, the number dies with the connection, and a caller that wrote the
// number down keeps using it — so a reap that happens while nobody is looking turns into
// three turns spent on a handle that can never come back. A forgotten process on the
// target is recoverable by whoever sees it; a handle that silently stopped existing is not.
//
// A template that wants collection says so (`idle_timeout = "10m"`), and 0 still means
// "never" explicitly (issue #227).

// Extension is one persisted template. Fields are grouped as the reader uses
// them: identity, the session template, the capability restriction, and the
// agent-facing note.
type Extension struct {
	// Identity. Name is the TOML-encoded file's directory name, not a TOML key,
	// so it is never stored inside the file it names.
	Name string `toml:"-"`
	// CAPABILITIES COME FROM WHAT THE TEMPLATE DECLARES, never from a label:
	// command, url, paths, forwards and mode are the whole vocabulary. A template
	// says what it wants to happen rather than which category it belongs to, which
	// is why there is no classification field to fill in.
	Target string `toml:"target,omitempty"` // legacy single-target profile name, or "internal"
	// Targets defines the hosts this extension runs on. When provided, each entry
	// names a host and its host-specific forwards, allowing different targets to bind
	// non-conflicting local ports while sharing the parent extension's command,
	// mode, and capabilities.
	Targets []TargetDecl `toml:"targets,omitempty"`
	// Description is the author's one-line summary, shown wherever the extension is
	// listed. It does NOT reach the model by itself: nothing about the set of
	// installed extensions goes into the MCP instructions, because the tool surface
	// must not grow with what is installed (see docs/clients.md).
	Description string   `toml:"description,omitempty"`
	Tags        []string `toml:"tags,omitempty"`
	Keywords    []string `toml:"keywords,omitempty"`
	// Enabled is this installation's answer, and it is READ from config.toml but
	// never written there: the package's file is replaced wholesale on an upgrade
	// and committed to a repository, so a local switch kept in it would be lost by
	// a pull and pushed back as a change. The writer is state.toml (SetEnabled).
	//
	// IT IS STILL DECODED HERE for two reasons: a package may ship `enabled = false`
	// as its own default, and a template written before state.toml existed has to
	// keep working rather than silently turning on.
	//
	// *bool so an explicit false survives; nil means enabled, so a file that omits
	// the key keeps working.
	Enabled *bool `toml:"enabled,omitempty"`

	// enabledNamed records that THIS call's arguments named `enabled`, which is the
	// only thing that should write it. Unexported so no TOML path can see it: the
	// difference between "the document happens to say false" and "a person turned it
	// off just now, so remember that" is exactly what must not be lost.
	enabledNamed bool

	// Session template — the fields of session.Config the author controls.
	// Mode is the primary shell's mode: "pty", "pipe", or "" for no shell at
	// all (a connection that exists to carry SFTP and forwards).
	//
	// There is deliberately no on_exit here. A session's OnExit closes the
	// container when its last shell ends by itself, which is the right answer for a
	// session someone started by hand and the wrong one for an extension: the
	// container is shared by every extension on the host, so one member's channel
	// exiting must not take the connection out from under the others. The
	// reconciler owns an extension session's lifecycle — it reopens a channel whose
	// process died and tears the connection down when the group empties — so the
	// field was accepted, stored, and ignored, which is worse than absent.
	Mode    string   `toml:"mode,omitempty"`
	Command string   `toml:"command,omitempty"`
	Args    []string `toml:"args,omitempty"`
	Rows    int      `toml:"rows,omitempty"`
	Cols    int      `toml:"cols,omitempty"`

	// Channels is the v2 spelling: a list of processes and endpoints, each with its
	// own name and host (issue #331). The four fields above are the v1 spelling of
	// the same thing for the case of exactly one, and the two do not combine — see
	// channel.go for why they are not merged.
	Channels []Channel `toml:"channel,omitempty"`

	// IdleTimeout closes the channel after this long with nothing asked of it. EMPTY
	// means it is not collected at all.
	//
	// IT APPLIES TO THE EXTENSIONS THE RECONCILER STARTS ON DEMAND — every enabled
	// template that is neither resident nor declares a forward — and is ignored for
	// one that is: a listener has no caller whose absence could mean "idle", so a
	// resident template is up from startup and stays up (issues #183, #227).
	//
	// A string rather than a time.Duration so the file reads the way the flag does
	// ("10m", "90s"). Empty means no collection; 0 spells that out.
	IdleTimeout string `toml:"idle_timeout,omitempty"`

	// Resident keeps this extension up for as long as termcp runs, instead of
	// starting it on demand and reaping it after IdleTimeout.
	//
	// THIS IS A DIFFERENT REASON FROM A FORWARD, and it used to have no way to be
	// said (issue #227). A template that declares a forward is resident because a
	// listener has no "use" moment to start it; a template with no forward can still
	// have a duty nobody calls in for — an MCP server holding a WebSocket so it can
	// push events, a poller writing into a log — and for that one every legal
	// IdleTimeout eventually killed it, silently, with the only workaround being a
	// semantic lie like `idle_timeout = "87600h"`. Resident says what those templates
	// meant: it is started at boot and restarted when it exits.
	Resident bool `toml:"resident,omitempty"`

	// Capability restriction. Both are whitelists; an empty value means
	// unrestricted, so a terminal that wants the full surface simply lists nothing.
	Allow []string `toml:"allow,omitempty"`
	Paths []string `toml:"paths,omitempty"`

	// URL is an HTTP MCP endpoint (streamable HTTP, or SSE when the path ends in
	// /sse). It is the alternative to Command/Args: instead of a program to run,
	// the template names a server to speak to, and the session
	// carries the in-process relay rather than a process. The relay runs inside
	// termcp (see pkg/mcpbridge), so this needs no second binary on the
	// target and no PATH lookup — the channel is the pipe, and termcp is both ends
	// of it.
	//
	// Target is still the profile the channel is opened on, so an HTTP MCP server
	// only reachable from a given host is pinned by naming that host.
	URL string `toml:"url,omitempty"`
	// Headers are extra request headers for that endpoint (e.g. a credential the
	// server wants outside the Authorization header). They belong with URL: a
	// template that names a server without saying how to authenticate to it is
	// only half a template.
	Headers map[string]string `toml:"headers,omitempty"`

	// TermcpTool names an MCP tool of this extension's server that speaks TERM/1,
	// which makes the extension a downstream this instance can route to instead of
	// a peer it can only call (#274). Empty means "this server does not speak
	// TERM/1", which is the default and today's behaviour.
	//
	// It is a NAME, not a guess. The protocol's boundary is a declaration by the
	// downstream, never an inference from arguments that happen to look like a
	// command line: a server whose `recall` tool takes a natural-language query
	// would be silently promoted to a router, and every call through it would
	// mean something else.
	//
	// Only meaningful with URL, because a stdio command's tools are reached the
	// same way and the declaration would be ambiguous about which layer answers.
	TermcpTool string `toml:"termcp_tool,omitempty"`

	// Notes are the agent's operating instructions — the recipe the reconciler
	// hands out with the session handle. For an extension this is the product
	// documentation an agent can actually act on.
	Notes string `toml:"notes,omitempty"`

	// Alias is the extension's own command vocabulary, exposed as `<ext>.<alias>`
	// (`jira.search`). The expansion is a termcp command line whose `$1…$N` and
	// `$NAME` references are filled from the caller's invocation, exactly as a
	// user-defined alias's are — so a template can say "this server is reachable
	// as these verbs" and an install is all it takes to get the commands.
	//
	// WHY DOTTED, WHY ALWAYS QUALIFIED. Two extensions both declaring `search`
	// cannot both own the bare word, and a bare name that works only while exactly
	// one template defines it is hidden state a caller cannot see. The dot names
	// where a command comes from; `ls alias` prints the same spelling.
	Alias map[string]string `toml:"alias,omitempty"`

	// Forwards are declared tunnels, set up when the session comes up.
	Forwards []ForwardDecl `toml:"forward,omitempty"`

	// Exposes publish THIS INSTANCE'S HTTP surface on the target (issue #321). A
	// forward carries bytes to a TCP address; an expose carries requests to the
	// handler termcp already serves, so nothing here opens a port on either machine:
	// the far sshd listens, and each accepted channel is handed to http.Serve.
	Exposes []ExposeDecl `toml:"expose,omitempty"`
}

// Fingerprint summarizes the fields this template runs from, as a comparable
// string. It is the reconciler's answer to "is this a different template", and it
// is exported because the MCP layer needs the same answer for a different
// question: whether the peer it mounted was dialled from the template the file
// describes NOW (issue #282). Two callers, one definition — a peer that decided
// for itself which fields matter would drift from the instance the reconciler
// rebuilds, which is exactly the disagreement #282 was.
func (e *Extension) Fingerprint() string { return fingerprint(e) }

// IsEnabled reports whether the reconciler should push this extension toward
// available. Absence of the key means yes.
func (e *Extension) IsEnabled() bool {
	if e.Enabled == nil {
		return true
	}
	return *e.Enabled
}

// SetEnabled stores the flag in a form that round-trips through TOML.
//
// IT ALSO MARKS THE ANSWER AS CHOSEN, which is what routes the write to state.toml
// instead of the package's document. Every caller that sets this field is choosing —
// Load is the one exception, and it assigns the field directly rather than coming
// through here, because reading a stored answer is not making one.
func (e *Extension) SetEnabled(v bool) {
	e.Enabled = &v
	e.enabledNamed = true
}

// ForwardDecl is one port-forward the reconciler establishes on the extension's
// session. Field meanings follow the forward MCP tool's arguments exactly, which
// is why the listening address has two names: the side doing the listening is the
// target for -R and this host for -L/-D, and one field cannot say both.
type ForwardDecl struct {
	DirectionKind string `toml:"kind" json:"kind"`
	// BindHost is what -L and -D listen on in this host; empty means loopback.
	BindHost string `toml:"bind_host,omitempty"`
	// LocalHost is what -R listens on in the TARGET host.
	LocalHost  string `toml:"local_host,omitempty"`
	LocalPort  int    `toml:"local_port,omitempty"`  // 0 = picked at runtime
	RemoteHost string `toml:"remote_host,omitempty"` // local: where the target dials
	RemotePort int    `toml:"remote_port,omitempty"`

	// Via names the host whose CONNECTION carries this tunnel, when it is not the
	// extension's own (issue #330).
	//
	// WHY IT IS NEEDED AT ALL. A template's session decides two things at once: where
	// the channel runs and where the tunnel is built. That is right for the common case
	// and wrong for one shape — an extension that mounts an outbound MCP endpoint AND
	// listens on a machine it does not run on (a VPS dialling back in). Until this
	// field, that shape needed two templates, because a `url` template's session is
	// always the loopback one (its channel runs termcp's own bridge) and a `-R` on it
	// could therefore only listen locally.
	//
	// EMPTY MEANS THE EXTENSION'S OWN SESSION, which is exactly today's behaviour, so
	// every existing template keeps its meaning.
	//
	// IT NAMES A CONNECTION, NOT A TARGET. The extension still has ONE target, so
	// `/ext/{name}/stream` and `open ext` stay unambiguous: a via host is a connection
	// opened for the tunnel and nothing else (no channel, no capability set).
	Via string `toml:"via,omitempty"`
}

// ExposeDecl is one path whitelist published to a target over ssh -R (issue #321).
//
// TRANSPORT, NOT KIND. `ForwardDecl`'s direction field is called kind in TOML and this
// one deliberately does not repeat that word: the whole reason it is a second type is
// that "what carries the bytes" and "which way they go" are different questions, and a
// shared vocabulary would put them back in one field.
type ExposeDecl struct {
	Transport  string `toml:"transport,omitempty"` // "http"; empty means http
	RemoteHost string `toml:"remote_host,omitempty"`
	RemotePort int    `toml:"remote_port,omitempty"` // 0 = the far sshd picks
	// Paths is the whitelist. Exact match, no wildcards, empty means the declaration is
	// invalid rather than "everything": an expose that names no path is a typo or a
	// misread, and both answers ("serve the whole API", "serve nothing") are worse than
	// refusing to save it.
	Paths []string `toml:"paths,omitempty"`
}

// TargetDecl defines one host binding under an extension. Any host-specific
// configuration that would otherwise conflict across targets (such as local
// forward listen ports) hangs directly off this host entry.
type TargetDecl struct {
	Host     string        `toml:"host" json:"host"`
	Forwards []ForwardDecl `toml:"forward,omitempty" json:"forwards,omitempty"`
}

// EffectiveTargets returns the target bindings of the extension. If Targets is
// non-empty, it is returned; otherwise, a legacy Target string is wrapped.
func (e *Extension) EffectiveTargets() []TargetDecl {
	if len(e.Targets) > 0 {
		return e.Targets
	}
	if e.Target != "" {
		return []TargetDecl{{Host: e.Target, Forwards: e.Forwards}}
	}
	return nil
}

// TargetFor finds the matching TargetDecl by host name, or returns the first
// target if host is empty and exactly one target exists.
func (e *Extension) TargetFor(host string) (TargetDecl, bool) {
	targets := e.EffectiveTargets()
	if len(targets) == 0 {
		return TargetDecl{}, false
	}
	host = strings.TrimSpace(host)
	if host == "" {
		if len(targets) == 1 {
			return targets[0], true
		}
		return TargetDecl{}, false
	}
	for _, t := range targets {
		if t.Host == host {
			return t, true
		}
	}
	return TargetDecl{}, false
}

// Lazy reports whether the reconciler waits for a caller before bringing this
// extension up. It does not when the template is resident, and it does not when it
// declares a forward: a tunnel is a service with no "use" moment to start it, so it
// is established at startup and kept (issue #183). `resident = true` is the same
// promise for a template whose duty is not a listener (issue #227).
func (e *Extension) Lazy() bool {
	if e.Resident {
		return false
	}
	targets := e.EffectiveTargets()
	if len(targets) == 0 {
		return len(e.Forwards) == 0
	}
	for _, t := range targets {
		if len(t.Forwards) > 0 {
			return false
		}
	}
	return true
}

// LazyForTarget reports whether this host entry has no resident forward.
func (t TargetDecl) Lazy() bool { return len(t.Forwards) == 0 }

// IdleTimeoutDuration is the configured idle window, or the default when the key
// is absent. An unparsable or non-positive value is an error rather than a
// silent fallback: a caller that wrote "10 minutes" meant something, and running
// with ten minutes instead of what it wrote is the kind of help that hides a
// typo.
func (e *Extension) IdleTimeoutDuration() (time.Duration, error) {
	raw := strings.TrimSpace(e.IdleTimeout)
	if raw == "" {
		// Absent means "not collected": see the note where the old default used to be.
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("idle_timeout is not a duration (%q): write it as a Go duration, such as 10m or 90s", e.IdleTimeout)
	}
	// ZERO MEANS "NO IDLE COLLECTION", the same word the daemon's own
	// --idle-timeout uses (issue #227). An extension that carries a background duty
	// — an MCP server holding a WebSocket so it can push events — is not idle when
	// nobody calls a tool, and it had no way to say so: every legal window eventually
	// reaped it, and the only workaround was a semantic lie like "87600h".
	if d < 0 {
		return 0, fmt.Errorf("idle_timeout cannot be negative, got %q; write 0 to disable idle collection", e.IdleTimeout)
	}
	return d, nil
}

// normalizeTerms keeps the first spelling of each tag or keyword in author order.
func normalizeTerms(terms []string) []string {
	var out []string
	for _, raw := range terms {
		term := strings.TrimSpace(raw)
		if term != "" && !slices.ContainsFunc(out, func(prev string) bool { return strings.EqualFold(prev, term) }) {
			out = append(out, term)
		}
	}
	return out
}

// Normalize trims whitespace and fills the defaults an author would otherwise
// have to restate. It is idempotent, so calling it on a loaded extension is
// safe and keeps hand-edited files tidy after one save.
func (e *Extension) Normalize() {
	e.Name = strings.TrimSpace(e.Name)
	e.Tags = normalizeTerms(e.Tags)
	e.Keywords = normalizeTerms(e.Keywords)
	e.IdleTimeout = strings.TrimSpace(e.IdleTimeout)
	e.Target = strings.TrimSpace(e.Target)
	e.Mode = strings.TrimSpace(e.Mode)
	e.Command = strings.TrimSpace(e.Command)
	e.URL = strings.TrimSpace(e.URL)
	e.TermcpTool = strings.TrimSpace(e.TermcpTool)
	// An empty headers map is the same as none, and a header name is an HTTP
	// token: a blank one is dropped rather than sent as a request line nobody can
	// parse.
	for name, value := range e.Headers {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			delete(e.Headers, name)
			continue
		}
		if trimmed != name {
			delete(e.Headers, name)
			e.Headers[trimmed] = value
		}
	}
	if len(e.Headers) == 0 {
		e.Headers = nil
	}
	for i := range e.Args {
		e.Args[i] = strings.TrimSpace(e.Args[i])
	}
	for i := range e.Channels {
		e.Channels[i].Normalize(e.Target, i)
	}
	for i := range e.Forwards {
		e.Forwards[i].Normalize()
	}
	for i := range e.Exposes {
		e.Exposes[i].Normalize()
	}
	for i := range e.Targets {
		e.Targets[i].Host = strings.TrimSpace(e.Targets[i].Host)
		for j := range e.Targets[i].Forwards {
			e.Targets[i].Forwards[j].Normalize()
		}
	}
}

// Normalize fills a forward's conventional defaults.
func (f *ForwardDecl) Normalize() {
	f.DirectionKind = strings.TrimSpace(strings.ToLower(f.DirectionKind))
	f.BindHost = strings.TrimSpace(f.BindHost)
	f.LocalHost = strings.TrimSpace(f.LocalHost)
	f.RemoteHost = strings.TrimSpace(f.RemoteHost)
	f.Via = strings.TrimSpace(f.Via)
	// -L reaches a host as seen from the target, where localhost is the usual
	// intent; -R names its own target explicitly, so it gets no default.
	if f.DirectionKind == ForwardLocal && f.RemoteHost == "" {
		f.RemoteHost = "localhost"
	}
	if f.DirectionKind == ForwardRemote && f.LocalHost == "" {
		// LOOPBACK, LIKE EVERY OTHER DEFAULT HERE. The port is opened on the TARGET,
		// and 0.0.0.0 there publishes an authenticated tunnel to that machine's whole
		// network — which is a decision, not a default. `ssh -R` made the same move for
		// the same reason; a caller that means to publish says so with --local-host.
		f.LocalHost = "127.0.0.1"
	}
	// A template that wrote local_host on a -L/-D declaration meant the address
	// this host listens on -- the reading the field now has under its own name.
	// Those declarations were accepted and ignored before, so honouring the
	// intent here costs nothing and fixes them rather than keeping them broken.
	if (f.DirectionKind == ForwardLocal || f.DirectionKind == ForwardDynamic) && f.BindHost == "" {
		f.BindHost = f.LocalHost
	}
}

// Validate checks the template so a broken extension is refused at save time
// rather than failing every time the reconciler tries to bring it up. It
// assumes Normalize has run.
func (e *Extension) Validate() error {
	if err := sshconfig.ValidateName(e.Name); err != nil {
		return fmt.Errorf("invalid extension name: %w", err)
	}
	if e.Target == "" && len(e.Targets) == 0 {
		return fmt.Errorf("target is required (an ssh_config profile name or \"internal\"), or a [[targets]] list naming the hosts this extension runs on")
	}
	// ONE SPELLING, NOT TWO. A file carrying both `target` and `[[targets]]` would
	// leave "which hosts does this run on" with two answers, and the runtime would
	// have to pick one silently.
	if e.Target != "" && len(e.Targets) > 0 {
		return fmt.Errorf("target and [[targets]] are alternatives: target names one host, [[targets]] names several. Move %q into the list, or drop the list", e.Target)
	}
	if len(e.Targets) > 0 {
		seen := make(map[string]bool, len(e.Targets))
		for i, t := range e.Targets {
			if t.Host == "" {
				return fmt.Errorf("targets #%d has no host: every entry needs host = \"<ssh_config profile>\"", i+1)
			}
			if err := sshconfig.ValidateName(t.Host); err != nil {
				return fmt.Errorf("targets #%d host: %w", i+1, err)
			}
			// A HOST APPEARS ONCE. Two entries for one machine are two channels on one
			// connection with no way to tell them apart, and the second one's forwards
			// would collide with the first's.
			if seen[t.Host] {
				return fmt.Errorf("targets #%d repeats host %q: each host appears once", i+1, t.Host)
			}
			seen[t.Host] = true
			for j := range t.Forwards {
				if err := t.Forwards[j].Validate(); err != nil {
					return fmt.Errorf("targets #%d (%s) forward #%d: %w", i+1, t.Host, j+1, err)
				}
				// ONE TUNNEL HAS ONE PLACE TO BE BUILT (issue #330). A forward listed
				// under a [[targets]] entry already names its carrier — that entry's
				// host — so a `via` here would be a second answer to the same question,
				// and the runtime would have to pick one silently.
				if t.Forwards[j].Via != "" {
					return fmt.Errorf("targets #%d (%s) forward #%d: via does not apply here — this forward already "+
						"belongs to host %q, and that is where its tunnel is built. Move the forward to the top "+
						"level (next to target = …) if you need it on a different host.",
						i+1, t.Host, j+1, t.Host)
				}
			}
		}
		// The legacy top-level list belongs to the legacy top-level target; with a
		// [[targets]] list there is no single host for it to hang off.
		if len(e.Forwards) > 0 {
			return fmt.Errorf("forwards belong to a host: move [[forward]] under the [[targets]] entry it listens for, since two targets cannot both bind the same local port")
		}
	}
	switch e.Mode {
	case "", "pty", "pipe":
	default:
		return fmt.Errorf("mode must be pty, pipe or empty (no shell), got %q", e.Mode)
	}
	// ONE SPELLING PER FILE (issue #331). A template that carries both a top-level
	// command/url/mode and a [[channel]] list would leave "what runs" with two answers
	// and no rule for combining them, so it is refused by name rather than merged.
	if len(e.Channels) > 0 {
		for _, pair := range []struct{ key, val string }{
			{"command", e.Command}, {"url", e.URL}, {"mode", e.Mode},
		} {
			if pair.val != "" {
				return fmt.Errorf("%s at the top level and [[channel]] are alternatives: a channel list names what runs, "+
					"one entry at a time. Move %s into the entry that runs it, or drop the list", pair.key, pair.key)
			}
		}
		if len(e.Args) > 0 || len(e.Headers) > 0 {
			return fmt.Errorf("args and headers belong to a channel: move them into the [[channel]] entry that uses them")
		}
		if err := e.validateChannels(); err != nil {
			return err
		}
	}
	// A pipe has no login shell to fall back to, so a commandless pipe would
	// start a channel that can do nothing — refuse it here rather than at dial.
	// An HTTP endpoint is the one exception: there the relay IS the command, and
	// the template names a server instead of a program.
	if e.Mode == "pipe" && e.Command == "" && e.URL == "" {
		return fmt.Errorf("mode=pipe requires a command (a pipe channel has no fallback shell)")
	}
	// URL AND COMMAND STILL EXCLUDE EACH OTHER, and the reason is mechanical rather
	// than conceptual: a template gets ONE channel, and both fields claim it. With
	// `url` what runs on the channel is termcp's bridge (resolve() replaces cmd/args
	// with bridgeCommand), so a `command` here would be saved and silently never run.
	//
	// "Start the server, then connect to it" IS a real need — an HTTP MCP server that
	// termcp itself brings up — but it needs TWO channels (one daemon, one bridge),
	// which the template cannot express yet. Refusing is what keeps that gap visible;
	// accepting would ship a field that does nothing.
	// A DECLARATION NEEDS A PEER TO DECLARE ABOUT. termcp_tool names a tool of a
	// mounted MCP server; with no url there is no such server, and the field would
	// be a promise nothing can keep. Refusing at save time is the same choice the
	// url/command pair makes above: a field that silently does nothing is worse
	// than one that says why it cannot be used.
	if e.TermcpTool != "" && e.URL == "" {
		return fmt.Errorf("termcp_tool names a tool of the extension's MCP server, so it needs url: without one there is no server to name a tool of. " +
			"Set url to the server's endpoint, or drop termcp_tool")
	}
	if e.URL != "" && e.Command != "" {
		return fmt.Errorf("url and command are alternatives on one channel: with url, the channel runs termcp's bridge, so a command here would never execute. " +
			"Split it in two for now — one extension runs the server, another takes its url — or use a stdio command that speaks MCP itself")
	}
	if e.URL != "" {
		if err := validEndpointURL(e.URL); err != nil {
			return err
		}
		// THE TARGET OF A url EXTENSION IS THE MACHINE THE CONNECTION LEAVES FROM (#233).
		//
		// When target = "internal", requests leave from this process's own network, so
		// `http://127.0.0.1:8080` reaches this host's loopback.
		//
		// When target names a remote host (e.g. `target = "prod-box"`), requests leave
		// from THAT host's network: the in-process bridge dials inside that host's SSH
		// connection. A URL naming 127.0.0.1 then reaches the remote host's loopback,
		// and private network addresses (10.x, 192.168.x) are resolved from its side.
		// No port forward is needed on this machine, no listening port is bound, and
		// two extensions reaching the same remote service cannot collide.
		//
		// The relay speaks HTTP; there is no channel for a pty to own.
		if e.Mode != "" && e.Mode != "pipe" {
			return fmt.Errorf("url requires mode=pipe (the bridge speaks a line protocol, not a terminal)")
		}
	}
	for _, b := range [2]int{e.Rows, e.Cols} {
		if b < 0 || b > 1000 {
			return fmt.Errorf("rows and cols must be 0 (default) or 1-1000")
		}
	}
	// AN EXTENSION MUST EXPLICITLY DECLARE AT LEAST ONE CAPABILITY.
	// An author must declare what the extension actually does (a command, an mcp url,
	// exposed file paths, port forwards, or an interactive pty shell). Declaring none
	// of these is an empty container.
	if !e.declaresCapability() {
		return fmt.Errorf("extension declares no capability: explicitly specify at least one of command, url, paths, forward, or mode=pty")
	}
	// A via THAT NAMES THE EXTENSION'S OWN CONNECTION IS A NO-OP SPELLED AS A DECISION.
	// Refused by name, because the two spellings would otherwise look like two
	// behaviours and behave identically — and the author would believe the tunnel had
	// been moved when it had not.
	ownSession := e.SessionHost()
	for i := range e.Forwards {
		if err := e.Forwards[i].Validate(); err != nil {
			return fmt.Errorf("forward #%d: %w", i+1, err)
		}
		if via := e.Forwards[i].Via; via != "" && via == ownSession {
			return fmt.Errorf("forward #%d: via = %q is this extension's own connection, so it changes nothing — "+
				"omit via to mean it. A url template's connection is internal (its channel runs the bridge), "+
				"which is why a tunnel that should listen on %q has to say so here", i+1, via, ownSession)
		}
	}
	for i := range e.Exposes {
		if err := e.Exposes[i].Validate(); err != nil {
			return fmt.Errorf("expose #%d: %w", i+1, err)
		}
	}
	if e.Resident && strings.TrimSpace(e.IdleTimeout) != "" {
		return fmt.Errorf("resident = true and idle_timeout are alternatives: a resident extension is up from startup and stays up, so an idle collection window has nothing to apply to (remove idle_timeout or drop resident = true)")
	}
	if _, err := e.IdleTimeoutDuration(); err != nil {
		return err
	}
	// Compile the restriction now so a bad pattern is reported to whoever saved
	// the extension, not to an agent that reaches for a file later.
	if _, err := session.NewRestriction(e.Allow, e.Paths); err != nil {
		return err
	}
	return nil
}

// Validate checks a declared forward against the same rules the forward tool
// enforces, so a tunnel that cannot be created is caught at save time.
func (f *ForwardDecl) Validate() error {
	switch f.DirectionKind {
	case ForwardDynamic:
		// Only a listen port, and even that is optional.
	case ForwardLocal:
		if !validPort(f.RemotePort, 1) {
			return fmt.Errorf("local forward requires remote_port (1-65535)")
		}
	case ForwardRemote:
		if !validPort(f.LocalPort, 1) {
			return fmt.Errorf("remote forward requires local_port (1-65535)")
		}
		if f.RemoteHost == "" || !validPort(f.RemotePort, 1) {
			return fmt.Errorf("remote forward requires remote_host and remote_port")
		}
	default:
		return fmt.Errorf("forward direction must be dynamic, local or remote (the TOML key is `kind`), got %q", f.DirectionKind)
	}
	// The listen port is the one field every kind carries, and every kind lets it
	// be left at 0 ("pick one"), so its range is checked once, after the kinds.
	if !validPort(f.LocalPort, 0) {
		return fmt.Errorf("local_port out of range (0-65535)")
	}
	// A SOCKS5 proxy this server runs performs no authentication, so a template
	// asking for one on a public interface would publish an open proxy. Refuse it
	// at save time, where the author can read the reason, rather than at every
	// reconcile -- and point at the forward that does publish one service.
	if f.DirectionKind == ForwardDynamic && !forward.IsLoopbackHost(f.BindHost) {
		return fmt.Errorf("a dynamic (SOCKS5) forward binds loopback only: it performs no authentication, so %q would be an open proxy (use kind = \"local\" to publish one service)", forward.ResolveBindHost(f.BindHost))
	}
	// via NAMES A CONNECTION, so it needs a form that HAS a connection on this side.
	// A dynamic forward with via would be a SOCKS proxy standing on somebody else's
	// connection while listening here — a shape nobody asked for, and one whose
	// failure would be indistinguishable from the far host being down.
	if f.Via != "" && f.DirectionKind == ForwardDynamic {
		return fmt.Errorf("via does not apply to a dynamic forward: a SOCKS proxy is opened on the connection that listens, " +
			"so there is nothing for via to carry (use kind = \"remote\" to listen on another host)")
	}
	return nil
}

// validPort reports whether p is a usable port number, with 0 allowed only when
// lo is 0 — the difference between a port a tunnel cannot do without and one it
// may leave for the runtime to pick.
func validPort(p, lo int) bool {
	return p >= lo && p <= 65535
}

// validEndpointURL checks an HTTP MCP endpoint the bridge will be pointed at. It
// is a shape check, not a reachability one: what it refuses is a value that
// cannot be a URL at all, so the author learns at save time instead of from a
// failure three walks later.
func validEndpointURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid url %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("url %q must be http or https", raw)
	}
	if u.Host == "" {
		return fmt.Errorf("url %q names no host", raw)
	}
	return nil
}

// Parse decodes TOML bytes into an Extension without validating. Callers that
// round-trip a file through an editor use this; Save validates separately.
//
// A KEY UNDER [[targets]] THAT NOTHING READS IS REFUSED (#332). It used to be
// ignored, so a hand-written entry carrying `command = "node"`, or a `resident`
// nobody implemented, loaded as a template without it: the file said one thing and
// the extension did another, which is the reading that costs an author their
// experiment rather than their build.
//
// THE REFUSAL IS SCOPED TO targets ON PURPOSE. An unknown top-level key is left
// alone, because the fixtures that carry one are also the files a newer termcp
// wrote — a package installed from a share, a template copied from a machine on a
// later build — and "this build is older than the file" must not be reported as
// "the file is broken". An entry, by contrast, has had exactly one shape since it
// existed (host and forward), so a key nobody reads there is a spelling mistake or
// a field an author expected the entry to own. A wrong TYPE is still answered by
// the decoder above ("incompatible types: TOML value has type boolean; destination
// has type string"), so the two failures never read the same.
func Parse(data []byte) (*Extension, error) {
	if len(data) > MaxConfigSize {
		return nil, fmt.Errorf("extension config too large (max %d bytes)", MaxConfigSize)
	}
	var e Extension
	md, err := toml.Decode(string(data), &e)
	if err != nil {
		return nil, fmt.Errorf("extension toml: %w", err)
	}
	if err := refuseUnknownTomlTargetKeys(md); err != nil {
		return nil, err
	}
	return &e, nil
}

// refuseUnknownTomlTargetKeys reports the keys inside [[targets]] — or inside a nested
// [[targets.forward]] — that decoding left on the table.
//
// MetaData.Undecoded is the decoder's own account of what it could not place, so
// this asks the parser rather than keeping a second list of legal keys that would
// drift from the struct the moment a field is added.
func refuseUnknownTomlTargetKeys(md toml.MetaData) error {
	var unknown []string
	for _, key := range md.Undecoded() {
		// The path is already hierarchical ("targets.resident"), which is why the
		// prefix test covers a nested unknown key as well as a direct one.
		if len(key) > 0 && key[0] == "targets" {
			unknown = append(unknown, key.String())
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	word := "key"
	if len(unknown) > 1 {
		word = "keys"
	}
	return fmt.Errorf("[[targets]] has unknown %s: %s. A targets entry takes host = \"<ssh_config profile>\" and its own [[targets.forward]] entries; command, args, mode, url, resident, allow, paths and idle_timeout belong on the extension, outside the list",
		word, strings.Join(unknown, ", "))
}

func (x *ExposeDecl) Normalize() {
	x.Transport = strings.TrimSpace(strings.ToLower(x.Transport))
	if x.Transport == "" {
		x.Transport = "http"
	}
	x.RemoteHost = strings.TrimSpace(x.RemoteHost)
	var kept []string
	for _, p := range x.Paths {
		p = strings.TrimSpace(p)
		if p != "" {
			kept = append(kept, p)
		}
	}
	x.Paths = kept
}

func (x *ExposeDecl) Validate() error {
	if x.Transport != "http" {
		return fmt.Errorf("expose transport must be \"http\", got %q", x.Transport)
	}
	if !validPort(x.RemotePort, 0) {
		return fmt.Errorf("remote_port out of range (0-65535)")
	}
	if len(x.Paths) == 0 {
		return fmt.Errorf("expose requires at least one path: an empty whitelist would expose nothing (name the endpoints, e.g. paths = [\"/api/term\"])")
	}
	for _, p := range x.Paths {
		if !strings.HasPrefix(p, "/") {
			return fmt.Errorf("expose path %q must start with \"/\": it matches the HTTP request path exactly", p)
		}
		if strings.ContainsAny(p, "*?[") {
			return fmt.Errorf("expose path %q contains wildcards: whitelist matching is exact equality, wildcards are not supported", p)
		}
	}
	return nil
}

// SessionHost is the host whose connection carries this extension's channel.
//
// IT IS NOT ALWAYS Target: a url template's channel runs termcp's own bridge, so its
// session is the loopback one and the declared target rides as `--via` inside the
// bridge's argv (#233). Both places that need to know — the forward check above and
// `via` compared against "the extension's own connection" — must agree, which is why
// this is one method rather than a condition repeated at each call site.
func (e *Extension) SessionHost() string {
	// A TEMPLATE WITH NO CHANNEL STILL HAS A CONNECTION: a file window, a card that is
	// only forwards. Its connection is its target's.
	if ch, ok := e.ChannelNamed(""); ok {
		return ch.Host(strings.TrimSpace(e.Target))
	}
	return strings.TrimSpace(e.Target)
}

// declaresCapability reports whether the document says what the extension does at all,
// which is what the save refuses when nothing is declared. The forward editor asks the
// same question for a narrower reason: the last tunnel it removes may be the last thing
// in the file, and then the `target` line written for it has nothing left to name.
func (e *Extension) declaresCapability() bool {
	// A CHANNEL LIST IS THAT SAME DECLARATION, one entry at a time (issue #331).
	if e.Command != "" || e.URL != "" || len(e.Paths) > 0 || len(e.Forwards) > 0 ||
		len(e.Exposes) > 0 || e.Mode == "pty" || len(e.Channels) > 0 {
		return true
	}
	for _, t := range e.Targets {
		if len(t.Forwards) > 0 {
			return true
		}
	}
	return false
}
