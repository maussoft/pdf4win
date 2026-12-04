//go:build windows

package ui

// Adding, removing, moving and turning pages: from the menu of the pages in the side
// bar, which is about all pages that are selected there, and by dropping a
// PDF file between them. As with every edit the file itself stays as it is
// until the document is saved, and undo takes it back.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/pagesel"
	"github.com/mevdschee/pdf4win/internal/pictures"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
	"github.com/rodrigocfd/windigo/x/winsh"
)

var pdfTypes = []winsh.COMDLG_FILTERSPEC{{Name: "PDF files (*.pdf)", Spec: "*.pdf"}}

// The files of which the pages can be put in.
var pageTypes = []winsh.COMDLG_FILTERSPEC{
	{Name: "PDF files and pictures", Spec: "*.pdf;" + pictureTypes},
	{Name: "PDF files (*.pdf)", Spec: "*.pdf"},
	{Name: "Pictures", Spec: pictureTypes},
}

// busyPages reports whether the page numbers in the window are not to be
// used for a new change.
func (d *document) busyPages() bool { return d.moving || d.inserting }

// pagesMove is called when a change that moves pages, or the undoing of one,
// is about to be made. It decides what is shown after it.
func (d *document) pagesMove(c engine.Change, undo bool) {
	d.moving = true
	d.back, d.fwd = nil, nil
	d.markedAfter = pagesel.Selection{}
	if d.goAfter != nil {
		return // the first of several
	}
	d.stripGoes = true
	h := d.here()
	switch {
	case c.Op == engine.RotatePages:
		d.markedAfter = d.marked
		if slices.Contains(c.Pages, h.page) {
			h.at = engine.Point{}
		}
		d.goAfter, d.stripGoes = &h, false
	case c.Op == engine.OrderPages:
		// The page that is read stays in sight, wherever it went.
		order := c.Order
		if undo {
			order = pagesel.Invert(order)
		}
		d.markedAfter = d.marked.Follow(order)
		if to := slices.Index(order, h.page); to != h.page {
			h.page = to
			d.goAfter = &h
		}
	case c.Op != engine.DeletePages:
		d.goAfter = &place{page: c.Page}
	case undo:
		d.goAfter = &place{page: c.Pages[0]}
	default:
		d.stripGoes = false
		above, gone := slices.BinarySearch(c.Pages, h.page)
		if gone {
			d.goAfter = &place{page: h.page - above}
		} else if above > 0 {
			h.page -= above
			d.goAfter = &h
		}
	}
}

// editable returns the document when pages can be put in and taken out.
func (a *App) editable() *document {
	d := a.doc()
	if d == nil || d.doc == nil || d.v == nil || d.doc.Kind() != engine.KindPDF {
		return nil
	}
	return d
}

// pdfFile is a PDF file that was read to be put in, or made of a picture.
type pdfFile struct {
	data     []byte
	password string
	pages    int
}

// readPDFs reads PDF files, with the passwords they ask for, and pictures, and
// then calls done. Nothing is done when one of them cannot be used.
func (a *App) readPDFs(d *document, at int, paths []string, done func([]pdfFile)) {
	if len(paths) == 0 {
		return
	}
	if d.busyPages() {
		a.say("Wait until the pages are in place")
		return
	}
	a.canvas.commitEditor()
	d.inserting = true
	paper := d.doc.PageSize(max(at-1, 0)) // of a picture: that of the page before it
	var list []pdfFile
	var next func(i int, data []byte, password string, again bool)
	stop := func(message string) {
		d.inserting = false
		if message != "" {
			a.wnd.Hwnd().MessageBox(message, appName, co.MB_ICONEXCLAMATION)
		}
	}
	next = func(i int, data []byte, password string, again bool) {
		if i == len(paths) {
			d.inserting = false
			done(list)
			return
		}
		path := paths[i]
		name := filepath.Base(path)
		go func() {
			var err error
			if data == nil {
				data, _, err = readFile(path)
				if err == nil && pictures.Is(path) {
					data, err = pictures.PDF(data, paper)
				}
			}
			pages := 0
			if err == nil {
				var doc engine.Document
				if doc, err = engine.Load(data, name, password); err == nil {
					pages = doc.NumPages()
					if doc.Kind() != engine.KindPDF {
						err = errors.New("it is not a PDF file")
					}
					doc.Close()
				}
			}
			a.post(func() {
				if !a.isOpen(d) || !d.inserting {
					return // closed, or read again from disk
				}
				if errors.Is(err, engine.ErrPassword) {
					p, ok := a.askPassword(name, again)
					if !ok || !a.isOpen(d) {
						stop("")
						return
					}
					next(i, data, p, true)
					return
				}
				if err != nil {
					stop("The pages of " + name + " cannot be put in.\n\n" + err.Error())
					return
				}
				list = append(list, pdfFile{data, password, pages})
				next(i+1, nil, "", false)
			})
		}()
	}
	next(0, nil, "", false)
}

// insertFiles puts all pages of PDF files before page at, in the order of
// the files.
func (a *App) insertFiles(d *document, at int, paths []string) {
	a.readPDFs(d, at, paths, func(files []pdfFile) {
		for _, f := range files {
			a.addChange(d, engine.Change{Op: engine.InsertPages, Page: at, File: f.data, Password: f.password})
			at += f.pages
		}
	})
}

// interleave puts the pages of a file between those of the document.
func (a *App) interleave(d *document) {
	paths := openFileDialog(a.wnd.Hwnd(), d.path, pageTypes)
	if len(paths) > 1 {
		a.wnd.Hwnd().MessageBox("Choose one file to interleave with.", appName, co.MB_ICONINFORMATION)
		return
	}
	a.readPDFs(d, 0, paths, func(files []pdfFile) {
		f, reverse := files[0], false
		if f.pages > 1 {
			ret, _ := a.wnd.Hwnd().MessageBox("The pages of "+filepath.Base(paths[0])+" come between the pages of this document, one after each page.\n\n"+
				"Start with its last page? Choose Yes when you turned over the whole stack of paper to scan the backs.", "Interleave", co.MB_YESNOCANCEL|co.MB_ICONQUESTION)
			if ret != co.ID_YES && ret != co.ID_NO || !a.isOpen(d) {
				return
			}
			reverse = ret == co.ID_YES
		}
		a.change(d, engine.Change{Op: engine.InterleavePages, File: f.data, Password: f.password, Reverse: reverse})
	})
}

// savePages writes pages to a file of their own, with the edits that are in
// them. The document stays as it is.
func (a *App) savePages(d *document, pages []int) {
	if d.building {
		a.say("The changes are still being made, try again in a moment")
		return
	}
	data, password := d.bytes(), d.password
	var others []int
	for i := range d.doc.NumPages() {
		if !slices.Contains(pages, i) {
			others = append(others, i)
		}
	}
	first, last := pages[0], pages[len(pages)-1]
	name := strings.TrimSuffix(d.name, filepath.Ext(d.name))
	switch {
	case first == last:
		name += fmt.Sprintf(" page %d.pdf", first+1)
	case last-first == len(pages)-1:
		name += fmt.Sprintf(" pages %d-%d.pdf", first+1, last+1)
	default:
		name += " pages.pdf"
	}
	a.saveCopy(d.path, name, func() ([]byte, error) {
		if len(others) == 0 {
			return data, nil
		}
		return engine.Apply(data, password, []engine.Change{{Op: engine.DeletePages, Pages: others}})
	})
}

// saveCopy asks for a name and writes what make returns to it, next to the
// documents that are open and not over one of them.
func (a *App) saveCopy(current, name string, make func() ([]byte, error)) {
	path, ok := saveFileDialog(a.wnd.Hwnd(), current, name, pdfTypes, "pdf")
	if !ok {
		return
	}
	for _, open := range a.docs {
		if open.path != "" && sameFile(open.path, path) {
			a.wnd.Hwnd().MessageBox(filepath.Base(path)+" is open. Choose another name for the copy.", appName, co.MB_ICONEXCLAMATION)
			return
		}
	}
	a.say("Saving " + filepath.Base(path) + "...")
	go func() {
		out, err := make()
		if err == nil {
			err = writeFileAtomic(path, out)
		}
		a.post(func() {
			if err != nil {
				a.wnd.Hwnd().MessageBox("Could not save "+filepath.Base(path)+".\n\n"+err.Error(), appName, co.MB_ICONEXCLAMATION)
				return
			}
			a.say("Saved " + filepath.Base(path))
		})
	}()
}

// sameFile reports whether two paths lead to one file.
func sameFile(a, b string) bool {
	if samePath(a, b) {
		return true
	}
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// pageMenu is the menu of the selected pages when page is one of them, and
// of that page only when it is not; page is the number of pages for the room
// below the last one.
func (s *sidebar) pageMenu(page int, at win.POINT) {
	const fileBefore, fileAfter, blankBefore, blankAfter = cmdLocal, cmdLocal + 1, cmdLocal + 2, cmdLocal + 3
	const up, down, remove, left, right = cmdLocal + 4, cmdLocal + 5, cmdLocal + 6, cmdLocal + 7, cmdLocal + 8
	const weave, reverse, saveAs = cmdLocal + 9, cmdLocal + 10, cmdLocal + 11
	a := s.a
	d := a.editable()
	if d == nil {
		d := a.doc()
		m, err := win.CreatePopupMenu()
		if err != nil {
			return
		}
		defer m.DestroyMenu()
		if d == nil || d.doc == nil || !a.rotateItems(m, d, left, right, "page") {
			return
		}
		switch a.popup(m, at) {
		case left:
			a.rotatePages(d, nil, -1)
		case right:
			a.rotatePages(d, nil, 1)
		}
		return
	}
	a.canvas.commitEditor()
	n := d.doc.NumPages()
	m, err := win.CreatePopupMenu()
	if err != nil {
		return
	}
	defer m.DestroyMenu()
	item := func(id uint16, text string, can bool) {
		flags := uintptr(mfString)
		if !can || d.busyPages() {
			flags |= mfGrayed
		}
		appendMenu(m, flags, uintptr(id), text)
	}
	var pages, above, below, turned []int
	first, last := n, n // inserted pages come before the one, or after the other
	if page < n {
		if !d.marked.Has(page) {
			d.marked = pagesel.Of(page) // shows what the menu is about
			invalidate(s.thumbs.Hwnd())
		}
		pages = d.marked.Pages()
		first, last = pages[0], pages[len(pages)-1]
		above, below = pagesel.Shift(n, pages, -1), pagesel.Shift(n, pages, 1)
		turned = pagesel.Reverse(n, pages)
		it, what := "page", "page "+strings.ReplaceAll(d.label(page), "&", "&&")
		if len(pages) > 1 {
			it, what = "pages", fmt.Sprintf("%d pages", len(pages))
		}
		item(fileBefore, "Insert file &before...", true)
		item(fileAfter, "Insert file &after...", true)
		appendMenu(m, mfSeparator, 0, "")
		item(blankBefore, "Insert blank page b&efore", true)
		item(blankAfter, "Insert blank page a&fter", true)
		appendMenu(m, mfSeparator, 0, "")
		item(weave, "&Interleave with file...", true)
		appendMenu(m, mfSeparator, 0, "")
		item(up, "Move "+it+" &up", above != nil)
		item(down, "Move "+it+" d&own", below != nil)
		item(reverse, "Re&verse the selected pages", turned != nil)
		appendMenu(m, mfSeparator, 0, "")
		a.rotateItems(m, d, left, right, it)
		appendMenu(m, mfSeparator, 0, "")
		item(saveAs, "&Save "+what+" as...", !d.building)
		item(remove, "&Delete "+what, len(pages) < n) // a document needs a page
	} else {
		item(fileBefore, "Insert &file at the end...", true)
		item(blankBefore, "Insert &blank page at the end", true)
		item(weave, "&Interleave with file...", true)
	}
	a.menuItems(m, nil, cmdUndo, cmdRedo)
	id := a.popup(m, at)
	if len(pages) == 1 {
		d.marked = pagesel.Selection{}
		invalidate(s.thumbs.Hwnd())
	}
	switch id {
	case fileBefore:
		a.insertFiles(d, first, openFileDialog(a.wnd.Hwnd(), d.path, pageTypes))
	case fileAfter:
		a.insertFiles(d, last+1, openFileDialog(a.wnd.Hwnd(), d.path, pageTypes))
	case blankBefore: // as large as the page that it is next to
		a.change(d, engine.Change{Op: engine.InsertBlank, Page: first, Size: d.doc.PageSize(min(first, n-1))})
	case blankAfter:
		a.change(d, engine.Change{Op: engine.InsertBlank, Page: last + 1, Size: d.doc.PageSize(last)})
	case up:
		a.change(d, engine.Change{Op: engine.OrderPages, Order: above})
	case down:
		a.change(d, engine.Change{Op: engine.OrderPages, Order: below})
	case weave:
		a.interleave(d)
	case reverse:
		a.change(d, engine.Change{Op: engine.OrderPages, Order: turned})
	case saveAs:
		a.savePages(d, pages)
	case left:
		a.rotatePages(d, pages, -1)
	case right:
		a.rotatePages(d, pages, 1)
	case remove:
		a.change(d, engine.Change{Op: engine.DeletePages, Pages: pages})
	default:
		a.choose(id)
	}
}

// rotateItems adds the items that turn the page that was clicked, or the
// selected ones, and no other. In a PDF that is a change of the file. Of
// other files only the view can be turned, which turns all pages; so they
// have the items when there is one page, as with a picture.
func (a *App) rotateItems(m win.HMENU, d *document, left, right uint16, it string) bool {
	if d.doc.Kind() != engine.KindPDF && d.doc.NumPages() != 1 {
		return false
	}
	flags := uintptr(mfString)
	if d.busyPages() {
		flags |= mfGrayed
	}
	appendMenu(m, flags, uintptr(left), "Rotate "+it+" &left")
	appendMenu(m, flags, uintptr(right), "Rotate "+it+" &right")
	return true
}

func (a *App) rotatePages(d *document, pages []int, turn int) {
	if d.doc.Kind() != engine.KindPDF {
		a.rotate(turn)
		return
	}
	a.canvas.commitEditor()
	a.change(d, engine.Change{Op: engine.RotatePages, Pages: pages, Turn: turn})
}

// click goes to a page, or selects more than one with Ctrl or Shift.
func (s *sidebar) click(page int, ctrl, shift bool) {
	a := s.a
	d := a.doc()
	if d == nil || d.doc == nil || d.v == nil {
		return
	}
	marked := pagesel.Selection{}
	if page < d.doc.NumPages() {
		switch {
		case shift && a.editable() != nil:
			marked = d.marked.Extend(page, d.v.Current(), ctrl)
		case ctrl && a.editable() != nil:
			marked = d.marked.Toggle(page, d.v.Current())
		default:
			a.goToPage(page, true)
		}
	}
	d.marked = marked
	invalidate(s.thumbs.Hwnd())
	a.focusPages()
}

// pageAt is the page at a height in the strip; the number of pages for the
// room below the last one.
func (s *sidebar) pageAt(d *document, y int) int {
	_, cell := s.thumbSize()
	return max(0, min((y+s.scroll)/cell, d.doc.NumPages()))
}

func (s *sidebar) pageEvents() {
	on := s.thumbs.On()
	on.WmRButtonUp(func(p ui.WmMouse) {
		if d := s.a.doc(); d != nil && d.doc != nil {
			pt := p.Pos()
			page := s.pageAt(d, int(pt.Y))
			s.thumbs.Hwnd().ClientToScreenPt(&pt)
			s.pageMenu(page, pt)
		}
	})
	on.WmDestroy(func() {
		if s.target != nil {
			s.thumbs.Hwnd().RevokeDragDrop()
		}
	})
}

// acceptDrops makes the strip a place to drop files on. The rest of the
// window takes them too, with a simpler message that does not tell where the
// file is while it is dragged.
func (s *sidebar) acceptDrops() {
	win.OleInitialize() // without it RegisterDragDrop fails, and that is all
	t := win.NewIDropTargetImpl(win.NewOleReleaser())
	mark := func(at int) {
		if at != s.dropAt {
			s.dropAt = at
			invalidate(s.thumbs.Hwnd())
		}
	}
	over := func(pt win.POINT, effect *co.DROPEFFECT) {
		*effect = co.DROPEFFECT_COPY
		d := s.a.editable()
		if !s.dropping || d == nil {
			mark(-1)
			return
		}
		h := s.thumbs.Hwnd()
		h.ScreenToClientPt(&pt)
		rc, _ := h.GetClientRect()
		// Near an end the pages move along.
		if edge := px(24); pt.Y < edge {
			s.scrollThumbs(s.scroll - int(px(16)))
		} else if pt.Y > rc.Bottom-edge {
			s.scrollThumbs(s.scroll + int(px(16)))
		}
		mark(s.gapAt(d, int(pt.Y)))
	}
	t.DragEnter(func(data *win.IDataObject, _ co.MK, pt win.POINT, effect *co.DROPEFFECT) co.HRESULT {
		files, err := data.GetDataHDrop()
		if err != nil || len(files) == 0 {
			s.dropping = false
			*effect = co.DROPEFFECT_NONE
			return co.HRESULT_S_OK
		}
		pdfs, _ := splitFiles(files)
		s.dropping = len(pdfs) > 0
		over(pt, effect)
		return co.HRESULT_S_OK
	})
	t.DragOver(func(_ co.MK, pt win.POINT, effect *co.DROPEFFECT) co.HRESULT {
		over(pt, effect)
		return co.HRESULT_S_OK
	})
	t.DragLeave(func() co.HRESULT {
		s.dropping = false
		mark(-1)
		return co.HRESULT_S_OK
	})
	t.Drop(func(data *win.IDataObject, _ co.MK, pt win.POINT, effect *co.DROPEFFECT) co.HRESULT {
		s.dropping = false
		mark(-1)
		files, err := data.GetDataHDrop()
		if err != nil {
			*effect = co.DROPEFFECT_NONE
			return co.HRESULT_S_OK
		}
		*effect = co.DROPEFFECT_COPY
		s.thumbs.Hwnd().ScreenToClientPt(&pt)
		// The program that the file comes from waits for the answer, so a
		// question about a password has to come later.
		s.a.post(func() { s.dropped(files, int(pt.Y)) })
		return co.HRESULT_S_OK
	})
	if s.thumbs.Hwnd().RegisterDragDrop(t) == nil {
		s.target = t
	}
}

// gapAt is the page that a file dropped at a height comes before.
func (s *sidebar) gapAt(d *document, y int) int {
	_, cell := s.thumbSize()
	return s.pageAt(d, y+cell/2)
}

// dropped puts the PDF files and the pictures in the document and opens the others in tabs,
// as a drop elsewhere does.
func (s *sidebar) dropped(files []string, y int) {
	a := s.a
	procSetForegroundWindow.Call(uintptr(a.wnd.Hwnd()))
	pdfs, others := splitFiles(files)
	if d := a.editable(); d != nil {
		pictures.Sort(pdfs) // Explorer starts with the one that was dragged
		a.insertFiles(d, s.gapAt(d, y), pdfs)
	} else {
		others = files
	}
	for _, f := range others {
		a.open(f)
	}
}

func splitFiles(files []string) (pdfs, others []string) {
	for _, f := range files {
		if strings.EqualFold(filepath.Ext(f), ".pdf") || pictures.Is(f) {
			pdfs = append(pdfs, f)
		} else {
			others = append(others, f)
		}
	}
	return pdfs, others
}
