//go:build windows

package ui

// The menus. They are made from the command table when they open, so that
// every item shows whether it can be used now and whether it is on.

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mevdschee/pdf4win/internal/config"
	"github.com/rodrigocfd/windigo/win"
)

// menuItems adds items to a menu: a command by its ID, nil for a
// separator, or a submenu followed by its text.
func (a *App) menuItems(m win.HMENU, items ...any) {
	for i := 0; i < len(items); i++ {
		switch v := items[i].(type) {
		case nil:
			appendMenu(m, mfSeparator, 0, "")
		case uint16:
			c := a.keys.byID[v]
			if c == nil {
				continue
			}
			flags := uintptr(mfString)
			if c.can != nil && !c.can(a) {
				flags |= mfGrayed
			}
			if c.on != nil && c.on(a) {
				flags |= mfChecked
			}
			appendMenu(m, flags, uintptr(v), a.keys.menuText(v))
		case win.HMENU:
			i++
			appendMenu(m, mfPopup, uintptr(v), items[i].(string))
		}
	}
}

// submenu makes a menu of items, to hang in another.
func (a *App) submenu(items ...any) win.HMENU {
	m, _ := win.CreatePopupMenu()
	a.menuItems(m, items...)
	return m
}

// zoomLevels are the fixed zooms of the Zoom menu, in percent.
var zoomLevels = []float64{6400, 3200, 1600, 800, 400, 200, 150, 125, 100, 75, 50, 25, 12.5}

func (a *App) zoomMenu(m win.HMENU) {
	a.menuItems(m, cmdFitPage, cmdActualSize, cmdFitWidth, nil, cmdZoomIn, cmdZoomOut, cmdZoomCustom, nil)
	d := a.doc()
	for i, pct := range zoomLevels {
		flags := uintptr(mfString)
		if d == nil || d.v == nil {
			flags |= mfGrayed
		} else if d.v.Fit() == 0 && abs(d.v.Zoom()*100-pct) < 0.01 {
			flags |= mfChecked
		}
		appendMenu(m, flags, uintptr(cmdZoomLevel)+uintptr(i), formatZoom(pct/100))
	}
}

func (a *App) toolsMenu(m win.HMENU) {
	a.menuItems(m, cmdToolSelect, nil, cmdToolHighlight, cmdToolUnderline, cmdToolStrikeOut, cmdToolSquiggly, nil,
		cmdToolNote, cmdToolText, cmdToolInk, cmdToolSquare, cmdToolCircle, cmdToolLine, cmdToolStamp, cmdToolSign)
}

// menuBar shows the menu of a button of the menu row.
func (a *App) menuBar(index int, at win.POINT) {
	defer a.focusPages()
	m, _ := win.CreatePopupMenu()
	defer m.DestroyMenu() // destroys the submenus too
	switch index {
	case 0: // File
		a.menuItems(m, cmdOpen, cmdFromPictures, cmdClose, cmdReopen, nil, cmdSave, cmdSaveAs, cmdCompress, nil, cmdPrint, nil, cmdShowInFolder, cmdProperties)
		if len(a.cfg.Recent) > 0 {
			recent, _ := win.CreatePopupMenu()
			for i, r := range a.cfg.Recent {
				if i == 20 {
					break
				}
				appendMenu(recent, mfString, uintptr(cmdRecent)+uintptr(i), fmt.Sprintf("&%d %s", (i+1)%10, strings.ReplaceAll(shortPath(r.Path), "&", "&&")))
			}
			a.menuItems(m, nil, recent, "&Recent files")
		}
		a.menuItems(m, nil, cmdNewWindow, cmdExit)
	case 1: // Edit
		a.menuItems(m, cmdUndo, cmdRedo, nil, cmdCopy, cmdSelectAll, cmdDelete, nil, cmdFind, cmdFindNext, cmdFindPrev, cmdMatchCase, cmdWholeWord)
	case 2: // View
		side := a.submenu(cmdPages, cmdBookmarks, cmdComments, cmdLayers)
		theme := a.submenu(cmdThemeSystem, cmdThemeLight, cmdThemeDark)
		a.menuItems(m, cmdSingle, cmdFacing, cmdBook, nil, cmdContinuous, cmdRightToLeft, nil, cmdRotateLeft, cmdRotateRight, nil,
			cmdPresentation, cmdFullscreen, nil, cmdToolbar, cmdSidebar, side, "Show in the side bar", cmdStatusBar, nil,
			cmdInvert, cmdShowAnnots, theme, "T&heme", nil, cmdBiggerText, cmdSmallerText, cmdAutoScroll)
	case 3: // Go
		a.menuItems(m, cmdNextPage, cmdPrevPage, cmdFirstPage, cmdLastPage, cmdGoToPage, nil, cmdBack, cmdForward, nil,
			cmdNextTab, cmdPrevTab, nil, cmdAddFavorite, cmdRemoveFavorite)
		if len(a.cfg.Favorites) > 0 {
			appendMenu(m, mfSeparator, 0, "")
			for i, f := range a.cfg.Favorites {
				if i == 30 {
					break
				}
				name := f.Name
				if name == "" {
					name = fmt.Sprintf("page %d", f.Page+1)
				}
				appendMenu(m, mfString, uintptr(cmdFavorite)+uintptr(i), strings.ReplaceAll(filepath.Base(f.Path)+": "+name, "&", "&&"))
			}
		}
	case 4: // Zoom
		a.zoomMenu(m)
	case 5: // Tools
		annotate, _ := win.CreatePopupMenu()
		a.toolsMenu(annotate)
		a.menuItems(m, annotate, "&Annotate", cmdToolMeasure, cmdToolZoom, nil, cmdReadAloud, cmdFindInFolder, cmdSignatures, nil,
			cmdPalette, nil, cmdReload, cmdSettingsFile)
	case 6: // Help
		a.menuItems(m, cmdShortcuts, cmdUpdate, cmdNotices, nil, cmdAbout)
	}
	a.choose(a.popup(m, at))
}

// shortPath is a path that fits in a menu: the start and the end of it.
func shortPath(p string) string {
	if len(p) <= 60 {
		return p
	}
	return p[:20] + "..." + p[len(p)-37:]
}

// dropdown shows the menu of a menu button of the toolbar.
func (a *App) dropdown(id uint16, at win.POINT) {
	defer a.focusPages()
	m, _ := win.CreatePopupMenu()
	defer m.DestroyMenu()
	switch id {
	case dropZoom:
		a.zoomMenu(m)
	case dropMore:
		a.toolsMenu(m)
		a.menuItems(m, nil, cmdToolMeasure)
		a.colorMenu(m)
	}
	a.choose(a.popup(m, at))
}

// choose runs what was chosen in a menu.
func (a *App) choose(id uint16) {
	switch {
	case id == 0:
	case id >= cmdRecent && id < cmdRecent+100:
		if i := int(id - cmdRecent); i < len(a.cfg.Recent) {
			a.home.openFile(a.cfg.Recent[i].Path)
		}
	case id >= cmdFavorite && id < cmdFavorite+100:
		a.openFavorite(int(id - cmdFavorite))
	case id >= cmdZoomLevel && id < cmdZoomLevel+uint16(len(zoomLevels)):
		a.setZoom(zoomLevels[id-cmdZoomLevel] / 100)
		a.update()
	case id >= cmdColor && id < cmdColor+uint16(len(annotColors)):
		a.setColor(int(id - cmdColor))
	default:
		a.run(id)
	}
}

// ---- favourites ----

// favoriteHere is the favourite of the page that is shown, or -1.
func (a *App) favoriteHere() int {
	d := a.doc()
	if d == nil || d.v == nil || d.path == "" {
		return -1
	}
	page := d.v.Current()
	for i, f := range a.cfg.Favorites {
		if f.Page == page && samePath(f.Path, d.path) {
			return i
		}
	}
	return -1
}

func (a *App) addFavorite() {
	d := a.doc()
	if d == nil || d.v == nil || d.path == "" || a.favoriteHere() >= 0 {
		return
	}
	page := d.v.Current()
	name := "page " + d.label(page)
	if s, ok := a.prompt("Add a favorite", "Name:", name, false); ok {
		a.cfg.Favorites = append(a.cfg.Favorites, config.Place{Path: d.path, Page: page, Name: s})
		a.say("Added to the favorites")
	}
}

func (a *App) removeFavorite() {
	if i := a.favoriteHere(); i >= 0 {
		a.cfg.Favorites = append(a.cfg.Favorites[:i], a.cfg.Favorites[i+1:]...)
		a.say("Removed from the favorites")
	}
}

func (a *App) openFavorite(i int) {
	if i < 0 || i >= len(a.cfg.Favorites) {
		return
	}
	f := a.cfg.Favorites[i]
	d := a.open(f.Path)
	if d.doc != nil && d.v != nil {
		d.remember()
		d.v.GoTo(f.Page, nil)
		a.scrolled()
		return
	}
	// It is being read: go there when it is.
	a.opts.page = f.Page + 1
}
