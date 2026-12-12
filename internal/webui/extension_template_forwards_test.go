package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/extensions"
)

// The route is a pure function of the document it is posted, so the handler under test
// needs nothing behind it: no store, no session, no reconciler. That is the point of the
// shape — the editor owns the document until it saves.
func templateForwardsMux(t *testing.T) *http.ServeMux {
	t.Helper()
	h := &Handler{}
	mux := http.NewServeMux()
	h.Register(mux)
	return mux
}

// The template editor posts its document to this route and gets it back with one table
// added or removed: a textarea cannot find the end of a `[[forward]]` table, and the
// person adding a tunnel should not have to count lines to do it.
//
// THE ASSERTION IS ON THE DOCUMENT THAT COMES BACK, not on the count alone: the reply is
// what the editor shows and eventually saves, so a route that reported the right number of
// forwards and dropped a comment on the way would pass a weaker test and still be wrong.
func TestRESTTemplateForwardsEditsADocument(t *testing.T) {
	s := templateForwardsMux(t)
	doc := `# the tunnels this host needs
target = "vps"

[[forward]]
  kind = "local"
  local_port = 18080
  remote_host = "db.internal"
  remote_port = 5432
`

	// list: the document comes back untouched.
	list := postTemplateForwards(t, s, map[string]any{"toml": doc, "op": "list"})
	if list.Toml != doc {
		t.Errorf("list rewrote the document:\n%s", list.Toml)
	}
	if len(list.Forwards) != 1 || list.Forwards[0].LocalPort != 18080 {
		t.Fatalf("list reported %+v", list.Forwards)
	}

	// add: one table appended, the existing text kept verbatim. A SOCKS proxy is
	// loopback-only by the same rule the store applies, so the bind address here is one
	// the save would accept: the route refuses what the save refuses.
	added := postTemplateForwards(t, s, map[string]any{
		"toml": doc, "op": "add",
		"forward": map[string]any{"kind": "dynamic", "bind_host": "127.0.0.1", "local_port": 1080},
	})
	if !strings.Contains(added.Toml, "# the tunnels this host needs") {
		t.Errorf("the append dropped a comment:\n%s", added.Toml)
	}
	if !strings.HasPrefix(added.Toml, doc) {
		t.Errorf("the append rewrote the document instead of extending it:\n%s", added.Toml)
	}
	if len(added.Forwards) != 2 {
		t.Fatalf("after the append the reply lists %+v", added.Forwards)
	}
	if added.Forwards[1].Kind != "dynamic" || added.Forwards[1].BindHost != "127.0.0.1" || added.Forwards[1].LocalPort != 1080 {
		t.Errorf("the appended table came back as %+v", added.Forwards[1])
	}
	// What the editor would save has to load: the reply is a document, not a summary.
	if _, err := extensions.Parse([]byte(added.Toml)); err != nil {
		t.Errorf("the edited document does not parse: %v\n%s", err, added.Toml)
	}

	// remove: the first table goes, the rest stays.
	removed := postTemplateForwards(t, s, map[string]any{"toml": added.Toml, "op": "remove", "index": 0})
	if len(removed.Forwards) != 1 || removed.Forwards[0].Kind != "dynamic" {
		t.Fatalf("after the removal the reply lists %+v", removed.Forwards)
	}
	if strings.Contains(removed.Toml, "18080") {
		t.Errorf("the removed table is still in the document:\n%s", removed.Toml)
	}
	if !strings.Contains(removed.Toml, `target = "vps"`) {
		t.Errorf("the removal took the target with it:\n%s", removed.Toml)
	}
}

// Every way this can be asked wrongly is a 400 with a sentence the person can act on: the
// editor shows the body verbatim.
func TestRESTTemplateForwardsRefusesWhatItCannotDo(t *testing.T) {
	s := templateForwardsMux(t)
	doc := "target = \"vps\"\n\n[[forward]]\n  kind = \"local\"\n  local_port = 18080\n  remote_host = \"db\"\n  remote_port = 5432\n"

	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{"a document that does not parse", map[string]any{"toml": "target = ", "op": "list"}, "extension toml"},
		{"a forward that is not there", map[string]any{"toml": doc, "op": "remove", "index": 3}, "there is no #3"},
		{"an add with nothing to add", map[string]any{"toml": doc, "op": "add"}, "add needs a forward"},
		{"an op nobody implements", map[string]any{"toml": doc, "op": "reticulate"}, "unknown op"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := templateForwardsPost(t, s, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.want) {
				t.Errorf("the refusal does not say %q: %s", tc.want, rec.Body.String())
			}
		})
	}
}

type templateForwardsReply struct {
	Toml     string                       `json:"toml"`
	Forwards []extensions.TemplateForward `json:"forwards"`
	Hosts    []string                     `json:"hosts"`
}

// A MULTI-HOST TEMPLATE IS REPORTED AS SUCH, because the editor's list has to say where
// its tunnels belong. Read as a single-host document it would show "no tunnels" for a
// template that has one per host, and offer an add that validation refuses: a top-level
// [[forward]] has no host to hang off.
func TestRESTTemplateForwardsReportsPerHostTunnels(t *testing.T) {
	s := templateForwardsMux(t)
	doc := `description = "one extension, two hosts"

[[targets]]
host = "pi"

[[targets.forward]]
kind = "local"
local_port = 8443
remote_port = 443
`
	got := postTemplateForwards(t, s, map[string]any{"toml": doc, "op": "list"})
	if len(got.Hosts) != 1 || got.Hosts[0] != "pi" {
		t.Errorf("hosts = %v, want [pi]", got.Hosts)
	}
	if len(got.Forwards) != 1 || got.Forwards[0].Host != "pi" || got.Forwards[0].LocalPort != 8443 {
		t.Fatalf("forwards = %+v, want pi's tunnel", got.Forwards)
	}

	// The single-target form says nothing here, which is what leaves the add button in
	// place.
	plain := postTemplateForwards(t, s, map[string]any{"toml": "target = \"vps\"\n", "op": "list"})
	if len(plain.Hosts) != 0 {
		t.Errorf("a single-target template reported hosts = %v", plain.Hosts)
	}
}

func postTemplateForwards(t *testing.T, s http.Handler, body map[string]any) templateForwardsReply {
	t.Helper()
	rec := templateForwardsPost(t, s, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	var out templateForwardsReply
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("reply is not JSON: %v\n%s", err, rec.Body.String())
	}
	return out
}

func templateForwardsPost(t *testing.T, s http.Handler, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/extensions/template/forwards", strings.NewReader(string(raw)))
	r.Header.Set("Content-Type", "application/json")
	s.ServeHTTP(rr, r)
	return rr
}

// THE HOST IS A FIELD OVER THE DOCUMENT, so the route that backs it has to do the one
// thing a textarea cannot: find the `target` key wherever it sits, replace it there, and
// leave every other line alone. A route that rewrote the document would take the person's
// comments and ordering with it every time they typed a host name.
func TestRESTTemplateTargetSetsTheHost(t *testing.T) {
	s := templateForwardsMux(t)
	post := func(body map[string]any) (int, string) {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rr := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/extensions/template/target", strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
		s.ServeHTTP(rr, r)
		return rr.Code, rr.Body.String()
	}

	doc := "# keep me\ntarget = \"vps\"\nmode = \"pty\"\n"
	code, body := post(map[string]any{"toml": doc, "target": "pi"})
	if code != http.StatusOK {
		t.Fatalf("status = %d (%s), want 200", code, body)
	}
	var out struct {
		Toml string `json:"toml"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("reply is not JSON: %v (%s)", err, body)
	}
	ext, err := extensions.Parse([]byte(out.Toml))
	if err != nil {
		t.Fatalf("the edited document does not parse: %v\n%s", err, out.Toml)
	}
	if ext.Target != "pi" || ext.Mode != "pty" {
		t.Errorf("document = %+v, want target pi and mode pty", ext)
	}
	if !strings.Contains(out.Toml, "# keep me") {
		t.Errorf("the edit dropped a comment:\n%s", out.Toml)
	}

	// And a host the store would refuse is refused here, with the reason.
	for _, tc := range []struct{ doc, target, want string }{
		{"target = \"vps\"\n", "not a/profile", "profile name"},
		{"[[targets]]\nhost = \"pi\"\n", "vps", "names its hosts with [[targets]]"},
	} {
		code, body := post(map[string]any{"toml": tc.doc, "target": tc.target})
		if code != http.StatusBadRequest {
			t.Errorf("status = %d (%s), want 400", code, body)
			continue
		}
		if !strings.Contains(body, tc.want) {
			t.Errorf("body = %q, want it to name the rule (%q)", body, tc.want)
		}
	}
}
