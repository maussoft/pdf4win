package aspose

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	asposepdf "github.com/aspose-pdf-foss/aspose-pdf-foss-for-go"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/pagesel"
)

// deletePages removes pages. Who removes a page before passing a file on
// expects it to be gone, so a file that lost pages is written again as a
// whole, without what only those pages used.
//
// The library drops a page from the list of pages only. A link, a bookmark
// or the structure of a tagged document can still refer to it and so keep it
// in the file, which is why the pages are emptied first.
func (w *writer) deletePages(pages []int) error {
	gone := map[int]bool{}
	var numbers []int
	for _, i := range pages {
		if i < 0 || i >= w.doc.PageCount() {
			return fmt.Errorf("there is no page %d", i+1)
		}
		if !gone[i] {
			gone[i] = true
			numbers = append(numbers, i+1)
		}
	}
	if len(numbers) == 0 {
		return errors.New("there are no pages to remove")
	}
	if len(numbers) == w.doc.PageCount() {
		return errors.New("a document needs at least one page")
	}
	labels := w.labels()
	w.deleteBookmarks(w.doc.Outlines(), gone)
	w.empty(numbers)
	if err := w.doc.DeletePages(numbers...); err != nil {
		return err
	}
	w.form = nil
	w.doc.RemoveUnusedObjects()
	if labels != nil {
		var kept []string
		for i, l := range labels {
			if !gone[i] {
				kept = append(kept, l)
			}
		}
		return w.setLabels(kept)
	}
	return nil
}

// deleteBookmarks removes the bookmarks to pages that go. One with others
// below it stays, as a heading.
func (w *writer) deleteBookmarks(o *asposepdf.OutlineItemCollection, gone map[int]bool) {
	for _, b := range slices.Clone(o.All()) {
		w.deleteBookmarks(b, gone)
		page := 0
		if d := b.Destination(); d != nil {
			if p := d.Page(); p != nil {
				page = p.Number()
			}
		} else if a, ok := b.Action().(*asposepdf.GoToAction); ok {
			page = a.PageNum()
			if d := a.Destination(); d != nil && d.Page() != nil {
				page = d.Page().Number()
			}
		}
		if !gone[page-1] {
			continue
		}
		if b.Count() == 0 {
			o.Remove(b)
			continue
		}
		b.SetDestination(nil)
		b.SetAction(nil)
	}
}

// everywhere covers a page whatever its size is.
var everywhere = asposepdf.Rectangle{LLX: -20000, LLY: -20000, URX: 20000, URY: 20000}

// empty takes everything off pages that are about to go. What cannot be
// taken off is no reason to keep the page.
func (w *writer) empty(numbers []int) {
	w.deleteFields(numbers)
	// The marks for blacking out that another program left on the pages that
	// stay are not to be carried out, and the library does all or nothing.
	others := false
	for i, p := range w.doc.Pages() {
		for _, a := range p.Annotations().All() {
			if !slices.Contains(numbers, i+1) && a.AnnotationType() == asposepdf.AnnotationTypeRedact {
				others = true
			}
		}
	}
	done := false
	if !others {
		for _, n := range numbers {
			p := w.doc.Pages()[n-1]
			p.Annotations().Add(asposepdf.NewRedactAnnotation(p, everywhere))
		}
		done = w.doc.ApplyRedactions() == nil
	}
	for _, n := range numbers {
		p := w.doc.Pages()[n-1]
		if !done {
			p.RemoveAllText()
		}
		for _, a := range slices.Clone(p.Annotations().All()) {
			if a.AnnotationType() != asposepdf.AnnotationTypeWidget { // see deleteFields
				p.Annotations().Delete(a)
			}
		}
	}
}

// deleteFields removes the form fields that are on these pages only. A field
// can be on several pages, as a name that is repeated on each; that one
// stays as it is.
func (w *writer) deleteFields(numbers []int) {
	any := false
	for _, n := range numbers {
		any = any || len(widgets(w.doc, n)) > 0
	}
	if !any {
		return
	}
	// The library tells of the first place of a field only. So take the
	// places away in a copy and see which fields have none left.
	var buf bytes.Buffer
	if _, err := w.doc.WriteTo(&buf); err != nil {
		return
	}
	trial, err := open(buf.Bytes(), w.password)
	if err != nil {
		return
	}
	placed := map[string]bool{}
	for _, f := range trial.Form().Fields() {
		placed[f.FullName()] = f.Rect() != asposepdf.Rectangle{}
	}
	for _, n := range numbers {
		for _, a := range widgets(trial, n) {
			trial.Pages()[n-1].Annotations().Delete(a)
		}
	}
	left := trial.Form()
	form := w.doc.Form()
	for name, was := range placed {
		if f := left.Field(name); was && (f == nil || f.Rect() == asposepdf.Rectangle{}) {
			form.RemoveField(name)
		}
	}
}

// widgets returns the places of form fields on a page, counting from one.
func widgets(doc *asposepdf.Document, n int) []asposepdf.Annotation {
	var out []asposepdf.Annotation
	for _, a := range doc.Pages()[n-1].Annotations().All() {
		if a.AnnotationType() == asposepdf.AnnotationTypeWidget {
			out = append(out, a)
		}
	}
	return out
}

// insertBlank puts an empty page before page at.
func (w *writer) insertBlank(at int, size engine.Size) error {
	if at < 0 || at > w.doc.PageCount() {
		return fmt.Errorf("there is no page %d", at+1)
	}
	if !(size.W >= 1 && size.H >= 1) {
		return errors.New("the page has no size")
	}
	labels := w.labels()
	if err := w.doc.InsertBlankPage(at+1, size.W, size.H); err != nil {
		return err
	}
	return w.inserted(labels, at, 1)
}

// insertPages puts the pages of another file before page at. Its bookmarks
// do not come along. Neither does its form: a form has one list of fields by
// name, and the two files may use the same names, so what is filled in is
// made part of the pages.
func (w *writer) insertPages(at int, file []byte, password string) error {
	count := w.doc.PageCount()
	if at < 0 || at > count {
		return fmt.Errorf("there is no page %d", at+1)
	}
	other, err := open(file, password)
	if err != nil {
		return err
	}
	n := other.PageCount()
	if n == 0 {
		return errors.New("the file has no pages")
	}
	if form := other.Form(); form != nil && len(form.Fields()) > 0 {
		if form.NeedAppearances() {
			// The file leaves it to the program that shows it to draw what
			// is filled in.
			for _, f := range form.Fields() {
				switch f.(type) {
				case *asposepdf.CheckboxField, *asposepdf.RadioButtonField, *asposepdf.ButtonField:
				default:
					if v := f.Value(); v != "" {
						f.SetValue(v)
					}
				}
			}
		}
		if err := form.Flatten(); err != nil {
			return err
		}
	}
	// Only what the pages use, not the catalog and the rest of the file.
	if other, err = other.Extract(asposepdf.PageRange{From: 1, To: n}); err != nil {
		return err
	}
	labels := w.labels()
	if err := w.doc.Append(other); err != nil {
		return err
	}
	// The library adds at the end only: put the pages in their place.
	order := make([]int, 0, count+n)
	for i := range count + n {
		order = append(order, i+1)
	}
	order = slices.Concat(order[:at], order[count:], order[at:count])
	if err := w.doc.Reorder(order); err != nil {
		return err
	}
	return w.inserted(labels, at, n)
}

// interleavePages puts the pages of another file between the pages, for
// paper of which the fronts and the backs were scanned one after the other.
func (w *writer) interleavePages(file []byte, password string, reverse bool) error {
	n := w.doc.PageCount()
	if err := w.insertPages(n, file, password); err != nil {
		return err
	}
	return w.orderPages(pagesel.Interleave(n, w.doc.PageCount()-n, reverse))
}

// rotatePages turns pages in quarters to the right. What is on them, with the
// annotations and the fields, turns along.
func (w *writer) rotatePages(pages []int, turn int) error {
	var numbers []int
	for _, i := range pages {
		if i < 0 || i >= w.doc.PageCount() {
			return fmt.Errorf("there is no page %d", i+1)
		}
		numbers = append(numbers, i+1)
	}
	if len(numbers) == 0 { // the library would take all
		return errors.New("there are no pages to turn")
	}
	slices.Sort(numbers)
	return w.doc.Rotate(asposepdf.RotationAngle((turn%4+4)%4*90), slices.Compact(numbers)...)
}

// orderPages puts the pages in another order. Their labels move along, as
// those are what is printed on them.
func (w *writer) orderPages(pages []int) error {
	count := w.doc.PageCount()
	sorted := slices.Sorted(slices.Values(pages))
	if len(sorted) != count || sorted[0] != 0 || sorted[count-1] != count-1 || len(slices.Compact(sorted)) != count {
		return errors.New("the order does not have every page once")
	}
	labels := w.labels()
	order := make([]int, count)
	moved := make([]string, count)
	for i, page := range pages {
		order[i] = page + 1
		if labels != nil {
			moved[i] = labels[page]
		}
	}
	if err := w.doc.Reorder(order); err != nil {
		return err
	}
	w.form = nil
	if labels == nil {
		return nil
	}
	return w.setLabels(moved)
}

// inserted puts things right after n pages came before page at.
func (w *writer) inserted(labels []string, at, n int) error {
	w.form = nil
	if labels == nil {
		return nil
	}
	return w.setLabels(slices.Insert(labels, at, make([]string, n)...))
}

// labels returns the numbers that the document prints on its pages, or nil
// when they are 1, 2, 3 and can go on being that.
func (w *writer) labels() []string {
	var labels []string
	plain := true
	for i, p := range w.doc.Pages() {
		l := p.Label()
		labels = append(labels, l)
		plain = plain && l == strconv.Itoa(i+1)
	}
	if plain {
		return nil
	}
	return labels
}

// setLabels gives every page the label it had, as that is what is printed on
// it. The file holds labels as ranges that count up; numbers that do so
// become one, and any other label a range of one page. Pages that were put
// in have none.
func (w *writer) setLabels(labels []string) error {
	var ranges []asposepdf.PageLabelRange
	prefix, next := "", -1 // how the range goes on; -1 when it does not
	for i, l := range labels {
		p, n := number(l)
		if n >= 0 && next == n && p == prefix {
			next++
			continue
		}
		r := asposepdf.PageLabelRange{StartPage: i + 1, Prefix: l}
		next = -1
		if n >= 1 {
			r = asposepdf.PageLabelRange{StartPage: i + 1, Style: asposepdf.PageLabelDecimal, Prefix: p, StartNum: n}
			prefix, next = p, n+1
		}
		ranges = append(ranges, r)
	}
	return w.doc.SetPageLabels(ranges)
}

// number splits a label in what comes before its number and the number, or
// -1 when it does not end in one that is written as a plain number.
func number(l string) (string, int) {
	digits := strings.TrimRight(l, "0123456789")
	tail := l[len(digits):]
	for len(tail) > 1 && tail[0] == '0' {
		digits, tail = digits+"0", tail[1:]
	}
	n, err := strconv.Atoi(tail)
	if err != nil {
		return l, -1
	}
	return digits, n
}
