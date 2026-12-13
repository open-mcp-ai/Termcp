// Package groups stores local membership independently of object lifetimes.
package groups

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Scope string

const (
	ScopeExtension Scope = "extension"
	ScopeHost      Scope = "host"
	ScopeSession   Scope = "session"
)

var (
	ErrInvalid  = errors.New("invalid group data")
	ErrNotFound = errors.New("group or member not found")
	ErrConflict = errors.New("member belongs to another group")
	ErrCorrupt  = errors.New("invalid groups.toml")
)

type Group struct {
	Name        string   `toml:"-"`
	Description string   `toml:"description,omitempty"`
	Order       int      `toml:"order,omitempty"`
	Parent      string   `toml:"parent,omitempty"`
	Members     []string `toml:"members,omitempty"`
	scope       Scope
}

type File struct {
	Extension map[string]Group `toml:"extension"`
	Host      map[string]Group `toml:"host"`
	Session   map[string]Group `toml:"session"`
}

func (f File) For(scope Scope) map[string]Group {
	switch scope {
	case ScopeExtension:
		return f.Extension
	case ScopeHost:
		return f.Host
	case ScopeSession:
		return f.Session
	}
	return nil
}

// List orders one scope of a shared snapshot by order and name.
func (f File) List(scope Scope) []Group { return sorted(f.For(scope)) }

func (s Scope) Validate() error {
	if s != ScopeExtension && s != ScopeHost && s != ScopeSession {
		return fmt.Errorf("%w: scope must be extension, host or session", ErrInvalid)
	}
	return nil
}

func ValidateName(name string) error {
	if !utf8.ValidString(name) || len(name) < 1 || len(name) > 64 || strings.TrimSpace(name) != name || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return fmt.Errorf("%w: use a 1-64 byte UTF-8 name without surrounding spaces, slashes or control characters; . and .. are reserved", ErrInvalid)
	}
	return nil
}

func normalizeMember(scope Scope, member string) string {
	if scope == ScopeHost {
		return strings.ToLower(member)
	}
	return member
}

func ValidateMember(member string) error {
	if strings.TrimSpace(member) == "" || !utf8.ValidString(member) || strings.IndexFunc(member, unicode.IsControl) >= 0 {
		return fmt.Errorf("%w: expected a nonempty member ID without control characters", ErrInvalid)
	}
	return nil
}

func validateFile(f File) error {
	for _, entries := range []map[string]Group{f.Extension, f.Host, f.Session} {
		seen := map[string]string{}
		for name, g := range entries {
			if err := ValidateName(name); err != nil {
				return err
			}
			if !utf8.ValidString(g.Description) || !utf8.ValidString(g.Parent) {
				return ErrInvalid
			}
			for _, m := range g.Members {
				if err := ValidateMember(m); err != nil {
					return err
				}
				key := normalizeMember(g.scope, m)
				if owner, ok := seen[key]; ok {
					if owner == name {
						return fmt.Errorf("%w: duplicate member", ErrInvalid)
					}
					return ErrConflict
				}
				seen[key] = name
			}
		}
	}
	return nil
}

func sorted(entries map[string]Group) []Group {
	return slices.SortedFunc(maps.Values(entries), func(a, b Group) int {
		if d := cmp.Compare(a.Order, b.Order); d != 0 {
			return d
		}
		return cmp.Compare(a.Name, b.Name)
	})
}

// FilterExisting expects lowercase keys for hosts. Keep the stored spelling.
func FilterExisting(list []Group, existing map[string]struct{}) []Group {
	out := make([]Group, 0, len(list))
	for _, g := range list {
		members := make([]string, 0, len(g.Members))
		for _, m := range g.Members {
			if _, ok := existing[normalizeMember(g.scope, m)]; ok {
				members = append(members, m)
			}
		}
		g.Members = members
		out = append(out, g)
	}
	return out
}

// MemberIndex uses the scope carried by the snapshot returned by List or Load.
func MemberIndex(list []Group) map[string]string {
	index := make(map[string]string)
	for _, g := range list {
		for _, m := range g.Members {
			index[normalizeMember(g.scope, m)] = g.Name
		}
	}
	return index
}
