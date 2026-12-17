package tui

import (
	"image/color"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

// ---------------------------------------------------------------- 颜色工具

// colorRGBA 只是为了让绘制函数的签名短一点。
type colorRGBA = color.RGBA

// rgb 把 0xRRGGBB 转成 color.RGBA。
func rgb(v uint32) color.RGBA {
	return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

func hexColor(s string) color.RGBA {
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 {
		return color.RGBA{}
	}
	var v uint32
	for i := 0; i < 6; i++ {
		c := s[i]
		var d uint32
		switch {
		case c >= '0' && c <= '9':
			d = uint32(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint32(c-'A') + 10
		default:
			return color.RGBA{}
		}
		v = v<<4 | d
	}
	return rgb(v)
}

// asRGBA 把任意 color.Color 统一成 color.RGBA。
func asRGBA(c color.Color) (color.RGBA, bool) {
	if c == nil {
		return color.RGBA{}, false
	}
	switch v := c.(type) {
	case color.RGBA:
		return v, true
	case color.RGBA64:
		return color.RGBA{R: uint8(v.R >> 8), G: uint8(v.G >> 8), B: uint8(v.B >> 8), A: uint8(v.A >> 8)}, true
	}
	r, g, b, a := c.RGBA()
	return color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: uint8(a >> 8)}, true
}

// blend 在两个颜色之间线性插值，t=0 返回 a，t=1 返回 b。
func blend(a, b color.RGBA, t float64) color.RGBA {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	mix := func(x, y uint8) uint8 {
		return uint8(float64(x) + (float64(y)-float64(x))*t + 0.5)
	}
	return color.RGBA{R: mix(a.R, b.R), G: mix(a.G, b.G), B: mix(a.B, b.B), A: 0xff}
}

// darken 把颜色压暗，f=0 原色，f=1 纯黑。
func darken(c color.RGBA, f float64) color.RGBA {
	if f < 0 {
		f = 0
	}
	if f > 1 {
		f = 1
	}
	k := 1 - f
	return color.RGBA{R: uint8(float64(c.R) * k), G: uint8(float64(c.G) * k), B: uint8(float64(c.B) * k), A: 0xff}
}

// ---------------------------------------------------------------- 配色

var (
	colWallTop  = hexColor("#070b18")
	colWallBot  = hexColor("#141c36")
	colWallDot  = hexColor("#22305a")
	colWallText = hexColor("#2d3d68")

	colBarBg  = hexColor("#101a30")
	colBarFg  = hexColor("#c0caf5")
	colBarDim = hexColor("#5a648c")
	colAccent = hexColor("#7aa2f7")

	colSideBg   = hexColor("#0a0f1c")
	colSideHead = hexColor("#16203a")
	colSideSel  = hexColor("#1d2a4a")
	colSideFg   = hexColor("#c0caf5")
	colSideDim  = hexColor("#5a648c")

	colWinBody     = hexColor("#0d1220")
	colWinBorder   = hexColor("#3b4261")
	colWinBorderOn = hexColor("#7aa2f7")
	colTitleIdle   = hexColor("#1a2138")
	colTitleActive = hexColor("#2c4480")
	colTitleFg     = hexColor("#8f9bb8")
	colTitleFgOn   = hexColor("#ffffff")

	colTermBg = hexColor("#0b0f1a")
	colTermFg = hexColor("#d7e0f5")

	colChipBg = hexColor("#1a2440")
	colChipOn = hexColor("#7aa2f7")
	colChipFg = hexColor("#a9b1d6")

	colOk     = hexColor("#9ece6a")
	colWarn   = hexColor("#e0af68")
	colDanger = hexColor("#f7768e")
	colMuted  = hexColor("#565f89")
	colInfo   = hexColor("#7dcfff")
)

// ---------------------------------------------------------------- 画布

// canvas 是一个整屏的字符单元格缓冲。它实现了 ultraviolet.Screen，
// 因此终端模拟器可以直接把内容画到指定的矩形区域里，最后统一渲染成
// 带样式的 ANSI 字符串交给 bubbletea 输出。
type canvas struct {
	buf  *uv.Buffer
	w, h int
}

func newCanvas(w, h int) *canvas {
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	return &canvas{buf: uv.NewBuffer(w, h), w: w, h: h}
}

// 以下是 uv.Screen 接口的实现。
func (c *canvas) Bounds() uv.Rectangle          { return c.buf.Bounds() }
func (c *canvas) CellAt(x, y int) *uv.Cell      { return c.buf.CellAt(x, y) }
func (c *canvas) SetCell(x, y int, cl *uv.Cell) { c.buf.SetCell(x, y, cl) }
func (c *canvas) WidthMethod() uv.WidthMethod   { return ansi.GraphemeWidth }

func (c *canvas) render() string { return c.buf.Render() }

func (c *canvas) in(x, y int) bool {
	return x >= 0 && y >= 0 && x < c.w && y < c.h
}

// set 在 (x,y) 写入一个（可能是宽字符的）字形。
func (c *canvas) set(x, y int, s string, w int, st uv.Style) {
	if !c.in(x, y) {
		return
	}
	if w <= 0 {
		w = 1
	}
	cell := uv.Cell{Content: s, Width: w, Style: st}
	c.buf.SetCell(x, y, &cell)
}

// fill 用空格 + 样式铺满一个矩形。
func (c *canvas) fill(x, y, w, h int, st uv.Style) {
	cell := uv.Cell{Content: " ", Width: 1, Style: st}
	for yy := y; yy < y+h; yy++ {
		if yy < 0 || yy >= c.h {
			continue
		}
		for xx := x; xx < x+w; xx++ {
			if xx < 0 || xx >= c.w {
				continue
			}
			c.buf.SetCell(xx, yy, &cell)
		}
	}
}

// text 在 (x,y) 处写入一段文本，超出 limit 的部分被截断，返回结束位置。
func (c *canvas) text(x, y, limit int, s string, st uv.Style) int {
	if y < 0 || y >= c.h {
		return x
	}
	if limit > c.w {
		limit = c.w
	}
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		str := g.Str()
		w := g.Width()
		if w <= 0 {
			continue
		}
		if x+w > limit {
			break
		}
		if x >= 0 {
			cell := uv.Cell{Content: str, Width: w, Style: st}
			c.buf.SetCell(x, y, &cell)
		}
		x += w
	}
	return x
}

// dimAll 把整块画布压暗，用于模态浮层的背景。
func (c *canvas) dimAll(f float64) {
	for y := 0; y < c.h; y++ {
		for x := 0; x < c.w; x++ {
			cell := c.buf.CellAt(x, y)
			if cell == nil {
				continue
			}
			nc := *cell
			if bg, ok := asRGBA(nc.Style.Bg); ok {
				nc.Style.Bg = darken(bg, f)
			}
			if fg, ok := asRGBA(nc.Style.Fg); ok {
				nc.Style.Fg = darken(fg, f)
			}
			c.buf.SetCell(x, y, &nc)
		}
	}
}

func clampInt(v, lo, hi int) int {
	if hi < lo {
		hi = lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
