package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/groups"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

var groupScopes = map[string]groups.Scope{
	"ext": groups.ScopeExtension, "host": groups.ScopeHost, "session": groups.ScopeSession,
}

func groupError(stmt directive.Statement, err error) envelope.Slot {
	code, kind, msg := 500, CodeOperationFailed, err.Error()
	switch {
	case errors.Is(err, groups.ErrInvalid):
		return badRequest(stmt, msg)
	case errors.Is(err, groups.ErrNotFound):
		code, kind, msg = 404, CodeRuleNotFound, "Group not found. Use `ls group` to see available groups."
	case errors.Is(err, groups.ErrConflict):
		code, kind, msg = 409, CodeConflict, "A member already belongs to another group. Use `group move <scope> <member> --to <name>`."
	}
	return envelope.Slot{Code: code, Headers: map[string]string{"Path": stmt.Path, "Error-Code": kind}, Body: msg}
}

func (s *Server) directiveGroup(ctx context.Context, stmt directive.Statement, win termArgs) envelope.Slot {
	if len(stmt.Args) != 3 {
		return badRequest(stmt, "Use group <add|set|move|rm> <ext|host|session> <name>. See `help group`.")
	}
	action, scope, name := stmt.Args[0], groupScopes[stmt.Args[1]], stmt.Args[2]
	if scope == "" {
		return badRequest(stmt, "Group scope must be ext, host or session.")
	}
	if s.groups == nil {
		return badRequest(stmt, "Group storage is not configured on this instance.")
	}
	var err error
	switch action {
	case "add":
		description, ok := stmt.Flag("description")
		if !ok || len(stmt.Flags) != 1 {
			return badRequest(stmt, `Use group add <scope> <name> --description "Build tools".`)
		}
		err = s.groups.Upsert(ctx, scope, name, description)
	case "set":
		value, ok := stmt.Flag("members")
		if !ok || len(stmt.Flags) != 1 {
			return badRequest(stmt, "Use group set <scope> <name> --members a,b or --members '' to clear membership.")
		}
		var members []string
		if value != "" {
			members = strings.Split(value, ",")
			for i := range members {
				members[i] = strings.TrimSpace(members[i])
			}
		}
		err = s.groups.SetMembers(ctx, scope, name, members)
	case "move":
		to, ok := stmt.Flag("to")
		if !ok || len(stmt.Flags) != 1 {
			return badRequest(stmt, "Use group move <scope> <member> --to <name>.")
		}
		err = s.groups.Move(ctx, scope, name, to)
	case "rm":
		if len(stmt.Flags) != 0 {
			return badRequest(stmt, "Use group rm <scope> <name> without flags. Members become ungrouped.")
		}
		err = s.groups.Delete(ctx, scope, name)
	default:
		return badRequest(stmt, "Use group add, set, move or rm. See `help group`.")
	}
	if err != nil {
		return groupError(stmt, err)
	}
	return generatedSlot(stmt, win, "group "+strings.Join(stmt.Args, " ")+" OK")
}

func (s *Server) readGroups(stmt directive.Statement, win termArgs) envelope.Slot {
	get := stmt.Op == "get"
	if stmt.Target != "" || len(stmt.Flags) != 0 || (get && len(stmt.Args) != 1) {
		return badRequest(stmt, "Use `ls group [ext|host|session]` or `get group <scope> <name>`.")
	}
	scopes := []string{"ext", "host", "session"}
	if stmt.Key != "" || get {
		if groupScopes[stmt.Key] == "" {
			return badRequest(stmt, "Group scope must be ext, host or session.")
		}
		scopes = []string{stmt.Key}
	}
	if s.groups == nil {
		return badRequest(stmt, "Group storage is not configured on this instance.")
	}
	if get {
		scope := groupScopes[stmt.Key]
		g, err := s.groups.Get(scope, stmt.Args[0])
		if err != nil {
			return groupError(stmt, err)
		}
		existing, err := s.groupObjects(scope)
		if err != nil {
			return groupError(stmt, err)
		}
		g = groups.FilterExisting([]groups.Group{g}, existing)[0]
		return generatedSlot(stmt, win, fmt.Sprintf("%s/%s\t%s\t(%d)\nmembers: %s", scope, g.Name, g.Description, len(g.Members), strings.Join(g.Members, ", ")))
	}
	f, err := s.groups.Load()
	if err != nil {
		return groupError(stmt, err)
	}
	var b strings.Builder
	for _, key := range scopes {
		scope := groupScopes[key]
		list := f.List(scope)
		if len(list) == 0 {
			continue
		}
		existing, err := s.groupObjects(scope)
		if err != nil {
			return groupError(stmt, err)
		}
		for _, g := range groups.FilterExisting(list, existing) {
			desc := strings.Join(strings.Fields(g.Description), " ")
			fmt.Fprintf(&b, "%s/%s\t%s\t(%d)\n", scope, g.Name, desc, len(g.Members))
		}
	}
	if b.Len() == 0 {
		return generatedSlot(stmt, win, "(no groups)")
	}
	return generatedSlot(stmt, win, strings.TrimSuffix(b.String(), "\n"))
}

// Use identifiers only. A group summary never needs a template or a decrypted profile.
func (s *Server) groupObjects(scope groups.Scope) (map[string]struct{}, error) {
	ids := make(map[string]struct{})
	var names []string
	var err error
	switch scope {
	case groups.ScopeExtension:
		if s.extensions != nil {
			names, err = s.extensions.Store().List()
		}
	case groups.ScopeHost:
		if s.sshConfigs != nil {
			names, err = s.sshConfigs.List()
		}
	case groups.ScopeSession:
		for _, sess := range s.sessMgr.ListAll() {
			ids[sess.ID] = struct{}{}
		}
	}
	for _, name := range names {
		if scope == groups.ScopeHost {
			if s.NoInternal && sshconfig.IsInternalName(name) {
				continue
			}
			name = strings.ToLower(name)
		}
		ids[name] = struct{}{}
	}
	return ids, err
}

func (s *Server) groupIndex(scope groups.Scope) (map[string]string, error) {
	if s.groups == nil {
		return nil, errors.New("group storage is not configured on this instance")
	}
	list, err := s.groups.List(scope)
	if err != nil {
		return nil, err
	}
	return groups.MemberIndex(list), nil
}

func (s *Server) filterGroupNames(scope groups.Scope, names []string, group string) ([]string, error) {
	index, err := s.groupIndex(scope)
	if err != nil {
		return nil, err
	}
	out := names[:0]
	for _, name := range names {
		key := name
		if scope == groups.ScopeHost {
			key = strings.ToLower(key)
		}
		if index[key] == group {
			out = append(out, name)
		}
	}
	return out, nil
}
