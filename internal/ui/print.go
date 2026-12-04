//go:build windows

package ui

// Printing. The pages are drawn as pictures: the library that reads the
// documents draws pixels, not the lines and letters that a printer could
// be given. A page is drawn at the dots of the printer, 300 for an inch
// at most, in strips, so that a page never takes more than a few megabytes.
//
// The work is done by a goroutine on a copy of the document that it reads
// itself, so the window stays in use and a tab that is closed does no harm.

import (
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"unsafe"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/impose"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
)

type printState struct {
	devMode, devNames uintptr // the chosen printer and paper, kept while the app runs
	busy              bool
	stop              atomic.Bool
}

type printDlg struct {
	size                                       uint32
	owner                                      uintptr
	devMode                                    uintptr
	devNames                                   uintptr
	hdc                                        uintptr
	flags                                      uint32
	fromPage, toPage, minPage, maxPage, copies uint16
	instance                                   uintptr
	custData                                   uintptr
	printHook, setupHook                       uintptr
	printTemplate, setupTemplate               *uint16
	hPrintTemplate, hSetupTemplate             uintptr
}

// DEVMODEW: the offsets of fields after the 32 character device name.
const (
	devModeFields      = 72 // dmFields
	devModeOrientation = 76 // dmOrientation
	dmOrientationField = 0x1
	dmorientPortrait   = 1
	dmorientLandscape  = 2
)

// lockDevMode locks a DEVMODE handle and returns its memory; nil if there
// is none. GlobalUnlock ends it.
func lockDevMode(h uintptr) unsafe.Pointer {
	if h == 0 {
		return nil
	}
	p, _, _ := procGlobalLock.Call(h)
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

// setDevModeLandscape sets the orientation of printer settings.
func setDevModeLandscape(h uintptr, landscape bool) {
	p := lockDevMode(h)
	if p == nil {
		return
	}
	defer procGlobalUnlock.Call(h)
	*(*uint32)(unsafe.Add(p, devModeFields)) |= dmOrientationField
	o := int16(dmorientPortrait)
	if landscape {
		o = dmorientLandscape
	}
	*(*int16)(unsafe.Add(p, devModeOrientation)) = o
}

// The choices of the print dialog, in the order of its lists.
var (
	printScales = []struct{ name, value string }{
		{"Fit to the paper", "fit"}, {"Make smaller when too large", "shrink"}, {"Actual size", "none"},
	}
	printSheets = []struct {
		name  string
		value int // pages on a side; 0 is a booklet
	}{
		{"1 page", 1}, {"2 pages", 2}, {"4 pages", 4}, {"6 pages", 6}, {"9 pages", 9}, {"16 pages", 16},
		{"Booklet (print on both sides, flip on the short edge)", 0},
	}
)

// printJob is what is printed and how.
type printJob struct {
	name     string
	pages    []int
	perSheet int // 0 for a booklet
	scale    impose.Scale
}

// sides puts the pages of a job on the sides of its sheets.
func (j *printJob) sides() [][]int {
	if j.perSheet == 0 {
		return impose.Booklet(j.pages)
	}
	return impose.Sheets(j.pages, j.perSheet)
}

// job makes a print job of the settings.
func (a *App) job(d *document, pages []int) *printJob {
	j := &printJob{name: d.name, pages: pages, perSheet: a.cfg.PrintPerSheet}
	switch a.cfg.PrintScale {
	case "shrink":
		j.scale = impose.Shrink
	case "none":
		j.scale = impose.Actual
	}
	if j.perSheet != 1 {
		j.scale = impose.Fit // several pages on a sheet are always made to fit
	}
	return j
}

// printDialog asks what to print and how, then on which printer.
func (a *App) printDialog() {
	d := a.doc()
	if d == nil || d.doc == nil {
		return
	}
	if a.print.busy {
		a.say("A document is being printed; Esc stops it")
		return
	}
	n := d.doc.NumPages()
	var pages []int
	f := newForm(a, "Print", 430, 196)
	f.label("Pages:", 16, 16, 90)
	rangeEdit := f.edit("", 110, 14, 120, 0)
	f.label(fmt.Sprintf("empty for all %d; this is page %d", n, d.v.Current()+1), 240, 16, 180)
	f.label("Size:", 16, 50, 90)
	var scaleNames, sheetNames []string
	scaleAt, sheetAt := 0, 0
	for i, s := range printScales {
		scaleNames = append(scaleNames, s.name)
		if s.value == a.cfg.PrintScale {
			scaleAt = i
		}
	}
	for i, s := range printSheets {
		sheetNames = append(sheetNames, s.name)
		if s.value == a.cfg.PrintPerSheet {
			sheetAt = i
		}
	}
	scale := ui.NewComboBox(f.wnd, ui.OptsComboBox().Position(ui.Dpi(110, 48)).Width(ui.DpiX(304)).
		CtrlStyle(co.CBS_DROPDOWNLIST).Texts(scaleNames...).Select(scaleAt))
	f.label("On a sheet:", 16, 84, 90)
	sheet := ui.NewComboBox(f.wnd, ui.OptsComboBox().Position(ui.Dpi(110, 82)).Width(ui.DpiX(304)).
		CtrlStyle(co.CBS_DROPDOWNLIST).Texts(sheetNames...).Select(sheetAt))
	ok := false
	f.buttons(238, 150, func() bool {
		list, err := impose.ParseRange(rangeEdit.Text(), n)
		if err != nil {
			f.wnd.Hwnd().MessageBox(sentence(err.Error()), "Print", co.MB_ICONEXCLAMATION)
			rangeEdit.Focus()
			return false
		}
		if i := scale.SelectedIndex(); i >= 0 && i < len(printScales) {
			a.cfg.PrintScale = printScales[i].value
		}
		if i := sheet.SelectedIndex(); i >= 0 && i < len(printSheets) {
			a.cfg.PrintPerSheet = printSheets[i].value
		}
		pages, ok = list, true
		return true
	})
	f.wnd.ShowModal()
	if !ok {
		return
	}
	pd := printDlg{
		owner: uintptr(a.wnd.Hwnd()), devMode: a.print.devMode, devNames: a.print.devNames,
		flags:  0x0100 | 0x0004 | 0x0008 | 0x00040000, // PD_RETURNDC | PD_NOSELECTION | PD_NOPAGENUMS | PD_USEDEVMODECOPIESANDCOLLATE
		copies: 1,
	}
	pd.size = uint32(unsafe.Sizeof(pd))
	if r, _, _ := procPrintDlgW.Call(uintptr(unsafe.Pointer(&pd))); r == 0 {
		if code, _, _ := procCommDlgExtendedErr.Call(); code != 0 {
			a.wnd.Hwnd().MessageBox("Cannot print. Is a printer installed?", appName, co.MB_ICONEXCLAMATION)
		}
		return
	}
	a.print.devMode, a.print.devNames = pd.devMode, pd.devNames
	a.startPrint(d, pd.hdc, a.job(d, pages), false)
}

// sentence makes a message of an error: a capital first and a full stop.
func sentence(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	if last := r[len(r)-1]; last != '.' && last != '?' && last != '!' {
		r = append(r, '.')
	}
	return string(r)
}

// printNow prints all pages on the default printer without asking; with
// quit the program leaves when that is done.
func (a *App) printNow(d *document, quit bool) {
	leave := func() {
		if quit {
			a.wnd.Hwnd().PostMessage(co.WM_CLOSE, 0, 0)
		}
	}
	if d == nil || d.doc == nil || a.print.busy {
		leave()
		return
	}
	// PD_RETURNDEFAULT takes no printer settings: it returns those of the
	// default printer.
	pd := printDlg{owner: uintptr(a.wnd.Hwnd()), flags: 0x0100 | 0x0400} // PD_RETURNDC | PD_RETURNDEFAULT
	pd.size = uint32(unsafe.Sizeof(pd))
	if r, _, _ := procPrintDlgW.Call(uintptr(unsafe.Pointer(&pd))); r == 0 || pd.hdc == 0 {
		a.wnd.Hwnd().MessageBox("Cannot print: there is no default printer.", appName, co.MB_ICONEXCLAMATION)
		leave()
		return
	}
	if a.print.devMode == 0 {
		a.print.devMode, a.print.devNames = pd.devMode, pd.devNames
	} else {
		procGlobalFree.Call(pd.devMode)
		procGlobalFree.Call(pd.devNames)
	}
	pages, _ := impose.ParseRange("", d.doc.NumPages())
	a.startPrint(d, pd.hdc, a.job(d, pages), quit)
}

// startPrint prints a job on a printer in a goroutine.
func (a *App) startPrint(d *document, hdc uintptr, job *printJob, quit bool) {
	if hdc == 0 {
		return
	}
	data, name, password := d.bytes(), d.name, d.password
	book := d.doc.Kind() == engine.KindBook
	layers := append([]engine.Layer(nil), d.layers...)
	fontSize, annots := a.cfg.BookFontSize, !a.hideAnnots
	devMode := a.print.devMode
	a.print.busy = true
	a.print.stop.Store(false)
	a.status = "Printing " + name + "..."
	a.update()
	go func() {
		runtime.LockOSThread() // the device context stays with one thread
		defer runtime.UnlockOSThread()
		err := func() error {
			defer func() { procDeleteDC.Call(hdc) }()
			doc, err := engine.Load(data, name, password)
			if err != nil {
				return err
			}
			defer doc.Close()
			if book {
				doc.Reflow(420, 595, fontSize)
			}
			if len(layers) > 0 {
				doc.SetLayers(layers)
			}
			doc.SetAnnotations(annots)
			return printSides(&hdc, devMode, doc, job, &a.print.stop, func(side, sides int) {
				a.post(func() {
					a.status = fmt.Sprintf("Printing %s: side %d of %d (Esc stops)", name, side, sides)
					a.update()
				})
			})
		}()
		a.post(func() {
			a.print.busy = false
			switch {
			case errors.Is(err, errPrintStopped):
				a.say("Printing was stopped")
			case err != nil:
				a.status = ""
				a.wnd.Hwnd().MessageBox("The document could not be printed.\n\n"+sentence(err.Error()), appName, co.MB_ICONEXCLAMATION)
			default:
				a.say("Sent to the printer")
			}
			a.update()
			if quit {
				a.wnd.Hwnd().PostMessage(co.WM_CLOSE, 0, 0)
			}
		})
	}()
}

var errPrintStopped = errors.New("printing was stopped")

// printSides sends the sides of a job to a printer. Before every side the
// paper is laid the way that suits its pages.
func printSides(hdc *uintptr, devMode uintptr, doc engine.Document, job *printJob, stop *atomic.Bool, progress func(side, sides int)) error {
	di := struct {
		size     int32
		name     *uint16
		output   *uint16
		dataType *uint16
		fwType   uint32
	}{name: utf16Ptr(job.name)}
	di.size = int32(unsafe.Sizeof(di))
	sides := job.sides()
	if len(sides) == 0 {
		return errors.New("there is nothing to print")
	}
	orient := func(side []int) {
		if devMode == 0 {
			return
		}
		for _, page := range side {
			if page == impose.Blank {
				continue
			}
			size := doc.PageSize(page)
			setDevModeLandscape(devMode, impose.Landscape(len(side), size.W, size.H))
			if p := lockDevMode(devMode); p != nil {
				if r, _, _ := procResetDCW.Call(*hdc, uintptr(p)); r != 0 {
					*hdc = r
				}
				procGlobalUnlock.Call(devMode)
			}
			return
		}
	}
	orient(sides[0])
	if r, _, _ := procStartDocW.Call(*hdc, uintptr(unsafe.Pointer(&di))); int32(r) <= 0 {
		return errors.New("the printer does not take the document")
	}
	for i, side := range sides {
		if stop.Load() {
			procAbortDoc.Call(*hdc)
			return errPrintStopped
		}
		progress(i+1, len(sides))
		if i > 0 {
			orient(side)
		}
		if r, _, _ := procStartPage.Call(*hdc); int32(r) <= 0 {
			procAbortDoc.Call(*hdc)
			return errors.New("the printer does not take the page")
		}
		if err := drawSide(*hdc, sheetOf(*hdc), doc, side, job.scale, stop); err != nil {
			procAbortDoc.Call(*hdc)
			return err
		}
		procEndPage.Call(*hdc)
	}
	procEndDoc.Call(*hdc)
	return nil
}

// sheet is the paper of a printer, in its dots.
type sheet struct {
	area       impose.Rect // what can be printed on
	paper      impose.Rect // the whole sheet, around the area
	dpiX, dpiY float64
}

func sheetOf(hdc uintptr) sheet {
	devCap := func(i uintptr) float64 {
		r, _, _ := procGetDeviceCaps.Call(hdc, i)
		return float64(int32(r))
	}
	s := sheet{dpiX: devCap(capLogPxX), dpiY: devCap(capLogPxY)}
	s.area = impose.Rect{W: devCap(capHorzRes), H: devCap(capVertRes)}
	s.paper = impose.Rect{X: -devCap(capPhysOffX), Y: -devCap(capPhysOffY), W: devCap(capPhysW), H: devCap(capPhysH)}
	if s.paper.W <= 0 || s.paper.H <= 0 {
		s.paper = s.area
	}
	return s
}

// drawSide draws the pages of one side of a sheet.
func drawSide(hdc uintptr, s sheet, doc engine.Document, side []int, scale impose.Scale, stop *atomic.Bool) error {
	cols, rows := impose.Grid(len(side), s.area.W > s.area.H)
	area, gap := s.area, 0.0
	if len(side) > 1 {
		gap = s.dpiX / 6
	} else if scale == impose.Actual {
		area = s.paper // a page in its own size is where it is on the paper
	}
	cells := impose.Cells(area, cols, rows, gap)
	for k, page := range side {
		if page == impose.Blank || k >= len(cells) {
			continue
		}
		size := doc.PageSize(page)
		at := impose.Place(cells[k], size.W/72*s.dpiX, size.H/72*s.dpiY, scale)
		if err := drawPage(hdc, doc, page, at, s.dpiX, stop); err != nil {
			return err
		}
	}
	return nil
}

// maxPrintDPI is the finest that a page is drawn. Finer takes four times
// the time and memory for a difference that is hard to see on paper.
const maxPrintDPI = 300

// drawPage draws a page in a rectangle of the paper, in strips.
func drawPage(hdc uintptr, doc engine.Document, page int, at impose.Rect, dpi float64, stop *atomic.Bool) error {
	dx, dy := int(at.X+0.5), int(at.Y+0.5)
	dw, dh := int(at.W+0.5), int(at.H+0.5)
	size := doc.PageSize(page)
	if dw < 1 || dh < 1 || size.W <= 0 || size.H <= 0 {
		return nil
	}
	// The picture is as large as its place on the paper, or smaller for a
	// printer that is finer than the pages are drawn.
	f := 1.0
	if fine := at.W * 72 / size.W; fine > maxPrintDPI {
		f = maxPrintDPI / fine
	}
	pw, ph := max(1, int(float64(dw)*f+0.5)), max(1, int(float64(dh)*f+0.5))
	zoom := float64(pw) / size.W
	bands := impose.Bands(pw, ph, 8<<20)
	rows := 0
	for i := 0; i+1 < len(bands); i++ {
		rows = max(rows, bands[i+1]-bands[i])
	}
	pix := make([]byte, pw*4*rows)
	procSetStretchBltMode.Call(hdc, 4) // HALFTONE
	for i := 0; i+1 < len(bands); i++ {
		if stop != nil && stop.Load() {
			return errPrintStopped
		}
		y0, y1 := bands[i], bands[i+1]
		t := engine.Tile{X: 0, Y: y0, W: pw, H: y1 - y0, Stride: pw * 4, Pix: pix[:pw*4*(y1-y0)]}
		if err := doc.Render(page, zoom, 0, &t); err != nil {
			return err
		}
		bih := bitmapInfoHeader{width: int32(pw), height: -int32(y1 - y0), planes: 1, bitCount: 32}
		bih.size = uint32(unsafe.Sizeof(bih))
		top, bottom := dy+y0*dh/ph, dy+y1*dh/ph
		procStretchDIBits.Call(hdc, uintptr(dx), uintptr(top), uintptr(dw), uintptr(bottom-top),
			0, 0, uintptr(pw), uintptr(y1-y0), uintptr(unsafe.Pointer(&t.Pix[0])), uintptr(unsafe.Pointer(&bih)), 0, 0x00CC0020) // SRCCOPY
	}
	return nil
}
