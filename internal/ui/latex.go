//go:build windows

package ui

// Working with LaTeX. TeX can write a SyncTeX file next to the PDF that
// tells which line of the source made which place on a page. With it an
// editor shows the place of a line in the window (forward search: pdf4win
// -forward-search main.tex 120 paper.pdf) and a double click on a page
// opens the line in the editor (inverse search). The command that starts
// the editor is the setting inverseSearch, with %f for the file and %l for
// the line, such as: "C:\Program Files\Editor\editor.exe" "%f" -line %l
//
// The places of a SyncTeX file count from the top left of the paper, as
// the places of the pages here do, unless a PDF is cut or turned afterwards.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/synctex"
	"golang.org/x/sys/windows"
)

// texState is the SyncTeX file of a document.
type texState struct {
	index *synctex.Index
	path  string
	time  time.Time // of the file when it was read: TeX writes it again with every run
}

// flashState is a place that is shown for a moment, after a jump to it.
type flashState struct {
	on   bool
	page int
	rect engine.Rect
}

// synctex returns the SyncTeX file of a document, read when it is needed
// and again when TeX wrote a new one.
func (a *App) synctex(d *document) *synctex.Index {
	if d == nil || d.path == "" || d.doc == nil || d.doc.Kind() != engine.KindPDF {
		return nil
	}
	path := synctex.Find(d.path)
	if path == "" {
		d.tex = texState{}
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if d.tex.index != nil && d.tex.path == path && d.tex.time.Equal(info.ModTime()) {
		return d.tex.index
	}
	restore := waitCursor()
	ix, err := synctex.Open(path)
	restore()
	if err != nil {
		d.tex = texState{}
		return nil
	}
	d.tex = texState{ix, path, info.ModTime()}
	return ix
}

// forwardSearch shows what a line of a source file became.
func (a *App) forwardSearch(d *document, source string, line int) {
	if d == nil || d.v == nil {
		return
	}
	ix := a.synctex(d)
	if ix == nil {
		a.say("There is no SyncTeX file next to this PDF")
		return
	}
	page, x0, y0, x1, y1, ok := ix.Forward(source, line)
	if !ok || page >= d.doc.NumPages() {
		a.say("Line " + strconv.Itoa(line) + " of " + filepath.Base(source) + " is not in this PDF")
		return
	}
	r := engine.Rect{X0: x0, Y0: y0, X1: x1, Y1: y1}
	d.remember()
	d.v.Reveal(page, r)
	d.flash = flashState{true, page, r}
	a.wnd.Hwnd().SetTimer(timerFlash, 2500)
	a.scrolled()
	a.canvas.redraw()
}

// inverseSearch opens the line of the source that made a place on a page
// in the editor; it reports whether the document has such lines.
func (a *App) inverseSearch(d *document, page int, at engine.Point) bool {
	ix := a.synctex(d)
	if ix == nil {
		return false
	}
	source, line, ok := ix.Inverse(page, at.X, at.Y)
	if !ok {
		return false
	}
	where := filepath.Base(source) + " line " + strconv.Itoa(line)
	if strings.TrimSpace(a.cfg.InverseSearch) == "" {
		a.say(where + "; set inverseSearch in the settings file to open it in an editor")
		return true
	}
	// The name comes from a file that came with the PDF, and it goes into
	// a command: it has to be a file that is there, with a name that
	// cannot end the quotes around it.
	if strings.ContainsAny(source, "\"%\r\n\t") || !isFile(source) {
		a.say("The source file is not found: " + filepath.Base(source))
		return true
	}
	command := strings.NewReplacer("%f", source, "%l", strconv.Itoa(line), "%c", "0").Replace(a.cfg.InverseSearch)
	if err := startCommand(command); err != nil {
		a.say("The editor could not be started: " + err.Error())
		return true
	}
	a.say(where)
	return true
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// startCommand starts a program by its command line and does not wait.
func startCommand(line string) error {
	cmd, err := windows.UTF16PtrFromString(line)
	if err != nil {
		return err
	}
	var si windows.StartupInfo
	var pi windows.ProcessInformation
	si.Cb = uint32(unsafe.Sizeof(si))
	if err := windows.CreateProcess(nil, cmd, nil, nil, false, 0, nil, nil, &si, &pi); err != nil {
		return err
	}
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return nil
}
