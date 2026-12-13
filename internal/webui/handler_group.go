package webui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/groups"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
)

type groupDTO struct {
	Description string   `json:"description"`
	Order       int      `json:"order"`
	Members     []string `json:"members"`
}
type groupsDTO struct {
	Extension map[string]groupDTO `json:"extension"`
	Host      map[string]groupDTO `json:"host"`
	Session   map[string]groupDTO `json:"session"`
}
type putGroupRequest struct {
	Description string   `json:"description"`
	Order       int      `json:"order"`
	Members     []string `json:"members"`
}

func groupError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, groups.ErrInvalid):
		http.Error(w, err.Error(), 400)
	case errors.Is(err, groups.ErrNotFound):
		http.Error(w, err.Error(), 404)
	case errors.Is(err, groups.ErrConflict):
		http.Error(w, err.Error(), 409)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		http.Error(w, "group update interrupted; retry the request", 503)
	case errors.Is(err, groups.ErrCorrupt):
		http.Error(w, "invalid groups.toml; check the file before retrying", 500)
	default:
		http.Error(w, "cannot access group data", 500)
	}
}

func (h *Handler) existingMembers(scope groups.Scope) (map[string]string, error) {
	names := map[string]string{}
	switch scope {
	case groups.ScopeExtension:
		if h.Extensions != nil {
			list, err := h.Extensions.Store().List()
			if err != nil {
				return nil, err
			}
			for _, n := range list {
				names[n] = n
			}
		}
	case groups.ScopeHost:
		if h.SSH != nil {
			list, err := h.SSH.List()
			if err != nil {
				return nil, err
			}
			for _, n := range list {
				if h.NoInternal && sshconfig.IsInternalName(n) {
					continue
				}
				names[strings.ToLower(n)] = n
			}
		}
	case groups.ScopeSession:
		if h.Sessions != nil {
			for _, s := range h.Sessions.ListAll() {
				names[s.ID] = s.ID
			}
		}
	}
	return names, nil
}

func (h *Handler) handleListGroups(w http.ResponseWriter, r *http.Request) {
	out := groupsDTO{Extension: map[string]groupDTO{}, Host: map[string]groupDTO{}, Session: map[string]groupDTO{}}
	if h.Groups == nil {
		writeJSON(w, 200, out)
		return
	}
	f, err := h.Groups.Load()
	if err != nil {
		groupError(w, err)
		return
	}
	for scope, dst := range map[groups.Scope]map[string]groupDTO{groups.ScopeExtension: out.Extension, groups.ScopeHost: out.Host, groups.ScopeSession: out.Session} {
		entries := f.For(scope)
		if len(entries) == 0 {
			continue
		}
		names, err := h.existingMembers(scope)
		if err != nil {
			groupError(w, err)
			return
		}
		existing := make(map[string]struct{}, len(names))
		for k := range names {
			existing[k] = struct{}{}
		}
		for _, g := range groups.FilterExisting(slices.Collect(maps.Values(entries)), existing) {
			dst[g.Name] = groupDTO{Description: g.Description, Order: g.Order, Members: g.Members}
		}
	}
	writeJSON(w, 200, out)
}

func (h *Handler) groupTarget(w http.ResponseWriter, r *http.Request) (groups.Scope, string, bool) {
	if h.Groups == nil {
		http.Error(w, "groups are not configured", 503)
		return "", "", false
	}
	scope, name := groups.Scope(r.PathValue("scope")), r.PathValue("name")
	if err := scope.Validate(); err != nil {
		groupError(w, err)
		return "", "", false
	}
	if err := groups.ValidateName(name); err != nil {
		groupError(w, err)
		return "", "", false
	}
	return scope, name, true
}

func (h *Handler) handlePutGroup(w http.ResponseWriter, r *http.Request) {
	scope, name, ok := h.groupTarget(w, r)
	if !ok {
		return
	}
	var body putGroupRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || body.Members == nil {
		http.Error(w, "expected a JSON object with a members array and optional description and order", 400)
		return
	}
	if len(body.Members) > 0 {
		names, err := h.existingMembers(scope)
		if err != nil {
			groupError(w, err)
			return
		}
		for i, m := range body.Members {
			if err := groups.ValidateMember(m); err != nil {
				groupError(w, err)
				return
			}
			if scope == groups.ScopeHost {
				m = strings.ToLower(m)
			}
			actual, ok := names[m]
			if !ok {
				groupError(w, groups.ErrNotFound)
				return
			}
			body.Members[i] = actual
		}
	}
	created, err := h.Groups.Replace(r.Context(), scope, groups.Group{Name: name, Description: body.Description, Order: body.Order, Members: body.Members})
	if err != nil {
		groupError(w, err)
		return
	}
	h.sessionHub().broadcast()
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, groupDTO(body))
}

func (h *Handler) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	scope, name, ok := h.groupTarget(w, r)
	if !ok {
		return
	}
	if err := h.Groups.Delete(r.Context(), scope, name); err != nil {
		groupError(w, err)
		return
	}
	h.sessionHub().broadcast()
	w.WriteHeader(http.StatusNoContent)
}

type groupFilter struct {
	index  map[string]string
	active bool
	name   string
}

func (f groupFilter) matches(name string) bool { return !f.active || name == f.name }

func (h *Handler) groupFilter(r *http.Request, scope groups.Scope) (groupFilter, error) {
	q := r.URL.Query()
	f := groupFilter{active: q.Has("group"), name: q.Get("group")}
	if h.Groups != nil {
		list, err := h.Groups.List(scope)
		if err != nil {
			return f, err
		}
		f.index = groups.MemberIndex(list)
	}
	return f, nil
}
