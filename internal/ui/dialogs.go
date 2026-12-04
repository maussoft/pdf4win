//go:build windows

package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mevdschee/pdf4win/internal/notices"
	"github.com/mevdschee/pdf4win/internal/update"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

// ---- a small form builder for the dialogs ----

type form struct {
	wnd     *ui.Modal
	first   func() win.HWND // the control that takes the keyboard when the dialog opens
	created []func()        // work for when the controls are there
}

func newForm(a *App, title string, w, h int) *form {
	f := &form{wnd: newModal(a.wnd, ui.OptsModal().Title(title).Size(ui.Dpi(w, h)))}
	// A window runs only the handler of a message that was set last, so
	// the dialogs add their work here and do not set one of their own.
	f.wnd.On().WmCreate(func(_ ui.WmCreate) int {
		// The dialogs use the font of the rest of the window.
		for _, c := range f.wnd.Hwnd().EnumChildWindows() {
			c.SendMessage(co.WM_SETFONT, win.WPARAM(uiFont(0, 0)), 1)
		}
		for _, fn := range f.created {
			fn()
		}
		return 0
	})
	// Windigo gives the keyboard to the control that was made first,
	// which is a label as often as not.
	f.wnd.On().WmSetFocus(func(_ ui.WmSetFocus) {
		if f.first != nil {
			f.first().SetFocus()
		}
	})
	return f
}

func (f *form) label(text string, x, y, w int) *ui.Static {
	return ui.NewStatic(f.wnd, ui.OptsStatic().Text(text).Position(ui.Dpi(x, y+3)).Size(ui.Dpi(w, 20)).CtrlStyle(co.SS_LEFT|co.SS_NOPREFIX))
}

// edit adds a box to type in; the first one of a dialog takes the
// keyboard, with its text selected.
func (f *form) edit(text string, x, y, w int, style co.ES) *ui.Edit {
	e := ui.NewEdit(f.wnd, ui.OptsEdit().Text(text).Position(ui.Dpi(x, y)).Width(ui.DpiX(w)).CtrlStyle(co.ES_AUTOHSCROLL|style))
	if f.first == nil {
		f.first = e.Hwnd
		f.created = append(f.created, func() { e.Hwnd().SendMessage(co.WM(emSetSel), 0, ^win.LPARAM(0)) })
	}
	return e
}

// buttons adds OK and Cancel; ok reports whether the dialog can close.
func (f *form) buttons(x, y int, ok func() bool) {
	ui.NewButton(f.wnd, ui.OptsButton().Text("OK").Position(ui.Dpi(x, y)).Width(ui.DpiX(84)).
		CtrlStyle(co.BS_DEFPUSHBUTTON|co.BS_PUSHBUTTON).CtrlId(uint16(co.ID_OK)))
	ui.NewButton(f.wnd, ui.OptsButton().Text("Cancel").Position(ui.Dpi(x+92, y)).Width(ui.DpiX(84)).CtrlId(uint16(co.ID_CANCEL)))
	f.wnd.On().WmCommandAccelMenu(uint16(co.ID_OK), func() {
		if ok() {
			closeModal(f.wnd)
		}
	})
	f.wnd.On().WmCommandAccelMenu(uint16(co.ID_CANCEL), func() { closeModal(f.wnd) })
}

// closeButton adds a single Close button.
func (f *form) closeButton(x, y int) {
	ui.NewButton(f.wnd, ui.OptsButton().Text("Close").Position(ui.Dpi(x, y)).Width(ui.DpiX(84)).
		CtrlStyle(co.BS_DEFPUSHBUTTON|co.BS_PUSHBUTTON).CtrlId(uint16(co.ID_OK)))
	f.wnd.On().WmCommandAccelMenu(uint16(co.ID_OK), func() { closeModal(f.wnd) })
	f.wnd.On().WmCommandAccelMenu(uint16(co.ID_CANCEL), func() { closeModal(f.wnd) })
}

// prompt asks for one line of text.
func (a *App) prompt(title, label, initial string, password bool) (string, bool) {
	f := newForm(a, title, 400, 126)
	f.label(label, 14, 14, 370)
	style := co.ES(0)
	if password {
		style = co.ES_PASSWORD
	}
	edit := f.edit(initial, 14, 40, 370, style)
	result, done := "", false
	f.buttons(208, 80, func() bool {
		result, done = windowText(edit.Hwnd()), true
		return true
	})
	f.wnd.ShowModal()
	a.focusPages()
	return result, done
}

// askPassword asks for the password of an encrypted file.
func (a *App) askPassword(name string, again bool) (string, bool) {
	label := name + " is protected. Enter its password:"
	if again {
		label = "That password is not correct. Try again:"
	}
	return a.prompt("Password", label, "", true)
}

// goToDialog asks for a page; it is used when the toolbar is not shown.
func (a *App) goToDialog() {
	d := a.doc()
	if d == nil || d.doc == nil {
		return
	}
	label := fmt.Sprintf("Page (1 to %d):", d.doc.NumPages())
	if s, ok := a.prompt("Go to page", label, d.label(d.v.Current()), false); ok {
		if page, ok := d.pageOf(s); ok {
			a.goToPage(page, true)
		} else {
			beep()
		}
	}
}

func (a *App) findDialog() {
	d := a.doc()
	if d == nil {
		return
	}
	if s, ok := a.prompt("Find", "Find:", d.find.needle, false); ok {
		setWindowText(a.tb.Edit(editFind), s)
		a.findText(s, 1)
	}
}

func (a *App) zoomDialog() {
	d := a.doc()
	if d == nil || d.v == nil {
		return
	}
	if s, ok := a.prompt("Zoom", "Zoom in percent (10 to 6400):", strings.TrimSuffix(formatZoom(d.v.Zoom()), "%"), false); ok {
		pct, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(strings.ReplaceAll(s, ",", "."), "%")), 64)
		if err != nil || pct <= 0 {
			beep()
			return
		}
		a.setZoom(pct / 100)
	}
}

// textDialog shows a text to read, with a Close button.
func (a *App) textDialog(title, text string, w, h int, mono bool) {
	f := newForm(a, title, w, h)
	edit := ui.NewEdit(f.wnd, ui.OptsEdit().Text(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")).
		Position(ui.Dpi(12, 12)).Width(ui.DpiX(w-24)).Height(ui.DpiY(h-64)).
		CtrlStyle(co.ES_MULTILINE|co.ES_READONLY|co.ES_AUTOVSCROLL).
		WndStyle(co.WS_CHILD|co.WS_VISIBLE|co.WS_VSCROLL|co.WS_TABSTOP|co.WS_GROUP))
	f.closeButton(w-96, h-40)
	f.wnd.On().Wm(co.WM_SHOWWINDOW, func(p ui.Wm) uintptr {
		// Nothing selected, and from the top.
		edit.Hwnd().SendMessage(co.WM(emSetSel), 0, 0)
		themeDialog(f.wnd.Hwnd())
		return f.wnd.Hwnd().DefWindowProc(p.Msg, p.WParam, p.LParam)
	})
	_ = mono
	f.wnd.ShowModal()
	a.focusPages()
}

// showProperties shows what the document says about itself.
func (a *App) showProperties() {
	d := a.doc()
	if d == nil || d.doc == nil {
		return
	}
	m := d.doc.Meta()
	var rows [][2]string
	add := func(name, value string) {
		if strings.TrimSpace(value) != "" {
			rows = append(rows, [2]string{name, strings.Join(strings.Fields(value), " ")})
		}
	}
	date := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Local().Format("2 January 2006, 15:04")
	}
	add("File:", d.name)
	if d.path != "" {
		add("Folder:", filepath.Dir(d.path))
	}
	add("Title:", m.Title)
	add("Author:", m.Author)
	add("Subject:", m.Subject)
	add("Keywords:", m.Keywords)
	add("Created:", date(m.Created))
	add("Modified:", date(m.Modified))
	add("Made with:", m.Creator)
	add("PDF producer:", m.Producer)
	add("Kind:", d.doc.Kind().String())
	add("Size:", fileSize(int64(len(d.data))))
	add("Pages:", strconv.Itoa(d.doc.NumPages()))
	if s := d.doc.PageSize(d.v.Current()); s.W > 0 {
		add("Page size:", d.sizeText(s))
	}
	if d.password != "" {
		add("Protected:", "Yes, with a password")
	}
	if n := len(d.fields); n > 0 {
		add("Form fields:", strconv.Itoa(n))
	}
	if n := len(d.doc.Signatures()); n > 0 {
		add("Signatures:", strconv.Itoa(n))
	}
	if n := len(d.doc.Errors()); n > 0 {
		add("Damaged:", fmt.Sprintf("%d problems were found while reading", n))
	}
	h := 60 + 24*len(rows)
	f := newForm(a, "Properties", 520, h+14)
	for i, r := range rows {
		f.label(r[0], 16, 12+24*i, 100)
		ui.NewStatic(f.wnd, ui.OptsStatic().Text(r[1]).Position(ui.Dpi(124, 15+24*i)).Size(ui.Dpi(380, 20)).
			CtrlStyle(co.SS_LEFT|co.SS_NOPREFIX|co.SS_PATHELLIPSIS))
	}
	f.closeButton(420, h-30)
	f.wnd.ShowModal()
	a.focusPages()
}

func fileSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// showShortcuts lists the commands with their keys, as they are set up.
func (a *App) showShortcuts() {
	keys := map[uint16][]string{}
	for sc, id := range a.keys.keys {
		keys[id] = append(keys[id], sc.String())
	}
	var sb strings.Builder
	group := ""
	for _, c := range a.keys.list {
		if c.name == "" || len(keys[c.id]) == 0 {
			continue
		}
		if g := strings.SplitN(c.name, ".", 2)[0]; g != group {
			if group != "" {
				sb.WriteString("\n")
			}
			group = g
			sb.WriteString(strings.ToUpper(g[:1]) + g[1:] + "\n")
		}
		k := keys[c.id]
		sort.Slice(k, func(i, j int) bool { return len(k[i]) > len(k[j]) || len(k[i]) == len(k[j]) && k[i] < k[j] })
		sb.WriteString("    " + strings.TrimSuffix(stripAmp(c.title), "...") + ":  " + strings.Join(k, ", ") + "\n")
	}
	sb.WriteString("\nMouse\n    Ctrl + wheel:  zoom\n    Shift + wheel:  scroll sideways\n    Drag on text:  select\n    Drag elsewhere:  move the page\n    Double click:  select a word\n")
	sb.WriteString("\nThe keys can be changed in the settings file (Tools menu), under \"shortcuts\": the name of a command with its keys, such as \"zoom.in\": \"Ctrl+I\".\n")
	a.textDialog("Keyboard shortcuts", sb.String(), 520, 520, false)
}

// String writes a shortcut as the menus show it.
func (sc shortcut) String() string {
	var parts []string
	if sc.ctrl {
		parts = append(parts, "Ctrl")
	}
	if sc.alt {
		parts = append(parts, "Alt")
	}
	if sc.shift {
		parts = append(parts, "Shift")
	}
	name := ""
	switch {
	case sc.vk >= 'A' && sc.vk <= 'Z' || sc.vk >= '0' && sc.vk <= '9':
		name = string(rune(sc.vk))
	case sc.vk >= co.VK_F1 && sc.vk <= co.VK_F24:
		name = "F" + strconv.Itoa(int(sc.vk-co.VK_F1)+1)
	default:
		for n, vk := range keyNames {
			if vk == sc.vk && (name == "" || n < name) {
				name = n
			}
		}
		if len(name) > 1 {
			name = strings.ToUpper(name[:1]) + name[1:]
		}
		switch name {
		case "Pgup":
			name = "PgUp"
		case "Pgdn":
			name = "PgDn"
		case "Add":
			name = "Num +"
		case "Subtract":
			name = "Num -"
		}
	}
	return strings.Join(append(parts, name), "+")
}

// showNotices shows the licences of the libraries that pdf4win is made
// with.
func (a *App) showNotices() {
	a.textDialog("Third-party notices", notices.Text, 640, 520, true)
}

// ---- About and updates ----

func showAbout(a *App) {
	wnd := newModal(a.wnd, ui.OptsModal().Title("About "+appName).Size(ui.Dpi(460, 212)))
	x, w := 124, 320
	text := func(t string, y, h int) *ui.Static {
		return ui.NewStatic(wnd, ui.OptsStatic().Text(t).Position(ui.Dpi(x, y)).Size(ui.Dpi(w, h)).
			CtrlStyle(co.SS_LEFT|co.SS_NOPREFIX))
	}
	ver := "Version " + a.version
	if !update.IsRelease(a.version) {
		ver = "Development build (" + a.version + ")"
	}
	title := text(appName, 20, 34)
	text(ver, 58, 20)
	text("A PDF reader for Windows, in pure Go.", 86, 20)
	text(fmt.Sprintf("© %d %s", max(time.Now().Year(), 2026), author), 114, 20)
	text("Released under the MIT License. It is made with libraries of others: see Help, Third-party notices.", 136, 36)

	wnd.On().WmCommandAccelMenu(uint16(co.ID_OK), func() { closeModal(wnd) })
	wnd.On().WmCommandAccelMenu(uint16(co.ID_CANCEL), func() { closeModal(wnd) })

	normal := uiFont(0, 0)
	titleFont := uiFont(100, 600)
	iconSize := ui.DpiX(72)
	hInst, _ := a.wnd.Hwnd().HInstance()
	icon, _, _ := procLoadImageW.Call(uintptr(hInst), iconId, 1, uintptr(iconSize), uintptr(iconSize), 0)

	wnd.On().WmCreate(func(_ ui.WmCreate) int {
		for _, c := range wnd.Hwnd().EnumChildWindows() {
			c.SendMessage(co.WM_SETFONT, win.WPARAM(normal), 1)
		}
		title.Hwnd().SendMessage(co.WM_SETFONT, win.WPARAM(titleFont), 1)
		return 0
	})
	var linkRect win.RECT
	wnd.On().WmPaint(func() {
		var ps win.PAINTSTRUCT
		hdcW, err := wnd.Hwnd().BeginPaint(&ps)
		if err != nil {
			return
		}
		defer wnd.Hwnd().EndPaint(&ps)
		hdc := uintptr(hdcW)
		if icon != 0 {
			procDrawIconEx.Call(hdc, uintptr(ui.DpiX(26)), uintptr(ui.DpiY(24)), icon, uintptr(iconSize), uintptr(iconSize), 0, 0, 3)
		}
		old, _, _ := procSelectObject.Call(hdc, normal)
		left, top := int32(ui.DpiX(x)), int32(ui.DpiY(180))
		linkRect = win.RECT{Left: left, Top: top, Right: left + textWidth(hdc, repoURL), Bottom: top + int32(ui.DpiY(20))}
		drawText(hdc, repoURL, linkRect, dtSingleLine, colors.accent)
		procSelectObject.Call(hdc, old)
	})
	wnd.On().WmSetCursor(func(p ui.WmSetCursor) bool {
		if p.Hwnd() != wnd.Hwnd() || p.Raw.LParam.LoWord() != 1 {
			return wnd.Hwnd().DefWindowProc(co.WM_SETCURSOR, p.Raw.WParam, p.Raw.LParam) != 0
		}
		pt, err := win.GetCursorPos()
		if err == nil {
			wnd.Hwnd().ScreenToClientPt(&pt)
		}
		if err == nil && inRect(linkRect, pt) {
			procSetCursor.Call(loadCursor(idcHand))
		} else {
			procSetCursor.Call(loadCursor(idcArrow))
		}
		return true
	})
	wnd.On().WmLButtonUp(func(p ui.WmMouse) {
		if inRect(linkRect, p.Pos()) {
			shellOpen(wnd.Hwnd(), repoURL)
		}
	})
	wnd.ShowModal()
	if icon != 0 {
		procDestroyIcon.Call(icon)
	}
	a.focusPages()
}

// installed reports whether this is the copy the MSI installed, in
// %LOCALAPPDATA%\Programs\pdf4win, and not the portable exe. A portable copy
// cannot update itself: the MSI would install a second copy next to it.
func installed() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "pdf4win")
	return strings.EqualFold(filepath.Clean(filepath.Dir(exe)), filepath.Clean(dir))
}

func (a *App) checkForUpdates() {
	h := a.wnd.Hwnd()
	if !update.IsRelease(a.version) {
		h.MessageBox("This is a development build ("+a.version+"). Updates are only for installed releases.", appName, co.MB_ICONINFORMATION)
		return
	}
	restore := waitCursor()
	r, ok, err := update.Latest(context.Background(), a.version)
	restore()
	switch {
	case err != nil:
		h.MessageBox("Could not check for updates.\n\n"+err.Error(), appName, co.MB_ICONEXCLAMATION)
		return
	case !ok || !update.Newer(r.Version, a.version):
		h.MessageBox(appName+" is up to date. You have the latest version ("+a.version+").", appName, co.MB_ICONINFORMATION)
		return
	case !installed():
		ret, _ := h.MessageBox(fmt.Sprintf("%s %s is available (you have %s).\n\nThis copy is not installed, so it cannot update itself. Open the download page?",
			appName, r.Version, a.version), appName, co.MB_YESNO|co.MB_ICONINFORMATION)
		if ret == co.ID_YES {
			shellOpen(h, repoURL+"/releases/latest")
		}
		return
	}
	ret, _ := h.MessageBox(fmt.Sprintf("%s %s is available (you have %s).\n\nDownload and install it now? %s closes during the installation.",
		appName, r.Version, a.version, appName), appName, co.MB_YESNO|co.MB_ICONINFORMATION)
	if ret != co.ID_YES || !a.confirmCloseAll() {
		return
	}
	restore = waitCursor()
	path, err := update.Download(context.Background(), r, os.TempDir(), nil)
	restore()
	if err == nil {
		log := filepath.Join(os.TempDir(), "pdf4win-update.log")
		err = exec.Command("msiexec", "/i", path, "/l*v", log).Start()
	}
	if err != nil {
		h.MessageBox("Could not install the update.\n\n"+err.Error(), appName, co.MB_ICONEXCLAMATION)
		return
	}
	for _, d := range a.docs {
		d.saved = len(d.changes) // asked above
	}
	h.PostMessage(co.WM_CLOSE, 0, 0)
}
