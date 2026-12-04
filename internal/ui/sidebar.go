//go:build windows

package ui

// The side bar: a row of buttons that choose what it shows, and below it
// the pages of the document as small pictures, or its bookmarks, comments or
// layers as a tree. The gap between the side bar and the pages
// can be dragged, as in scp4win; the width is kept in 96-DPI units.

import (
	"fmt"
	"math"
	"strings"
	"unsafe"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/tiles"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

var panels = []struct{ name, title, icon string }{
	{"pages", "Pages", "grid"},
	{"bookmarks", "Bookmarks", "bookmark"},
	{"comments", "Comments", "comment"},
	{"layers", "Layers", "layer"},
}

type sidebar struct {
	a      *App
	head   *ui.Control
	tree   *ui.TreeView
	thumbs *ui.Control

	shown   bool
	hot     int
	loaded  *document // what the tree shows,
	panel   string    // and which part of it
	gen     uint64
	syncing bool
	page    int // the page the thumbnails mark

	scroll     int
	thumbWants []tiles.Want
	mem        uintptr
	box        int // the room for a thumbnail when all were drawn the last time

	dropAt   int // a file that is dragged over the pages comes before this one; -1 for none
	dropping bool
	target   *win.IDropTarget
}

// node is what an item of the tree leads to.
type node struct {
	page  int
	at    engine.Point
	uri   string
	annot int // the number of an annotation on the page, or -1
	layer int // the number of a layer, or -1
}

func newSidebar(a *App) *sidebar {
	s := &sidebar{a: a, hot: -1, page: -1, dropAt: -1}
	s.head = ui.NewControl(a.wnd, ui.OptsControl().
		ClassName("Pdf4WinSideHead").
		ClassCursor(win.HCURSOR(loadCursor(idcArrow))).
		Style(co.WS_CHILD).
		ExStyle(co.WS_EX_LEFT).
		Size(200, 34))
	s.tree = ui.NewTreeView(a.wnd, ui.OptsTreeView().
		CtrlStyle(co.TVS_HASBUTTONS|co.TVS_LINESATROOT|co.TVS_SHOWSELALWAYS|co.TVS_FULLROWSELECT|co.TVS_NOHSCROLL|co.TVS_INFOTIP).
		WndStyle(co.WS_CHILD|co.WS_TABSTOP).
		WndExStyle(co.WS_EX_LEFT).
		Size(200, 300))
	s.thumbs = ui.NewControl(a.wnd, ui.OptsControl().
		ClassName("Pdf4WinThumbs").
		ClassCursor(win.HCURSOR(loadCursor(idcArrow))).
		Style(co.WS_CHILD|co.WS_VSCROLL).
		ExStyle(co.WS_EX_LEFT).
		Size(200, 300))
	s.events()
	return s
}

func (s *sidebar) headHeight() int32 { return px(34) }

// place puts the side bar in a part of the window; a width of 0 hides it.
func (s *sidebar) place(x, y, w, h int32) {
	s.shown = w > 0
	if !s.shown {
		for _, c := range []win.HWND{s.head.Hwnd(), s.tree.Hwnd(), s.thumbs.Hwnd()} {
			c.ShowWindow(co.SW_HIDE)
		}
		return
	}
	flags := co.SWP_NOZORDER | co.SWP_NOACTIVATE
	hh := s.headHeight()
	s.head.Hwnd().SetWindowPos(0, win.POINT{X: x, Y: y}, win.SIZE{Cx: w, Cy: hh}, flags|co.SWP_SHOWWINDOW)
	body := win.SIZE{Cx: w, Cy: max(0, h-hh)}
	if s.a.cfg.SidebarPanel == "pages" {
		s.tree.Hwnd().ShowWindow(co.SW_HIDE)
		s.thumbs.Hwnd().SetWindowPos(0, win.POINT{X: x, Y: y + hh}, body, flags|co.SWP_SHOWWINDOW)
	} else {
		s.thumbs.Hwnd().ShowWindow(co.SW_HIDE)
		s.tree.Hwnd().SetWindowPos(0, win.POINT{X: x, Y: y + hh}, body, flags|co.SWP_SHOWWINDOW)
	}
	s.fill()
}

func (s *sidebar) events() {
	on := s.head.On()
	on.WmEraseBkgnd(func(_ ui.WmEraseBkgnd) int { return 1 })
	on.WmPaint(s.paintHead)
	on.WmMouseMove(func(p ui.WmMouse) {
		trackLeave(s.head.Hwnd())
		if i := s.hitHead(p.Pos()); i != s.hot {
			s.hot = i
			invalidate(s.head.Hwnd())
		}
	})
	on.Wm(co.WM_MOUSELEAVE, func(_ ui.Wm) uintptr {
		s.hot = -1
		invalidate(s.head.Hwnd())
		return 0
	})
	on.WmLButtonDown(func(p ui.WmMouse) {
		if i := s.hitHead(p.Pos()); i >= 0 {
			s.a.showPanel(panels[i].name)
			s.a.update()
		}
	})

	s.tree.On().TvnSelChanged(func(p *win.NMTREEVIEW) {
		if s.syncing {
			return
		}
		if n, ok := s.tree.Item(p.ItemNew.HItem).Data().(node); ok {
			s.open(n)
		}
	})
	s.tree.On().NmClick(func() int {
		// A click on a layer shows or hides it, also when it was selected
		// already.
		if s.panel == "layers" {
			if item, ok := s.itemAtCursor(); ok {
				if n, ok := item.Data().(node); ok && n.layer >= 0 {
					s.a.toggleLayer(n.layer)
				}
			}
		}
		return 0
	})
	s.tree.On().NmReturn(func() int {
		if item, ok := s.tree.SelectedItem(); ok {
			if n, ok := item.Data().(node); ok {
				s.open(n)
				s.a.focusPages()
			}
		}
		return 1
	})

	ton := s.thumbs.On()
	ton.WmEraseBkgnd(func(_ ui.WmEraseBkgnd) int { return 1 })
	ton.WmPaint(s.paintThumbs)
	ton.WmSize(func(_ ui.WmSize) { s.scrollThumbs(s.scroll) })
	ton.WmVScroll(func(p ui.WmScroll) {
		rc, _ := s.thumbs.Hwnd().GetClientRect()
		pos := s.scroll
		switch p.Request() {
		case co.SB_REQ_LINEUP:
			pos -= int(px(40))
		case co.SB_REQ_LINEDOWN:
			pos += int(px(40))
		case co.SB_REQ_PAGEUP:
			pos -= int(rc.Bottom) * 9 / 10
		case co.SB_REQ_PAGEDOWN:
			pos += int(rc.Bottom) * 9 / 10
		case co.SB_REQ_THUMBTRACK, co.SB_REQ_THUMBPOSITION:
			si := scrollInfo{mask: sifTrackPos}
			si.size = uint32(unsafe.Sizeof(si))
			procGetScrollInfo.Call(uintptr(s.thumbs.Hwnd()), sbVert, uintptr(unsafe.Pointer(&si)))
			pos = int(si.trackPos)
		}
		s.scrollThumbs(pos)
	})
	ton.Wm(wmMouseWheel, func(p ui.Wm) uintptr {
		s.scrollThumbs(s.scroll - int(int16(p.WParam>>16))*int(px(120))/120)
		return 0
	})
	s.pageEvents()
	ton.WmLButtonDown(func(p ui.WmMouse) {
		if d := s.a.doc(); d != nil && d.doc != nil {
			s.click(s.pageAt(d, int(p.Pos().Y)), p.HasCtrl(), p.HasShift())
		}
	})
}

func (s *sidebar) itemAtCursor() (ui.TreeViewItem, bool) {
	pt, err := win.GetCursorPos()
	if err != nil {
		return ui.TreeViewItem{}, false
	}
	s.tree.Hwnd().ScreenToClientPt(&pt)
	hit := struct {
		pt    win.POINT
		flags uint32
		item  win.HTREEITEM
	}{pt: pt}
	s.tree.Hwnd().SendMessage(co.TVM_HITTEST, 0, win.LPARAM(unsafe.Pointer(&hit)))
	if hit.item == 0 || hit.flags&0x0046 == 0 { // on the icon, the label or right of it
		return ui.TreeViewItem{}, false
	}
	return s.tree.Item(hit.item), true
}

// open goes where an item of the tree leads.
func (s *sidebar) open(n node) {
	a := s.a
	d := a.doc()
	if d == nil || d.doc == nil {
		return
	}
	switch {
	case n.uri != "":
		a.openURI(d, n.uri)
	case n.page >= 0 && n.page < d.doc.NumPages():
		d.remember()
		at := n.at
		d.v.GoTo(n.page, &at)
		if n.annot >= 0 {
			d.picked, d.pickedPage = n.annot, n.page
		}
		a.scrolled()
	}
}

func (s *sidebar) hitHead(pt win.POINT) int {
	for i := range panels {
		if inRect(s.headButton(i), pt) {
			return i
		}
	}
	return -1
}

func (s *sidebar) headButton(i int) win.RECT {
	x := px(6) + int32(i)*px(32)
	return win.RECT{Left: x, Top: px(3), Right: x + px(30), Bottom: s.headHeight() - px(3)}
}

func (s *sidebar) paintHead() {
	h := s.head.Hwnd()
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
	title := ""
	for i, p := range panels {
		it := &rbItem{icon: p.icon, kind: rbSmall, rc: s.headButton(i), checked: p.name == s.a.cfg.SidebarPanel}
		paintButton(hdc, it, i == s.hot, false)
		if it.checked {
			title = p.title
		}
	}
	old, _, _ := procSelectObject.Call(hdc, uiFont(0, 0))
	left := s.headButton(len(panels)-1).Right + px(10)
	drawText(hdc, title, win.RECT{Left: left, Top: 0, Right: rc.Right - px(6), Bottom: rc.Bottom}, dtVCenter|dtSingleLine|dtEndEllipsis, colors.textDim)
	procSelectObject.Call(hdc, old)
	buf.blit(uintptr(hdcW), 0, 0)
}

// themeTree gives a tree the colours and the font of the window.
func themeTree(h win.HWND, back uint32) {
	themeControl(h)
	h.SendMessage(co.TVM_SETBKCOLOR, 0, win.LPARAM(back))
	h.SendMessage(co.TVM_SETTEXTCOLOR, 0, win.LPARAM(colors.text))
	h.SendMessage(co.WM_SETFONT, win.WPARAM(uiFont(0, 0)), 1)
}

func (s *sidebar) applyTheme() {
	themeTree(s.tree.Hwnd(), colors.bar)
	allowDark(s.thumbs.Hwnd())
	if darkMode {
		setTheme(s.thumbs.Hwnd(), "DarkMode_Explorer")
	} else {
		setTheme(s.thumbs.Hwnd(), "Explorer")
	}
}

// load is called when another document is shown.
func (s *sidebar) load(d *document) {
	s.scroll, s.page = 0, -1
	s.fill()
}

// fill makes the tree show the chosen part of the document. It does
// nothing when the tree shows it already.
func (s *sidebar) fill() {
	a := s.a
	d := a.doc()
	panel := a.cfg.SidebarPanel
	invalidate(s.head.Hwnd())
	if !s.shown || d == nil || d.doc == nil {
		return
	}
	if panel == "pages" {
		s.scrollThumbs(s.scroll)
		return
	}
	if s.loaded == d && s.panel == panel && s.gen == d.gen {
		return
	}
	s.loaded, s.panel, s.gen = d, panel, d.gen
	s.syncing = true
	defer func() { s.syncing = false }()
	h := s.tree.Hwnd()
	h.SendMessage(co.WM_SETREDRAW, 0, 0)
	s.tree.DeleteAllItems()
	switch panel {
	case "bookmarks":
		if len(d.outline) == 0 {
			s.tree.AddRoot("This document has no bookmarks")
		}
		var add func(parent *ui.TreeViewItem, list []engine.Outline, depth int)
		add = func(parent *ui.TreeViewItem, list []engine.Outline, depth int) {
			for i := range list {
				o := &list[i]
				var item ui.TreeViewItem
				title := strings.TrimSpace(o.Title)
				if title == "" {
					title = "(no title)"
				}
				if parent == nil {
					item = s.tree.AddRoot(title)
				} else {
					item = parent.AddChild(title)
				}
				item.SetData(node{page: o.Page, at: o.At, uri: o.URI, annot: -1, layer: -1})
				if depth < 32 {
					add(&item, o.Children, depth+1)
				}
				if o.Open && len(o.Children) > 0 {
					item.Expand(true)
				}
			}
		}
		add(nil, d.outline, 0)
	case "comments":
		restore := waitCursor()
		count := 0
		for page := 0; page < d.doc.NumPages() && count < 5000; page++ {
			list := d.doc.Annots(page)
			if len(list) == 0 {
				continue
			}
			root := s.tree.AddRoot(fmt.Sprintf("Page %s", d.label(page)))
			root.SetData(node{page: page, annot: -1, layer: -1})
			for _, an := range list {
				text := annotName(an.Type)
				if c := strings.Join(strings.Fields(an.Contents), " "); c != "" {
					text += ": " + c
				}
				if an.Author != "" {
					text += " (" + an.Author + ")"
				}
				item := root.AddChild(text)
				item.SetData(node{page: page, at: engine.Point{X: an.Rect.X0, Y: an.Rect.Y0}, annot: an.Index, layer: -1})
				count++
			}
			root.Expand(true)
		}
		restore()
		if count == 0 {
			s.tree.AddRoot("This document has no comments")
		}
	case "layers":
		layers := d.doc.Layers()
		if len(layers) == 0 {
			s.tree.AddRoot("This document has no layers")
		}
		for i, l := range layers {
			item := s.tree.AddRoot(layerText(l))
			item.SetData(node{page: -1, annot: -1, layer: i})
		}
	}
	h.SendMessage(co.WM_SETREDRAW, 1, 0)
	invalidate(h)
}

func layerText(l engine.Layer) string {
	if l.On {
		return "☑ " + l.Name
	}
	return "☐ " + l.Name
}

// annotName is the name of a kind of annotation as the user knows it.
func annotName(subtype string) string {
	switch subtype {
	case "Text":
		return "Note"
	case "FreeText":
		return "Text"
	case "StrikeOut":
		return "Strike out"
	case "Ink":
		return "Drawing"
	case "Square":
		return "Rectangle"
	case "Circle":
		return "Ellipse"
	case "FileAttachment":
		return "Attachment"
	}
	return subtype
}

// toggleLayer shows or hides a layer of the document.
func (a *App) toggleLayer(i int) {
	d := a.doc()
	if d == nil || d.doc == nil {
		return
	}
	layers := d.doc.Layers()
	if i < 0 || i >= len(layers) {
		return
	}
	layers[i].On = !layers[i].On
	d.layers = layers
	d.doc.SetLayers(layers)
	a.cache.Forget(d.gen)
	d.gen = lastGen.Add(1)
	a.side.loaded = nil
	a.side.fill()
	a.canvas.redraw()
}

// showPanel shows a part of the side bar; choosing the one that is shown
// hides the side bar.
func (a *App) showPanel(name string) {
	if a.cfg.Sidebar && a.cfg.SidebarPanel == name && a.side.shown {
		a.cfg.Sidebar = false
	} else {
		a.cfg.Sidebar, a.cfg.SidebarPanel = true, name
	}
	a.layout()
}

// sync is called when the page that is shown may have changed.
func (s *sidebar) sync() {
	d := s.a.doc()
	if !s.shown || d == nil || d.v == nil {
		return
	}
	if s.loaded != d || s.gen != d.gen || s.panel != s.a.cfg.SidebarPanel {
		s.fill()
	}
	if s.a.cfg.SidebarPanel != "pages" {
		return
	}
	if page := d.v.Current(); page != s.page {
		s.page = page
		// Keep the thumbnail of the page in sight.
		rc, _ := s.thumbs.Hwnd().GetClientRect()
		_, cell := s.thumbSize()
		top := page * cell
		if top < s.scroll || top+cell > s.scroll+int(rc.Bottom) {
			s.scrollThumbs(top - (int(rc.Bottom)-cell)/2)
		}
		invalidate(s.thumbs.Hwnd())
	}
}

// thumbSize is the width of the room for a thumbnail and the height of a
// row, with the page number below the picture.
func (s *sidebar) thumbSize() (box, cell int) {
	rc, _ := s.thumbs.Hwnd().GetClientRect()
	box = max(int(px(40)), min(int(rc.Right)-int(px(40)), int(px(180))))
	return box, box*4/3 + int(px(34))
}

// thumbWant asks for a thumbnail in the pixels that it is shown in, so that
// it is not stretched, which makes small text a blur.
func thumbWant(d *document, page, box int) tiles.Want {
	w := wholeWant(d, page)
	size := d.doc.PageSize(page)
	if d.v.Turn()&1 == 1 {
		size.W, size.H = size.H, size.W
	}
	w.Key.Scale = min(float64(box)/max(size.W, 1), float64(box*4/3)/max(size.H, 1))
	w.W = max(1, int(math.Round(size.W*w.Key.Scale)))
	w.H = max(1, int(math.Round(size.H*w.Key.Scale)))
	return w
}

func (s *sidebar) scrollThumbs(pos int) {
	d := s.a.doc()
	if d == nil || d.doc == nil {
		return
	}
	h := s.thumbs.Hwnd()
	rc, _ := h.GetClientRect()
	_, cell := s.thumbSize()
	total := cell * d.doc.NumPages()
	s.scroll = max(0, min(pos, total-int(rc.Bottom)))
	si := scrollInfo{mask: sifRange | sifPage | sifPos, max: int32(max(total-1, 0)), page: uint32(max(rc.Bottom, 0)), pos: int32(s.scroll)}
	si.size = uint32(unsafe.Sizeof(si))
	procSetScrollInfo.Call(uintptr(h), sbVert, uintptr(unsafe.Pointer(&si)), 1)
	invalidate(h)
}

func (s *sidebar) paintThumbs() {
	h := s.thumbs.Hwnd()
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
	s.thumbWants = s.thumbWants[:0]
	d := s.a.doc()
	if d != nil && d.doc != nil && d.v != nil {
		if s.mem == 0 {
			s.mem, _, _ = procCreateCompatibleDC.Call(hdc)
		}
		box, cell := s.thumbSize()
		boxH := box * 4 / 3
		old, _, _ := procSelectObject.Call(hdc, uiFont(0, 0))
		current := d.v.Current()
		first := s.scroll / cell
		last := min(d.doc.NumPages()-1, (s.scroll+int(rc.Bottom))/cell)
		rop := uintptr(srcCopy)
		if s.a.cfg.InvertColors {
			rop = notSrcCopy
		}
		complete := true
		for page := first; page <= last; page++ {
			top := int32(page*cell - s.scroll)
			// The picture as large as fits in the room, in the middle of it.
			want := thumbWant(d, page, box)
			w, ht := int32(want.W), int32(want.H)
			x := (rc.Right - w) / 2
			y := top + px(8) + (int32(boxH)-ht)/2
			pr := win.RECT{Left: x, Top: y, Right: x + w, Bottom: y + ht}
			if d.marked.Has(page) {
				blendRect(hdc, win.RECT{Left: 0, Top: top, Right: rc.Right, Bottom: top + int32(cell)}, colors.accent, 60)
			}
			if page == current {
				mark := win.RECT{Left: pr.Left - px(4), Top: pr.Top - px(4), Right: pr.Right + px(4), Bottom: pr.Bottom + px(4)}
				roundRect(hdc, mark, px(4), colors.accent, 0xFFFFFFFF)
			} else {
				frame := win.RECT{Left: pr.Left - 1, Top: pr.Top - 1, Right: pr.Right + 1, Bottom: pr.Bottom + 1}
				fillRect(hdc, &frame, colors.shadow)
			}
			fillRect(hdc, &pr, colors.page)
			b, _ := s.a.cache.Get(want.Key).(*dib)
			if b == nil {
				// Until it is drawn: the one of before the side bar got
				// another width, or the rough picture of the page.
				complete = false
				if b, _ = s.a.cache.Get(thumbWant(d, page, s.box).Key).(*dib); b == nil {
					b, _ = s.a.cache.Get(wholeWant(d, page).Key).(*dib)
				}
			}
			if b != nil {
				oldBmp, _, _ := procSelectObject.Call(s.mem, b.h)
				procSetStretchBltMode.Call(hdc, 4) // HALFTONE
				procSetBrushOrgEx.Call(hdc, 0, 0, 0)
				procStretchBlt.Call(hdc, uintptr(x), uintptr(y), uintptr(w), uintptr(ht), s.mem, 0, 0, uintptr(b.w), uintptr(b.y), rop)
				procSelectObject.Call(s.mem, oldBmp)
			}
			s.thumbWants = append(s.thumbWants, want)
			label := win.RECT{Left: 0, Top: top + px(8) + int32(boxH) + px(4), Right: rc.Right, Bottom: top + int32(cell)}
			color := colors.textDim
			if page == current {
				color = colors.text
			}
			drawText(hdc, d.label(page), label, dtCenter|dtSingleLine, color)
		}
		// The rows just out of sight too, so that scrolling finds them.
		for page := last + 1; page <= min(d.doc.NumPages()-1, last+4); page++ {
			s.thumbWants = append(s.thumbWants, thumbWant(d, page, box))
		}
		if complete {
			s.box = box
		}
		if s.dropAt >= 0 {
			y := max(int32(s.dropAt*cell-s.scroll), 0)
			y = min(y, rc.Bottom-px(3))
			bar := win.RECT{Left: px(12), Top: y, Right: rc.Right - px(12), Bottom: y + px(3)}
			fillRect(hdc, &bar, colors.accent)
		}
		procSelectObject.Call(hdc, old)
	}
	buf.blit(uintptr(hdcW), 0, 0)
	s.a.wantTiles()
}

// wants are the tiles that the thumbnails need.
func (s *sidebar) wants() []tiles.Want {
	if !s.shown || s.a.cfg.SidebarPanel != "pages" {
		return nil
	}
	return s.thumbWants
}

// tilesReady is called when tiles were drawn.
func (s *sidebar) tilesReady() {
	if s.shown && s.a.cfg.SidebarPanel == "pages" {
		invalidate(s.thumbs.Hwnd())
	}
}

// ---- the splitter ----

func splitterWidth() int32 { return px(5) }

// inSplitter reports whether a point of the window is on the gap between
// the side bar and the pages.
func (a *App) inSplitter(pt win.POINT) bool {
	return a.sideW > 0 && pt.X >= a.sideW && pt.X < a.sideW+splitterWidth() && pt.Y >= a.contentTop && pt.Y < a.contentBottom
}

func (a *App) splitterEvents() {
	on := a.wnd.On()
	// windigo does not call DefWindowProc when a handler exists, so the
	// cursor of the window's own area is set here; over a child control the
	// child sets its own.
	on.WmSetCursor(func(p ui.WmSetCursor) bool {
		if p.Hwnd() != a.wnd.Hwnd() {
			return false
		}
		if p.Raw.LParam.LoWord() != 1 { // not HTCLIENT: the borders and the title bar
			return a.wnd.Hwnd().DefWindowProc(co.WM_SETCURSOR, p.Raw.WParam, p.Raw.LParam) != 0
		}
		pt, err := win.GetCursorPos()
		if err == nil {
			a.wnd.Hwnd().ScreenToClientPt(&pt)
		}
		if a.splitDrag || err == nil && a.inSplitter(pt) {
			procSetCursor.Call(loadCursor(32644)) // IDC_SIZEWE
		} else {
			procSetCursor.Call(loadCursor(idcArrow))
		}
		return true
	})
	on.WmLButtonDown(func(p ui.WmMouse) {
		if a.inSplitter(p.Pos()) {
			a.splitDrag = true
			a.splitOffset = p.Pos().X - a.sideW
			a.wnd.Hwnd().SetCapture()
		}
	})
	on.WmMouseMove(func(p ui.WmMouse) {
		if !a.splitDrag {
			return
		}
		w := int(p.Pos().X-a.splitOffset) * 96 / screenDpi()
		if w = max(120, min(w, 800)); w != a.cfg.SidebarWidth {
			a.cfg.SidebarWidth = w
			a.layout()
		}
	})
	on.WmLButtonUp(func(_ ui.WmMouse) {
		if a.splitDrag {
			a.splitDrag = false
			win.ReleaseCapture()
		}
	})
	on.WmCaptureChanged(func(_ ui.WmCaptureChanged) { a.splitDrag = false })
	on.WmLButtonDblClk(func(p ui.WmMouse) {
		if a.inSplitter(p.Pos()) {
			a.cfg.SidebarWidth = 240
			a.layout()
		}
	})
	on.WmPaint(func() {
		h := a.wnd.Hwnd()
		var ps win.PAINTSTRUCT
		hdc, err := h.BeginPaint(&ps)
		if err != nil {
			return
		}
		defer h.EndPaint(&ps)
		// Only the gap is the window's own: the rest is its children.
		rc := win.RECT{Left: a.sideW, Top: a.contentTop, Right: a.sideW + splitterWidth(), Bottom: a.contentBottom}
		if a.sideW > 0 {
			fillRect(uintptr(hdc), &rc, colors.bar)
			line(uintptr(hdc), rc.Right-1, rc.Top, rc.Right-1, rc.Bottom, colors.barLine)
		}
	})
}
