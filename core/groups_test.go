package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/groups"
)

func TestDeletingObjectsCleansMembership(t *testing.T) {
	s := newInstance(t)
	if err := s.sshStore.Save("node", []byte("kind='remote'\nhost='node.example'\nuser='tester'\npassword='placeholder'\n")); err != nil {
		t.Fatal(err)
	}
	if err := s.extensions.Store().SaveTemplate("tool", []byte("target='internal'\ncommand='sample'\n")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		scope  groups.Scope
		member string
		remove func(string) error
	}{
		{groups.ScopeHost, "node", s.sshStore.Delete},
		{groups.ScopeExtension, "tool", s.extensions.Store().Delete},
		{groups.ScopeSession, "s-old", s.sessMgr.Delete},
	} {
		if err := s.groups.Save(t.Context(), tc.scope, groups.Group{Name: "a", Members: []string{tc.member}}); err != nil {
			t.Fatal(err)
		}
		if err := tc.remove(tc.member); err != nil {
			t.Fatal(err)
		}
		g, err := s.groups.Get(tc.scope, "a")
		if err != nil || len(g.Members) != 0 {
			t.Fatal(tc.scope, g, err)
		}
	}
	if err := os.WriteFile(filepath.Join(s.opts.Config.DataDir, "groups.toml"), []byte("[broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.sessMgr.Delete("s-old"); err != nil {
		t.Fatal(err)
	}
}
