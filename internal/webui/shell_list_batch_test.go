package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// TestShellListsComeInOneRequest pins the batch form of the shell list.
//
// A workspace with N panels open used to read N shell lists on every sessions
// frame — the socket sends that frame for any change anywhere, so the cost was
// paid forever to learn that nothing had moved. The batch answers all of them in
// one request; a single id keeps the original `{shells: [...]}` shape because
// callers that name one session should not have to read a results array.
func TestShellListsComeInOneRequest(t *testing.T) {
	h := extensionTestHandler(t)
	mux := http.NewServeMux()
	h.Register(mux)

	mk := func() string {
		sess, err := h.Sessions.Create(session.Config{Mode: api.ModePTY, Rows: 24, Cols: 80})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Sessions.Delete(sess.ID) })
		return sess.ID
	}
	a, b := mk(), mk()

	// Two real sessions and one that is gone: the batch must answer all three, and
	// must not turn one missing id into a 404 for the two that exist.
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/sessions/"+a+","+b+",gone/shells", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("batch shell list = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
	var body struct {
		Results []struct {
			ID     string        `json:"id"`
			OK     bool          `json:"ok"`
			Code   string        `json:"code"`
			Shells []api.Session `json:"shells"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Results) != 3 {
		t.Fatalf("results = %d, want one row per id (%s)", len(body.Results), rr.Body.String())
	}
	if !body.Results[0].OK || body.Results[0].ID != a || len(body.Results[0].Shells) == 0 {
		t.Errorf("first row must carry session %s and its shells: %+v", a, body.Results[0])
	}
	if !body.Results[1].OK || body.Results[1].ID != b {
		t.Errorf("second row must carry session %s: %+v", b, body.Results[1])
	}
	gone := body.Results[2]
	if gone.OK || gone.Code != "session_not_found" {
		t.Errorf("a missing session must answer session_not_found, not 404: %+v", gone)
	}
	if gone.Shells == nil {
		t.Error("a missing session must still carry an empty shells list, never null: " +
			"the reader would have to ask whether that meant \"none\" or \"nothing said\"")
	}

	// One id is the contract it always was.
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/sessions/"+a+"/shells", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("single shell list = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
	var single struct {
		Shells  []api.Session `json:"shells"`
		Results []any         `json:"results"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &single); err != nil {
		t.Fatal(err)
	}
	if single.Results != nil {
		t.Error("a single id must not grow a results array: every existing reader would have to branch")
	}
	if len(single.Shells) == 0 {
		t.Error("a single id must still list its shells")
	}
}
