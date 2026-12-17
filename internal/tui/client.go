// Package tui implements `termcp tui`: a terminal client that attaches to a
// running Termcp instance over its UI WebSocket (/api/ui/ws) and REST API.
//
// Every window on the desktop is one shell channel of one session on the
// instance, so what a person sees and types here is the same session the AI
// drives over MCP — there is no local shell and no local session state. This
// file is the wire: the REST calls and the WebSocket frames the instance
// speaks, and nothing about how they are drawn.
package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/open-mcp-ai/termcp/internal/approval"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// ErrNoUIWebSocket 表示实例没有挂载 /api/ui/ws：它可能是用 --headless 启动的，
// 或者这个构建是 no_webui（不含浏览器 UI）。
var ErrNoUIWebSocket = errors.New("the instance has no UI WebSocket (/api/ui/ws)")

// HTTPError 是实例返回的非 2xx 应答：状态码加服务端给的正文。
type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("%s (%d)", e.Body, e.Status)
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

// Client 是连到一个 Termcp 实例的 REST 客户端。
type Client struct {
	baseURL string
	token   string
	hc      *http.Client
}

// NewClient 创建 REST 客户端。baseURL 形如 http://127.0.0.1:18765；
// token 是 --auth-token / --auth-hash 给出的凭据（空 = 无认证）。
func NewClient(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		hc:      &http.Client{Timeout: 30 * time.Second},
	}
}

// do 发送一次 REST 请求，把 2xx 的 JSON 应答解到 out（可为 nil）。
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &HTTPError{Status: resp.StatusCode, Body: strings.TrimSpace(string(data))}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("invalid JSON from %s: %w", path, err)
		}
	}
	return nil
}

// ListSessions 读取会话列表（GET /api/sessions）。
func (c *Client) ListSessions(ctx context.Context) ([]api.Session, error) {
	var r struct {
		Sessions []api.Session `json:"sessions"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/sessions", nil, &r); err != nil {
		return nil, err
	}
	return r.Sessions, nil
}

// ListShells 批量读取若干会话的 shell 列表（GET /api/sessions/{ids}/shells）。
// 返回 sessionID → shells；不存在的会话对应空列表。
func (c *Client) ListShells(ctx context.Context, sessionIDs []string) (map[string][]api.Session, error) {
	out := make(map[string][]api.Session, len(sessionIDs))
	if len(sessionIDs) == 0 {
		return out, nil
	}
	path := "/api/sessions/" + strings.Join(sessionIDs, ",") + "/shells"
	if len(sessionIDs) == 1 {
		var r struct {
			Shells []api.Session `json:"shells"`
		}
		if err := c.do(ctx, http.MethodGet, path, nil, &r); err != nil {
			return nil, err
		}
		out[sessionIDs[0]] = r.Shells
		return out, nil
	}
	var r struct {
		Results []struct {
			ID     string        `json:"id"`
			OK     bool          `json:"ok"`
			Shells []api.Session `json:"shells"`
		} `json:"results"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &r); err != nil {
		return nil, err
	}
	for _, res := range r.Results {
		out[res.ID] = res.Shells
	}
	return out, nil
}

// CreateSessionResult 是 POST /api/sessions 的应答。
type CreateSessionResult struct {
	SessionID string `json:"session_id"`
	ShellID   string `json:"shell_id"`
	SSHConfig string `json:"ssh_config"`
	Index     int    `json:"index"`
}

// CreateSession 新建一个会话（POST /api/sessions），返回它的主 shell。
// sshConfig 必填（内置 loopback 配置名是 internal）；name/command 可空。
func (c *Client) CreateSession(ctx context.Context, sshConfig, name, command string, rows, cols int) (CreateSessionResult, error) {
	body := map[string]any{
		"ssh_config": sshConfig,
		"name":       name,
		"command":    command,
		"mode":       string(api.ModePTY),
		"rows":       rows,
		"cols":       cols,
	}
	var r CreateSessionResult
	if err := c.do(ctx, http.MethodPost, "/api/sessions", body, &r); err != nil {
		return CreateSessionResult{}, err
	}
	return r, nil
}

// CreateShellResult 是 POST /api/sessions/{id}/shells 的应答。
type CreateShellResult struct {
	ShellID   string `json:"shell_id"`
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
	Index     int    `json:"index"`
}

// CreateShell 在已有会话上新开一个 shell 通道。
func (c *Client) CreateShell(ctx context.Context, sessionID, command string, rows, cols int) (CreateShellResult, error) {
	body := map[string]any{
		"command": command,
		"mode":    string(api.ModePTY),
		"rows":    rows,
		"cols":    cols,
	}
	var r CreateShellResult
	if err := c.do(ctx, http.MethodPost, "/api/sessions/"+url.PathEscape(sessionID)+"/shells", body, &r); err != nil {
		return CreateShellResult{}, err
	}
	return r, nil
}

// DeleteShell 删除一个 shell 通道（DELETE /api/shells/{id}）。
func (c *Client) DeleteShell(ctx context.Context, shellID string) error {
	return c.do(ctx, http.MethodDelete, "/api/shells/"+url.PathEscape(shellID), nil, nil)
}

// TerminateSession 结束会话（POST /api/sessions/{id}/terminate），保留可读记录。
func (c *Client) TerminateSession(ctx context.Context, sessionID string) error {
	return c.do(ctx, http.MethodPost, "/api/sessions/"+url.PathEscape(sessionID)+"/terminate", nil, nil)
}

// DeleteSession 永久删除会话（DELETE /api/sessions/{id}），含磁盘上的记录。
func (c *Client) DeleteSession(ctx context.Context, sessionID string) error {
	return c.do(ctx, http.MethodDelete, "/api/sessions/"+url.PathEscape(sessionID), nil, nil)
}

// RenameSession 重命名会话（PATCH /api/sessions/{id}）。
func (c *Client) RenameSession(ctx context.Context, sessionID, name string) error {
	return c.do(ctx, http.MethodPatch, "/api/sessions/"+url.PathEscape(sessionID), map[string]any{"name": name}, nil)
}

// SetApprovalMode 打开或关闭会话的 review 模式（PATCH /api/sessions/{id}/approval）。
func (c *Client) SetApprovalMode(ctx context.Context, sessionID string, enabled bool) error {
	return c.do(ctx, http.MethodPatch, "/api/sessions/"+url.PathEscape(sessionID)+"/approval", map[string]any{"enabled": enabled}, nil)
}

// ApprovalItem 是 GET /api/approvals 的一行：请求本身加它的阈值。
type ApprovalItem struct {
	Need    int              `json:"need"`
	Request approval.Request `json:"request"`
}

// ListApprovals 读取所有会话里还在等待的审批请求（GET /api/approvals）。
//
// 这个端点返回每个会话队列里的全部记录，包含已经批准/拒绝/过期的；审批队列
// 只关心还没决定的那几条，所以在这里按 State 过滤一次，调用方不必各自判断。
func (c *Client) ListApprovals(ctx context.Context) ([]approval.Request, error) {
	var r struct {
		Approvals []ApprovalItem `json:"approvals"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/approvals", nil, &r); err != nil {
		return nil, err
	}
	out := make([]approval.Request, 0, len(r.Approvals))
	for _, it := range r.Approvals {
		if it.Request.State == approval.Pending {
			out = append(out, it.Request)
		}
	}
	return out, nil
}

// DecideApproval 批准或拒绝一条审批请求。reason 只在拒绝时有意义，可为空。
func (c *Client) DecideApproval(ctx context.Context, id string, approve bool, reason string) error {
	path := "/api/approvals/" + url.PathEscape(id) + "/approve"
	body := map[string]any{}
	if !approve {
		path = "/api/approvals/" + url.PathEscape(id) + "/reject"
		body["reason"] = reason
	}
	return c.do(ctx, http.MethodPost, path, body, nil)
}

// OutputRange 是 GET /api/shells/{id}/output-range 的应答：绝对字节区间 [start, end)
// 的原始输出放在 d 里，total 是日志总字节数。
type OutputRange struct {
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	Total int64  `json:"total"`
	D     string `json:"d"`
}

// rangeChunk 是每次 output-range 读取的字节数（服务端硬上限 512KiB）。
const rangeChunk = 256 * 1024

// OutputRange 读取 shell 日志的一段原始字节。
func (c *Client) OutputRange(ctx context.Context, shellID string, start int64, max int) (OutputRange, error) {
	path := fmt.Sprintf("/api/shells/%s/output-range?start=%d&max=%d", url.PathEscape(shellID), start, max)
	var r OutputRange
	if err := c.do(ctx, http.MethodGet, path, nil, &r); err != nil {
		return OutputRange{}, err
	}
	return r, nil
}

// FetchRange 分页读取绝对字节区间 [from, to)，返回拼好的原始字节和实际到达的
// 绝对偏移。日志被裁剪时服务端会把起点往后夹，所以到达偏移可能小于 to。
func (c *Client) FetchRange(ctx context.Context, shellID string, from, to int64) ([]byte, int64, error) {
	var out []byte
	off := from
	reached := from
	for off < to {
		max := int64(rangeChunk)
		if to-off < max {
			max = to - off
		}
		r, err := c.OutputRange(ctx, shellID, off, int(max))
		if err != nil {
			return out, reached, err
		}
		out = append(out, r.D...)
		reached = r.End
		if r.End <= off {
			break
		}
		off = r.End
	}
	return out, reached, nil
}

// FetchAll 从头读取 shell 日志，最多 limit 字节（用于只读地查看已退出的 shell）。
func (c *Client) FetchAll(ctx context.Context, shellID string, limit int64) ([]byte, error) {
	var out []byte
	off := int64(0)
	for int64(len(out)) < limit {
		max := int64(rangeChunk)
		if rem := limit - int64(len(out)); rem < max {
			max = rem
		}
		r, err := c.OutputRange(ctx, shellID, off, int(max))
		if err != nil {
			return out, err
		}
		out = append(out, r.D...)
		if r.End <= off {
			break
		}
		off = r.End
		if r.Total > 0 && off >= r.Total {
			break
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- 服务端帧

// SessionsFrame 是服务端推送的会话列表（连接时及每次变化时）。
type SessionsFrame struct {
	Sessions    []api.Session `json:"sessions"`
	Connections []Connection  `json:"connections"`
}

// Connection 是会话帧里附带的连接配置摘要，新建会话时用它的名字。
type Connection struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Host string `json:"host,omitempty"`
	User string `json:"user,omitempty"`
	Port int    `json:"port,omitempty"`
}

// WatchReady 确认订阅已建立；Cursor 是之后 terminal 帧可出现的第一个绝对字节偏移。
type WatchReady struct {
	ID     string `json:"id"`
	Cursor int64  `json:"cursor"`
}

// WatchError 表示订阅被拒；之后不会再有这个 shell 的 terminal 帧。
type WatchError struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

// TerminalOutput 是一个输出帧，覆盖半开绝对字节区间 [Start, End)。
type TerminalOutput struct {
	ID    string `json:"id"`
	Data  string `json:"d"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
}

// TerminalDone 表示 shell 退出，所有输出到绝对偏移 Cursor 为止。
type TerminalDone struct {
	ID     string `json:"id"`
	Cursor int64  `json:"cursor"`
}

// ShellActivity 表示某个 shell 收到了输入：来源（api = 人，ai = 代理）以及是否已提交。
type ShellActivity struct {
	ShellID string `json:"shell_id"`
	Src     string `json:"src"`
	Submit  bool   `json:"submit"`
}

// UINotify 是 MCP notify_user 推来的用户通知。
type UINotify struct {
	Title           string `json:"title"`
	Message         string `json:"message"`
	Level           string `json:"level"`
	DurationSeconds int    `json:"duration_seconds"`
	SessionID       string `json:"session_id"`
}

// ApprovalEvent 是审批队列的一次状态变化（提交、批准、拒绝、过期、取消）。
type ApprovalEvent struct {
	Title           string           `json:"title"`
	Message         string           `json:"message"`
	Level           string           `json:"level"`
	DurationSeconds int              `json:"duration_seconds"`
	SessionID       string           `json:"session_id"`
	Request         approval.Request `json:"request"`
}

// ConnLost 是连接断开（读写错误或实例退出）；之后不会再有帧。
type ConnLost struct {
	Err error
}

// decodeFrame 把一帧 JSON 解成上面的某个具体类型；未知类型返回 (nil, nil)。
func decodeFrame(data []byte) (any, error) {
	var probe struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, err
	}
	switch probe.Type {
	case "sessions":
		var f SessionsFrame
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, err
		}
		return f, nil
	case "watch_ready":
		var f WatchReady
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, err
		}
		return f, nil
	case "watch_error":
		var f WatchError
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, err
		}
		return f, nil
	case "terminal":
		var f TerminalOutput
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, err
		}
		return f, nil
	case "terminal_done":
		var f TerminalDone
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, err
		}
		return f, nil
	case "shell_activity":
		var f ShellActivity
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, err
		}
		return f, nil
	case "ui_notify":
		var f UINotify
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, err
		}
		return f, nil
	case "approval":
		var f ApprovalEvent
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, err
		}
		return f, nil
	}
	return nil, nil
}

// ---------------------------------------------------------------- WebSocket

// Wire 是客户端发往实例的控制帧（*WSConn 实现它；测试里用假的）。
type Wire interface {
	WatchAdd(shellID string) error
	WatchRemove(shellID string) error
	Input(shellID, data string) error
	Resize(shellID string, rows, cols int) error
}

// WSConn 是一条活的 /api/ui/ws 连接：一个读循环把帧解成具体类型送进 Events，
// 一个写循环把 send 队列里的帧写出去（gorilla 只允许一个并发读者和一个并发写者）。
type WSConn struct {
	conn      *websocket.Conn
	out       chan []byte
	events    chan any
	done      chan struct{}
	closeOnce func()
}

// DialWS 连到实例的 /api/ui/ws。实例没有这个路由（--headless 或 no_webui 构建）
// 时返回 ErrNoUIWebSocket；认证失败返回带 401 的 *HTTPError。
func (c *Client) DialWS(ctx context.Context) (*WSConn, error) {
	u, err := url.Parse(c.baseURL)
	if err != nil {
		return nil, err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	default:
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/ui/ws"
	hdr := http.Header{}
	if c.token != "" {
		hdr.Set("Authorization", "Bearer "+c.token)
	}
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, resp, err := d.DialContext(ctx, u.String(), hdr)
	if err != nil {
		if resp != nil {
			switch resp.StatusCode {
			case http.StatusNotFound:
				return nil, ErrNoUIWebSocket
			case http.StatusUnauthorized, http.StatusForbidden:
				return nil, &HTTPError{Status: resp.StatusCode, Body: "authentication required"}
			}
		}
		return nil, err
	}
	return newWSConn(conn), nil
}

func newWSConn(conn *websocket.Conn) *WSConn {
	w := &WSConn{
		conn:   conn,
		out:    make(chan []byte, 256),
		events: make(chan any, 256),
		done:   make(chan struct{}),
	}
	var once sync.Once
	w.closeOnce = func() {
		once.Do(func() {
			close(w.done)
			_ = conn.Close()
		})
	}
	go w.writeLoop()
	go w.readLoop()
	return w
}

// Events 是解好的服务端帧（加上连接断开时的 ConnLost）。
func (w *WSConn) Events() <-chan any { return w.events }

// Close 关闭连接；读循环随之退出。
func (w *WSConn) Close() { w.closeOnce() }

func (w *WSConn) fail(err error) {
	w.closeOnce()
	// 事件队列满时不能把断开事件丢掉：模型靠它把状态改成"已断开"。
	select {
	case w.events <- ConnLost{Err: err}:
	case <-time.After(time.Second):
	}
}

func (w *WSConn) writeLoop() {
	for {
		select {
		case <-w.done:
			return
		case b := <-w.out:
			_ = w.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := w.conn.WriteMessage(websocket.TextMessage, b); err != nil {
				w.fail(err)
				return
			}
		}
	}
}

func (w *WSConn) readLoop() {
	w.conn.SetReadLimit(1 << 20)
	for {
		_, data, err := w.conn.ReadMessage()
		if err != nil {
			w.fail(err)
			return
		}
		frame, derr := decodeFrame(data)
		if derr != nil || frame == nil {
			continue
		}
		select {
		case w.events <- frame:
		case <-w.done:
			return
		}
	}
}

// send 把一帧 JSON 放进写队列。写队列满或连接已断时返回错误而不是无限阻塞。
func (w *WSConn) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	t := time.NewTimer(2 * time.Second)
	defer t.Stop()
	select {
	case <-w.done:
		return errors.New("connection closed")
	case w.out <- b:
		return nil
	case <-t.C:
		return errors.New("send queue full")
	}
}

// WatchAdd 订阅一个 shell 的输出（服务端先回 watch_ready）。
func (w *WSConn) WatchAdd(shellID string) error {
	return w.send(map[string]any{"type": "watch_add", "id": shellID})
}

// WatchRemove 取消订阅一个 shell。
func (w *WSConn) WatchRemove(shellID string) error {
	return w.send(map[string]any{"type": "watch_remove", "id": shellID})
}

// Input 把原始按键字节发给 shell（nl=false：换行由按键字节自己带）。
func (w *WSConn) Input(shellID, data string) error {
	return w.send(map[string]any{"type": "input", "id": shellID, "d": data, "nl": false})
}

// Resize 修改 shell 的 PTY 尺寸（所有观看者共享同一个尺寸）。
func (w *WSConn) Resize(shellID string, rows, cols int) error {
	return w.send(map[string]any{"type": "resize", "id": shellID, "rows": rows, "cols": cols})
}
