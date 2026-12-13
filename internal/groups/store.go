package groups

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/open-mcp-ai/termcp/internal/fsutil"
)

type Store struct {
	path string
	tok  chan struct{}
}

var stores sync.Map

func Open(dataDir string) (*Store, error) {
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	key := dir
	if runtime.GOOS == "windows" {
		key = strings.ToLower(dir)
	}
	s := &Store{path: filepath.Join(dir, "groups.toml"), tok: make(chan struct{}, 1)}
	s.tok <- struct{}{}
	actual, _ := stores.LoadOrStore(key, s)
	return actual.(*Store), nil
}

func (s *Store) Load() (File, error) {
	f, duplicates, err := s.loadFile()
	warnDuplicates(duplicates)
	return f, err
}

func warnDuplicates(n int) {
	if n > 0 {
		slog.Warn("groups.toml: first group by order and name owns each member", "ignored_duplicates", n)
	}
}

// Return the warning count so writers can release the token before logging.
func (s *Store) loadFile() (File, int, error) {
	f := File{Extension: map[string]Group{}, Host: map[string]Group{}, Session: map[string]Group{}}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return f, 0, nil
	}
	if err != nil {
		return File{}, 0, err
	}
	meta, err := toml.NewDecoder(bytes.NewReader(data)).Decode(&f)
	if err != nil || len(meta.Undecoded()) > 0 {
		return File{}, 0, ErrCorrupt
	}
	duplicates := 0
	for _, scope := range []Scope{ScopeExtension, ScopeHost, ScopeSession} {
		entries := f.For(scope)
		for name, g := range entries {
			g.Name = name
			g.scope = scope
			entries[name] = g
		}
		seen := map[string]bool{}
		for _, g := range sorted(entries) {
			g.Members = slices.DeleteFunc(g.Members, func(m string) bool {
				key := normalizeMember(scope, m)
				if seen[key] {
					duplicates++
					return true
				}
				seen[key] = true
				return false
			})
			entries[g.Name] = g
		}
	}
	if err := validateFile(f); err != nil {
		return File{}, 0, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return f, duplicates, nil
}

func (s *Store) List(scope Scope) ([]Group, error) {
	if err := scope.Validate(); err != nil {
		return nil, err
	}
	f, err := s.Load()
	if err != nil {
		return nil, err
	}
	return sorted(f.For(scope)), nil
}

func (s *Store) Get(scope Scope, name string) (Group, error) {
	if err := scope.Validate(); err != nil {
		return Group{}, err
	}
	if err := ValidateName(name); err != nil {
		return Group{}, err
	}
	f, err := s.Load()
	if err != nil {
		return Group{}, err
	}
	g, ok := f.For(scope)[name]
	if !ok {
		return Group{}, ErrNotFound
	}
	return g, nil
}

type operation int

const (
	save operation = iota
	upsert
	setMembers
	add
	remove
	move
	drop
)

type mutation struct {
	op      operation
	scope   Scope
	group   Group
	member  string
	created bool
}

func (s *Store) Save(ctx context.Context, scope Scope, g Group) error {
	_, err := s.Replace(ctx, scope, g)
	return err
}

// Replace reports creation from the same snapshot used for the write.
func (s *Store) Replace(ctx context.Context, scope Scope, g Group) (bool, error) {
	m := mutation{op: save, scope: scope, group: g}
	err := s.update(ctx, &m)
	return m.created && err == nil, err
}

func (s *Store) Upsert(ctx context.Context, scope Scope, name, description string) error {
	return s.update(ctx, &mutation{op: upsert, scope: scope, group: Group{Name: name, Description: description}})
}

func (s *Store) SetMembers(ctx context.Context, scope Scope, name string, members []string) error {
	return s.update(ctx, &mutation{op: setMembers, scope: scope, group: Group{Name: name, Members: members}})
}

func (s *Store) AddMember(ctx context.Context, scope Scope, name, member string) error {
	return s.update(ctx, &mutation{op: add, scope: scope, group: Group{Name: name}, member: member})
}

func (s *Store) RemoveMember(ctx context.Context, scope Scope, member string) error {
	return s.update(ctx, &mutation{op: remove, scope: scope, member: member})
}

func (s *Store) Move(ctx context.Context, scope Scope, member, to string) error {
	return s.update(ctx, &mutation{op: move, scope: scope, group: Group{Name: to}, member: member})
}

func (s *Store) Delete(ctx context.Context, scope Scope, name string) error {
	return s.update(ctx, &mutation{op: drop, scope: scope, group: Group{Name: name}})
}

func (m *mutation) apply(entries map[string]Group) (bool, error) {
	name := m.group.Name
	g, exists := entries[name]
	if !exists && m.op != save && m.op != upsert && m.op != remove {
		return false, ErrNotFound
	}
	switch m.op {
	case save:
		m.created = !exists
		g = Group{Description: m.group.Description, Order: m.group.Order, Members: m.group.Members, Parent: g.Parent}
	case upsert:
		g.Description = m.group.Description
	case setMembers:
		g.Members = m.group.Members
	case drop:
		delete(entries, name)
		return true, nil
	case add, move, remove:
		key := normalizeMember(m.scope, m.member)
		for owner, src := range entries {
			i := slices.IndexFunc(src.Members, func(v string) bool { return normalizeMember(m.scope, v) == key })
			if i < 0 {
				continue
			}
			if owner == name {
				return false, nil
			}
			if m.op == add {
				return false, ErrConflict
			}
			src.Members = slices.Delete(src.Members, i, i+1)
			entries[owner] = src
			if m.op == remove {
				return true, nil
			}
			break
		}
		if m.op == remove {
			return false, nil
		}
		g.Members = append(g.Members, m.member)
	}
	g.Name, g.scope = name, m.scope
	entries[name] = g
	return true, nil
}

func (s *Store) update(ctx context.Context, m *mutation) error {
	if err := m.scope.Validate(); err != nil {
		return err
	}
	if m.op != remove {
		if err := ValidateName(m.group.Name); err != nil {
			return err
		}
	}
	if m.op == move || m.op == add || m.op == remove {
		if err := ValidateMember(m.member); err != nil {
			return err
		}
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return context.DeadlineExceeded
	case <-s.tok:
	}
	var duplicates int
	defer func() { s.tok <- struct{}{}; warnDuplicates(duplicates) }()
	if err := ctx.Err(); err != nil {
		return err
	}
	f, duplicates, err := s.loadFile()
	if err != nil {
		return err
	}
	changed, err := m.apply(f.For(m.scope))
	if err != nil || (!changed && duplicates == 0) {
		return err
	}
	if err := validateFile(f); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(f); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.path, buf.Bytes())
}
