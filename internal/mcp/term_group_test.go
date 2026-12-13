package mcp

import (
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/extensions"
	"github.com/open-mcp-ai/termcp/internal/groups"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

func TestTermGroups(t *testing.T) {
	s := newTestServer(t)
	// Keep the runtime column stable while comparing listings before and after grouping.
	s.SetExtensionReconciler(extensions.NewReconciler(extensions.NewStore(t.TempDir()), s.sessMgr, s.msgMgr, s.sshConfigs, s.forwardMgr))
	for _, name := range []string{"linttool", "packtool"} {
		if err := s.extensions.Store().SaveTemplate(name, []byte("command = \"example\"\ntarget = \"internal\"\nnotes = \"private-note-body\"\n")); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	for _, name := range []string{"alpha-box", "beta-box"} {
		seedRawProfile(t, dir, name, "kind = \"remote\"\nhost = \"example.invalid\"\n")
	}
	s.sshConfigs = sshconfig.NewStore(dir)
	run := func(cmd string) string {
		t.Helper()
		out := termText(t, s, map[string]any{"cmd": cmd})
		if !strings.Contains(out, "TERM/1 200") {
			t.Fatalf("%s: %s", cmd, out)
		}
		return documentBody(t, out)
	}
	ext, host := run("ls ext"), run("ls host")
	store, err := groups.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.SetGroups(store)
	if got := run("help group"); !strings.Contains(got, "--members") {
		t.Fatal(got)
	}
	run(`group add ext build --description "Build tools"`)
	run(`group set ext build --members linttool,missingtool`)
	run(`group add host prod --description Production`)
	run(`group set host prod --members ALPHA-BOX`)
	run(`group add session review --description Review`)
	if got := run("ls group"); !strings.Contains(got, "extension/build\tBuild tools\t(1)") || !strings.Contains(got, "host/prod") || !strings.Contains(got, "session/review") || strings.Contains(got, "private-note-body") || strings.Contains(got, "linttool") {
		t.Fatal(got)
	}
	if got := run("ls group ext"); strings.Contains(got, "host/prod") || !strings.Contains(got, "extension/build") {
		t.Fatal(got)
	}
	if got := run("get group ext build"); !strings.Contains(got, "linttool") || strings.Contains(got, "missingtool") {
		t.Fatal(got)
	}
	if g, err := store.Get(groups.ScopeExtension, "build"); err != nil || len(g.Members) != 2 {
		t.Fatalf("read changed membership: %+v %v", g, err)
	}
	for _, tc := range []struct{ cmd, want, omit string }{
		{"ls ext --group build", "linttool", "packtool"},
		{"ls ext --json --group build", "linttool", "packtool"},
		{"ls ext --group ''", "packtool", "linttool"},
		{"ls host --group prod", "alpha-box", "beta-box"},
		{"ls host --group ''", "beta-box", "alpha-box"},
	} {
		if got := run(tc.cmd); !strings.Contains(got, tc.want) || strings.Contains(got, tc.omit) {
			t.Errorf("%s: %s", tc.cmd, got)
		}
	}
	if got := run("ls ext"); got != ext {
		t.Errorf("ls ext changed from %q to %q", ext, got)
	}
	if got := run("ls host"); got != host {
		t.Errorf("ls host changed from %q to %q", host, got)
	}
	run(`group add ext check --description Checks`)
	run(`group move ext linttool --to check`)
	if strings.Contains(run("get group ext build"), "linttool") || !strings.Contains(run("get group ext check"), "linttool") {
		t.Fatal("move did not transfer membership")
	}
	run(`group rm ext check`)
	if !strings.Contains(run("ls ext --group ''"), "linttool") {
		t.Fatal("member did not return to ungrouped")
	}
	for cmd, status := range map[string]string{"get group ext check": "404", "ls ext --group": "400", "ls group --json": "400", "ls task --group prod": "400", "group set ext build --members": "400", "group rm ext build --to prod": "400"} {
		if got := termText(t, s, map[string]any{"cmd": cmd}); !strings.Contains(got, "TERM/1 "+status) {
			t.Errorf("%s: %s", cmd, got)
		}
	}
}

func TestTermSessionGroup(t *testing.T) {
	s := newTestServer(t)
	store, err := groups.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.SetGroups(store)
	id := createTestSession(t, s, api.ModePipe)
	if err := store.Save(t.Context(), groups.ScopeSession, groups.Group{Name: "review", Members: []string{id}}); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"ls --all", "ls " + id} {
		for _, group := range []string{"review", "''"} {
			out := termText(t, s, map[string]any{"cmd": cmd + " --group " + group})
			if !strings.Contains(out, "TERM/1 200") || strings.Contains(documentBody(t, out), id) != (group == "review") {
				t.Errorf("%s --group %s: %s", cmd, group, out)
			}
		}
	}
}
