//go:build windows

package ui

// Opening, reading again and saving files. A file is read in a goroutine
// and handed to the window when it is ready, so that a large file or a slow
// disk does not freeze the window.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maussoft/pdf4win/internal/diag"
	"github.com/maussoft/pdf4win/internal/engine"
	"github.com/maussoft/pdf4win/internal/pagesel"
	"github.com/maussoft/pdf4win/internal/testpdf"
	"github.com/maussoft/pdf4win/internal/view"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/win"
	"github.com/rodrigocfd/windigo/x/cosh"
	"github.com/rodrigocfd/windigo/x/winsh"
)

// The kinds of files the Open dialog offers. The names of pictures are also
// the ones a comic book may hold, see internal/pictures.
const (
	bookTypes    = "*.epub;*.mobi;*.azw;*.azw3;*.fb2;*.fb2.zip;*.chm"
	officeTypes  = "*.docx;*.pptx;*.xlsx"
	textTypes    = "*.html;*.htm;*.md;*.txt"
	comicTypes   = "*.cbz;*.cbt"
	pictureTypes = "*.png;*.jpg;*.jpeg;*.jfif;*.gif;*.bmp;*.tif;*.tiff;*.webp;*.jp2;*.j2k"
)

var openTypes = []winsh.COMDLG_FILTERSPEC{
	{Name: "All documents", Spec: "*.pdf;" + bookTypes + ";" + officeTypes + ";" + textTypes + ";" + comicTypes + ";" + pictureTypes + ";*.svg"},
	{Name: "PDF documents (*.pdf)", Spec: "*.pdf"},
	{Name: "E-books (*.epub;*.mobi;*.azw3;*.fb2;*.chm)", Spec: bookTypes},
	{Name: "Office documents (*.docx;*.pptx;*.xlsx)", Spec: officeTypes},
	{Name: "Web pages and text (*.html;*.md;*.txt)", Spec: textTypes},
	{Name: "Comic books (*.cbz;*.cbt)", Spec: comicTypes},
	{Name: "Pictures (*.png;*.jpg;*.gif;*.bmp;*.tif;*.webp;*.jp2;*.svg)", Spec: pictureTypes + ";*.svg"},
	{Name: "All files (*.*)", Spec: "*.*"},
}

func startIn(rel *win.OleReleaser, dlg *winsh.IFileDialog, current string) {
	if current == "" {
		return
	}
	var folder *winsh.IShellItem
	if winsh.SHCreateItemFromParsingName(rel, filepath.Dir(current), &folder) == nil {
		dlg.SetFolder(folder)
	}
}

// openFileDialog asks for files to open.
func openFileDialog(owner win.HWND, current string, types []winsh.COMDLG_FILTERSPEC) []string {
	rel := win.NewOleReleaser()
	defer rel.Release()
	var dlg *winsh.IFileOpenDialog
	if err := win.CoCreateInstance(rel, &cosh.CLSID_FileOpenDialog, nil, co.CLSCTX_INPROC_SERVER, &dlg); err != nil {
		return nil
	}
	opts, _ := dlg.GetOptions()
	dlg.SetOptions(opts | cosh.FOS_FORCEFILESYSTEM | cosh.FOS_FILEMUSTEXIST | cosh.FOS_ALLOWMULTISELECT)
	dlg.SetFileTypes(types)
	startIn(rel, &dlg.IFileDialog, current)
	if ok, _ := dlg.Show(owner); !ok {
		return nil
	}
	items, err := dlg.GetResults(rel)
	if err != nil {
		return nil
	}
	paths, err := items.EnumDisplayNames(cosh.SIGDN_FILESYSPATH)
	if err != nil {
		return nil
	}
	return paths
}

// saveFileDialog asks for a file name to save under.
func saveFileDialog(owner win.HWND, current, name string, types []winsh.COMDLG_FILTERSPEC, ext string) (string, bool) {
	rel := win.NewOleReleaser()
	defer rel.Release()
	var dlg *winsh.IFileSaveDialog
	if err := win.CoCreateInstance(rel, &cosh.CLSID_FileSaveDialog, nil, co.CLSCTX_INPROC_SERVER, &dlg); err != nil {
		return "", false
	}
	opts, _ := dlg.GetOptions()
	dlg.SetOptions(opts | cosh.FOS_FORCEFILESYSTEM | cosh.FOS_OVERWRITEPROMPT)
	dlg.SetFileTypes(types)
	dlg.SetDefaultExtension(ext)
	dlg.SetFileName(name)
	startIn(rel, &dlg.IFileDialog, current)
	if ok, _ := dlg.Show(owner); !ok {
		return "", false
	}
	item, err := dlg.GetResult(rel)
	if err != nil {
		return "", false
	}
	path, err := item.GetDisplayName(cosh.SIGDN_FILESYSPATH)
	return path, err == nil && path != ""
}

func (a *App) openDialog() {
	current := ""
	if d := a.doc(); d != nil {
		current = d.path
	} else if len(a.cfg.Recent) > 0 {
		current = a.cfg.Recent[0].Path
	}
	for _, p := range openFileDialog(a.wnd.Hwnd(), current, openTypes) {
		a.open(p)
	}
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// open shows a file in a new tab, or the tab that has it already.
func (a *App) open(path string) *document {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	for i, d := range a.docs {
		if d.path != "" && samePath(d.path, path) {
			a.selectTab(i)
			return d
		}
	}
	d := &document{path: path, name: filepath.Base(path), loading: true, picked: -1}
	a.docs = append(a.docs, d)
	a.cur = len(a.docs) - 1
	a.shown()
	a.read(d, "")
	return d
}

// openDemo shows a document that is made on the spot, to try the program
// without a file.
func (a *App) openDemo() {
	d := &document{name: "Demo.pdf", loading: true, picked: -1}
	a.docs = append(a.docs, d)
	a.cur = len(a.docs) - 1
	a.shown()
	data := testpdf.Sample()
	doc, err := engine.Load(data, d.name, "")
	a.loaded(d, data, time.Time{}, "", doc, err)
}

// read reads the file of a tab in a goroutine.
func (a *App) read(d *document, password string) {
	path := d.path
	logged := diag.File("open", path)
	go func() {
		data, modified, err := readFile(path)
		var doc engine.Document
		if err == nil {
			doc, err = engine.Load(data, path, password)
		}
		logged(err)
		a.post(func() { a.loaded(d, data, modified, password, doc, err) })
	}()
}

// open reports whether a tab is still there.
func (a *App) isOpen(d *document) bool {
	for _, t := range a.docs {
		if t == d {
			return true
		}
	}
	return false
}

// loaded takes a document that was read.
func (a *App) loaded(d *document, data []byte, modified time.Time, password string, doc engine.Document, err error) {
	if !a.isOpen(d) { // closed while it was read
		if doc != nil {
			doc.Close()
		}
		return
	}
	if errors.Is(err, engine.ErrPassword) {
		if pw, ok := a.askPassword(d.name, password != ""); ok {
			a.read(d, pw)
			return
		}
		a.closeTab(a.index(d))
		return
	}
	d.loading = false
	if err != nil {
		if errors.Is(err, engine.ErrUnsupported) {
			err = errors.New("This kind of file is not supported.")
		}
		d.err = err
		a.shown()
		return
	}
	d.err = nil
	d.data, d.work, d.password = data, nil, password
	d.fileTime, d.fileSize = modified, int64(len(data))
	d.changes, d.redo, d.saved = nil, nil, 0
	d.moving, d.inserting, d.goAfter, d.marked = false, false, nil, pagesel.Selection{}
	d.setDoc(doc)
	a.reflow(d)
	d.v = view.New(sizes(doc))
	d.v.SetDPI(float64(screenDpi()))
	rc, _ := a.canvas.Hwnd().GetClientRect()
	d.v.SetViewport(int(rc.Right), int(rc.Bottom))
	d.applyState(a.cfg)
	if d.path != "" {
		a.cfg.Remember(d.state())
		a.cfg.Opened(d.path, time.Now())
	}
	if d == a.doc() {
		a.shown()
		a.applyOptions(d)
	}
	if errs := doc.Errors(); len(errs) > 0 && d == a.doc() {
		a.say(fmt.Sprintf("This file is damaged: %d problems were found while reading it", len(errs)))
	}
}

func (a *App) index(d *document) int {
	for i, t := range a.docs {
		if t == d {
			return i
		}
	}
	return -1
}

// reflow lays a book out for the font size of the settings.
func (a *App) reflow(d *document) {
	if d.doc.Kind() == engine.KindBook {
		d.doc.Reflow(420, 595, a.cfg.BookFontSize) // A5, as a paperback
	}
}

// bookFont makes the text of a book bigger or smaller.
func (a *App) bookFont(dir int) {
	d := a.doc()
	if d == nil || d.doc == nil || d.doc.Kind() != engine.KindBook {
		return
	}
	size := max(6, min(a.cfg.BookFontSize+float64(dir), 48))
	if size == a.cfg.BookFontSize {
		return
	}
	// The place is kept as a share of the book: the pages are other pages
	// after this.
	share := float64(d.v.Current()) / float64(max(d.doc.NumPages(), 1))
	a.cfg.BookFontSize = size
	restore := waitCursor()
	a.cache.Forget(d.gen)
	a.reflow(d)
	d.setDoc(d.doc)
	d.v.SetSizes(sizes(d.doc))
	d.v.GoTo(int(share*float64(d.doc.NumPages())), nil)
	d.find.cancel()
	d.sel, d.find = selection{}, findState{}
	restore()
	a.shown()
	a.say(fmt.Sprintf("Text size %.0f points", size))
}

// applyOptions does what the command line asked for with the document that
// was opened.
func (a *App) applyOptions(d *document) {
	o := a.opts
	a.opts = Options{}
	if d.v == nil {
		return
	}
	a.applyView(d, o.View, o.Zoom)
	if o.NamedDest != "" {
		if page, at, ok := d.doc.NamedDest(o.NamedDest); ok {
			d.v.GoTo(page, &at)
		}
	}
	if o.Page != "" {
		if page, ok := d.pageOf(o.Page); ok {
			d.v.GoTo(page, nil)
		}
	}
	if o.page > 0 {
		d.v.GoTo(o.page-1, nil)
	}
	a.scrolled()
	if o.Source != "" {
		a.forwardSearch(d, o.Source, o.Line)
	}
	if o.Search != "" {
		setWindowText(a.tb.Edit(editFind), o.Search)
		a.findText(o.Search, 1)
	}
	for _, name := range o.Exec {
		a.runNamed(name)
	}
	if o.Print {
		a.printNow(d, true)
	}
}

// applyView sets the view as the command line of SumatraPDF names it.
func (a *App) applyView(d *document, mode, zoom string) {
	mode = strings.ToLower(mode)
	if mode != "" {
		d.v.SetContinuous(strings.Contains(mode, "continuous"))
		switch {
		case strings.Contains(mode, "facing"):
			d.v.SetLayout(view.Facing)
		case strings.Contains(mode, "book"):
			d.v.SetLayout(view.Book)
		case strings.Contains(mode, "single"):
			d.v.SetLayout(view.Single)
		}
	}
	switch z := strings.ToLower(strings.TrimSpace(zoom)); {
	case z == "":
	case strings.Contains(z, "width"):
		d.v.SetFit(view.FitWidth)
	case strings.Contains(z, "page") || strings.Contains(z, "content"):
		d.v.SetFit(view.FitPage)
	default:
		var pct float64
		if _, err := fmt.Sscanf(strings.TrimSuffix(z, "%"), "%g", &pct); err == nil && pct > 0 {
			d.v.SetZoom(pct/100, 0, 0)
		}
	}
}

// reload reads the file of a tab again and keeps the place. With ask it
// first asks about edits that would be lost.
func (a *App) reload(d *document, ask bool) {
	if d == nil || d.path == "" || d.loading {
		return
	}
	if ask && d.modified() {
		ret, _ := a.wnd.Hwnd().MessageBox("Reading the file again loses the changes that are not saved. Go on?", appName, co.MB_OKCANCEL|co.MB_ICONQUESTION)
		if ret != co.ID_OK {
			return
		}
	}
	path, password := d.path, d.password
	d.loading = true
	go func() {
		data, modified, err := readFile(path)
		var doc engine.Document
		if err == nil {
			doc, err = engine.Load(data, path, password)
		}
		a.post(func() {
			d.loading = false
			if !a.isOpen(d) {
				if doc != nil {
					doc.Close()
				}
				return
			}
			if err != nil {
				// A file that is half written: try again when it changes.
				d.fileTime, d.fileSize = modified, int64(len(data))
				return
			}
			d.data, d.work = data, nil
			d.fileTime, d.fileSize = modified, int64(len(data))
			d.changes, d.redo, d.saved, d.pending = nil, nil, 0, nil
			d.moving, d.inserting, d.goAfter, d.marked = false, false, nil, pagesel.Selection{}
			a.swapDoc(d, doc)
			if d == a.doc() {
				a.say("The file changed and was read again")
			}
		})
	}()
}

// swapDoc puts another version of the same file in a tab: the place, the
// zoom and the search stay.
func (a *App) swapDoc(d *document, doc engine.Document) {
	old, oldGen := d.doc, d.gen
	h := place{}
	if d.v != nil {
		h = d.here()
	}
	d.setDoc(doc)
	if a.hideAnnots {
		doc.SetAnnotations(false)
	}
	if len(d.layers) > 0 {
		doc.SetLayers(d.layers)
	}
	a.reflow(d)
	if d.v == nil {
		d.v = view.New(sizes(doc))
		d.v.SetDPI(float64(screenDpi()))
		d.applyState(a.cfg)
	} else {
		// An edit leaves the pages as large as they were: then nothing
		// moves. A file that was written again may have other pages.
		x, y := d.v.X, d.v.Y
		cw, ch := d.v.Canvas()
		d.v.SetSizes(sizes(doc))
		if nw, nh := d.v.Canvas(); nw == cw && nh == ch {
			d.v.ScrollTo(x, y)
		} else {
			d.goTo(h)
		}
	}
	strip := a.side.scroll // of the pages in the side bar
	stay := true
	if d.moving && !d.rebuild {
		d.marked = d.markedAfter
	}
	if d.goAfter != nil && !d.rebuild {
		d.goTo(*d.goAfter)
		d.goAfter, stay = nil, !d.stripGoes
	}
	d.sel = selection{}
	needle := d.find.needle
	d.find.cancel()
	d.find = findState{}
	// The old tiles stay in sight until the new ones are drawn over them.
	a.cache.Forget(oldGen)
	if old != nil && old != doc {
		go old.Close()
	}
	if d == a.doc() {
		a.side.load(d)
		a.side.scrollThumbs(strip)
		if stay {
			a.side.page = d.v.Current()
		}
		a.canvas.resized()
		if needle != "" {
			a.findText(needle, 0)
		}
		a.update()
	}
}

// confirmClose asks about the edits of a tab that are not saved; it
// reports whether the tab can go.
func (a *App) confirmClose(d *document) bool {
	if d == nil || !d.modified() {
		return true
	}
	a.selectTab(a.index(d))
	ret, _ := a.wnd.Hwnd().MessageBox(fmt.Sprintf("Do you want to save the changes to %s?", d.name), appName,
		co.MB_YESNOCANCEL|co.MB_ICONQUESTION)
	switch ret {
	case co.ID_YES:
		return a.save(false)
	case co.ID_NO:
		return true
	}
	return false
}

func (a *App) confirmCloseAll() bool {
	for _, d := range a.docs {
		if !a.confirmClose(d) {
			return false
		}
	}
	return true
}

// save writes the document with its edits: over the file, or under another
// name.
func (a *App) save(as bool) bool {
	d := a.doc()
	if d == nil || d.doc == nil {
		return false
	}
	if d.building {
		a.say("The changes are still being made, try again in a moment")
		return false
	}
	path := d.path
	if as || path == "" {
		ext := strings.TrimPrefix(filepath.Ext(d.name), ".")
		if ext == "" {
			ext = "pdf"
		}
		types := []winsh.COMDLG_FILTERSPEC{{Name: strings.ToUpper(ext) + " files (*." + ext + ")", Spec: "*." + ext}, {Name: "All files (*.*)", Spec: "*.*"}}
		p, ok := saveFileDialog(a.wnd.Hwnd(), d.path, d.name, types, ext)
		if !ok {
			return false
		}
		path = p
	}
	logged := diag.File("save", path)
	err := writeFileAtomic(path, d.bytes())
	logged(err)
	if err != nil {
		a.wnd.Hwnd().MessageBox("Could not save "+filepath.Base(path)+".\n\n"+err.Error(), appName, co.MB_ICONEXCLAMATION)
		return false
	}
	d.path, d.name = path, filepath.Base(path)
	d.saved = len(d.changes)
	if info, err := os.Stat(path); err == nil {
		d.fileTime, d.fileSize = info.ModTime(), info.Size()
	}
	a.cfg.Remember(d.state())
	a.say("Saved " + d.name)
	return true
}

// writeFileAtomic writes next to the file and then puts it in its place, so
// that a crash half way leaves the old file.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
