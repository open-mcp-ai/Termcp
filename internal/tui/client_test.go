package tui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestDecodeFrame(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string // %T of the decoded value
	}{
		{"sessions", `{"type":"sessions","sessions":[{"id":"s1","name":"prod","status":"running"}]}`, "tui.SessionsFrame"},
		{"watch_ready", `{"type":"watch_ready","id":"sh1","cursor":42}`, "tui.WatchReady"},
		{"watch_error", `{"type":"watch_error","id":"sh1","error":"nope"}`, "tui.WatchError"},
		{"terminal", `{"type":"terminal","id":"sh1","d":"hi","start":0,"end":2}`, "tui.TerminalOutput"},
		{"terminal_done", `{"type":"terminal_done","id":"sh1","cursor":9}`, "tui.TerminalDone"},
		{"activity", `{"type":"shell_activity","shell_id":"sh1","src":"ai","submit":true}`, "tui.ShellActivity"},
		{"notify", `{"type":"ui_notify","title":"t","message":"m","level":"info","duration_seconds":5}`, "tui.UINotify"},
		{"approval", `{"type":"approval","title":"t","request":{"id":"a1","state":"pending"}}`, "tui.ApprovalEvent"},
	}
	for _, c := range cases {
		got, err := decodeFrame([]byte(c.raw))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got == nil {
			t.Fatalf("%s: decoded to nil", c.name)
		}
		if typ := typeName(got); typ != c.want {
			t.Errorf("%s: decoded to %s, want %s", c.name, typ, c.want)
		}
	}

	// 未知类型被安静地跳过，不是错误：新服务端加帧不该让旧客户端断开。
	got, err := decodeFrame([]byte(`{"type":"something_new","x":1}`))
	if err != nil || got != nil {
		t.Errorf("unknown frame = (%v, %v), want (nil, nil)", got, err)
	}
}

func typeName(v any) string {
	switch v.(type) {
	case SessionsFrame:
		return "tui.SessionsFrame"
	case WatchReady:
		return "tui.WatchReady"
	case WatchError:
		return "tui.WatchError"
	case TerminalOutput:
		return "tui.TerminalOutput"
	case TerminalDone:
		return "tui.TerminalDone"
	case ShellActivity:
		return "tui.ShellActivity"
	case UINotify:
		return "tui.UINotify"
	case ApprovalEvent:
		return "tui.ApprovalEvent"
	}
	return "unknown"
}

func TestWatchReadyFields(t *testing.T) {
	got, err := decodeFrame([]byte(`{"type":"watch_ready","id":"sh1","cursor":42}`))
	if err != nil {
		t.Fatal(err)
	}
	wr := got.(WatchReady)
	if wr.ID != "sh1" || wr.Cursor != 42 {
		t.Errorf("WatchReady = %+v, want id sh1 cursor 42", wr)
	}
}

// TestClientREST 检查 REST 客户端发出的请求形状：方法、路径、认证头和请求体。
func TestClientREST(t *testing.T) {
	type got struct {
		method, path, query, auth, body string
	}
	var last got
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := readAll(r)
		last = got{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), string(b)}
		switch {
		case r.URL.Path == "/api/sessions" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"sessions":[{"id":"s1","name":"prod","status":"running"}]}`))
		case r.URL.Path == "/api/sessions/s1/shells" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"shell_id":"sh9","session_id":"s1","name":"shell-9","index":9}`))
		case r.URL.Path == "/api/sessions/s1/shells":
			_, _ = w.Write([]byte(`{"shells":[{"id":"sh1","index":1,"status":"running"}]}`))
		case r.URL.Path == "/api/sessions/s1,s2/shells":
			_, _ = w.Write([]byte(`{"results":[{"id":"s1","ok":true,"shells":[{"id":"sh1"}]},{"id":"s2","ok":false,"code":"session_not_found","shells":[]}]}`))
		case r.URL.Path == "/api/sessions" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"session_id":"s2","shell_id":"sh2","ssh_config":"internal","index":1}`))
		case r.URL.Path == "/api/sessions/s1" && r.Method == http.MethodPatch:
			_, _ = w.Write([]byte(`{"id":"s1","name":"renamed"}`))
		case r.URL.Path == "/api/sessions/s1/approval" && r.Method == http.MethodPatch:
			_, _ = w.Write([]byte(`{"session_id":"s1","approval_mode":true}`))
		case r.URL.Path == "/api/approvals" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"count":2,"approvals":[{"need":1,"request":{"id":"ap1","state":"pending","summary":"echo hi"}},{"need":1,"request":{"id":"ap0","state":"approved","summary":"old"}}]}`))
		case r.URL.Path == "/api/approvals/ap1/approve":
			_, _ = w.Write([]byte(`{"request":{"id":"ap1","state":"approved"}}`))
		case r.URL.Path == "/api/approvals/ap1/reject":
			_, _ = w.Write([]byte(`{"request":{"id":"ap1","state":"rejected"}}`))
		case r.URL.Path == "/api/shells/sh1/output-range":
			_, _ = w.Write([]byte(`{"start":0,"end":3,"total":3,"d":"abc"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "secret")
	ctx := context.Background()

	sessions, err := c.ListSessions(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].Name != "prod" {
		t.Fatalf("ListSessions = %v, %v", sessions, err)
	}
	if last.method != "GET" || last.path != "/api/sessions" || last.auth != "Bearer secret" {
		t.Errorf("ListSessions request = %+v", last)
	}

	shells, err := c.ListShells(ctx, []string{"s1"})
	if err != nil || len(shells["s1"]) != 1 || shells["s1"][0].ID != "sh1" {
		t.Fatalf("ListShells(single) = %v, %v", shells, err)
	}
	if last.path != "/api/sessions/s1/shells" {
		t.Errorf("single shells path = %q", last.path)
	}

	shells, err = c.ListShells(ctx, []string{"s1", "s2"})
	if err != nil {
		t.Fatal(err)
	}
	if last.path != "/api/sessions/s1,s2/shells" {
		t.Errorf("batch shells path = %q, want comma-joined", last.path)
	}
	if len(shells["s1"]) != 1 || len(shells["s2"]) != 0 {
		t.Errorf("batch shells = %v", shells)
	}

	res, err := c.CreateSession(ctx, "internal", "lab", "", 24, 80)
	if err != nil || res.SessionID != "s2" || res.ShellID != "sh2" {
		t.Fatalf("CreateSession = %+v, %v", res, err)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(last.body), &body); err != nil {
		t.Fatalf("CreateSession body is not JSON: %q", last.body)
	}
	if body["ssh_config"] != "internal" || body["name"] != "lab" || body["mode"] != "pty" || body["rows"] != float64(24) || body["cols"] != float64(80) {
		t.Errorf("CreateSession body = %v", body)
	}

	sh, err := c.CreateShell(ctx, "s1", "", 30, 100)
	if err != nil || sh.ShellID != "sh9" || sh.Index != 9 {
		t.Fatalf("CreateShell = %+v, %v", sh, err)
	}
	if last.path != "/api/sessions/s1/shells" || last.method != "POST" {
		t.Errorf("CreateShell request = %+v", last)
	}

	if err := c.RenameSession(ctx, "s1", "renamed"); err != nil {
		t.Fatal(err)
	}
	if last.method != "PATCH" || !strings.Contains(last.body, `"renamed"`) {
		t.Errorf("RenameSession request = %+v", last)
	}

	if err := c.SetApprovalMode(ctx, "s1", true); err != nil {
		t.Fatal(err)
	}
	if last.path != "/api/sessions/s1/approval" || !strings.Contains(last.body, `"enabled":true`) {
		t.Errorf("SetApprovalMode request = %+v", last)
	}

	reqs, err := c.ListApprovals(ctx)
	if err != nil || len(reqs) != 1 || reqs[0].ID != "ap1" || reqs[0].Summary != "echo hi" {
		t.Fatalf("ListApprovals = %v, %v", reqs, err)
	}

	if err := c.DecideApproval(ctx, "ap1", true, ""); err != nil {
		t.Fatal(err)
	}
	if last.path != "/api/approvals/ap1/approve" || last.method != "POST" {
		t.Errorf("approve request = %+v", last)
	}
	if err := c.DecideApproval(ctx, "ap1", false, "not now"); err != nil {
		t.Fatal(err)
	}
	if last.path != "/api/approvals/ap1/reject" || !strings.Contains(last.body, `"not now"`) {
		t.Errorf("reject request = %+v", last)
	}

	rng, err := c.OutputRange(ctx, "sh1", 0, 1024)
	if err != nil || rng.D != "abc" || rng.Total != 3 {
		t.Fatalf("OutputRange = %+v, %v", rng, err)
	}
	if last.path != "/api/shells/sh1/output-range" || last.query != "start=0&max=1024" {
		t.Errorf("OutputRange request = %+v", last)
	}
}

// TestClientErrors 检查非 2xx 应答变成 *HTTPError（带状态码和正文）。
func TestClientErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no such session", http.StatusNotFound)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "")
	err := c.DeleteShell(context.Background(), "gone")
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusNotFound || !strings.Contains(he.Body, "no such session") {
		t.Fatalf("DeleteShell error = %v, want *HTTPError 404", err)
	}
}

// TestDialWSNoUI 检查没有 /api/ui/ws 路由的实例（--headless / no_webui）给出
// 可识别的 ErrNoUIWebSocket，而不是一个普通的拨号错误。
func TestDialWSNoUI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	if _, err := NewClient(srv.URL, "").DialWS(context.Background()); !errors.Is(err, ErrNoUIWebSocket) {
		t.Fatalf("DialWS on 404 = %v, want ErrNoUIWebSocket", err)
	}
}

// TestDialWSAuth 检查认证失败被单独报告（401），不是"没有 UI socket"。
func TestDialWSAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()
	_, err := NewClient(srv.URL, "wrong").DialWS(context.Background())
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusUnauthorized {
		t.Fatalf("DialWS on 401 = %v, want *HTTPError 401", err)
	}
	if errors.Is(err, ErrNoUIWebSocket) {
		t.Fatal("a 401 must not be reported as a missing UI socket")
	}
}

// TestWSConnRoundTrip 检查客户端发出去的帧形状，以及服务端帧被解成带类型的值。
func TestWSConnRoundTrip(t *testing.T) {
	up := websocket.Upgrader{}
	frames := make(chan map[string]any, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"sessions","sessions":[{"id":"s1","status":"running"}]}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"watch_ready","id":"sh1","cursor":7}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"terminal","id":"sh1","d":"hi","start":7,"end":9}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"shell_activity","shell_id":"sh1","src":"ai","submit":false}`))
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(data, &m) == nil {
				frames <- m
			}
		}
	}))
	defer srv.Close()

	ws, err := NewClient(srv.URL, "tok").DialWS(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	// 四条服务端帧按序到达并解码成具体类型。
	wantTypes := []string{"tui.SessionsFrame", "tui.WatchReady", "tui.TerminalOutput", "tui.ShellActivity"}
	for _, want := range wantTypes {
		select {
		case ev := <-ws.Events():
			if got := typeName(ev); got != want {
				t.Fatalf("event = %s, want %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", want)
		}
	}

	if err := ws.WatchAdd("sh1"); err != nil {
		t.Fatal(err)
	}
	if err := ws.Input("sh1", "ls\r"); err != nil {
		t.Fatal(err)
	}
	if err := ws.Resize("sh1", 24, 80); err != nil {
		t.Fatal(err)
	}
	if err := ws.WatchRemove("sh1"); err != nil {
		t.Fatal(err)
	}

	want := []map[string]any{
		{"type": "watch_add", "id": "sh1"},
		{"type": "input", "id": "sh1", "d": "ls\r", "nl": false},
		{"type": "resize", "id": "sh1", "rows": float64(24), "cols": float64(80)},
		{"type": "watch_remove", "id": "sh1"},
	}
	for _, w := range want {
		select {
		case got := <-frames:
			if len(got) != len(w) {
				t.Errorf("frame = %v, want %v", got, w)
				continue
			}
			for k, v := range w {
				if got[k] != v {
					t.Errorf("frame %v: %s = %v, want %v", got, k, got[k], v)
				}
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for frame %v", w)
		}
	}
}

// TestWSConnCloseReportsConnLost 检查连接断开时模型会收到 ConnLost。
func TestWSConnCloseReportsConnLost(t *testing.T) {
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"watch_ready","id":"sh1","cursor":0}`))
		_ = conn.Close() // 服务端关掉连接
	}))
	defer srv.Close()

	ws, err := NewClient(srv.URL, "").DialWS(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	deadline := time.After(5 * time.Second)
	sawReady, sawLost := false, false
	for !sawLost {
		select {
		case ev := <-ws.Events():
			switch ev.(type) {
			case WatchReady:
				sawReady = true
			case ConnLost:
				sawLost = true
			}
		case <-deadline:
			t.Fatalf("timed out: ready=%v lost=%v", sawReady, sawLost)
		}
	}
	if !sawReady {
		t.Error("watch_ready was never delivered")
	}
}

func readAll(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	defer r.Body.Close()
	return io.ReadAll(r.Body)
}
