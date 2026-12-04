//go:build windows

package ui

// A document is one tab: the file, how it is shown and what the user did
// with it (the selection, the search, the places gone back from, the edits).

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mevdschee/pdf4win/internal/config"
	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/pagesel"
	"github.com/mevdschee/pdf4win/internal/pagetext"
	"github.com/mevdschee/pdf4win/internal/view"
)

// place is a point in a document to go back to.
type place struct {
	page int
	at   engine.Point
}

// textPos is a place between two characters of a page.
type textPos struct{ page, index int }

func (p textPos) before(q textPos) bool {
	return p.page < q.page || p.page == q.page && p.index < q.index
}

// selection is the selected text: from where the mouse went down to where
// it is.
type selection struct {
	from, to textPos
	on       bool
}

func (s selection) active() bool { return s.on && s.from != s.to }

// ordered returns the ends of the selection in reading order.
func (s selection) ordered() (textPos, textPos) {
	if s.to.before(s.from) {
		return s.to, s.from
	}
	return s.from, s.to
}

// span returns the part of a page that is selected, as character indexes;
// to is -1 for "to the end of the page".
func (s selection) span(page int) (from, to int, ok bool) {
	if !s.active() {
		return 0, 0, false
	}
	a, b := s.ordered()
	if page < a.page || page > b.page {
		return 0, 0, false
	}
	from, to = 0, -1
	if page == a.page {
		from = a.index
	}
	if page == b.page {
		to = b.index
	}
	return from, to, true
}

type document struct {
	path string // empty for a document that is not a file
	name string

	data     []byte // the file as it was read
	work     []byte // the file with the edits made in it; nil without edits
	password string
	fileTime time.Time
	fileSize int64

	doc engine.Document
	gen uint64 // changes when doc does: the tiles of the old one are no good
	v   *view.View
	err error // why it could not be opened

	loading bool
	labels  []string
	outline []engine.Outline
	fields  []engine.Field
	annots  map[int][]engine.Annot

	texts     map[int]*pagetext.Page
	textOrder []int
	asking    map[int]bool // pages of which the text is being read
	links     map[int][]engine.Link

	sel        selection
	find       findState
	back       []place
	fwd        []place
	picked     int // the annotation that is selected on pickedPage, or -1
	pickedPage int

	changes  []engine.Change // the edits, in the order they were made
	redo     []engine.Change
	saved    int  // how many of the changes are in the file on disk
	building bool // the edits are being made in a copy of the file
	rebuild  bool // and more came in the meantime
	pending  []engine.Change
	layers   []engine.Layer

	moving    bool   // a build gives the pages other numbers than those in the window
	inserting bool   // a file is being read to be put in
	goAfter   *place // what to show when the pages have moved,
	stripGoes bool   // and whether the side bar scrolls to it

	marked      pagesel.Selection // the pages that are selected in the side bar
	markedAfter pagesel.Selection // and when the pages have moved

	tex   texState   // the SyncTeX file, for LaTeX
	flash flashState // a place that is shown for a moment
}

var lastGen atomic.Uint64

func (d *document) modified() bool { return len(d.changes) != d.saved || d.saved < 0 }

func (d *document) canUndo() bool { return len(d.changes) > 0 }

// title is the name for the tab and the title bar.
func (d *document) title() string {
	if d.modified() {
		return "*" + d.name
	}
	return d.name
}

// bytes is the file as it is shown: with the edits.
func (d *document) bytes() []byte {
	if d.work != nil {
		return d.work
	}
	return d.data
}

// sizes asks the document for the sizes of its pages.
func sizes(doc engine.Document) []engine.Size {
	out := make([]engine.Size, doc.NumPages())
	for i := range out {
		out[i] = doc.PageSize(i)
	}
	return out
}

// label is the number of a page as the document prints it.
func (d *document) label(page int) string {
	if page >= 0 && page < len(d.labels) && d.labels[page] != "" {
		return d.labels[page]
	}
	return strconv.Itoa(page + 1)
}

// pageOf finds the page that the user typed: a label of the document or a
// plain number.
func (d *document) pageOf(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" || d.doc == nil {
		return 0, false
	}
	for i, l := range d.labels {
		if strings.EqualFold(l, s) {
			return i, true
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, false
	}
	return min(n, d.doc.NumPages()) - 1, true
}

// here is the place that is at the top of the window.
func (d *document) here() place {
	w, _ := d.v.Viewport()
	page, at := d.v.Nearest(w/2, 0)
	return place{page, at}
}

// remember keeps the place that is shown, to go back to after a jump.
func (d *document) remember() {
	h := d.here()
	if n := len(d.back); n > 0 && d.back[n-1].page == h.page && abs(d.back[n-1].at.Y-h.at.Y) < 20 {
		return
	}
	d.back = append(d.back, h)
	if len(d.back) > 100 {
		d.back = d.back[1:]
	}
	d.fwd = nil
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

// goTo shows a place.
func (d *document) goTo(p place) {
	at := p.at
	d.v.GoTo(p.page, &at)
}

// The text of the pages is read when it is needed and kept for a while.
const maxTexts = 64

// textCached returns the text of a page when it is there.
func (d *document) textCached(page int) *pagetext.Page { return d.texts[page] }

// text returns the text of a page, reading it when it is not there.
func (d *document) text(page int) *pagetext.Page {
	if t := d.texts[page]; t != nil {
		return t
	}
	if d.doc == nil || page < 0 || page >= d.doc.NumPages() {
		return pagetext.New(nil)
	}
	t, _ := d.doc.Text(page)
	return d.keepText(page, pagetext.New(t))
}

func (d *document) keepText(page int, t *pagetext.Page) *pagetext.Page {
	if d.texts == nil {
		d.texts = map[int]*pagetext.Page{}
	}
	if old := d.texts[page]; old != nil {
		return old
	}
	d.texts[page] = t
	d.textOrder = append(d.textOrder, page)
	for len(d.textOrder) > maxTexts {
		drop := d.textOrder[0]
		// The pages of the selection stay: it is painted from them.
		if a, b := d.sel.ordered(); d.sel.active() && drop >= a.page && drop <= b.page && len(d.textOrder) < 4*maxTexts {
			d.textOrder = append(d.textOrder[1:], drop)
			continue
		}
		d.textOrder = d.textOrder[1:]
		delete(d.texts, drop)
	}
	return t
}

// pageLinks returns the links of a page.
func (d *document) pageLinks(page int) []engine.Link {
	if l, ok := d.links[page]; ok {
		return l
	}
	if d.links == nil {
		d.links = map[int][]engine.Link{}
	}
	if len(d.links) > 256 {
		clear(d.links)
	}
	l := d.doc.Links(page)
	d.links[page] = l
	return l
}

// pageAnnots returns the annotations of a page.
func (d *document) pageAnnots(page int) []engine.Annot {
	if l, ok := d.annots[page]; ok {
		return l
	}
	if d.annots == nil {
		d.annots = map[int][]engine.Annot{}
	}
	if len(d.annots) > 256 {
		clear(d.annots)
	}
	l := d.doc.Annots(page)
	d.annots[page] = l
	return l
}

// selectedText returns the text of the selection.
func (d *document) selectedText() string {
	if !d.sel.active() {
		return ""
	}
	a, b := d.sel.ordered()
	var sb strings.Builder
	for page := a.page; page <= b.page; page++ {
		t := d.text(page)
		from, to, _ := d.sel.span(page)
		if to < 0 {
			to = t.Len()
		}
		if page > a.page {
			sb.WriteString("\r\n")
		}
		sb.WriteString(strings.ReplaceAll(t.String(from, to), "\n", "\r\n"))
	}
	return sb.String()
}

// setDoc gives the tab a document that was read: a new one, or the same
// file again.
func (d *document) setDoc(doc engine.Document) {
	d.doc = doc
	d.gen = lastGen.Add(1)
	d.labels = doc.Labels()
	d.outline = doc.Outline()
	d.fields = doc.Fields()
	d.texts, d.textOrder, d.links, d.annots = nil, nil, nil, nil
	d.picked = -1
}

// applyState shows a document as it was left the last time, or as the
// settings say for a file that is new.
func (d *document) applyState(cfg *config.Settings) {
	layout, continuous, rtl, fit, zoom := cfg.Layout, cfg.Continuous, cfg.RightToLeft, cfg.Fit, cfg.Zoom
	r := cfg.Find(d.path)
	if d.path == "" {
		r = nil
	}
	if r != nil && r.Fit != "" {
		layout, continuous, rtl, fit, zoom = r.Layout, r.Continuous, r.RightToLeft, r.Fit, r.Zoom
	}
	switch layout {
	case "facing":
		d.v.SetLayout(view.Facing)
	case "book":
		d.v.SetLayout(view.Book)
	}
	d.v.SetContinuous(continuous)
	d.v.SetRightToLeft(rtl)
	switch fit {
	case "page":
		d.v.SetFit(view.FitPage)
	case "none":
		d.v.SetZoom(zoom, 0, 0)
	default:
		d.v.SetFit(view.FitWidth)
	}
	if r != nil {
		d.v.SetTurn(r.Turn)
		d.v.GoTo(r.Page, &engine.Point{Y: r.OffsetY})
	}
}

// state is how the document is shown, for the settings.
func (d *document) state() config.Recent {
	h := d.here()
	r := config.Recent{Path: d.path, Page: h.page, OffsetY: h.at.Y, Continuous: d.v.Continuous(),
		RightToLeft: d.v.RightToLeft(), Zoom: d.v.Zoom(), Turn: d.v.Turn()}
	r.Layout = [...]string{"single", "facing", "book"}[d.v.Layout()]
	r.Fit = [...]string{"none", "page", "width"}[d.v.Fit()]
	return r
}

// readFile reads a file with its time and size, to see later whether
// another program changed it.
func readFile(path string) (data []byte, modified time.Time, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	if info.IsDir() {
		return nil, time.Time{}, errors.New(filepath.Base(path) + " is a folder")
	}
	if info.Size() > engine.MaxFileSize {
		return nil, time.Time{}, errors.New("the file is too large")
	}
	data, err = os.ReadFile(path)
	return data, info.ModTime(), err
}

// sizeText is the size of a page in words: a picture has pixels, any other
// page a size on paper.
func (d *document) sizeText(s engine.Size) string {
	if d.doc.Kind() == engine.KindImage {
		return fmt.Sprintf("%.0f x %.0f pixels", s.W*96/72, s.H*96/72)
	}
	return paperSize(s.W, s.H)
}
