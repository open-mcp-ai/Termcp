package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/open-mcp-ai/termcp/internal/approval"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// ---------------------------------------------------------------- 测试替身

// fakeAPI 记录 Model 发出的 REST 调用，并返回预设的结果。
type fakeAPI struct {
	mu sync.Mutex

	sessions  []api.Session
	shells    map[string][]api.Session
	approvals []approval.Request

	// ranges 是 FetchRange/FetchAll 返回的内容：shellID → 整段输出。
	ranges map[string][]byte

	calls []string

	// createSessionErr / deleteShellErr 让测试驱动失败路径。
	createSessionErr error
	deleteShellErr   error
	decideErr        error
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{
		shells: map[string][]api.Session{},
		ranges: map[string][]byte{},
	}
}

func (f *fakeAPI) record(call string) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
}

func (f *fakeAPI) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeAPI) sawCall(prefix string) bool {
	for _, c := range f.recorded() {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (f *fakeAPI) ListSessions(ctx context.Context) ([]api.Session, error) {
	return f.sessions, nil
}

func (f *fakeAPI) ListShells(ctx context.Context, ids []string) (map[string][]api.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]api.Session{}
	for _, id := range ids {
		out[id] = f.shells[id]
	}
	return out, nil
}

func (f *fakeAPI) CreateSession(ctx context.Context, sshConfig, name, command string, rows, cols int) (CreateSessionResult, error) {
	f.record(fmt.Sprintf("create_session %s %s %s", sshConfig, name, command))
	if f.createSessionErr != nil {
		return CreateSessionResult{}, f.createSessionErr
	}
	res := CreateSessionResult{SessionID: "s-new", ShellID: "sh-new", SSHConfig: sshConfig, Index: 1}
	f.mu.Lock()
	f.shells["s-new"] = []api.Session{{ID: "sh-new", Index: 1, Status: api.SessionRunning, Name: name, Command: command}}
	f.mu.Unlock()
	return res, nil
}

func (f *fakeAPI) CreateShell(ctx context.Context, sessionID, command string, rows, cols int) (CreateShellResult, error) {
	f.record(fmt.Sprintf("create_shell %s", sessionID))
	res := CreateShellResult{ShellID: "sh-more", SessionID: sessionID, Index: 9}
	f.mu.Lock()
	f.shells[sessionID] = append(f.shells[sessionID], api.Session{ID: "sh-more", Index: 9, Status: api.SessionRunning})
	f.mu.Unlock()
	return res, nil
}

func (f *fakeAPI) DeleteShell(ctx context.Context, shellID string) error {
	f.record("delete_shell " + shellID)
	return f.deleteShellErr
}

func (f *fakeAPI) TerminateSession(ctx context.Context, sessionID string) error {
	f.record("terminate_session " + sessionID)
	return nil
}

func (f *fakeAPI) DeleteSession(ctx context.Context, sessionID string) error {
	f.record("delete_session " + sessionID)
	return nil
}

func (f *fakeAPI) RenameSession(ctx context.Context, sessionID, name string) error {
	f.record("rename_session " + sessionID + " " + name)
	return nil
}

func (f *fakeAPI) SetApprovalMode(ctx context.Context, sessionID string, enabled bool) error {
	f.record(fmt.Sprintf("approval_mode %s %v", sessionID, enabled))
	return nil
}

func (f *fakeAPI) ListApprovals(ctx context.Context) ([]approval.Request, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]approval.Request(nil), f.approvals...), nil
}

func (f *fakeAPI) DecideApproval(ctx context.Context, id string, approve bool, reason string) error {
	f.record(fmt.Sprintf("decide %s approve=%v reason=%s", id, approve, reason))
	return f.decideErr
}

func (f *fakeAPI) FetchRange(ctx context.Context, shellID string, from, to int64) ([]byte, int64, error) {
	f.record(fmt.Sprintf("fetch_range %s %d %d", shellID, from, to))
	f.mu.Lock()
	data := f.ranges[shellID]
	f.mu.Unlock()
	if from > int64(len(data)) {
		return nil, from, nil
	}
	end := min(to, int64(len(data)))
	return append([]byte(nil), data[from:end]...), end, nil
}

func (f *fakeAPI) FetchAll(ctx context.Context, shellID string, limit int64) ([]byte, error) {
	f.record("fetch_all " + shellID)
	f.mu.Lock()
	data := f.ranges[shellID]
	f.mu.Unlock()
	if int64(len(data)) > limit {
		data = data[:limit]
	}
	return append([]byte(nil), data...), nil
}

// fakeWire 记录 Model 发往 WS 的控制帧。
type fakeWire struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeWire) add(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

func (f *fakeWire) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeWire) saw(prefix string) bool {
	for _, c := range f.recorded() {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (f *fakeWire) WatchAdd(id string) error    { f.add("watch_add " + id); return nil }
func (f *fakeWire) WatchRemove(id string) error { f.add("watch_remove " + id); return nil }
func (f *fakeWire) Input(id, data string) error {
	f.add("input " + id + " " + data)
	return nil
}
func (f *fakeWire) Resize(id string, rows, cols int) error {
	f.add(fmt.Sprintf("resize %s %dx%d", id, rows, cols))
	return nil
}

// ---------------------------------------------------------------- 测试夹具

// newTestModel 是一个已经"连上"并拿到会话/shell 列表的 Model，尺寸 110×32。
func newTestModel(t *testing.T) (*Model, *fakeAPI, *fakeWire) {
	t.Helper()
	rest := newFakeAPI()
	rest.sessions = []api.Session{
		{ID: "s1", Name: "prod", Status: api.SessionRunning},
		{ID: "s2", Name: "lab", Status: api.SessionExited},
	}
	rest.shells = map[string][]api.Session{
		"s1": {
			{ID: "sh1", Index: 1, Name: "pwsh", Status: api.SessionRunning},
			{ID: "sh2", Index: 2, Name: "logs", Status: api.SessionRunning},
		},
		"s2": {{ID: "sh3", Index: 1, Name: "bash", Status: api.SessionExited}},
	}
	wire := &fakeWire{}
	m := newModel(rest, wire, nil, "127.0.0.1:18765")
	m.W, m.H = 110, 32
	m.started = true
	m.sessions = rest.sessions
	m.shells = rest.shells
	t.Cleanup(func() {
		for _, w := range m.wins {
			if w.term != nil {
				w.term.Close()
			}
		}
	})
	return m, rest, wire
}

// feed 把一条消息交给 Update，返回它给出的命令。
func feed(m *Model, msg tea.Msg) tea.Cmd {
	_, cmd := m.Update(msg)
	return cmd
}

// apply 执行一个命令把它产生的消息交给 Update（命令里的 REST 调用在这一步
// 才真正发生，所以"发出去了什么"要在 apply 之后断言）。
func apply(m *Model, cmd tea.Cmd) tea.Cmd {
	return feed(m, runCmd(cmd))
}

// runCmd 执行一个 tea.Cmd 并返回它产生的消息（nil 表示没有消息）。
func runCmd(cmd tea.Cmd) tea.Msg {
	if cmd == nil {
		return nil
	}
	return cmd()
}

func keyMsg(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "f1":
		return tea.KeyMsg{Type: tea.KeyF1}
	case "f2":
		return tea.KeyMsg{Type: tea.KeyF2}
	case "f3":
		return tea.KeyMsg{Type: tea.KeyF3}
	case "f4":
		return tea.KeyMsg{Type: tea.KeyF4}
	case "f5":
		return tea.KeyMsg{Type: tea.KeyF5}
	case "f6":
		return tea.KeyMsg{Type: tea.KeyF6}
	case "f7":
		return tea.KeyMsg{Type: tea.KeyF7}
	case "f8":
		return tea.KeyMsg{Type: tea.KeyF8}
	case "f9":
		return tea.KeyMsg{Type: tea.KeyF9}
	case "f10":
		return tea.KeyMsg{Type: tea.KeyF10}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// openFirstWindow 打开 sh1 的窗口并接上输出流（等价于点击侧栏）。
func openFirstWindow(t *testing.T, m *Model) *win {
	t.Helper()
	w, cmd := m.openShellWindow("s1", "sh1")
	apply(m, cmd)
	return w
}

// ---------------------------------------------------------------- 窗口几何与操作

func TestNewWindowFitsDesktop(t *testing.T) {
	m, _, wire := newTestModel(t)
	d := m.deskRect()
	w, _ := m.openShellWindow("s1", "sh1")
	if w.x < d.x || w.y < d.y || w.x+w.w > d.right() || w.y+w.h > d.bottom() {
		t.Fatalf("window %+v escapes the desktop %+v", w.rectArea(), d)
	}
	if w.content().w < 10 || w.content().h < 3 {
		t.Fatalf("content area %+v is too small to be useful", w.content())
	}
	if !wire.saw("watch_add sh1") {
		t.Errorf("opening a window did not subscribe: %v", wire.recorded())
	}
	if !wire.saw("resize sh1 ") {
		t.Errorf("opening a window did not claim a PTY size: %v", wire.recorded())
	}
	// A second window cascades instead of covering the first exactly.
	w2, _ := m.openShellWindow("s1", "sh2")
	if w2.x == w.x && w2.y == w.y {
		t.Error("the second window landed exactly on top of the first")
	}
}

func TestDragMovesWindowAndClampsToDesktop(t *testing.T) {
	m, _, _ := newTestModel(t)
	w, _ := m.openShellWindow("s1", "sh1")
	d := m.deskRect()

	// 按住标题栏拖动。
	press := tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: w.x + 3, Y: w.titleRow()}
	feed(m, press)
	if m.drag == nil || m.drag.kind != dragMove {
		t.Fatalf("pressing the title bar did not start a move: %+v", m.drag)
	}
	feed(m, tea.MouseMsg{Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft, X: w.x + 30, Y: w.titleRow() + 5})
	feed(m, tea.MouseMsg{Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft, X: w.x + 30, Y: w.titleRow() + 5})
	if m.drag != nil {
		t.Fatal("release did not end the drag")
	}
	// 拖到屏幕外：应被夹回桌面里。
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: w.x + 2, Y: w.titleRow()})
	feed(m, tea.MouseMsg{Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft, X: 0, Y: 0})
	feed(m, tea.MouseMsg{Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft, X: 0, Y: 0})
	if w.x != d.x || w.y != d.y {
		t.Errorf("window at (%d,%d) after dragging to (0,0), want it clamped to (%d,%d)", w.x, w.y, d.x, d.y)
	}
}

func TestResizeCornerAndMinimumSize(t *testing.T) {
	m, _, _ := newTestModel(t)
	w, _ := m.openShellWindow("s1", "sh1")
	startW, startH := w.w, w.h

	// 拖右下角变大。
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: w.x + w.w - 2, Y: w.y + w.h - 2})
	if m.drag == nil || m.drag.kind != dragResize {
		t.Fatalf("pressing the corner did not start a resize: %+v", m.drag)
	}
	feed(m, tea.MouseMsg{Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft, X: w.x + w.w + 8, Y: w.y + w.h + 4})
	feed(m, tea.MouseMsg{Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft, X: w.x + w.w + 8, Y: w.y + w.h + 4})
	if w.w <= startW || w.h <= startH {
		t.Errorf("resize did not grow the window: %dx%d from %dx%d", w.w, w.h, startW, startH)
	}
	if w.term.cols != w.content().w || w.term.rows != w.content().h {
		t.Errorf("terminal is %dx%d, content area is %dx%d", w.term.cols, w.term.rows, w.content().w, w.content().h)
	}

	// 缩到最小尺寸以下：停在最小尺寸。
	m.resizeWindow(w, 2, 2)
	if w.w != minWinW || w.h != minWinH {
		t.Errorf("window shrunk to %dx%d, want the minimum %dx%d", w.w, w.h, minWinW, minWinH)
	}
}

func TestTitlebarButtons(t *testing.T) {
	m, _, wire := newTestModel(t)
	w, _ := m.openShellWindow("s1", "sh1")
	minR, zoomR, closeR := w.btnRects()

	// 最大化 → 铺满桌面；再点一次 → 回到原几何。按钮的位置随窗口几何走，
	// 所以每次点击前重新算一遍命中区域。
	before := w.rectArea()
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: zoomR.x, Y: zoomR.y})
	if !w.zoom || w.rectArea() != m.deskRect() {
		t.Errorf("zoom did not fill the desktop: %+v vs %+v", w.rectArea(), m.deskRect())
	}
	_, zoomR2, _ := w.btnRects()
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: zoomR2.x, Y: zoomR2.y})
	if w.zoom || w.rectArea() != before {
		t.Errorf("unzoom gave %+v, want %+v", w.rectArea(), before)
	}

	// 最小化：窗口从桌面上消失，焦点交给别的可见窗口（这里没有别的窗口）。
	// 最小化之后没有标题栏可点，所以从任务栏把它叫回来。
	minR, _, _ = w.btnRects()
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: minR.x, Y: minR.y})
	if !w.min {
		t.Fatal("minimize button did not minimize")
	}
	if m.winAt(w.x+2, w.y+2) != nil {
		t.Error("a minimized window is still hit-testable")
	}
	chips := m.taskbarChips()
	if len(chips) != 1 {
		t.Fatalf("a minimized window should keep exactly one taskbar chip, got %+v", chips)
	}
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: chips[0].area.x + 1, Y: chips[0].area.y})
	if w.min {
		t.Error("clicking the taskbar chip did not restore the window")
	}

	// 关闭：取消订阅并移除窗口，但 shell 本身不动（没有 DELETE）。
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: closeR.x, Y: closeR.y})
	if len(m.wins) != 0 {
		t.Fatalf("close left %d windows", len(m.wins))
	}
	if !wire.saw("watch_remove sh1") {
		t.Errorf("closing a window did not unsubscribe: %v", wire.recorded())
	}
	for _, c := range wire.recorded() {
		if strings.HasPrefix(c, "delete") {
			t.Errorf("closing a window must not delete the shell: %s", c)
		}
	}
}

func TestFocusCycleAndMinimizedSkipped(t *testing.T) {
	m, _, _ := newTestModel(t)
	w1, _ := m.openShellWindow("s1", "sh1")
	w2, _ := m.openShellWindow("s1", "sh2")
	if m.focused() != w2 {
		t.Fatal("the newest window is not focused")
	}
	feed(m, keyMsg("f6"))
	if m.focused() != w1 {
		t.Error("F6 did not cycle focus to the other window")
	}
	feed(m, keyMsg("f2")) // 最小化 w1
	if !w1.min || m.focused() != w2 {
		t.Errorf("minimizing the focused window should focus the remaining one: focused=%v", m.focused() == w2)
	}
	feed(m, keyMsg("f6"))
	if m.focused() != w2 {
		t.Error("F6 focused a minimized window")
	}
}

func TestSidebarClickOpensShellAndCollapsesSession(t *testing.T) {
	m, _, wire := newTestModel(t)
	rows := m.sidebarRows()
	var sessRow, shellRow *sideRow
	for i := range rows {
		r := &rows[i]
		if r.session && r.sessionID == "s1" {
			sessRow = r
		}
		if !r.session && r.shellID == "sh1" {
			shellRow = r
		}
	}
	if sessRow == nil || shellRow == nil {
		t.Fatalf("sidebar rows missing: %+v", rows)
	}

	// 点 shell 行 → 打开窗口。
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 2, Y: shellRow.area.y})
	if w := m.windowForShell("sh1"); w == nil {
		t.Fatal("clicking a shell row did not open its window")
	}
	if !wire.saw("watch_add sh1") {
		t.Errorf("no subscription was sent: %v", wire.recorded())
	}

	// 点会话行 → 折叠；再点 → 展开。
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 2, Y: sessRow.area.y})
	if !m.collapsed["s1"] {
		t.Error("clicking a session row did not collapse it")
	}
	var shVisible bool
	for _, r := range m.sidebarRows() {
		if r.shellID == "sh1" {
			shVisible = true
		}
	}
	if shVisible {
		t.Error("a collapsed session still lists its shells")
	}
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 2, Y: sessRow.area.y})
	if m.collapsed["s1"] {
		t.Error("clicking the session row again did not expand it")
	}
}

// ---------------------------------------------------------------- 输出流

func TestWatchReadyLoadsHistoryThenAppliesFramesInOrder(t *testing.T) {
	m, rest, _ := newTestModel(t)
	rest.ranges["sh1"] = []byte("OLD> ")
	w, cmd := m.openShellWindow("s1", "sh1")
	if w.loading {
		t.Fatal("a window starts with no history request until watch_ready")
	}

	// watch_ready 说字节从 cursor=5 开始推；之前的是历史，要用 REST 补。
	cmd = feed(m, wsEventMsg{ev: WatchReady{ID: "sh1", Cursor: 5}})
	if !w.loading {
		t.Fatal("watch_ready did not start the history fetch")
	}
	feed(m, runCmd(cmd))
	if got := strings.Join(w.term.VisibleLines(), "\n"); !strings.Contains(got, "OLD>") {
		t.Fatalf("history was not painted into the terminal: %q", got)
	}
	if w.cursor != 5 {
		t.Fatalf("cursor = %d after history, want 5", w.cursor)
	}

	// 顺序到达的两帧。
	feed(m, wsEventMsg{ev: TerminalOutput{ID: "sh1", Data: "echo hi\r\n", Start: 5, End: 14}})
	feed(m, wsEventMsg{ev: TerminalOutput{ID: "sh1", Data: "hi\r\n", Start: 14, End: 18}})
	got := strings.Join(w.term.VisibleLines(), "\n")
	if !strings.Contains(got, "echo hi") || !strings.Contains(got, "hi") {
		t.Fatalf("terminal lines = %q", got)
	}
	if w.cursor != 18 {
		t.Errorf("cursor = %d, want 18", w.cursor)
	}

	// 重叠的重复帧不重复写：只吃 cursor 之后的那部分。
	feed(m, wsEventMsg{ev: TerminalOutput{ID: "sh1", Data: "hi\r\n", Start: 14, End: 18}})
	if w.cursor != 18 {
		t.Errorf("a duplicate frame moved the cursor to %d", w.cursor)
	}
	feed(m, wsEventMsg{ev: TerminalOutput{ID: "sh1", Data: "o\r\n", Start: 17, End: 20}})
	if w.cursor != 20 {
		t.Errorf("cursor = %d after a partial overlap, want 20", w.cursor)
	}
	if lines := strings.Join(w.term.VisibleLines(), "\n"); strings.Count(lines, "echo hi") != 1 {
		t.Errorf("an overlapping frame duplicated output: %q", lines)
	}

	// terminal_done 把窗口标成已退出（只读）。
	feed(m, wsEventMsg{ev: TerminalDone{ID: "sh1", Cursor: 20}})
	if !w.term.Exited() {
		t.Error("terminal_done did not mark the window exited")
	}
}

func TestGapInStreamIsFilledFromREST(t *testing.T) {
	m, rest, _ := newTestModel(t)
	rest.ranges["sh1"] = []byte("0123456789")
	w, _ := m.openShellWindow("s1", "sh1")
	feed(m, runCmd(feed(m, wsEventMsg{ev: WatchReady{ID: "sh1", Cursor: 10}})))
	if w.cursor != 10 {
		t.Fatalf("cursor = %d after history, want 10", w.cursor)
	}

	// 跳过了 [10,14)：窗口发现缺口后向 REST 要那一段，再消费暂存的帧。
	cmd := feed(m, wsEventMsg{ev: TerminalOutput{ID: "sh1", Data: "FOURTEEN", Start: 14, End: 22}})
	if !w.loading {
		t.Fatal("a gap did not trigger a fill request")
	}
	// 请求本身是命令执行时发出的，所以先跑命令再断言它要了哪一段。
	feed(m, runCmd(cmd))
	if !rest.sawCall("fetch_range sh1 10 14") {
		t.Fatalf("fill requested the wrong range: %v", rest.recorded())
	}
	if w.cursor != 22 {
		t.Errorf("cursor = %d after the gap fill, want 22", w.cursor)
	}
	lines := strings.Join(w.term.VisibleLines(), "\n")
	if !strings.Contains(lines, "FOURTEEN") {
		t.Errorf("the frame after the gap was not painted: %q", lines)
	}
}

func TestWatchErrorFallsBackToReadOnly(t *testing.T) {
	m, rest, _ := newTestModel(t)
	rest.ranges["sh3"] = []byte("archived output\r\n")
	w, cmd0 := m.openShellWindow("s2", "sh3") // 已退出的 shell：直接只读拉取
	apply(m, cmd0)
	if !w.readOnly {
		t.Fatal("opening an exited shell should be read-only")
	}
	if !rest.sawCall("fetch_all sh3") {
		t.Errorf("no read-only fetch: %v", rest.recorded())
	}
	if lines := strings.Join(w.term.VisibleLines(), "\n"); !strings.Contains(lines, "archived output") {
		t.Errorf("read-only output missing: %q", lines)
	}

	// 订阅一个活 shell 被服务端拒绝（例如会话刚刚结束）：退化为只读。
	m2, rest2, _ := newTestModel(t)
	rest2.ranges["sh1"] = []byte("still readable\r\n")
	w2, _ := m2.openShellWindow("s1", "sh1")
	cmd := feed(m2, wsEventMsg{ev: WatchError{ID: "sh1", Error: "session not found"}})
	if !w2.readOnly || w2.err == nil {
		t.Fatalf("watch_error did not degrade to read-only: readOnly=%v err=%v", w2.readOnly, w2.err)
	}
	feed(m2, runCmd(cmd))
	if lines := strings.Join(w2.term.VisibleLines(), "\n"); !strings.Contains(lines, "still readable") {
		t.Errorf("read-only fallback painted nothing: %q", lines)
	}
}

func TestKeyForwardedToTerminalAsInputFrame(t *testing.T) {
	m, _, wire := newTestModel(t)
	m.openShellWindow("s1", "sh1")
	feed(m, runCmd(feed(m, wsEventMsg{ev: WatchReady{ID: "sh1", Cursor: 0}})))

	feed(m, keyMsg("l"))
	feed(m, keyMsg("s"))
	feed(m, keyMsg("enter"))

	// 输入经模拟器编码后由输入泵发回服务端，是异步的：轮询到状态为止。
	// 每一次按键是一个 input 帧（模拟器按一次读一段的方式产出），所以断言
	// 的是"这些字节都到了"，而不是"它们合并成了一帧"。
	typed := func() string {
		var b strings.Builder
		for _, c := range wire.recorded() {
			if rest, ok := strings.CutPrefix(c, "input sh1 "); ok {
				b.WriteString(rest)
			}
		}
		return b.String()
	}
	deadline := time.Now().Add(5 * time.Second)
	for typed() != "ls\r" {
		if time.Now().After(deadline) {
			t.Fatalf("typed keys never became input frames: %v", wire.recorded())
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 只读窗口不接受输入。
	feed(m, wsEventMsg{ev: TerminalDone{ID: "sh1", Cursor: 0}})
	before := len(wire.recorded())
	feed(m, keyMsg("x"))
	time.Sleep(30 * time.Millisecond)
	if after := wire.recorded(); len(after) != before {
		t.Errorf("an exited window forwarded input: %v", after[before:])
	}
}

func TestScrollWheelWalksBackAndCtrlEndReturns(t *testing.T) {
	m, _, _ := newTestModel(t)
	w, _ := m.openShellWindow("s1", "sh1")
	var sb strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&sb, "line %02d\r\n", i)
	}
	feed(m, runCmd(feed(m, wsEventMsg{ev: WatchReady{ID: "sh1", Cursor: 0}})))
	feed(m, wsEventMsg{ev: TerminalOutput{ID: "sh1", Data: sb.String(), Start: 0, End: int64(sb.Len())}})

	ct := w.content()
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp, X: ct.x + 2, Y: ct.y + 2})
	if w.term.ScrollOffset() == 0 {
		t.Fatal("the wheel did not scroll back")
	}
	feed(m, keyMsg("ctrl+end"))
	if w.term.ScrollOffset() != 0 {
		t.Errorf("Ctrl+End left the scroll offset at %d", w.term.ScrollOffset())
	}
}

// ---------------------------------------------------------------- 会话/shell 管理

func TestF3CreatesShellInFocusedSession(t *testing.T) {
	m, rest, _ := newTestModel(t)
	m.openShellWindow("s1", "sh1")
	cmd := feed(m, keyMsg("f3"))
	if cmd == nil {
		t.Fatal("F3 with a focused window did nothing")
	}
	apply(m, cmd)
	if !rest.sawCall("create_shell s1") {
		t.Fatalf("F3 created the shell somewhere else: %v", rest.recorded())
	}
	if m.windowForShell("sh-more") == nil {
		t.Error("the new shell did not open a window")
	}
}

func TestF3WithoutWindowOpensNewSessionDialog(t *testing.T) {
	m, _, _ := newTestModel(t)
	feed(m, keyMsg("f3"))
	if m.dialog == nil || m.dialog.kind != dlgNewSession {
		t.Fatalf("F3 with no window should open the new-session dialog: %+v", m.dialog)
	}
}

func TestNewSessionDialogCreatesAndOpensWindow(t *testing.T) {
	m, rest, _ := newTestModel(t)
	feed(m, keyMsg("f5"))
	if m.dialog == nil || m.dialog.kind != dlgNewSession {
		t.Fatal("F5 did not open the new-session dialog")
	}
	if got := m.dialog.fields[0]; got != "internal" {
		t.Errorf("ssh config field = %q, want the built-in profile name", got)
	}

	// Tab 到会话名，输入名字，再 Tab 到命令，输入命令。
	feed(m, keyMsg("tab"))
	for _, r := range "demo" {
		feed(m, keyMsg(string(r)))
	}
	feed(m, keyMsg("tab"))
	for _, r := range "cmd.exe" {
		feed(m, keyMsg(string(r)))
	}
	cmd := feed(m, keyMsg("enter"))
	if m.dialog != nil {
		t.Fatal("Enter did not close the dialog")
	}
	apply(m, cmd)
	if !rest.sawCall("create_session internal demo cmd.exe") {
		t.Fatalf("CreateSession got the wrong arguments: %v", rest.recorded())
	}
	if m.windowForShell("sh-new") == nil {
		t.Error("the new session's shell did not open a window")
	}
}

func TestNewSessionDialogErrorBecomesToast(t *testing.T) {
	m, rest, _ := newTestModel(t)
	rest.createSessionErr = errors.New("connection refused")
	feed(m, keyMsg("f5"))
	feed(m, runCmd(feed(m, keyMsg("enter"))))
	found := false
	for _, tst := range m.toasts {
		if tst.level == "error" && strings.Contains(tst.message, "connection refused") {
			found = true
		}
	}
	if !found {
		t.Fatalf("a failed create produced no error toast: %+v", m.toasts)
	}
}

func TestCtrlWAsksThenDeletesShell(t *testing.T) {
	m, rest, wire := newTestModel(t)
	m.openShellWindow("s1", "sh1")
	feed(m, keyMsg("ctrl+w"))
	if m.dialog == nil || m.dialog.kind != dlgConfirmDeleteShell {
		t.Fatalf("Ctrl+W did not ask for confirmation: %+v", m.dialog)
	}
	// Esc 取消：不发任何写请求。
	feed(m, keyMsg("esc"))
	if rest.sawCall("delete_shell") {
		t.Fatal("cancelling the dialog still deleted the shell")
	}
	if m.windowForShell("sh1") == nil {
		t.Fatal("cancelling closed the window")
	}

	feed(m, keyMsg("ctrl+w"))
	cmd := feed(m, keyMsg("enter"))
	apply(m, cmd)
	if !rest.sawCall("delete_shell sh1") {
		t.Fatalf("confirming did not delete the shell: %v", rest.recorded())
	}
	if m.windowForShell("sh1") != nil {
		t.Error("the deleted shell's window is still open")
	}
	if !wire.saw("watch_remove sh1") {
		t.Errorf("deleting a shell should drop its subscription: %v", wire.recorded())
	}
}

func TestRenameAndTerminateDialogs(t *testing.T) {
	m, rest, _ := newTestModel(t)
	m.openShellWindow("s1", "sh1")

	feed(m, keyMsg("f9"))
	if m.dialog == nil || m.dialog.kind != dlgRenameSession {
		t.Fatal("F9 did not open the rename dialog")
	}
	// 预填当前名字，先清掉再输入新名字。
	feed(m, keyMsg("ctrl+u"))
	for _, r := range "renamed" {
		feed(m, keyMsg(string(r)))
	}
	apply(m, feed(m, keyMsg("enter")))
	if !rest.sawCall("rename_session s1 renamed") {
		t.Fatalf("rename did not reach the API: %v", rest.recorded())
	}

	feed(m, keyMsg("f10"))
	if m.dialog == nil || m.dialog.kind != dlgConfirmTerminateSession {
		t.Fatal("F10 did not open the terminate confirmation")
	}
	apply(m, feed(m, keyMsg("enter")))
	if !rest.sawCall("terminate_session s1") {
		t.Fatalf("terminate did not reach the API: %v", rest.recorded())
	}
}

// ---------------------------------------------------------------- 审批

func TestApprovalOverlayListsAndDecides(t *testing.T) {
	m, rest, _ := newTestModel(t)
	rest.approvals = []approval.Request{
		{ID: "ap1", SessionID: "s1", ShellID: "sh1", Source: "mcp", Summary: "echo hi", State: approval.Pending, Need: 1},
		{ID: "ap2", SessionID: "s1", ShellID: "sh2", Source: "rest", Summary: "ls -la", State: approval.Pending, Need: 1},
	}
	// 一帧 approval 事件把请求带进来。
	feed(m, wsEventMsg{ev: ApprovalEvent{
		Title: "Approval requested", Message: "echo hi", Level: "warn",
		Request: rest.approvals[0],
	}})
	feed(m, wsEventMsg{ev: ApprovalEvent{
		Title: "Approval requested", Message: "ls -la", Level: "warn",
		Request: rest.approvals[1],
	}})
	if len(m.approvals) != 2 {
		t.Fatalf("approval events did not fill the queue: %+v", m.approvals)
	}

	feed(m, keyMsg("f8"))
	if !m.showApprovals {
		t.Fatal("F8 did not open the approval overlay")
	}
	feed(m, keyMsg("down"))
	if m.approvalSel != 1 {
		t.Errorf("approvalSel = %d after down, want 1", m.approvalSel)
	}
	cmd := feed(m, keyMsg("enter"))
	apply(m, cmd)
	if !rest.sawCall("decide ap2 approve=true") {
		t.Fatalf("Enter did not approve the selected request: %v", rest.recorded())
	}

	// 结果事件（已批准）把请求移出队列。
	feed(m, wsEventMsg{ev: ApprovalEvent{
		Title: "Approval approved", Message: "ls -la", Level: "info", DurationSeconds: 8,
		Request: approval.Request{ID: "ap2", State: approval.Approved},
	}})
	if len(m.approvals) != 1 || m.approvals[0].ID != "ap1" {
		t.Fatalf("a decided request stayed in the queue: %+v", m.approvals)
	}

	// r 拒绝。
	apply(m, feed(m, keyMsg("r")))
	if !rest.sawCall("decide ap1 approve=false") {
		t.Fatalf("r did not reject: %v", rest.recorded())
	}
	feed(m, keyMsg("esc"))
	if m.showApprovals {
		t.Error("Esc did not close the approval overlay")
	}
}

func TestApprovalToastIsReplacedByOutcome(t *testing.T) {
	m, _, _ := newTestModel(t)
	req := approval.Request{ID: "ap1", SessionID: "s1", ShellID: "sh1", Summary: "echo hi", State: approval.Pending, Need: 1}
	feed(m, wsEventMsg{ev: ApprovalEvent{Title: "Approval requested", Message: "echo hi", Level: "warn", Request: req}})
	if len(m.toasts) != 1 || !m.toasts[0].until.IsZero() {
		t.Fatalf("a pending approval should leave one sticky toast: %+v", m.toasts)
	}
	req.State = approval.Approved
	feed(m, wsEventMsg{ev: ApprovalEvent{Title: "Approval approved", Message: "echo hi", Level: "info", DurationSeconds: 8, Request: req}})
	if len(m.toasts) != 1 {
		t.Fatalf("the outcome toast replaced the pending one? toasts = %+v", m.toasts)
	}
	if m.toasts[0].until.IsZero() {
		t.Error("the outcome toast should expire on its own")
	}
	if len(m.approvals) != 0 {
		t.Errorf("the approved request is still pending: %+v", m.approvals)
	}
}

// ---------------------------------------------------------------- 活动与通知

func TestActivityMarkerShowsSourceAndClearsOnExpiry(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.openShellWindow("s1", "sh1")
	feed(m, wsEventMsg{ev: ShellActivity{ShellID: "sh1", Src: "ai", Submit: false}})
	a, ok := m.activityFor("sh1")
	if !ok || a.src != "ai" || a.submit {
		t.Fatalf("activity = %+v ok=%v, want ai typing", a, ok)
	}
	view := stripANSI(m.View())
	if !strings.Contains(view, "AI 输入中") {
		t.Errorf("the window title does not show the AI activity:\n%s", view)
	}
	if !strings.Contains(view, "AI…") {
		t.Errorf("the sidebar does not show the compact activity mark:\n%s", view)
	}

	// 提交后标记变成"已提交"。
	feed(m, wsEventMsg{ev: ShellActivity{ShellID: "sh1", Src: "ai", Submit: true}})
	if view := stripANSI(m.View()); !strings.Contains(view, "AI 已提交") {
		t.Errorf("a submit did not change the marker:\n%s", view)
	}

	// 过期后标记消失（时间由 expire 推进，不靠 sleep）。
	m.activity["sh1"] = activity{src: "ai", at: time.Now().Add(-activityTTL - time.Second)}
	m.expire(time.Now())
	if _, ok := m.activityFor("sh1"); ok {
		t.Error("a stale activity marker did not expire")
	}
}

func TestUINotifyBecomesToastAndExpires(t *testing.T) {
	m, _, _ := newTestModel(t)
	feed(m, wsEventMsg{ev: UINotify{Title: "构建完成", Message: "全部通过", Level: "info", DurationSeconds: 3}})
	if len(m.toasts) != 1 || m.toasts[0].title != "构建完成" {
		t.Fatalf("ui_notify did not become a toast: %+v", m.toasts)
	}
	if view := stripANSI(m.View()); !strings.Contains(view, "构建完成") || !strings.Contains(view, "全部通过") {
		t.Errorf("the toast is not on screen:\n%s", view)
	}
	// 过期后消失。
	m.expire(time.Now().Add(10 * time.Second))
	if len(m.toasts) != 0 {
		t.Errorf("an expired toast stayed: %+v", m.toasts)
	}

	// 没有时长的通知是常驻的，直到 Esc 清掉。
	feed(m, wsEventMsg{ev: UINotify{Title: "常驻", Message: "等待处理", Level: "warn"}})
	m.expire(time.Now().Add(time.Hour))
	if len(m.toasts) != 1 {
		t.Fatalf("a sticky toast expired on its own: %+v", m.toasts)
	}
	feed(m, keyMsg("esc"))
	if len(m.toasts) != 0 {
		t.Errorf("Esc did not clear the toasts: %+v", m.toasts)
	}
}

func TestConnLostMarksDisconnected(t *testing.T) {
	m, _, _ := newTestModel(t)
	feed(m, wsEventMsg{ev: ConnLost{Err: errors.New("broken pipe")}})
	if m.connected {
		t.Error("ConnLost did not mark the connection down")
	}
	view := stripANSI(m.View())
	if !strings.Contains(view, "已断开") {
		t.Errorf("the taskbar does not say the connection is gone:\n%s", view)
	}
	// 新的一帧 sessions 把它恢复。
	feed(m, wsEventMsg{ev: SessionsFrame{Sessions: m.sessions}})
	if !m.connected {
		t.Error("a sessions frame did not restore the connected state")
	}
}

func TestHelpAndSidebarToggles(t *testing.T) {
	m, _, _ := newTestModel(t)
	feed(m, keyMsg("f1"))
	if !m.showHelp {
		t.Fatal("F1 did not open help")
	}
	view := stripANSI(m.View())
	if !strings.Contains(view, "快捷键") || !strings.Contains(view, "Ctrl+Q") {
		t.Errorf("help does not list the keys:\n%s", view)
	}
	feed(m, keyMsg("esc"))
	if m.showHelp {
		t.Error("Esc did not close help")
	}

	if m.sidebarW() == 0 {
		t.Fatal("the sidebar should be open by default")
	}
	feed(m, keyMsg("f7"))
	if m.sidebarW() != 0 {
		t.Error("F7 did not collapse the sidebar")
	}
	feed(m, keyMsg("f7"))
	if m.sidebarW() == 0 {
		t.Error("F7 did not reopen the sidebar")
	}
}

func TestToggleSidebarKeepsWindowsOnTheDesktop(t *testing.T) {
	m, _, _ := newTestModel(t)
	w, _ := m.openShellWindow("s1", "sh1")
	// 把窗口推到桌面最左边（贴着侧栏）。
	m.moveWindow(w, -1000, -1000)
	feed(m, keyMsg("f7")) // 收起侧栏：桌面变宽，窗口不动也合法
	if w.x < 0 {
		t.Fatalf("window x = %d", w.x)
	}
	feed(m, keyMsg("f7")) // 展开侧栏：桌面左边界回来了，窗口必须被夹回来
	if d := m.deskRect(); w.x < d.x {
		t.Errorf("window x = %d, desktop starts at %d", w.x, d.x)
	}
}

func TestMouseWheelOverAltScreenGoesToTheProgram(t *testing.T) {
	m, _, wire := newTestModel(t)
	w, _ := m.openShellWindow("s1", "sh1")
	feed(m, runCmd(feed(m, wsEventMsg{ev: WatchReady{ID: "sh1", Cursor: 0}})))
	// 程序进入备用屏幕并开启鼠标上报。
	feed(m, wsEventMsg{ev: TerminalOutput{ID: "sh1", Data: "\x1b[?1049h\x1b[?1000h\x1b[?1006h", Start: 0, End: 20}})
	if !w.term.AltScreen() || !w.term.MouseEnabled() {
		t.Fatalf("alt screen=%v mouse=%v, want both on", w.term.AltScreen(), w.term.MouseEnabled())
	}
	ct := w.content()
	feed(m, tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown, X: ct.x + 1, Y: ct.y + 1})
	deadline := time.Now().Add(5 * time.Second)
	for !wire.saw("input sh1 ") {
		if time.Now().After(deadline) {
			t.Fatalf("the wheel never reached the program: %v", wire.recorded())
		}
		time.Sleep(5 * time.Millisecond)
	}
}
