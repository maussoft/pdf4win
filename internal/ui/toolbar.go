//go:build windows

package ui

// The menu row and the toolbar. They are painted here, flat, with the
// Fluent icons, in the light or dark colours; the page number and the text
// to find are edit boxes on top of the toolbar. Every button is a command
// of the table: its tooltip, whether it can be used and whether it shows as
// on all come from there.

import (
	"syscall"
	"unsafe"

	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

type rbKind int

const (
	rbSmall  rbKind = iota // icon only, with a tooltip
	rbText                 // text with an arrow: opens a menu
	rbEdit                 // a place for an edit box
	rbLabel                // text
	rbSep                  // a separator
	rbSpring               // what follows is at the right
)

type rbItem struct {
	id       uint16
	icon     string
	label    string
	tip      string
	kind     rbKind
	dropdown bool // the whole button opens a menu
	width    int  // at 96 dpi
	edit     win.HWND
	cue      string

	rc       win.RECT
	checked  bool
	disabled bool
	hidden   bool // no room for it
}

// Toolbar is the window with the menu row and the toolbar.
type Toolbar struct {
	ctl   *ui.Control
	menus []string
	items []*rbItem
	byID  map[uint16]*rbItem
	bar   bool // the row of buttons is shown

	menuRects []win.RECT
	hot       *rbItem
	hotMenu   int
	openMenu  int
	pressed   *rbItem
	tooltip   win.HWND
	tipTexts  [][]uint16

	OnCommand func(id uint16)
	OnDrop    func(id uint16, at win.POINT) // a menu button; at is the screen point below it
	OnMenu    func(index int, at win.POINT)
}

// IDs of the parts of the toolbar that are not commands.
const (
	editPage  uint16 = 0x7101
	editFind  uint16 = 0x7102
	labelPage uint16 = 0x7103
	dropZoom  uint16 = 0x7104
	dropMore  uint16 = 0x7105
)

var menuNames = []string{"&File", "&Edit", "&View", "&Go", "&Zoom", "&Tools", "&Help"}

func newToolbar(parent ui.Parent, km *keymap) *Toolbar {
	tb := &Toolbar{menus: menuNames, hotMenu: -1, openMenu: -1, byID: map[uint16]*rbItem{}, bar: true}
	tb.ctl = ui.NewControl(parent, ui.OptsControl().
		ClassName("Pdf4WinToolbar").
		ClassCursor(win.HCURSOR(loadCursor(idcArrow))).
		Style(co.WS_CHILD|co.WS_VISIBLE|co.WS_CLIPCHILDREN).
		ExStyle(co.WS_EX_CONTROLPARENT).
		Size(400, 60))
	tb.build(km)
	tb.events()
	return tb
}

func (tb *Toolbar) Hwnd() win.HWND { return tb.ctl.Hwnd() }

const (
	menuRowH = 24
	barRowH  = 36
)

// Height is the height of the menu row and the toolbar.
func (tb *Toolbar) Height() int32 {
	if !tb.bar {
		return px(menuRowH) + 1
	}
	return px(menuRowH) + px(barRowH) + 1
}

// ShowBar shows or hides the row of buttons; the menus stay.
func (tb *Toolbar) ShowBar(on bool) {
	if tb.bar == on {
		return
	}
	tb.bar = on
	show := co.SW_HIDE
	if on {
		show = co.SW_SHOWNA
	}
	for _, it := range tb.items {
		if it.edit != 0 {
			it.edit.ShowWindow(show)
		}
	}
}

func (tb *Toolbar) build(km *keymap) {
	button := func(id uint16) *rbItem {
		c := km.byID[id]
		return &rbItem{id: id, icon: c.icon, tip: km.tip(id), kind: rbSmall}
	}
	sep := func() *rbItem { return &rbItem{kind: rbSep} }
	more := &rbItem{id: dropMore, icon: "shapes", tip: "More annotations", kind: rbSmall, dropdown: true}
	tb.items = []*rbItem{
		button(cmdOpen), button(cmdPrint), button(cmdSave), sep(),
		button(cmdSidebar), sep(),
		button(cmdPrevPage), button(cmdNextPage),
		{id: editPage, kind: rbEdit, width: 52, tip: "Page"},
		{id: labelPage, kind: rbLabel}, sep(),
		button(cmdZoomOut), button(cmdZoomIn),
		{id: dropZoom, kind: rbText, width: 66, tip: "Zoom", dropdown: true},
		button(cmdFitWidth), button(cmdFitPage), button(cmdRotateRight), sep(),
		button(cmdToolHighlight), button(cmdToolNote), button(cmdToolText), button(cmdToolInk), more, sep(),
		button(cmdUndo), button(cmdRedo),
		{kind: rbSpring},
		{id: editFind, kind: rbEdit, width: 170, tip: "Find", cue: "Find"},
		button(cmdFindPrev), button(cmdFindNext), button(cmdMatchCase),
	}
	for _, it := range tb.items {
		if it.kind != rbSep && it.kind != rbSpring {
			tb.byID[it.id] = it
		}
	}
}

// Sync sets the buttons to what the commands say: which can be used and
// which are on.
func (tb *Toolbar) Sync(a *App) {
	changed := false
	for _, it := range tb.items {
		c := a.keys.byID[it.id]
		if c == nil {
			continue
		}
		disabled := c.can != nil && !c.can(a)
		checked := c.on != nil && c.on(a)
		if disabled != it.disabled || checked != it.checked {
			it.disabled, it.checked = disabled, checked
			changed = true
		}
	}
	has := hasDoc(a)
	for _, id := range []uint16{editPage, editFind} {
		if e := tb.byID[id].edit; e != 0 {
			if on, _, _ := procIsWindowEnabled.Call(uintptr(e)); (on != 0) != has {
				e.EnableWindow(has)
			}
		}
	}
	if d := tb.byID[dropZoom]; d.disabled == has {
		d.disabled = !has
		changed = true
	}
	if d := tb.byID[dropMore]; d.disabled == isPDF(a) {
		d.disabled = !isPDF(a)
		changed = true
	}
	if changed {
		invalidate(tb.Hwnd())
	}
}

// SetLabel sets the text of the zoom button or of the page count.
func (tb *Toolbar) SetLabel(id uint16, text string) {
	if it := tb.byID[id]; it != nil && it.label != text {
		it.label = text
		if it.kind == rbLabel {
			tb.layout() // it may need more room
		}
		invalidate(tb.Hwnd())
	}
}

// Edit returns an edit box.
func (tb *Toolbar) Edit(id uint16) win.HWND {
	if it := tb.byID[id]; it != nil {
		return it.edit
	}
	return 0
}

// MenuPoint is the screen point below a button of the menu row.
func (tb *Toolbar) MenuPoint(index int) win.POINT {
	if index < 0 || index >= len(tb.menuRects) {
		return win.POINT{}
	}
	r := tb.menuRects[index]
	at := win.POINT{X: r.Left, Y: r.Bottom}
	tb.Hwnd().ClientToScreenPt(&at)
	return at
}

// ShowMenu opens a menu of the menu row, with its button shown pressed.
func (tb *Toolbar) ShowMenu(index int) {
	if tb.OnMenu == nil || index < 0 || index >= len(tb.menus) {
		return
	}
	tb.openMenu = index
	invalidate(tb.Hwnd())
	tb.Hwnd().UpdateWindow()
	tb.OnMenu(index, tb.MenuPoint(index))
	tb.openMenu = -1
	invalidate(tb.Hwnd())
}

func (tb *Toolbar) events() {
	on := tb.ctl.On()
	on.WmCreate(func(_ ui.WmCreate) int {
		tb.createEdits()
		tb.createTooltip()
		return 0
	})
	on.WmSize(func(_ ui.WmSize) { tb.layout() })
	on.WmEraseBkgnd(func(_ ui.WmEraseBkgnd) int { return 1 })
	on.WmPaint(tb.paint)
	on.WmMouseMove(func(p ui.WmMouse) {
		it, menu := tb.hit(p.Pos())
		if it != tb.hot || menu != tb.hotMenu {
			tb.hot, tb.hotMenu = it, menu
			invalidate(tb.Hwnd())
		}
		trackLeave(tb.Hwnd())
	})
	on.Wm(co.WM_MOUSELEAVE, func(_ ui.Wm) uintptr {
		if tb.hot != nil || tb.hotMenu >= 0 {
			tb.hot, tb.hotMenu = nil, -1
			invalidate(tb.Hwnd())
		}
		return 0
	})
	on.WmLButtonDown(func(p ui.WmMouse) {
		pt := p.Pos()
		it, menu := tb.hit(pt)
		if menu >= 0 {
			tb.hotMenu = -1
			tb.ShowMenu(menu)
			return
		}
		if it == nil || it.disabled {
			return
		}
		if it.dropdown {
			tb.pressed = it
			invalidate(tb.Hwnd())
			tb.Hwnd().UpdateWindow()
			at := win.POINT{X: it.rc.Left, Y: it.rc.Bottom}
			tb.Hwnd().ClientToScreenPt(&at)
			if tb.OnDrop != nil {
				tb.OnDrop(it.id, at)
			}
			tb.pressed = nil
			invalidate(tb.Hwnd())
			return
		}
		tb.pressed = it
		procSetCapture.Call(uintptr(tb.Hwnd()))
		invalidate(tb.Hwnd())
	})
	on.WmLButtonUp(func(p ui.WmMouse) {
		procReleaseCapture.Call()
		it := tb.pressed
		tb.pressed = nil
		invalidate(tb.Hwnd())
		if it == nil {
			return
		}
		if hit, _ := tb.hit(p.Pos()); hit == it && tb.OnCommand != nil {
			tb.OnCommand(it.id)
		}
	})
	on.WmLButtonDblClk(func(p ui.WmMouse) {
		if it, _ := tb.hit(p.Pos()); it != nil && !it.dropdown && !it.disabled && tb.OnCommand != nil {
			tb.OnCommand(it.id)
		}
	})
	// The edit boxes in the colours of the bar.
	on.WmCtlColorEdit(func(p ui.WmCtlColor) win.HBRUSH {
		procSetTextColor.Call(uintptr(p.Hdc()), uintptr(colors.text))
		procSetBkColor.Call(uintptr(p.Hdc()), uintptr(colors.field))
		return win.HBRUSH(solidBrush(colors.field))
	})
	on.WmCtlColorStatic(func(p ui.WmCtlColor) win.HBRUSH { // an edit box that is disabled
		procSetTextColor.Call(uintptr(p.Hdc()), uintptr(colors.textDim))
		procSetBkColor.Call(uintptr(p.Hdc()), uintptr(colors.bar))
		return win.HBRUSH(solidBrush(colors.bar))
	})
}

const (
	esCenter      = 0x0001
	esAutoHScroll = 0x0080
	esNumber      = 0x2000
	emSetSel      = 0x00B1
	emSetCue      = 0x1501
	emLimitText   = 0x00C5
)

func (tb *Toolbar) createEdits() {
	hInst, _ := tb.Hwnd().HInstance()
	font := uiFont(0, 0)
	for _, it := range tb.items {
		if it.kind != rbEdit {
			continue
		}
		style := uintptr(co.WS_CHILD|co.WS_VISIBLE|co.WS_TABSTOP) | esAutoHScroll
		if it.id == editPage {
			style |= esCenter
		}
		h, _, _ := procCreateWindowExW.Call(uintptr(co.WS_EX_CLIENTEDGE), uintptr(unsafe.Pointer(utf16Ptr("EDIT"))), 0, style,
			0, 0, 100, uintptr(px(24)), uintptr(tb.Hwnd()), uintptr(it.id), uintptr(hInst), 0)
		it.edit = win.HWND(h)
		it.edit.SendMessage(co.WM_SETFONT, win.WPARAM(font), 1)
		it.edit.SendMessage(co.WM(emLimitText), 200, 0)
		if it.cue != "" {
			it.edit.SendMessage(co.WM(emSetCue), 1, win.LPARAM(unsafe.Pointer(utf16Ptr(it.cue))))
		}
	}
}

func (tb *Toolbar) createTooltip() {
	hInst, _ := tb.Hwnd().HInstance()
	h, _, _ := procCreateWindowExW.Call(0x00000008, uintptr(unsafe.Pointer(utf16Ptr("tooltips_class32"))), 0,
		uintptr(co.WS_POPUP)|0x01|0x02, // TTS_ALWAYSTIP | TTS_NOPREFIX
		0x80000000, 0x80000000, 0x80000000, 0x80000000, uintptr(tb.Hwnd()), 0, uintptr(hInst), 0)
	tb.tooltip = win.HWND(h)
	tb.tooltip.SendMessage(co.WM_SETFONT, win.WPARAM(uiFont(0, 0)), 0)
}

// toolInfo is TOOLINFOW.
type toolInfo struct {
	size     uint32
	flags    uint32
	hwnd     uintptr
	id       uintptr
	rect     win.RECT
	hinst    uintptr
	text     *uint16
	lparam   uintptr
	reserved uintptr
}

const (
	ttmAddTool  = wmUser + 50
	ttmDelTool  = wmUser + 51
	ttfSubclass = 0x0010
)

// updateTooltips puts a tool on every button.
func (tb *Toolbar) updateTooltips() {
	if tb.tooltip == 0 {
		return
	}
	for i := range tb.tipTexts {
		ti := toolInfo{hwnd: uintptr(tb.Hwnd()), id: uintptr(i + 1)}
		ti.size = uint32(unsafe.Sizeof(ti))
		tb.tooltip.SendMessage(co.WM(ttmDelTool), 0, win.LPARAM(unsafe.Pointer(&ti)))
	}
	tb.tipTexts = tb.tipTexts[:0]
	if !tb.bar {
		return
	}
	for _, it := range tb.items {
		if it.tip == "" || it.hidden || it.kind == rbEdit || it.kind == rbSep {
			continue
		}
		text, _ := syscall.UTF16FromString(it.tip)
		tb.tipTexts = append(tb.tipTexts, text)
		ti := toolInfo{flags: ttfSubclass, hwnd: uintptr(tb.Hwnd()), id: uintptr(len(tb.tipTexts)), rect: it.rc, text: &text[0]}
		ti.size = uint32(unsafe.Sizeof(ti))
		tb.tooltip.SendMessage(co.WM(ttmAddTool), 0, win.LPARAM(unsafe.Pointer(&ti)))
	}
}

func (tb *Toolbar) hit(pt win.POINT) (*rbItem, int) {
	for i, r := range tb.menuRects {
		if inRect(r, pt) {
			return nil, i
		}
	}
	if !tb.bar {
		return nil, -1
	}
	for _, it := range tb.items {
		if (it.kind == rbSmall || it.kind == rbText) && !it.hidden && inRect(it.rc, pt) {
			return it, -1
		}
	}
	return nil, -1
}

// itemWidth is the room an item takes, with the space after it.
func (tb *Toolbar) itemWidth(hdc uintptr, it *rbItem) int32 {
	switch it.kind {
	case rbSep:
		return px(9)
	case rbEdit:
		return px(it.width) + px(4)
	case rbLabel:
		w, _ := textSize(hdc, uiFont(0, 0), it.label)
		return w + px(8)
	case rbText:
		return px(it.width) + px(1)
	case rbSpring:
		return 0
	}
	w := px(30)
	if it.dropdown {
		w += px(12)
	}
	return w + px(1)
}

// layout places the menu buttons and the toolbar buttons. What comes after
// the spring is at the right; when the window is too narrow for all of it
// the buttons in the middle go first.
func (tb *Toolbar) layout() {
	h := tb.Hwnd()
	if h == 0 {
		return
	}
	hdc, _, _ := procGetDC.Call(uintptr(h))
	defer procReleaseDC.Call(uintptr(h), hdc)
	rc, _ := h.GetClientRect()
	font := uiFont(0, 0)
	tb.menuRects = tb.menuRects[:0]
	x := px(4)
	for _, m := range tb.menus {
		w, _ := textSize(hdc, font, stripAmp(m))
		w += px(16)
		tb.menuRects = append(tb.menuRects, win.RECT{Left: x, Top: px(1), Right: x + w, Bottom: px(menuRowH) - 1})
		x += w
	}

	top := px(menuRowH)
	rightW := int32(0)
	spring := len(tb.items)
	for i, it := range tb.items {
		if it.kind == rbSpring {
			spring = i
		}
		if i > spring {
			rightW += tb.itemWidth(hdc, it)
		}
	}
	rightX := max(rc.Right-rightW-px(6), px(6))
	place := func(it *rbItem, x int32) int32 {
		w := tb.itemWidth(hdc, it)
		switch it.kind {
		case rbSep:
			it.rc = win.RECT{Left: x, Top: top + px(7), Right: x + w, Bottom: top + px(barRowH) - px(7)}
		case rbEdit:
			eh := px(24)
			it.rc = win.RECT{Left: x, Top: top + (px(barRowH)-eh)/2, Right: x + w - px(4), Bottom: top + (px(barRowH)+eh)/2}
		case rbLabel:
			it.rc = win.RECT{Left: x, Top: top, Right: x + w, Bottom: top + px(barRowH)}
		default:
			it.rc = win.RECT{Left: x, Top: top + px(4), Right: x + w - px(1), Bottom: top + px(barRowH) - px(4)}
		}
		return x + w
	}
	x = px(6)
	for i, it := range tb.items {
		if i == spring {
			x = rightX
			continue
		}
		end := place(it, x)
		// The left part stops where the right part starts.
		it.hidden = i < spring && end > rightX-px(4) || i > spring && x < px(6)
		x = end
	}
	for _, it := range tb.items {
		if it.edit == 0 {
			continue
		}
		show := co.SWP_SHOWWINDOW
		if it.hidden || !tb.bar {
			show = co.SWP_HIDEWINDOW
		}
		it.edit.SetWindowPos(0, win.POINT{X: it.rc.Left, Y: it.rc.Top},
			win.SIZE{Cx: it.rc.Right - it.rc.Left, Cy: it.rc.Bottom - it.rc.Top}, co.SWP_NOZORDER|co.SWP_NOACTIVATE|show)
	}
	tb.updateTooltips()
}

func stripAmp(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r != '&' {
			out = append(out, r)
		}
	}
	return string(out)
}

func (tb *Toolbar) paint() {
	h := tb.Hwnd()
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
	old, _, _ := procSelectObject.Call(hdc, uiFont(0, 0))

	// The menu row; the underline of the access key shows with Alt, as in
	// Windows menus.
	for i, r := range tb.menuRects {
		if i == tb.openMenu {
			roundRect(hdc, r, px(4), colors.pressed, 0xFFFFFFFF)
		} else if i == tb.hotMenu {
			roundRect(hdc, r, px(4), colors.hot, 0xFFFFFFFF)
		}
		u, _ := syscall.UTF16FromString(tb.menus[i])
		procSetBkMode.Call(hdc, 1)
		procSetTextColor.Call(hdc, uintptr(colors.text))
		flags := uintptr(dtCenter | dtVCenter | dtSingleLine)
		if !keyDown(co.VK_MENU) {
			flags |= 0x00100000 // DT_HIDEPREFIX
		}
		rr := r
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), ^uintptr(0), uintptr(unsafe.Pointer(&rr)), flags)
	}
	if tb.bar {
		y := px(menuRowH)
		line(hdc, 0, y, rc.Right, y, colors.barLine)
		for _, it := range tb.items {
			if it.hidden {
				continue
			}
			switch it.kind {
			case rbSep:
				cx := (it.rc.Left + it.rc.Right) / 2
				line(hdc, cx, it.rc.Top, cx, it.rc.Bottom, colors.barLine)
			case rbLabel:
				fg := colors.text
				if it.disabled {
					fg = colors.textDim
				}
				drawText(hdc, it.label, it.rc, dtVCenter|dtSingleLine, fg)
			case rbSmall, rbText:
				paintButton(hdc, it, tb.hot == it, tb.pressed == it)
			}
		}
	}
	line(hdc, 0, rc.Bottom-1, rc.Right, rc.Bottom-1, colors.barLine)
	procSelectObject.Call(hdc, old)
	buf.blit(uintptr(hdcW), 0, 0)
}

// paintButton draws a button of the toolbar.
func paintButton(hdc uintptr, it *rbItem, hot, pressed bool) {
	r := it.rc
	fg := colors.text
	if it.disabled {
		fg = colors.textDim
	}
	bg := uint32(0xFFFFFFFF)
	switch {
	case it.disabled:
	case pressed:
		bg = colors.pressed
	case it.checked:
		bg = colors.checked
	case hot:
		bg = colors.hot
	}
	if bg != 0xFFFFFFFF {
		border := uint32(0xFFFFFFFF)
		if it.checked {
			border = colors.checkedLine
		}
		roundRect(hdc, r, px(6), bg, border)
	}
	size := int(px(20))
	right := r.Right
	if it.dropdown {
		right -= px(13)
		drawIcon(hdc, "chevron_down", right, (r.Top+r.Bottom-px(10))/2, int(px(10)), fg)
	}
	switch it.kind {
	case rbSmall:
		drawIcon(hdc, it.icon, (r.Left+right-int32(size))/2, (r.Top+r.Bottom-int32(size))/2, size, fg)
	case rbText:
		tr := win.RECT{Left: r.Left + px(6), Top: r.Top, Right: right, Bottom: r.Bottom}
		drawText(hdc, it.label, tr, dtVCenter|dtSingleLine|dtRight, fg)
	}
}

func inRect(rc win.RECT, pt win.POINT) bool {
	return pt.X >= rc.Left && pt.X < rc.Right && pt.Y >= rc.Top && pt.Y < rc.Bottom
}
