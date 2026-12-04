//go:build windows

package ui

// The canvas is the part of the window that shows the pages. Painting takes
// the tiles that the cache holds and asks for the ones that are missing, so
// it never waits for a page to be drawn: until a tile is there the page
// shows a rough picture of itself, or white.

import (
	"math"
	"unsafe"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/tiles"
	"github.com/mevdschee/pdf4win/internal/view"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

// dib is a tile: a bitmap that Windows holds, outside the memory of Go.
type dib struct {
	h    uintptr
	w, y int
}

func (d *dib) Free() { procDeleteObject.Call(d.h) }

func allocDIB(w, h int) (tiles.Bitmap, []byte, int) {
	bmp, pix := newDIB(w, h)
	if bmp == 0 {
		return nil, nil, 0
	}
	return &dib{bmp, w, h}, pix, w * 4
}

type canvas struct {
	a   *App
	ctl *ui.Control

	wants []tiles.Want
	mem   uintptr // a device context to copy tiles from
	shift int     // the scroll bar counts in units of 1<<shift pixels

	mouse   mouseState
	tool    toolState   // what a tool is drawing
	editor  editorState // the edit box over a field of a form
	wheel   int         // what is left of a turn of the wheel
	wheelH  int
	cursor  uintptr
	hovered string // the link under the mouse
	message string // shown instead of pages
}

func newCanvas(a *App) *canvas {
	c := &canvas{a: a}
	c.ctl = ui.NewControl(a.wnd, ui.OptsControl().
		ClassName("Pdf4WinPages").
		ClassStyle(co.CS_DBLCLKS).
		ClassCursor(win.HCURSOR(0)).
		Style(co.WS_CHILD|co.WS_VISIBLE|co.WS_VSCROLL|co.WS_HSCROLL|co.WS_CLIPCHILDREN|co.WS_TABSTOP).
		ExStyle(co.WS_EX_LEFT).
		Size(400, 300))
	c.events()
	return c
}

func (c *canvas) Hwnd() win.HWND { return c.ctl.Hwnd() }

func (c *canvas) events() {
	on := c.ctl.On()
	on.WmEraseBkgnd(func(_ ui.WmEraseBkgnd) int { return 1 })
	on.WmPaint(c.paint)
	on.WmSize(func(p ui.WmSize) { c.resized() })
	on.WmGetDlgCode(func(_ ui.WmGetDlgCode) co.DLGC { return co.DLGC_WANTALLKEYS | co.DLGC_WANTARROWS | co.DLGC_WANTCHARS })
	on.WmKeyDown(func(p ui.WmKey) {
		if !c.a.key(p.VirtualKeyCode()) {
			c.a.keyDown(p.VirtualKeyCode())
		}
	})
	on.WmSetFocus(func(_ ui.WmSetFocus) {})
	on.WmVScroll(func(p ui.WmScroll) { c.scrollBar(false, p.Request()) })
	on.WmHScroll(func(p ui.WmScroll) { c.scrollBar(true, p.Request()) })
	on.Wm(wmMouseWheel, func(p ui.Wm) uintptr {
		c.wheelTurn(int(int16(p.WParam>>16)), false, uint16(p.WParam)&0x0008 != 0, uint16(p.WParam)&0x0004 != 0, screenPoint(p.LParam))
		return 0
	})
	on.Wm(wmMouseHWheel, func(p ui.Wm) uintptr {
		c.wheelTurn(int(int16(p.WParam>>16)), true, false, false, screenPoint(p.LParam))
		return 0
	})
	on.WmSetCursor(func(p ui.WmSetCursor) bool {
		if p.Hwnd() != c.Hwnd() || p.Raw.LParam.LoWord() != 1 { // HTCLIENT
			return c.Hwnd().DefWindowProc(co.WM_SETCURSOR, p.Raw.WParam, p.Raw.LParam) != 0
		}
		cur := c.cursor
		if cur == 0 {
			cur = loadCursor(idcArrow)
		}
		procSetCursor.Call(cur)
		return true
	})
	c.mouseEvents()
	c.editorEvents()
}

func screenPoint(l win.LPARAM) win.POINT {
	return win.POINT{X: int32(int16(uint32(l))), Y: int32(int16(uint32(l) >> 16))}
}

// doc is the document that is shown, when it has pages.
func (c *canvas) doc() *document {
	if d := c.a.doc(); d != nil && d.doc != nil && d.v != nil {
		return d
	}
	return nil
}

func (c *canvas) redraw() { invalidate(c.Hwnd()) }

// resized tells the view the size of the window and sets the scroll bars.
func (c *canvas) resized() {
	rc, _ := c.Hwnd().GetClientRect()
	if d := c.doc(); d != nil && rc.Right > 0 && rc.Bottom > 0 {
		d.v.SetViewport(int(rc.Right), int(rc.Bottom))
	}
	c.updateScroll()
	c.placeEditor()
	c.redraw()
}

type scrollInfo struct {
	size, mask    uint32
	min, max      int32
	page          uint32
	pos, trackPos int32
}

const (
	sifRange           = 0x0001
	sifPage            = 0x0002
	sifPos             = 0x0004
	sifDisableNoScroll = 0x0008
	sifTrackPos        = 0x0010
	sbHorz             = 0
	sbVert             = 1
)

// updateScroll sets the scroll bars to where the view is. The vertical one
// is always there, so that the pages do not jump sideways when it comes and
// goes; a very long document is counted in steps of more than a pixel,
// because a scroll bar counts in 32 bits.
func (c *canvas) updateScroll() {
	h := c.Hwnd()
	d := c.doc()
	set := func(bar uintptr, size, page, pos int, keep bool) {
		si := scrollInfo{mask: sifRange | sifPage | sifPos, max: int32(max(size-1, 0) >> c.shift), page: uint32(page >> c.shift), pos: int32(pos >> c.shift)}
		if keep {
			si.mask |= sifDisableNoScroll
		}
		si.size = uint32(unsafe.Sizeof(si))
		procSetScrollInfo.Call(uintptr(h), bar, uintptr(unsafe.Pointer(&si)), 1)
	}
	if d == nil { // the home page has nothing to scroll
		c.shift = 0
		set(sbVert, 0, 1, 0, false)
		set(sbHorz, 0, 1, 0, false)
		return
	}
	cw, ch := d.v.Canvas()
	vw, vh := d.v.Viewport()
	c.shift = 0
	for ch>>c.shift > 1<<30 {
		c.shift++
	}
	// The vertical bar stays when there is nothing to scroll, so that the
	// pages do not jump sideways when it comes and goes; a presentation has
	// no bars at all.
	set(sbVert, ch, vh, d.v.Y, !c.a.full.presentation)
	set(sbHorz, cw, vw, d.v.X, false)
}

func (c *canvas) scrollBar(horizontal bool, req co.SB_REQ) {
	d := c.doc()
	if d == nil {
		return
	}
	vw, vh := d.v.Viewport()
	line := int(px(48))
	bar, page, pos := uintptr(sbVert), vh, d.v.Y
	if horizontal {
		bar, page, pos = sbHorz, vw, d.v.X
	}
	switch req {
	case co.SB_REQ_LINEUP:
		pos -= line
	case co.SB_REQ_LINEDOWN:
		pos += line
	case co.SB_REQ_PAGEUP:
		pos -= page * 9 / 10
	case co.SB_REQ_PAGEDOWN:
		pos += page * 9 / 10
	case co.SB_REQ_TOP:
		pos = 0
	case co.SB_REQ_BOTTOM:
		pos = 1 << 40
	case co.SB_REQ_THUMBTRACK, co.SB_REQ_THUMBPOSITION:
		si := scrollInfo{mask: sifTrackPos}
		si.size = uint32(unsafe.Sizeof(si))
		procGetScrollInfo.Call(uintptr(c.Hwnd()), bar, uintptr(unsafe.Pointer(&si)))
		pos = int(si.trackPos) << c.shift
	default:
		return
	}
	if horizontal {
		d.v.ScrollTo(pos, d.v.Y)
	} else {
		d.v.ScrollTo(d.v.X, pos)
	}
	c.a.scrolled()
}

// wheelTurn handles the mouse wheel: scrolling, with Shift sideways, and
// with Ctrl zooming around the mouse.
func (c *canvas) wheelTurn(delta int, horizontal, ctrl, shift bool, at win.POINT) {
	d := c.doc()
	if d == nil {
		return
	}
	if ctrl {
		c.Hwnd().ScreenToClientPt(&at)
		zoom := d.v.Zoom() * math.Pow(1.2, float64(delta)/120)
		d.v.SetZoom(zoom, int(at.X), int(at.Y))
		c.a.zoomed()
		return
	}
	lines := uint32(3)
	procSystemParametersInfoW.Call(spiGetWheelLines, 0, uintptr(unsafe.Pointer(&lines)), 0)
	step := int(px(40)) * int(lines)
	_, vh := d.v.Viewport()
	if lines > 100 { // WHEEL_PAGESCROLL
		step = vh * 9 / 10
	}
	if horizontal || shift {
		c.wheelH += delta * step
		move := c.wheelH / 120
		c.wheelH -= move * 120
		if !horizontal {
			move = -move
		}
		d.v.ScrollBy(move, 0)
	} else {
		c.wheel += delta * step
		move := c.wheel / 120
		c.wheel -= move * 120
		d.v.ScrollBy(0, -move)
	}
	c.a.scrolled()
}

// wholeScale is the scale of the rough picture of a page: its long side is
// 192 pixels at 96 DPI. The thumbnails use the same pictures.
func wholeScale(size engine.Size) float64 {
	return float64(px(192)) / max(size.W, size.H, 1)
}

// wholeWant asks for the rough picture of a page.
func wholeWant(d *document, page int) tiles.Want {
	size := d.doc.PageSize(page)
	scale := wholeScale(size)
	if d.v.Turn()&1 == 1 {
		size.W, size.H = size.H, size.W
	}
	return tiles.Want{
		Key: tiles.Key{Doc: d.gen, Page: page, Scale: scale, Turn: d.v.Turn(), X: tiles.Whole, Y: tiles.Whole},
		Doc: d.doc, W: max(1, int(math.Round(size.W*scale))), H: max(1, int(math.Round(size.H*scale))),
	}
}

const (
	notSrcCopy   = 0x00330008
	colorOnColor = 3
)

func (c *canvas) paint() {
	h := c.Hwnd()
	var ps win.PAINTSTRUCT
	hdcW, err := h.BeginPaint(&ps)
	if err != nil {
		return
	}
	defer h.EndPaint(&ps)
	rc, _ := h.GetClientRect()
	if rc.Right <= 0 || rc.Bottom <= 0 {
		return
	}
	buf := newBuffer(uintptr(hdcW), rc.Right, rc.Bottom)
	hdc := buf.hdc
	around := colors.workspace
	if c.a.full.presentation { // nothing but the page, as on a projector
		around = 0
	}
	fillRect(hdc, &rc, around)
	c.wants = c.wants[:0]
	d := c.doc()
	switch {
	case d != nil:
		c.paintPages(hdc, d, rc)
	case c.a.doc() != nil:
		c.paintMessage(hdc, rc, c.a.doc())
	default:
		c.a.home.paint(hdc, rc)
	}
	buf.blit(uintptr(hdcW), 0, 0)
	c.a.wantTiles()
}

// paintMessage shows why there are no pages: the file is being read, or it
// could not be.
func (c *canvas) paintMessage(hdc uintptr, rc win.RECT, d *document) {
	text := "Opening " + d.name + "..."
	if d.err != nil {
		text = "Could not open " + d.name + "\n\n" + d.err.Error()
	}
	old, _, _ := procSelectObject.Call(hdc, uiFont(20, 0))
	box := win.RECT{Left: px(40), Top: rc.Bottom/2 - px(60), Right: rc.Right - px(40), Bottom: rc.Bottom}
	drawText(hdc, text, box, dtCenter|dtWordBreak, colors.textDim)
	procSelectObject.Call(hdc, old)
}

func (c *canvas) paintPages(hdc uintptr, d *document, rc win.RECT) {
	if c.mem == 0 {
		c.mem, _, _ = procCreateCompatibleDC.Call(hdc)
	}
	v := d.v
	cache := c.a.cache
	rop := uintptr(srcCopy)
	paper := colors.page
	if c.a.cfg.InvertColors {
		rop = notSrcCopy
		paper = 0x00000000
	}
	visible := v.Visible()
	port := view.Rect{W: int(rc.Right), H: int(rc.Bottom)}
	var ahead []tiles.Want
	for _, page := range visible {
		r, _ := v.Page(page)
		pr := win.RECT{Left: int32(r.X), Top: int32(r.Y), Right: int32(r.Right()), Bottom: int32(r.Bottom())}
		frame := win.RECT{Left: pr.Left - 1, Top: pr.Top - 1, Right: pr.Right + 1, Bottom: pr.Bottom + 1}
		fillRect(hdc, &frame, colors.shadow)
		fillRect(hdc, &pr, paper)
		saved, _, _ := procSaveDC.Call(hdc)
		procIntersectClipRect.Call(hdc, uintptr(pr.Left), uintptr(pr.Top), uintptr(pr.Right), uintptr(pr.Bottom))

		// The rough picture first, stretched; the tiles go over it.
		whole := wholeWant(d, page)
		rough := whole.Key.Scale < v.Scale()
		complete := true
		// The part of the page that is in the window, in pixels of the page.
		x0, y0 := max(0, -r.X), max(0, -r.Y)
		x1, y1 := min(r.W, port.W-r.X), min(r.H, port.H-r.Y)
		grid := tiles.Grid(r.W, r.H, x0, y0, x1-x0, y1-y0)
		for i := range grid {
			w := &grid[i]
			w.Key = tiles.Key{Doc: d.gen, Page: page, Scale: v.Scale(), Turn: v.Turn(), X: w.Key.X, Y: w.Key.Y}
			w.Doc = d.doc
			if cache.Get(w.Key) == nil {
				complete = false
			}
		}
		if rough && !complete {
			if b, _ := cache.Get(whole.Key).(*dib); b != nil {
				old, _, _ := procSelectObject.Call(c.mem, b.h)
				procSetStretchBltMode.Call(hdc, colorOnColor)
				procStretchBlt.Call(hdc, uintptr(pr.Left), uintptr(pr.Top), uintptr(r.W), uintptr(r.H), c.mem, 0, 0, uintptr(b.w), uintptr(b.y), rop)
				procSelectObject.Call(c.mem, old)
			}
		}
		for _, w := range grid {
			if b, _ := cache.Get(w.Key).(*dib); b != nil {
				old, _, _ := procSelectObject.Call(c.mem, b.h)
				procBitBlt.Call(hdc, uintptr(r.X+w.X), uintptr(r.Y+w.Y), uintptr(w.W), uintptr(w.H), c.mem, 0, 0, rop)
				procSelectObject.Call(c.mem, old)
			}
		}
		c.wants = append(c.wants, grid...)
		if rough {
			ahead = append(ahead, whole)
		}
		c.paintOverlays(hdc, d, page)
		procRestoreDC.Call(hdc, saved)
	}
	c.paintTool(hdc, d)

	// After what is in sight: the tiles a screen further down and up, and
	// the rough pictures of the pages around, so that scrolling finds them
	// ready.
	if len(visible) > 0 {
		for _, dy := range []int{port.H, -port.H} {
			for _, page := range c.pagesAt(d, dy) {
				r, _ := v.Page(page)
				y0, y1 := max(0, dy-r.Y), min(r.H, dy+port.H-r.Y)
				x0, x1 := max(0, -r.X), min(r.W, port.W-r.X)
				for _, w := range tiles.Grid(r.W, r.H, x0, y0, x1-x0, y1-y0) {
					w.Key = tiles.Key{Doc: d.gen, Page: page, Scale: v.Scale(), Turn: v.Turn(), X: w.Key.X, Y: w.Key.Y}
					w.Doc = d.doc
					ahead = append(ahead, w)
				}
			}
		}
		first, last := visible[0], visible[len(visible)-1]
		for page := max(0, first-2); page <= min(d.doc.NumPages()-1, last+3); page++ {
			if page < first || page > last {
				if w := wholeWant(d, page); w.Key.Scale < v.Scale() {
					ahead = append(ahead, w)
				}
			}
		}
	}
	c.wants = append(c.wants, ahead...)
}

// pagesAt returns the pages that have a part in the band of the height of
// the window that starts dy pixels below its top.
func (c *canvas) pagesAt(d *document, dy int) []int {
	v := d.v
	_, vh := v.Viewport()
	vis := v.Visible()
	if len(vis) == 0 {
		return nil
	}
	var out []int
	from, to := vis[0]-4, vis[len(vis)-1]+4
	for page := max(0, from); page <= min(v.NumPages()-1, to); page++ {
		if r, ok := v.Page(page); ok && r.Y < dy+vh && r.Bottom() > dy {
			out = append(out, page)
		}
	}
	return out
}

// pageRect is where a rectangle of a page is in the window.
func pageRect(d *document, page int, r engine.Rect) (win.RECT, bool) {
	vr, ok := d.v.FromPage(page, r)
	return win.RECT{Left: int32(vr.X), Top: int32(vr.Y), Right: int32(vr.Right()), Bottom: int32(vr.Bottom())}, ok
}

// paintOverlays draws what lies over a page: the search results, the
// selection and the edits that are not in the pictures yet.
func (c *canvas) paintOverlays(hdc uintptr, d *document, page int) {
	for i, hit := range d.find.hits[page] {
		color, alpha := colors.match, byte(90)
		if d.find.current == (hitRef{page, i}) && d.find.shown {
			color, alpha = colors.matchNow, 120
		}
		for _, r := range hit.rects {
			if rc, ok := pageRect(d, page, r); ok {
				blendRect(hdc, rc, color, alpha)
			}
		}
	}
	if from, to, ok := d.sel.span(page); ok {
		if t := d.textCached(page); t != nil {
			if to < 0 {
				to = t.Len()
			}
			for _, r := range t.Rects(from, to) {
				if rc, ok := pageRect(d, page, r); ok {
					blendRect(hdc, rc, colors.selection, 80)
				}
			}
		}
	}
	if d.flash.on && d.flash.page == page {
		if rc, ok := pageRect(d, page, d.flash.rect); ok {
			blendRect(hdc, rc, colors.matchNow, 90)
		}
	}
	c.paintEdits(hdc, d, page)
}

// blendRect lays a colour over a rectangle, see-through.
func blendRect(hdc uintptr, rc win.RECT, color uint32, alpha byte) {
	if rc.Right <= rc.Left || rc.Bottom <= rc.Top {
		return
	}
	bmp := pixel(color)
	if bmp == 0 {
		return
	}
	mem, _, _ := procCreateCompatibleDC.Call(hdc)
	old, _, _ := procSelectObject.Call(mem, bmp)
	blend := uintptr(alpha) << 16 // AC_SRC_OVER with a constant alpha
	procGdiAlphaBlend.Call(hdc, uintptr(rc.Left), uintptr(rc.Top), uintptr(rc.Right-rc.Left), uintptr(rc.Bottom-rc.Top), mem, 0, 0, 1, 1, blend)
	procSelectObject.Call(mem, old)
	procDeleteDC.Call(mem)
}

var pixels = map[uint32]uintptr{}

// pixel is a bitmap of one pixel in a colour.
func pixel(color uint32) uintptr {
	if b, ok := pixels[color]; ok {
		return b
	}
	bmp, pix := newDIB(1, 1)
	if bmp != 0 {
		pix[0], pix[1], pix[2], pix[3] = byte(color>>16), byte(color>>8), byte(color), 0xFF
	}
	pixels[color] = bmp
	return bmp
}

// frameRect draws the outline of a rectangle.
func frameRect(hdc uintptr, rc win.RECT, color uint32) {
	procFrameRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), solidBrush(color))
}
