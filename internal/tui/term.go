package tui

import (
	"bytes"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
)

// Terminal 把一个远端 shell 的输出流绑到一个虚拟终端模拟器上。
//
// 这里没有本地进程：窗口是一个服务端 shell 通道的观看者，输入经模拟器按当前
// 终端模式（光标键应用模式、括号粘贴、鼠标上报、备用屏幕）编码后以 input 帧
// 发回服务端，输出由服务端经 watch_add 订阅后推来。浏览器终端、AI 的 MCP 输入
// 和这里看的是同一个 shell，所以这里的排版和状态都由服务端为准。
type Terminal struct {
	shellID string
	emu     *cvt.SafeEmulator

	cols, rows int

	// scroll 是回看历史输出时，画面顶部相对"实时尾部"往上翻的行数
	// （0 = 实时画面）。只在事件循环里读写。
	scroll int

	done   chan struct{}
	once   sync.Once
	exited atomic.Bool

	// title 是 shell 通过 OSC 0/2 设置的窗口标题：模拟器回调写、标题栏读。
	// 单字段的瞬时可见性，用原子快照而不是锁协议（AGENTS.md「并发与死锁」）。
	title atomic.Pointer[string]

	// mouseOn 记录程序是否打开了鼠标上报（DECSET 9/1000/1002/1003）。
	// cvt 不暴露这个模式，所以这里从输出字节里跟踪：只有它开着的时候，
	// 鼠标事件才属于终端里的程序，否则属于桌面（拖动、滚轮回看）。
	mouseOn bool
	// seqTail 保留上次输出末尾的不完整转义序列，供下次接着解析。
	seqTail []byte

	// onInput 在模拟器产出要发给服务端的字节时被调用。
	onInput func(shellID, data string)
	// onResize 在需要通知服务端调整 PTY 尺寸时被调用。
	onResize func(shellID string, rows, cols int)
}

// newTerminal 为一个远端 shell 创建终端封装。它不发送任何帧：订阅（watch_add）
// 和初始尺寸（resize）由上层在合适的时机发起。
func newTerminal(shellID string, cols, rows int, onInput func(string, string), onResize func(string, int, int)) *Terminal {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	emu := cvt.NewSafeEmulator(cols, rows)
	emu.SetScrollbackSize(5000)
	emu.SetDefaultBackgroundColor(colTermBg)
	emu.SetDefaultForegroundColor(colTermFg)
	emu.SetBackgroundColor(colTermBg)
	emu.SetForegroundColor(colTermFg)
	emu.SetCursorColor(colAccent)

	t := &Terminal{
		shellID:  shellID,
		emu:      emu,
		cols:     cols,
		rows:     rows,
		done:     make(chan struct{}),
		onInput:  onInput,
		onResize: onResize,
	}
	emu.SetCallbacks(cvt.Callbacks{Title: t.setTitle, Bell: func() {}})
	go t.pumpInput()
	return t
}

// pumpInput 把模拟器编码好的字节（按键序列、粘贴、鼠标上报）发回服务端。
func (t *Terminal) pumpInput() {
	buf := make([]byte, 8*1024)
	for {
		n, err := t.emu.Read(buf)
		if n > 0 && t.onInput != nil {
			t.onInput(t.shellID, string(buf[:n]))
		}
		if err != nil {
			return
		}
	}
}

// Write 把服务端推来的输出字节喂给模拟器。调用方保证只在事件循环里调用。
func (t *Terminal) Write(data []byte) {
	if len(data) == 0 || t.exited.Load() {
		return
	}
	t.trackMouse(data)
	_, _ = t.emu.Write(data)
}

// trackMouse 扫描输出字节里的 DECSET/DECRST，跟踪鼠标上报开关。
func (t *Terminal) trackMouse(data []byte) {
	buf := data
	if len(t.seqTail) > 0 {
		buf = append(append([]byte(nil), t.seqTail...), data...)
		t.seqTail = nil
	}
	// 末尾如果截断在一个 CSI 序列中间，留给下一次。
	if i := bytes.LastIndexByte(buf, 0x1b); i >= 0 && len(buf)-i <= 16 && !bytes.ContainsRune(buf[i:], 'h') && !bytes.ContainsRune(buf[i:], 'l') {
		t.seqTail = append([]byte(nil), buf[i:]...)
		buf = buf[:i]
	}
	for i := 0; i+3 < len(buf); i++ {
		if buf[i] != 0x1b || buf[i+1] != '[' || buf[i+2] != '?' {
			continue
		}
		j := i + 3
		start := j
		for j < len(buf) && buf[j] >= '0' && buf[j] <= '9' {
			j++
		}
		if j == start || j >= len(buf) {
			continue
		}
		mode, err := strconv.Atoi(string(buf[start:j]))
		if err != nil {
			continue
		}
		switch mode {
		case 9, 1000, 1001, 1002, 1003:
			switch buf[j] {
			case 'h':
				t.mouseOn = true
			case 'l':
				t.mouseOn = false
			}
		}
		i = j
	}
}

// SendKey 把一次按键交给模拟器编码。
func (t *Terminal) SendKey(k uv.KeyEvent) {
	if t.exited.Load() {
		return
	}
	t.emu.SendKey(k)
}

// Paste 把一段文本以粘贴方式交给模拟器（括号粘贴模式下会被包起来）。
func (t *Terminal) Paste(s string) {
	if t.exited.Load() || s == "" {
		return
	}
	t.emu.Paste(s)
}

// SendMouse 把鼠标事件交给模拟器；程序没开鼠标上报时它什么也不发。
func (t *Terminal) SendMouse(m uv.MouseEvent) {
	if t.exited.Load() {
		return
	}
	t.emu.SendMouse(m)
}

// Resize 修改模拟器尺寸并通知服务端调整这个 shell 的 PTY。
// PTY 尺寸是共享的：同一个 shell 的浏览器观看者和 AI 也会看到新尺寸。
func (t *Terminal) Resize(cols, rows int) {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	if cols == t.cols && rows == t.rows {
		return
	}
	t.cols, t.rows = cols, rows
	t.emu.Resize(cols, rows)
	t.scroll = 0
	if t.onResize != nil && !t.exited.Load() {
		t.onResize(t.shellID, rows, cols)
	}
}

// ResizeLocal 只改本地模拟器尺寸，不通知服务端（用于还没订阅成功时的布局更新）。
func (t *Terminal) ResizeLocal(cols, rows int) {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	if cols == t.cols && rows == t.rows {
		return
	}
	t.cols, t.rows = cols, rows
	t.emu.Resize(cols, rows)
	t.scroll = 0
}

// markExited prints the end-of-stream notice and marks the terminal read-only.
// msg is the notice already translated into the current interface language
// (the tui.term.exited entry).
func (t *Terminal) markExited(msg string) {
	if t.exited.Swap(true) {
		return
	}
	t.scroll = 0
	_, _ = t.emu.Write([]byte("\r\n\x1b[2m" + msg + "\x1b[0m\r\n"))
}

// Exited 报告通道流是否已结束。
func (t *Terminal) Exited() bool { return t.exited.Load() }

// Close 关闭模拟器（输入泵随之退出）。不会关闭服务端的 shell。
func (t *Terminal) Close() {
	t.once.Do(func() { close(t.done) })
	_ = t.emu.Close()
}

// ScrollBy 调整回看偏移；全屏 TUI（备用屏幕）下滚轮交给程序自己处理。
func (t *Terminal) ScrollBy(delta int) bool {
	if t.emu.IsAltScreen() {
		return false
	}
	sb := t.emu.ScrollbackLen()
	next := clampInt(t.scroll+delta, 0, sb)
	changed := next != t.scroll
	t.scroll = next
	return changed
}

// ScrollOffset 是当前回看偏移（0 = 实时画面）。
func (t *Terminal) ScrollOffset() int { return t.scroll }

// ResetScroll 回到实时画面。
func (t *Terminal) ResetScroll() { t.scroll = 0 }

// AltScreen 报告程序是否处于备用屏幕模式。
func (t *Terminal) AltScreen() bool { return t.emu.IsAltScreen() }

// MouseEnabled 报告程序是否打开了鼠标上报（此时鼠标事件属于程序，不属于 UI）。
func (t *Terminal) MouseEnabled() bool { return t.mouseOn }

// drawTile 把终端画面画进画布的矩形 r。focused 决定是否画光标；blinkOn 控制
// 光标是否可见（闪烁）。调用方保证 r 的宽高与 t.cols/t.rows 一致——不在渲染
// 路径里改尺寸，因为 Resize 会触发一次向服务端的 resize 帧。
func (t *Terminal) drawTile(c *canvas, r rect, focused, blinkOn bool) {
	if r.w <= 0 || r.h <= 0 {
		return
	}
	w, h := min(r.w, t.cols), min(r.h, t.rows)
	if w < r.w || h < r.h {
		c.fill(r.x, r.y, r.w, r.h, uv.Style{Bg: colTermBg, Fg: colTermFg})
	}
	area := uv.Rect(r.x, r.y, w, h)
	if t.scroll > 0 {
		t.drawScrollback(c, area)
	} else {
		t.emu.Draw(c, area)
	}
	if focused && blinkOn && t.scroll == 0 && !t.exited.Load() && !t.emu.CursorHidden() {
		drawCursorCell(c, area, t.emu.CursorPosition())
	}
}

// drawScrollback 画出"回看历史"时的画面：上面是 scrollback 尾部，下面是当前屏幕。
func (t *Terminal) drawScrollback(c *canvas, r uv.Rectangle) {
	sb := t.emu.ScrollbackLen()
	bg := uv.Style{Bg: colTermBg, Fg: colTermFg}
	total := sb + r.Dy()
	for row := 0; row < r.Dy(); row++ {
		y := r.Min.Y + row
		virtual := total - t.scroll + row // 0..sb-1 为 scrollback，其后为当前屏幕
		c.fill(r.Min.X, y, r.Dx(), 1, bg)
		if virtual < 0 {
			continue
		}
		for x := 0; x < r.Dx(); {
			var cl *uv.Cell
			if virtual < sb {
				cl = t.emu.ScrollbackCellAt(x, virtual)
			} else {
				cl = t.emu.CellAt(x, virtual-sb)
			}
			if cl == nil || cl.Width == 0 {
				x++
				continue
			}
			nc := *cl
			if nc.Style.Bg == nil {
				nc.Style.Bg = colTermBg
			}
			if nc.Style.Fg == nil {
				nc.Style.Fg = colTermFg
			}
			c.SetCell(r.Min.X+x, y, &nc)
			x += max(nc.Width, 1)
		}
	}
}

// drawCursorCell 用反显画出终端光标。
func drawCursorCell(c *canvas, r uv.Rectangle, p uv.Position) {
	if r.Dx() <= 0 || r.Dy() <= 0 {
		return
	}
	x, y := clampInt(r.Min.X+p.X, r.Min.X, r.Max.X-1), clampInt(r.Min.Y+p.Y, r.Min.Y, r.Max.Y-1)
	cell := c.CellAt(x, y)
	if cell == nil {
		return
	}
	nc := *cell
	if nc.Width == 0 {
		if x-1 < r.Min.X {
			return
		}
		prev := c.CellAt(x-1, y)
		if prev == nil {
			return
		}
		nc = *prev
		x--
	}
	if nc.Content == "" {
		nc.Content = " "
	}
	if nc.Width < 1 {
		nc.Width = 1
	}
	nc.Style.Attrs |= uv.AttrReverse
	c.SetCell(x, y, &nc)
}

func (t *Terminal) setTitle(s string) {
	t.title.Store(&s)
}

// Title 返回 shell 通过 OSC 序列设置的标题，没有则为空。
func (t *Terminal) Title() string {
	if p := t.title.Load(); p != nil {
		return *p
	}
	return ""
}

// Label 是窗口标题栏上显示的默认文字。
func (t *Terminal) Label() string {
	if s := t.Title(); s != "" {
		return s
	}
	return "shell " + t.shellID
}

// VisibleLines 返回当前（含回看偏移）画面的纯文本，供测试和调试使用。
func (t *Terminal) VisibleLines() []string {
	lines := make([]string, t.rows)
	if t.scroll > 0 {
		sb := t.emu.ScrollbackLen()
		for row := 0; row < t.rows; row++ {
			virtual := sb - t.scroll + row
			var b strings.Builder
			for x := 0; x < t.cols; x++ {
				var cl *uv.Cell
				if virtual < 0 {
					cl = nil
				} else if virtual < sb {
					cl = t.emu.ScrollbackCellAt(x, virtual)
				} else {
					cl = t.emu.CellAt(x, virtual-sb)
				}
				if cl != nil && cl.Width != 0 {
					b.WriteString(cl.Content)
				} else if cl == nil {
					b.WriteByte(' ')
				}
			}
			lines[row] = strings.TrimRight(b.String(), " ")
		}
		return lines
	}
	for row := 0; row < t.rows; row++ {
		var b strings.Builder
		for x := 0; x < t.cols; x++ {
			cl := t.emu.CellAt(x, row)
			if cl == nil {
				b.WriteByte(' ')
				continue
			}
			if cl.Width == 0 {
				continue
			}
			b.WriteString(cl.Content)
		}
		lines[row] = strings.TrimRight(b.String(), " ")
	}
	return lines
}
