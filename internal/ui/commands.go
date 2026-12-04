//go:build windows

package ui

// Every thing the program can be told to do is a command in one table. The
// menus, the toolbar, the keyboard, the command palette and the command
// line all go through it, so that a command is described once: its name,
// its text, its keys and when it can be used.

import (
	"sort"
	"strings"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/win"
)

// Command IDs.
const (
	cmdOpen uint16 = 0x9000 + iota
	cmdClose
	cmdReopen
	cmdSave
	cmdSaveAs
	cmdShowInFolder
	cmdPrint
	cmdProperties
	cmdNewWindow
	cmdExit
	cmdCompress
	cmdFromPictures

	cmdUndo
	cmdRedo
	cmdCopy
	cmdSelectAll
	cmdFind
	cmdFindNext
	cmdFindPrev
	cmdMatchCase
	cmdWholeWord
	cmdDelete

	cmdToolSelect
	cmdToolHighlight
	cmdToolUnderline
	cmdToolStrikeOut
	cmdToolSquiggly
	cmdToolNote
	cmdToolText
	cmdToolInk
	cmdToolSquare
	cmdToolCircle
	cmdToolLine
	cmdToolStamp
	cmdToolSign
	cmdToolMeasure
	cmdToolZoom

	cmdSingle
	cmdFacing
	cmdBook
	cmdContinuous
	cmdRightToLeft
	cmdRotateLeft
	cmdRotateRight
	cmdPresentation
	cmdFullscreen
	cmdToolbar
	cmdSidebar
	cmdStatusBar
	cmdBookmarks
	cmdPages
	cmdComments
	cmdLayers
	cmdInvert
	cmdShowAnnots
	cmdThemeSystem
	cmdThemeLight
	cmdThemeDark
	cmdAutoScroll
	cmdBiggerText
	cmdSmallerText

	cmdNextPage
	cmdPrevPage
	cmdFirstPage
	cmdLastPage
	cmdGoToPage
	cmdBack
	cmdForward
	cmdScrollUp
	cmdScrollDown
	cmdScrollLeft
	cmdScrollRight
	cmdScreenUp
	cmdScreenDown
	cmdNextTab
	cmdPrevTab

	cmdZoomIn
	cmdZoomOut
	cmdFitPage
	cmdActualSize
	cmdFitWidth
	cmdZoomCustom

	cmdAddFavorite
	cmdRemoveFavorite

	cmdPalette
	cmdReadAloud
	cmdFindInFolder
	cmdSignatures
	cmdSettingsFile
	cmdReload
	cmdEscape

	cmdShortcuts
	cmdUpdate
	cmdNotices
	cmdAbout

	cmdMenu0
	cmdMenu1
	cmdMenu2
	cmdMenu3
	cmdMenu4
	cmdMenu5
	cmdMenu6

	cmdLast
)

// Ranges of IDs for menu items that are not in the table.
const (
	cmdRecent    uint16 = 0xA000 // a recent file
	cmdFavorite  uint16 = 0xA100 // a favourite
	cmdZoomLevel uint16 = 0xA200 // a fixed zoom
	cmdTab       uint16 = 0xA300 // an open document
	cmdStampKind uint16 = 0xA400 // a stamp
	cmdColor     uint16 = 0xA500 // a colour for the annotations
	cmdOption    uint16 = 0xA600 // a choice of a form field
	cmdLocal     uint16 = 0xA700 // an item of a context menu
)

// command is one entry of the table.
type command struct {
	id    uint16
	name  string // for the settings and the command line: "view.fit-width"
	title string // for the menus, with the access key: "Fit &width"
	keys  string // the keys that start it: "Ctrl+2", or more: "Ctrl+Plus, +"
	icon  string
	run   func(a *App)
	// can tells whether the command can be used now; nil is always.
	can func(a *App) bool
	// on tells whether a menu item or a button shows as checked.
	on func(a *App) bool
}

func hasDoc(a *App) bool { return a.doc() != nil && a.doc().doc != nil }

func isBook(a *App) bool { return hasDoc(a) && a.doc().doc.Kind() == engine.KindBook }
func isPDF(a *App) bool  { return hasDoc(a) && a.doc().doc.Kind() == engine.KindPDF }

// commandTable lists the commands. It is a function because the commands
// refer to methods that refer to the table.
func commandTable() []command {
	tool := func(id uint16, name, title, keys, icon string, t toolKind) command {
		return command{id, name, title, keys, icon, func(a *App) { a.setTool(t) }, isPDF,
			func(a *App) bool { return a.tool == t }}
	}
	layout := func(id uint16, name, title, keys string, l int) command {
		return command{id, name, title, keys, "", func(a *App) { a.setLayout(l) }, hasDoc,
			func(a *App) bool { return hasDoc(a) && int(a.doc().v.Layout()) == l }}
	}
	theme := func(id uint16, name, title, value string) command {
		return command{id, name, title, "", "", func(a *App) { a.setTheme(value) }, nil,
			func(a *App) bool { return a.cfg.Theme == value }}
	}
	panel := func(id uint16, name, title, keys, value string) command {
		return command{id, name, title, keys, "", func(a *App) { a.showPanel(value) }, nil,
			func(a *App) bool { return a.cfg.Sidebar && a.cfg.SidebarPanel == value }}
	}
	return []command{
		{cmdOpen, "file.open", "&Open...", "Ctrl+O", "folder_open", (*App).openDialog, nil, nil},
		{cmdClose, "file.close", "&Close", "Ctrl+W, Ctrl+F4", "", func(a *App) { a.closeTab(a.cur) }, func(a *App) bool { return a.doc() != nil }, nil},
		{cmdReopen, "file.reopen", "Reopen closed &tab", "Ctrl+Shift+T", "", (*App).reopenClosed, func(a *App) bool { return len(a.closed) > 0 }, nil},
		{cmdSave, "file.save", "&Save", "Ctrl+S", "save", func(a *App) { a.save(false) }, func(a *App) bool { return hasDoc(a) && a.doc().modified() }, nil},
		{cmdSaveAs, "file.save-as", "Save &as...", "Ctrl+Shift+S", "", func(a *App) { a.save(true) }, hasDoc, nil},
		{cmdCompress, "file.compress", "Co&mpress...", "", "", (*App).compressDialog, isPDF, nil},
		{cmdFromPictures, "file.new-from-pictures", "New PDF from p&ictures...", "", "", (*App).newFromPictures, nil, nil},
		{cmdShowInFolder, "file.show-in-folder", "Show in &folder", "", "", (*App).showInFolder, func(a *App) bool { return a.doc() != nil && a.doc().path != "" }, nil},
		{cmdPrint, "file.print", "&Print...", "Ctrl+P", "print", (*App).printDialog, hasDoc, nil},
		{cmdProperties, "file.properties", "P&roperties", "Ctrl+D", "info", (*App).showProperties, hasDoc, nil},
		{cmdNewWindow, "file.new-window", "New &window", "Ctrl+N", "window_new", (*App).newWindow, nil, nil},
		{cmdExit, "file.exit", "E&xit", "Ctrl+Q", "", func(a *App) { a.wnd.Hwnd().PostMessage(co.WM_CLOSE, 0, 0) }, nil, nil},

		{cmdUndo, "edit.undo", "&Undo", "Ctrl+Z", "arrow_undo", (*App).undo, func(a *App) bool { return hasDoc(a) && a.doc().canUndo() }, nil},
		{cmdRedo, "edit.redo", "&Redo", "Ctrl+Y", "arrow_redo", (*App).redo, func(a *App) bool { return hasDoc(a) && len(a.doc().redo) > 0 }, nil},
		{cmdCopy, "edit.copy", "&Copy", "Ctrl+C, Ctrl+Insert", "copy", (*App).copySelection, func(a *App) bool { return hasDoc(a) && a.doc().sel.active() }, nil},
		{cmdSelectAll, "edit.select-all", "Select &all", "Ctrl+A", "", (*App).selectAll, hasDoc, nil},
		{cmdFind, "edit.find", "&Find...", "Ctrl+F, /", "search", (*App).focusFind, hasDoc, nil},
		{cmdFindNext, "edit.find-next", "Find &next", "F3", "chevron_down", func(a *App) { a.findStep(1) }, hasDoc, nil},
		{cmdFindPrev, "edit.find-previous", "Find &previous", "Shift+F3", "chevron_up", func(a *App) { a.findStep(-1) }, hasDoc, nil},
		{cmdMatchCase, "edit.match-case", "&Match case", "", "text_case_title", func(a *App) { a.cfg.MatchCase = !a.cfg.MatchCase; a.findAgain() }, nil, func(a *App) bool { return a.cfg.MatchCase }},
		{cmdWholeWord, "edit.whole-word", "&Whole words", "", "", func(a *App) { a.cfg.WholeWord = !a.cfg.WholeWord; a.findAgain() }, nil, func(a *App) bool { return a.cfg.WholeWord }},
		{cmdDelete, "edit.delete", "&Delete", "Delete", "delete", (*App).deleteSelected, func(a *App) bool { return hasDoc(a) && a.doc().picked >= 0 }, nil},

		tool(cmdToolSelect, "tool.select", "&Select text", "", "cursor", toolSelect),
		tool(cmdToolHighlight, "tool.highlight", "&Highlight", "", "highlight", toolHighlight),
		tool(cmdToolUnderline, "tool.underline", "&Underline", "", "text_underline", toolUnderline),
		tool(cmdToolStrikeOut, "tool.strike-out", "Stri&ke out", "", "text_strikethrough", toolStrikeOut),
		tool(cmdToolSquiggly, "tool.squiggly", "S&quiggly line", "", "", toolSquiggly),
		tool(cmdToolNote, "tool.note", "Sticky &note", "", "note", toolNote),
		tool(cmdToolText, "tool.text", "&Text", "", "text_t", toolText),
		tool(cmdToolInk, "tool.draw", "&Draw", "", "ink_stroke", toolInk),
		tool(cmdToolSquare, "tool.rectangle", "&Rectangle", "", "square", toolSquare),
		tool(cmdToolCircle, "tool.ellipse", "&Ellipse", "", "circle", toolCircle),
		tool(cmdToolLine, "tool.line", "&Line", "", "line", toolLine),
		tool(cmdToolStamp, "tool.stamp", "Sta&mp", "", "approvals_app", toolStamp),
		tool(cmdToolSign, "tool.sign", "Si&gnature", "", "signature", toolSign),
		{cmdToolMeasure, "tool.measure", "M&easure", "", "ruler", func(a *App) { a.setTool(toolMeasure) }, hasDoc, func(a *App) bool { return a.tool == toolMeasure }},
		{cmdToolZoom, "tool.zoom", "&Zoom to an area", "", "", func(a *App) { a.setTool(toolZoom) }, hasDoc, func(a *App) bool { return a.tool == toolZoom }},

		layout(cmdSingle, "view.single-page", "&Single page", "Ctrl+6", 0),
		layout(cmdFacing, "view.facing", "&Facing", "Ctrl+7", 1),
		layout(cmdBook, "view.book", "&Book view", "Ctrl+8", 2),
		{cmdContinuous, "view.continuous", "Show pages &continuously", "", "", (*App).toggleContinuous, hasDoc, func(a *App) bool { return hasDoc(a) && a.doc().v.Continuous() }},
		{cmdRightToLeft, "view.right-to-left", "Right to &left", "", "", (*App).toggleRightToLeft, hasDoc, func(a *App) bool { return hasDoc(a) && a.doc().v.RightToLeft() }},
		{cmdRotateLeft, "view.rotate-left", "Rotate the view l&eft", "Ctrl+Shift+Minus", "arrow_rotate_counterclockwise", func(a *App) { a.rotate(-1) }, hasDoc, nil},
		{cmdRotateRight, "view.rotate-right", "Rotate the view &right", "Ctrl+Shift+Plus", "arrow_rotate_clockwise", func(a *App) { a.rotate(1) }, hasDoc, nil},
		{cmdPresentation, "view.presentation", "&Presentation", "F5, Ctrl+L", "slide_layout", func(a *App) { a.setFullscreen(!a.full.on, true) }, hasDoc, func(a *App) bool { return a.full.on && a.full.presentation }},
		{cmdFullscreen, "view.fullscreen", "F&ullscreen", "F11, Ctrl+Shift+L", "", func(a *App) { a.setFullscreen(!a.full.on, false) }, nil, func(a *App) bool { return a.full.on && !a.full.presentation }},
		{cmdToolbar, "view.toolbar", "&Toolbar", "F8", "", func(a *App) { a.cfg.Toolbar = !a.cfg.Toolbar; a.layout() }, nil, func(a *App) bool { return a.cfg.Toolbar }},
		{cmdSidebar, "view.sidebar", "Side &bar", "F12", "panel_left", func(a *App) { a.cfg.Sidebar = !a.cfg.Sidebar; a.layout() }, nil, func(a *App) bool { return a.cfg.Sidebar }},
		{cmdStatusBar, "view.status-bar", "Status b&ar", "", "", func(a *App) { a.cfg.StatusBar = !a.cfg.StatusBar; a.layout() }, nil, func(a *App) bool { return a.cfg.StatusBar }},
		panel(cmdPages, "view.pages", "&Pages", "", "pages"),
		panel(cmdBookmarks, "view.bookmarks", "Boo&kmarks", "", "bookmarks"),
		panel(cmdComments, "view.comments", "Co&mments", "", "comments"),
		panel(cmdLayers, "view.layers", "La&yers", "", "layers"),
		{cmdInvert, "view.invert-colors", "&Invert colors", "Ctrl+I", "", func(a *App) { a.cfg.InvertColors = !a.cfg.InvertColors; a.redraw() }, nil, func(a *App) bool { return a.cfg.InvertColors }},
		{cmdShowAnnots, "view.annotations", "Show a&nnotations", "", "eye", (*App).toggleAnnotations, isPDF, func(a *App) bool { return !a.hideAnnots }},
		theme(cmdThemeSystem, "view.theme-system", "&Same as Windows", "system"),
		theme(cmdThemeLight, "view.theme-light", "&Light", "light"),
		theme(cmdThemeDark, "view.theme-dark", "&Dark", "dark"),
		{cmdAutoScroll, "view.auto-scroll", "Scroll b&y itself", "Ctrl+Shift+H", "", (*App).toggleAutoScroll, hasDoc, func(a *App) bool { return a.autoScroll != 0 }},
		{cmdBiggerText, "view.bigger-text", "Bi&gger text", "", "", func(a *App) { a.bookFont(1) }, isBook, nil},
		{cmdSmallerText, "view.smaller-text", "S&maller text", "", "", func(a *App) { a.bookFont(-1) }, isBook, nil},

		{cmdNextPage, "go.next-page", "&Next page", "N, Ctrl+Down", "arrow_down", func(a *App) { a.stepPage(1) }, hasDoc, nil},
		{cmdPrevPage, "go.previous-page", "&Previous page", "P, Ctrl+Up", "arrow_up", func(a *App) { a.stepPage(-1) }, hasDoc, nil},
		{cmdFirstPage, "go.first-page", "&First page", "Home, Ctrl+Home", "", func(a *App) { a.goToPage(0, true) }, hasDoc, nil},
		{cmdLastPage, "go.last-page", "&Last page", "End, Ctrl+End", "", func(a *App) { a.goToPage(1<<30, true) }, hasDoc, nil},
		{cmdGoToPage, "go.page", "&Page...", "Ctrl+G, G", "", (*App).focusPage, hasDoc, nil},
		{cmdBack, "go.back", "&Back", "Alt+Left, Backspace", "arrow_left", (*App).goBack, func(a *App) bool { return hasDoc(a) && len(a.doc().back) > 0 }, nil},
		{cmdForward, "go.forward", "F&orward", "Alt+Right, Shift+Backspace", "arrow_right", (*App).goForward, func(a *App) bool { return hasDoc(a) && len(a.doc().fwd) > 0 }, nil},
		{cmdScrollUp, "scroll.up", "Scroll up", "Up, K", "", func(a *App) { a.scrollLines(0, -1) }, hasDoc, nil},
		{cmdScrollDown, "scroll.down", "Scroll down", "Down, J", "", func(a *App) { a.scrollLines(0, 1) }, hasDoc, nil},
		{cmdScrollLeft, "scroll.left", "Scroll left", "Left, H", "", func(a *App) { a.scrollLines(-1, 0) }, hasDoc, nil},
		{cmdScrollRight, "scroll.right", "Scroll right", "Right, L", "", func(a *App) { a.scrollLines(1, 0) }, hasDoc, nil},
		{cmdScreenUp, "scroll.screen-up", "Scroll a screen up", "PgUp, Shift+Space", "", func(a *App) { a.scrollScreen(-1) }, hasDoc, nil},
		{cmdScreenDown, "scroll.screen-down", "Scroll a screen down", "PgDn, Space", "", func(a *App) { a.scrollScreen(1) }, hasDoc, nil},
		{cmdNextTab, "go.next-tab", "Ne&xt tab", "Ctrl+Tab, Ctrl+PgDn", "", func(a *App) { a.stepTab(1) }, func(a *App) bool { return len(a.docs) > 1 }, nil},
		{cmdPrevTab, "go.previous-tab", "Pre&vious tab", "Ctrl+Shift+Tab, Ctrl+PgUp", "", func(a *App) { a.stepTab(-1) }, func(a *App) bool { return len(a.docs) > 1 }, nil},

		{cmdZoomIn, "zoom.in", "Zoom &in", "Ctrl+Plus, Plus, Ctrl+Add, Add", "zoom_in", func(a *App) { a.zoomStep(1) }, hasDoc, nil},
		{cmdZoomOut, "zoom.out", "Zoom &out", "Ctrl+Minus, Minus, Ctrl+Subtract, Subtract", "zoom_out", func(a *App) { a.zoomStep(-1) }, hasDoc, nil},
		{cmdFitPage, "zoom.fit-page", "Fit &page", "Ctrl+0", "page_fit", func(a *App) { a.setFit(1) }, hasDoc, func(a *App) bool { return hasDoc(a) && a.doc().v.Fit() == 1 }},
		{cmdActualSize, "zoom.actual-size", "&Actual size", "Ctrl+1", "", func(a *App) { a.setZoom(1) }, hasDoc, func(a *App) bool { return hasDoc(a) && a.doc().v.Fit() == 0 && a.doc().v.Zoom() == 1 }},
		{cmdFitWidth, "zoom.fit-width", "Fit &width", "Ctrl+2", "zoom_fit", func(a *App) { a.setFit(2) }, hasDoc, func(a *App) bool { return hasDoc(a) && a.doc().v.Fit() == 2 }},
		{cmdZoomCustom, "zoom.custom", "&Custom zoom...", "Ctrl+M", "", (*App).zoomDialog, hasDoc, nil},

		{cmdAddFavorite, "favorites.add", "&Add this page", "Ctrl+B", "star", (*App).addFavorite, func(a *App) bool { return hasDoc(a) && a.doc().path != "" }, nil},
		{cmdRemoveFavorite, "favorites.remove", "&Remove this page", "Ctrl+Shift+B", "", (*App).removeFavorite, func(a *App) bool { return a.favoriteHere() >= 0 }, nil},

		{cmdPalette, "tools.command-palette", "&Command palette...", "Ctrl+K", "", (*App).showPalette, nil, nil},
		{cmdReadAloud, "tools.read-aloud", "&Read aloud", "Ctrl+Shift+U", "speaker_2", (*App).toggleReadAloud, hasDoc, func(a *App) bool { return a.speaking() }},
		{cmdFindInFolder, "tools.find-in-folder", "&Find in a folder...", "Ctrl+Shift+F", "folder_search", (*App).findInFolder, nil, nil},
		{cmdSignatures, "tools.signatures", "&Signatures...", "", "lock_closed", (*App).showSignatures, isPDF, nil},
		{cmdSettingsFile, "tools.settings-file", "&Open the settings file", "", "settings", (*App).openSettingsFile, nil, nil},
		{cmdReload, "tools.reload", "Read the file a&gain", "R", "", func(a *App) { a.reload(a.doc(), true) }, func(a *App) bool { return hasDoc(a) && a.doc().path != "" }, nil},
		{cmdEscape, "tools.escape", "Leave", "Esc", "", (*App).escape, nil, nil},

		{cmdShortcuts, "help.keys", "&Keyboard shortcuts", "F1", "", (*App).showShortcuts, nil, nil},
		{cmdUpdate, "help.update", "Check for &updates...", "", "", (*App).checkForUpdates, nil, nil},
		{cmdNotices, "help.notices", "Third-party &notices", "", "", (*App).showNotices, nil, nil},
		{cmdAbout, "help.about", "&About " + appName, "", "", func(a *App) { showAbout(a) }, nil, nil},

		{cmdMenu0, "", "", "F10, Alt+F", "", func(a *App) { a.tb.ShowMenu(0) }, nil, nil},
		{cmdMenu1, "", "", "Alt+E", "", func(a *App) { a.tb.ShowMenu(1) }, nil, nil},
		{cmdMenu2, "", "", "Alt+V", "", func(a *App) { a.tb.ShowMenu(2) }, nil, nil},
		{cmdMenu3, "", "", "Alt+G", "", func(a *App) { a.tb.ShowMenu(3) }, nil, nil},
		{cmdMenu4, "", "", "Alt+Z", "", func(a *App) { a.tb.ShowMenu(4) }, nil, nil},
		{cmdMenu5, "", "", "Alt+T", "", func(a *App) { a.tb.ShowMenu(5) }, nil, nil},
		{cmdMenu6, "", "", "Alt+H", "", func(a *App) { a.tb.ShowMenu(6) }, nil, nil},
	}
}

// shortcut is a key with the modifier keys that go with it.
type shortcut struct {
	vk               co.VK
	ctrl, shift, alt bool
}

// keyNames gives the keys that are not a letter, a digit or F1 to F24.
var keyNames = map[string]co.VK{
	"plus": co.VK_OEM_PLUS, "minus": co.VK_OEM_MINUS, "add": co.VK_ADD, "subtract": co.VK_SUBTRACT,
	"left": co.VK_LEFT, "right": co.VK_RIGHT, "up": co.VK_UP, "down": co.VK_DOWN,
	"home": co.VK_HOME, "end": co.VK_END, "pgup": co.VK_PRIOR, "pgdn": co.VK_NEXT,
	"space": co.VK_SPACE, "tab": co.VK_TAB, "esc": co.VK_ESCAPE, "enter": co.VK_RETURN,
	"backspace": co.VK_BACK, "delete": co.VK_DELETE, "insert": co.VK_INSERT,
	"/": co.VK_OEM_2, ",": co.VK_OEM_COMMA, ".": co.VK_OEM_PERIOD, "[": co.VK_OEM_4, "]": co.VK_OEM_6,
}

// parseShortcut reads "Ctrl+Shift+S"; ok is false for what is not a key.
func parseShortcut(s string) (sc shortcut, ok bool) {
	parts := strings.Split(strings.TrimSpace(s), "+")
	if s = strings.TrimSpace(s); s == "+" || strings.HasSuffix(s, "++") {
		parts = append(parts[:len(parts)-2], "plus")
	}
	for i, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if i < len(parts)-1 {
			switch p {
			case "ctrl":
				sc.ctrl = true
			case "shift":
				sc.shift = true
			case "alt":
				sc.alt = true
			default:
				return sc, false
			}
			continue
		}
		switch {
		case len(p) == 1 && (p[0] >= 'a' && p[0] <= 'z' || p[0] >= '0' && p[0] <= '9'):
			sc.vk = co.VK(strings.ToUpper(p)[0])
		case len(p) >= 2 && p[0] == 'f' && strings.Trim(p[1:], "0123456789") == "":
			n := 0
			for _, c := range p[1:] {
				n = n*10 + int(c-'0')
			}
			if n < 1 || n > 24 {
				return sc, false
			}
			sc.vk = co.VK_F1 + co.VK(n-1)
		default:
			vk, found := keyNames[p]
			if !found {
				return sc, false
			}
			sc.vk = vk
		}
	}
	return sc, sc.vk != 0
}

// accelerator tells whether a shortcut works in the whole window. The
// others only work while the pages have the keyboard: a letter or an arrow
// has to stay usable in the boxes of the toolbar, and so do the keys that
// edit text there.
func (sc shortcut) accelerator() bool {
	function := sc.vk >= co.VK_F1 && sc.vk <= co.VK_F24
	if !sc.ctrl && !sc.alt {
		return function
	}
	if sc.ctrl && !sc.alt {
		switch sc.vk {
		case 'C', 'X', 'V', 'A', 'Z', 'Y', co.VK_INSERT, co.VK_LEFT, co.VK_RIGHT, co.VK_UP, co.VK_DOWN,
			co.VK_HOME, co.VK_END, co.VK_BACK, co.VK_DELETE:
			return false
		}
	}
	return true
}

// keymap is the keyboard as it is set up: the defaults of the table with
// the changes of the settings file.
type keymap struct {
	byID   map[uint16]*command
	byName map[string]*command
	keys   map[shortcut]uint16
	text   map[uint16]string // the first key of a command, for the menus
	list   []command
}

func newKeymap(custom map[string]string) *keymap {
	km := &keymap{byID: map[uint16]*command{}, byName: map[string]*command{}, keys: map[shortcut]uint16{}, text: map[uint16]string{}}
	km.list = commandTable()
	for i := range km.list {
		c := &km.list[i]
		km.byID[c.id] = c
		if c.name != "" {
			km.byName[c.name] = c
		}
	}
	// The keys of the settings first, so that they win from a default that
	// uses the same key.
	names := make([]string, 0, len(custom))
	for name := range custom {
		names = append(names, name)
	}
	sort.Strings(names)
	changed := map[uint16]bool{}
	for _, name := range names {
		c := km.byName[name]
		if c == nil {
			continue
		}
		changed[c.id] = true
		km.bind(c.id, custom[name])
	}
	for i := range km.list {
		if c := &km.list[i]; !changed[c.id] {
			km.bind(c.id, c.keys)
		}
	}
	return km
}

func (km *keymap) bind(id uint16, keys string) {
	for _, k := range strings.Split(keys, ",") {
		k = strings.TrimSpace(k)
		sc, ok := parseShortcut(k)
		if !ok {
			continue
		}
		if _, taken := km.keys[sc]; taken {
			continue
		}
		km.keys[sc] = id
		if km.text[id] == "" {
			km.text[id] = k
		}
	}
}

// accelerators makes the table of the keys that work in the whole window.
func (km *keymap) accelerators() win.HACCEL {
	var list []win.ACCEL
	for sc, id := range km.keys {
		if !sc.accelerator() {
			continue
		}
		flags := co.ACCELF_VIRTKEY
		if sc.ctrl {
			flags |= co.ACCELF_CONTROL
		}
		if sc.shift {
			flags |= co.ACCELF_SHIFT
		}
		if sc.alt {
			flags |= co.ACCELF_ALT
		}
		list = append(list, win.ACCEL{FVirt: flags, Key: sc.vk, Cmd: id})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Cmd < list[j].Cmd })
	h, _ := win.CreateAcceleratorTable(list...)
	return h
}

// menuText is the text of a command in a menu, with its key.
func (km *keymap) menuText(id uint16) string {
	c := km.byID[id]
	if c == nil {
		return ""
	}
	if k := km.text[id]; k != "" {
		return c.title + "\t" + k
	}
	return c.title
}

// tip is the text of a command for a tooltip.
func (km *keymap) tip(id uint16) string {
	c := km.byID[id]
	if c == nil {
		return ""
	}
	title := strings.TrimSuffix(stripAmp(c.title), "...")
	if k := km.text[id]; k != "" {
		return title + " (" + k + ")"
	}
	return title
}

// run starts a command, unless it cannot be used now.
func (a *App) run(id uint16) bool {
	c := a.keys.byID[id]
	if c == nil || c.run == nil {
		return false
	}
	if c.can != nil && !c.can(a) {
		return false
	}
	c.run(a)
	if a.wnd.Hwnd().IsWindow() {
		a.update()
	}
	return true
}

// runNamed starts a command by its name, for the command line.
func (a *App) runNamed(name string) bool {
	if c := a.keys.byName[name]; c != nil {
		return a.run(c.id)
	}
	return false
}

// key handles a key that was pressed over the pages; it reports whether a
// command took it.
func (a *App) key(vk co.VK) bool {
	sc := shortcut{vk: vk, ctrl: keyDown(co.VK_CONTROL), shift: keyDown(co.VK_SHIFT), alt: keyDown(co.VK_MENU)}
	if id, ok := a.keys.keys[sc]; ok {
		return a.run(id)
	}
	return false
}
