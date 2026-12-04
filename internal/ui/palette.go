//go:build windows

package ui

// The command palette: one box to type in and a list under it of all that
// can be done now, the open tabs and the files of before. Typing narrows
// the list; a first character chooses a part of it: ">" the commands, "@"
// the tabs and "#" the files.

import (
	"path/filepath"
	"strings"
	"unicode"

	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

type paletteItem struct {
	kind  byte // '>', '@' or '#'
	text  string
	right string // the keys of a command, the folder of a file
	run   func()
}

// commandGroups are the names of the parts of the command table, as the
// palette shows them before the commands.
var commandGroups = map[string]string{
	"file": "File", "edit": "Edit", "view": "View", "go": "Go", "zoom": "Zoom", "tool": "Tool",
	"favorites": "Favorites", "tools": "Tools", "help": "Help", "scroll": "Scroll",
}

// paletteItems lists what the palette offers.
func (a *App) paletteItems() []paletteItem {
	var items []paletteItem
	for i := range a.keys.list {
		c := &a.keys.list[i]
		if c.name == "" || c.title == "" || c.id == cmdPalette || c.id == cmdEscape {
			continue
		}
		if c.can != nil && !c.can(a) {
			continue
		}
		group, _, _ := strings.Cut(c.name, ".")
		title := strings.TrimSuffix(stripAmp(c.title), "...")
		id := c.id
		items = append(items, paletteItem{'>', commandGroups[group] + ": " + title, a.keys.text[id], func() { a.run(id) }})
	}
	for i, d := range a.docs {
		items = append(items, paletteItem{'@', "Tab: " + d.name, "", func() { a.selectTab(i) }})
	}
	for i, r := range a.cfg.Recent {
		if i >= 50 {
			break
		}
		path := r.Path
		items = append(items, paletteItem{'#', "Open: " + filepath.Base(path), shortPath(filepath.Dir(path)), func() { a.home.openFile(path) }})
	}
	return items
}

// matchPalette narrows the items to what was typed: every word must be in
// the text of an item. Items that begin with what was typed come first.
func matchPalette(items []paletteItem, query string) []paletteItem {
	query = strings.TrimSpace(query)
	kind := byte(0)
	if query != "" && strings.ContainsRune(">@#", rune(query[0])) {
		kind, query = query[0], strings.TrimSpace(query[1:])
	}
	words := strings.Fields(strings.ToLower(query))
	var first, rest []paletteItem
	for _, it := range items {
		if kind != 0 && it.kind != kind {
			continue
		}
		text := strings.ToLower(it.text)
		ok := true
		for _, w := range words {
			if !strings.Contains(text, w) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		_, name, _ := strings.Cut(text, ": ")
		if len(words) > 0 && strings.HasPrefix(name, words[0]) {
			first = append(first, it)
		} else {
			rest = append(rest, it)
		}
	}
	return append(first, rest...)
}

type commandPalette struct {
	a     *App
	wnd   *ui.Modal
	ctl   *ui.Control
	all   []paletteItem
	shown []paletteItem
	query []rune
	sel   int
	top   int // the first row in sight
	run   func()
}

const (
	paletteRow = 28
	paletteBox = 44
)

func (a *App) showPalette() {
	p := &commandPalette{a: a, all: a.paletteItems()}
	p.shown = p.all
	p.wnd = newModal(a.wnd, ui.OptsModal().Title("Command palette").Size(ui.Dpi(600, 420)))
	p.ctl = ui.NewControl(p.wnd, ui.OptsControl().
		ClassStyle(co.CS_DBLCLKS).
		Style(co.WS_CHILD|co.WS_VISIBLE|co.WS_TABSTOP).
		ExStyle(co.WS_EX_LEFT).
		Position(ui.Dpi(0, 0)).
		Size(ui.Dpi(600, 420)))
	on := p.ctl.On()
	on.WmEraseBkgnd(func(_ ui.WmEraseBkgnd) int { return 1 })
	on.WmPaint(p.paint)
	on.WmGetDlgCode(func(_ ui.WmGetDlgCode) co.DLGC { return co.DLGC_WANTALLKEYS | co.DLGC_WANTARROWS | co.DLGC_WANTCHARS })
	on.WmChar(func(c ui.WmChar) {
		switch r := c.CharCode(); {
		case r == 0x7F: // Ctrl+Backspace
			p.query = nil
		case r == '\b':
			if n := len(p.query); n > 0 {
				p.query = p.query[:n-1]
			}
		case unicode.IsPrint(r) && len(p.query) < 100:
			p.query = append(p.query, r)
		default:
			return
		}
		p.shown = matchPalette(p.all, string(p.query))
		p.sel, p.top = 0, 0
		invalidate(p.ctl.Hwnd())
	})
	on.WmKeyDown(func(k ui.WmKey) {
		rows := p.rows()
		switch k.VirtualKeyCode() {
		case co.VK_ESCAPE:
			closeModal(p.wnd)
			return
		case co.VK_RETURN:
			p.choose(p.sel)
			return
		case co.VK_UP:
			p.sel--
		case co.VK_DOWN:
			p.sel++
		case co.VK_PRIOR:
			p.sel -= rows
		case co.VK_NEXT:
			p.sel += rows
		case co.VK_HOME:
			if !keyDown(co.VK_CONTROL) {
				return
			}
			p.sel = 0
		case co.VK_END:
			if !keyDown(co.VK_CONTROL) {
				return
			}
			p.sel = len(p.shown) - 1
		default:
			return
		}
		p.reveal()
	})
	on.Wm(wmMouseWheel, func(m ui.Wm) uintptr {
		if int16(uint32(m.WParam)>>16) > 0 {
			p.top -= 3
		} else {
			p.top += 3
		}
		p.top = max(0, min(p.top, len(p.shown)-p.rows()))
		invalidate(p.ctl.Hwnd())
		return 0
	})
	on.WmLButtonDown(func(m ui.WmMouse) {
		if i := p.rowAt(m.Pos()); i >= 0 {
			p.choose(i)
		}
	})
	on.WmMouseMove(func(m ui.WmMouse) {
		if i := p.rowAt(m.Pos()); i >= 0 && i != p.sel {
			p.sel = i
			invalidate(p.ctl.Hwnd())
		}
	})
	p.wnd.On().WmCreate(func(_ ui.WmCreate) int {
		p.ctl.Hwnd().SetFocus()
		return 0
	})
	p.wnd.On().WmSetFocus(func(_ ui.WmSetFocus) { p.ctl.Hwnd().SetFocus() })
	p.wnd.ShowModal()
	if p.run != nil {
		p.run()
		if a.wnd.Hwnd().IsWindow() {
			a.update()
		}
	}
}

// rows is how many rows of the list fit in the window.
func (p *commandPalette) rows() int {
	rc, _ := p.ctl.Hwnd().GetClientRect()
	return max(1, int(rc.Bottom-px(paletteBox))/int(px(paletteRow)))
}

func (p *commandPalette) rowAt(pt win.POINT) int {
	if pt.Y < px(paletteBox) {
		return -1
	}
	i := p.top + int(pt.Y-px(paletteBox))/int(px(paletteRow))
	if i >= len(p.shown) {
		return -1
	}
	return i
}

// reveal keeps the selected row in the list and in sight.
func (p *commandPalette) reveal() {
	p.sel = max(0, min(p.sel, len(p.shown)-1))
	rows := p.rows()
	if p.sel < p.top {
		p.top = p.sel
	}
	if p.sel >= p.top+rows {
		p.top = p.sel - rows + 1
	}
	invalidate(p.ctl.Hwnd())
}

// choose closes the palette and then does what a row says: a command may
// show a dialog of its own.
func (p *commandPalette) choose(i int) {
	if i < 0 || i >= len(p.shown) {
		return
	}
	p.run = p.shown[i].run
	closeModal(p.wnd)
}

func (p *commandPalette) paint() {
	h := p.ctl.Hwnd()
	var ps win.PAINTSTRUCT
	hdcW, err := h.BeginPaint(&ps)
	if err != nil {
		return
	}
	defer h.EndPaint(&ps)
	rc, _ := h.GetClientRect()
	buf := newBuffer(uintptr(hdcW), rc.Right, rc.Bottom)
	hdc := buf.hdc
	fillRect(hdc, &rc, colors.dialog)
	old, _, _ := procSelectObject.Call(hdc, uiFont(1, 0))
	pad := px(12)

	// The box to type in, with a line for the caret.
	box := win.RECT{Left: pad, Top: px(8), Right: rc.Right - pad, Bottom: px(paletteBox) - px(6)}
	roundRect(hdc, box, px(4), colors.field, colors.accent)
	text := string(p.query)
	inner := win.RECT{Left: box.Left + px(8), Top: box.Top, Right: box.Right - px(8), Bottom: box.Bottom}
	if text == "" {
		drawText(hdc, "Type a command, a tab or a file   (> commands, @ tabs, # files)", inner, dtSingleLine|dtVCenter|dtEndEllipsis, colors.textDim)
	} else {
		drawText(hdc, text, inner, dtSingleLine|dtVCenter, colors.text)
	}
	x := inner.Left + textWidth(hdc, text)
	line(hdc, x, box.Top+px(6), x, box.Bottom-px(6), colors.text)

	procSelectObject.Call(hdc, uiFont(0, 0))
	y := px(paletteBox)
	for i := p.top; i < len(p.shown) && y < rc.Bottom; i++ {
		it := &p.shown[i]
		row := win.RECT{Left: pad / 2, Top: y, Right: rc.Right - pad/2, Bottom: y + px(paletteRow)}
		if i == p.sel {
			roundRect(hdc, row, px(4), colors.checked, colors.checkedLine)
		}
		right := row.Right - px(8)
		if it.right != "" {
			w := textWidth(hdc, it.right)
			drawText(hdc, it.right, win.RECT{Left: right - w, Top: row.Top, Right: right, Bottom: row.Bottom}, dtSingleLine|dtVCenter, colors.textDim)
			right -= w + px(12)
		}
		drawText(hdc, it.text, win.RECT{Left: row.Left + px(8), Top: row.Top, Right: right, Bottom: row.Bottom}, dtSingleLine|dtVCenter|dtEndEllipsis, colors.text)
		y += px(paletteRow)
	}
	if len(p.shown) == 0 {
		drawText(hdc, "Nothing is called that", win.RECT{Left: pad + px(8), Top: y, Right: rc.Right, Bottom: y + px(paletteRow)}, dtSingleLine|dtVCenter, colors.textDim)
	}
	procSelectObject.Call(hdc, old)
	buf.blit(uintptr(hdcW), 0, 0)
}
