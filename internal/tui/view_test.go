package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/open-mcp-ai/termcp/internal/approval"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// stripANSI 去掉渲染结果里的转义序列，让断言只关于"用户看到什么"。
func stripANSI(s string) string { return ansi.Strip(s) }

// viewLines 渲染一帧并按换行切开（去掉尾部空行留下的空白）。
func viewLines(m *Model) []string {
	return strings.Split(stripANSI(m.View()), "\n")
}

// assertFrame invariants every frame must satisfy: nothing wider than the
// terminal, and exactly H rows.
//
// THE WIDTH ASSERTION IS THE POINT of drawing a canvas instead of concatenating
// strings: a window border, a CJK label and a terminal cell can each be one
// column off, and only the rendered frame shows it. It runs on every scenario
// below rather than in one test, because the layouts that break it are the
// crowded ones.
func assertFrame(t *testing.T, m *Model) []string {
	t.Helper()
	lines := viewLines(m)
	if len(lines) != m.H {
		t.Fatalf("frame has %d rows, want %d", len(lines), m.H)
	}
	for i, l := range lines {
		if w := textWidth(l); w > m.W {
			t.Fatalf("row %d is %d columns wide, want at most %d: %q", i, w, m.W, l)
		}
	}
	return lines
}

func TestViewShowsDesktopPieces(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.openShellWindow("s1", "sh1")
	m.wins[0].term.Write([]byte("hello from the channel\r\n"))

	lines := assertFrame(t, m)
	frame := strings.Join(lines, "\n")
	for _, want := range []string{
		"会话与 shell",              // 侧栏表头
		"prod",                   // 会话名
		"pwsh",                   // shell 名
		"prod:1 · pwsh",          // 窗口标题
		"hello from the channel", // 终端内容
		"已连接",                    // 任务栏连接状态
		"F1 帮助",                  // 任务栏提示
	} {
		if !strings.Contains(frame, want) {
			t.Errorf("frame is missing %q:\n%s", want, frame)
		}
	}
}

func TestViewEmptyDesktopExplainsItself(t *testing.T) {
	m, _, _ := newTestModel(t)
	frame := strings.Join(assertFrame(t, m), "\n")
	if !strings.Contains(frame, "没有打开的窗口") {
		t.Errorf("an empty desktop does not say how to open a window:\n%s", frame)
	}
	if !strings.Contains(frame, "F5 新建会话") {
		t.Errorf("the empty desktop hint does not name the keys:\n%s", frame)
	}
}

func TestViewWindowsStayInsideTheDesktop(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.openShellWindow("s1", "sh1")
	m.openShellWindow("s1", "sh2")
	m.toggleZoom(m.wins[0])
	lines := assertFrame(t, m)

	sw := m.sidebarW()
	if sw == 0 {
		t.Fatal("the sidebar should be open at this size")
	}
	// 侧栏最后一列是分隔线，窗口不会画到它上面。
	d := m.deskRect()
	for _, win := range m.wins {
		if win.min {
			continue
		}
		r := win.rectArea()
		if r.x < d.x || r.right() > d.right() || r.y < d.y || r.bottom() > d.bottom() {
			t.Errorf("window %+v is outside the desktop %+v", r, d)
		}
	}
	// 任务栏行只由任务栏自己画：最后一个可见行的右侧是 F1 提示。
	last := lines[m.H-1]
	if !strings.Contains(last, "F1 帮助") {
		t.Errorf("the taskbar row lost its help hint: %q", last)
	}
}

func TestViewStatusMarksRunningAndExited(t *testing.T) {
	m, _, _ := newTestModel(t)
	frame := strings.Join(assertFrame(t, m), "\n")
	// 侧栏：活会话 ●、已退出会话 ○。
	if !strings.Contains(frame, "●") || !strings.Contains(frame, "○") {
		t.Errorf("the sidebar does not distinguish running from exited:\n%s", frame)
	}
}

func TestViewApprovalOverlayAndBadge(t *testing.T) {
	m, rest, _ := newTestModel(t)
	rest.approvals = []approval.Request{
		{ID: "ap1", SessionID: "s1", ShellID: "sh1", Source: "mcp", Summary: "rm -rf /tmp/x", State: approval.Pending, Need: 2},
	}
	m.approvals = rest.approvals
	m.showApprovals = true
	frame := strings.Join(assertFrame(t, m), "\n")
	for _, want := range []string{"审批队列", "rm -rf /tmp/x", "批准", "拒绝", "需要 2 人批准"} {
		if !strings.Contains(frame, want) {
			t.Errorf("approval overlay is missing %q:\n%s", want, frame)
		}
	}

	// 任务栏上的计数会显示出来。
	m.showApprovals = false
	frame = strings.Join(assertFrame(t, m), "\n")
	if !strings.Contains(frame, "审批 1") {
		t.Errorf("the taskbar does not show the pending count:\n%s", frame)
	}
}

func TestViewHelpOverlay(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.showHelp = true
	frame := strings.Join(assertFrame(t, m), "\n")
	for _, want := range []string{"帮助", "F4", "Ctrl+W", "Ctrl+Q", "只取消订阅"} {
		if !strings.Contains(frame, want) {
			t.Errorf("help is missing %q:\n%s", want, frame)
		}
	}
}

func TestViewDialogs(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.openShellWindow("s1", "sh1")

	m.openDeleteShellDialog()
	frame := strings.Join(assertFrame(t, m), "\n")
	if !strings.Contains(frame, "删除 shell") || !strings.Contains(frame, "Enter/Y 确认") {
		t.Errorf("delete dialog is missing its question or its keys:\n%s", frame)
	}

	m.dialog = nil
	m.openNewSessionDialog()
	m.dialog.fields[1] = "demo"
	frame = strings.Join(assertFrame(t, m), "\n")
	if !strings.Contains(frame, "新建会话") || !strings.Contains(frame, "demo") || !strings.Contains(frame, "连接配置") {
		t.Errorf("new-session dialog is incomplete:\n%s", frame)
	}
}

func TestViewOnNarrowTerminals(t *testing.T) {
	for _, size := range [][2]int{{40, 12}, {60, 18}, {80, 24}, {200, 60}} {
		m, _, _ := newTestModel(t)
		m.W, m.H = size[0], size[1]
		m.clampAll()
		m.openShellWindow("s1", "sh1")
		lines := assertFrame(t, m)
		if len(lines) == 0 || strings.TrimSpace(strings.Join(lines, "")) == "" {
			t.Errorf("%dx%d rendered nothing", size[0], size[1])
		}
	}
}

func TestViewScrollIndicatorAndReadOnlyBadge(t *testing.T) {
	m, _, _ := newTestModel(t)
	w, _ := m.openShellWindow("s1", "sh1")
	for i := 0; i < 80; i++ {
		w.term.Write([]byte("line\r\n"))
	}
	w.term.ScrollBy(10)
	frame := strings.Join(assertFrame(t, m), "\n")
	if !strings.Contains(frame, "回看") {
		t.Errorf("scrolling back shows no indicator:\n%s", frame)
	}

	w.term.ResetScroll()
	feed(m, wsEventMsg{ev: TerminalDone{ID: "sh1", Cursor: w.cursor}})
	frame = strings.Join(assertFrame(t, m), "\n")
	if !strings.Contains(frame, "只读") && !strings.Contains(frame, "已退出") {
		t.Errorf("an ended channel is not marked:\n%s", frame)
	}
}

func TestViewNarrowSidebarTruncatesRatherThanOverflows(t *testing.T) {
	m, rest, _ := newTestModel(t)
	rest.sessions = append(rest.sessions, api.Session{ID: "s3", Name: "一个特别长的会话名字用来测试截断", Status: api.SessionRunning})
	m.sessions = rest.sessions
	m.W, m.H = 70, 20
	m.clampAll()
	assertFrame(t, m)
}
