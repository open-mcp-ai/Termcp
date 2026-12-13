package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/extensions"
	"github.com/open-mcp-ai/termcp/internal/groups"
	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/internal/storage"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

func groupFixture(t *testing.T) (*Handler, *http.ServeMux) {
	t.Helper()
	h, _, mux := newConnectionTestHandler(t)
	h.NoInternal = true
	dir := t.TempDir()
	var err error
	h.Groups, err = groups.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := storage.New(dir)
	t.Cleanup(func() { _ = store.Close() })
	if err := store.SaveSession(api.Session{ID: "s-group", Name: "archive", Status: api.SessionExited}); err != nil {
		t.Fatal(err)
	}
	h.Sessions = session.NewManager(nil, store, nil)
	if err := h.Sessions.RestoreDead(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Sessions.Delete("s-group") })
	h.Extensions = extensions.NewReconciler(extensions.NewStore(dir), h.Sessions, nil, h.SSH, nil)
	path, err := h.Extensions.Store().Dir("tool")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	// Even an unreadable template belongs to the extension inventory.
	if err := os.WriteFile(filepath.Join(path, "config.toml"), []byte("[broken"), 0600); err != nil {
		t.Fatal(err)
	}
	return h, mux
}

func groupCall(t *testing.T, mux *http.ServeMux, method, path, body string, status int) string {
	t.Helper()
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(method, "/api/"+path, strings.NewReader(body)))
	if rr.Code != status {
		t.Fatalf("%s %s: got %d %s, want %d", method, path, rr.Code, rr.Body.String(), status)
	}
	return strings.TrimSpace(rr.Body.String())
}

func TestGroupsRESTUsesSeparateDTO(t *testing.T) {
	_, mux := groupFixture(t)
	groupCall(t, mux, "PUT", "groups/host/研发", `{"members":["ONE"],"order":3,"description":"ops"}`, 201)
	got := groupCall(t, mux, "GET", "groups", "", 200)
	if got != `{"extension":{},"host":{"研发":{"description":"ops","order":3,"members":["one"]}},"session":{}}` {
		t.Fatal(got)
	}
	for _, body := range []string{`{}`, `{"members":null}`, `{"members":[],"parent":"x"}`, `{"members":[]} {}`, `{"members":[""]}`, `{"members":[],"extra":true}`} {
		groupCall(t, mux, "PUT", "groups/host/a", body, 400)
	}
	groupCall(t, mux, "PUT", "groups/ext/a", `{"members":[]}`, 400)
	groupCall(t, mux, "PUT", "groups/host/a", `{"members":["missing"]}`, 404)
	groupCall(t, mux, "PUT", "groups/host/a", `{"members":["one"]}`, 409)
}

func TestPutGroupReplacesMembers(t *testing.T) {
	_, mux := groupFixture(t)
	groupCall(t, mux, "PUT", "groups/host/a", `{"members":["one"]}`, 201)
	groupCall(t, mux, "PUT", "groups/host/a", `{"members":["two"]}`, 200)
	for query, want := range map[string]string{"a": "two", "": "one"} {
		got := groupCall(t, mux, "GET", "connections?group="+query, "", 200)
		var result struct{ Connections []connectionSummary }
		if json.Unmarshal([]byte(got), &result) != nil || len(result.Connections) != 1 || result.Connections[0].Name != want || result.Connections[0].Group != query {
			t.Fatal(got)
		}
	}
	groupCall(t, mux, "PUT", "groups/host/a", `{"members":[]}`, 200)
	if got := groupCall(t, mux, "GET", "connections?group=a", "", 200); got != `{"connections":[]}` {
		t.Fatal(got)
	}
}

func TestDeleteGroupUngroupsMembers(t *testing.T) {
	_, mux := groupFixture(t)
	groupCall(t, mux, "PUT", "groups/extension/a", `{"members":["tool"]}`, 201)
	if got := groupCall(t, mux, "GET", "extensions?group=a", "", 200); !strings.Contains(got, `"group":"a"`) {
		t.Fatal(got)
	}
	groupCall(t, mux, "DELETE", "groups/extension/a", "", 204)
	groupCall(t, mux, "DELETE", "groups/extension/a", "", 404)
	if got := groupCall(t, mux, "GET", "extensions?group=", "", 200); !strings.Contains(got, `"name":"tool"`) || strings.Contains(got, `"group"`) {
		t.Fatal(got)
	}
}

func TestGroupFilterReturnsEmptyForUnknown(t *testing.T) {
	_, mux := groupFixture(t)
	for _, path := range []string{"connections", "extensions", "sessions"} {
		if got := groupCall(t, mux, "GET", path+"?group=missing", "", 200); got != `{"`+path+`":[]}` {
			t.Fatal(got)
		}
	}
}

func TestGroupFilterReturnsArchivedSessions(t *testing.T) {
	_, mux := groupFixture(t)
	groupCall(t, mux, "PUT", "groups/session/archive", `{"members":["s-group"]}`, 201)
	got := groupCall(t, mux, "GET", "sessions?group=archive", "", 200)
	if !strings.Contains(got, `"id":"s-group"`) || !strings.Contains(got, `"group":"archive"`) {
		t.Fatal(got)
	}
}

func TestGroupListIgnoresDanglingMembers(t *testing.T) {
	h, mux := groupFixture(t)
	if err := h.Groups.Save(t.Context(), groups.ScopeHost, groups.Group{Name: "a", Members: []string{"gone", "one"}}); err != nil {
		t.Fatal(err)
	}
	got := groupCall(t, mux, "GET", "groups", "", 200)
	if !strings.Contains(got, `"members":["one"]`) {
		t.Fatal(got)
	}
	g, err := h.Groups.Get(groups.ScopeHost, "a")
	if err != nil || !slices.Equal(g.Members, []string{"gone", "one"}) {
		t.Fatal(g, err)
	}
}

func TestGroupFilterHandlesSealedHosts(t *testing.T) {
	store, dir, mux := newKeychainServer(t, 0x31)
	first := decodeKeychain(t, keychainCall(t, mux, "POST", "/api/keychain", `{"label":"first"}`, 200))
	second := decodeKeychain(t, keychainCall(t, mux, "POST", "/api/keychain", `{"label":"second"}`, 200))
	var id string
	for _, k := range second.Keys {
		if k.ID != first.Keys[0].ID {
			id = k.ID
		}
	}
	keychainCall(t, mux, "PUT", "/api/connections/node?key="+id, "kind='remote'\nhost='node.example'\nuser='tester'\npassword='placeholder'\n", 204)
	keychainCall(t, mux, "POST", "/api/keychain/"+id+"/unplug", "", 200)
	gs, err := groups.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	mux = http.NewServeMux()
	(&Handler{SSH: store, Groups: gs}).Register(mux)
	groupCall(t, mux, "PUT", "groups/host/a", `{"members":["NODE"]}`, 201)
	got := groupCall(t, mux, "GET", "connections?group=a", "", 200)
	if !strings.Contains(got, `"key_unloaded":true`) || !strings.Contains(got, `"group":"a"`) {
		t.Fatal(got)
	}
}

func TestNilGroupsPreservesListResponses(t *testing.T) {
	h, mux := groupFixture(t)
	var connections []connectionSummary
	for _, name := range []string{"one", "two"} {
		entry, mode, err := h.SSH.LoadWithMode(name)
		if err != nil {
			t.Fatal(err)
		}
		row := summarizeConnection(name, entry)
		row.Storage = mode
		connections = append(connections, row)
	}
	for _, gs := range []*groups.Store{h.Groups, nil} {
		h.Groups = gs
		for path, rows := range map[string]any{"sessions": h.Sessions.ListAll(), "extensions": summarizeExtensions(h.Extensions), "connections": connections} {
			want, err := json.Marshal(map[string]any{path: rows})
			if err != nil {
				t.Fatal(err)
			}
			if got := groupCall(t, mux, "GET", path+"?reveal=true", "", 200); got != string(want) {
				t.Fatalf("%s: %s, want %s", path, got, want)
			}
		}
	}
	if got := groupCall(t, mux, "GET", "groups", "", 200); got != `{"extension":{},"host":{},"session":{}}` {
		t.Fatal(got)
	}
	groupCall(t, mux, "PUT", "groups/host/a", `{"members":[]}`, 503)
	if err := h.Sessions.Delete("s-group"); err != nil {
		t.Fatal(err)
	}
	if got := groupCall(t, mux, "GET", "sessions", "", 200); got != `{"sessions":null}` {
		t.Fatal(got)
	}
}
