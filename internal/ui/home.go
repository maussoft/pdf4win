//go:build windows

package ui

// The home page is what the window shows without a document: the files
// that are read most, to open with one click.

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mevdschee/pdf4win/internal/config"
	"github.com/rodrigocfd/windigo/win"
)

type homePage struct {
	a     *App
	files []config.Recent
	rows  []win.RECT
	open  win.RECT // the button that opens a file
	hover int      // the row under the mouse, -2 for the button, -1 for none
}

const homeRowH = 46

func (hp *homePage) paint(hdc uintptr, rc win.RECT) {
	a := hp.a
	width := min(rc.Right-px(48), px(720))
	left := (rc.Right - width) / 2
	y := px(40)

	old, _, _ := procSelectObject.Call(hdc, uiFont(120, 600))
	drawText(hdc, appName, win.RECT{Left: left, Top: y, Right: left + width, Bottom: y + px(44)}, dtSingleLine, colors.text)
	y += px(48)
	procSelectObject.Call(hdc, uiFont(0, 0))
	drawText(hdc, "Open a file, or drop one on this window.", win.RECT{Left: left, Top: y, Right: left + width, Bottom: y + px(22)}, dtSingleLine, colors.textDim)
	y += px(34)

	hp.open = win.RECT{Left: left, Top: y, Right: left + px(150), Bottom: y + px(34)}
	fill := colors.accent
	if hp.hover == -2 {
		fill = mix(colors.accent, 0x00FFFFFF, 0.15)
	}
	roundRect(hdc, hp.open, px(8), fill, 0xFFFFFFFF)
	drawIcon(hdc, "folder_open", hp.open.Left+px(12), hp.open.Top+px(7), int(px(20)), colors.accentText)
	drawText(hdc, "Open a file...", win.RECT{Left: hp.open.Left + px(40), Top: hp.open.Top, Right: hp.open.Right, Bottom: hp.open.Bottom}, dtVCenter|dtSingleLine, colors.accentText)
	y += px(58)

	room := int(rc.Bottom-y-px(40)) / int(px(homeRowH))
	hp.files = a.cfg.Frequent(max(0, min(room, 12)))
	hp.rows = hp.rows[:0]
	if len(hp.files) > 0 {
		procSelectObject.Call(hdc, uiFont(0, 600))
		drawText(hdc, "Read most", win.RECT{Left: left, Top: y, Right: left + width, Bottom: y + px(24)}, dtSingleLine, colors.text)
		y += px(30)
	}
	for i, f := range hp.files {
		r := win.RECT{Left: left - px(8), Top: y, Right: left + width + px(8), Bottom: y + px(homeRowH)}
		hp.rows = append(hp.rows, r)
		if i == hp.hover {
			roundRect(hdc, r, px(8), colors.hot, 0xFFFFFFFF)
		}
		icon := "document_pdf"
		if f.Pinned {
			icon = "star"
		}
		drawIcon(hdc, icon, left, y+px(11), int(px(24)), colors.textDim)
		procSelectObject.Call(hdc, uiFont(0, 0))
		where := fmt.Sprintf("page %d", f.Page+1)
		ww, _ := textSize(hdc, uiFont(0, 0), where)
		drawText(hdc, where, win.RECT{Left: r.Right - px(16) - ww, Top: y, Right: r.Right - px(16), Bottom: y + px(homeRowH)}, dtVCenter|dtSingleLine, colors.textDim)
		text := win.RECT{Left: left + px(38), Top: y + px(5), Right: r.Right - px(28) - ww, Bottom: y + px(24)}
		drawText(hdc, filepath.Base(f.Path), text, dtSingleLine|dtEndEllipsis, colors.text)
		text.Top, text.Bottom = y+px(24), y+px(42)
		drawText(hdc, filepath.Dir(f.Path), text, dtSingleLine|dtEndEllipsis, colors.textDim)
		y += px(homeRowH)
	}
	procSelectObject.Call(hdc, old)
}

func (hp *homePage) hit(pt win.POINT) int {
	if inRect(hp.open, pt) {
		return -2
	}
	for i, r := range hp.rows {
		if inRect(r, pt) {
			return i
		}
	}
	return -1
}

// move tells the page where the mouse is; it reports whether that is on
// something to click.
func (hp *homePage) move(pt win.POINT) bool {
	h := hp.hit(pt)
	if h != hp.hover {
		hp.hover = h
		hp.a.canvas.redraw()
	}
	return h != -1
}

func (hp *homePage) leave() {
	if hp.hover != -1 {
		hp.hover = -1
		hp.a.canvas.redraw()
	}
}

func (hp *homePage) click(pt win.POINT) {
	switch h := hp.hit(pt); {
	case h == -2:
		hp.a.openDialog()
	case h >= 0 && h < len(hp.files):
		hp.openFile(hp.files[h].Path)
	}
}

func (hp *homePage) openFile(path string) {
	a := hp.a
	if _, err := os.Stat(path); err != nil {
		a.cfg.Forget(path)
		a.canvas.redraw()
		a.say(filepath.Base(path) + " is not there any more")
		return
	}
	a.open(path)
}

// menu shows what can be done with a file of the list.
func (hp *homePage) menu(pt, at win.POINT) {
	h := hp.hit(pt)
	if h < 0 || h >= len(hp.files) {
		return
	}
	a := hp.a
	f := hp.files[h]
	m, _ := win.CreatePopupMenu()
	defer m.DestroyMenu()
	const open, pin, forget, folder = cmdLocal, cmdLocal + 1, cmdLocal + 2, cmdLocal + 3
	appendMenu(m, mfString, uintptr(open), "&Open")
	if f.Pinned {
		appendMenu(m, mfString, uintptr(pin), "Un&pin")
	} else {
		appendMenu(m, mfString, uintptr(pin), "&Pin to the top")
	}
	appendMenu(m, mfString, uintptr(forget), "&Remove from this list")
	appendMenu(m, mfSeparator, 0, "")
	appendMenu(m, mfString, uintptr(folder), "Show in &folder")
	switch a.popup(m, at) {
	case open:
		hp.openFile(f.Path)
	case pin:
		if r := a.cfg.Find(f.Path); r != nil {
			r.Pinned = !r.Pinned
		}
	case forget:
		a.cfg.Forget(f.Path)
	case folder:
		showInFolder(f.Path)
	}
	a.canvas.redraw()
}
