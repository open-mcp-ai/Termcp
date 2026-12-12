package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/capability"
	"github.com/open-mcp-ai/termcp/internal/extensions"
	"github.com/open-mcp-ai/termcp/internal/forward"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

func (h *Handler) handleListForwards(w http.ResponseWriter, r *http.Request) {
	if h.ForwardMgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{"forwards": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"forwards": h.ForwardMgr.List()})
}

func (h *Handler) handleDeleteForward(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	slog.Info("handleDeleteForward called", "forward_id", id)
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "forward id required"})
		return
	}
	if h.ForwardMgr == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "forward manager not available"})
		return
	}
	// Closing is a capability too: a tunnel a template declared is torn down by the
	// reconciler when the extension is parked or removed, so letting REST close one
	// out from under a running extension would be a way to break a session that
	// granted no forward capability at all. The forward's owner is looked up here
	// because the route names the forward, not the session.
	for _, fw := range h.ForwardMgr.List() {
		if fw.ForwardID == id {
			if restRefuseTool(w, h.sessionOwning(fw.SessionID, ""), capability.ForwardClose) {
				return
			}
			break
		}
	}
	if err := h.ForwardMgr.Close(id); err != nil {
		slog.Error("handleDeleteForward: close failed", "forward_id", id, "err", err)
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	slog.Info("handleDeleteForward: success", "forward_id", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) handleCreateForward(w http.ResponseWriter, r *http.Request) {
	if h.ForwardMgr == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "forward manager not available"})
		return
	}

	var req struct {
		SessionID  string `json:"session_id"`
		Direction  string `json:"direction"`
		RemoteHost string `json:"remote_host"`
		RemotePort int    `json:"remote_port"`
		BindHost   string `json:"bind_host"`  // -L/-D: what this host listens on
		LocalHost  string `json:"local_host"` // -R: what the target listens on
		LocalPort  int    `json:"local_port"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}

	// Prefer path id (canonical POST /api/sessions/{id}/forwards); body session_id is for compat POST /api/forwards.
	sessionID := r.PathValue("id")
	if sessionID == "" {
		sessionID = strings.TrimSpace(req.SessionID)
	}
	if sessionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "session_id required (use POST /api/sessions/{id}/forwards)"})
		return
	}
	sess := h.Sessions.Get(sessionID)
	if sess == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "session not found"})
		return
	}
	// A tunnel is a capability of the session it rides: an extension whose template
	// granted no forwards must not have one opened on its connection by REST, and
	// the ports it names are subject to the same whitelist rule as everything else.
	if restRefuseTool(w, sess, capability.ForwardOpen) {
		return
	}
	// A forward needs a live transport; a closed (DEAD) session must not mint a
	// listener that can never carry traffic.
	if sess.Info().Status != api.SessionRunning {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "session is closed; forwards need a live connection"})
		return
	}
	sshClient := sess.SSHClient()
	if sshClient == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "session has no SSH client — may not be ready"})
		return
	}

	if req.Direction == "" {
		req.Direction = "local"
	}

	// Validate required parameters per direction.
	//
	// THE LISTEN ADDRESS NAMES A MACHINE, and which machine depends on the
	// direction: local and dynamic listen HERE (bind_host), remote listens on the
	// TARGET (local_host). The other field is refused rather than ignored — it was
	// accepted and dropped, so a caller asking to publish a tunnel got a 201 and a
	// listener on 127.0.0.1, which is the one outcome the reply cannot be read for.
	switch req.Direction {
	case "local":
		if strings.TrimSpace(req.LocalHost) != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "a local forward listens on this host: set bind_host. local_host is the address the TARGET listens on, which only a remote forward binds"})
			return
		}
		if req.RemoteHost == "" || req.RemotePort <= 0 || req.RemotePort > 65535 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "local forward requires remote_host and remote_port (1-65535)"})
			return
		}
	case "remote":
		if strings.TrimSpace(req.BindHost) != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "a remote forward listens on the target: set local_host. bind_host is the address THIS host listens on, which only a local forward binds"})
			return
		}
		if req.LocalHost == "" || req.LocalPort <= 0 || req.LocalPort > 65535 ||
			req.RemoteHost == "" || req.RemotePort <= 0 || req.RemotePort > 65535 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "remote forward requires local_host, local_port, remote_host, remote_port (all ports 1-65535)"})
			return
		}
	case "dynamic":
		// dynamic only needs local_port (optional, auto-assigned if 0).
		if strings.TrimSpace(req.LocalHost) != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "a dynamic (SOCKS5) forward has no target side: it listens on this host only. local_host is the address a remote forward's TARGET listens on"})
			return
		}
		if req.RemoteHost != "" || req.RemotePort != 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "a dynamic (SOCKS5) forward has no fixed target: the client names the destination per connection. Drop remote_host/remote_port, or publish one service with a local forward"})
			return
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "direction must be local, remote, or dynamic"})
		return
	}

	info := sess.Info()
	sshConfig := info.Name
	if sshConfig == "" {
		sshConfig = info.SSHEndpoint
	}
	isInternal := info.SSHEndpoint == "internal"

	var fw *forward.ForwardInfo
	var fwErr error
	switch req.Direction {
	case "dynamic":
		fw, fwErr = h.ForwardMgr.CreateDynamic(sessionID, sshConfig, req.BindHost, req.LocalPort, sshClient, isInternal)
	case "local":
		fw, fwErr = h.ForwardMgr.CreateLocal(sessionID, sshConfig, req.BindHost, req.RemoteHost, req.RemotePort, req.LocalPort, sshClient)
	case "remote":
		fw, fwErr = h.ForwardMgr.CreateRemote(sessionID, sshConfig, req.LocalHost, req.LocalPort, req.RemoteHost, req.RemotePort, sshClient)
	}
	if fwErr != nil {
		// A REFUSED ADDRESS IS A BAD REQUEST, not a server fault: the caller wrote
		// something only it can change, and a 500 tells it to look at the server.
		// Every other failure here is a real operation failure (the port is taken,
		// the transport went away), which is why the branch is narrow.
		var nb *forward.NonLoopbackBindError
		if errors.As(fwErr, &nb) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": fwErr.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": fwErr.Error()})
		return
	}
	// Attach at creation: the session's ResourceScope closes this forward when
	// the session is deleted.
	forwardID := fw.ForwardID
	sess.AttachCleanup(func() { _ = h.ForwardMgr.Close(forwardID) })
	writeJSON(w, http.StatusCreated, fw)
}

// handleForwardsAsExtension renders this session's running forwards as an extension
// template — the panel's "keep these tunnels" step.
//
// GET /api/sessions/{id}/forwards/ext
//
// IT WRITES NOTHING. The reply is the document, and the extension dialog the panel opens
// is where it is read, edited and saved. A route that stored the template itself would be
// a second write path beside that dialog, with its own idea of the name, its own idea of
// what to do about holes, and no place for a person to look before saving.
func (h *Handler) handleForwardsAsExtension(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if h.ForwardMgr == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "forward manager not available"})
		return
	}
	sess := h.Sessions.Get(sessionID)
	if sess == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "session not found"})
		return
	}
	// THE SAME BUTTON IS BOTH ANSWERS. With tunnels open it keeps them; with none it is
	// still the shortest way to a forward extension — this session already names the host
	// they ride, and the editor's own list is where tunnels get added. So an empty session
	// is a starting point, not a refusal: "no forwards to keep" would be answering a
	// question the person did not ask.
	fwds := h.ForwardMgr.ListBySession(sessionID)
	// WHERE THE TUNNELS BELONG. The target is the host whose connection carries them,
	// which is the session's own profile — the same name the forward editor labels a new
	// tunnel with. "internal" is termcp's own machine, and it is a legal target.
	info := sess.Info()
	target := info.Name
	if info.SSHEndpoint == "internal" || target == "" {
		target = "internal"
	}
	template, err := extensions.TemplateFromForwards(target, fwds)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":     freeExtensionName(h, target+"-forwards"),
		"target":   target,
		"count":    len(fwds),
		"template": template,
	})
}

// freeExtensionName keeps the suggested name out of a conflict the caller would have to
// resolve by hand: keeping a second set of tunnels from one host is the ordinary case,
// and `-2` reads better than a 409.
//
// A NAME THAT IS TAKEN BUT UNLOADABLE IS AVAILABLE, which is the same rule the create
// route applies (NameState's second return): a leftover directory whose file cannot be
// read is not an extension this would collide with.
func freeExtensionName(h *Handler, base string) string {
	if h.Extensions == nil {
		return base
	}
	name := base
	for i := 2; ; i++ {
		if taken, loadable := h.Extensions.Store().NameState(name); !taken || !loadable {
			return name
		}
		name = fmt.Sprintf("%s-%d", base, i)
	}
}

// handleListSessionForwards returns forwards scoped to a single session.
// GET /api/sessions/{id}/forwards
func (h *Handler) handleListSessionForwards(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if h.ForwardMgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{"forwards": []forward.ForwardInfo{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"forwards": h.ForwardMgr.ListBySession(sessionID)})
}
