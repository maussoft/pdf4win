// Package aspose is the write side of pdf4win: it makes the changes of the
// user in a PDF file with Aspose.PDF FOSS for Go. It is the only package that
// imports that library, so another library can take its place by writing one
// adapter. It registers itself with package engine; a program gets it with a
// blank import.
//
// Nothing is kept between two calls. Every call opens the bytes of a file,
// makes the changes in the order they were made by the user and returns the
// bytes of the new file, which the read side opens again.
package aspose

import (
	"bytes"
	"errors"
	"fmt"
	"math"

	asposepdf "github.com/aspose-pdf-foss/aspose-pdf-foss-for-go"

	"github.com/mevdschee/pdf4win/internal/engine"
)

func init() {
	engine.RegisterWriter(apply)
}

// writer is a document that is being changed.
type writer struct {
	password string
	doc      *asposepdf.Document
	form     *asposepdf.Form // read when the first field is set
}

// apply is the engine.Writer of this package.
func apply(data []byte, password string, changes []engine.Change) ([]byte, error) {
	return applyTo(data, password, changes, true)
}

// applyTo makes the changes and saves in the way that is asked for; see save.
func applyTo(data []byte, password string, changes []engine.Change, incremental bool) (out []byte, err error) {
	if len(changes) == 0 {
		// Nothing to do, and no file is closer to the one of the user than
		// the file itself.
		return bytes.Clone(data), nil
	}
	// The library panics on some input that it does not expect. A change
	// that fails must not take the program and the open document with it.
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("the document cannot be changed: %v", r)
		}
	}()
	doc, err := open(data, password)
	if err != nil {
		return nil, err
	}
	w := &writer{doc: doc, password: password}
	for i, c := range changes {
		if err := w.change(c); err != nil {
			return nil, fmt.Errorf("change %d: %w", i+1, err)
		}
		if c.Op == engine.DeletePages {
			incremental = false // see deletePages
		}
	}
	return save(doc, incremental)
}

// open reads the bytes of a file. A file that was opened with a password is
// saved with the same password and permissions.
func open(data []byte, password string) (*asposepdf.Document, error) {
	var doc *asposepdf.Document
	var err error
	if password == "" {
		doc, err = asposepdf.OpenStream(bytes.NewReader(data))
	} else {
		doc, err = asposepdf.OpenStreamWithPassword(bytes.NewReader(data), password)
	}
	if errors.Is(err, asposepdf.ErrEncrypted) || errors.Is(err, asposepdf.ErrInvalidPassword) {
		return nil, engine.ErrPassword
	}
	return doc, err
}

// save returns the bytes of the changed document.
//
// It saves incrementally: the bytes of the file as it was opened, followed
// by one revision that holds the objects that changed. The tests of this
// package show that annotations, their removal and the values of fields all
// come back right from such a file. It is preferred over writing the whole
// file again because the part that the user did not touch stays byte for
// byte the same: a digital signature in the file stays valid, nothing that
// the library does not know of a file can get lost on the way, and the file
// grows by the size of the change. The price is that what was removed is
// still in the file for who looks for it, as with every PDF program that
// saves this way.
//
// The library refuses an incremental save for a damaged file whose table of
// objects it had to rebuild. Such a file is written as a whole, which also
// repairs it.
func save(doc *asposepdf.Document, incremental bool) ([]byte, error) {
	var out bytes.Buffer
	if incremental {
		if _, err := doc.WriteIncremental(&out); err == nil {
			return out.Bytes(), nil
		}
		out.Reset()
	}
	if _, err := doc.WriteTo(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// change makes one change.
func (w *writer) change(c engine.Change) error {
	switch c.Op {
	case engine.AddAnnot:
		return w.addAnnot(c)
	case engine.DeleteAnnot:
		return w.deleteAnnot(c)
	case engine.EditAnnot:
		return w.editAnnot(c)
	case engine.SetField:
		return w.setField(c)
	case engine.DeletePages:
		return w.deletePages(c.Pages)
	case engine.InsertBlank:
		return w.insertBlank(c.Page, c.Size)
	case engine.InsertPages:
		return w.insertPages(c.Page, c.File, c.Password)
	case engine.InterleavePages:
		return w.interleavePages(c.File, c.Password, c.Reverse)
	case engine.RotatePages:
		return w.rotatePages(c.Pages, c.Turn)
	case engine.OrderPages:
		return w.orderPages(c.Order)
	}
	return fmt.Errorf("a change of kind %d is not known", c.Op)
}

// page returns page i, counting from zero, with its place in the file.
func (w *writer) page(i int) (*asposepdf.Page, space, error) {
	if i < 0 || i >= w.doc.PageCount() {
		return nil, space{}, fmt.Errorf("there is no page %d", i+1)
	}
	p, err := w.doc.Page(i + 1)
	if err != nil {
		return nil, space{}, err
	}
	s, err := spaceOf(p)
	return p, s, err
}

// subtypes are the names that a PDF has for the kinds of annotation that
// the library tells apart.
var subtypes = map[asposepdf.AnnotationType]string{
	asposepdf.AnnotationTypeHighlight:      "Highlight",
	asposepdf.AnnotationTypeUnderline:      "Underline",
	asposepdf.AnnotationTypeStrikeOut:      "StrikeOut",
	asposepdf.AnnotationTypeSquiggly:       "Squiggly",
	asposepdf.AnnotationTypeSquare:         "Square",
	asposepdf.AnnotationTypeCircle:         "Circle",
	asposepdf.AnnotationTypeLine:           "Line",
	asposepdf.AnnotationTypeInk:            "Ink",
	asposepdf.AnnotationTypeText:           "Text",
	asposepdf.AnnotationTypeFreeText:       "FreeText",
	asposepdf.AnnotationTypeStamp:          "Stamp",
	asposepdf.AnnotationTypeFileAttachment: "FileAttachment",
	asposepdf.AnnotationTypeRedact:         "Redact",
	asposepdf.AnnotationTypePolygon:        "Polygon",
	asposepdf.AnnotationTypePolyLine:       "PolyLine",
	asposepdf.AnnotationTypeCaret:          "Caret",
}

// annot finds the annotation that a change is about.
//
// Index is its place in the /Annots of the page, where the read side counts
// every entry. The library counts only the entries that point at an object
// and passes over an annotation that is written inside the list itself, as
// some programs write their links. In such a file the two sides are an
// entry or more apart, and the wrong annotation would be removed. So when
// the change says what the annotation was, the one at Index must be of that
// kind and in that place; if it is not, the right one is looked for among
// the entries before it, where it is when the library has skipped some.
func (w *writer) annot(page *asposepdf.Page, s space, c engine.Change) (asposepdf.Annotation, error) {
	all := page.Annotations().All()
	known := c.Was.Type != ""
	at := s.rect(c.Was.Rect.Normalized())
	is := func(a asposepdf.Annotation) bool {
		switch kind := a.AnnotationType(); kind {
		case asposepdf.AnnotationTypeLink, asposepdf.AnnotationTypeWidget:
			return false // the read side does not hand these out
		default:
			if name, ok := subtypes[kind]; ok && name != c.Was.Type {
				return false
			}
		}
		r := ordered(a.Rect())
		return math.Abs(r.LLX-at.LLX) < 1 && math.Abs(r.LLY-at.LLY) < 1 &&
			math.Abs(r.URX-at.URX) < 1 && math.Abs(r.URY-at.URY) < 1
	}
	var a asposepdf.Annotation
	if c.Index >= 0 && c.Index < len(all) && (!known || is(all[c.Index])) {
		a = all[c.Index]
	} else if known {
		for i := min(c.Index, len(all)) - 1; i >= 0 && a == nil; i-- {
			if is(all[i]) {
				a = all[i]
			}
		}
	}
	if a == nil {
		return nil, fmt.Errorf("there is no annotation %d on page %d", c.Index+1, c.Page+1)
	}
	switch a.AnnotationType() {
	case asposepdf.AnnotationTypeLink, asposepdf.AnnotationTypeWidget:
		// The read side never hands these out, so the number is not one of
		// its own. Removing one would break a link or a form.
		return nil, fmt.Errorf("annotation %d on page %d is a link or a form field", c.Index+1, c.Page+1)
	}
	return a, nil
}

func (w *writer) deleteAnnot(c engine.Change) error {
	page, s, err := w.page(c.Page)
	if err != nil {
		return err
	}
	a, err := w.annot(page, s, c)
	if err != nil {
		return err
	}
	if !page.Annotations().Delete(a) {
		return fmt.Errorf("annotation %d on page %d cannot be removed", c.Index+1, c.Page+1)
	}
	return nil
}

func (w *writer) editAnnot(c engine.Change) error {
	page, s, err := w.page(c.Page)
	if err != nil {
		return err
	}
	a, err := w.annot(page, s, c)
	if err != nil {
		return err
	}
	box := c.Annot.Rect.Normalized()
	if err := editable(a, s.turn, !box.Empty(), c.Annot.Contents); err != nil {
		return err
	}
	if !box.Empty() {
		move(a, s.rect(box))
	}
	a.SetContents(c.Annot.Contents)
	return nil
}

// editable tells why an annotation cannot be changed, or nil when it can.
// The library draws most kinds of annotation again when they are moved,
// and text on the page when its contents change, always in its own way. For
// an annotation of this package that is the drawing it already had. For one
// of another program it is a new look, which is accepted where it is the
// same shape and refused where the annotation would be spoilt.
func editable(a asposepdf.Annotation, turn int, moves bool, contents string) error {
	switch a := a.(type) {
	case *asposepdf.FreeTextAnnotation:
		if turn != 0 {
			return errTurned
		}
		return writable(contents) // the contents are what is on the page
	case *asposepdf.StampAnnotation:
		if !moves || a.HasCustomImage() {
			return nil
		}
		if a.Name() == asposepdf.StampNameUnknown {
			// A stamp that another program drew itself. The library knows
			// it by its name only and would leave an empty frame.
			return errors.New("this stamp cannot be moved")
		}
		if turn != 0 {
			return errTurned
		}
	case *asposepdf.UnderlineAnnotation, *asposepdf.StrikeOutAnnotation, *asposepdf.SquigglyAnnotation:
		if moves && turn != 0 {
			return errTurned // see ruled
		}
	}
	return nil
}

// move puts an annotation in another box. An annotation has more than its
// box: the quads of a highlight, the strokes of a drawing, the ends of a
// line. They go along, stretched when the box changes size, or the drawing
// would stay where it was. The library then draws the annotation again in
// its new place.
func move(a asposepdf.Annotation, to asposepdf.Rectangle) {
	from := ordered(a.Rect())
	sx, sy := 1.0, 1.0
	if w := from.URX - from.LLX; w > 0 {
		sx = (to.URX - to.LLX) / w
	}
	if h := from.URY - from.LLY; h > 0 {
		sy = (to.URY - to.LLY) / h
	}
	at := func(p asposepdf.Point) asposepdf.Point {
		return asposepdf.Point{X: to.LLX + (p.X-from.LLX)*sx, Y: to.LLY + (p.Y-from.LLY)*sy}
	}
	all := func(points []asposepdf.Point) []asposepdf.Point {
		for i, p := range points {
			points[i] = at(p)
		}
		return points
	}
	switch a := a.(type) {
	case marker:
		quads := a.QuadPoints()
		for i, q := range quads {
			p1, p2 := at(asposepdf.Point{X: q.X1, Y: q.Y1}), at(asposepdf.Point{X: q.X2, Y: q.Y2})
			p3, p4 := at(asposepdf.Point{X: q.X3, Y: q.Y3}), at(asposepdf.Point{X: q.X4, Y: q.Y4})
			quads[i] = asposepdf.QuadPoint{
				X1: p1.X, Y1: p1.Y, X2: p2.X, Y2: p2.Y,
				X3: p3.X, Y3: p3.Y, X4: p4.X, Y4: p4.Y,
			}
		}
		a.SetQuadPoints(quads)
	case *asposepdf.InkAnnotation:
		strokes := a.Strokes()
		for i := range strokes {
			strokes[i] = all(strokes[i])
		}
		a.SetStrokes(strokes)
	case *asposepdf.LineAnnotation:
		start, end := a.Start(), a.End()
		a.SetStart(at(start))
		a.SetEnd(at(end))
	case *asposepdf.PolygonAnnotation:
		a.SetVertices(all(a.Vertices()))
	case *asposepdf.PolylineAnnotation:
		a.SetVertices(all(a.Vertices()))
	}
	// Last, as some of the setters above work out a box of their own.
	a.SetRect(to)
}

// setField gives a form field its value. The library draws the field again
// with the new value, so that it shows in programs that do not draw fields
// themselves.
func (w *writer) setField(c engine.Change) error {
	if w.form == nil {
		w.form = w.doc.Form()
	}
	var f asposepdf.Field
	if w.form != nil {
		f = w.form.Field(c.Field)
	}
	switch f := f.(type) {
	case nil:
		return fmt.Errorf("there is no field named %q", c.Field)
	case *asposepdf.CheckboxField:
		f.SetChecked(c.Value != "" && c.Value != "Off")
		return nil
	case *asposepdf.RadioButtonField:
		if c.Value == "Off" {
			return f.SetValue("") // no button of the group is on
		}
		return f.SetValue(c.Value)
	default:
		return f.SetValue(c.Value)
	}
}
