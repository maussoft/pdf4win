//go:build windows

package ui

// A smaller copy of a PDF file, and a new PDF file made of pictures.

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/pictures"
	"github.com/mevdschee/pdf4win/internal/shrink"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/x/winsh"
)

type compressState struct {
	busy bool
	stop atomic.Bool
}

var compressLevels = []struct {
	name, value string
	level       shrink.Level
}{
	{"Good enough to print (220 dpi)", "print", shrink.Level{DPI: 220, Quality: 85}},
	{"Good enough for the screen (150 dpi)", "screen", shrink.Level{DPI: 150, Quality: 75}},
	{"As small as possible (96 dpi)", "small", shrink.Level{DPI: 96, Quality: 60}},
	{"Leave the pictures as they are", "none", shrink.Level{}},
}

// compressDialog asks how small, makes a copy and asks where to save it. The
// document that is open stays as it is.
func (a *App) compressDialog() {
	d := a.doc()
	if d == nil || d.doc == nil || d.doc.Kind() != engine.KindPDF {
		return
	}
	a.canvas.commitEditor()
	if a.compress.busy {
		a.say("A document is being compressed; Esc stops it")
		return
	}
	if d.building {
		a.say("The changes are still being made, try again in a moment")
		return
	}
	data, name, password := d.bytes(), d.name, d.password
	signed := len(d.doc.Signatures()) > 0
	h := 122
	if signed {
		h = 148
	}
	f := newForm(a, "Compress", 430, h)
	f.label("Pictures:", 16, 16, 90)
	var names []string
	at := 0
	for i, l := range compressLevels {
		names = append(names, l.name)
		if l.value == a.cfg.Compress {
			at = i
		}
	}
	box := ui.NewComboBox(f.wnd, ui.OptsComboBox().Position(ui.Dpi(110, 14)).Width(ui.DpiX(304)).
		CtrlStyle(co.CBS_DROPDOWNLIST).Texts(names...).Select(at))
	f.first = box.Hwnd
	f.label("The file is now "+fileSize(int64(len(data)))+". You save a copy, this one stays.", 16, 46, 400)
	if signed {
		f.label("The digital signature will not be valid in the copy.", 16, 70, 400)
	}
	ok := false
	f.buttons(238, h-42, func() bool {
		if i := box.SelectedIndex(); i >= 0 && i < len(compressLevels) {
			at = i
		}
		ok = true
		return true
	})
	f.wnd.ShowModal()
	a.focusPages()
	if !ok {
		return
	}
	a.cfg.Compress = compressLevels[at].value
	a.compress.busy = true
	a.compress.stop.Store(false)
	a.status = "Compressing " + name + "... Esc stops it"
	a.update()
	go func() {
		out, err := shrink.File(data, password, compressLevels[at].level, a.compress.stop.Load)
		a.post(func() {
			a.compress.busy = false
			switch {
			case errors.Is(err, shrink.ErrStopped):
				a.say("Stopped")
			case errors.Is(err, shrink.ErrNoGain):
				a.say("")
				a.wnd.Hwnd().MessageBox(name+" does not get smaller this way.", "Compress", co.MB_ICONINFORMATION)
			case err != nil:
				a.say("")
				a.wnd.Hwnd().MessageBox("Could not compress "+name+".\n\n"+sentence(err.Error()), "Compress", co.MB_ICONEXCLAMATION)
			default:
				a.say(fmt.Sprintf("Compressed from %s to %s", fileSize(int64(len(data))), fileSize(int64(len(out)))))
				a.saveCompressed(d, name, len(data), out)
			}
		})
	}()
}

func (a *App) saveCompressed(d *document, name string, was int, out []byte) {
	ret, _ := a.wnd.Hwnd().MessageBox(fmt.Sprintf("%s goes from %s to %s, which is %d%% smaller.\n\nSave the smaller copy?",
		name, fileSize(int64(was)), fileSize(int64(len(out))), 100-len(out)*100/was), "Compress", co.MB_OKCANCEL|co.MB_ICONQUESTION)
	if ret != co.ID_OK {
		return
	}
	a.saveCopy(d.path, strings.TrimSuffix(name, filepath.Ext(name))+" compressed.pdf", func() ([]byte, error) { return out, nil })
}

// defaultPaper is the paper that Windows is set to, A4 or Letter.
func defaultPaper() engine.Size {
	const localeIPaperSize, localeReturnNumber = 0x100A, 0x20000000
	var size uint32
	procGetLocaleInfoEx.Call(0, localeIPaperSize|localeReturnNumber, uintptr(unsafe.Pointer(&size)), 2)
	if size == 1 || size == 5 { // Letter, and Legal, which is as wide
		return pictures.Letter
	}
	return pictures.A4
}

// newFromPictures makes a PDF file of pictures, in a tab of its own. It is a
// file when the user saves it.
func (a *App) newFromPictures() {
	current := ""
	if d := a.doc(); d != nil {
		current = d.path
	}
	paths := openFileDialog(a.wnd.Hwnd(), current, []winsh.COMDLG_FILTERSPEC{{Name: "Pictures", Spec: pictureTypes}})
	if len(paths) == 0 {
		return
	}
	pictures.Sort(paths)
	paper := defaultPaper()
	name := "Pictures.pdf"
	if len(paths) == 1 {
		name = strings.TrimSuffix(filepath.Base(paths[0]), filepath.Ext(paths[0])) + ".pdf"
	}
	d := &document{name: name, loading: true, picked: -1}
	a.docs = append(a.docs, d)
	a.cur = len(a.docs) - 1
	a.shown()
	go func() {
		var list []engine.Picture
		var data []byte
		var doc engine.Document
		var err error
		for _, p := range paths {
			var b []byte
			var page engine.Picture
			if b, _, err = readFile(p); err == nil {
				page, err = pictures.ForPage(b, paper)
			}
			if err != nil {
				err = fmt.Errorf("%s cannot be used: %w", filepath.Base(p), err)
				break
			}
			list = append(list, page)
		}
		if err == nil {
			data, err = engine.FromPictures(list)
		}
		if err == nil {
			doc, err = engine.Load(data, name, "")
		}
		a.post(func() {
			a.loaded(d, data, time.Time{}, "", doc, err)
			if err == nil && a.isOpen(d) {
				d.saved = -1 // there is no file of it yet
				a.update()
			}
		})
	}()
}
