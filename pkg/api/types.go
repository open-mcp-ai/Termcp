package api

import "context"

// KeyboardInteractiveFunc answers one SSH round. Stop waiting on ctx.Done()
// and keep questions and answers out of logs and storage.
// Hop is the configured host:port of the peer asking this round.
type KeyboardInteractiveFunc func(ctx context.Context, hop, name, instruction string, questions []string, echos []bool) ([]string, error)

type AuthChallenge struct {
	ChallengeID string   `json:"challenge_id"`
	FlowID      string   `json:"flow_id"`
	Round       int      `json:"round"`
	Hop         string   `json:"hop,omitempty"`
	Name        string   `json:"name,omitempty"`
	Instruction string   `json:"instruction,omitempty"`
	Questions   []string `json:"questions"`
	Echos       []bool   `json:"echos"`
}

type AuthAnswer struct {
	ChallengeID string   `json:"challenge_id"`
	Answers     []string `json:"answers"`
}

// SessionStatus represents the current state of a session.
type SessionStatus string

const (
	SessionRunning SessionStatus = "running"
	SessionExited  SessionStatus = "exited"
	SessionError   SessionStatus = "error"
)

// LessShellCreationOrder reports whether a precedes b in creation order: by
// CreatedAt, then by ID so the order is total and stable.
//
// This is the order a shell's channel index counted before the index was stored
// (see session.SnapshotShells), so it decides which shell a legacy manifest's
// termcp://#<session>:N resolves to. It lives on the shared type rather than in
// each package that sorts shells — storage sorts the persisted snapshot, session
// sorts its in-memory one — because the two must agree: a tie broken by directory
// or map order would let the same locator resolve to different channels.
func LessShellCreationOrder(a, b Session) bool {
	if a.CreatedAt == b.CreatedAt {
		return a.ID < b.ID
	}
	return a.CreatedAt < b.CreatedAt
}

// SessionMode represents the execution mode for one shell channel.
type SessionMode string

const (
	ModePTY  SessionMode = "pty"
	ModePipe SessionMode = "pipe"
)

// Session holds metadata for an interactive process session.
//
// Timestamps are Unix milliseconds, the one time representation this project
// stores and serves: log.jsonl marks, manifests, and every JSON API response
// use it. Formatting for display is the client's job (see the Web UI's
// fmtTime), so a value never has to be parsed back out of a string.
type Session struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	// Index is a shell's channel number inside its session: the N of
	// termcp://#<session>:N and the number in the shell-N tab label. It is
	// assigned when the channel is created and never reused or renumbered, so a
	// locator copied from the UI keeps naming the same shell after other channels
	// are closed. A session record is not a channel, so it carries no index.
	Index int `json:"index,omitempty"`
	// Mode is a per-shell property: each shell channel picks its own ("pty" for
	// an interactive terminal, "pipe" for a line-oriented run-to-exit command).
	// It is empty on session records — a session is a connection container and
	// owns no mode. The session_start mode is merely the mode of the first shell.
	Mode     SessionMode   `json:"mode,omitempty"`
	Status   SessionStatus `json:"status"` // running | exited | error
	ExitCode *int          `json:"exit_code"`
	// ExitReason is WHY the session left `running`, in the words the transcript
	// used: a transport that died under it, a transport that ended cleanly, or a
	// close the caller asked for. Empty means nothing recorded it.
	//
	// It is persisted with the manifest because the caller who needs it is asking
	// precisely when the session is no longer live: a restarted process restores the
	// session as DEAD, and "why" is the one fact it cannot reconstruct from anything
	// else on disk (issue #176). `get` prints it.
	ExitReason string `json:"exit_reason,omitempty"`
	CreatedAt  int64  `json:"created_at"` // Unix ms
	UpdatedAt  int64  `json:"updated_at"` // Unix ms
	Rows       int    `json:"rows"`
	Cols       int    `json:"cols"`
	// SSHConfig is the canonical, non-secret profile name used to create this session.
	// It is separate from Name because callers may rename a session after it starts.
	SSHConfig string `json:"ssh_config,omitempty"`
	// UseHost marks a session that exists to make short-circuit work visible: the
	// `use:<host>` container that `run use:<host> $1` creates and then keeps for reuse
	// (issue #255). It is a session like any other — it archives, it can be closed —
	// but two rules follow from the marker: `open`/`connect` must NOT pick it up as a
	// reusable target (its channels are consumed one command at a time by whoever
	// calls next), and the UI shows it as `use` rather than as something a person
	// connected.
	UseHost bool `json:"use_host,omitempty"`
	// DetectedShell is the shell family or binary detected for the target environment (e.g. "pwsh", "cmd", "bash") (issue #208.1).
	DetectedShell string `json:"detected_shell,omitempty"`
	// OS is the target's operating system as one of windows/linux/darwin/bsd/solaris/
	// other (issue #318). A caller that has this does not have to discover the platform by
	// running a command that fails on the wrong one.
	//
	// IT IS EMPTY UNTIL SOMETHING DETERMINES IT, and empty means "not known" rather than
	// "a unix". The alternative — assuming unix because the transport is SSH — is exactly
	// the guess that cost three turns on a Windows node.
	OS string `json:"os,omitempty"`
	// OSSource says how OS was determined: "local" (the built-in loopback profile, which
	// is this machine), "probe" (a one-shot exec channel), or "config" (an operator or an
	// embedder said so). It is what separates a measurement from an inference.
	OSSource string `json:"os_source,omitempty"`
	// SSHEndpoint is a coarse hint for clients: "internal" (built-in loopback SSH) or "remote" (no host/user/port exposed).
	SSHEndpoint string `json:"ssh_endpoint,omitempty"`
	// ApprovalMode reports whether this session gates input behind N-person
	// approval. It is a session-level policy, not a per-shell one: turning it on
	// covers every shell channel in the session. The Web UI reads it to show that
	// typing is refused and to offer the approval composer instead.
	ApprovalMode bool `json:"approval_mode,omitempty"`
	// ApprovalNeed is the number of distinct approvers required while
	// ApprovalMode is on.
	ApprovalNeed int `json:"approval_need,omitempty"`
	// ApprovalScopes is what review holds: empty means every gated kind (the
	// default), otherwise the narrowed set (issue #75). Derived from live state
	// like the two fields above, so a manifest cannot claim a scope the session
	// does not enforce.
	ApprovalScopes []string `json:"approval_scopes,omitempty"`
	// Namespace marks a session as infrastructure rather than something a user
	// asked for: the extension layer keeps one session warm per host and
	// capability set, and those belong to the extension column rather than on the
	// session and archive cards (see internal/ns). Empty is the default and means
	// an ordinary session, so every session that predates namespaces stays listed
	// exactly as it was. It is persisted with the manifest because a restored
	// session must come back hidden: the tag is the only thing that tells the next
	// process this connection was not the user's.
	Namespace string `json:"namespace,omitempty"`

	// Shells is a per-shell metadata snapshot, populated only when the session is
	// persisted/restored so a DEAD session can still render its tabs after a
	// restart. Never set on a live running session's Info().
	Shells []Session `json:"shells,omitempty"`
}

// LogStatus classifies a span of a shell's log.bin.
//
// The set is open: adding a status only means introducing a new value, the
// on-disk schema does not change.
type LogStatus string

const (
	// LogOutput is bytes produced by the shell.
	LogOutput LogStatus = "o"
	// LogAIInput is bytes entered by an AI agent through MCP.
	LogAIInput LogStatus = "a"
	// LogAPIInput is bytes entered through the HTTP/WebSocket API (the human at
	// the browser).
	LogAPIInput LogStatus = "i"
	// LogApprovalRequest marks the point where an input was queued for approval
	// instead of being written. The bytes do not exist yet at this offset: the
	// span says "a decision was requested here", and the bytes that eventually
	// appear carry their own input status once an approver releases them.
	LogApprovalRequest LogStatus = "q"
	// LogApprovalGranted marks the point where an approved input was written.
	// A reader replaying the log can therefore tell reviewed input from input
	// that never passed a gate.
	LogApprovalGranted LogStatus = "A"
)

// LogMark is one line of log.jsonl: a transition to `Status` at byte `Offset`
// in the shell's log.bin.
//
// Marks carry no payload — log.bin is the only copy of the bytes. A mark only
// records where a span starts and what produced it. The span runs from its own
// Offset to the next mark's Offset (the last one runs to the end of the file),
// so there is no end field to keep in sync.
//
// Keys are single characters because every session appends these lines for its
// whole life; the file is an index, not a document.
type LogMark struct {
	Status LogStatus `json:"s"`
	Time   int64     `json:"t"` // Unix milliseconds; the moment the span started
	Offset int64     `json:"i"` // byte offset in log.bin where the span starts
}
