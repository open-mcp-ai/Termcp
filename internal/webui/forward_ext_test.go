package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/extensions"
)

// TestRESTForwardsBecomeAnExtension pins the panel's "keep these tunnels" step: the
// route hands back the document a person can read and save, and it does not write it.
//
// The three answers are all the states the button can meet: a session that has nothing
// to keep, a session that does not exist, and the ordinary one — where the template has
// to be the tunnel that is running, not a paraphrase of it.
func TestRESTForwardsBecomeAnExtension(t *testing.T) {
	if testing.Short() {
		t.Skip("starts an SSH server")
	}
	p := newRestProbe(t, []string{"forward.open"}, nil)
	sid := p.sess.ID

	get := func(path string) (int, string) {
		rr := httptest.NewRecorder()
		p.mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		return rr.Code, rr.Body.String()
	}

	if code, body := get("/api/sessions/no-such-session/forwards/ext"); code != http.StatusNotFound {
		t.Errorf("an unknown session = %d (%s), want 404", code, body)
	}

	// NOTHING TO KEEP YET IS NOT A REFUSAL. The same button is how a person starts a
	// forward extension without opening a tunnel in the session first, so this answer has
	// to be a document they can fill in: the target is the part the panel already knows.
	code, body := get("/api/sessions/" + sid + "/forwards/ext")
	if code != http.StatusOK {
		t.Fatalf("a session with no forwards = %d (%s), want 200", code, body)
	}
	var empty struct {
		Target   string `json:"target"`
		Count    int    `json:"count"`
		Template string `json:"template"`
	}
	if err := json.Unmarshal([]byte(body), &empty); err != nil {
		t.Fatalf("the empty reply is not the documented shape: %v (%s)", err, body)
	}
	if empty.Count != 0 {
		t.Errorf("count = %d on a session with no forwards, want 0", empty.Count)
	}
	start, err := extensions.Parse([]byte(empty.Template))
	if err != nil {
		t.Fatalf("the empty template does not read back: %v\n%s", err, empty.Template)
	}
	if start.Target == "" || len(start.Forwards) != 0 {
		t.Errorf("empty template = %+v, want a target and no tunnels", start)
	}

	if code := p.post(t, "/api/sessions/"+sid+"/forwards",
		`{"direction":"local","remote_host":"localhost","remote_port":80,"bind_host":"127.0.0.1","local_port":0}`); code != http.StatusCreated {
		t.Fatalf("creating the forward = %d, want 201", code)
	}

	code, body = get("/api/sessions/" + sid + "/forwards/ext")
	if code != http.StatusOK {
		t.Fatalf("with one forward = %d (%s), want 200", code, body)
	}
	var got struct {
		Name     string `json:"name"`
		Target   string `json:"target"`
		Count    int    `json:"count"`
		Template string `json:"template"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("the reply is not the documented shape: %v (%s)", err, body)
	}
	if got.Count != 1 {
		t.Errorf("count = %d, want 1", got.Count)
	}
	if !strings.HasSuffix(got.Name, "-forwards") {
		t.Errorf("suggested name = %q, want it to end in -forwards, so keeping a second set is one keystroke away", got.Name)
	}

	// THE TEMPLATE IS READ BACK, not grepped: what matters is that this build would
	// accept it, and that the tunnel in it is the one that is running.
	ext, err := extensions.Parse([]byte(got.Template))
	if err != nil {
		t.Fatalf("the generated template does not read back: %v\n%s", err, got.Template)
	}
	if ext.Target == "" || ext.Target != got.Target {
		t.Errorf("template target = %q, reply target = %q; the tunnels belong to one host", ext.Target, got.Target)
	}
	if len(ext.Forwards) != 1 || ext.Forwards[0].DirectionKind != extensions.ForwardLocal {
		t.Fatalf("template forwards = %+v, want the one local tunnel", ext.Forwards)
	}
	if f := ext.Forwards[0]; f.RemoteHost != "localhost" || f.RemotePort != 80 {
		t.Errorf("the tunnel's target was not carried over: %+v", f)
	}
	if f := ext.Forwards[0]; f.LocalPort == 0 {
		t.Error("the listening port is 0 in the template: the kernel picked one, and the panel shows the number it picked")
	}
}

// THE SUGGESTED NAME HAS TO BE FREE, and this is the half the browser cannot check: the
// route proposes `<host>-forwards`, and a second keep from the same host has to arrive as
// `-2`, `-3` … A name that is taken by a template that does not LOAD is not taken: there
// is nothing to collide with, and refusing it would send the person to delete a file
// whose only problem is that it is broken.
func TestTheSuggestedExtensionNameIsOneThatIsFree(t *testing.T) {
	h := extensionTestHandler(t)
	store := h.Extensions.Store()

	if got := freeExtensionName(h, "vps-forwards"); got != "vps-forwards" {
		t.Errorf("with nothing stored the suggestion is %q, want vps-forwards", got)
	}
	for _, name := range []string{"vps-forwards", "vps-forwards-2"} {
		if err := store.SaveTemplate(name, []byte("target = \"internal\"\nmode = \"pty\"\n")); err != nil {
			t.Fatalf("storing %s: %v", name, err)
		}
	}
	if got := freeExtensionName(h, "vps-forwards"); got != "vps-forwards-3" {
		t.Errorf("with -forwards and -2 taken the suggestion is %q, want vps-forwards-3", got)
	}

	// A name whose template cannot be read is free: the next suggestion may use it.
	dir, err := store.Dir("vps-forwards-3")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("this is not toml =\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := freeExtensionName(h, "vps-forwards"); got != "vps-forwards-3" {
		t.Errorf("a name held by an unreadable template is not taken; suggestion = %q, want vps-forwards-3", got)
	}
}
