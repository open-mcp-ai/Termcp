package capability_test

import (
	"reflect"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/capability"
	"github.com/open-mcp-ai/termcp/internal/session"
)

func TestUnknownNames(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"unknown", "fixture.unknown"},
		{"empty", ""},
		{"prefix", "file.re"},
		{"extended", "file.read.extra"},
		{"tool prefix", "file_re"},
		{"extended tool", "file_read_extra"},
		{"case", "File.Read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, lookup := range map[string]func(string) (capability.Capability, bool){
				"Lookup": capability.Lookup, "ForTool": capability.ForTool,
			} {
				if got, ok := lookup(tc.input); ok || !reflect.DeepEqual(got, capability.Capability{}) {
					t.Errorf("%s(%q) = %+v, %t, want zero capability, false", name, tc.input, got, ok)
				}
			}
			for name, lookup := range map[string]func(string) (string, bool){
				"IDForTool": capability.IDForTool, "IDForRoute": capability.IDForRoute,
			} {
				if got, ok := lookup(tc.input); ok || got != "" {
					t.Errorf("%s(%q) = %q, %t, want empty ID, false", name, tc.input, got, ok)
				}
			}
			if got := capability.ToolForID(tc.input); got != tc.input {
				t.Errorf("ToolForID(%q) = %q, want unchanged input", tc.input, got)
			}
		})
	}
}

func TestExactSurfaceNames(t *testing.T) {
	for _, tc := range []struct{ id, tool, route string }{
		{capability.FileRead, "file_read", "file.read"},
		{capability.FileRename, "file_rename", "file.rename"},
		{capability.ShellOutput, "shell_output", "shell.read"},
		{capability.SessionInfo, "session_info", "session.byID"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			c, ok := capability.Lookup(tc.id)
			if !ok || c.ID != tc.id {
				t.Fatalf("Lookup(%q) = %+v, %t", tc.id, c, ok)
			}
			if got, ok := capability.IDForRoute(tc.route); !ok || got != tc.id {
				t.Errorf("IDForRoute(%q) = %q, %t, want %q, true", tc.route, got, ok, tc.id)
			}
			if got, ok := capability.IDForTool(tc.tool); !ok || got != tc.id {
				t.Errorf("IDForTool(%q) = %q, %t, want %q, true", tc.tool, got, ok, tc.id)
			}
			if got, ok := capability.ForTool(tc.tool); !ok || !reflect.DeepEqual(got, c) {
				t.Errorf("ForTool(%q) = %+v, %t, want %+v, true", tc.tool, got, ok, c)
			}
			if got := capability.ToolForID(tc.id); got != tc.tool {
				t.Errorf("ToolForID(%q) = %q, want %q", tc.id, got, tc.tool)
			}
		})
	}
}

func TestReviewableByKind(t *testing.T) {
	for _, tc := range []struct {
		id   string
		want bool
	}{
		{"", false}, {capability.ExtCall, false}, {capability.ProfileCopy, true},
	} {
		c, ok := capability.Lookup(tc.id)
		if ok != (tc.id != "") {
			t.Fatalf("Lookup(%q) returned ok=%t", tc.id, ok)
		}
		if got := c.Reviewable(); got != tc.want {
			t.Errorf("%q Reviewable() = %t, want %t", tc.id, got, tc.want)
		}
	}
}

// The allow list belongs to session. Exercise its public consumer of the name maps.
func TestCapabilityAllowLists(t *testing.T) {
	for _, tc := range []struct {
		name     string
		allow    []string
		id, tool string
		want     bool
	}{
		{"nil", nil, capability.FileRead, "file_read", true},
		{"empty", []string{}, capability.FileRead, "file_read", false},
		{"zero only", []string{""}, capability.FileRead, "file_read", false},
		{"never added", []string{capability.FileRead}, capability.FileWrite, "file_write", false},
		{"shared prefix", []string{capability.FileRead}, capability.FileRename, "file_rename", false},
		{"short prefix", []string{"file.re"}, capability.FileRead, "file_read", false},
		{"legacy", []string{"file_read"}, capability.FileRead, "file_read", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := session.NewRestriction(tc.allow, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := r.Allows(tc.id); got != tc.want {
				t.Errorf("Allows(%q) = %t, want %t", tc.id, got, tc.want)
			}
			if got := r.AllowsTool(tc.tool); got != tc.want {
				t.Errorf("AllowsTool(%q) = %t, want %t", tc.tool, got, tc.want)
			}
		})
	}
}

func TestReverseAliases(t *testing.T) {
	for _, tc := range []struct{ id, first, other string }{
		{capability.ShellClose, "shell_close", "shell_archive"},
		{capability.FileWrite, "file_write", "file_replace"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			// The index is built by ranging over a map. Either alias may win at startup.
			got := capability.ToolForID(tc.id)
			if got != tc.first && got != tc.other {
				t.Fatalf("ToolForID(%q) = %q, want %q or %q", tc.id, got, tc.first, tc.other)
			}
			for _, tool := range []string{tc.first, tc.other} {
				if id, ok := capability.IDForTool(tool); !ok || id != tc.id {
					t.Errorf("IDForTool(%q) = %q, %t, want %q, true", tool, id, ok, tc.id)
				}
			}
		})
	}
}
