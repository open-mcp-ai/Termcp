package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/open-mcp-ai/termcp/mcp"

	"github.com/open-mcp-ai/termcp/internal/forward"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
)

// errMissingSSHConfig is returned when the caller omits ssh_config.
// session_start deliberately refuses to fall back to a default profile so a
// forgotten ssh_config cannot silently open a shell on the wrong host.
var errMissingSSHConfig = errors.New("ssh_config is required")

// errInvalidResourceLocator is returned when ssh_config is written in termcp://
// syntax but is malformed, or names a session/shell instead of an entry.
var errInvalidResourceLocator = errors.New("invalid resource locator")

// sshConfigErrCode maps an ssh_config store failure onto its tool error code.
func sshConfigErrCode(err error) string {
	if errors.Is(err, errMissingSSHConfig) || errors.Is(err, errInvalidResourceLocator) {
		return CodeInvalidArgument
	}
	if errors.Is(err, sshconfig.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return CodeSSHConfigNotFound
	}
	// A profile the caller wrote badly is their argument, not a server fault: a
	// missing host or credential answered 500 operation_failed, which reads like an
	// outage and invites a retry that cannot succeed.
	if errors.Is(err, sshconfig.ErrInvalid) {
		return CodeInvalidArgument
	}
	// A LOCKED PROFILE IS THE SAME STATE WHICHEVER VERB MEETS IT. `get host` answers
	// 409 host_locked; `connect` used to answer 500 for the same entry, because the
	// seal's error is neither "not found" nor "invalid". One state, one code: the
	// caller's move is the same (notify a person), and a 500 tells it to retry.
	if msg := strings.ToLower(err.Error()); strings.Contains(msg, "encrypted at rest") {
		return CodeHostLocked
	}
	return CodeOperationFailed
}

// forwardErrCode maps a forward-manager failure onto its tool error code.
func forwardErrCode(err error) string {
	if errors.Is(err, forward.ErrNotFound) {
		return CodeForwardNotFound
	}
	return CodeOperationFailed
}

// Tool error codes. Like a function's (value, error) return, a failed tool
// result carries a dedicated machine-readable status so callers can branch on
// the failure kind instead of string-matching the message. Codes are stable
// snake_case identifiers; success results never carry one.
const (
	CodeInvalidArgument     = "invalid_argument"
	CodeSessionNotFound     = "session_not_found"
	CodeShellNotFound       = "shell_not_found"
	CodeSessionNotRunning   = "session_not_running"
	CodeReaderNotRegistered = "reader_not_registered"
	CodeHistoryNotFound     = "history_not_found"
	CodeForwardNotFound     = "forward_not_found"
	// CodeFileNotFound is a filesystem path that does not exist. It is a 404 like the
	// other not-found codes: the request named something that is not there, which is
	// an ordinary answer rather than a server fault.
	CodeFileNotFound      = "file_not_found"
	CodeSSHConfigNotFound = "ssh_config_not_found"
	CodeRuleNotFound      = "rule_not_found"
	// CodeExtensionNotFound is a stored extension name that has no document. It used to
	// answer rule_not_found, which names a capability rule and told a caller branching on
	// Error-Code nothing about which collection was searched; the Web UI has always
	// spelled this one extension_not_found (dogfood round 19).
	CodeExtensionNotFound = "extension_not_found"
	// CodeTaskNotFound is a task id with no receipt. It answered invalid_argument,
	// which is a 400 code on a 404 and named nothing about which collection was
	// searched (dogfood round 20).
	CodeTaskNotFound = "task_not_found"
	// CodePeerNotFound is a peer address (cdp:N, an mcp channel, an extension's
	// endpoint) with no open connection behind it. It answered a bare `not_found`,
	// which names no collection at all — the page promises the collection searched is
	// in Error-Code (dogfood round 12, wrong 4).
	CodePeerNotFound = "peer_not_found"
	// CodeFrameNotFound is a frame number that is not in a peer's log (--at). Same
	// reason as CodePeerNotFound: the collection is the frame log.
	CodeFrameNotFound = "frame_not_found"
	// CodeToolNotFound is a name that is not in a peer's tool table (get <peer> tools).
	CodeToolNotFound     = "tool_not_found"
	CodeConflict         = "conflict"
	CodeNotConfigured    = "not_configured"
	CodeConnectionFailed = "connection_failed"
	// CodeHostLocked is a saved profile that exists and cannot be opened until a person
	// activates its key. It is not operation_failed (nothing broke, and a retry is the
	// wrong move) and not forbidden (the caller's template may allow everything): it is
	// a state only a human can leave.
	CodeHostLocked = "host_locked"
	// CodeForbidden is what a restricted (extension) session returns when a tool
	// or path is outside the whitelist its template defined. It is a policy
	// refusal, not a missing object: the session exists and is running, the call
	// is simply not one this session was created to serve.
	CodeForbidden       = "forbidden"
	CodeOperationFailed = "operation_failed"
	CodeInternalError   = "internal_error"
)

// toolError builds a failed tool result whose text content is a JSON object
// with a dedicated error_code field plus a human-readable message:
//
//	{"error_code":"shell_not_found","error":"Shell 'abc' not found"}
//
// The dedicated field lets agents branch on the failure kind (the moral
// equivalent of a typed error) without parsing prose. Only failed results
// carry it; success results keep their normal payload.
func toolError(code, format string, args ...any) *mcp.CallToolResult {
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	payload, err := json.Marshal(struct {
		ErrorCode string `json:"error_code"`
		Error     string `json:"error"`
	}{ErrorCode: code, Error: msg})
	if err != nil {
		// json.Marshal of two strings cannot fail; keep a safe fallback.
		payload = []byte(fmt.Sprintf(`{"error_code":%q,"error":"failed to encode tool error"}`, CodeInternalError))
	}
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{
			mcp.NewTextContent(string(payload)),
		},
	}
}
