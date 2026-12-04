//go:build windows

package ui

// The mouse over the pages: following links, selecting text, dragging the
// page around and the context menu.

import (
	"strings"
	"time"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

type dragKind int

const (
	dragNone   dragKind = iota
	dragSelect          // selecting text
	dragPan             // moving the page under the mouse
	dragTool            // drawing with a tool
	dragAnnot           // moving an annotation
)

type mouseState struct {
	drag       dragKind
	start, pos win.POINT
	startX     int // where the view was when a pan started
	startY     int
	moved      bool
	link       *engine.Link // the link the button went down on
	over       int          // the highlight the button went down on, or -1
	overPage   int
	clicks     int
	lastClick  time.Time
	lastPos    win.POINT
	words      bool // selecting by whole words, after a double click
	wordFrom   textPos
	wordTo     textPos
}

const (
	idcHand    = 32649
	idcCross   = 32515
	idcSizeAll = 32646
)

func (c *canvas) mouseEvents() {
	on := c.ctl.On()
	on.WmLButtonDown(func(p ui.WmMouse) { c.down(p.Pos(), p.HasShift(), 1) })
	on.WmLButtonDblClk(func(p ui.WmMouse) { c.down(p.Pos(), p.HasShift(), 2) })
	on.WmMouseMove(func(p ui.WmMouse) { c.move(p.Pos()) })
	on.WmLButtonUp(func(p ui.WmMouse) { c.up(p.Pos()) })
	on.WmCaptureChanged(func(_ ui.WmCaptureChanged) {
		if c.mouse.drag != dragNone {
			c.endDrag()
		}
	})
	on.Wm(co.WM_MOUSELEAVE, func(_ ui.Wm) uintptr {
		if c.doc() == nil {
			c.a.home.leave()
		}
		c.setHovered("")
		return 0
	})
	on.WmMButtonDown(func(p ui.WmMouse) {
		// The middle button drags the page, whatever the tool.
		c.Hwnd().SetFocus()
		if d := c.doc(); d != nil {
			c.startPan(d, p.Pos())
		}
	})
	on.WmMButtonUp(func(p ui.WmMouse) { c.up(p.Pos()) })
	on.WmContextMenu(func(p ui.WmContextMenu) { c.contextMenu(p.CursorPos()) })
	on.Wm(co.WM_XBUTTONUP, func(p ui.Wm) uintptr { // the back and forward buttons of a mouse
		if uint16(p.WParam>>16) == 1 {
			c.a.run(cmdBack)
		} else {
			c.a.run(cmdForward)
		}
		return 1
	})
}

// linkAt returns the link under a point of a page.
func (c *canvas) linkAt(d *document, page int, at engine.Point) *engine.Link {
	links := d.pageLinks(page)
	for i := range links {
		if links[i].Rect.Contains(at) {
			return &links[i]
		}
	}
	return nil
}

func (c *canvas) setHovered(text string) {
	if text != c.hovered {
		c.hovered = text
		c.a.update()
	}
}

// linkText says where a link leads, for the status bar.
func linkText(d *document, l *engine.Link) string {
	if l.URI != "" {
		return l.URI
	}
	if l.Page >= 0 {
		return "Go to page " + d.label(l.Page)
	}
	return ""
}

// hover sets the cursor for what is under the mouse.
func (c *canvas) hover(pt win.POINT) {
	d := c.doc()
	if d == nil {
		c.cursor = loadCursor(idcArrow)
		if c.a.doc() == nil && c.a.home.move(pt) {
			c.cursor = loadCursor(idcHand)
		}
		return
	}
	cur := loadCursor(idcArrow)
	hovered := ""
	if c.a.tool != toolSelect {
		cur = c.toolCursor()
	} else if page, at, ok := d.v.ToPage(int(pt.X), int(pt.Y)); ok {
		switch {
		case c.linkAt(d, page, at) != nil:
			cur = loadCursor(idcHand)
			hovered = linkText(d, c.linkAt(d, page, at))
		case c.fieldAt(d, page, at) != nil:
			cur = c.fieldCursor(c.fieldAt(d, page, at))
		case c.annotAt(d, page, at) >= 0:
			cur = loadCursor(idcSizeAll)
			hovered = c.annotText(d, page, c.annotAt(d, page, at))
		default:
			if t := d.text(page); t != nil {
				if _, on := t.At(at); on {
					cur = loadCursor(idcIBeam)
				}
			}
		}
	}
	c.cursor = cur
	c.setHovered(hovered)
}

func (c *canvas) down(pt win.POINT, shift bool, count int) {
	c.Hwnd().SetFocus()
	c.commitEditor()
	d := c.doc()
	if d == nil {
		if c.a.doc() == nil {
			c.a.home.click(pt)
		}
		return
	}
	m := &c.mouse
	// A third click soon after a double click selects the line.
	now := time.Now()
	if count == 1 && m.clicks >= 2 && now.Sub(m.lastClick) < 500*time.Millisecond && near(pt, m.lastPos) {
		count = m.clicks + 1
	}
	m.clicks, m.lastClick, m.lastPos = count, now, pt
	m.start, m.pos, m.moved, m.link, m.words = pt, pt, false, nil, false
	m.over = -1

	if c.a.tool != toolSelect && c.toolDown(d, pt) {
		return
	}
	page, at, onPage := d.v.ToPage(int(pt.X), int(pt.Y))
	if onPage && count == 1 {
		if l := c.linkAt(d, page, at); l != nil {
			m.link = l
			c.Hwnd().SetCapture()
			return
		}
		if f := c.fieldAt(d, page, at); f != nil && c.fieldClick(d, f) {
			return
		}
		// A note, a drawing or a stamp is selected and can be dragged. A
		// highlight lies over text: a drag over it selects that text, as
		// anywhere, and a click selects the highlight.
		if i := c.annotAt(d, page, at); i >= 0 && c.a.tool == toolSelect {
			if an, ok := d.annot(page, i); ok && !markup(an.Type) {
				c.pick(d, page, i, pt)
				return
			}
			m.over, m.overPage = i, page
		}
	}
	if onPage && count == 2 {
		if i := c.annotAt(d, page, at); i >= 0 {
			c.a.editNote(d, page, i)
			return
		}
	}
	if d.picked >= 0 {
		d.picked = -1
		c.redraw()
	}
	if onPage {
		t := d.text(page)
		if _, on := t.At(at); on || shift && d.sel.on {
			c.Hwnd().SetCapture()
			m.drag = dragSelect
			pos := textPos{page, t.Caret(at)}
			switch {
			case count >= 3:
				from, to := t.LineOf(min(pos.index, max(t.Len()-1, 0)))
				d.sel = selection{textPos{page, from}, textPos{page, to}, true}
				m.words, m.wordFrom, m.wordTo = true, d.sel.from, d.sel.to
			case count == 2:
				i, _ := t.At(at)
				from, to := t.Word(i)
				d.sel = selection{textPos{page, from}, textPos{page, to}, true}
				m.words, m.wordFrom, m.wordTo = true, d.sel.from, d.sel.to
				c.a.inverseSearch(d, page, at) // with LaTeX, the editor shows the line too
			case shift && d.sel.on:
				d.sel.to = pos
			default:
				d.sel = selection{pos, pos, true}
			}
			c.redraw()
			c.a.update()
			return
		}
	}
	if count == 2 && onPage {
		c.a.inverseSearch(d, page, at)
		return
	}
	if d.sel.active() {
		d.sel = selection{}
		c.redraw()
		c.a.update()
	}
	c.startPan(d, pt)
}

func near(a, b win.POINT) bool {
	dx, dy := a.X-b.X, a.Y-b.Y
	return dx*dx+dy*dy <= 25
}

func (c *canvas) startPan(d *document, pt win.POINT) {
	m := &c.mouse
	m.drag, m.start, m.startX, m.startY = dragPan, pt, d.v.X, d.v.Y
	c.Hwnd().SetCapture()
	c.cursor = loadCursor(idcSizeAll)
	procSetCursor.Call(c.cursor)
}

func (c *canvas) move(pt win.POINT) {
	trackLeave(c.Hwnd())
	m := &c.mouse
	m.pos = pt
	d := c.doc()
	if d == nil || m.drag == dragNone {
		if m.link == nil {
			c.hover(pt)
		}
		return
	}
	if !near(pt, m.start) {
		m.moved = true
	}
	switch m.drag {
	case dragPan:
		d.v.ScrollTo(m.startX-int(pt.X-m.start.X), m.startY-int(pt.Y-m.start.Y))
		c.a.scrolled()
	case dragSelect:
		c.extendSelection(d, pt)
		// Past the edge of the window the pages scroll along.
		rc, _ := c.Hwnd().GetClientRect()
		if pt.Y < 0 || pt.Y >= rc.Bottom || pt.X < 0 || pt.X >= rc.Right {
			c.Hwnd().SetTimer(timerDrag, 30)
		} else {
			c.Hwnd().KillTimer(timerDrag)
		}
	case dragTool:
		c.toolMove(d, pt)
	case dragAnnot:
		c.redraw()
	}
}

// extendSelection moves the end of the selection to the mouse.
func (c *canvas) extendSelection(d *document, pt win.POINT) {
	page, at := d.v.Nearest(int(pt.X), int(pt.Y))
	t := d.text(page)
	pos := textPos{page, t.Caret(at)}
	m := &c.mouse
	if m.words {
		// Whole words or lines: the selection grows from the first one.
		from, to := m.wordFrom, m.wordTo
		if pos.before(from) {
			i := pos.index
			if m.clicks >= 3 {
				i, _ = t.LineOf(i)
			} else {
				i, _ = t.Word(i)
			}
			d.sel = selection{to, textPos{page, i}, true}
		} else {
			i := pos.index
			if i > 0 {
				if m.clicks >= 3 {
					_, i = t.LineOf(i - 1)
				} else {
					_, i = t.Word(i - 1)
				}
			}
			if end := (textPos{page, i}); end.before(to) {
				d.sel = selection{from, to, true}
			} else {
				d.sel = selection{from, end, true}
			}
		}
	} else {
		d.sel.to = pos
	}
	c.redraw()
}

// dragTick scrolls while the mouse is past the edge with the button down.
func (c *canvas) dragTick() {
	d := c.doc()
	m := &c.mouse
	if d == nil || m.drag != dragSelect {
		c.Hwnd().KillTimer(timerDrag)
		return
	}
	rc, _ := c.Hwnd().GetClientRect()
	dx, dy := 0, 0
	switch {
	case m.pos.Y < 0:
		dy = int(m.pos.Y) / 2
	case m.pos.Y >= rc.Bottom:
		dy = int(m.pos.Y-rc.Bottom)/2 + 1
	}
	switch {
	case m.pos.X < 0:
		dx = int(m.pos.X) / 2
	case m.pos.X >= rc.Right:
		dx = int(m.pos.X-rc.Right)/2 + 1
	}
	if d.v.ScrollBy(dx, 0) || d.v.ScrollBy(0, dy) {
		c.extendSelection(d, m.pos)
		c.a.scrolled()
	}
}

func (c *canvas) endDrag() {
	c.mouse.drag = dragNone
	c.Hwnd().KillTimer(timerDrag)
}

func (c *canvas) up(pt win.POINT) {
	m := &c.mouse
	d := c.doc()
	drag, link := m.drag, m.link
	m.link = nil
	c.endDrag()
	win.ReleaseCapture()
	if d == nil {
		return
	}
	switch {
	case link != nil:
		if page, at, ok := d.v.ToPage(int(pt.X), int(pt.Y)); ok && c.linkAt(d, page, at) != nil && *c.linkAt(d, page, at) == *link {
			c.a.follow(d, link)
		}
	case drag == dragTool:
		c.toolUp(d, pt)
	case drag == dragAnnot:
		c.dropAnnot(d, pt)
	case drag == dragSelect:
		if d.sel.active() {
			c.a.selected(d)
		}
	}
	if m.over >= 0 && !m.moved && !d.sel.active() {
		d.picked, d.pickedPage = m.over, m.overPage
		c.redraw()
	}
	m.over = -1
	c.hover(pt)
	c.a.update()
}

// cancel stops what the mouse is doing; it reports whether there was
// something to stop.
func (c *canvas) cancel() bool {
	busy := c.mouse.drag != dragNone || c.editing()
	if c.mouse.drag != dragNone {
		c.endDrag()
		win.ReleaseCapture()
	}
	c.cancelEditor()
	c.cancelTool()
	if busy {
		c.redraw()
	}
	return busy
}

// follow goes where a link leads.
func (a *App) follow(d *document, l *engine.Link) {
	switch {
	case l.URI != "":
		a.openURI(d, l.URI)
	case l.Page >= 0 && l.Page < d.doc.NumPages():
		d.remember()
		at := l.At
		d.v.GoTo(l.Page, &at)
		a.scrolled()
	}
}

// openURI opens an address of a link. Only what a browser or a mail
// program opens is started: a document is not to start programs.
func (a *App) openURI(d *document, uri string) {
	lower := strings.ToLower(uri)
	switch {
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"), strings.HasPrefix(lower, "mailto:"):
		shellOpen(a.wnd.Hwnd(), uri)
	case strings.HasPrefix(uri, "#"):
		if page, at, ok := d.doc.NamedDest(uri[1:]); ok {
			d.remember()
			d.v.GoTo(page, &at)
			a.scrolled()
		}
	default:
		a.say("This link is not followed: " + uri)
	}
}

func (c *canvas) contextMenu(at win.POINT) {
	d := c.doc()
	if d == nil {
		if c.a.doc() == nil {
			pt := at
			c.Hwnd().ScreenToClientPt(&pt)
			c.a.home.menu(pt, at)
		}
		return
	}
	a := c.a
	if at.X == -1 && at.Y == -1 { // from the keyboard
		rc, _ := c.Hwnd().GetClientRect()
		at = win.POINT{X: rc.Right / 2, Y: rc.Bottom / 2}
		c.Hwnd().ClientToScreenPt(&at)
	}
	pt := at
	c.Hwnd().ScreenToClientPt(&pt)
	page, pos, onPage := d.v.ToPage(int(pt.X), int(pt.Y))
	m, _ := win.CreatePopupMenu()
	defer m.DestroyMenu()
	const copyLink, editNote, left, right = cmdLocal, cmdLocal + 1, cmdLocal + 2, cmdLocal + 3
	var link *engine.Link
	if onPage {
		link = c.linkAt(d, page, pos)
		if i := c.annotAt(d, page, pos); i >= 0 {
			d.picked, d.pickedPage = i, page
			c.redraw()
			appendMenu(m, mfString, uintptr(editNote), "&Edit the note...")
			a.menuItems(m, cmdDelete, nil)
		}
	}
	if link != nil && link.URI != "" {
		appendMenu(m, mfString, uintptr(copyLink), "Copy the &link address")
		appendMenu(m, mfSeparator, 0, "")
	}
	if d.sel.active() && isPDF(a) {
		a.menuItems(m, cmdCopy, cmdToolHighlight, cmdToolUnderline, cmdToolStrikeOut, nil)
	} else {
		a.menuItems(m, cmdCopy)
	}
	a.menuItems(m, cmdSelectAll, nil, cmdBack, cmdForward, nil, cmdZoomIn, cmdZoomOut, cmdFitWidth, cmdFitPage, nil)
	if onPage && a.rotateItems(m, d, left, right, "page") {
		appendMenu(m, mfSeparator, 0, "")
	}
	a.menuItems(m, cmdAddFavorite, cmdPrint, cmdProperties)
	if a.full.on {
		a.menuItems(m, nil, cmdEscape)
	}
	switch id := a.popup(m, at); id {
	case 0:
	case copyLink:
		setClipboardText(a.wnd.Hwnd(), link.URI)
	case left:
		a.rotatePages(d, []int{page}, -1)
	case right:
		a.rotatePages(d, []int{page}, 1)
	case editNote:
		a.editNote(d, d.pickedPage, d.picked)
	case cmdToolHighlight, cmdToolUnderline, cmdToolStrikeOut:
		a.markSelection(d, map[uint16]engine.AnnotType{cmdToolHighlight: engine.Highlight, cmdToolUnderline: engine.Underline, cmdToolStrikeOut: engine.StrikeOut}[id])
	default:
		a.run(id)
	}
}

// selected is called when a selection was made with the mouse.
func (a *App) selected(d *document) {
	// With a text markup tool the selection becomes the markup at once.
	switch a.tool {
	case toolHighlight:
		a.markSelection(d, engine.Highlight)
	case toolUnderline:
		a.markSelection(d, engine.Underline)
	case toolStrikeOut:
		a.markSelection(d, engine.StrikeOut)
	case toolSquiggly:
		a.markSelection(d, engine.Squiggly)
	}
}

func (a *App) copySelection() {
	d := a.doc()
	if d == nil || !d.sel.active() {
		return
	}
	restore := waitCursor()
	text := d.selectedText()
	restore()
	if setClipboardText(a.wnd.Hwnd(), text) {
		a.say("Copied")
	}
}

func (a *App) selectAll() {
	d := a.doc()
	if d == nil || d.doc == nil {
		return
	}
	last := d.doc.NumPages() - 1
	d.sel = selection{textPos{0, 0}, textPos{last, d.text(last).Len()}, true}
	a.canvas.redraw()
}

const gmemMoveable = 0x0002

// setClipboardText puts text on the clipboard.
func setClipboardText(owner win.HWND, text string) bool {
	u, err := syscallUTF16(text)
	if err != nil {
		return false
	}
	if r, _, _ := procOpenClipboard.Call(uintptr(owner)); r == 0 {
		return false
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	h, _, _ := procGlobalAlloc.Call(gmemMoveable, uintptr(len(u)*2))
	if h == 0 {
		return false
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		procGlobalFree.Call(h)
		return false
	}
	copy(unsafeSlice16(p, len(u)), u)
	procGlobalUnlock.Call(h)
	if r, _, _ := procSetClipboardData.Call(cfUnicodeText, h); r == 0 {
		procGlobalFree.Call(h)
		return false
	}
	return true
}
