//go:build windows

package ui

// tabStrip draws the tabs of the open documents: rounded tabs with the
// file name, the active one joined to the pages below, a close button on
// the active and the hovered tab, and a + button that opens a file. It is a
// small control painted with GDI, as in scp4win.

import (
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

type tabStrip struct {
	ctl *ui.Control

	names  []string
	tips   []string
	active int

	hover, hoverClose int // tab under the mouse, tab whose close button is under the mouse
	hoverPlus         bool

	tabs   []win.RECT
	closes []win.RECT
	plus   win.RECT
	first  int // the first tab that is shown, when there are more than fit

	onSelect func(i int)
	onClose  func(i int)
	onNew    func()
	onMenu   func(i int) // right-click; i is -1 outside the tabs
}

func newTabStrip(parent ui.Parent) *tabStrip {
	t := &tabStrip{active: -1, hover: -1, hoverClose: -1}
	t.ctl = ui.NewControl(parent, ui.OptsControl().
		ClassName("Pdf4WinTabs").
		ClassCursor(win.HCURSOR(loadCursor(idcArrow))).
		Style(co.WS_CHILD|co.WS_VISIBLE).
		ExStyle(co.WS_EX_LEFT).
		Size(400, 34))
	on := t.ctl.On()
	on.WmPaint(t.paint)
	on.WmEraseBkgnd(func(ui.WmEraseBkgnd) int { return 1 })
	on.WmSize(func(ui.WmSize) { invalidate(t.ctl.Hwnd()) })
	on.WmMouseMove(func(p ui.WmMouse) {
		trackLeave(t.ctl.Hwnd())
		pt := p.Pos()
		i := t.hit(pt)
		closeIdx := -1
		if i >= 0 && inRect(t.closes[i-t.first], pt) {
			closeIdx = i
		}
		t.setHover(i, closeIdx, inRect(t.plus, pt))
	})
	on.Wm(co.WM_MOUSELEAVE, func(_ ui.Wm) uintptr {
		t.setHover(-1, -1, false)
		return 0
	})
	on.WmLButtonDown(func(p ui.WmMouse) { t.click(p.Pos()) })
	on.WmMButtonUp(func(p ui.WmMouse) {
		if i := t.hit(p.Pos()); i >= 0 && t.onClose != nil {
			t.onClose(i)
		}
	})
	on.WmRButtonUp(func(p ui.WmMouse) {
		if t.onMenu != nil {
			t.onMenu(t.hit(p.Pos()))
		}
	})
	on.Wm(wmMouseWheel, func(p ui.Wm) uintptr { // the wheel goes through the tabs
		if t.onSelect != nil && len(t.names) > 1 {
			step := 1
			if int16(p.WParam>>16) > 0 {
				step = -1
			}
			t.onSelect((t.active + step + len(t.names)) % len(t.names))
		}
		return 0
	})
	return t
}

func (t *tabStrip) Hwnd() win.HWND { return t.ctl.Hwnd() }
func (t *tabStrip) Height() int32  { return px(34) }

func (t *tabStrip) set(names, tips []string, active int) {
	t.names, t.tips, t.active = names, tips, active
	t.hover, t.hoverClose = -1, -1
	invalidate(t.ctl.Hwnd())
}

// measure works out the rectangles of the tabs, their close buttons and the
// + button. Tabs shrink to fit; when they would get too narrow the strip
// shows the ones around the active tab.
func (t *tabStrip) measure(width, height int32) {
	top := px(5)
	left := px(8)
	plusW := px(28)
	room := width - left - plusW - px(12)
	n := int32(len(t.names))
	w := px(200)
	if n > 0 {
		w = max(px(90), min(w, room/n-px(2)))
	}
	fit := max(1, int(room/(w+px(2))))
	if t.active < t.first {
		t.first = t.active
	}
	if t.active >= t.first+fit {
		t.first = t.active - fit + 1
	}
	t.first = max(0, min(t.first, len(t.names)-fit))
	t.tabs, t.closes = t.tabs[:0], t.closes[:0]
	x := left
	for i := t.first; i < len(t.names) && i < t.first+fit; i++ {
		r := win.RECT{Left: x, Top: top, Right: x + w, Bottom: height}
		cs := px(20)
		c := win.RECT{Left: r.Right - px(6) - cs, Top: top + (height-top-cs)/2}
		c.Right, c.Bottom = c.Left+cs, c.Top+cs
		t.tabs = append(t.tabs, r)
		t.closes = append(t.closes, c)
		x += w + px(2)
	}
	t.plus = win.RECT{Left: x + px(2), Top: top + (height-top-plusW)/2}
	t.plus.Right, t.plus.Bottom = t.plus.Left+plusW, t.plus.Top+plusW
}

func (t *tabStrip) paint() {
	h := t.ctl.Hwnd()
	var ps win.PAINTSTRUCT
	hdcW, err := h.BeginPaint(&ps)
	if err != nil {
		return
	}
	defer h.EndPaint(&ps)
	rc, _ := h.GetClientRect()
	buf := newBuffer(uintptr(hdcW), rc.Right, rc.Bottom)
	hdc := buf.hdc
	fillRect(hdc, &rc, colors.bar)
	line(hdc, 0, rc.Bottom-1, rc.Right, rc.Bottom-1, colors.barLine)
	t.measure(rc.Right, rc.Bottom)
	old, _, _ := procSelectObject.Call(hdc, uiFont(0, 0))
	radius := px(7)
	for n, r := range t.tabs {
		i := t.first + n
		active, hover := i == t.active, i == t.hover
		switch {
		case active:
			// Rounded at the top only: it runs on below the strip, so that
			// the bottom corners are cut off and the tab joins the pages.
			roundRect(hdc, win.RECT{Left: r.Left, Top: r.Top, Right: r.Right, Bottom: r.Bottom + radius}, radius*2, colors.workspace, colors.barLine)
		case hover:
			roundRect(hdc, win.RECT{Left: r.Left, Top: r.Top, Right: r.Right, Bottom: r.Bottom - px(4)}, radius*2, colors.hot, 0xFFFFFFFF)
		default:
			if next := i + 1; next < len(t.names) && next != t.active && next != t.hover {
				line(hdc, r.Right, r.Top+px(8), r.Right, r.Bottom-px(10), colors.barLine)
			}
		}
		tr := win.RECT{Left: r.Left + px(12), Top: r.Top, Right: r.Right - px(8), Bottom: r.Bottom - px(2)}
		if active || hover {
			tr.Right = t.closes[n].Left - px(4)
		}
		drawText(hdc, t.names[i], tr, dtVCenter|dtSingleLine|dtEndEllipsis, colors.text)
		if active || hover {
			c := t.closes[n]
			if i == t.hoverClose {
				roundRect(hdc, c, px(4), colors.pressed, 0xFFFFFFFF)
			}
			size := px(12)
			drawIcon(hdc, "dismiss", c.Left+(c.Right-c.Left-size)/2, c.Top+(c.Bottom-c.Top-size)/2, int(size), colors.text)
		}
	}
	if t.hoverPlus {
		roundRect(hdc, t.plus, px(4), colors.hot, 0xFFFFFFFF)
	}
	size := px(16)
	drawIcon(hdc, "add", t.plus.Left+(t.plus.Right-t.plus.Left-size)/2, t.plus.Top+(t.plus.Bottom-t.plus.Top-size)/2, int(size), colors.text)
	procSelectObject.Call(hdc, old)
	buf.blit(uintptr(hdcW), 0, 0)
}

// hit returns the tab under pt, or -1.
func (t *tabStrip) hit(pt win.POINT) int {
	for n, r := range t.tabs {
		if inRect(r, pt) {
			return t.first + n
		}
	}
	return -1
}

func (t *tabStrip) setHover(i, closeIdx int, plus bool) {
	if i != t.hover || closeIdx != t.hoverClose || plus != t.hoverPlus {
		t.hover, t.hoverClose, t.hoverPlus = i, closeIdx, plus
		invalidate(t.ctl.Hwnd())
	}
}

func (t *tabStrip) click(pt win.POINT) {
	if inRect(t.plus, pt) {
		if t.onNew != nil {
			t.onNew()
		}
		return
	}
	i := t.hit(pt)
	if i < 0 {
		return
	}
	if inRect(t.closes[i-t.first], pt) {
		if t.onClose != nil {
			t.onClose(i)
		}
		return
	}
	if t.onSelect != nil {
		t.onSelect(i)
	}
}
