package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/open-mcp-ai/termcp/internal/approval"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// ---------------------------------------------------------------- 基本几何

type rect struct{ x, y, w, h int }

func (r rect) contains(x, y int) bool {
	return x >= r.x && y >= r.y && x < r.x+r.w && y < r.y+r.h
}

func (r rect) empty() bool { return r.w <= 0 || r.h <= 0 }

func (r rect) right() int  { return r.x + r.w }
func (r rect) bottom() int { return r.y + r.h }

// ---------------------------------------------------------------- 窗口

// win 是桌面上的一扇窗口，对应服务端某个会话里的一个 shell 通道。
//
// 关窗（✕ / F4）只是取消订阅并丢掉本地模拟器：shell 继续在服务端运行，
// 会话和 AI 的 MCP 输入都不受影响，之后可以从侧栏重新打开它。
type win struct {
	id        int
	sessionID string
	shellID   string

	x, y int
	w, h int

	min   bool // 最小化
	zoom  bool // 最大化
	saved rect // 最大化之前的几何

	term *Terminal

	// 输出流状态：cursor 是本地模拟器已经吃到的下一个绝对字节偏移，
	// buffered 是等历史补齐或缺口补齐时暂存的帧。
	cursor     int64
	loading    bool
	readOnly   bool
	done       bool  // 收到 terminal_done：不会再有新帧
	doneCursor int64 // 结束时日志的总字节数
	buffered   []chunk
	err        error
}

type chunk struct {
	start, end int64
	data       []byte
}

func (w *win) rectArea() rect { return rect{w.x, w.y, w.w, w.h} }

// content 返回终端内容区（去掉边框与标题栏）。
func (w *win) content() rect {
	return rect{w.x + 1, w.y + 2, w.w - 2, w.h - 3}
}

// titleRow 是标题栏所在的行。
func (w *win) titleRow() int { return w.y + 1 }

// btnRects 返回标题栏三个按钮的命中区域（─ 最小化 / ▢ 最大化 / ✕ 关闭）。
func (w *win) btnRects() (minR, zoomR, closeR rect) {
	right := w.x + w.w - 2
	return rect{right - 8, w.y + 1, 3, 1},
		rect{right - 5, w.y + 1, 3, 1},
		rect{right - 2, w.y + 1, 3, 1}
}

func (w *win) exited() bool { return w.term != nil && w.term.Exited() }

// ---------------------------------------------------------------- 消息

type (
	// wsEventMsg 是 WS 读循环解出来的一帧。
	wsEventMsg struct{ ev any }
	// blinkMsg 是光标闪烁与提示过期的节拍。
	blinkMsg struct{ t time.Time }

	sessionsMsg struct {
		sessions    []api.Session
		connections []Connection
	}
	shellsMsg struct {
		bySession map[string][]api.Session
		err       error
	}
	approvalsMsg struct {
		reqs []approval.Request
		err  error
	}
	// rangeMsg 是一次历史/缺口补齐的结果：data 覆盖 [from, reached)。
	rangeMsg struct {
		shellID  string
		from     int64
		reached  int64
		data     []byte
		readOnly bool
		err      error
	}
	createdSessionMsg struct {
		res CreateSessionResult
		err error
	}
	createdShellMsg struct {
		res CreateShellResult
		err error
	}
	// langSavedMsg reports the outcome of writing the language preference.
	langSavedMsg struct{ err error }
	// opDoneMsg 是一次会话/shell/审批写操作的结果。
	opDoneMsg struct {
		op        opKind
		err       error
		sessionID string
		shellID   string
		text      string
		approve   bool
	}
)

type opKind int

const (
	opDeleteShell opKind = iota + 1
	opTerminateSession
	opDeleteSession
	opRenameSession
	opApprovalMode
	opDecideApproval
)

// titleKey is the catalog key naming the operation.
func (op opKind) titleKey() string {
	switch op {
	case opDeleteShell:
		return "tui.op.deleteShell"
	case opTerminateSession:
		return "tui.op.terminateSession"
	case opDeleteSession:
		return "tui.op.deleteSession"
	case opRenameSession:
		return "tui.op.renameSession"
	case opApprovalMode:
		return "tui.op.approvalMode"
	case opDecideApproval:
		return "tui.op.decideApproval"
	}
	return "tui.op.generic"
}

// ---------------------------------------------------------------- API / Wire

// API 是 Model 需要的 REST 面（*Client 实现它；测试里用假的）。
type API interface {
	ListSessions(ctx context.Context) ([]api.Session, error)
	ListShells(ctx context.Context, sessionIDs []string) (map[string][]api.Session, error)
	CreateSession(ctx context.Context, sshConfig, name, command string, rows, cols int) (CreateSessionResult, error)
	CreateShell(ctx context.Context, sessionID, command string, rows, cols int) (CreateShellResult, error)
	DeleteShell(ctx context.Context, shellID string) error
	TerminateSession(ctx context.Context, sessionID string) error
	DeleteSession(ctx context.Context, sessionID string) error
	RenameSession(ctx context.Context, sessionID, name string) error
	SetApprovalMode(ctx context.Context, sessionID string, enabled bool) error
	ListApprovals(ctx context.Context) ([]approval.Request, error)
	DecideApproval(ctx context.Context, id string, approve bool, reason string) error
	FetchRange(ctx context.Context, shellID string, from, to int64) ([]byte, int64, error)
	FetchAll(ctx context.Context, shellID string, limit int64) ([]byte, error)
}

// Wire 是 Model 需要的 WS 面（*WSConn 实现它；测试里用假的）。
// 与 client.go 里的 Wire 同形，这里单独声明是为了让 Model 的依赖一眼可见。
type wireConn interface {
	WatchAdd(shellID string) error
	WatchRemove(shellID string) error
	Input(shellID, data string) error
	Resize(shellID string, rows, cols int) error
}

// ---------------------------------------------------------------- 模型

const (
	minWinW = 24
	minWinH = 6

	blinkInterval = 530 * time.Millisecond

	// historyCap 是打开一个窗口时最多回填的历史字节数（超出只取末尾）。
	historyCap = 8 << 20
	// readOnlyCap 是只读查看已退出通道时最多拉取的字节数。
	readOnlyCap = 4 << 20

	activityTTL = 6 * time.Second
	toastTTL    = 6 * time.Second
	errorTTL    = 10 * time.Second
	maxToasts   = 4

	defaultRows = 24
	defaultCols = 80

	sidebarMinW = 18
	sidebarMaxW = 30
)

type dragState struct {
	kind int // dragMove / dragResize / dragForward
	id   int
	offX int
	offY int
}

const (
	dragMove = iota + 1
	dragResize
	dragForward
)

// activity 是某个 shell 最近一次收到输入的活动记录（来自 shell_activity 帧）。
type activity struct {
	src    string // "ai" = 代理，其他 = 人
	submit bool
	at     time.Time
}

// toast 是右上角的一条通知。until 为零值表示一直留到被关掉。
type toast struct {
	id      int
	key     string
	title   string
	message string
	level   string
	until   time.Time
}

type dialogKind int

const (
	dlgNewSession dialogKind = iota + 1
	dlgRenameSession
	dlgConfirmDeleteShell
	dlgConfirmTerminateSession
	dlgConfirmDeleteSession
)

// dialog 是模态对话框：输入型（fields 非空）或确认型。
type dialog struct {
	kind      dialogKind
	title     string
	prompt    []string
	labels    []string
	fields    []string
	focus     int
	sessionID string
	shellID   string
}

// sideRow 是侧栏里的一行（渲染与鼠标命中共用）。
type sideRow struct {
	session   bool
	last      bool // 是所在会话的最后一个 shell
	sessionID string
	shellID   string
	area      rect
}

// Model 是 termcp tui 的状态：桌面上的窗口、侧栏的会话/shell 列表、审批队列、
// 通知与对话框。它不碰网络——REST 调用都作为 tea.Cmd 异步发出，WS 帧由
// events 通道送进 Update。
type Model struct {
	W, H int

	api      API
	wire     wireConn
	events   <-chan any
	endpoint string // 任务栏上显示的 host:port

	wins      []*win // 自底向上排列，末尾是焦点窗口
	nextWinID int

	sessions    []api.Session
	shells      map[string][]api.Session
	connections []Connection

	approvals     []approval.Request // 待审批的请求
	showApprovals bool
	approvalSel   int

	toasts      []toast
	nextToastID int

	activity map[string]activity

	sidebar   bool
	collapsed map[string]bool

	showHelp bool
	dialog   *dialog

	connected bool
	connErr   error

	drag           *dragState
	mouseX, mouseY int
	blink          bool

	started bool // 已收到第一次 WindowSizeMsg
	loaded  bool // 已用第一批 shell 列表自动开过窗

	// langChoice is the stored choice (auto/en/zh-Hans/zh-Hant); lang is the
	// concrete catalog it resolves to. dataDir is where F12 remembers the
	// choice (empty = do not persist).
	langChoice string
	lang       string
	dataDir    string
}

func newModel(rest API, wire wireConn, events <-chan any, endpoint, langChoice string) *Model {
	choice := normalizeLangChoice(langChoice)
	if choice == "" {
		choice = LangAuto
	}
	return &Model{
		api:        rest,
		wire:       wire,
		events:     events,
		endpoint:   endpoint,
		shells:     map[string][]api.Session{},
		activity:   map[string]activity{},
		collapsed:  map[string]bool{},
		sidebar:    true,
		connected:  true,
		blink:      true,
		nextWinID:  1,
		mouseX:     -1,
		mouseY:     -1,
		langChoice: choice,
		lang:       resolveLang(choice),
	}
}

// T looks key up in the client's catalog for the resolved language.
func (m *Model) T(key string, params map[string]string) string {
	return T(m.lang, key, params)
}

// TCount is T with singular/plural key selection.
func (m *Model) TCount(oneKey, otherKey string, count int, params map[string]string) string {
	return TCount(m.lang, oneKey, otherKey, count, params)
}

// Init 启动事件等待、闪烁节拍和第一次审批列表读取。
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{blinkTick(), m.fetchApprovalsCmd()}
	if m.events != nil {
		cmds = append(cmds, waitEvent(m.events))
	}
	return tea.Batch(cmds...)
}

func blinkTick() tea.Cmd {
	return tea.Tick(blinkInterval, func(t time.Time) tea.Msg { return blinkMsg{t} })
}

// waitEvent 从 WS 事件通道取一帧，转成 tea.Msg。
func waitEvent(ch <-chan any) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return wsEventMsg{ev: ConnLost{Err: errors.New("event stream closed")}}
		}
		return wsEventMsg{ev: ev}
	}
}

// Update 处理所有消息。
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) { //nolint:cyclops
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		first := m.W == 0
		m.W, m.H = msg.Width, msg.Height
		m.clampAll()
		if first && !m.started {
			m.started = true
		}
		return m, nil

	case wsEventMsg:
		cmd := m.handleEvent(msg.ev)
		if m.events == nil {
			return m, cmd
		}
		return m, tea.Batch(cmd, waitEvent(m.events))

	case blinkMsg:
		m.blink = !m.blink
		m.expire(msg.t)
		return m, blinkTick()

	case tea.KeyMsg:
		return m, m.handleKey(msg)

	case tea.MouseMsg:
		return m, m.handleMouse(tea.MouseEvent(msg))

	case sessionsMsg:
		m.sessions = msg.sessions
		m.connections = msg.connections
		return m, m.refreshShellsCmd()

	case shellsMsg:
		if msg.err != nil {
			return m, nil
		}
		m.shells = msg.bySession
		if !m.loaded && m.started {
			m.loaded = true
			m.autoOpen()
		}
		return m, nil

	case approvalsMsg:
		if msg.err != nil {
			return m, nil
		}
		m.approvals = msg.reqs
		if n := len(m.approvals); m.approvalSel >= n {
			m.approvalSel = max(0, n-1)
		}
		return m, nil

	case rangeMsg:
		return m, m.applyRange(msg)

	case createdSessionMsg:
		if msg.err != nil {
			m.toastError(m.T("tui.toast.newSessionFailed", nil), msg.err.Error())
			return m, nil
		}
		_, cmd := m.openShellWindow(msg.res.SessionID, msg.res.ShellID)
		m.toastInfo(m.T("tui.toast.sessionCreated", nil), msg.res.SessionID)
		return m, tea.Batch(cmd, m.refreshShellsCmd())

	case createdShellMsg:
		if msg.err != nil {
			m.toastError(m.T("tui.toast.newShellFailed", nil), msg.err.Error())
			return m, nil
		}
		_, cmd := m.openShellWindow(msg.res.SessionID, msg.res.ShellID)
		return m, cmd

	case langSavedMsg:
		if msg.err != nil {
			m.toastError(m.T("tui.lang.saveFailed", nil), msg.err.Error())
		}
		return m, nil

	case opDoneMsg:
		return m, m.applyOpDone(msg)
	}
	return m, nil
}

// ---------------------------------------------------------------- 事件

// handleEvent 处理一帧服务端事件。
func (m *Model) handleEvent(ev any) tea.Cmd {
	switch ev := ev.(type) {
	case SessionsFrame:
		m.connected = true
		m.connErr = nil
		m.sessions = ev.Sessions
		m.connections = ev.Connections
		ids := make([]string, 0, len(ev.Sessions))
		for _, s := range ev.Sessions {
			ids = append(ids, s.ID)
		}
		return m.fetchShellsCmd(ids)

	case WatchReady:
		w := m.windowForShell(ev.ID)
		if w == nil {
			// 窗口在订阅发出后就被关了：别留下服务端的孤儿订阅。
			m.watchRemove(ev.ID)
			return nil
		}
		w.loading = true
		from := ev.Cursor - historyCap
		if from < 0 {
			from = 0
		}
		return m.fetchRangeCmd(ev.ID, from, ev.Cursor)

	case WatchError:
		w := m.windowForShell(ev.ID)
		if w == nil {
			return nil
		}
		// 订阅被拒（例如会话已经结束，只剩归档记录）：退化为只读地拉取已有输出。
		w.readOnly = true
		w.loading = true
		w.err = errors.New(ev.Error)
		return m.fetchAllCmd(ev.ID)

	case TerminalOutput:
		w := m.windowForShell(ev.ID)
		if w == nil {
			return nil
		}
		w.buffered = append(w.buffered, chunk{start: ev.Start, end: ev.End, data: []byte(ev.Data)})
		return m.drain(w)

	case TerminalDone:
		w := m.windowForShell(ev.ID)
		if w == nil {
			return nil
		}
		w.done = true
		w.doneCursor = ev.Cursor
		if w.doneCursor > w.cursor && !w.loading {
			w.loading = true
			return m.fetchRangeCmd(ev.ID, w.cursor, w.doneCursor)
		}
		return m.drain(w)

	case ShellActivity:
		m.activity[ev.ShellID] = activity{src: ev.Src, submit: ev.Submit, at: time.Now()}
		return nil

	case UINotify:
		level := ev.Level
		if level == "" {
			level = "info"
		}
		m.addToast(toast{
			title:   ev.Title,
			message: ev.Message,
			level:   level,
			until:   toastUntil(ev.DurationSeconds),
		})
		return nil

	case ApprovalEvent:
		return m.applyApprovalEvent(ev)

	case ConnLost:
		m.connected = false
		m.connErr = ev.Err
		m.toastError(m.T("tui.toast.disconnected.title", nil), m.T("tui.toast.disconnected.body", nil))
		return nil
	}
	return nil
}

// applyRange 应用一次历史/缺口补齐的结果，然后继续消费暂存的帧。
func (m *Model) applyRange(msg rangeMsg) tea.Cmd {
	w := m.windowForShell(msg.shellID)
	if w == nil {
		return nil
	}
	if msg.err != nil {
		if w.err == nil {
			w.err = msg.err
		}
		m.skipGap(w)
	} else {
		if len(msg.data) > 0 && w.term != nil {
			w.term.Write(msg.data)
		}
		if msg.reached > w.cursor {
			w.cursor = msg.reached
		}
		// 服务端没有给出任何新字节（日志被裁剪等）：跳过缺口，别反复要同一段。
		if msg.reached <= msg.from {
			m.skipGap(w)
		}
	}
	w.loading = false
	cmd := m.drain(w)
	if msg.readOnly && w.term != nil {
		w.term.markExited(m.T("tui.term.exited", nil))
	}
	return cmd
}

// skipGap 把 cursor 挪到下一帧的起点，放弃补不回来的那段字节。
func (m *Model) skipGap(w *win) {
	if len(w.buffered) > 0 && w.buffered[0].start > w.cursor {
		w.cursor = w.buffered[0].start
	}
}

// drain 把暂存的输出帧按绝对偏移顺序喂给模拟器；遇到缺口就向服务端补取。
func (m *Model) drain(w *win) tea.Cmd {
	if w.loading {
		return nil
	}
	for len(w.buffered) > 0 {
		c := w.buffered[0]
		if c.end <= w.cursor {
			w.buffered = w.buffered[1:]
			continue
		}
		if c.start > w.cursor {
			w.loading = true
			return m.fetchRangeCmd(w.shellID, w.cursor, c.start)
		}
		data := c.data
		if c.start < w.cursor {
			data = data[w.cursor-c.start:]
		}
		if w.term != nil {
			w.term.Write(data)
		}
		w.cursor = c.end
		w.buffered = w.buffered[1:]
	}
	if w.done && w.cursor >= w.doneCursor && w.term != nil && !w.term.Exited() {
		w.term.markExited(m.T("tui.term.exited", nil))
	}
	return nil
}

func (m *Model) applyApprovalEvent(ev ApprovalEvent) tea.Cmd {
	req := ev.Request
	level := ev.Level
	if level == "" {
		level = "info"
	}
	if req.State == approval.Pending {
		replaced := false
		for i, r := range m.approvals {
			if r.ID == req.ID {
				m.approvals[i] = req
				replaced = true
				break
			}
		}
		if !replaced {
			m.approvals = append(m.approvals, req)
		}
	} else {
		for i, r := range m.approvals {
			if r.ID == req.ID {
				m.approvals = append(m.approvals[:i], m.approvals[i+1:]...)
				break
			}
		}
		if n := len(m.approvals); m.approvalSel >= n {
			m.approvalSel = max(0, n-1)
		}
	}
	// 同一个请求的提示用同一个 key 覆盖：待审批的是常驻提示，出结果后换成会过期的。
	m.addToast(toast{
		key:     "approval:" + req.ID,
		title:   ev.Title,
		message: ev.Message,
		level:   level,
		until:   toastUntil(ev.DurationSeconds),
	})
	return nil
}

// toastUntil 把"显示几秒"换算成过期时间；0 表示常驻（直到被关掉或同 key 覆盖）。
func toastUntil(seconds int) time.Time {
	if seconds <= 0 {
		return time.Time{}
	}
	return time.Now().Add(time.Duration(seconds) * time.Second)
}

func (m *Model) applyOpDone(msg opDoneMsg) tea.Cmd {
	if msg.err != nil {
		action := m.T(msg.op.titleKey(), nil)
		m.toastError(m.T("tui.op.failed", map[string]string{"action": action}), msg.err.Error())
		return nil
	}
	switch msg.op {
	case opDeleteShell:
		m.dropWindow(msg.shellID)
		m.toastInfo(m.T("tui.toast.shellDeleted", nil), msg.text)
	case opTerminateSession:
		m.toastInfo(m.T("tui.toast.sessionTerminated", nil), msg.text)
	case opDeleteSession:
		m.dropSessionWindows(msg.sessionID)
		m.toastInfo(m.T("tui.toast.sessionDeleted", nil), msg.text)
	case opRenameSession:
		m.toastInfo(m.T("tui.toast.sessionRenamed", nil), msg.text)
	case opApprovalMode:
		m.toastInfo(m.T("review.mode", nil), msg.text)
	case opDecideApproval:
		if msg.approve {
			m.toastInfo(m.T("tui.toast.approved", nil), msg.text)
		} else {
			m.toastInfo(m.T("tui.toast.rejected", nil), msg.text)
		}
	}
	return tea.Batch(m.refreshShellsCmd(), m.fetchApprovalsCmd())
}

// ---------------------------------------------------------------- 通知

func (m *Model) addToast(t toast) {
	if t.key != "" {
		for i := range m.toasts {
			if m.toasts[i].key == t.key {
				m.toasts[i] = t
				return
			}
		}
	}
	m.nextToastID++
	t.id = m.nextToastID
	m.toasts = append(m.toasts, t)
	if len(m.toasts) > maxToasts {
		m.toasts = m.toasts[len(m.toasts)-maxToasts:]
	}
}

func (m *Model) toastInfo(title, message string) {
	m.addToast(toast{title: title, message: message, level: "info", until: time.Now().Add(toastTTL)})
}

func (m *Model) toastError(title, message string) {
	m.addToast(toast{title: title, message: message, level: "error", until: time.Now().Add(errorTTL)})
}

// expire 去掉过期的提示与过期的活动标记。
func (m *Model) expire(now time.Time) {
	kept := m.toasts[:0]
	for _, t := range m.toasts {
		if !t.until.IsZero() && now.After(t.until) {
			continue
		}
		kept = append(kept, t)
	}
	m.toasts = kept
	for id, a := range m.activity {
		if now.Sub(a.at) > activityTTL {
			delete(m.activity, id)
		}
	}
}

// activityFor 返回某个 shell 还新鲜的输入活动。
func (m *Model) activityFor(shellID string) (activity, bool) {
	a, ok := m.activity[shellID]
	if !ok || time.Since(a.at) > activityTTL {
		return activity{}, false
	}
	return a, true
}

// activityShort 是侧栏里的紧凑活动标记。
func (m *Model) activityShort(a activity) string {
	who := m.T("tui.activity.human", nil)
	if a.src == "ai" {
		who = m.T("tui.activity.ai", nil)
	}
	if a.submit {
		return who + "⏎"
	}
	return who + "…"
}

// activityText 是标题栏里的完整活动文字。
func (m *Model) activityText(a activity) string {
	who := m.T("tui.activity.humanFull", nil)
	if a.src == "ai" {
		who = m.T("tui.activity.aiFull", nil)
	}
	if a.submit {
		return m.T("tui.activity.submitted", map[string]string{"who": who})
	}
	return m.T("tui.activity.typing", map[string]string{"who": who})
}

// ---------------------------------------------------------------- 命令

func (m *Model) fetchShellsCmd(ids []string) tea.Cmd {
	if len(ids) == 0 || m.api == nil {
		return nil
	}
	api := m.api
	ids = append([]string(nil), ids...)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		by, err := api.ListShells(ctx, ids)
		return shellsMsg{bySession: by, err: err}
	}
}

func (m *Model) refreshShellsCmd() tea.Cmd {
	ids := make([]string, 0, len(m.sessions))
	for _, s := range m.sessions {
		ids = append(ids, s.ID)
	}
	return m.fetchShellsCmd(ids)
}

func (m *Model) fetchRangeCmd(shellID string, from, to int64) tea.Cmd {
	if m.api == nil {
		return nil
	}
	api := m.api
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		data, reached, err := api.FetchRange(ctx, shellID, from, to)
		return rangeMsg{shellID: shellID, from: from, reached: reached, data: data, err: err}
	}
}

func (m *Model) fetchAllCmd(shellID string) tea.Cmd {
	if m.api == nil {
		return nil
	}
	api := m.api
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		data, err := api.FetchAll(ctx, shellID, readOnlyCap)
		n := int64(len(data))
		return rangeMsg{shellID: shellID, from: 0, reached: n, data: data, readOnly: true, err: err}
	}
}

func (m *Model) fetchApprovalsCmd() tea.Cmd {
	if m.api == nil {
		return nil
	}
	api := m.api
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		reqs, err := api.ListApprovals(ctx)
		return approvalsMsg{reqs: reqs, err: err}
	}
}

func (m *Model) watchAdd(shellID string) {
	if m.wire != nil {
		_ = m.wire.WatchAdd(shellID)
	}
}

func (m *Model) watchRemove(shellID string) {
	if m.wire != nil {
		_ = m.wire.WatchRemove(shellID)
	}
}

// ---------------------------------------------------------------- 窗口管理

func (m *Model) focused() *win {
	if len(m.wins) == 0 {
		return nil
	}
	return m.wins[len(m.wins)-1]
}

func (m *Model) findWin(id int) *win {
	for _, w := range m.wins {
		if w.id == id {
			return w
		}
	}
	return nil
}

func (m *Model) windowForShell(shellID string) *win {
	for _, w := range m.wins {
		if w.shellID == shellID {
			return w
		}
	}
	return nil
}

// raise 把窗口提到最前面（即获得焦点）。
func (m *Model) raise(w *win) {
	for i, o := range m.wins {
		if o == w {
			copy(m.wins[i:], m.wins[i+1:])
			m.wins[len(m.wins)-1] = w
			return
		}
	}
}

// newWin 创建窗口和它的终端模拟器。它不发送订阅帧：调用方决定怎么接上输出流。
func (m *Model) newWin(sessionID, shellID string) *win {
	d := m.deskRect()
	maxW := max(minWinW, d.w-2)
	maxH := max(minWinH, d.h-1)
	w := clampInt(min(90, d.w-4), minWinW, maxW)
	h := clampInt(min(26, d.h-2), minWinH, maxH)

	var x, y int
	if n := len(m.wins); n > 0 {
		last := m.wins[n-1]
		x, y = last.x+4, last.y+2
	} else {
		x, y = d.x+(d.w-w)/2, d.y+(d.h-h)/2
	}
	// 级联位置超出桌面时夹回来：窗口贴着桌面边缘而不是跳回正中，这样新窗口
	// 至少和上一个错开（除非桌面只放得下一个窗口）。
	x = clampInt(x, d.x, max(d.x, d.right()-w))
	y = clampInt(y, d.y, max(d.y, d.bottom()-h))

	id := m.nextWinID
	m.nextWinID++
	nw := &win{id: id, sessionID: sessionID, shellID: shellID, x: x, y: y, w: w, h: h}
	ct := nw.content()
	nw.term = newTerminal(shellID, ct.w, ct.h, m.inputSink(), m.resizeSink())
	m.wins = append(m.wins, nw)
	return nw
}

// inputSink 是终端模拟器把编码好的输入字节交回来的出口。
// 它在输入泵 goroutine 里被调用；WSConn 的 send 是并发安全的。
func (m *Model) inputSink() func(shellID, data string) {
	return func(shellID, data string) {
		if m.wire != nil {
			_ = m.wire.Input(shellID, data)
		}
	}
}

// resizeSink 在终端尺寸变化时通知服务端调整 PTY。
func (m *Model) resizeSink() func(shellID string, rows, cols int) {
	return func(shellID string, rows, cols int) {
		if m.wire != nil {
			_ = m.wire.Resize(shellID, rows, cols)
		}
	}
}

// openShellWindow 打开（或聚焦）一个 shell 的窗口，并接上它的输出流。
func (m *Model) openShellWindow(sessionID, shellID string) (*win, tea.Cmd) {
	if w := m.windowForShell(shellID); w != nil {
		w.min = false
		m.raise(w)
		m.fitTerm(w)
		return w, nil
	}
	w := m.newWin(sessionID, shellID)
	if st := m.shellStatus(sessionID, shellID); st != "" && st != api.SessionRunning {
		// 已经退出的通道：订阅会被拒，只读地拉一次已有输出。
		w.readOnly = true
		w.loading = true
		return w, m.fetchAllCmd(shellID)
	}
	m.watchAdd(shellID)
	if ct := w.content(); ct.w > 0 && ct.h > 0 && m.wire != nil {
		// 新窗口的尺寸就是我们对这个 shell 的 PTY 尺寸主张；不发言的话服务端会
		// 沿用上一个观看者（浏览器/AI）留下的尺寸。
		_ = m.wire.Resize(shellID, ct.h, ct.w)
	}
	return w, nil
}

// closeWindow 关闭窗口：取消订阅并丢掉本地模拟器。服务端的 shell 继续运行。
func (m *Model) closeWindow(w *win) {
	if w.term != nil {
		w.term.Close()
	}
	m.watchRemove(w.shellID)
	m.removeWin(w)
}

func (m *Model) removeWin(w *win) {
	for i, o := range m.wins {
		if o == w {
			m.wins = append(m.wins[:i], m.wins[i+1:]...)
			break
		}
	}
	if m.drag != nil && m.drag.id == w.id {
		m.drag = nil
	}
}

// dropWindow 移除某个 shell 的窗口。订阅也一并取消：shell 可能已经不在了
// （服务端会忽略这个 no-op），但订阅是这一端的东西，不该留给服务端去猜。
func (m *Model) dropWindow(shellID string) {
	w := m.windowForShell(shellID)
	if w == nil {
		return
	}
	m.watchRemove(shellID)
	if w.term != nil {
		w.term.Close()
	}
	m.removeWin(w)
}

func (m *Model) dropSessionWindows(sessionID string) {
	for _, w := range append([]*win(nil), m.wins...) {
		if w.sessionID != sessionID {
			continue
		}
		m.watchRemove(w.shellID)
		if w.term != nil {
			w.term.Close()
		}
		m.removeWin(w)
	}
}

// focusVisible 把焦点交给最上面的可见窗口（最小化当前窗口后调用）。
func (m *Model) focusVisible() {
	for i := len(m.wins) - 1; i >= 0; i-- {
		if !m.wins[i].min {
			m.raise(m.wins[i])
			return
		}
	}
}

// cycleFocus 轮换焦点（跳过最小化的窗口）。
func (m *Model) cycleFocus(step int) {
	n := len(m.wins)
	if n < 2 {
		return
	}
	for i := 0; i < n; i++ {
		var cand *win
		if step > 0 {
			cand = m.wins[0]
		} else {
			cand = m.wins[n-2]
		}
		m.raise(cand)
		if !cand.min {
			return
		}
	}
}

// autoOpen 在第一次拿到会话和 shell 列表时，为每个运行中的会话打开一个窗口
// （最多 4 个）。之后的窗口由用户决定——TUI 不该替人把每个会话都摊开。
func (m *Model) autoOpen() {
	if len(m.wins) > 0 {
		return
	}
	opened := 0
	for _, s := range m.sessions {
		if s.Status != api.SessionRunning {
			continue
		}
		pick := ""
		for _, sh := range m.shells[s.ID] {
			if sh.Status == api.SessionRunning {
				pick = sh.ID
				break
			}
		}
		if pick == "" {
			continue
		}
		m.openShellWindow(s.ID, pick)
		opened++
		if opened >= 4 {
			return
		}
	}
}

// ---------------------------------------------------------------- 几何

// sidebarW 是侧栏（含右侧分隔列）占的宽度；收起或终端太窄时为 0。
func (m *Model) sidebarW() int {
	if !m.sidebar || m.W < 56 || m.H < 10 {
		return 0
	}
	w := clampInt(m.W/5, sidebarMinW, sidebarMaxW)
	if w > m.W-36 {
		w = max(12, m.W-36)
	}
	return w
}

// desktopH 是任务栏以上的桌面高度。
func (m *Model) desktopH() int {
	if m.H <= 1 {
		return 0
	}
	return m.H - 1
}

// deskRect 是窗口可以摆放的区域（侧栏右边、任务栏上边）。
func (m *Model) deskRect() rect {
	x := m.sidebarW()
	return rect{x, 0, max(0, m.W-x), max(0, m.desktopH())}
}

// clampAll 在终端尺寸或侧栏变化时把所有窗口约束进桌面。
func (m *Model) clampAll() {
	d := m.deskRect()
	for _, w := range m.wins {
		if w.zoom {
			w.x, w.y, w.w, w.h = d.x, d.y, d.w, d.h
		} else {
			w.w = clampInt(w.w, minWinW, max(minWinW, d.w))
			w.h = clampInt(w.h, minWinH, max(minWinH, d.h))
			w.x = clampInt(w.x, d.x, max(d.x, d.right()-w.w))
			w.y = clampInt(w.y, d.y, max(d.y, d.bottom()-w.h))
		}
		m.fitTerm(w)
	}
}

// fitTerm 让终端模拟器与 PTY 的尺寸跟窗口内容区保持一致。
func (m *Model) fitTerm(w *win) {
	if w.term == nil {
		return
	}
	if c := w.content(); c.w > 0 && c.h > 0 {
		w.term.Resize(c.w, c.h)
	}
}

// resizeWindow 调整窗口尺寸（保持左上角不动）并同步内容区尺寸。
func (m *Model) resizeWindow(w *win, nw, nh int) {
	d := m.deskRect()
	if maxW := d.right() - w.x; nw > maxW {
		nw = maxW
	}
	if maxH := d.bottom() - w.y; nh > maxH {
		nh = maxH
	}
	nw = max(nw, minWinW)
	nh = max(nh, minWinH)
	if nw > d.right()-w.x || nh > d.bottom()-w.y {
		return // 桌面太小，放不下最小尺寸
	}
	if nw == w.w && nh == w.h {
		return
	}
	w.w, w.h = nw, nh
	m.fitTerm(w)
}

func (m *Model) toggleZoom(w *win) {
	d := m.deskRect()
	w.zoom = !w.zoom
	if w.zoom {
		w.saved = w.rectArea()
		w.x, w.y, w.w, w.h = d.x, d.y, d.w, d.h
	} else if !w.saved.empty() {
		w.x, w.y, w.w, w.h = w.saved.x, w.saved.y, w.saved.w, w.saved.h
	}
	m.fitTerm(w)
}

func (m *Model) toggleMin(w *win) {
	w.min = !w.min
	if !w.min {
		m.raise(w)
		m.fitTerm(w)
	} else {
		m.focusVisible()
	}
}

func (m *Model) moveWindow(w *win, dx, dy int) {
	if w.min || w.zoom {
		return
	}
	d := m.deskRect()
	w.x = clampInt(w.x+dx, d.x, max(d.x, d.right()-w.w))
	w.y = clampInt(w.y+dy, d.y, max(d.y, d.bottom()-w.h))
}

func (m *Model) toggleSidebar() {
	m.sidebar = !m.sidebar
	m.clampAll()
}

// ---------------------------------------------------------------- 会话/Shell 查询

func (m *Model) sessionByID(id string) *api.Session {
	for i := range m.sessions {
		if m.sessions[i].ID == id {
			return &m.sessions[i]
		}
	}
	return nil
}

func (m *Model) shellByID(sessionID, shellID string) *api.Session {
	shells := m.shells[sessionID]
	for i := range shells {
		if shells[i].ID == shellID {
			return &shells[i]
		}
	}
	return nil
}

func (m *Model) shellStatus(sessionID, shellID string) api.SessionStatus {
	if sh := m.shellByID(sessionID, shellID); sh != nil {
		return sh.Status
	}
	return ""
}

// shellName 是 shell 的显示名：优先会话里给的名字，其次命令的文件名。
func shellName(sh *api.Session) string {
	if sh == nil {
		return ""
	}
	if n := strings.TrimSpace(sh.Name); n != "" {
		return n
	}
	if c := strings.TrimSpace(sh.Command); c != "" {
		base := filepath.Base(strings.ReplaceAll(c, `\`, "/"))
		base = strings.TrimSuffix(base, ".exe")
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	if sh.DetectedShell != "" {
		return sh.DetectedShell
	}
	return "shell"
}

// windowLabel 是窗口标题栏上的标签，形如 "prod:1 · pwsh"。
func (m *Model) windowLabel(w *win) string {
	name := w.sessionID
	if s := m.sessionByID(w.sessionID); s != nil && s.Name != "" {
		name = s.Name
	}
	if sh := m.shellByID(w.sessionID, w.shellID); sh != nil {
		idx := sh.Index
		if idx <= 0 {
			idx = 1
		}
		label := fmt.Sprintf("%s:%d", name, idx)
		if n := shellName(sh); n != "" {
			label += " · " + n
		}
		return label
	}
	return name + ":?"
}

// sidebarRows 计算侧栏的每一行（渲染与鼠标点击共用同一份计算）。
func (m *Model) sidebarRows() []sideRow {
	sw := m.sidebarW()
	if sw <= 0 {
		return nil
	}
	var rows []sideRow
	y := 1
	for _, s := range m.sessions {
		rows = append(rows, sideRow{session: true, sessionID: s.ID, area: rect{0, y, sw - 1, 1}})
		y++
		if m.collapsed[s.ID] {
			continue
		}
		shells := m.shells[s.ID]
		for i, sh := range shells {
			rows = append(rows, sideRow{
				sessionID: s.ID, shellID: sh.ID, last: i == len(shells)-1,
				area: rect{0, y, sw - 1, 1},
			})
			y++
		}
	}
	return rows
}

// winAt 返回坐标处最上层的可见窗口。
func (m *Model) winAt(x, y int) *win {
	for i := len(m.wins) - 1; i >= 0; i-- {
		w := m.wins[i]
		if w.min {
			continue
		}
		if w.rectArea().contains(x, y) {
			return w
		}
	}
	return nil
}

// ---------------------------------------------------------------- 键盘

func (m *Model) handleKey(k tea.KeyMsg) tea.Cmd {
	// F12 is global: the language switch must stay reachable under an overlay
	// or a dialog, which is exactly where a user stuck in an unreadable
	// language needs it.
	if k.String() == "f12" {
		return m.cycleLang()
	}
	if m.dialog != nil {
		return m.dialogKey(k)
	}
	key := k.String()

	switch key {
	case "ctrl+q":
		return tea.Quit
	case "f1":
		m.showApprovals = false
		m.showHelp = !m.showHelp
		return nil
	}
	if m.showApprovals {
		return m.approvalKey(k)
	}
	if m.showHelp {
		if key == "esc" {
			m.showHelp = false
		}
		return nil
	}

	// 全局快捷键优先于终端输入。
	switch key {
	case "esc":
		if len(m.toasts) > 0 {
			m.toasts = nil
			return nil
		}
	case "f2":
		if w := m.focused(); w != nil {
			m.toggleMin(w)
		}
		return nil
	case "f3":
		return m.cmdNewShellOrSession()
	case "f4":
		if w := m.focused(); w != nil {
			m.closeWindow(w)
		}
		return nil
	case "f5":
		m.openNewSessionDialog()
		return nil
	case "f6", "ctrl+tab":
		m.cycleFocus(1)
		return nil
	case "ctrl+shift+tab", "shift+tab":
		m.cycleFocus(-1)
		return nil
	case "f7":
		m.toggleSidebar()
		return nil
	case "f8":
		m.showApprovals = true
		m.showHelp = false
		return m.fetchApprovalsCmd()
	case "f9":
		m.openRenameDialog()
		return nil
	case "f10":
		m.openTerminateDialog()
		return nil
	case "ctrl+w":
		m.openDeleteShellDialog()
		return nil
	case "ctrl+end":
		// 正在回看历史时，Ctrl+End 直接回到实时画面；否则照常交给 shell。
		if w := m.focused(); w != nil && w.term != nil && w.term.ScrollOffset() > 0 {
			w.term.ResetScroll()
			return nil
		}
	case "ctrl+up", "ctrl+down", "ctrl+left", "ctrl+right":
		if w := m.focused(); w != nil {
			dx, dy := 0, 0
			switch key {
			case "ctrl+up":
				dy = -1
			case "ctrl+down":
				dy = 1
			case "ctrl+left":
				dx = -2
			case "ctrl+right":
				dx = 2
			}
			m.moveWindow(w, dx, dy)
		}
		return nil
	case "shift+up", "shift+down", "shift+left", "shift+right":
		if w := m.focused(); w != nil && !w.min && !w.zoom {
			dx, dy := 0, 0
			switch key {
			case "shift+up":
				dy = -1
			case "shift+down":
				dy = 1
			case "shift+left":
				dx = -2
			case "shift+right":
				dx = 2
			}
			m.resizeWindow(w, w.w+dx, w.h+dy)
		}
		return nil
	}

	// 其余按键交给聚焦窗口里的 shell。
	return m.forwardKey(k)
}

// cycleLang is F12: step auto -> en -> zh-Hans -> zh-Hant, show the choice in
// a toast, and remember it for the next start.
func (m *Model) cycleLang() tea.Cmd {
	m.langChoice = nextLangChoice(m.langChoice)
	m.lang = resolveLang(m.langChoice)
	label := langLabel(m.lang, m.langChoice)
	m.addToast(toast{
		key:     "lang",
		title:   m.T("lang.label", nil),
		message: label,
		level:   "info",
		until:   time.Now().Add(toastTTL),
	})
	return m.saveLangCmd()
}

// saveLangCmd writes the remembered choice when a data dir is known. A model
// built without one (tests, embedded use) simply does not persist.
func (m *Model) saveLangCmd() tea.Cmd {
	dir, choice := m.dataDir, m.langChoice
	if dir == "" || choice == "" {
		return nil
	}
	return func() tea.Msg { return langSavedMsg{err: saveLangChoice(dir, choice)} }
}

// forwardKey 把按键转发给聚焦窗口的终端模拟器（由它按当前终端模式编码）。
func (m *Model) forwardKey(k tea.KeyMsg) tea.Cmd {
	w := m.focused()
	if w == nil || w.min || w.term == nil || w.readOnly || w.term.Exited() {
		return nil
	}
	if k.Paste {
		w.term.Paste(string(k.Runes))
		return nil
	}
	if ev, ok := toUVKey(k); ok {
		w.term.SendKey(ev)
	}
	return nil
}

// approvalKey 处理审批浮层打开时的按键。
func (m *Model) approvalKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "esc", "f8":
		m.showApprovals = false
	case "up", "k":
		if m.approvalSel > 0 {
			m.approvalSel--
		}
	case "down", "j":
		if m.approvalSel < len(m.approvals)-1 {
			m.approvalSel++
		}
	case "enter", "a":
		return m.decideApproval(true)
	case "r", "x":
		return m.decideApproval(false)
	}
	return nil
}

func (m *Model) decideApproval(approve bool) tea.Cmd {
	if m.approvalSel < 0 || m.approvalSel >= len(m.approvals) || m.api == nil {
		return nil
	}
	req := m.approvals[m.approvalSel]
	api := m.api
	reason := ""
	if !approve {
		reason = "rejected in termcp tui"
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return opDoneMsg{
			op:        opDecideApproval,
			sessionID: req.SessionID,
			shellID:   req.ShellID,
			text:      req.Summary,
			approve:   approve,
			err:       api.DecideApproval(ctx, req.ID, approve, reason),
		}
	}
}

// toUVKey 把 bubbletea 的按键转换成终端模拟器认识的按键事件。
func toUVKey(k tea.KeyMsg) (uv.KeyEvent, bool) {
	mod := uv.KeyMod(0)
	if k.Alt {
		mod |= uv.ModAlt
	}

	switch k.Type {
	case tea.KeyRunes:
		if len(k.Runes) == 0 {
			return nil, false
		}
		code := k.Runes[0]
		if len(k.Runes) > 1 {
			code = uv.KeyExtended // 多字符输入（如 IME 上屏）走扩展键
		}
		return uv.KeyPressEvent{Text: string(k.Runes), Code: code, Mod: mod}, true
	case tea.KeySpace:
		return uv.KeyPressEvent{Text: " ", Code: ' ', Mod: mod}, true
	}

	// 控制字符：Ctrl+A..Ctrl+Z 以及若干符号组合。
	if k.Type > 0 && k.Type < 32 {
		switch k.Type {
		case tea.KeyTab:
			return uv.KeyPressEvent{Code: uv.KeyTab, Mod: mod}, true
		case tea.KeyEnter:
			return uv.KeyPressEvent{Code: uv.KeyEnter, Mod: mod}, true
		case tea.KeyEsc:
			return uv.KeyPressEvent{Code: uv.KeyEscape, Mod: mod}, true
		case 28: // ctrl+backslash
			return uv.KeyPressEvent{Code: '\\', Mod: mod | uv.ModCtrl}, true
		case 29: // ctrl+]
			return uv.KeyPressEvent{Code: ']', Mod: mod | uv.ModCtrl}, true
		case 30: // ctrl+^
			return uv.KeyPressEvent{Code: '^', Mod: mod | uv.ModCtrl}, true
		case 31: // ctrl+_
			return uv.KeyPressEvent{Code: '_', Mod: mod | uv.ModCtrl}, true
		}
		if k.Type >= 1 && k.Type <= 26 {
			return uv.KeyPressEvent{Code: 'a' + rune(k.Type) - 1, Mod: mod | uv.ModCtrl}, true
		}
		return nil, false
	}

	var code rune
	switch k.Type {
	case tea.KeyUp:
		code = uv.KeyUp
	case tea.KeyDown:
		code = uv.KeyDown
	case tea.KeyLeft:
		code = uv.KeyLeft
	case tea.KeyRight:
		code = uv.KeyRight
	case tea.KeyShiftUp:
		code, mod = uv.KeyUp, mod|uv.ModShift
	case tea.KeyShiftDown:
		code, mod = uv.KeyDown, mod|uv.ModShift
	case tea.KeyShiftLeft:
		code, mod = uv.KeyLeft, mod|uv.ModShift
	case tea.KeyShiftRight:
		code, mod = uv.KeyRight, mod|uv.ModShift
	case tea.KeyCtrlUp:
		code, mod = uv.KeyUp, mod|uv.ModCtrl
	case tea.KeyCtrlDown:
		code, mod = uv.KeyDown, mod|uv.ModCtrl
	case tea.KeyCtrlLeft:
		code, mod = uv.KeyLeft, mod|uv.ModCtrl
	case tea.KeyCtrlRight:
		code, mod = uv.KeyRight, mod|uv.ModCtrl
	case tea.KeyCtrlShiftUp:
		code, mod = uv.KeyUp, mod|uv.ModCtrl|uv.ModShift
	case tea.KeyCtrlShiftDown:
		code, mod = uv.KeyDown, mod|uv.ModCtrl|uv.ModShift
	case tea.KeyCtrlShiftLeft:
		code, mod = uv.KeyLeft, mod|uv.ModCtrl|uv.ModShift
	case tea.KeyCtrlShiftRight:
		code, mod = uv.KeyRight, mod|uv.ModCtrl|uv.ModShift
	case tea.KeyHome:
		code = uv.KeyHome
	case tea.KeyEnd:
		code = uv.KeyEnd
	case tea.KeyShiftHome:
		code, mod = uv.KeyHome, mod|uv.ModShift
	case tea.KeyShiftEnd:
		code, mod = uv.KeyEnd, mod|uv.ModShift
	case tea.KeyPgUp:
		code = uv.KeyPgUp
	case tea.KeyPgDown:
		code = uv.KeyPgDown
	case tea.KeyDelete:
		code = uv.KeyDelete
	case tea.KeyInsert:
		code = uv.KeyInsert
	case tea.KeyBackspace:
		code = uv.KeyBackspace
	case tea.KeyShiftTab:
		code, mod = uv.KeyTab, mod|uv.ModShift
	case tea.KeyF1:
		code = uv.KeyF1
	case tea.KeyF2:
		code = uv.KeyF2
	case tea.KeyF3:
		code = uv.KeyF3
	case tea.KeyF4:
		code = uv.KeyF4
	case tea.KeyF5:
		code = uv.KeyF5
	case tea.KeyF6:
		code = uv.KeyF6
	case tea.KeyF7:
		code = uv.KeyF7
	case tea.KeyF8:
		code = uv.KeyF8
	case tea.KeyF9:
		code = uv.KeyF9
	case tea.KeyF10:
		code = uv.KeyF10
	case tea.KeyF11:
		code = uv.KeyF11
	case tea.KeyF12:
		code = uv.KeyF12
	default:
		return nil, false
	}
	return uv.KeyPressEvent{Code: code, Mod: mod}, true
}

// ---------------------------------------------------------------- 对话框

func (m *Model) openNewSessionDialog() {
	sshCfg := "internal"
	for _, c := range m.connections {
		if c.Kind == "internal" {
			sshCfg = c.Name
			break
		}
	}
	if len(m.connections) > 0 {
		sshCfg = m.connections[0].Name
		for _, c := range m.connections {
			if c.Kind == "internal" {
				sshCfg = c.Name
				break
			}
		}
	}
	m.showApprovals = false
	m.showHelp = false
	m.dialog = &dialog{
		kind:  dlgNewSession,
		title: m.T("tui.dialog.newSession.title", nil),
		labels: []string{
			m.T("tui.dialog.newSession.connection", nil),
			m.T("tui.dialog.newSession.name", nil),
			m.T("tui.dialog.newSession.command", nil),
		},
		fields: []string{sshCfg, "", ""},
	}
}

func (m *Model) openRenameDialog() {
	w := m.focused()
	if w == nil {
		m.toastInfo(m.T("session.prompt.rename", nil), m.T("tui.toast.focusWindowOrShell", nil))
		return
	}
	name := ""
	if s := m.sessionByID(w.sessionID); s != nil {
		name = s.Name
	}
	m.dialog = &dialog{
		kind:      dlgRenameSession,
		title:     m.T("session.prompt.rename", nil),
		labels:    []string{m.T("tui.dialog.rename.name", nil)},
		fields:    []string{name},
		sessionID: w.sessionID,
	}
}

func (m *Model) openTerminateDialog() {
	w := m.focused()
	if w == nil {
		m.toastInfo(m.T("tui.op.terminateSession", nil), m.T("tui.toast.focusWindow", nil))
		return
	}
	name := m.windowLabel(w)
	m.dialog = &dialog{
		kind:  dlgConfirmTerminateSession,
		title: m.T("tui.op.terminateSession", nil),
		prompt: []string{
			m.T("tui.dialog.terminate.question", map[string]string{"name": name}),
			m.T("tui.dialog.terminate.body", nil),
		},
		sessionID: w.sessionID,
	}
}

func (m *Model) openDeleteShellDialog() {
	w := m.focused()
	if w == nil {
		m.toastInfo(m.T("tui.op.deleteShell", nil), m.T("tui.toast.focusWindow", nil))
		return
	}
	label := m.windowLabel(w)
	m.dialog = &dialog{
		kind:  dlgConfirmDeleteShell,
		title: m.T("tui.op.deleteShell", nil),
		prompt: []string{
			m.T("tui.dialog.deleteShell.question", map[string]string{"label": label}),
			m.T("tui.dialog.deleteShell.body", nil),
			m.T("tui.dialog.deleteShell.loopback", nil),
		},
		sessionID: w.sessionID,
		shellID:   w.shellID,
	}
}

func (m *Model) dialogKey(k tea.KeyMsg) tea.Cmd {
	d := m.dialog
	key := k.String()
	if len(d.fields) == 0 {
		switch key {
		case "esc", "n", "ctrl+c":
			m.dialog = nil
		case "enter", "y":
			return m.submitDialog()
		}
		return nil
	}
	switch key {
	case "esc", "ctrl+c":
		m.dialog = nil
	case "enter":
		return m.submitDialog()
	case "tab", "down":
		d.focus = (d.focus + 1) % len(d.fields)
	case "shift+tab", "up":
		d.focus = (d.focus + len(d.fields) - 1) % len(d.fields)
	case "backspace", "ctrl+h":
		f := []rune(d.fields[d.focus])
		if len(f) > 0 {
			d.fields[d.focus] = string(f[:len(f)-1])
		}
	case "ctrl+u":
		d.fields[d.focus] = ""
	default:
		if k.Type == tea.KeyRunes {
			d.fields[d.focus] += string(k.Runes)
		} else if k.Type == tea.KeySpace {
			d.fields[d.focus] += " "
		}
	}
	return nil
}

func (m *Model) submitDialog() tea.Cmd {
	d := m.dialog
	m.dialog = nil
	if d == nil || m.api == nil {
		return nil
	}
	api := m.api
	switch d.kind {
	case dlgNewSession:
		sshCfg := strings.TrimSpace(d.fields[0])
		name := strings.TrimSpace(d.fields[1])
		command := strings.TrimSpace(d.fields[2])
		if sshCfg == "" {
			m.toastError(m.T("tui.toast.newSessionFailed", nil), m.T("tui.dialog.newSession.emptyConnection", nil))
			return nil
		}
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res, err := api.CreateSession(ctx, sshCfg, name, command, defaultRows, defaultCols)
			return createdSessionMsg{res: res, err: err}
		}
	case dlgRenameSession:
		name := strings.TrimSpace(d.fields[0])
		if name == "" {
			action := m.T("session.prompt.rename", nil)
			m.toastError(m.T("tui.op.failed", map[string]string{"action": action}), m.T("tui.dialog.rename.emptyName", nil))
			return nil
		}
		sid := d.sessionID
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			return opDoneMsg{op: opRenameSession, sessionID: sid, text: name, err: api.RenameSession(ctx, sid, name)}
		}
	case dlgConfirmDeleteShell:
		id := d.shellID
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			return opDoneMsg{op: opDeleteShell, sessionID: d.sessionID, shellID: id, text: id, err: api.DeleteShell(ctx, id)}
		}
	case dlgConfirmTerminateSession:
		id := d.sessionID
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			return opDoneMsg{op: opTerminateSession, sessionID: id, text: id, err: api.TerminateSession(ctx, id)}
		}
	case dlgConfirmDeleteSession:
		id := d.sessionID
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			return opDoneMsg{op: opDeleteSession, sessionID: id, text: id, err: api.DeleteSession(ctx, id)}
		}
	}
	return nil
}

// cmdNewShellOrSession 实现 F3：有焦点窗口就在它的会话上新开一个 shell，
// 没有焦点窗口就打开"新建会话"对话框。
func (m *Model) cmdNewShellOrSession() tea.Cmd {
	w := m.focused()
	if w == nil {
		m.openNewSessionDialog()
		return nil
	}
	if m.api == nil {
		return nil
	}
	api := m.api
	sid := w.sessionID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := api.CreateShell(ctx, sid, "", defaultRows, defaultCols)
		return createdShellMsg{res: res, err: err}
	}
}

// ---------------------------------------------------------------- 鼠标

func (m *Model) handleMouse(ev tea.MouseEvent) tea.Cmd {
	m.mouseX, m.mouseY = ev.X, ev.Y
	switch ev.Action {
	case tea.MouseActionPress:
		if ev.IsWheel() {
			m.mouseWheel(ev)
			return nil
		}
		if ev.Button == tea.MouseButtonLeft {
			return m.mousePress(ev)
		}
	case tea.MouseActionMotion:
		if m.drag != nil {
			m.mouseDrag(ev)
			return nil
		}
		if m.overlayOpen() {
			return nil
		}
		if w := m.winAt(ev.X, ev.Y); w != nil && w.term != nil {
			c := w.content()
			w.term.SendMouse(uv.MouseMotionEvent{
				X: ev.X - c.x, Y: ev.Y - c.y,
				Button: mouseButton(ev), Mod: mouseMods(ev),
			})
		}
	case tea.MouseActionRelease:
		if m.drag != nil {
			if w := m.findWin(m.drag.id); w != nil && m.drag.kind == dragForward && w.term != nil {
				c := w.content()
				w.term.SendMouse(uv.MouseReleaseEvent{
					X: ev.X - c.x, Y: ev.Y - c.y,
					Button: mouseButton(ev), Mod: mouseMods(ev),
				})
			}
		}
		m.drag = nil
	}
	return nil
}

// overlayOpen 报告当前是否有模态浮层/对话框挡在桌面前面。
func (m *Model) overlayOpen() bool {
	return m.showHelp || m.showApprovals || m.dialog != nil
}

func (m *Model) mousePress(ev tea.MouseEvent) tea.Cmd {
	if m.dialog != nil {
		return nil
	}
	if m.showHelp {
		// 点浮层外面关掉帮助。
		if !m.helpBox().contains(ev.X, ev.Y) {
			m.showHelp = false
		}
		return nil
	}
	if m.showApprovals {
		box := m.approvalsBox()
		if !box.contains(ev.X, ev.Y) {
			m.showApprovals = false
			return nil
		}
		if i, ok := m.approvalRowAt(ev.Y); ok {
			m.approvalSel = i
		}
		return nil
	}

	// 任务栏
	if ev.Y >= m.desktopH() {
		return m.taskbarClick(ev.X, ev.Y)
	}
	// 侧栏
	if sw := m.sidebarW(); sw > 0 && ev.X < sw {
		m.sidebarClick(ev.X, ev.Y)
		return nil
	}

	w := m.winAt(ev.X, ev.Y)
	if w == nil {
		return nil
	}
	m.raise(w)

	minR, zoomR, closeR := w.btnRects()
	if ev.Y == w.y || ev.Y == w.titleRow() {
		switch {
		case closeR.contains(ev.X, ev.Y):
			m.closeWindow(w)
			return nil
		case minR.contains(ev.X, ev.Y):
			m.toggleMin(w)
			return nil
		case zoomR.contains(ev.X, ev.Y):
			m.toggleZoom(w)
			return nil
		}
		// 标题栏空白处：按住拖动窗口。
		if !w.zoom {
			m.drag = &dragState{kind: dragMove, id: w.id, offX: ev.X - w.x, offY: ev.Y - w.y}
		}
		return nil
	}

	// 右下角：拖动缩放。
	if ev.Y >= w.y+w.h-2 && ev.X >= w.x+w.w-3 {
		m.drag = &dragState{kind: dragResize, id: w.id}
		return nil
	}

	// 内容区：把点击转发给终端里的程序（如果它开了鼠标上报）。
	if c := w.content(); c.contains(ev.X, ev.Y) && w.term != nil {
		m.drag = &dragState{kind: dragForward, id: w.id}
		w.term.SendMouse(uv.MouseClickEvent{
			X: ev.X - c.x, Y: ev.Y - c.y,
			Button: mouseButton(ev), Mod: mouseMods(ev),
		})
	}
	return nil
}

func (m *Model) mouseDrag(ev tea.MouseEvent) {
	w := m.findWin(m.drag.id)
	if w == nil {
		m.drag = nil
		return
	}
	d := m.deskRect()
	switch m.drag.kind {
	case dragMove:
		w.x = clampInt(ev.X-m.drag.offX, d.x, max(d.x, d.right()-w.w))
		w.y = clampInt(ev.Y-m.drag.offY, d.y, max(d.y, d.bottom()-w.h))
	case dragResize:
		m.resizeWindow(w, ev.X-w.x+1, ev.Y-w.y+1)
	case dragForward:
		if w.term != nil {
			c := w.content()
			w.term.SendMouse(uv.MouseMotionEvent{
				X: ev.X - c.x, Y: ev.Y - c.y,
				Button: mouseButton(ev), Mod: mouseMods(ev),
			})
		}
	}
}

func (m *Model) mouseWheel(ev tea.MouseEvent) {
	if ev.Button != tea.MouseButtonWheelUp && ev.Button != tea.MouseButtonWheelDown {
		return
	}
	w := m.winAt(ev.X, ev.Y)
	if w == nil || w.term == nil {
		return
	}
	c := w.content()
	if w.term.MouseEnabled() && w.term.AltScreen() {
		// 全屏 TUI（vim、less 等）自己处理滚轮。
		w.term.SendMouse(uv.MouseWheelEvent{
			X: ev.X - c.x, Y: ev.Y - c.y,
			Button: mouseButton(ev), Mod: mouseMods(ev),
		})
		return
	}
	delta := -3
	if ev.Button == tea.MouseButtonWheelUp {
		delta = 3
	}
	w.term.ScrollBy(delta)
}

func mouseButton(ev tea.MouseEvent) uv.MouseButton {
	switch ev.Button {
	case tea.MouseButtonLeft:
		return uv.MouseLeft
	case tea.MouseButtonMiddle:
		return uv.MouseMiddle
	case tea.MouseButtonRight:
		return uv.MouseRight
	case tea.MouseButtonWheelUp:
		return uv.MouseWheelUp
	case tea.MouseButtonWheelDown:
		return uv.MouseWheelDown
	case tea.MouseButtonWheelLeft:
		return uv.MouseWheelLeft
	case tea.MouseButtonWheelRight:
		return uv.MouseWheelRight
	}
	return uv.MouseNone
}

func mouseMods(ev tea.MouseEvent) uv.KeyMod {
	mod := uv.KeyMod(0)
	if ev.Shift {
		mod |= uv.ModShift
	}
	if ev.Alt {
		mod |= uv.ModAlt
	}
	if ev.Ctrl {
		mod |= uv.ModCtrl
	}
	return mod
}

// sidebarClick 处理侧栏点击：会话行折叠/展开，shell 行打开或聚焦窗口。
func (m *Model) sidebarClick(x, y int) {
	for _, r := range m.sidebarRows() {
		if !r.area.contains(x, y) {
			continue
		}
		if r.session {
			m.collapsed[r.sessionID] = !m.collapsed[r.sessionID]
			return
		}
		m.openShellWindow(r.sessionID, r.shellID)
		return
	}
}

// taskbarClick 处理任务栏点击：窗口按钮、审批计数、帮助提示。
func (m *Model) taskbarClick(x, y int) tea.Cmd {
	if r, ok := m.taskbarApprovalRect(); ok && r.contains(x, y) {
		m.showApprovals = !m.showApprovals
		m.showHelp = false
		if m.showApprovals {
			return m.fetchApprovalsCmd()
		}
		return nil
	}
	if m.taskbarHelpRect().contains(x, y) {
		m.showApprovals = false
		m.showHelp = !m.showHelp
		return nil
	}
	for _, chip := range m.taskbarChips() {
		if !chip.area.contains(x, y) {
			continue
		}
		w := m.findWin(chip.id)
		if w == nil {
			return nil
		}
		switch {
		case w.min:
			w.min = false
			m.raise(w)
			m.fitTerm(w)
		case m.focused() == w:
			w.min = true
			m.focusVisible()
		default:
			m.raise(w)
		}
		return nil
	}
	return nil
}

type taskbarChip struct {
	id   int
	area rect
	text string
}

// taskbarConnText 是任务栏左端的连接状态文字（含前面的状态灯）。
func (m *Model) taskbarConnText() (dot string, text string) {
	if !m.connected {
		return "●", " " + m.T("tui.taskbar.disconnected", nil) + " "
	}
	return "●", " " + m.T("tui.taskbar.connected", nil) + " " + m.endpoint
}

// taskbarChips 计算任务栏窗口按钮的位置（渲染与鼠标命中共用同一份计算）。
func (m *Model) taskbarChips() []taskbarChip {
	var chips []taskbarChip
	_, conn := m.taskbarConnText()
	x := 1 + textWidth(conn) + 1
	limit := m.W - 2
	if r, ok := m.taskbarApprovalRect(); ok {
		limit = r.x - 1
	}
	limit = min(limit, m.taskbarHelpRect().x-1)
	for _, w := range m.wins {
		label := fmt.Sprintf(" %d %s ", w.id, m.windowLabel(w))
		width := textWidth(label) + 2
		if x+width > limit {
			break
		}
		chips = append(chips, taskbarChip{id: w.id, area: rect{x, m.H - 1, width, 1}, text: label})
		x += width + 1
	}
	return chips
}
