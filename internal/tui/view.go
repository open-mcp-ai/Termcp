package tui

import (
	"fmt"
	"strconv"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/rivo/uniseg"

	"github.com/open-mcp-ai/termcp/internal/approval"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

// textWidth 返回字符串在终端里占用的列数（按字形簇计算）。
func textWidth(s string) int {
	g := uniseg.NewGraphemes(s)
	w := 0
	for g.Next() {
		w += g.Width()
	}
	return w
}

// View 渲染整个"桌面"。
func (m *Model) View() string {
	if m.W <= 0 || m.H <= 0 {
		return ""
	}
	c := newCanvas(m.W, m.H)

	m.drawWallpaper(c)
	m.drawSidebar(c)

	for i, w := range m.wins {
		if w.min {
			continue
		}
		m.drawWindow(c, w, i == len(m.wins)-1)
	}

	m.drawTaskbar(c)
	m.drawToasts(c)

	if m.showHelp {
		m.drawHelp(c)
	}
	if m.showApprovals {
		m.drawApprovals(c)
	}
	if m.dialog != nil {
		m.drawDialog(c)
	}
	return c.render()
}

// ---------------------------------------------------------------- 桌面背景

func (m *Model) drawWallpaper(c *canvas) {
	d := m.deskRect()
	for y := d.y; y < d.bottom(); y++ {
		t := 0.0
		if d.h > 1 {
			t = float64(y-d.y) / float64(d.h-1)
		}
		bg := blend(colWallTop, colWallBot, t)
		c.fill(d.x, y, d.w, 1, uv.Style{Bg: bg})
	}
	// 稀疏的点阵纹理。
	for y := d.y + 2; y < d.bottom()-1; y += 3 {
		for x := d.x + 2; x < d.right()-2; x += 6 {
			if (x/6+y/3)%3 == 0 {
				continue
			}
			t := 0.0
			if d.h > 1 {
				t = float64(y-d.y) / float64(d.h-1)
			}
			c.set(x, y, "·", 1, uv.Style{Fg: colWallDot, Bg: blend(colWallTop, colWallBot, t)})
		}
	}
	if len(m.wins) > 0 {
		return
	}
	// 没有窗口时的居中提示。
	title := m.T("tui.empty.title", nil)
	sub := m.T("tui.empty.hint", nil)
	sub2 := m.T("tui.empty.hint2", nil)
	ty := d.y + d.h/2 - 1
	if ty < d.y+1 {
		ty = d.y + 1
	}
	if tw := textWidth(title); tw < d.w-2 {
		c.text(d.x+(d.w-tw)/2, ty, d.right(), title, uv.Style{Fg: colWallText, Attrs: uv.AttrBold})
	}
	if sw := textWidth(sub); sw < d.w-2 {
		c.text(d.x+(d.w-sw)/2, ty+1, d.right(), sub, uv.Style{Fg: colWallText})
	}
	if sw := textWidth(sub2); sw < d.w-2 {
		c.text(d.x+(d.w-sw)/2, ty+2, d.right(), sub2, uv.Style{Fg: colWallText})
	}
}

// ---------------------------------------------------------------- 侧栏

func (m *Model) drawSidebar(c *canvas) {
	sw := m.sidebarW()
	if sw <= 0 {
		return
	}
	dh := m.desktopH()
	if dh <= 0 {
		return
	}
	sepX := sw - 1
	c.fill(0, 0, sw, dh, uv.Style{Bg: colSideBg, Fg: colSideFg})
	// 右侧分隔列
	for y := 0; y < dh; y++ {
		c.set(sepX, y, "│", 1, uv.Style{Fg: colWinBorder, Bg: colSideBg})
	}

	// 表头
	c.fill(0, 0, sw-1, 1, uv.Style{Bg: colSideHead, Fg: colSideFg, Attrs: uv.AttrBold})
	head := " " + m.T("tui.sidebar.header", nil)
	if n := len(m.approvals); n > 0 {
		head = " " + m.T("tui.sidebar.headerApprovals", map[string]string{"count": strconv.Itoa(n)})
	}
	c.text(0, 0, sepX, truncateWidth(head, sw-1), uv.Style{Bg: colSideHead, Fg: colSideFg, Attrs: uv.AttrBold})

	for _, r := range m.sidebarRows() {
		if r.area.y >= dh {
			break
		}
		y := r.area.y
		x1 := sepX
		if r.session {
			m.drawSideRow(c, r, x1)
			continue
		}
		// shell 行：状态灯 + 序号 + 名字 + 活动/审批标记
		sel := m.focused() != nil && m.focused().shellID == r.shellID
		bg := colSideBg
		if sel {
			bg = colSideSel
		}
		c.fill(0, y, x1, 1, uv.Style{Bg: bg, Fg: colSideFg})
		// 树形连接线
		if r.last {
			c.set(0, y, "└", 1, uv.Style{Bg: bg, Fg: colWinBorder})
		} else {
			c.set(0, y, "├", 1, uv.Style{Bg: bg, Fg: colWinBorder})
		}
		sh := m.shellByID(r.sessionID, r.shellID)
		dot := "○"
		dotCol := colMuted
		if sh != nil && sh.Status == api.SessionRunning {
			dot = "●"
			dotCol = colOk
		}
		c.text(1, y, x1, dot, uv.Style{Bg: bg, Fg: dotCol})

		// 右端标记：活动优先，其次审批数
		right := x1 - 1
		if a, ok := m.activityFor(r.shellID); ok {
			tag := m.activityShort(a)
			tw := textWidth(tag)
			if right-tw >= 4 {
				fg := colInfo
				if a.src == "ai" {
					fg = colWarn
				}
				c.text(right-tw, y, x1, tag, uv.Style{Bg: bg, Fg: fg, Attrs: uv.AttrBold})
				right -= tw + 1
			}
		} else if n := m.shellApprovalCount(r.sessionID, r.shellID); n > 0 {
			tag := m.T("tui.sidebar.pendingTag", map[string]string{"count": strconv.Itoa(n)})
			tw := textWidth(tag)
			if right-tw >= 4 {
				c.text(right-tw, y, x1, tag, uv.Style{Bg: bg, Fg: colWarn, Attrs: uv.AttrBold})
				right -= tw + 1
			}
		}

		label := fmt.Sprintf("%d %s", shellIndex(sh), shellName(sh))
		c.text(3, y, right, truncateWidth(label, max(1, right-3)), uv.Style{Bg: bg, Fg: colSideFg})
	}
}

func (m *Model) drawSideRow(c *canvas, r sideRow, x1 int) {
	y := r.area.y
	bg := colSideHead
	c.fill(0, y, x1, 1, uv.Style{Bg: bg, Fg: colSideFg})
	arrow := "▾"
	if m.collapsed[r.sessionID] {
		arrow = "▸"
	}
	c.text(0, y, x1, arrow, uv.Style{Bg: bg, Fg: colAccent})

	s := m.sessionByID(r.sessionID)
	name := r.sessionID
	dot := "○"
	dotCol := colMuted
	if s != nil {
		if s.Name != "" {
			name = s.Name
		}
		if s.Status == api.SessionRunning {
			dot = "●"
			dotCol = colOk
		}
	}
	right := x1 - 1
	if s != nil && s.ApprovalMode {
		tag := m.T("tui.sidebar.reviewTag", nil)
		tw := textWidth(tag)
		if right-tw >= 4 {
			c.text(right-tw, y, x1, tag, uv.Style{Bg: bg, Fg: colWarn, Attrs: uv.AttrBold})
			right -= tw + 1
		}
	}
	c.text(right-1, y, x1, dot, uv.Style{Bg: bg, Fg: dotCol})
	c.text(2, y, right-1, truncateWidth(name, max(1, right-3)), uv.Style{Bg: bg, Fg: colSideFg, Attrs: uv.AttrBold})
}

func shellIndex(sh *api.Session) int {
	if sh == nil || sh.Index <= 0 {
		return 1
	}
	return sh.Index
}

// shellApprovalCount 是该 shell 上待审批的请求数。
func (m *Model) shellApprovalCount(sessionID, shellID string) int {
	n := 0
	for _, r := range m.approvals {
		if r.SessionID == sessionID && r.ShellID == shellID {
			n++
		}
	}
	return n
}

// truncateWidth 把字符串按显示宽度截断，超出时以 … 结尾。
func truncateWidth(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if textWidth(s) <= w {
		return s
	}
	g := uniseg.NewGraphemes(s)
	var b strings.Builder
	cur := 0
	for g.Next() {
		gw := g.Width()
		if cur+gw > w-1 {
			break
		}
		b.WriteString(g.Str())
		cur += gw
	}
	b.WriteString("…")
	return b.String()
}

// ---------------------------------------------------------------- 窗口

func (m *Model) drawWindow(c *canvas, w *win, focused bool) {
	r := w.rectArea()
	if r.empty() || r.w < 3 || r.h < 3 {
		return
	}

	// 投影：右下各偏移画一条暗色边。
	shadow := darken(blend(colWallTop, colWallBot, 0.5), 0.55)
	c.fill(r.x+2, r.y+r.h, r.w, 1, uv.Style{Bg: shadow})
	c.fill(r.x+r.w, r.y+1, 2, r.h, uv.Style{Bg: shadow})

	c.fill(r.x, r.y, r.w, r.h, uv.Style{Bg: colWinBody, Fg: colTitleFg})

	// 边框
	border := colWinBorder
	titleBg := colTitleIdle
	titleFg := colTitleFg
	if focused {
		border = colWinBorderOn
		titleBg = colTitleActive
		titleFg = colTitleFgOn
	}
	bs := uv.Style{Fg: border, Bg: colWinBody}
	c.set(r.x, r.y, "╭", 1, bs)
	c.set(r.x+r.w-1, r.y, "╮", 1, bs)
	c.set(r.x, r.y+r.h-1, "╰", 1, bs)
	c.set(r.x+r.w-1, r.y+r.h-1, "╯", 1, bs)
	for x := r.x + 1; x < r.x+r.w-1; x++ {
		c.set(x, r.y, "─", 1, bs)
		c.set(x, r.y+r.h-1, "─", 1, bs)
	}
	for y := r.y + 1; y < r.y+r.h-1; y++ {
		c.set(r.x, y, "│", 1, bs)
		c.set(r.x+r.w-1, y, "│", 1, bs)
	}

	m.drawTitlebar(c, w, focused, titleBg, titleFg)

	ct := w.content()
	if ct.w <= 0 || ct.h <= 0 {
		return
	}
	c.fill(ct.x, ct.y, ct.w, ct.h, uv.Style{Bg: colTermBg, Fg: colTermFg})
	switch {
	case w.err != nil && w.term == nil:
		c.text(ct.x+1, ct.y, ct.right(), m.T("tui.window.openFailed", nil), uv.Style{Bg: colTermBg, Fg: colDanger, Attrs: uv.AttrBold})
		c.text(ct.x+1, ct.y+1, ct.right(), w.err.Error(), uv.Style{Bg: colTermBg, Fg: colMuted})
	case w.term == nil:
		c.text(ct.x+1, ct.y, ct.right(), m.T("tui.window.loading", nil), uv.Style{Bg: colTermBg, Fg: colMuted})
	default:
		w.term.drawTile(c, ct, focused, m.blink)
		m.drawScrollIndicator(c, w, ct)
		m.drawReadOnlyBadge(c, w, ct)
	}

	// 右下角缩放把手
	c.set(r.x+r.w-2, r.y+r.h-2, "◢", 1, uv.Style{Fg: colWinBorder, Bg: colWinBody})
	c.set(r.x+r.w-3, r.y+r.h-2, "◣", 1, uv.Style{Fg: darken(colWinBorder, 0.35), Bg: colWinBody})
}

// drawTitlebar 画标题栏：左侧状态灯、中间标题、右侧三个按钮。
func (m *Model) drawTitlebar(c *canvas, w *win, focused bool, bg, fg colorRGBA) {
	row := w.titleRow()
	x0, x1 := w.x+1, w.x+w.w-1
	c.fill(x0, row, x1-x0, 1, uv.Style{Bg: bg, Fg: fg})

	dotCol := colMuted
	switch {
	case w.err != nil && w.term == nil:
		dotCol = colDanger
	case w.exited():
		dotCol = colMuted
	case focused:
		dotCol = colOk
	}
	x := x0 + 1
	c.text(x, row, x1, "●", uv.Style{Bg: bg, Fg: dotCol})
	x += 2

	// 右侧按钮：─ 最小化 / ▢ 最大化 / ✕ 关闭，鼠标悬停时高亮。
	minR, zoomR, closeR := w.btnRects()
	titleLimit := minR.x - 1
	drawBtn := func(r rect, glyph string, hoverBg colorRGBA) {
		st := uv.Style{Bg: bg, Fg: fg}
		if m.mouseIn(r) {
			st = uv.Style{Bg: hoverBg, Fg: colTitleFgOn, Attrs: uv.AttrBold}
		}
		c.fill(r.x, r.y, r.w, 1, uv.Style{Bg: st.Bg})
		c.text(r.x, r.y, r.x+r.w, glyph, st)
	}
	drawBtn(minR, "─", colAccent)
	zoomGlyph := "▢"
	if w.zoom {
		zoomGlyph = "❐"
	}
	drawBtn(zoomR, zoomGlyph, colAccent)
	drawBtn(closeR, "✕", colDanger)

	// 标题：优先显示 shell 自己设置的 OSC 标题，否则用 "会话:序号 · 名字"。
	title := m.windowLabel(w)
	if t := w.term.Title(); t != "" {
		title = t
	}
	if a, ok := m.activityFor(w.shellID); ok {
		tag := " " + m.activityText(a) + " "
		tw := textWidth(tag)
		if titleLimit-tw > x+4 {
			titleLimit -= tw
			fgTag := colInfo
			if a.src == "ai" {
				fgTag = colWarn
			}
			c.text(titleLimit, row, titleLimit+tw, tag, uv.Style{Bg: bg, Fg: fgTag, Attrs: uv.AttrBold})
		}
	}
	c.text(x, row, titleLimit, truncateWidth(title, max(1, titleLimit-x)), uv.Style{Bg: bg, Fg: fg, Attrs: uv.AttrBold})
}

// mouseIn 判断鼠标当前是否停在某个矩形区域内（用于按钮悬停高亮）。
func (m *Model) mouseIn(r rect) bool {
	return r.contains(m.mouseX, m.mouseY)
}

// drawScrollIndicator 在终端处于"回看历史"状态时画出提示条。
func (m *Model) drawScrollIndicator(c *canvas, w *win, ct rect) {
	if w.term == nil || w.term.ScrollOffset() <= 0 {
		return
	}
	txt := m.TCount("tui.scroll.indicator.one", "tui.scroll.indicator.other", w.term.ScrollOffset(), nil)
	tw := textWidth(txt)
	x := ct.right() - tw - 1
	if x < ct.x {
		return
	}
	st := uv.Style{Bg: colWarn, Fg: colWinBody, Attrs: uv.AttrBold}
	c.fill(x, ct.y, tw, 1, uv.Style{Bg: colWarn})
	c.text(x, ct.y, x+tw, txt, st)
}

// drawReadOnlyBadge 在只读窗口右上角标出"已退出 · 只读"。
func (m *Model) drawReadOnlyBadge(c *canvas, w *win, ct rect) {
	if !w.readOnly && !w.exited() {
		return
	}
	txt := " " + m.T("tui.badge.exited", nil) + " "
	if w.readOnly {
		txt = " " + m.T("tui.badge.readOnly", nil) + " "
	}
	tw := textWidth(txt)
	x := ct.right() - tw
	if x < ct.x {
		return
	}
	st := uv.Style{Bg: colChipBg, Fg: colMuted}
	c.fill(x, ct.y, tw, 1, uv.Style{Bg: colChipBg})
	c.text(x, ct.y, x+tw, txt, st)
}

// ---------------------------------------------------------------- 任务栏

func (m *Model) taskbarHelpRect() rect {
	label := " " + m.T("tui.taskbar.help", nil) + " "
	w := textWidth(label)
	if m.W < w+2 {
		return rect{}
	}
	return rect{m.W - w, m.H - 1, w, 1}
}

func (m *Model) taskbarApprovalRect() (rect, bool) {
	n := len(m.approvals)
	if n == 0 {
		return rect{}, false
	}
	label := " " + m.T("tui.taskbar.approvals", map[string]string{"count": strconv.Itoa(n)}) + " "
	w := textWidth(label)
	x := m.taskbarHelpRect().x - 1 - w
	if x < 12 {
		return rect{}, false
	}
	return rect{x, m.H - 1, w, 1}, true
}

func (m *Model) drawTaskbar(c *canvas) {
	y := m.H - 1
	if y < 0 {
		return
	}
	c.fill(0, y, m.W, 1, uv.Style{Bg: colBarBg})
	// 左侧连接状态
	connDot, connText := m.taskbarConnText()
	connCol := colOk
	if !m.connected {
		connCol = colDanger
	}
	c.text(0, y, m.W, connDot, uv.Style{Bg: colBarBg, Fg: connCol})
	c.text(1, y, m.W, connText, uv.Style{Bg: colBarBg, Fg: colBarDim})

	for _, chip := range m.taskbarChips() {
		w := m.findWin(chip.id)
		if w == nil {
			continue
		}
		bg := colChipBg
		fg := colChipFg
		if m.focused() == w && !w.min {
			bg = colChipOn
			fg = colBarBg
		} else if w.min {
			fg = colMuted
		}
		a := chip.area
		c.fill(a.x, a.y, a.w, 1, uv.Style{Bg: bg, Fg: fg})
		c.text(a.x+1, a.y, a.x+a.w-1, chip.text, uv.Style{Bg: bg, Fg: fg, Attrs: uv.AttrBold})
	}

	if r, ok := m.taskbarApprovalRect(); ok {
		st := uv.Style{Bg: colWarn, Fg: colWinBody, Attrs: uv.AttrBold}
		if m.showApprovals {
			st = uv.Style{Bg: colAccent, Fg: colTitleFgOn, Attrs: uv.AttrBold}
		}
		c.fill(r.x, r.y, r.w, 1, uv.Style{Bg: st.Bg})
		c.text(r.x, r.y, r.right(), " "+m.T("tui.taskbar.approvals", map[string]string{"count": strconv.Itoa(len(m.approvals))})+" ", st)
	}
	if hr := m.taskbarHelpRect(); !hr.empty() {
		st := uv.Style{Bg: colBarBg, Fg: colBarDim}
		if m.showHelp {
			st = uv.Style{Bg: colAccent, Fg: colTitleFgOn, Attrs: uv.AttrBold}
		}
		c.fill(hr.x, hr.y, hr.w, 1, uv.Style{Bg: st.Bg})
		c.text(hr.x, hr.y, hr.right(), " "+m.T("tui.taskbar.help", nil)+" ", st)
	}
}

// ---------------------------------------------------------------- 通知

func (m *Model) drawToasts(c *canvas) {
	if len(m.toasts) == 0 {
		return
	}
	d := m.deskRect()
	y := d.y + 1
	for _, t := range m.toasts {
		// 审批浮层/帮助打开时不叠在它们上面，但仍占位置。
		lines := toastLines(t, max(20, min(44, d.w-4)), m.lang)
		w := 0
		for _, l := range lines {
			w = max(w, textWidth(l))
		}
		w += 4
		h := len(lines) + 2
		x := d.right() - w - 1
		if x < d.x+1 || y+h >= d.bottom() {
			break
		}
		accent := colAccent
		switch t.level {
		case "warn":
			accent = colWarn
		case "error":
			accent = colDanger
		case "success":
			accent = colOk
		}
		bg := colTitleIdle
		// 阴影
		c.fill(x+1, y+1, w, h, uv.Style{Bg: hexColor("#05070d")})
		c.fill(x, y, w, h, uv.Style{Bg: bg})
		// 左侧色条
		c.fill(x, y, 1, h, uv.Style{Bg: accent})
		// 边框
		for i := 0; i < w; i++ {
			c.set(x+i, y, "─", 1, uv.Style{Fg: accent, Bg: bg})
			c.set(x+i, y+h-1, "─", 1, uv.Style{Fg: accent, Bg: bg})
		}
		c.set(x, y, "┏", 1, uv.Style{Fg: accent, Bg: bg})
		c.set(x+w-1, y, "┓", 1, uv.Style{Fg: accent, Bg: bg})
		c.set(x, y+h-1, "┗", 1, uv.Style{Fg: accent, Bg: bg})
		c.set(x+w-1, y+h-1, "┛", 1, uv.Style{Fg: accent, Bg: bg})
		for i, l := range lines {
			st := uv.Style{Bg: bg, Fg: colChipFg}
			if i == 0 {
				st = uv.Style{Bg: bg, Fg: accent, Attrs: uv.AttrBold}
			}
			c.text(x+2, y+1+i, x+w-1, l, st)
		}
		y += h
	}
}

// toastLines 把标题与消息折成浮层里的若干行。
func toastLines(t toast, width int, lang string) []string {
	lines := []string{}
	if t.title != "" {
		lines = append(lines, truncateWidth(t.title, width))
	}
	for _, raw := range strings.Split(t.message, "\n") {
		for _, l := range wrapWidth(raw, width) {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		lines = []string{T(lang, "tui.toast.empty", nil)}
	}
	if len(lines) > 6 {
		lines = append(lines[:6], "…")
	}
	return lines
}

// wrapWidth 按显示宽度把一行折成多行。
func wrapWidth(s string, width int) []string {
	if width <= 0 {
		return []string{s}
	}
	if textWidth(s) <= width {
		return []string{s}
	}
	var out []string
	var b strings.Builder
	cur := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		gw := g.Width()
		if cur+gw > width {
			out = append(out, b.String())
			b.Reset()
			cur = 0
		}
		b.WriteString(g.Str())
		cur += gw
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// ---------------------------------------------------------------- 浮层边框

// drawBox 画一个带标题的浮层框，返回内部可用区域（去掉边框和标题行）。
func drawBox(c *canvas, x, y, w, h int, title string, accent colorRGBA) rect {
	bg := colTitleIdle
	c.fill(x+2, y+1, w, h, uv.Style{Bg: hexColor("#05070d")})
	c.fill(x, y, w, h, uv.Style{Bg: bg, Fg: colBarFg})
	bs := uv.Style{Fg: accent, Bg: bg}
	c.set(x, y, "╭", 1, bs)
	c.set(x+w-1, y, "╮", 1, bs)
	c.set(x, y+h-1, "╰", 1, bs)
	c.set(x+w-1, y+h-1, "╯", 1, bs)
	for i := x + 1; i < x+w-1; i++ {
		c.set(i, y, "─", 1, bs)
		c.set(i, y+h-1, "─", 1, bs)
	}
	for i := y + 1; i < y+h-1; i++ {
		c.set(x, i, "│", 1, bs)
		c.set(x+w-1, i, "│", 1, bs)
	}
	if title != "" {
		c.text(x+2, y, x+w-2, " "+title+" ", uv.Style{Bg: bg, Fg: accent, Attrs: uv.AttrBold})
	}
	return rect{x + 1, y + 1, w - 2, h - 2}
}

// centeredBox 计算居中的浮层外框。
func centeredBox(d rect, w, h int) (int, int) {
	if w > d.w-2 {
		w = d.w - 2
	}
	if h > d.h-2 {
		h = d.h - 2
	}
	x := d.x + (d.w-w)/2
	y := d.y + (d.h-h)/2
	if x < d.x {
		x = d.x
	}
	if y < d.y {
		y = d.y
	}
	return x, y
}

// ---------------------------------------------------------------- 帮助浮层

// helpLine is one rendered row of the help overlay. Muted rows are the
// closing notes; styling is decided by this flag rather than by matching the
// text, which changes with the language.
type helpLine struct {
	text  string
	muted bool
}

// helpEntries is the key column of the help overlay. The key name itself
// (Ctrl+Q, F4, ...) is a literal; labelKey is set for the one row whose first
// column is a word (typing). descKey names the catalog entry describing it.
var helpEntries = []struct {
	label    string
	labelKey string
	descKey  string
}{
	{labelKey: "tui.help.label.typing", descKey: "tui.help.desc.typing"},
	{label: "Ctrl+Q", descKey: "tui.help.desc.quit"},
	{label: "F1 / Esc", descKey: "tui.help.desc.help"},
	{label: "F2", descKey: "tui.help.desc.minimize"},
	{label: "F3", descKey: "tui.help.desc.newShell"},
	{label: "F4", descKey: "tui.help.desc.closeWindow"},
	{label: "F5", descKey: "tui.help.desc.newSession"},
	{label: "F6 / Ctrl+Tab", descKey: "tui.help.desc.cycle"},
	{label: "F7", descKey: "tui.help.desc.sidebar"},
	{label: "F8", descKey: "tui.help.desc.approvals"},
	{label: "F9", descKey: "tui.help.desc.rename"},
	{label: "F10", descKey: "tui.help.desc.terminate"},
	{label: "F12", descKey: "tui.help.desc.language"},
	{label: "Ctrl+W", descKey: "tui.help.desc.deleteShell"},
	{label: "Ctrl+←→↑↓", descKey: "tui.help.desc.move"},
	{label: "Shift+←→↑↓", descKey: "tui.help.desc.resize"},
	{label: "Ctrl+End", descKey: "tui.help.desc.liveView"},
}

// helpKeyCol is the display width of the key column in the help overlay.
const helpKeyCol = 14

// padKey pads a key label to helpKeyCol columns (at least one space).
func padKey(s string) string {
	if d := helpKeyCol - textWidth(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s + " "
}

// helpLines builds the help overlay's rows in lang.
func helpLines(lang string) []helpLine {
	t := func(key string) string { return T(lang, key, nil) }
	lines := []helpLine{
		{text: " " + t("tui.help.header")},
		{},
	}
	for _, e := range helpEntries {
		label := e.label
		if e.labelKey != "" {
			label = t(e.labelKey)
		}
		lines = append(lines, helpLine{text: " " + padKey(label) + t(e.descKey)})
	}
	lines = append(lines,
		helpLine{},
		helpLine{text: " " + t("tui.help.mouse.intro")},
		helpLine{text: "       " + t("tui.help.mouse.titleButtons")},
		helpLine{text: "       " + t("tui.help.mouse.taskbar")},
		helpLine{text: "       " + t("tui.help.mouse.sidebar")},
		helpLine{},
		helpLine{text: " " + t("tui.help.footer.closeOnly"), muted: true},
		helpLine{text: " " + t("tui.help.footer.reopen"), muted: true},
		helpLine{text: " " + t("tui.help.footer.dismiss"), muted: true},
	)
	return lines
}

func (m *Model) helpLines() []helpLine { return helpLines(m.lang) }

func (m *Model) helpBox() rect {
	lines := m.helpLines()
	w := 0
	for _, l := range lines {
		w = max(w, textWidth(l.text))
	}
	w += 4
	h := len(lines) + 2
	x, y := centeredBox(m.deskRect(), w, h)
	return rect{x, y, min(w, max(1, m.deskRect().w)), min(h, max(1, m.deskRect().h))}
}

func (m *Model) drawHelp(c *canvas) {
	d := m.deskRect()
	lines := m.helpLines()
	w := 0
	for _, l := range lines {
		w = max(w, textWidth(l.text))
	}
	w += 4
	h := len(lines) + 2
	x, y := centeredBox(d, w, h)
	if w > d.w || h > d.h || w < 10 || h < 4 {
		return
	}
	c.dimAll(0.45)
	inner := drawBox(c, x, y, w, h, m.T("tui.help.title", nil), colAccent)
	for i, l := range lines {
		if i >= inner.h {
			break
		}
		st := uv.Style{Bg: colTitleIdle, Fg: colChipFg}
		switch {
		case i == 0:
			st = uv.Style{Bg: colTitleIdle, Fg: colAccent, Attrs: uv.AttrBold}
		case l.muted:
			st = uv.Style{Bg: colTitleIdle, Fg: colMuted}
		}
		c.text(inner.x+1, inner.y+i, inner.right(), l.text, st)
	}
}

// ---------------------------------------------------------------- 审批浮层

func (m *Model) approvalsBox() rect {
	d := m.deskRect()
	w := min(72, max(36, d.w-8))
	h := min(len(m.approvals)+8, max(10, d.h-4))
	x, y := centeredBox(d, w, h)
	return rect{x, y, w, h}
}

// approvalRowAt 返回鼠标所在行对应的审批项下标。
// approvalListTop 是审批浮层里第一项所在的行（表头下面一行）。
func (m *Model) approvalListTop() int { return m.approvalsBox().y + 2 }

// approvalRowAt 返回鼠标所在行对应的审批项下标。
func (m *Model) approvalRowAt(y int) (int, bool) {
	top := m.approvalListTop()
	i := y - top
	if i < 0 || i >= len(m.approvals) {
		return 0, false
	}
	return i, true
}

func (m *Model) drawApprovals(c *canvas) {
	d := m.deskRect()
	if d.w < 20 || d.h < 8 {
		return
	}
	c.dimAll(0.45)
	b := m.approvalsBox()
	inner := drawBox(c, b.x, b.y, b.w, b.h, m.T("tui.approvals.title", map[string]string{"count": strconv.Itoa(len(m.approvals))}), colWarn)

	// inner 的行：表头、列表、分隔行、详情、提示。
	hintY := inner.y + inner.h - 1
	detailY := hintY - 1
	sepY := detailY - 1
	listTop := inner.y + 1
	visible := sepY - listTop
	if visible < 1 {
		visible = 1
	}

	head := m.T("tui.approvals.header", nil)
	c.text(inner.x, inner.y, inner.right(), truncateWidth(head, inner.w), uv.Style{Bg: colTitleIdle, Fg: colBarDim, Attrs: uv.AttrBold})

	if len(m.approvals) == 0 {
		c.text(inner.x+2, listTop, inner.right(), m.T("tui.approvals.empty", nil), uv.Style{Bg: colTitleIdle, Fg: colMuted})
	} else {
		// 只画能放下的部分，围绕选中项滚动。
		top := 0
		if m.approvalSel >= visible {
			top = m.approvalSel - visible + 1
		}
		whoCol := inner.x + inner.w/4
		for i := top; i < len(m.approvals) && i-top < visible; i++ {
			req := m.approvals[i]
			y := listTop + i - top
			bg := colTitleIdle
			if i == m.approvalSel {
				bg = colSideSel
			}
			c.fill(inner.x, y, inner.w, 1, uv.Style{Bg: bg})
			marker := "  "
			if i == m.approvalSel {
				marker = "▸ "
			}
			who := m.approvalTarget(req)
			c.text(inner.x, y, whoCol, marker+truncateWidth(who, max(1, whoCol-inner.x-1)), uv.Style{Bg: bg, Fg: colAccent})
			need := m.T("tui.approvals.people", map[string]string{"count": strconv.Itoa(max(req.Need, 1))})
			nx := inner.right() - textWidth(need)
			c.text(nx, y, inner.right(), need, uv.Style{Bg: bg, Fg: colWarn, Attrs: uv.AttrBold})
			c.text(whoCol, y, nx-1, truncateWidth(m.reqSummary(req), max(1, nx-whoCol-2)), uv.Style{Bg: bg, Fg: colSideFg})
		}
	}

	// 分隔行 + 详情：选中项的来源与完整摘要。
	for x := inner.x; x < inner.right(); x++ {
		c.set(x, sepY, "─", 1, uv.Style{Bg: colTitleIdle, Fg: colWinBorder})
	}
	if m.approvalSel >= 0 && m.approvalSel < len(m.approvals) {
		req := m.approvals[m.approvalSel]
		need := max(req.Need, 1)
		line := m.TCount("tui.approvals.detail.one", "tui.approvals.detail.other", need, map[string]string{
			"source": req.Source,
			"kind":   m.approvalKindLabel(req),
		})
		c.text(inner.x, detailY, inner.right(), truncateWidth(line, inner.w), uv.Style{Bg: colTitleIdle, Fg: colBarDim})
		// 摘要已经在列表里显示；详情行只补充来源与类型，空间更大时再写全文。
		_ = req
	} else {
		c.text(inner.x+1, detailY, inner.right(), m.T("tui.approvals.refreshHint", nil), uv.Style{Bg: colTitleIdle, Fg: colMuted})
	}
	hint := m.T("tui.approvals.hint", nil)
	c.text(inner.x, hintY, inner.right(), truncateWidth(hint, inner.w), uv.Style{Bg: colTitleIdle, Fg: colMuted})
}

// approvalTarget 是审批项所属的 "会话名:序号" 标签。
func (m *Model) approvalTarget(req approval.Request) string {
	who := req.SessionID
	if s := m.sessionByID(req.SessionID); s != nil && s.Name != "" {
		who = s.Name
	}
	if req.ShellID != "" {
		if sh := m.shellByID(req.SessionID, req.ShellID); sh != nil {
			who += fmt.Sprintf(":%d", shellIndex(sh))
		}
	}
	return who
}

func (m *Model) reqSummary(req approval.Request) string {
	if req.Summary != "" {
		return req.Summary
	}
	if req.Text != "" {
		return req.Text
	}
	if len(req.Keys) > 0 {
		return "keys: " + strings.Join(req.Keys, " ")
	}
	return m.T("tui.approvals.noSummary", nil)
}

// approvalKindLabel names what a queued request will do. The file_* and
// forward_* kinds use the Web UI's review.kind.* entries (same key, same
// translation); kinds without an entry — extension and profile changes — fall
// back to their wire name, which is a protocol word, not interface copy.
func (m *Model) approvalKindLabel(req approval.Request) string {
	switch req.Kind {
	case "", approval.KindShellInput:
		return m.T("tui.approvals.kind.shellInput", nil)
	case approval.KindFileWrite:
		return m.T("review.kind.fileWrite", nil)
	case approval.KindFileDelete:
		return m.T("review.kind.fileDelete", nil)
	case approval.KindFileRename:
		return m.T("review.kind.fileRename", nil)
	case approval.KindFileMkdir:
		return m.T("review.kind.fileMkdir", nil)
	case approval.KindFilePerm:
		return m.T("review.kind.filePerm", nil)
	case approval.KindFileLink:
		return m.T("review.kind.fileLink", nil)
	case approval.KindFileTruncate:
		return m.T("review.kind.fileTruncate", nil)
	case approval.KindForwardOpen:
		return m.T("review.kind.forwardOpen", nil)
	case approval.KindForwardClose:
		return m.T("review.kind.forwardClose", nil)
	}
	return string(req.Kind)
}

// ---------------------------------------------------------------- 对话框

func (m *Model) drawDialog(c *canvas) {
	d := m.deskRect()
	dlg := m.dialog
	var w, h int
	if len(dlg.fields) == 0 {
		w = 60
		for _, l := range dlg.prompt {
			w = max(w, textWidth(l)+6)
		}
		h = len(dlg.prompt) + 5
	} else {
		w = 64
		for i, l := range dlg.labels {
			w = max(w, textWidth(l)+textWidth(dlg.fields[i])+10)
		}
		h = len(dlg.labels) + 5
	}
	w = min(w, max(20, d.w-4))
	h = min(h, max(6, d.h-2))
	x, y := centeredBox(d, w, h)
	if w < 12 || h < 5 {
		return
	}
	c.dimAll(0.45)
	accent := colAccent
	if len(dlg.fields) == 0 {
		accent = colDanger
	}
	inner := drawBox(c, x, y, w, h, dlg.title, accent)

	if len(dlg.fields) == 0 {
		for i, l := range dlg.prompt {
			st := uv.Style{Bg: colTitleIdle, Fg: colBarFg}
			if i == 0 {
				st = uv.Style{Bg: colTitleIdle, Fg: colDanger, Attrs: uv.AttrBold}
			}
			c.text(inner.x+1, inner.y+i, inner.right(), truncateWidth(l, inner.w-2), st)
		}
		hint := m.T("tui.dialog.confirmHint", nil)
		c.text(inner.x+1, inner.y+inner.h-1, inner.right(), truncateWidth(hint, inner.w-2), uv.Style{Bg: colTitleIdle, Fg: colMuted})
		return
	}

	for i, label := range dlg.labels {
		y := inner.y + i
		c.text(inner.x+1, y, inner.right(), label, uv.Style{Bg: colTitleIdle, Fg: colBarDim})
		fx := inner.x + 1 + textWidth(label) + 2
		if fx > inner.right()-2 {
			continue
		}
		fw := inner.right() - fx - 1
		st := uv.Style{Bg: colWinBody, Fg: colBarFg}
		if i == dlg.focus {
			st = uv.Style{Bg: colSideSel, Fg: colTitleFgOn, Attrs: uv.AttrBold}
		}
		c.fill(fx, y, fw, 1, uv.Style{Bg: st.Bg})
		val := dlg.fields[i]
		if i == dlg.focus {
			val += "▏"
		}
		c.text(fx+1, y, fx+fw-1, truncateWidth(val, max(1, fw-2)), st)
	}
	hint := m.T("tui.dialog.formHint", nil)
	c.text(inner.x+1, inner.y+inner.h-1, inner.right(), truncateWidth(hint, inner.w-2), uv.Style{Bg: colTitleIdle, Fg: colMuted})
}
