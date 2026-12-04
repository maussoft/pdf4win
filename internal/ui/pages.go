//go:build windows

package ui

// Adding and removing pages: from the menu of the pages in the side bar, and
// by dropping a PDF file between them. As with every edit the file itself
// stays as it is until the document is saved, and undo takes it back.

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
	"github.com/rodrigocfd/windigo/x/winsh"
)

var pdfTypes = []winsh.COMDLG_FILTERSPEC{{Name: "PDF files (*.pdf)", Spec: "*.pdf"}}

// busyPages reports whether the page numbers in the window are not to be
// used for a new change.
func (d *document) busyPages() bool { return d.moving || d.inserting }

// pagesMove is called when a change that moves pages, or the undoing of one,
// is about to be made. It decides what is shown after it.
func (d *document) pagesMove(c engine.Change, undo bool) {
	d.moving = true
	d.back, d.fwd = nil, nil
	if d.goAfter != nil {
		return // the first of several
	}
	switch {
	case c.Op != engine.DeletePages:
		d.goAfter = &place{page: c.Page}
	case undo:
		d.goAfter = &place{page: c.Pages[0]}
	default:
		h := d.here()
		if c.Pages[0] < h.page {
			h.page--
			d.goAfter = &h
		} else if c.Pages[0] == h.page {
			d.goAfter = &place{page: h.page}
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

// insertFiles puts all pages of PDF files before page at, in the order of
// the files. They are read first, with the passwords they ask for.
func (a *App) insertFiles(d *document, at int, paths []string) {
	if len(paths) == 0 {
		return
	}
	if d.busyPages() {
		a.say("Wait until the pages are in place")
		return
	}
	a.canvas.commitEditor()
	d.inserting = true
	var list []engine.Change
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
			for _, c := range list {
				a.addChange(d, c)
			}
			return
		}
		path := paths[i]
		name := filepath.Base(path)
		go func() {
			var err error
			if data == nil {
				data, _, err = readFile(path)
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
				list = append(list, engine.Change{Op: engine.InsertPages, Page: at, File: data, Password: password})
				at += pages
				next(i+1, nil, "", false)
			})
		}()
	}
	next(0, nil, "", false)
}

// pageMenu is the menu of a page in the side bar; page is the number of
// pages for the room below the last one.
func (s *sidebar) pageMenu(page int, at win.POINT) {
	a := s.a
	d := a.editable()
	if d == nil {
		return
	}
	const fileBefore, fileAfter, blankBefore, blankAfter, remove = cmdLocal, cmdLocal + 1, cmdLocal + 2, cmdLocal + 3, cmdLocal + 4
	n := d.doc.NumPages()
	flags := uintptr(mfString)
	if d.busyPages() {
		flags |= mfGrayed
	}
	a.canvas.commitEditor()
	m, err := win.CreatePopupMenu()
	if err != nil {
		return
	}
	defer m.DestroyMenu()
	if page < n {
		appendMenu(m, flags, uintptr(fileBefore), "Insert file &before...")
		appendMenu(m, flags, uintptr(fileAfter), "Insert file &after...")
		appendMenu(m, mfSeparator, 0, "")
		appendMenu(m, flags, uintptr(blankBefore), "Insert blank page b&efore")
		appendMenu(m, flags, uintptr(blankAfter), "Insert blank page a&fter")
		appendMenu(m, mfSeparator, 0, "")
		last := flags
		if n == 1 {
			last |= mfGrayed // a document needs at least one page
		}
		appendMenu(m, last, uintptr(remove), "&Delete page "+strings.ReplaceAll(d.label(page), "&", "&&"))
	} else {
		appendMenu(m, flags, uintptr(fileBefore), "Insert &file at the end...")
		appendMenu(m, flags, uintptr(blankBefore), "Insert &blank page at the end")
	}
	a.menuItems(m, nil, cmdUndo, cmdRedo)
	id := a.popup(m, at)
	switch id {
	case fileBefore, blankBefore:
	case fileAfter, blankAfter:
		page++
	case remove:
		a.change(d, engine.Change{Op: engine.DeletePages, Pages: []int{page}})
		return
	default:
		a.choose(id)
		return
	}
	if id == fileBefore || id == fileAfter {
		a.insertFiles(d, page, openFileDialog(a.wnd.Hwnd(), d.path, pdfTypes))
		return
	}
	// As large as the page that was clicked.
	size := d.doc.PageSize(max(0, min(page-int(id-blankBefore), n-1)))
	a.change(d, engine.Change{Op: engine.InsertBlank, Page: page, Size: size})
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
		pdfs, _ := splitPDFs(files)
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

// dropped puts the PDF files in the document and opens the others in tabs,
// as a drop elsewhere does.
func (s *sidebar) dropped(files []string, y int) {
	a := s.a
	procSetForegroundWindow.Call(uintptr(a.wnd.Hwnd()))
	pdfs, others := splitPDFs(files)
	if d := a.editable(); d != nil {
		a.insertFiles(d, s.gapAt(d, y), pdfs)
	} else {
		others = files
	}
	for _, f := range others {
		a.open(f)
	}
}

func splitPDFs(files []string) (pdfs, others []string) {
	for _, f := range files {
		if strings.EqualFold(filepath.Ext(f), ".pdf") {
			pdfs = append(pdfs, f)
		} else {
			others = append(others, f)
		}
	}
	return pdfs, others
}
