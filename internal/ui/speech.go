//go:build windows

package ui

// Reading aloud, with the voices of Windows (SAPI). The text of a page is
// given to the voice, which speaks while the window stays in use; a timer
// looks whether it is done and then gives it the next page. With text
// selected only the selection is read.

import (
	"strings"
	"syscall"
	"unsafe"

	"github.com/rodrigocfd/windigo/co"
	"golang.org/x/sys/windows"
)

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")

	clsidSpVoice = windows.GUID{Data1: 0x96749377, Data2: 0x3391, Data3: 0x11D2, Data4: [8]byte{0x9E, 0xE3, 0x00, 0xC0, 0x4F, 0x79, 0x73, 0x96}}
	iidISpVoice  = windows.GUID{Data1: 0x6C44DF74, Data2: 0x72B9, Data3: 0x4992, Data4: [8]byte{0xA1, 0xEC, 0xEF, 0x99, 0x6E, 0x04, 0x22, 0xD4}}
)

// The methods of ISpVoice that are used, by their place in the interface.
const (
	voiceRelease   = 2
	voiceSpeak     = 20
	voiceGetStatus = 22

	spfAsync           = 0x01
	spfPurgeBeforeSpek = 0x02
	spfIsNotXML        = 0x10
	sprsDone           = 1
)

// voiceStatus is SPVOICESTATUS.
type voiceStatus struct {
	currentStream, lastStreamQueued uint32
	lastResult                      int32
	runningState                    uint32
	wordPos, wordLen                uint32
	sentPos, sentLen                uint32
	bookmark                        int32
	phoneme                         uint16
	viseme                          int32
	reserved1, reserved2            uint32
}

type speech struct {
	voice uintptr // ISpVoice, or 0 when nothing is read
	doc   *document
	page  int
	one   bool // only a selection is read
}

// call calls a method of the voice and returns its HRESULT.
func (s *speech) call(method int, args ...uintptr) int32 {
	// The voice is memory of COM, not of Go: its first word points to
	// the table of its methods.
	vtbl := *(**[40]uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&s.voice)))
	r, _, _ := syscall.SyscallN(vtbl[method], append([]uintptr{s.voice}, args...)...)
	return int32(r)
}

// say gives the voice a text and returns at once.
func (s *speech) say(text string) bool {
	u, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return false
	}
	return s.call(voiceSpeak, uintptr(unsafe.Pointer(u)), spfAsync|spfPurgeBeforeSpek|spfIsNotXML, 0) >= 0
}

func (a *App) speaking() bool { return a.speech.voice != 0 }

func (a *App) toggleReadAloud() {
	if a.speaking() {
		a.stopSpeaking()
		a.say("Stopped reading")
		return
	}
	d := a.doc()
	if d == nil || d.doc == nil || d.v == nil {
		return
	}
	s := &a.speech
	hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidSpVoice)), 0, 0x17, // CLSCTX_ALL
		uintptr(unsafe.Pointer(&iidISpVoice)), uintptr(unsafe.Pointer(&s.voice)))
	if int32(hr) < 0 || s.voice == 0 {
		s.voice = 0
		a.wnd.Hwnd().MessageBox("Windows has no voice to read with.\n\nVoices are added in the settings of Windows, under Time and language, Speech.", appName, co.MB_ICONINFORMATION)
		return
	}
	s.doc, s.page, s.one = d, d.v.Current(), false
	text := ""
	if d.sel.active() {
		text, s.one = d.selectedText(), true
	} else {
		text = a.pageSpeech(d, &s.page)
	}
	if text == "" {
		a.stopSpeaking()
		a.say("There is no text to read here")
		return
	}
	if !s.say(text) {
		a.stopSpeaking()
		a.wnd.Hwnd().MessageBox("The voice of Windows could not read the text.", appName, co.MB_ICONEXCLAMATION)
		return
	}
	a.wnd.Hwnd().SetTimer(timerSpeech, 300)
	a.say("Reading aloud; " + a.keys.text[cmdReadAloud] + " stops")
}

// pageSpeech returns the text of the first page from *page on that has
// any, as the voice should say it, and leaves that page in *page.
func (a *App) pageSpeech(d *document, page *int) string {
	for ; *page < d.doc.NumPages(); *page++ {
		t := d.text(*page)
		// A line that ends in a hyphen goes on in the next one; other
		// ends of lines are spaces to a voice.
		text := strings.ReplaceAll(t.String(0, t.Len()), "-\n", "")
		if text = strings.Join(strings.Fields(text), " "); text != "" {
			return text
		}
	}
	return ""
}

// speechTick looks whether the voice is done and gives it the next page.
func (a *App) speechTick() {
	s := &a.speech
	if s.voice == 0 {
		a.wnd.Hwnd().KillTimer(timerSpeech)
		return
	}
	if !a.isOpen(s.doc) || s.doc.doc == nil {
		a.stopSpeaking()
		return
	}
	var st voiceStatus
	if s.call(voiceGetStatus, uintptr(unsafe.Pointer(&st)), 0) < 0 {
		a.stopSpeaking()
		return
	}
	if st.runningState != sprsDone {
		return
	}
	if s.one {
		a.stopSpeaking()
		return
	}
	s.page++
	text := a.pageSpeech(s.doc, &s.page)
	if text == "" || !s.say(text) {
		a.stopSpeaking()
		a.say("Read to the end")
		return
	}
	if s.doc == a.doc() { // the pages follow the voice
		s.doc.v.GoTo(s.page, nil)
		a.scrolled()
	}
}

// stopSpeaking silences the voice and lets it go.
func (a *App) stopSpeaking() {
	s := &a.speech
	if s.voice == 0 {
		return
	}
	a.wnd.Hwnd().KillTimer(timerSpeech)
	s.call(voiceSpeak, 0, spfAsync|spfPurgeBeforeSpek, 0)
	s.call(voiceRelease)
	*s = speech{}
	a.update()
}
