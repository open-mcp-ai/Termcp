package mcp

import (
	"context"
	"errors"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/forward"
	"github.com/open-mcp-ai/termcp/mcp"
)

// Only an omitted local or dynamic listener port asks the OS for a free port.
func listenerPort(args map[string]any) (int, error) {
	if _, ok := args["local_port"]; !ok {
		return 0, nil
	}
	return boundedInt(args, argBound{"local_port", 0, 1, 65535})
}

func (s *Server) handleLocalForward(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	bindHost := getString(args, "bind_host", "")
	remoteHost := getString(args, "remote_host", "localhost")

	if sessionID == "" {
		return toolError(CodeInvalidArgument, "%s", "session_id required"), nil
	}
	remotePort, err := boundedInt(args, argBound{"remote_port", 0, 1, 65535})
	if err != nil {
		return toolError(CodeInvalidArgument, "%s", err), nil
	}
	localPort, err := listenerPort(args)
	if err != nil {
		return toolError(CodeInvalidArgument, "%s", err), nil
	}

	sess, sshCli, bad := s.sshClientForSession(sessionID)
	if bad != nil {
		return bad, nil
	}
	if s.forwardMgr == nil {
		return toolError(CodeNotConfigured, "%s", "forward manager not available"), nil
	}
	// Register under the resolved session id: the forward's SessionID is what the
	// DEAD cascade matches on (forwardMgr.CloseBySession), so storing the argument
	// verbatim would leave the listener alive when the session goes down if that
	// argument was a locator.
	fw, err := s.forwardMgr.CreateLocal(sess.ID, sess.Info().Name, bindHost, remoteHost, remotePort, localPort, sshCli)
	if err != nil {
		return toolError(CodeOperationFailed, "%s", err.Error()), nil
	}
	// Attach at creation: the session's ResourceScope closes this forward when
	// the session is deleted, so no subsystem has to be remembered elsewhere.
	sess.AttachCleanup(func() { _ = s.forwardMgr.Close(fw.ForwardID) })
	return jsonResult(map[string]any{
		"local_port": fw.ListenAddr,
		"forward_id": fw.ForwardID,
	}), nil
}

func (s *Server) handleRemoteForward(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	localHost := getString(args, "local_host", "127.0.0.1")
	remoteHost := getString(args, "remote_host", "")

	if sessionID == "" {
		return toolError(CodeInvalidArgument, "%s", "session_id required"), nil
	}
	localPort, err := boundedInt(args, argBound{"local_port", 0, 1, 65535})
	if err != nil {
		return toolError(CodeInvalidArgument, "%s", err), nil
	}
	remotePort, err := boundedInt(args, argBound{"remote_port", 0, 1, 65535})
	if err != nil {
		return toolError(CodeInvalidArgument, "%s", err), nil
	}
	if remoteHost == "" {
		return toolError(CodeInvalidArgument, "%s", "remote_host required"), nil
	}

	sess, sshCli, bad := s.sshClientForSession(sessionID)
	if bad != nil {
		return bad, nil
	}
	if s.forwardMgr == nil {
		return toolError(CodeNotConfigured, "%s", "forward manager not available"), nil
	}
	// sess.ID, not the argument — see handleLocalForward.
	fw, err := s.forwardMgr.CreateRemote(sess.ID, sess.Info().Name, localHost, localPort, remoteHost, remotePort, sshCli)
	if err != nil {
		return toolError(CodeOperationFailed, "%s", err.Error()), nil
	}
	sess.AttachCleanup(func() { _ = s.forwardMgr.Close(fw.ForwardID) })
	return jsonResult(map[string]any{
		"remote_port": localPort,
		"forward_id":  fw.ForwardID,
	}), nil
}

func (s *Server) handleDynamicForward(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	sessionID := strings.TrimSpace(getString(args, "session_id", ""))
	bindHost := getString(args, "bind_host", "")
	localPort, err := listenerPort(args)
	if err != nil {
		return toolError(CodeInvalidArgument, "%s", err), nil
	}

	if sessionID == "" {
		return toolError(CodeInvalidArgument, "%s", "session_id required"), nil
	}

	sess, sshCli, bad := s.sshClientForSession(sessionID)
	if bad != nil {
		return bad, nil
	}
	if s.forwardMgr == nil {
		return toolError(CodeNotConfigured, "%s", "forward manager not available"), nil
	}
	info := sess.Info()
	// sess.ID, not the argument — see handleLocalForward.
	fw, err := s.forwardMgr.CreateDynamic(sess.ID, info.Name, bindHost, localPort, sshCli, info.SSHEndpoint == "internal")
	if err != nil {
		// The address is the caller's to change, so the refusal is a 400 with the
		// argument code: answering operation_failed here would tell an agent the
		// server broke and send it to the logs instead of to the flag it passed.
		var nb *forward.NonLoopbackBindError
		if errors.As(err, &nb) {
			return toolError(CodeInvalidArgument, "%s", err.Error()), nil
		}
		return toolError(CodeOperationFailed, "%s", err.Error()), nil
	}
	sess.AttachCleanup(func() { _ = s.forwardMgr.Close(fw.ForwardID) })
	return jsonResult(map[string]any{"local_port": fw.ListenAddr, "forward_id": fw.ForwardID}), nil
}

func (s *Server) handleListForwards(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if s.forwardMgr == nil {
		return jsonResult(map[string]any{"forwards": []any{}}), nil
	}
	fws := s.forwardMgr.List()
	arr := make([]any, len(fws))
	for i, fw := range fws {
		arr[i] = fw
	}
	return jsonResult(map[string]any{"forwards": arr}), nil
}

func (s *Server) handleCloseForward(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	forwardID := getString(args, "forward_id", "")
	if forwardID == "" {
		return toolError(CodeInvalidArgument, "%s", "forward_id required"), nil
	}
	if s.forwardMgr == nil {
		return toolError(CodeNotConfigured, "%s", "forward manager not available"), nil
	}
	if err := s.forwardMgr.Close(forwardID); err != nil {
		return toolError(forwardErrCode(err), "%s", err.Error()), nil
	}
	return successResult(), nil
}

// --- File operation tool handlers ---
