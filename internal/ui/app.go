//go:build windows

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mevdschee/pdf4win/internal/config"
	"github.com/mevdschee/pdf4win/internal/pagesel"
	"github.com/mevdschee/pdf4win/internal/tiles"
	"github.com/mevdschee/pdf4win/internal/view"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

const (
	appName = "pdf4win"
	repoURL = "https://github.com/mevdschee/pdf4win"
	author  = "Maurits van der Schee"
	iconId  = 1 // RT_GROUP_ICON "#1" in winres/winres.json
)

// Messages that the window posts to itself.
const (
	wmStart = co.WM(wmUser + 100) // the window is up: open what was asked for
	wmTiles = co.WM(wmUser + 101) // tiles were drawn
	wmPost  = co.WM(wmUser + 102) // work for the window from another goroutine
)

const (
	timerReload = 1 // look whether a file changed on disk
	timerScroll = 2 // scrolling by itself
	timerDrag   = 3 // scrolling while selecting past the edge
	timerStatus = 4 // a message in the status bar goes away
	timerFlash  = 5 // the mark of a place that was jumped to goes away
	timerSpeech = 6 // look whether the voice is done with a page
)

// App is the main window with its documents.
type App struct {
	wnd     *ui.Main
	tb      *Toolbar
	tabs    *tabStrip
	side    *sidebar
	canvas  *canvas
	sb      *StatusBar
	home    *homePage
	cfg     *config.Settings
	cfgDir  string
	version string
	opts    Options
	keys    *keymap
	cache   *tiles.Cache

	docs   []*document
	cur    int      // the document that is shown, -1 for the home page
	closed []string // the files of closed tabs, to open again

	tool       toolKind
	hideAnnots bool
	print      printState
	compress   compressState
	speech     speech
	full       fullState
	autoScroll int // pixels for a tick; 0 is off
	title      string
	status     string // a message that goes away

	sideW                     int32 // the width of the side bar as it is laid out
	contentTop, contentBottom int32
	splitDrag                 bool
	splitOffset               int32

	tilesReady atomic.Bool
	postMu     sync.Mutex
	posted     []func()
}

// Options are the command line arguments.
type Options struct {
	Paths                    []string
	Page                     string // a page number or label to show
	NamedDest                string
	Zoom                     string // "fit page", "fit width" or a percentage
	View                     string // "single page", "facing", "book view", with "continuous" before it or not
	Search                   string
	Source                   string // forward search from an editor: the source file,
	Line                     int    // and the line in it
	Print                    bool   // print on the default printer and leave
	NewWindow                bool   // do not hand the files to a window that is open
	Fullscreen, Presentation bool
	// InverseSearch sets the command that a double click starts, as LaTeX
	// editors pass it; it is kept in the settings.
	InverseSearch string
	Demo          bool     // show a document that is made on the spot
	Exec          []string // commands to run, by name

	page int // a page to show, counting from 1, for jumps from inside the program
}

// Run shows the main window and returns the exit code.
func Run(version string, opts Options) int {
	a := &App{version: version, cur: -1, opts: opts}
	a.cfgDir, _ = config.Dir()
	a.cfg = config.Load(a.cfgDir)
	if opts.InverseSearch != "" {
		a.cfg.InverseSearch = opts.InverseSearch
	}
	themeChoice = a.cfg.Theme
	initTheme()
	if a.cfg.ReuseInstance && !opts.NewWindow && handOver(opts) {
		return 0
	}
	a.keys = newKeymap(a.cfg.Shortcuts)
	workers := max(2, min(runtime.NumCPU()-1, 8))
	a.cache = tiles.New(allocDIB, int64(a.cfg.CacheMB)<<20, workers, a.tileReady)
	a.home = &homePage{a: a, hover: -1}

	a.wnd = ui.NewMain(ui.OptsMain().
		ClassName(windowClass).
		Title(appName).
		ClassIconId(iconId).
		ClassBrush(win.HBRUSH(0)).
		AccelTable(a.keys.accelerators()).
		Size(ui.Dpi(1100, 800)).
		Center(true).
		CmdShow(a.showCommand()).
		Style(co.WS_OVERLAPPEDWINDOW | co.WS_CLIPCHILDREN))
	a.tb = newToolbar(a.wnd, a.keys)
	a.tabs = newTabStrip(a.wnd)
	a.side = newSidebar(a)
	a.canvas = newCanvas(a)
	a.sb = newStatusBar(a.wnd)
	a.events()
	code := a.wnd.RunAsMain()
	a.cache.Close()
	return code
}

// tileReady is called by the goroutines that draw, for every tile. One
// message brings the window up to date, however many tiles came.
func (a *App) tileReady(tiles.Key) {
	if a.tilesReady.CompareAndSwap(false, true) {
		a.wnd.Hwnd().PostMessage(wmTiles, 0, 0)
	}
}

// post runs fn in the goroutine of the window. It does not wait for it, so
// that the window can wait for a goroutine without the two waiting for
// each other.
func (a *App) post(fn func()) {
	a.postMu.Lock()
	a.posted = append(a.posted, fn)
	a.postMu.Unlock()
	a.wnd.Hwnd().PostMessage(wmPost, 0, 0)
}

// doc is the document that is shown, or nil on the home page.
func (a *App) doc() *document {
	if a.cur >= 0 && a.cur < len(a.docs) {
		return a.docs[a.cur]
	}
	return nil
}

func (a *App) events() {
	on := a.wnd.On()
	on.WmCreate(func(_ ui.WmCreate) int {
		a.restoreWindow()
		procDragAcceptFiles.Call(uintptr(a.wnd.Hwnd()), 1)
		a.side.acceptDrops()
		a.applyTheme()
		a.tb.OnCommand = func(id uint16) { a.run(id); a.focusPages() }
		a.tb.OnDrop = a.dropdown
		a.tb.OnMenu = a.menuBar
		a.tabs.onSelect = a.selectTab
		a.tabs.onClose = a.closeTab
		a.tabs.onNew = a.openDialog
		a.tabs.onMenu = a.tabMenu
		a.layout()
		a.update()
		a.wnd.Hwnd().SetTimer(timerReload, 1000)
		a.wnd.Hwnd().PostMessage(wmStart, 0, 0)
		return 0
	})
	on.Wm(wmStart, func(_ ui.Wm) uintptr {
		a.focusPages()
		a.start(a.opts)
		return 0
	})
	on.Wm(wmTiles, func(_ ui.Wm) uintptr {
		a.tilesReady.Store(false)
		a.canvas.redraw()
		a.side.tilesReady()
		return 0
	})
	on.Wm(wmPost, func(_ ui.Wm) uintptr {
		a.postMu.Lock()
		list := a.posted
		a.posted = nil
		a.postMu.Unlock()
		for _, fn := range list {
			fn()
		}
		return 0
	})
	on.WmSize(func(p ui.WmSize) {
		if p.Request() != co.SIZE_REQ_MINIMIZED {
			a.layout()
		}
	})
	on.WmEraseBkgnd(func(_ ui.WmEraseBkgnd) int { return 1 })
	on.WmSetFocus(func(_ ui.WmSetFocus) { a.focusPages() })
	// Draw everything again when the window comes to the front: over
	// remote desktop it can come back empty.
	on.WmActivate(func(p ui.WmActivate) {
		if p.Event() != co.WA_INACTIVE && !p.IsMinimized() {
			a.redraw()
			a.checkFiles()
		}
	})
	on.WmClose(func() {
		if !a.confirmCloseAll() {
			return
		}
		a.saveSettings()
		a.stopSpeaking()
		a.wnd.Hwnd().DestroyWindow()
	})
	on.Wm(co.WM_QUERYENDSESSION, func(_ ui.Wm) uintptr {
		a.saveSettings()
		return 1
	})
	on.WmDropFiles(func(p ui.WmDropFiles) {
		files, err := p.HDrop().DragQueryFile()
		p.HDrop().DragFinish()
		if err != nil {
			return
		}
		procSetForegroundWindow.Call(uintptr(a.wnd.Hwnd()))
		for _, f := range files {
			a.open(f)
		}
	})
	on.WmCopyData(func(p ui.WmCopyData) bool { return a.received(p.CopyDataStruct()) })
	on.WmGetMinMaxInfo(func(p ui.WmGetMinMaxInfo) {
		p.Info().PtMinTrackSize = win.POINT{X: int32(ui.DpiX(480)), Y: int32(ui.DpiY(320))}
	})
	on.WmTimer(timerReload, func() { a.checkFiles() })
	on.WmTimer(timerScroll, func() { a.autoScrollTick() })
	on.WmTimer(timerDrag, func() { a.canvas.dragTick() })
	on.WmTimer(timerFlash, func() {
		a.wnd.Hwnd().KillTimer(timerFlash)
		for _, d := range a.docs {
			d.flash.on = false
		}
		a.canvas.redraw()
	})
	on.WmTimer(timerSpeech, func() { a.speechTick() })
	on.WmTimer(timerStatus, func() {
		a.wnd.Hwnd().KillTimer(timerStatus)
		a.status = ""
		a.update()
	})
	for _, msg := range []co.WM{wmSettingChange, co.WM_SYSCOLORCHANGE, co.WM_THEMECHANGED} {
		on.Wm(msg, func(p ui.Wm) uintptr {
			if loadTheme() || p.Msg != wmSettingChange {
				a.applyTheme()
			}
			return a.wnd.Hwnd().DefWindowProc(p.Msg, p.WParam, p.LParam)
		})
	}
	// The wheel turns the pages wherever the keyboard is.
	for _, msg := range []co.WM{wmMouseWheel, wmMouseHWheel} {
		on.Wm(msg, func(p ui.Wm) uintptr {
			a.canvas.Hwnd().SendMessage(p.Msg, p.WParam, p.LParam)
			return 0
		})
	}
	// The splitter between the side bar and the pages.
	a.splitterEvents()
	// Enter and Esc in the boxes of the toolbar come here through
	// IsDialogMessage.
	on.WmCommandAccelMenu(uint16(co.ID_OK), func() { a.enter() })
	on.WmCommandAccelMenu(uint16(co.ID_CANCEL), func() { a.run(cmdEscape) })
	for id := cmdOpen; id < cmdLast; id++ {
		on.WmCommandAccelMenu(id, func() { a.run(id) })
	}
}

// start opens what the command line asked for, or else what was open the
// last time.
func (a *App) start(opts Options) {
	if opts.Demo {
		a.openDemo()
	}
	for _, p := range opts.Paths {
		a.open(p)
	}
	if len(opts.Paths) == 0 && !opts.Demo && a.cfg.RestoreSession && !opts.NewWindow {
		for _, p := range a.cfg.Session {
			if _, err := os.Stat(p); err == nil {
				a.open(p)
			}
		}
		if a.cfg.SessionActive >= 0 && a.cfg.SessionActive < len(a.docs) {
			a.selectTab(a.cfg.SessionActive)
		}
	}
	if opts.Fullscreen || opts.Presentation {
		a.setFullscreen(true, opts.Presentation)
	}
	a.update()
}

// enter handles Enter in a box of the toolbar.
func (a *App) enter() {
	switch win.GetFocus() {
	case a.tb.Edit(editPage):
		if d := a.doc(); d != nil && d.doc != nil {
			if page, ok := d.pageOf(windowText(a.tb.Edit(editPage))); ok {
				d.remember()
				a.goToPage(page, false)
				a.focusPages()
			} else {
				beep()
			}
			a.update()
		}
	case a.tb.Edit(editFind):
		dir := 1
		if keyDown(co.VK_SHIFT) {
			dir = -1
		}
		a.findText(windowText(a.tb.Edit(editFind)), dir)
	}
}

// focusPages gives the keyboard to the pages.
func (a *App) focusPages() {
	if a.canvas != nil && a.canvas.Hwnd() != 0 {
		a.canvas.Hwnd().SetFocus()
	}
}

// ---- the window ----

// sideWidth is the width of the side bar in pixels, or 0 when it is not
// shown.
func (a *App) sideWidth(clientW int32) int32 {
	d := a.doc()
	if !a.cfg.Sidebar || a.full.on || d == nil || d.doc == nil {
		return 0
	}
	return max(px(120), min(px(a.cfg.SidebarWidth), clientW-px(240)))
}

func (a *App) layout() {
	if a.canvas == nil || a.wnd.Hwnd() == 0 {
		return
	}
	rc, _ := a.wnd.Hwnd().GetClientRect()
	flags := co.SWP_NOZORDER | co.SWP_NOACTIVATE
	y := int32(0)
	place := func(h win.HWND, show bool, height int32) {
		if !show {
			h.ShowWindow(co.SW_HIDE)
			return
		}
		h.SetWindowPos(0, win.POINT{Y: y}, win.SIZE{Cx: rc.Right, Cy: height}, flags|co.SWP_SHOWWINDOW)
		y += height
	}
	a.tb.ShowBar(a.cfg.Toolbar)
	place(a.tb.Hwnd(), !a.full.on, a.tb.Height())
	place(a.tabs.Hwnd(), !a.full.on && len(a.docs) > 0, a.tabs.Height())
	bottom := rc.Bottom
	if a.cfg.StatusBar && !a.full.on {
		h := a.sb.Height()
		a.sb.Hwnd().SetWindowPos(0, win.POINT{Y: rc.Bottom - h}, win.SIZE{Cx: rc.Right, Cy: h}, flags|co.SWP_SHOWWINDOW)
		bottom -= h
	} else {
		a.sb.Hwnd().ShowWindow(co.SW_HIDE)
	}
	x := int32(0)
	a.sideW = a.sideWidth(rc.Right)
	a.side.place(0, y, a.sideW, max(0, bottom-y))
	if a.sideW > 0 {
		x = a.sideW + splitterWidth()
	}
	a.contentTop, a.contentBottom = y, bottom
	a.canvas.Hwnd().SetWindowPos(0, win.POINT{X: x, Y: y}, win.SIZE{Cx: max(0, rc.Right-x), Cy: max(0, bottom-y)}, flags)
	a.tb.layout()
	invalidate(a.wnd.Hwnd())
}

func (a *App) restoreWindow() {
	h := a.wnd.Hwnd()
	wp, err := h.GetWindowPlacement()
	if err == nil {
		rc := wp.RcNormalPosition
		if a.cfg.Width >= 300 && a.cfg.Height >= 200 {
			rc = win.RECT{Left: int32(a.cfg.X), Top: int32(a.cfg.Y), Right: int32(a.cfg.X + a.cfg.Width), Bottom: int32(a.cfg.Y + a.cfg.Height)}
		}
		if pos := strings.Split(os.Getenv("PDF4WIN_POS"), ","); len(pos) == 2 {
			x, errX := strconv.Atoi(pos[0])
			y, errY := strconv.Atoi(pos[1])
			if errX == nil && errY == nil {
				rc.Right, rc.Bottom = int32(x)+rc.Right-rc.Left, int32(y)+rc.Bottom-rc.Top
				rc.Left, rc.Top = int32(x), int32(y)
			}
		}
		wp.RcNormalPosition = rc
		wp.ShowCmd = co.SW_HIDE
		wp.SetLength()
		h.SetWindowPlacement(&wp)
	}
}

func (a *App) showCommand() co.SW {
	show := co.SW_SHOWNORMAL
	if a.cfg.Maximized {
		show = co.SW_SHOWMAXIMIZED
	}
	var si syscall.StartupInfo
	if syscall.GetStartupInfo(&si) == nil && si.Flags&1 != 0 {
		switch co.SW(si.ShowWindow) {
		case co.SW_SHOWMINIMIZED, co.SW_SHOWMAXIMIZED, co.SW_MINIMIZE, co.SW_SHOWMINNOACTIVE:
			show = co.SW(si.ShowWindow)
		}
	}
	return show
}

// saveSettings writes the settings, with the window, the open files and
// where the reader is in each.
func (a *App) saveSettings() {
	h := a.wnd.Hwnd()
	if a.full.on {
		a.setFullscreen(false, false)
	}
	if wp, err := h.GetWindowPlacement(); err == nil {
		rc := wp.RcNormalPosition
		a.cfg.X, a.cfg.Y = int(rc.Left), int(rc.Top)
		a.cfg.Width, a.cfg.Height = int(rc.Right-rc.Left), int(rc.Bottom-rc.Top)
		a.cfg.Maximized = h.IsZoomed()
	}
	a.cfg.Session = a.cfg.Session[:0]
	a.cfg.SessionActive = -1
	for i, d := range a.docs {
		a.rememberPlace(d)
		if d.path != "" {
			if i == a.cur {
				a.cfg.SessionActive = len(a.cfg.Session)
			}
			a.cfg.Session = append(a.cfg.Session, d.path)
		}
	}
	a.cfg.Save(a.cfgDir)
}

// rememberPlace keeps where the reader is in a document.
func (a *App) rememberPlace(d *document) {
	if d.path == "" || d.doc == nil || d.v == nil {
		return
	}
	// The files stay in the order they were opened in: only opening a file
	// moves it to the front.
	if r := a.cfg.Find(d.path); r != nil {
		s := d.state()
		s.Opened, s.Count, s.Pinned = r.Opened, r.Count, r.Pinned
		*r = s
	}
}

func (a *App) applyTheme() {
	themeFrame(a.wnd.Hwnd())
	for _, id := range []uint16{editPage, editFind} {
		if e := a.tb.Edit(id); e != 0 {
			themeControl(e)
		}
	}
	allowDark(a.canvas.Hwnd())
	if darkMode {
		setTheme(a.canvas.Hwnd(), "DarkMode_Explorer") // dark scroll bars
	} else {
		setTheme(a.canvas.Hwnd(), "Explorer")
	}
	a.side.applyTheme()
	clear(iconCache)
	a.redraw()
}

func (a *App) setTheme(choice string) {
	a.cfg.Theme = choice
	themeChoice = choice
	loadTheme()
	a.applyTheme()
}

// redraw draws the window again, with everything in it.
func (a *App) redraw() {
	procRedrawWindow.Call(uintptr(a.wnd.Hwnd()), 0, 0, 0x0001|0x0004|0x0080|0x0400) // RDW_INVALIDATE | RDW_ERASE | RDW_ALLCHILDREN | RDW_FRAME
}

// say shows a message in the status bar for a few seconds.
func (a *App) say(text string) {
	a.status = text
	a.wnd.Hwnd().SetTimer(timerStatus, 4000)
	a.update()
}

// update brings the title, the tabs, the toolbar and the status bar in
// line with the document that is shown. It is called after every command
// and every scroll, so it only touches what changed.
func (a *App) update() {
	if a.tb == nil || a.wnd.Hwnd() == 0 {
		return
	}
	d := a.doc()
	title := appName
	if d != nil {
		title = d.title() + " - " + appName
	}
	if title != a.title {
		a.title = title
		setWindowText(a.wnd.Hwnd(), title)
	}
	names := make([]string, len(a.docs))
	tips := make([]string, len(a.docs))
	for i, t := range a.docs {
		names[i], tips[i] = t.title(), t.path
	}
	if !sameStrings(names, a.tabs.names) || a.cur != a.tabs.active {
		a.tabs.set(names, tips, a.cur)
	}
	a.tb.Sync(a)

	right, page, count, zoom := "", "", "", ""
	if d != nil && d.doc != nil && d.v != nil {
		n := d.doc.NumPages()
		cur := d.v.Current()
		page = d.label(cur)
		count = "/ " + strconv.Itoa(n)
		if len(d.labels) > 0 {
			count = fmt.Sprintf("(%d / %d)", cur+1, n)
		}
		zoom = formatZoom(d.v.Zoom())
		right = fmt.Sprintf("Page %d of %d", cur+1, n)
		if s := d.doc.PageSize(cur); s.W > 0 {
			right += "    " + d.sizeText(s)
		}
		right += "    " + zoom
	}
	if e := a.tb.Edit(editPage); e != 0 && win.GetFocus() != e && windowText(e) != page {
		setWindowText(e, page)
	}
	a.tb.SetLabel(labelPage, count)
	a.tb.SetLabel(dropZoom, zoom)
	a.sb.SetRight(right)
	left := a.status
	if left == "" {
		left = a.canvas.hovered
	}
	if left == "" && d != nil {
		left = d.find.status
	}
	a.sb.SetText(left)
	a.side.sync()
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func formatZoom(zoom float64) string {
	pct := zoom * 100
	if pct < 10 || pct != float64(int(pct+0.5)) && pct < 100 {
		return strings.TrimSuffix(strings.TrimRight(strconv.FormatFloat(pct, 'f', 1, 64), "0"), ".") + "%"
	}
	return strconv.Itoa(int(pct+0.5)) + "%"
}

// paperSize names the size of a page: the paper when it is a known one, and
// its measures.
func paperSize(w, h float64) string {
	short, long := min(w, h), max(w, h)
	name := ""
	for _, p := range []struct {
		name string
		w, h float64
	}{{"A3", 842, 1191}, {"A4", 595, 842}, {"A5", 420, 595}, {"Letter", 612, 792}, {"Legal", 612, 1008}, {"Tabloid", 792, 1224}} {
		if abs(short-p.w) < 3 && abs(long-p.h) < 3 {
			name = p.name + " "
		}
	}
	if localeIsUS() {
		return fmt.Sprintf("%s%.2f x %.2f in", name, w/72, h/72)
	}
	return fmt.Sprintf("%s%.0f x %.0f mm", name, w/72*25.4, h/72*25.4)
}

// localeIsUS tells whether Windows measures in inches (LOCALE_IMEASURE).
func localeIsUS() bool {
	var buf [4]uint16
	n, _, _ := procGetLocaleInfoW.Call(0x0400, 0x0D, uintptr(ptr(&buf[0])), uintptr(len(buf)))
	return n > 0 && buf[0] == '1'
}

// scrolled is called after the view moved.
func (a *App) scrolled() {
	a.canvas.updateScroll()
	a.canvas.placeEditor()
	a.canvas.redraw()
	a.update()
}

// zoomed is called after the zoom or the arrangement of the pages changed.
func (a *App) zoomed() { a.scrolled() }

// wantTiles tells the cache which tiles are needed now: those of the pages
// first, then those of the thumbnails.
func (a *App) wantTiles() {
	wants := append(append([]tiles.Want(nil), a.canvas.wants...), a.side.wants()...)
	a.cache.Want(wants)
}

// ---- commands of the view ----

func (a *App) setLayout(l int) {
	if d := a.doc(); d != nil && d.v != nil {
		d.v.SetLayout(view.Layout(l))
		a.zoomed()
	}
}

func (a *App) toggleContinuous() {
	if d := a.doc(); d != nil && d.v != nil {
		d.v.SetContinuous(!d.v.Continuous())
		a.zoomed()
	}
}

func (a *App) toggleRightToLeft() {
	if d := a.doc(); d != nil && d.v != nil {
		d.v.SetRightToLeft(!d.v.RightToLeft())
		a.zoomed()
	}
}

func (a *App) rotate(dir int) {
	if d := a.doc(); d != nil && d.v != nil {
		d.v.SetTurn(d.v.Turn() + dir)
		a.zoomed()
	}
}

func (a *App) setFit(f int) {
	if d := a.doc(); d != nil && d.v != nil {
		d.v.SetFit(view.Fit(f))
		a.zoomed()
	}
}

// setZoom sets the zoom around the middle of the window.
func (a *App) setZoom(zoom float64) {
	if d := a.doc(); d != nil && d.v != nil {
		w, h := d.v.Viewport()
		d.v.SetZoom(zoom, w/2, h/2)
		a.zoomed()
	}
}

func (a *App) zoomStep(dir int) {
	if d := a.doc(); d != nil && d.v != nil {
		a.setZoom(view.NextZoom(d.v.Zoom(), dir))
	}
}

// goToPage shows a page from its top.
func (a *App) goToPage(page int, remember bool) {
	d := a.doc()
	if d == nil || d.v == nil {
		return
	}
	if remember {
		d.remember()
	}
	d.v.GoTo(page, nil)
	a.scrolled()
}

// stepPage goes a row of pages on or back.
func (a *App) stepPage(dir int) {
	if d := a.doc(); d != nil && d.v != nil {
		d.v.StepRow(dir)
		a.scrolled()
	}
}

func (a *App) scrollLines(dx, dy int) {
	d := a.doc()
	if d == nil || d.v == nil {
		return
	}
	// Left and right turn the page when there is nothing to scroll to.
	if cw, _ := d.v.Canvas(); dx != 0 {
		if vw, _ := d.v.Viewport(); cw <= vw {
			a.stepPage(dx)
			return
		}
	}
	step := int(px(48))
	d.v.ScrollBy(dx*step, dy*step)
	a.scrolled()
}

// scrollScreen scrolls nearly a window up or down; a row of pages that
// fits in the window is turned as a whole.
func (a *App) scrollScreen(dir int) {
	d := a.doc()
	if d == nil || d.v == nil {
		return
	}
	_, vh := d.v.Viewport()
	if !d.v.ScrollBy(0, dir*vh*9/10) {
		beepQuiet()
	}
	a.scrolled()
}

func beepQuiet() {}

func (a *App) goBack() {
	d := a.doc()
	if d == nil || len(d.back) == 0 {
		return
	}
	d.fwd = append(d.fwd, d.here())
	p := d.back[len(d.back)-1]
	d.back = d.back[:len(d.back)-1]
	d.goTo(p)
	a.scrolled()
}

func (a *App) goForward() {
	d := a.doc()
	if d == nil || len(d.fwd) == 0 {
		return
	}
	d.back = append(d.back, d.here())
	p := d.fwd[len(d.fwd)-1]
	d.fwd = d.fwd[:len(d.fwd)-1]
	d.goTo(p)
	a.scrolled()
}

func (a *App) focusPage() {
	if e := a.tb.Edit(editPage); e != 0 {
		if !a.cfg.Toolbar || a.full.on {
			a.goToDialog()
			return
		}
		e.SetFocus()
		e.SendMessage(co.WM(emSetSel), 0, ^win.LPARAM(0))
	}
}

func (a *App) focusFind() {
	if e := a.tb.Edit(editFind); e != 0 {
		if !a.cfg.Toolbar || a.full.on {
			a.findDialog()
			return
		}
		if d := a.doc(); d != nil && d.sel.active() {
			if s := d.selectedText(); len(s) < 100 && !strings.ContainsAny(s, "\r\n") {
				setWindowText(e, s)
			}
		}
		e.SetFocus()
		e.SendMessage(co.WM(emSetSel), 0, ^win.LPARAM(0))
	}
}

// escape leaves what is going on: a tool, the selection, the full screen,
// or a box of the toolbar.
func (a *App) escape() {
	d := a.doc()
	switch {
	case a.canvas.cancel():
	case a.tool != toolSelect:
		a.setTool(toolSelect)
	case win.GetFocus() != a.canvas.Hwnd():
		a.focusPages()
	case a.autoScroll != 0:
		a.toggleAutoScroll()
	case d != nil && d.sel.active():
		d.sel = selection{}
		a.canvas.redraw()
	case d != nil && d.marked.Len() > 0:
		d.marked = pagesel.Selection{}
		invalidate(a.side.thumbs.Hwnd())
	case d != nil && d.find.needle != "":
		a.clearFind()
	case a.print.busy:
		a.print.stop.Store(true)
	case a.compress.busy:
		a.compress.stop.Store(true)
	case a.full.on:
		a.setFullscreen(false, false)
	}
	a.focusPages()
}

// keyDown handles a key over the pages that is not a command.
func (a *App) keyDown(vk co.VK) {
	if vk == co.VK_RETURN || vk == co.VK_TAB {
		a.canvas.keyEdit(vk)
	}
}

// ---- tabs ----

func (a *App) selectTab(i int) {
	if i < 0 || i >= len(a.docs) || i == a.cur {
		return
	}
	a.canvas.cancel()
	a.cur = i
	a.shown()
}

func (a *App) stepTab(dir int) {
	if n := len(a.docs); n > 1 {
		a.selectTab((a.cur + dir + n) % n)
	}
}

// shown is called after another document came to the front.
func (a *App) shown() {
	a.canvas.hovered = ""
	a.side.load(a.doc())
	a.layout()
	a.canvas.resized()
	if d := a.doc(); d != nil {
		setWindowText(a.tb.Edit(editFind), d.find.needle)
	}
	a.update()
	a.redraw()
}

// closeTab closes a document, after asking about edits that are not saved.
func (a *App) closeTab(i int) {
	if i < 0 || i >= len(a.docs) {
		return
	}
	d := a.docs[i]
	if !a.confirmClose(d) {
		return
	}
	a.canvas.cancel()
	a.rememberPlace(d)
	if d.path != "" {
		a.closed = append(a.closed, d.path)
	}
	a.dropDoc(d)
	a.docs = append(a.docs[:i], a.docs[i+1:]...)
	if a.cur > i || a.cur >= len(a.docs) {
		a.cur--
	}
	if a.cur < 0 && len(a.docs) > 0 {
		a.cur = 0
	}
	a.shown()
}

// dropDoc lets go of what a document holds.
func (a *App) dropDoc(d *document) {
	d.find.cancel()
	d.find.gen++
	a.cache.Forget(d.gen)
	if d.doc != nil {
		doc := d.doc
		d.doc = nil
		go doc.Close() // it waits for the pages that are being drawn
	}
}

func (a *App) reopenClosed() {
	if n := len(a.closed); n > 0 {
		path := a.closed[n-1]
		a.closed = a.closed[:n-1]
		a.open(path)
	}
}

func (a *App) tabMenu(i int) {
	if i < 0 {
		return
	}
	m, _ := win.CreatePopupMenu()
	defer m.DestroyMenu()
	const closeThis, closeOthers, closeRight, showFolder, copyPath = cmdLocal, cmdLocal + 1, cmdLocal + 2, cmdLocal + 3, cmdLocal + 4
	appendMenu(m, mfString, uintptr(closeThis), "&Close\tCtrl+W")
	appendMenu(m, mfString, uintptr(closeOthers), "Close &other tabs")
	appendMenu(m, mfString, uintptr(closeRight), "Close tabs to the &right")
	appendMenu(m, mfSeparator, 0, "")
	appendMenu(m, mfString, uintptr(showFolder), "Show in &folder")
	appendMenu(m, mfString, uintptr(copyPath), "Copy the &path")
	enableItems(m, a.docs[i].path != "", showFolder, copyPath)
	enableItems(m, len(a.docs) > 1, closeOthers)
	enableItems(m, i < len(a.docs)-1, closeRight)
	at, _ := win.GetCursorPos()
	d := a.docs[i]
	switch a.popup(m, at) {
	case closeThis:
		a.closeTab(i)
	case closeOthers:
		for j := len(a.docs) - 1; j >= 0; j-- {
			if a.docs[j] != d {
				a.closeTab(j)
			}
		}
	case closeRight:
		for j := len(a.docs) - 1; j > i; j-- {
			a.closeTab(j)
		}
	case showFolder:
		showInFolder(d.path)
	case copyPath:
		setClipboardText(a.wnd.Hwnd(), d.path)
	}
}

func (a *App) showInFolder() {
	if d := a.doc(); d != nil && d.path != "" {
		showInFolder(d.path)
	}
}

// showInFolder opens Explorer with a file selected.
func showInFolder(path string) {
	procShellExecuteW.Call(0, uintptr(ptr(utf16Ptr("open"))), uintptr(ptr(utf16Ptr("explorer.exe"))),
		uintptr(ptr(utf16Ptr(`/select,"`+path+`"`))), 0, 1)
}

// popup shows a menu at a screen point and returns the chosen ID.
func (a *App) popup(m win.HMENU, at win.POINT) uint16 {
	r, _ := m.TrackPopupMenu(co.TPM_RETURNCMD|co.TPM_LEFTALIGN|co.TPM_TOPALIGN, int(at.X), int(at.Y), a.wnd.Hwnd())
	return uint16(r)
}

func enableItems(m win.HMENU, enable bool, ids ...uint16) {
	flags := uintptr(mfGrayed)
	if enable {
		flags = 0
	}
	for _, id := range ids {
		procEnableMenuItem.Call(uintptr(m), uintptr(id), flags)
	}
}

func (a *App) openSettingsFile() {
	a.saveSettings()
	shellOpen(a.wnd.Hwnd(), filepath.Join(a.cfgDir, "settings.json"))
}

// newWindow starts another pdf4win.
func (a *App) newWindow() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	a.saveSettings()
	procShellExecuteW.Call(0, uintptr(ptr(utf16Ptr("open"))), uintptr(ptr(utf16Ptr(exe))),
		uintptr(ptr(utf16Ptr("-new-window"))), 0, 1)
}

// ---- full screen ----

type fullState struct {
	on, presentation bool
	style            uintptr
	placement        win.WINDOWPLACEMENT
	fit              view.Fit
	zoom             float64
	layout           view.Layout
	continuous       bool
}

// setFullscreen fills the screen with the pages. A presentation shows one
// page at a time, as large as fits.
func (a *App) setFullscreen(on, presentation bool) {
	h := a.wnd.Hwnd()
	d := a.doc()
	if on == a.full.on {
		return
	}
	if on {
		a.full.style, _ = h.GetWindowLongPtr(co.GWLP_STYLE)
		if wp, err := h.GetWindowPlacement(); err == nil {
			a.full.placement = wp
		}
		a.full.on, a.full.presentation = true, presentation
		if presentation && d != nil && d.v != nil {
			a.full.fit, a.full.zoom, a.full.layout, a.full.continuous = d.v.Fit(), d.v.Zoom(), d.v.Layout(), d.v.Continuous()
			page := d.v.Current()
			d.v.SetLayout(view.Single)
			d.v.SetContinuous(false)
			d.v.SetFit(view.FitPage)
			d.v.GoTo(page, nil)
		}
		h.SetWindowLongPtr(co.GWLP_STYLE, a.full.style&^uintptr(co.WS_OVERLAPPEDWINDOW))
		var mi monitorInfo
		mi.size = uint32(40)
		mon, _, _ := procMonitorFromWindow.Call(uintptr(h), 2) // MONITOR_DEFAULTTONEAREST
		procGetMonitorInfoW.Call(mon, uintptr(ptr(&mi)))
		r := mi.monitor
		h.SetWindowPos(win.HWND(0), win.POINT{X: r.Left, Y: r.Top}, win.SIZE{Cx: r.Right - r.Left, Cy: r.Bottom - r.Top},
			co.SWP_NOZORDER|co.SWP_FRAMECHANGED|co.SWP_NOOWNERZORDER)
	} else {
		wasPresentation := a.full.presentation
		a.full.on, a.full.presentation = false, false
		if wasPresentation && d != nil && d.v != nil {
			page := d.v.Current()
			d.v.SetLayout(a.full.layout)
			d.v.SetContinuous(a.full.continuous)
			if a.full.fit == view.FitNone {
				d.v.SetZoom(a.full.zoom, 0, 0)
			} else {
				d.v.SetFit(a.full.fit)
			}
			d.v.GoTo(page, nil)
		}
		h.SetWindowLongPtr(co.GWLP_STYLE, a.full.style)
		a.full.placement.SetLength()
		h.SetWindowPlacement(&a.full.placement)
		h.SetWindowPos(win.HWND(0), win.POINT{}, win.SIZE{}, co.SWP_NOMOVE|co.SWP_NOSIZE|co.SWP_NOZORDER|co.SWP_FRAMECHANGED|co.SWP_NOOWNERZORDER)
	}
	a.layout()
	a.canvas.resized()
	a.update()
}

type monitorInfo struct {
	size          uint32
	monitor, work win.RECT
	flags         uint32
}

// ---- scrolling by itself ----

func (a *App) toggleAutoScroll() {
	if a.autoScroll != 0 {
		a.autoScroll = 0
		a.wnd.Hwnd().KillTimer(timerScroll)
		a.say("")
		return
	}
	a.autoScroll = 1
	a.wnd.Hwnd().SetTimer(timerScroll, 30)
	a.say("Scrolling by itself: + and - change the speed, Esc stops it")
}

func (a *App) autoScrollTick() {
	d := a.doc()
	if d == nil || d.v == nil || a.autoScroll == 0 {
		return
	}
	if !d.v.ScrollBy(0, a.autoScroll) {
		a.toggleAutoScroll()
		return
	}
	a.scrolled()
}

// checkFiles reads a file again when another program changed it, such as
// LaTeX making a new version.
func (a *App) checkFiles() {
	if !a.cfg.AutoReload {
		return
	}
	for _, d := range a.docs {
		if d.path == "" || d.doc == nil || d.loading || d.modified() {
			continue
		}
		info, err := os.Stat(d.path)
		if err != nil || info.ModTime().Equal(d.fileTime) && info.Size() == d.fileSize {
			continue
		}
		// A file that is being written is left alone until it is quiet.
		if time.Since(info.ModTime()) < 300*time.Millisecond {
			continue
		}
		a.reload(d, false)
	}
}
