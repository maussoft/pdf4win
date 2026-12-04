//go:build windows

package ui

// One window for all files. A second pdf4win that is started, by a double
// click on a file or by an editor, looks for the window of the first one
// and hands it its command line in a WM_COPYDATA message. The first one
// opens the files and comes to the front; the second one leaves.

import (
	"encoding/json"
	"path/filepath"
	"unsafe"

	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/win"
)

// windowClass is the class of the main window, by which another pdf4win
// finds it.
const windowClass = "Pdf4WinMain"

// copyDataOptions marks the message: other programs send WM_COPYDATA too.
const copyDataOptions = 0x70344657

// handOver gives the command line to a pdf4win that is running; it
// reports whether there was one that took it.
func handOver(opts Options) bool {
	if opts.Demo || opts.Print || opts.Fullscreen || opts.Presentation {
		return false // these are about a window of their own
	}
	if len(opts.Paths) == 0 && opts.Source == "" && len(opts.Exec) == 0 {
		return false // started bare: the user wants a window
	}
	h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(utf16Ptr(windowClass))), 0)
	if h == 0 {
		return false
	}
	// The other program has a working directory of its own.
	for i, p := range opts.Paths {
		if abs, err := filepath.Abs(p); err == nil {
			opts.Paths[i] = abs
		}
	}
	if opts.Source != "" {
		if abs, err := filepath.Abs(opts.Source); err == nil {
			opts.Source = abs
		}
	}
	data, err := json.Marshal(opts)
	if err != nil {
		return false
	}
	// Only the program that the user started may bring a window to the
	// front, so it passes that right on.
	var pid uint32
	procGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&pid)))
	procAllowSetForegroundWindow.Call(uintptr(pid))
	cds := win.COPYDATASTRUCT{DwData: copyDataOptions, CbData: uint32(len(data)), LpData: uintptr(unsafe.Pointer(&data[0]))}
	var result uintptr
	// A window that hangs must not keep this program waiting for ever.
	r, _, _ := procSendMessageTimeoutW.Call(h, uintptr(co.WM_COPYDATA), 0, uintptr(unsafe.Pointer(&cds)),
		0x0002, 5000, uintptr(unsafe.Pointer(&result))) // SMTO_ABORTIFHUNG
	return r != 0 && result != 0
}

// received takes the command line of another pdf4win.
func (a *App) received(cds *win.COPYDATASTRUCT) bool {
	if cds == nil || cds.DwData != copyDataOptions || cds.LpData == 0 || cds.CbData == 0 || cds.CbData > 1<<20 {
		return false
	}
	var opts Options
	data := unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&cds.LpData))), int(cds.CbData))
	if json.Unmarshal(data, &opts) != nil {
		return false
	}
	// The sender waits for the answer: the work is done after it.
	a.post(func() { a.takeOver(opts) })
	return true
}

// takeOver does what a command line asks in the window that is open.
func (a *App) takeOver(opts Options) {
	h := a.wnd.Hwnd()
	if h.IsIconic() {
		h.ShowWindow(co.SW_RESTORE)
	}
	procSetForegroundWindow.Call(uintptr(h))
	paths := opts.Paths
	opts.Paths = nil
	if opts.InverseSearch != "" {
		a.cfg.InverseSearch = opts.InverseSearch
	}
	d := a.doc()
	a.opts = opts
	for _, p := range paths {
		d = a.open(p)
	}
	// A file that is being read gets the rest when it is there; one that
	// was open already gets it now.
	if d != nil && d.doc != nil && !d.loading {
		a.applyOptions(d)
	}
	a.update()
}
