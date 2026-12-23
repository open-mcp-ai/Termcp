package mcp

import (
	"context"

	"github.com/open-mcp-ai/termcp/mcp"

	"github.com/open-mcp-ai/termcp/internal/capability"
	"github.com/open-mcp-ai/termcp/internal/ns"
	"github.com/open-mcp-ai/termcp/internal/session"
)

// gate is the admission decision for one call, taken from the capability table.
type gate struct {
	capability.Capability
	known bool
}

// lookupGate resolves the capability a call names, from its tool AND — where the
// actions of one tool are capabilities of their own — the action this call carries.
//
// IT IS NOT ForTool. The `forward` tool is three capabilities: a listing
// (forward.list), a close (forward.list's neighbour forward.close) and the three
// ways to open a port (forward.open). Asking the tool's own row for all of them
// refused `ls <session> forward` for not holding forward.open, so a template's
// grant of forward.list was one nothing could spend (issue #408).
func lookupGate(tool string, args map[string]any) gate {
	c, ok := capability.ForCall(tool, getString(args, "action", ""))
	return gate{Capability: c, known: ok}
}

func (s *Server) refuseLocalFile() *mcp.CallToolResult {
	if s != nil && s.NoInternal {
		return toolError(CodeForbidden, "%s", "This instance runs with --no-internal, so it cannot read or write local files.")
	}
	return nil
}

// isDownload says whether this call is a download: a file_read in file mode with a
// local destination. It asks the CAPABILITY, not the tool's spelling — a tool name
// is a spelling, and the capability table is where the meaning of a call lives.
func isDownload(g gate, args map[string]any) bool {
	return g.ID == capability.FileRead && getString(args, "mode", "") == "file" && getString(args, "local_path", "") != ""
}

// checkAdmission is the one place an MCP call is admitted or refused.
//
// It asks the three questions every surface used to re-derive for itself:
//
//  1. may this caller reach the session at all (namespace isolation)?
//  2. may this session run this operation (the template's capability list, and
//     the paths it granted)?
//  3. does it need review before it runs (the capability's gate)?
//
// The third question used to be answered inside the handlers — `if
// shell.RequiresApproval()` in internal/mcp's shell handlers, a gatedTools table
// in approval_gate.go — which is the bug this file exists to remove: a new
// reviewable operation was covered only if someone remembered to guard its
// handler. Here it is covered by its capability row.
//
// The result is (refusal, held): a refusal is the reply to send, and held means
// the operation was queued for a human and the reply reports that.
func (s *Server) checkAdmission(ctx context.Context, toolName string, request mcp.CallToolRequest) (*mcp.CallToolResult, bool) {
	// Check the two ends separately. Keep the original request intact for
	// approval replay, which must still run the download handler.
	args := request.GetArguments()
	g := lookupGate(toolName, args)
	for _, key := range g.LocalPathArgs {
		if getString(args, key, "") != "" {
			if bad := s.refuseLocalFile(); bad != nil {
				return bad, false
			}
		}
	}
	reviewTool := toolName
	if isDownload(g, args) {
		source := request
		source.Params.Arguments = argsOf("session_id", targetSessionID(request), "remote_path", getString(args, "remote_path", ""))
		if bad := s.admission(ctx, toolName, g, source); bad != nil {
			return bad, false
		}
		reviewTool = capability.ToolForID(capability.FileWrite)
		dest := request
		dest.Params.Name = reviewTool
		dest.Params.Arguments = argsOf("session_id", targetSessionID(request), "local_path", getString(args, "local_path", ""))
		if bad := s.admission(ctx, reviewTool, lookupGate(reviewTool, dest.GetArguments()), dest); bad != nil {
			return bad, false
		}
	} else if bad := s.admission(ctx, toolName, g, request); bad != nil {
		return bad, false
	}
	// A SHORT-CIRCUIT TARGET HAS NO SESSION, SO REVIEW HAS NOWHERE TO PUT IT.
	//
	// This sits at the ONE admission point rather than in each handler, because the
	// hole it closes is not about one operation: `write use:prod file /x` reached the
	// SFTP handler ungated while `connect prod` + `write` was held, so a profile's
	// default_approval depended on which spelling the caller picked. Every tool that
	// names a target passes through here, including the ones `term` calls for itself.
	if bad := s.refuseUseReview(targetSessionID(request), reviewTool); bad != nil {
		return bad, false
	}
	// Review holds the operation for a human. Whether THIS call is reviewable is
	// the capability's own answer plus the call's action (see kindFor): a
	// `forward --action list` and a `forward --action local` are one capability
	// and only one of them is a decision. Pure reads are absent by construction, which
	// is deliberate — putting a listing behind a decision trains a reviewer to
	// click Accept without reading, which is how a gate stops working.
	if kindFor(toolName, request.GetArguments()) == "" {
		return nil, false
	}
	// A staged operation is reviewed by its own write path, not by queueing this
	// call: terminal input is one command line split across two calls, and the
	// line is the unit a human decides. See capability.Capability.Staged.
	if g.Staged {
		return nil, false
	}
	sessionID := targetSessionID(request)
	return s.gateOperation(ctx, request, toolName, sessionID)
}

// admission answers the reachability and whitelist questions and returns a
// refusal when either says no.
func (s *Server) admission(ctx context.Context, toolName string, g gate, request mcp.CallToolRequest) *mcp.CallToolResult {
	guard := toolGuard{server: s}
	return guard.check(ctx, toolName, g, request)
}

// targetSessionID is the session a call names, from whichever argument carries
// it. It is the SAME spelling independence the guard implements: a raw session
// id, a shell id, or a locator, in either argument.
func targetSessionID(request mcp.CallToolRequest) string {
	args := request.GetArguments()
	if args == nil {
		return ""
	}
	if id := getString(args, "shell_id", ""); id != "" {
		if ids, isBatch := splitBatchIDs(id); isBatch {
			return ids[0]
		}
		return id
	}
	return getString(args, "session_id", "")
}

// refuseSession is the whitelist refusal for a capability.
//
// It is kept here rather than in internal/session because it needs the
// capability's id: the sentence a caller reads names the operation it was denied
// in the caller's own vocabulary (the tool name), while the decision was made on
// the capability.
func refuseSession(sess *session.Session, capID, toolName string) *mcp.CallToolResult {
	return refuseSessionOn(sess, capID, toolName, "")
}

func refuseSessionOn(sess *session.Session, capID, toolName, extName string) *mcp.CallToolResult {
	if sess == nil {
		return nil
	}
	if sess.Restriction().Allows(capID) {
		return nil
	}
	return toolError(CodeForbidden, "%s", session.ForbiddenToolOn(toolName, extName, capID))
}

// nsRefusal is the namespace refusal, naming what the caller is rather than what
// the resource is, so an id cannot be used to enumerate other namespaces.
func nsRefusal(callerNS string) *mcp.CallToolResult {
	return toolError(CodeForbidden, "%s", ns.ForbiddenForeign(callerNS))
}
