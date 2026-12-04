//go:build windows

package ui

// Annotations and forms. An edit is not made in the document that is shown:
// it is added to the list of changes of the tab, and a goroutine has the
// write side make all changes of that list in a copy of the file, which is
// then read and shown in place of the old one. Until that copy is there the
// new annotation is painted over the page here. Undo takes a change off
// the list and Save writes the copy.

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"strconv"
	"strings"
	"unsafe"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
	"github.com/rodrigocfd/windigo/x/winsh"
)

type toolKind int

const (
	toolSelect toolKind = iota
	toolHighlight
	toolUnderline
	toolStrikeOut
	toolSquiggly
	toolNote
	toolText
	toolInk
	toolSquare
	toolCircle
	toolLine
	toolStamp
	toolSign
	toolMeasure
	toolZoom
)

// annotColors are the colours to choose from.
var annotColors = []struct{ name, hex string }{
	{"Yellow", "FFE600"}, {"Green", "7BE87B"}, {"Blue", "7CC4FF"}, {"Pink", "FF9BD2"},
	{"Orange", "FFB44C"}, {"Red", "E81123"}, {"Dark blue", "0B4F9E"}, {"Black", "000000"},
}

var stamps = []string{"Approved", "Not Approved", "Draft", "Final", "Confidential", "For Comment",
	"For Public Release", "Not For Public Release", "Experimental", "Expired", "As Is", "Departmental", "Sold", "Top Secret"}

// rgb reads a colour as the settings have it, "RRGGBB".
func rgb(hex string) [3]float64 {
	n, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return [3]float64{1, 0.9, 0}
	}
	return [3]float64{float64(n>>16&0xFF) / 255, float64(n>>8&0xFF) / 255, float64(n&0xFF) / 255}
}

// gdiColor is a colour of an annotation as GDI wants it.
func gdiColor(c [3]float64) uint32 {
	return colorref(uint8(c[0]*255+0.5), uint8(c[1]*255+0.5), uint8(c[2]*255+0.5))
}

// markup tells whether a kind of annotation lies over text.
func markup(subtype string) bool {
	switch subtype {
	case "Highlight", "Underline", "StrikeOut", "Squiggly":
		return true
	}
	return false
}

func (a *App) setTool(t toolKind) {
	a.canvas.cancelTool()
	if t == a.tool && t != toolSelect {
		t = toolSelect // the button of the tool that is on turns it off
	}
	a.tool = t
	if t == toolSign && a.cfg.Signature == "" && !a.chooseSignature() {
		a.tool = toolSelect
	}
	hint := map[toolKind]string{
		toolHighlight: "Select text to highlight it", toolUnderline: "Select text to underline it",
		toolStrikeOut: "Select text to strike it out", toolSquiggly: "Select text to put a squiggly line under it",
		toolNote: "Click where the note goes", toolText: "Click where the text goes", toolInk: "Draw with the mouse",
		toolSquare: "Drag to draw a rectangle", toolCircle: "Drag to draw an ellipse", toolLine: "Drag to draw a line",
		toolStamp: "Click where the stamp goes", toolSign: "Click where the signature goes",
		toolMeasure: "Drag to measure a distance", toolZoom: "Drag around what you want to see larger",
	}[a.tool]
	if hint != "" {
		hint += "; Esc stops"
	}
	a.status = hint
	a.wnd.Hwnd().KillTimer(timerStatus)
	a.canvas.redraw()
}

// colorMenu adds the colours to a menu.
func (a *App) colorMenu(m win.HMENU) {
	sub, _ := win.CreatePopupMenu()
	for i, c := range annotColors {
		flags := uintptr(mfString)
		if strings.EqualFold(c.hex, a.cfg.HighlightColor) {
			flags |= mfChecked
		}
		appendMenu(sub, flags, uintptr(cmdColor)+uintptr(i), c.name)
	}
	a.menuItems(m, nil, sub, "&Color")
}

// setColor sets the colour of new annotations.
func (a *App) setColor(i int) {
	if i >= 0 && i < len(annotColors) {
		a.cfg.HighlightColor = annotColors[i].hex
		a.cfg.InkColor = annotColors[i].hex
	}
}

// ---- the list of changes ----

// change adds an edit to a document and has it made.
func (a *App) change(d *document, c engine.Change) {
	if d == nil || d.doc == nil || d.doc.Kind() != engine.KindPDF {
		a.say("Only PDF files can be changed")
		return
	}
	// A field has a name; anything else is on a page, and the number that
	// the page has in the window is about to be that of another.
	if d.busyPages() && c.Op != engine.SetField {
		a.say("Wait until the pages are in place")
		return
	}
	a.addChange(d, c)
}

func (a *App) addChange(d *document, c engine.Change) {
	if d.saved > len(d.changes) {
		d.saved = -1 // the changes that were saved and undone are gone for good
	}
	d.changes = append(d.changes, c)
	if c.MovesPages() {
		d.pagesMove(c, false)
	}
	d.redo = nil
	d.pending = append(d.pending, c)
	d.picked = -1
	a.build(d)
	a.canvas.redraw()
	a.update()
}

// build has the changes of a document made in a copy of its file, in a
// goroutine. One build runs at a time; what comes in meanwhile is made
// right after.
func (a *App) build(d *document) {
	if d.building {
		d.rebuild = true
		return
	}
	d.building, d.rebuild = true, false
	changes := append([]engine.Change(nil), d.changes...)
	waiting := len(d.pending)
	data, name, password := d.data, d.name, d.password
	go func() {
		var doc engine.Document
		work, err := engine.Apply(data, password, changes)
		if err == nil {
			doc, err = engine.Load(work, name, password)
		}
		a.post(func() {
			d.building = false
			if !a.isOpen(d) || !bytes.Equal(d.data[:min(len(d.data), 64)], data[:min(len(data), 64)]) || len(d.data) != len(data) {
				if doc != nil {
					doc.Close() // the tab is gone, or the file was read again
				}
				return
			}
			defer func() { d.moving = d.moving && d.building }()
			if err != nil {
				d.goAfter = nil
				// The newest change of this build is the one that could not
				// be made: the ones before it were made before.
				if n := len(changes); n > 0 && n <= len(d.changes) {
					d.changes = append(d.changes[:n-1], d.changes[n:]...)
				}
				d.pending = nil
				a.say("That cannot be done: " + lastPart(err.Error()))
				if d.rebuild || len(d.changes) != len(changes)-1 {
					a.build(d)
				}
				a.canvas.redraw()
				a.update()
				return
			}
			if len(changes) == 0 {
				work = nil
			}
			d.work = work
			d.pending = d.pending[min(waiting, len(d.pending)):]
			a.swapDoc(d, doc)
			if d.rebuild {
				a.build(d)
			}
			a.canvas.redraw()
			a.update()
		})
	}()
}

// lastPart is an error without what the layers below put before it.
func lastPart(s string) string {
	if i := strings.LastIndex(s, ": "); i >= 0 {
		return s[i+2:]
	}
	return s
}

func (a *App) undo() {
	d := a.doc()
	if d == nil || len(d.changes) == 0 {
		return
	}
	if d.busyPages() {
		a.say("Wait until the pages are in place")
		return
	}
	n := len(d.changes) - 1
	if d.changes[n].MovesPages() {
		d.pagesMove(d.changes[n], true)
	}
	d.redo = append(d.redo, d.changes[n])
	d.changes = d.changes[:n]
	d.pending, d.picked = nil, -1
	a.build(d)
}

func (a *App) redo() {
	d := a.doc()
	if d == nil || len(d.redo) == 0 {
		return
	}
	if d.busyPages() {
		a.say("Wait until the pages are in place")
		return
	}
	n := len(d.redo) - 1
	c := d.redo[n]
	if c.MovesPages() {
		d.pagesMove(c, false)
	}
	d.redo = d.redo[:n]
	d.changes = append(d.changes, c)
	d.pending = append(d.pending, c)
	a.build(d)
	a.canvas.redraw()
}

func (a *App) toggleAnnotations() {
	a.hideAnnots = !a.hideAnnots
	for _, d := range a.docs {
		if d.doc != nil {
			d.doc.SetAnnotations(!a.hideAnnots)
			a.cache.Forget(d.gen)
			d.gen = lastGen.Add(1)
		}
	}
	a.canvas.redraw()
}

// newAnnot is an annotation with what all new ones have.
func (a *App) newAnnot(t engine.AnnotType) engine.NewAnnot {
	n := engine.NewAnnot{Type: t, Author: a.cfg.Author, Width: 1.5, FontSize: 12}
	switch t {
	case engine.Highlight, engine.Underline, engine.StrikeOut, engine.Squiggly, engine.Note:
		n.Color = rgb(a.cfg.HighlightColor)
	default:
		n.Color = rgb(a.cfg.InkColor)
	}
	if t == engine.Underline || t == engine.StrikeOut || t == engine.Squiggly {
		// Yellow is for highlighting: a line in it does not show.
		if strings.EqualFold(a.cfg.HighlightColor, "FFE600") {
			n.Color = rgb("E81123")
		}
	}
	return n
}

// markSelection makes the selected text a highlight, or puts a line under
// or through it.
func (a *App) markSelection(d *document, t engine.AnnotType) {
	if d == nil || !d.sel.active() {
		return
	}
	from, to := d.sel.ordered()
	for page := from.page; page <= to.page; page++ {
		text := d.text(page)
		s, e, _ := d.sel.span(page)
		if e < 0 {
			e = text.Len()
		}
		quads := text.Rects(s, e)
		if len(quads) == 0 {
			continue
		}
		n := a.newAnnot(t)
		n.Quads = quads
		n.Contents = strings.Join(strings.Fields(text.String(s, e)), " ")
		for _, q := range quads {
			n.Rect = n.Rect.Union(q)
		}
		a.change(d, engine.Change{Op: engine.AddAnnot, Page: page, Annot: n})
	}
	d.sel = selection{}
	a.canvas.redraw()
}

// deleteSelected removes the annotation that is selected.
func (a *App) deleteSelected() {
	d := a.doc()
	if d == nil || d.picked < 0 {
		return
	}
	if an, ok := d.annot(d.pickedPage, d.picked); ok {
		a.change(d, engine.Change{Op: engine.DeleteAnnot, Page: d.pickedPage, Index: an.Index, Was: an})
	}
}

// annot finds an annotation of a page by its number.
func (d *document) annot(page, index int) (engine.Annot, bool) {
	for _, an := range d.pageAnnots(page) {
		if an.Index == index {
			return an, true
		}
	}
	return engine.Annot{}, false
}

// editNote changes the text of an annotation.
func (a *App) editNote(d *document, page, index int) {
	an, ok := d.annot(page, index)
	if !ok {
		return
	}
	if s, ok := a.prompt(annotName(an.Type), "Text:", an.Contents, false); ok && s != an.Contents {
		a.change(d, engine.Change{Op: engine.EditAnnot, Page: page, Index: an.Index, Was: an, Annot: engine.NewAnnot{Contents: s}})
	}
}

// chooseSignature asks for the picture that the signature tool puts on
// pages.
func (a *App) chooseSignature() bool {
	types := []winsh.COMDLG_FILTERSPEC{{Name: "Pictures (*.png;*.jpg;*.gif)", Spec: "*.png;*.jpg;*.jpeg;*.gif"}}
	a.wnd.Hwnd().MessageBox("Choose a picture of your signature: a scan or a photo of it on white paper, or a PNG file with a see-through background.\n\nThe picture is put on the page as it is. It is not a digital signature.", "Signature", co.MB_ICONINFORMATION)
	paths := openFileDialog(a.wnd.Hwnd(), a.cfg.Signature, types)
	if len(paths) == 0 {
		return false
	}
	if _, _, err := loadPicture(paths[0]); err != nil {
		a.wnd.Hwnd().MessageBox("That picture cannot be used.\n\n"+err.Error(), appName, co.MB_ICONEXCLAMATION)
		return false
	}
	a.cfg.Signature = paths[0]
	return true
}

// loadPicture reads a picture as PNG, with its width for a height of 1.
func loadPicture(path string) (data []byte, aspect float64, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, err
	}
	b := img.Bounds()
	if b.Dx() < 1 || b.Dy() < 1 {
		return nil, 0, fmt.Errorf("the picture is empty")
	}
	aspect = float64(b.Dx()) / float64(b.Dy())
	if format == "png" {
		return raw, aspect, nil
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), aspect, nil
}

// ---- the tools ----

type toolState struct {
	page  int
	pts   []engine.Point
	start win.POINT
}

func (c *canvas) toolCursor() uintptr {
	switch c.a.tool {
	case toolHighlight, toolUnderline, toolStrikeOut, toolSquiggly:
		return loadCursor(idcIBeam)
	}
	return loadCursor(idcCross)
}

// toolDown starts a tool where the mouse went down; it reports whether the
// tool took the click.
func (c *canvas) toolDown(d *document, pt win.POINT) bool {
	a := c.a
	page, at, ok := d.v.ToPage(int(pt.X), int(pt.Y))
	switch a.tool {
	case toolHighlight, toolUnderline, toolStrikeOut, toolSquiggly:
		return false // the text is selected as always; the selection becomes the markup
	}
	if !ok {
		return true
	}
	switch a.tool {
	case toolNote:
		if s, ok := a.prompt("Sticky note", "Text of the note:", "", false); ok && strings.TrimSpace(s) != "" {
			n := a.newAnnot(engine.Note)
			n.Contents = s
			n.Rect = engine.Rect{X0: at.X, Y0: at.Y, X1: at.X + 20, Y1: at.Y + 20}
			a.change(d, engine.Change{Op: engine.AddAnnot, Page: page, Annot: n})
		}
	case toolText:
		if s, ok := a.prompt("Text", "Text to put on the page:", "", false); ok && strings.TrimSpace(s) != "" {
			n := a.newAnnot(engine.FreeText)
			n.Contents = s
			// Room for the text in bold Helvetica, which is how it is written.
			w := float64(len([]rune(s)))*n.FontSize*0.62 + 8
			n.Rect = engine.Rect{X0: at.X, Y0: at.Y - n.FontSize, X1: at.X + w, Y1: at.Y + n.FontSize*0.6}
			a.change(d, engine.Change{Op: engine.AddAnnot, Page: page, Annot: n})
		}
	case toolStamp:
		m, _ := win.CreatePopupMenu()
		defer m.DestroyMenu()
		for i, s := range stamps {
			appendMenu(m, mfString, uintptr(cmdStampKind)+uintptr(i), s)
		}
		screen := pt
		c.Hwnd().ClientToScreenPt(&screen)
		if id := a.popup(m, screen); id >= cmdStampKind && int(id-cmdStampKind) < len(stamps) {
			n := a.newAnnot(engine.Stamp)
			n.Stamp = stamps[id-cmdStampKind]
			n.Rect = engine.Rect{X0: at.X - 75, Y0: at.Y - 22, X1: at.X + 75, Y1: at.Y + 22}
			a.change(d, engine.Change{Op: engine.AddAnnot, Page: page, Annot: n})
		}
	case toolSign:
		data, aspect, err := loadPicture(a.cfg.Signature)
		if err != nil {
			a.cfg.Signature = ""
			a.setTool(toolSelect)
			a.say("The picture of the signature cannot be read")
			return true
		}
		h := 48.0
		w := h * aspect
		if w > 240 {
			w, h = 240, 240/aspect
		}
		n := a.newAnnot(engine.Stamp)
		n.Image = data
		n.Rect = engine.Rect{X0: at.X - w/2, Y0: at.Y - h/2, X1: at.X + w/2, Y1: at.Y + h/2}
		a.change(d, engine.Change{Op: engine.AddAnnot, Page: page, Annot: n})
		a.setTool(toolSelect)
	default: // the tools that are dragged
		c.tool = toolState{page: page, pts: []engine.Point{at, at}, start: pt}
		c.mouse.drag = dragTool
		c.Hwnd().SetCapture()
	}
	return true
}

func (c *canvas) toolMove(d *document, pt win.POINT) {
	at, ok := d.v.PointOn(c.tool.page, int(pt.X), int(pt.Y))
	if !ok || len(c.tool.pts) == 0 {
		return
	}
	if c.a.tool == toolInk {
		if last := c.tool.pts[len(c.tool.pts)-1]; math.Hypot(at.X-last.X, at.Y-last.Y) >= 1 {
			c.tool.pts = append(c.tool.pts, at)
		}
	} else {
		c.tool.pts[len(c.tool.pts)-1] = at
		if c.a.tool == toolMeasure {
			c.a.status = "Distance: " + distance(c.tool.pts[0], at)
			c.a.update()
		}
	}
	c.redraw()
}

// distance is the length between two points of a page, for the reader.
func distance(p, q engine.Point) string {
	pts := math.Hypot(q.X-p.X, q.Y-p.Y)
	if localeIsUS() {
		return fmt.Sprintf("%.2f in  (%.1f pt)", pts/72, pts)
	}
	return fmt.Sprintf("%.1f mm  (%.1f pt)", pts/72*25.4, pts)
}

func (c *canvas) toolUp(d *document, pt win.POINT) {
	a := c.a
	t := c.tool
	c.tool = toolState{}
	if len(t.pts) < 2 {
		return
	}
	p, q := t.pts[0], t.pts[len(t.pts)-1]
	box := engine.Rect{X0: p.X, Y0: p.Y, X1: q.X, Y1: q.Y}.Normalized()
	small := box.W() < 3 && box.H() < 3
	switch a.tool {
	case toolInk:
		n := a.newAnnot(engine.Ink)
		n.Strokes = [][]engine.Point{t.pts}
		for _, s := range t.pts {
			n.Rect = n.Rect.Union(engine.Rect{X0: s.X - 1, Y0: s.Y - 1, X1: s.X + 1, Y1: s.Y + 1})
		}
		a.change(d, engine.Change{Op: engine.AddAnnot, Page: t.page, Annot: n})
	case toolSquare, toolCircle:
		if small {
			break
		}
		kind := engine.Square
		if a.tool == toolCircle {
			kind = engine.Circle
		}
		n := a.newAnnot(kind)
		n.Rect = box
		a.change(d, engine.Change{Op: engine.AddAnnot, Page: t.page, Annot: n})
	case toolLine:
		if small {
			break
		}
		n := a.newAnnot(engine.Line)
		n.From, n.To, n.Rect = p, q, box
		a.change(d, engine.Change{Op: engine.AddAnnot, Page: t.page, Annot: n})
	case toolZoom:
		if !small {
			d.v.ZoomTo(t.page, box)
			a.setTool(toolSelect)
			a.zoomed()
		}
	case toolMeasure:
		a.say("Distance: " + distance(p, q))
	}
	c.redraw()
}

func (c *canvas) cancelTool() {
	c.tool = toolState{}
	if c.mouse.drag == dragTool {
		c.endDrag()
	}
}

// viewPoints are points of a page as pixels of the window.
func viewPoints(d *document, page int, pts []engine.Point) []win.POINT {
	out := make([]win.POINT, 0, len(pts))
	for _, p := range pts {
		if x, y, ok := d.v.PointAt(page, p); ok {
			out = append(out, win.POINT{X: int32(x), Y: int32(y)})
		}
	}
	return out
}

// pen draws with a pen of a colour and a width, and puts the old pen back.
func withPen(hdc uintptr, color uint32, width int32, dashed bool, draw func()) {
	style := uintptr(0)
	if dashed {
		style, width = 2, 1 // PS_DOT is for lines of one pixel
	}
	pen, _, _ := procCreatePen.Call(style, uintptr(max(1, width)), uintptr(color))
	oldPen, _, _ := procSelectObject.Call(hdc, pen)
	hollow, _, _ := procGetStockObject.Call(5) // NULL_BRUSH
	oldBrush, _, _ := procSelectObject.Call(hdc, hollow)
	procSetBkMode.Call(hdc, 1)
	draw()
	procSelectObject.Call(hdc, oldBrush)
	procSelectObject.Call(hdc, oldPen)
	procDeleteObject.Call(pen)
}

func polyline(hdc uintptr, pts []win.POINT) {
	if len(pts) >= 2 {
		procPolyline.Call(hdc, uintptr(unsafe.Pointer(&pts[0])), uintptr(len(pts)))
	}
}

// paintShape draws an annotation that is not in the pictures of the pages
// yet, or the one that is being drawn.
func (c *canvas) paintShape(hdc uintptr, d *document, page int, n *engine.NewAnnot) {
	color := gdiColor(n.Color)
	width := max(1, int32(n.Width*d.v.Scale()+0.5))
	box, ok := pageRect(d, page, n.Rect)
	switch n.Type {
	case engine.Highlight:
		for _, q := range n.Quads {
			if rc, ok := pageRect(d, page, q); ok {
				blendRect(hdc, rc, color, 110)
			}
		}
	case engine.Underline, engine.Squiggly, engine.StrikeOut:
		for _, q := range n.Quads {
			rc, ok := pageRect(d, page, q)
			if !ok {
				continue
			}
			y := rc.Bottom - 1
			if n.Type == engine.StrikeOut {
				y = (rc.Top + rc.Bottom) / 2
			}
			withPen(hdc, color, max(1, int32(d.v.Scale()+0.5)), false, func() {
				polyline(hdc, []win.POINT{{X: rc.Left, Y: y}, {X: rc.Right, Y: y}})
			})
		}
	case engine.Note:
		if ok {
			paintNote(hdc, box, color)
		}
	case engine.FreeText:
		if ok {
			lf, _, _ := systemFonts()
			lf.Height = -int32(n.FontSize*d.v.Scale() + 0.5)
			lf.Weight = 700
			font := createFont(&lf)
			old, _, _ := procSelectObject.Call(hdc, font)
			drawText(hdc, n.Contents, win.RECT{Left: box.Left + 2, Top: box.Top, Right: box.Right + px(400), Bottom: box.Bottom + px(40)}, dtSingleLine, color)
			procSelectObject.Call(hdc, old)
			deleteObject(font)
		}
	case engine.Ink:
		for _, s := range n.Strokes {
			withPen(hdc, color, width, false, func() { polyline(hdc, viewPoints(d, page, s)) })
		}
	case engine.Square:
		if ok {
			withPen(hdc, color, width, false, func() {
				procRectangle.Call(hdc, uintptr(box.Left), uintptr(box.Top), uintptr(box.Right), uintptr(box.Bottom))
			})
		}
	case engine.Circle:
		if ok {
			withPen(hdc, color, width, false, func() {
				procEllipse.Call(hdc, uintptr(box.Left), uintptr(box.Top), uintptr(box.Right), uintptr(box.Bottom))
			})
		}
	case engine.Line:
		withPen(hdc, color, width, false, func() { polyline(hdc, viewPoints(d, page, []engine.Point{n.From, n.To})) })
	case engine.Stamp:
		if ok {
			withPen(hdc, 0x002020C0, 2, false, func() {
				procRectangle.Call(hdc, uintptr(box.Left), uintptr(box.Top), uintptr(box.Right), uintptr(box.Bottom))
			})
			old, _, _ := procSelectObject.Call(hdc, uiFont(0, 600))
			label := strings.ToUpper(n.Stamp)
			if label == "" {
				label = "Signature"
			}
			drawText(hdc, label, box, dtCenter|dtVCenter|dtSingleLine, 0x002020C0)
			procSelectObject.Call(hdc, old)
		}
	}
}

// paintNote draws the mark of a sticky note: the pictures of the pages do
// not have it.
func paintNote(hdc uintptr, box win.RECT, color uint32) {
	size := max(px(14), min(box.Right-box.Left, px(28)))
	r := win.RECT{Left: box.Left, Top: box.Top, Right: box.Left + size, Bottom: box.Top + size}
	roundRect(hdc, r, px(4), color, 0x00404040)
	drawIcon(hdc, "comment", r.Left+(size-size*3/4)/2, r.Top+(size-size*3/4)/2, int(size*3/4), 0x00202020)
}

// paintEdits draws on a page what its pictures do not show: the notes, the
// changes that are still being made, the fields of a form and the mark
// around the annotation that is selected.
func (c *canvas) paintEdits(hdc uintptr, d *document, page int) {
	if d.doc.Kind() != engine.KindPDF {
		return
	}
	if !c.a.hideAnnots {
		// The annotations that the file has no picture of.
		for _, an := range d.pageAnnots(page) {
			if !an.Bare {
				continue
			}
			n := engine.NewAnnot{Rect: an.Rect, Quads: an.Quads, Color: [3]float64{1, 0.9, 0}, Width: 1}
			if an.HasColor {
				n.Color = an.Color
			}
			switch an.Type {
			case "Text":
				n.Type = engine.Note
			case "Highlight":
				n.Type = engine.Highlight
			case "Underline":
				n.Type = engine.Underline
			case "StrikeOut":
				n.Type = engine.StrikeOut
			case "Squiggly":
				n.Type = engine.Squiggly
			default:
				continue
			}
			if len(n.Quads) == 0 {
				n.Quads = []engine.Rect{an.Rect}
			}
			c.paintShape(hdc, d, page, &n)
		}
	}
	for i := range d.pending {
		if ch := &d.pending[i]; ch.Op == engine.AddAnnot && ch.Page == page {
			c.paintShape(hdc, d, page, &ch.Annot)
		}
	}
	// The fields that can be filled in, lightly marked.
	for i := range d.fields {
		f := &d.fields[i]
		if f.Page != page || f.ReadOnly || f.Type == engine.FieldButton || f.Type == engine.FieldSignature {
			continue
		}
		if rc, ok := pageRect(d, page, f.Rect); ok {
			blendRect(hdc, rc, 0x00FFB060, 36)
		}
	}
	// What is filled in, where the file has no picture of it.
	for i := range d.fields {
		if f := &d.fields[i]; f.Page == page && f.Bare && !(c.editor.hwnd != 0 && c.editor.field.Name == f.Name) {
			c.paintValue(hdc, d, f)
		}
	}
	if d.picked >= 0 && d.pickedPage == page {
		if an, ok := d.annot(page, d.picked); ok {
			r := an.Rect
			if m := &c.mouse; m.drag == dragAnnot && m.moved {
				dx, dy := c.dragOffset(d, page)
				r = engine.Rect{X0: r.X0 + dx, Y0: r.Y0 + dy, X1: r.X1 + dx, Y1: r.Y1 + dy}
			}
			if rc, ok := pageRect(d, page, r); ok {
				rc.Left, rc.Top, rc.Right, rc.Bottom = rc.Left-3, rc.Top-3, rc.Right+3, rc.Bottom+3
				withPen(hdc, colors.selection, 1, false, func() {
					procRectangle.Call(hdc, uintptr(rc.Left), uintptr(rc.Top), uintptr(rc.Right), uintptr(rc.Bottom))
				})
				withPen(hdc, 0x00FFFFFF, 1, true, func() {
					procRectangle.Call(hdc, uintptr(rc.Left), uintptr(rc.Top), uintptr(rc.Right), uintptr(rc.Bottom))
				})
			}
		}
	}
}

// paintValue draws the value of a field of a form: its text, or the mark
// of a box that is ticked.
func (c *canvas) paintValue(hdc uintptr, d *document, f *engine.Field) {
	rc, ok := pageRect(d, f.Page, f.Rect)
	if !ok || f.Value == "" {
		return
	}
	height := rc.Bottom - rc.Top
	switch f.Type {
	case engine.FieldCheck, engine.FieldRadio:
		if f.Value == "Off" || f.OnValue != "" && f.Value != f.OnValue {
			return
		}
		// A tick of two strokes.
		w, h := rc.Right-rc.Left, height
		pts := []win.POINT{{X: rc.Left + w*2/10, Y: rc.Top + h*5/10}, {X: rc.Left + w*4/10, Y: rc.Top + h*7/10}, {X: rc.Left + w*8/10, Y: rc.Top + h*3/10}}
		withPen(hdc, 0x00000000, max(1, min(w, h)/8), false, func() { polyline(hdc, pts) })
	case engine.FieldText, engine.FieldCombo, engine.FieldList:
		text := f.Value
		if f.Password {
			text = strings.Repeat("*", len([]rune(text)))
		}
		lf, _, _ := systemFonts()
		size := min(float64(height)*0.7, 12*d.v.Scale())
		flags := uintptr(dtSingleLine | dtVCenter | dtEndEllipsis)
		if f.Multi {
			size, flags = 10*d.v.Scale(), dtWordBreak
		}
		lf.Height = -int32(max(size, 4))
		font := createFont(&lf)
		old, _, _ := procSelectObject.Call(hdc, font)
		pad := max(1, int32(2*d.v.Scale()))
		drawText(hdc, text, win.RECT{Left: rc.Left + pad, Top: rc.Top, Right: rc.Right - pad, Bottom: rc.Bottom}, flags, 0x00000000)
		procSelectObject.Call(hdc, old)
		deleteObject(font)
	}
}

// paintTool draws what a tool is making.
func (c *canvas) paintTool(hdc uintptr, d *document) {
	t := &c.tool
	if len(t.pts) < 2 || c.mouse.drag != dragTool {
		return
	}
	a := c.a
	p, q := t.pts[0], t.pts[len(t.pts)-1]
	box := engine.Rect{X0: p.X, Y0: p.Y, X1: q.X, Y1: q.Y}.Normalized()
	n := a.newAnnot(engine.Ink)
	switch a.tool {
	case toolInk:
		n.Strokes = [][]engine.Point{t.pts}
	case toolSquare:
		n.Type, n.Rect = engine.Square, box
	case toolCircle:
		n.Type, n.Rect = engine.Circle, box
	case toolLine:
		n.Type, n.From, n.To = engine.Line, p, q
	case toolMeasure:
		n.Type, n.From, n.To, n.Color, n.Width = engine.Line, p, q, [3]float64{0.9, 0.1, 0.1}, 1/d.v.Scale()
	case toolZoom:
		if rc, ok := pageRect(d, t.page, box); ok {
			blendRect(hdc, rc, colors.selection, 50)
			frameRect(hdc, rc, colors.selection)
		}
		return
	}
	c.paintShape(hdc, d, t.page, &n)
}

// ---- annotations that are there ----

// annotAt returns the number of the annotation under a point, or -1.
func (c *canvas) annotAt(d *document, page int, at engine.Point) int {
	if c.a.hideAnnots || d.doc.Kind() != engine.KindPDF {
		return -1
	}
	list := d.pageAnnots(page)
	for i := len(list) - 1; i >= 0; i-- {
		r := list[i].Rect
		if list[i].Type == "Text" { // the mark of a note is larger than its box
			r.X1, r.Y1 = max(r.X1, r.X0+20), max(r.Y1, r.Y0+20)
		}
		if r.Contains(at) {
			return list[i].Index
		}
	}
	return -1
}

func (c *canvas) annotText(d *document, page, index int) string {
	an, ok := d.annot(page, index)
	if !ok {
		return ""
	}
	text := annotName(an.Type)
	if s := strings.Join(strings.Fields(an.Contents), " "); s != "" {
		text += ": " + s
	}
	if an.Author != "" {
		text += " (" + an.Author + ")"
	}
	return text
}

// pick selects an annotation; one that does not lie over text can then be
// dragged to another place.
func (c *canvas) pick(d *document, page, index int, pt win.POINT) {
	d.picked, d.pickedPage = index, page
	c.mouse.drag = dragAnnot
	c.mouse.start = pt
	c.Hwnd().SetCapture()
	c.redraw()
	c.a.update()
}

// dragOffset is how far the mouse dragged an annotation, in points of the
// page.
func (c *canvas) dragOffset(d *document, page int) (dx, dy float64) {
	m := &c.mouse
	p, ok1 := d.v.PointOn(page, int(m.start.X), int(m.start.Y))
	q, ok2 := d.v.PointOn(page, int(m.pos.X), int(m.pos.Y))
	if !ok1 || !ok2 {
		return 0, 0
	}
	return q.X - p.X, q.Y - p.Y
}

// dropAnnot moves the selected annotation to where it was dragged.
func (c *canvas) dropAnnot(d *document, pt win.POINT) {
	if !c.mouse.moved || d.picked < 0 {
		return
	}
	an, ok := d.annot(d.pickedPage, d.picked)
	if !ok {
		return
	}
	dx, dy := c.dragOffset(d, d.pickedPage)
	if math.Abs(dx) < 1 && math.Abs(dy) < 1 {
		return
	}
	r := engine.Rect{X0: an.Rect.X0 + dx, Y0: an.Rect.Y0 + dy, X1: an.Rect.X1 + dx, Y1: an.Rect.Y1 + dy}
	c.a.change(d, engine.Change{Op: engine.EditAnnot, Page: d.pickedPage, Index: an.Index, Was: an,
		Annot: engine.NewAnnot{Rect: r, Contents: an.Contents}})
}

// ---- forms ----

// fieldAt returns the field of a form under a point.
func (c *canvas) fieldAt(d *document, page int, at engine.Point) *engine.Field {
	for i := range d.fields {
		f := &d.fields[i]
		if f.Page == page && !f.ReadOnly && f.Type != engine.FieldButton && f.Type != engine.FieldSignature && f.Rect.Contains(at) {
			return f
		}
	}
	return nil
}

func (c *canvas) fieldCursor(f *engine.Field) uintptr {
	if f.Type == engine.FieldText {
		return loadCursor(idcIBeam)
	}
	return loadCursor(idcHand)
}

// fieldClick fills in a field: a box is ticked, a list shows its choices
// and a text field gets an edit box over it.
func (c *canvas) fieldClick(d *document, f *engine.Field) bool {
	a := c.a
	set := func(value string) {
		if value != f.Value {
			a.change(d, engine.Change{Op: engine.SetField, Field: f.Name, Value: value})
		}
	}
	switch f.Type {
	case engine.FieldCheck:
		on := f.OnValue
		if on == "" {
			on = "Yes"
		}
		if f.Value == on {
			set("Off")
		} else {
			set(on)
		}
	case engine.FieldRadio:
		if f.OnValue != "" {
			set(f.OnValue)
		}
	case engine.FieldCombo, engine.FieldList:
		if len(f.Options) == 0 {
			return false
		}
		m, _ := win.CreatePopupMenu()
		defer m.DestroyMenu()
		for i, o := range f.Options {
			if i >= 200 {
				break
			}
			flags := uintptr(mfString)
			if o == f.Value {
				flags |= mfChecked
			}
			appendMenu(m, flags, uintptr(cmdOption)+uintptr(i), strings.ReplaceAll(o, "&", "&&"))
		}
		rc, _ := pageRect(d, f.Page, f.Rect)
		at := win.POINT{X: rc.Left, Y: rc.Bottom}
		c.Hwnd().ClientToScreenPt(&at)
		if id := a.popup(m, at); id >= cmdOption && int(id-cmdOption) < len(f.Options) {
			set(f.Options[id-cmdOption])
		}
	case engine.FieldText:
		c.startEditor(d, f)
	default:
		return false
	}
	return true
}

const editorID = 0x7201

type editorState struct {
	hwnd  win.HWND
	field engine.Field
	doc   *document
	font  uintptr
}

// startEditor puts an edit box over a text field.
func (c *canvas) startEditor(d *document, f *engine.Field) {
	c.cancelEditor()
	rc, ok := pageRect(d, f.Page, f.Rect)
	if !ok {
		return
	}
	hInst, _ := c.Hwnd().HInstance()
	style := uintptr(co.WS_CHILD | co.WS_VISIBLE | co.WS_TABSTOP)
	if f.Multi {
		style |= uintptr(co.ES_MULTILINE | co.ES_AUTOVSCROLL | co.ES_WANTRETURN)
	} else {
		style |= uintptr(co.ES_AUTOHSCROLL)
	}
	if f.Password {
		style |= uintptr(co.ES_PASSWORD)
	}
	h, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(utf16Ptr("EDIT"))), uintptr(unsafe.Pointer(utf16Ptr(f.Value))), style,
		uintptr(rc.Left), uintptr(rc.Top), uintptr(rc.Right-rc.Left), uintptr(rc.Bottom-rc.Top), uintptr(c.Hwnd()), editorID, uintptr(hInst), 0)
	if h == 0 {
		return
	}
	e := &c.editor
	e.hwnd, e.field, e.doc = win.HWND(h), *f, d
	if f.MaxLen > 0 {
		e.hwnd.SendMessage(co.WM(emLimitText), win.WPARAM(f.MaxLen), 0)
	}
	c.placeEditor()
	e.hwnd.SetFocus()
	e.hwnd.SendMessage(co.WM(emSetSel), 0, ^win.LPARAM(0))
}

// placeEditor keeps the edit box over its field when the pages move, in a
// font that fits the field.
func (c *canvas) placeEditor() {
	e := &c.editor
	if e.hwnd == 0 {
		return
	}
	rc, ok := pageRect(e.doc, e.field.Page, e.field.Rect)
	if !ok || e.doc != c.doc() {
		c.commitEditor()
		return
	}
	height := rc.Bottom - rc.Top
	lf, _, _ := systemFonts()
	size := min(float64(height)*0.7, 12*e.doc.v.Scale())
	if e.field.Multi {
		size = 10 * e.doc.v.Scale()
	}
	lf.Height = -int32(max(size, 6))
	old := e.font
	e.font = createFont(&lf)
	e.hwnd.SendMessage(co.WM_SETFONT, win.WPARAM(e.font), 1)
	deleteObject(old)
	e.hwnd.SetWindowPos(0, win.POINT{X: rc.Left, Y: rc.Top}, win.SIZE{Cx: rc.Right - rc.Left, Cy: height}, co.SWP_NOZORDER|co.SWP_NOACTIVATE)
}

func (c *canvas) editing() bool { return c.editor.hwnd != 0 }

// commitEditor takes what was typed as the value of the field.
func (c *canvas) commitEditor() {
	e := &c.editor
	if e.hwnd == 0 {
		return
	}
	text := strings.ReplaceAll(windowText(e.hwnd), "\r\n", "\n")
	d, f := e.doc, e.field
	c.closeEditor()
	if text != f.Value && c.a.isOpen(d) {
		c.a.change(d, engine.Change{Op: engine.SetField, Field: f.Name, Value: text})
	}
}

func (c *canvas) cancelEditor() { c.closeEditor() }

func (c *canvas) closeEditor() {
	e := &c.editor
	if e.hwnd == 0 {
		return
	}
	h := e.hwnd
	e.hwnd = 0 // first: destroying the box takes the keyboard from it, which commits
	h.DestroyWindow()
	deleteObject(e.font)
	e.font = 0
	c.redraw()
}

// keyEdit handles Tab and Enter over the pages: Tab goes to the next text
// field of a form.
func (c *canvas) keyEdit(vk co.VK) {
	d := c.doc()
	if d == nil || vk != co.VK_TAB || len(d.fields) == 0 {
		return
	}
	c.nextField(d, "", keyDown(co.VK_SHIFT))
}

// nextField starts editing the text field after the named one, or the
// first one on the pages in sight.
func (c *canvas) nextField(d *document, after string, back bool) {
	var list []*engine.Field
	for i := range d.fields {
		if f := &d.fields[i]; f.Type == engine.FieldText && !f.ReadOnly && f.Page >= 0 {
			list = append(list, f)
		}
	}
	if len(list) == 0 {
		return
	}
	start := -1
	for i, f := range list {
		if f.Name == after {
			start = i
		}
	}
	var next *engine.Field
	switch {
	case start >= 0 && back:
		next = list[(start-1+len(list))%len(list)]
	case start >= 0:
		next = list[(start+1)%len(list)]
	default:
		cur := d.v.Current()
		next = list[0]
		for _, f := range list {
			if f.Page >= cur {
				next = f
				break
			}
		}
	}
	d.v.Reveal(next.Page, next.Rect)
	c.a.scrolled()
	c.startEditor(d, next)
}

// editorEvents are the messages of the edit box, which come to the canvas.
func (c *canvas) editorEvents() {
	on := c.ctl.On()
	on.WmCommand(editorID, co.CMD(0x0200), func() { // EN_KILLFOCUS
		if c.editor.hwnd != 0 {
			c.commitEditor()
		}
	})
	// The box is on paper: dark on white, whatever the theme.
	on.WmCtlColorEdit(func(p ui.WmCtlColor) win.HBRUSH {
		procSetTextColor.Call(uintptr(p.Hdc()), 0x00000000)
		procSetBkColor.Call(uintptr(p.Hdc()), 0x00FFFFFF)
		return win.HBRUSH(solidBrush(0x00FFFFFF))
	})
}
