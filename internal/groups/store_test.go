package groups

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	check(t, err)
	return s
}
func contents(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	check(t, err)
	return string(b)
}

func TestValidateNameAcceptsChinese(t *testing.T) { check(t, ValidateName("研发")) }
func TestValidateNameRejectsReservedNames(t *testing.T) {
	for _, name := range []string{"", " ", ".", "..", "a/b", `a\b`, "a\x00b", "a\u0080", " x", "x ", "\xff"} {
		if !errors.Is(ValidateName(name), ErrInvalid) {
			t.Errorf("accepted %q", name)
		}
	}
}
func TestValidateNameEnforcesUTF8ByteLimit(t *testing.T) {
	name := strings.Repeat("组", 21) + "x"
	check(t, ValidateName(name))
	if !errors.Is(ValidateName(name+"x"), ErrInvalid) {
		t.Fatal("accepted 65 bytes")
	}
}

func TestLoadMissingFileReturnsEmptyGroups(t *testing.T) {
	s := testStore(t)
	f, err := s.Load()
	check(t, err)
	for _, scope := range []Scope{ScopeHost, ScopeSession, ScopeExtension} {
		if f.For(scope) == nil || len(f.For(scope)) != 0 {
			t.Fatal(f)
		}
	}
	check(t, s.RemoveMember(t.Context(), ScopeHost, "absent"))
	if _, err := os.Stat(s.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected groups file", err)
	}
}

func TestSavePreservesParent(t *testing.T) {
	s := testStore(t)
	check(t, os.WriteFile(s.path, []byte("[extension.a]\nparent='reserved'"), 0600))
	check(t, s.Save(t.Context(), ScopeExtension, Group{Name: "a", Parent: "ignored", Order: 2, Members: []string{"tool"}}))
	check(t, s.Upsert(t.Context(), ScopeExtension, "a", "new"))
	g, err := s.Get(ScopeExtension, "a")
	check(t, err)
	if g.Parent != "reserved" || g.Order != 2 || g.Description != "new" || !slices.Equal(g.Members, []string{"tool"}) {
		t.Fatal(g)
	}
}

func TestLoadRejectsCorruptFile(t *testing.T) {
	s := testStore(t)
	for _, data := range []string{"[host", "[unknown]\nfoo=1", "[host.'..']"} {
		check(t, os.WriteFile(s.path, []byte(data), 0600))
		if _, err := s.Load(); !errors.Is(err, ErrCorrupt) {
			t.Fatal(err)
		}
		if err := s.Upsert(t.Context(), ScopeHost, "a", ""); !errors.Is(err, ErrCorrupt) || contents(t, s.path) != data {
			t.Fatal(err)
		}
	}
}

func TestLoadResolvesDuplicateMembersByOrderAndName(t *testing.T) {
	s := testStore(t)
	data := `[host.b]
members=['x','Y']
[host.a]
members=['X','x']
[host.c]
order=-1
members=['y']`
	check(t, os.WriteFile(s.path, []byte(data), 0600))
	list, err := s.List(ScopeHost)
	check(t, err)
	if len(list) != 3 || list[0].Name != "c" || list[1].Name != "a" || len(list[2].Members) != 0 || !slices.Equal(list[1].Members, []string{"X"}) || contents(t, s.path) != data {
		t.Fatal(list)
	}
	check(t, s.Upsert(t.Context(), ScopeSession, "other", ""))
	_, n, err := s.loadFile()
	check(t, err)
	if n != 0 {
		t.Fatal(n)
	}
}

func TestMemberIndexFoldsHostNames(t *testing.T) {
	s := testStore(t)
	for _, scope := range []Scope{ScopeHost, ScopeSession, ScopeExtension} {
		check(t, s.Save(t.Context(), scope, Group{Name: "a", Members: []string{"Node"}}))
		list, err := s.List(scope)
		check(t, err)
		key := "Node"
		if scope == ScopeHost {
			key = "node"
		}
		if MemberIndex(list)[key] != "a" || list[0].Members[0] != "Node" {
			t.Fatal(list)
		}
	}
}

func TestMoveChangesMembershipAtomically(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	check(t, s.Save(ctx, ScopeHost, Group{Name: "a", Members: []string{"node"}}))
	check(t, s.Upsert(ctx, ScopeHost, "b", ""))
	check(t, s.Move(ctx, ScopeHost, "node", "b"))
	check(t, s.Move(ctx, ScopeHost, "NODE", "b"))
	f, n, err := s.loadFile()
	check(t, err)
	if n != 0 || len(f.Host["a"].Members) != 0 || !slices.Equal(f.Host["b"].Members, []string{"node"}) {
		t.Fatal(f)
	}
	check(t, s.RemoveMember(ctx, ScopeHost, "NODE"))
	check(t, s.RemoveMember(ctx, ScopeHost, "node"))
	g, err := s.Get(ScopeHost, "b")
	check(t, err)
	if len(g.Members) != 0 {
		t.Fatal(g)
	}
}

func TestMoveMissingTargetPreservesSource(t *testing.T) {
	s := testStore(t)
	check(t, s.Save(t.Context(), ScopeHost, Group{Name: "a", Members: []string{"x"}}))
	before := contents(t, s.path)
	if err := s.Move(t.Context(), ScopeHost, "x", "b"); !errors.Is(err, ErrNotFound) || contents(t, s.path) != before {
		t.Fatal(err)
	}
}

func TestSetMembersRejectsCrossGroupConflict(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	check(t, s.Save(ctx, ScopeHost, Group{Name: "a", Members: []string{"node"}}))
	check(t, s.Upsert(ctx, ScopeHost, "b", ""))
	before := contents(t, s.path)
	for _, err := range []error{s.SetMembers(ctx, ScopeHost, "b", []string{"NODE"}), s.AddMember(ctx, ScopeHost, "b", "node"), s.Save(ctx, ScopeHost, Group{Name: "b", Members: []string{"node"}})} {
		if !errors.Is(err, ErrConflict) || contents(t, s.path) != before {
			t.Fatal(err)
		}
	}
}

func TestDeleteLeavesObjectsUntouched(t *testing.T) {
	s := testStore(t)
	path := filepath.Join(filepath.Dir(s.path), "object")
	check(t, os.WriteFile(path, []byte("data"), 0600))
	check(t, s.Save(t.Context(), ScopeExtension, Group{Name: "a", Members: []string{"object"}}))
	check(t, s.Delete(t.Context(), ScopeExtension, "a"))
	if _, err := s.Get(ScopeExtension, "a"); !errors.Is(err, ErrNotFound) || contents(t, path) != "data" {
		t.Fatal(err)
	}
}

func TestFilterExistingDoesNotRewriteFile(t *testing.T) {
	s := testStore(t)
	check(t, s.Save(t.Context(), ScopeHost, Group{Name: "a", Members: []string{"X", "y"}}))
	before := contents(t, s.path)
	list, err := s.List(ScopeHost)
	check(t, err)
	filtered := FilterExisting(list, map[string]struct{}{"x": {}})
	if !slices.Equal(filtered[0].Members, []string{"X"}) {
		t.Fatal(filtered)
	}
	filtered[0].Members[0] = "changed"
	if list[0].Members[0] != "X" || contents(t, s.path) != before {
		t.Fatal("modified source")
	}
}

func TestOpenSharesStoreForSameDataDir(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir)
	check(t, err)
	b, err := Open(dir + "/child/..")
	check(t, err)
	if a != b {
		t.Fatal("different stores")
	}
}

func TestConcurrentWritesDoNotLoseUpdates(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	check(t, s.Upsert(ctx, ScopeSession, "a", ""))
	const count = 16
	start := make(chan struct{})
	done := make(chan error, count)
	for i := range count {
		go func() { <-start; done <- s.AddMember(ctx, ScopeSession, "a", fmt.Sprint(i)) }()
	}
	close(start)
	for range count {
		select {
		case err := <-done:
			check(t, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	list, err := s.List(ScopeSession)
	check(t, err)
	idx := MemberIndex(list)
	if len(list[0].Members) != count {
		t.Fatal(list)
	}
	for i := range count {
		if idx[fmt.Sprint(i)] != "a" {
			t.Fatal(i, idx)
		}
	}
}

func TestCancelledWriterReleasesToken(t *testing.T) {
	s := testStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	<-s.tok
	if err := s.Upsert(ctx, ScopeSession, "a", ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s.tok <- struct{}{}
	check(t, s.Upsert(t.Context(), ScopeSession, "b", ""))
}

func TestFailedWritePreservesPreviousFile(t *testing.T) {
	s := testStore(t)
	check(t, s.Upsert(t.Context(), ScopeHost, "a", "old"))
	before := contents(t, s.path)
	if err := s.Upsert(t.Context(), ScopeHost, "a", "\xff"); !errors.Is(err, ErrInvalid) || contents(t, s.path) != before {
		t.Fatal(err)
	}
	check(t, s.Upsert(t.Context(), ScopeHost, "a", "new"))
}
