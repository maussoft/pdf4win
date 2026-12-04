//go:build windows

package ui

// Searching. The text of the pages is read in a goroutine, starting at the
// page that is shown, and what is found is handed to the window page by
// page: the first result shows as soon as it is found, also in a book of a
// thousand pages.

import (
	"fmt"
	"sort"
	"sync/atomic"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/pagetext"
)

// hit is one place where the text was found.
type hit struct {
	from, to int
	rects    []engine.Rect
}

// hitRef names a hit: the page and its number on that page.
type hitRef struct{ page, index int }

type findState struct {
	needle    string
	matchCase bool
	wholeWord bool
	gen       uint64       // changes when the search does: results of an old one are dropped
	stop      *atomic.Bool // tells the goroutine of this search to stop
	hits      map[int][]hit
	count     int
	scanned   int  // pages that were searched
	done      bool // all pages were searched
	current   hitRef
	shown     bool // current is a result that was gone to
	pending   int  // a step that waits for a result: 1, -1 or 0
	from      place
	status    string
}

var findGen uint64

// cancel stops the goroutine that searches.
func (f *findState) cancel() {
	if f.stop != nil {
		f.stop.Store(true)
	}
}

// findText searches for a text. With a direction it goes to the next
// result in that direction when the same search was done already.
func (a *App) findText(needle string, dir int) {
	d := a.doc()
	if d == nil || d.doc == nil {
		return
	}
	if needle == "" {
		a.clearFind()
		return
	}
	f := &d.find
	if needle == f.needle && f.matchCase == a.cfg.MatchCase && f.wholeWord == a.cfg.WholeWord && f.hits != nil {
		if dir != 0 {
			a.findStep(dir)
		}
		return
	}
	f.cancel()
	findGen++
	h := d.here()
	stop := &atomic.Bool{}
	*f = findState{needle: needle, matchCase: a.cfg.MatchCase, wholeWord: a.cfg.WholeWord, gen: findGen, stop: stop,
		hits: map[int][]hit{}, current: hitRef{-1, -1}, pending: 1, from: h, status: "Searching..."}
	if dir < 0 {
		f.pending = -1
	}
	a.canvas.redraw()
	a.update()

	doc, gen, start, n := d.doc, f.gen, h.page, d.doc.NumPages()
	mc, ww := f.matchCase, f.wholeWord
	go func() {
		type found struct {
			page int
			hits []hit
		}
		var batch []found
		scanned := 0
		flush := func(done bool) {
			b, s := batch, scanned
			batch = nil
			a.post(func() {
				if !a.isOpen(d) || d.find.gen != gen {
					return
				}
				for _, p := range b {
					d.find.hits[p.page] = p.hits
					d.find.count += len(p.hits)
				}
				d.find.scanned, d.find.done = s, done
				a.findProgress(d)
			})
		}
		for i := 0; i < n; i++ {
			if stop.Load() {
				return
			}
			page := (start + i) % n
			t, _ := doc.Text(page) // a page that cannot be read has no text
			pt := pagetext.New(t)
			var hits []hit
			for _, m := range pt.Find(needle, mc, ww) {
				hits = append(hits, hit{m.From, m.To, pt.Rects(m.From, m.To)})
			}
			scanned++
			if len(hits) > 0 {
				batch = append(batch, found{page, hits})
			}
			// The first results at once, the rest now and then.
			if len(batch) > 0 && (i < 4 || scanned%16 == 0) || scanned%64 == 0 {
				flush(false)
			}
		}
		flush(true)
	}()
}

// findProgress is called when results came in.
func (a *App) findProgress(d *document) {
	f := &d.find
	if f.pending != 0 && f.count > 0 {
		// The first result at or after where the reader was; when nothing
		// more can come before it, or the search is done.
		if ref, ok := f.next(hitRef{f.from.page, -1}, f.pending, f.done, d.doc.NumPages()); ok {
			f.pending = 0
			a.showHit(d, ref)
		}
	}
	switch {
	case f.done && f.count == 0:
		f.status = "Not found: " + f.needle
		f.pending = 0
		beep()
	case f.done:
		f.status = a.findStatus(d)
	default:
		f.status = fmt.Sprintf("Searching... page %d of %d, found %d", f.scanned, d.doc.NumPages(), f.count)
	}
	if d == a.doc() {
		a.canvas.redraw()
		a.update()
	}
}

func (a *App) findStatus(d *document) string {
	f := &d.find
	if f.count == 0 {
		return ""
	}
	if !f.shown {
		return fmt.Sprintf("Found %d", f.count)
	}
	// The number of the result that is shown, counted from the start.
	n := f.current.index + 1
	for page, hits := range f.hits {
		if page < f.current.page {
			n += len(hits)
		}
	}
	return fmt.Sprintf("Result %d of %d", n, f.count)
}

// next finds the result after (dir 1) or before ref. While the search runs
// only a result on the page of ref or the pages right after it is sure to
// be the next one, because the pages are searched in order from there; wrap
// allows going round from the last page to the first.
func (f *findState) next(ref hitRef, dir int, wrap bool, pages int) (hitRef, bool) {
	list := make([]int, 0, len(f.hits))
	for page := range f.hits {
		list = append(list, page)
	}
	sort.Ints(list)
	if len(list) == 0 {
		return hitRef{}, false
	}
	if dir > 0 {
		if hits := f.hits[ref.page]; ref.index+1 < len(hits) {
			return hitRef{ref.page, ref.index + 1}, true
		}
		for _, page := range list {
			if page > ref.page {
				return hitRef{page, 0}, true
			}
		}
		if wrap {
			return hitRef{list[0], 0}, true
		}
		return hitRef{}, false
	}
	if ref.index > 0 && ref.index-1 < len(f.hits[ref.page]) {
		return hitRef{ref.page, ref.index - 1}, true
	}
	if !wrap && !f.done {
		return hitRef{}, false // an earlier page may still bring a later result
	}
	for i := len(list) - 1; i >= 0; i-- {
		if page := list[i]; page < ref.page || ref.index < 0 && page == ref.page {
			return hitRef{page, len(f.hits[page]) - 1}, true
		}
	}
	if wrap {
		last := list[len(list)-1]
		return hitRef{last, len(f.hits[last]) - 1}, true
	}
	return hitRef{}, false
}

// showHit goes to a result.
func (a *App) showHit(d *document, ref hitRef) {
	f := &d.find
	hits := f.hits[ref.page]
	if ref.index < 0 || ref.index >= len(hits) {
		return
	}
	if !f.shown {
		d.remember()
	}
	f.current, f.shown = ref, true
	var box engine.Rect
	for _, r := range hits[ref.index].rects {
		box = box.Union(r)
	}
	d.v.Reveal(ref.page, box)
	f.status = a.findStatus(d)
	if d == a.doc() {
		a.scrolled()
	}
}

// findStep goes to the next or the previous result.
func (a *App) findStep(dir int) {
	d := a.doc()
	if d == nil || d.doc == nil {
		return
	}
	f := &d.find
	if f.needle == "" || f.hits == nil {
		if text := windowText(a.tb.Edit(editFind)); text != "" {
			a.findText(text, dir)
		} else {
			a.focusFind()
		}
		return
	}
	from := f.current
	if !f.shown {
		from = hitRef{d.v.Current(), -1}
	}
	if ref, ok := f.next(from, dir, f.done, d.doc.NumPages()); ok {
		a.showHit(d, ref)
		return
	}
	if f.done {
		beep()
		return
	}
	f.pending = dir
	f.from = place{page: from.page}
}

// findAgain searches again after an option changed.
func (a *App) findAgain() {
	if d := a.doc(); d != nil && d.find.needle != "" {
		needle := d.find.needle
		d.find.cancel()
		d.find = findState{}
		a.findText(needle, 0)
	}
}

func (a *App) clearFind() {
	if d := a.doc(); d != nil {
		d.find.cancel()
		findGen++
		d.find = findState{gen: findGen}
		a.canvas.redraw()
		a.update()
	}
}
