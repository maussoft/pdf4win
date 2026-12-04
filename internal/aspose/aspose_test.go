package aspose

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mevdschee/pdf4win/internal/engine"
	_ "github.com/mevdschee/pdf4win/internal/folio"
	"github.com/mevdschee/pdf4win/internal/testpdf"
)

// The tests go the way of the program: the changes are made through
// engine.Apply and the file that comes back is opened with the read side,
// which must show every change where it was made.

var (
	red    = [3]float64{1, 0, 0}
	blue   = [3]float64{0, 0, 1}
	yellow = [3]float64{1, 0.9, 0}
)

// applied makes the changes in a file.
func applied(t *testing.T, data []byte, changes ...engine.Change) []byte {
	t.Helper()
	out, err := engine.Apply(data, "", changes)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// load opens a file with the read side.
func load(t *testing.T, data []byte) engine.Document {
	t.Helper()
	d, err := engine.Load(data, "sample.pdf", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// add is the change that puts an annotation on a page.
func add(page int, a engine.NewAnnot) engine.Change {
	return engine.Change{Op: engine.AddAnnot, Page: page, Annot: a}
}

// last returns the last annotation of a page, where a new one is put.
func last(t *testing.T, d engine.Document, page int) engine.Annot {
	t.Helper()
	annots := d.Annots(page)
	if len(annots) == 0 {
		t.Fatalf("page %d has no annotations", page)
	}
	return annots[len(annots)-1]
}

func near(a, b float64) bool { return math.Abs(a-b) < 1.5 }

// same reports whether two boxes are the same within a point and a half.
func same(a, b engine.Rect) bool {
	return near(a.X0, b.X0) && near(a.Y0, b.Y0) && near(a.X1, b.X1) && near(a.Y1, b.Y1)
}

// around reports whether box a holds box b with no more than slack on any
// side, for annotations that add the width of their line to their box.
func around(a, b engine.Rect, slack float64) bool {
	return a.X0 <= b.X0+0.01 && a.Y0 <= b.Y0+0.01 && a.X1 >= b.X1-0.01 && a.Y1 >= b.Y1-0.01 &&
		b.X0-a.X0 <= slack && b.Y0-a.Y0 <= slack && a.X1-b.X1 <= slack && a.Y1-b.Y1 <= slack
}

// grown returns r with d added on every side.
func grown(r engine.Rect, d float64) engine.Rect {
	return engine.Rect{X0: r.X0 - d, Y0: r.Y0 - d, X1: r.X1 + d, Y1: r.Y1 + d}
}

// render draws a box of a page at two pixels for a point.
func render(t *testing.T, d engine.Document, page int, r engine.Rect) *engine.Tile {
	t.Helper()
	const zoom = 2
	x, y := int(math.Floor(r.X0*zoom)), int(math.Floor(r.Y0*zoom))
	w, h := int(math.Ceil(r.X1*zoom))-x, int(math.Ceil(r.Y1*zoom))-y
	tile := &engine.Tile{X: x, Y: y, W: w, H: h, Stride: w * 4, Pix: make([]byte, w*h*4)}
	if err := d.Render(page, zoom, 0, tile); err != nil {
		t.Fatal(err)
	}
	return tile
}

// inked counts the pixels of a box of a page that are not white.
func inked(t *testing.T, d engine.Document, page int, r engine.Rect) int {
	t.Helper()
	tile := render(t, d, page, r)
	n := 0
	for i := 0; i < len(tile.Pix); i += 4 {
		if tile.Pix[i] < 0xF0 || tile.Pix[i+1] < 0xF0 || tile.Pix[i+2] < 0xF0 {
			n++
		}
	}
	return n
}

// painted counts the pixels of a box of a page that have about a colour.
func painted(t *testing.T, d engine.Document, page int, r engine.Rect, c [3]float64) int {
	t.Helper()
	tile := render(t, d, page, r)
	n := 0
	for i := 0; i < len(tile.Pix); i += 4 {
		// A tile has blue first.
		if math.Abs(float64(tile.Pix[i])-c[2]*255) < 60 && math.Abs(float64(tile.Pix[i+1])-c[1]*255) < 60 &&
			math.Abs(float64(tile.Pix[i+2])-c[0]*255) < 60 {
			n++
		}
	}
	return n
}

// pageBox is the whole of a page.
func pageBox(d engine.Document, page int) engine.Rect {
	size := d.PageSize(page)
	return engine.Rect{X1: size.W, Y1: size.H}
}

// lineBoxes returns the boxes of the lines of text of a page.
func lineBoxes(t *testing.T, d engine.Document, page int) []engine.Rect {
	t.Helper()
	text, err := d.Text(page)
	if err != nil {
		t.Fatal(err)
	}
	var boxes []engine.Rect
	for _, b := range text.Blocks {
		for _, l := range b.Lines {
			boxes = append(boxes, l.Box)
		}
	}
	return boxes
}

// checkAnnot tells what is wrong with an annotation that was read back.
func checkAnnot(t *testing.T, got engine.Annot, kind string, want engine.NewAnnot) {
	t.Helper()
	if got.Type != kind {
		t.Errorf("the annotation is a %s, want a %s", got.Type, kind)
	}
	if got.Contents != want.Contents || got.Author != want.Author {
		t.Errorf("%s says %q by %q, want %q by %q", kind, got.Contents, got.Author, want.Contents, want.Author)
	}
	if !got.HasColor || !near(got.Color[0]*100, want.Color[0]*100) || !near(got.Color[1]*100, want.Color[1]*100) ||
		!near(got.Color[2]*100, want.Color[2]*100) {
		t.Errorf("%s has colour %v (%v), want %v", kind, got.Color, got.HasColor, want.Color)
	}
}

// picture is a PNG of 40 by 20 pixels: the left half black, the right half
// see-through, so that a test can tell which way up it was drawn.
func picture(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	for y := range 20 {
		for x := range 20 {
			img.Set(x, y, color.NRGBA{A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestHighlight(t *testing.T) {
	before := load(t, testpdf.Sample())
	lines := lineBoxes(t, before, 0)
	if len(lines) < 4 {
		t.Fatalf("the first page has %d lines of text", len(lines))
	}
	// Two lines of the body text, the second for its left half only, as
	// when a selection ends in the middle of a line.
	first, second := lines[1], lines[2]
	rest := second
	second.X1 = second.X0 + second.W()/2
	rest.X0 = second.X1 + 4
	want := engine.NewAnnot{
		Type: engine.Highlight, Rect: first.Union(second), Quads: []engine.Rect{first, second},
		Color: yellow, Contents: "Read this again", Author: "Ada",
	}
	after := load(t, applied(t, testpdf.Sample(), add(0, want)))

	got := last(t, after, 0)
	checkAnnot(t, got, "Highlight", want)
	if !same(got.Rect, want.Rect) {
		t.Errorf("the highlight is at %v, want %v", got.Rect, want.Rect)
	}
	if got.Index != 3 {
		t.Errorf("the highlight has index %d, want it behind the three that were there", got.Index)
	}
	for i, q := range want.Quads {
		if was, is := inked(t, before, 0, q), inked(t, after, 0, q); is < was+int(q.W()*q.H()*2) {
			t.Errorf("line %d has %d pixels of ink, %d before: it is not filled", i, is, was)
		}
		if n := painted(t, after, 0, q, yellow); n == 0 {
			t.Errorf("line %d has no yellow", i)
		}
	}
	// The quads are real: the half of the second line that was not
	// selected is inside the box of the annotation and stays clean.
	if was, is := inked(t, before, 0, rest), inked(t, after, 0, rest); is != was {
		t.Errorf("the rest of the second line went from %d to %d pixels of ink", was, is)
	}
	if errs := after.Errors(); len(errs) != 0 {
		t.Errorf("errors on reading: %v", errs)
	}
}

func TestHighlightWithoutQuads(t *testing.T) {
	before := load(t, testpdf.Sample())
	// A box alone is one line.
	want := engine.NewAnnot{Type: engine.Highlight, Rect: engine.Rect{X0: 300, Y0: 400, X1: 420, Y1: 414}, Color: yellow}
	after := load(t, applied(t, testpdf.Sample(), add(0, want)))
	if got := last(t, after, 0); !same(got.Rect, want.Rect) {
		t.Errorf("the highlight is at %v, want %v", got.Rect, want.Rect)
	}
	if was, is := inked(t, before, 0, want.Rect), inked(t, after, 0, want.Rect); is <= was {
		t.Errorf("the highlight is not drawn: %d pixels of ink, %d before", is, was)
	}
	// And with nothing at all there is nothing to make.
	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{add(0, engine.NewAnnot{Type: engine.Highlight})}); err == nil {
		t.Error("a highlight without a size was made")
	}
}

func TestRules(t *testing.T) {
	before := load(t, testpdf.Sample())
	line := lineBoxes(t, before, 0)[3]
	top := engine.Rect{X0: line.X0, Y0: line.Y0 - 2, X1: line.X1, Y1: line.Y0 + line.H()*0.3}
	middle := engine.Rect{X0: line.X0, Y0: line.Y0 + line.H()*0.3, X1: line.X1, Y1: line.Y0 + line.H()*0.7}
	bottom := engine.Rect{X0: line.X0, Y0: line.Y0 + line.H()*0.7, X1: line.X1, Y1: line.Y1 + 2}

	// An underline and a squiggle are drawn under the text and a strike-out
	// through the middle of it.
	kinds := []engine.AnnotType{engine.Underline, engine.StrikeOut, engine.Squiggly}
	places := []engine.Rect{bottom, middle, bottom}
	for i, kind := range kinds {
		want := engine.NewAnnot{
			Type: kind, Rect: line, Quads: []engine.Rect{line},
			Color: red, Contents: "A rule", Author: "Ada",
		}
		after := load(t, applied(t, testpdf.Sample(), add(0, want)))
		got := last(t, after, 0)
		checkAnnot(t, got, kind.String(), want)
		if !same(got.Rect, line) {
			t.Errorf("the %s is at %v, want %v", kind, got.Rect, line)
		}
		if n := painted(t, after, 0, places[i], red); n < int(line.W()) {
			t.Errorf("the %s has %d red pixels where its line belongs", kind, n)
		}
		if was, is := inked(t, before, 0, top), inked(t, after, 0, top); is != was {
			t.Errorf("the %s drew over the top of the text: %d pixels of ink, %d before", kind, is, was)
		}
	}
}

func TestNote(t *testing.T) {
	// A note is put with its top left corner on a point.
	want := engine.NewAnnot{
		Type: engine.Note, Rect: engine.Rect{X0: 300, Y0: 400, X1: 300, Y1: 400},
		Color: yellow, Contents: "Do not forget", Author: "Ada",
	}
	after := load(t, applied(t, testpdf.Sample(), add(0, want)))
	got := last(t, after, 0)
	checkAnnot(t, got, "Text", want)
	if box := (engine.Rect{X0: 300, Y0: 400, X1: 320, Y1: 420}); !same(got.Rect, box) {
		t.Errorf("the note is at %v, want %v", got.Rect, box)
	}
	// There is no check of the drawing here. A note has no appearance
	// stream in the file, as its icon is drawn by the viewer; the library
	// makes none and the read side draws only what has one.
}

func TestFreeText(t *testing.T) {
	before := load(t, testpdf.Sample())
	want := engine.NewAnnot{
		Type: engine.FreeText, Rect: engine.Rect{X0: 300, Y0: 480, X1: 540, Y1: 520},
		Color: red, Contents: "Typed on the page", Author: "Ada", FontSize: 16,
	}
	after := load(t, applied(t, testpdf.Sample(), add(0, want)))
	got := last(t, after, 0)
	if got.Type != "FreeText" || got.Contents != want.Contents || got.Author != want.Author {
		t.Errorf("the text is a %s that says %q by %q", got.Type, got.Contents, got.Author)
	}
	if !same(got.Rect, want.Rect) {
		t.Errorf("the text is at %v, want %v", got.Rect, want.Rect)
	}
	// The colour is that of the letters. It is not the colour of the
	// annotation, which other programs would paint behind the text.
	if got.HasColor {
		t.Errorf("the text has the background colour %v", got.Color)
	}
	if n := painted(t, after, 0, want.Rect, red); n < 50 {
		t.Errorf("the text has %d red pixels", n)
	}
	// Only the letters are drawn: no border and no background.
	was, is := inked(t, before, 0, want.Rect), inked(t, after, 0, want.Rect)
	if is <= was || is > int(want.Rect.W()*want.Rect.H()*4)/4 {
		t.Errorf("the text has %d pixels of ink, %d before", is, was)
	}
	edge := engine.Rect{X0: want.Rect.X0, Y0: want.Rect.Y0, X1: want.Rect.X1, Y1: want.Rect.Y0 + 1}
	if n := inked(t, after, 0, edge); n != 0 {
		t.Errorf("the text has a border: %d pixels of ink on its top edge", n)
	}

	// Accents and a second line are written.
	accents := want
	accents.Contents = "Caf\u00e9 \u201cZo\u00eb\u201d\nna\u00efve \u20ac 5"
	more := load(t, applied(t, testpdf.Sample(), add(0, accents)))
	if got := last(t, more, 0); got.Contents != accents.Contents {
		t.Errorf("the text says %q, want %q", got.Contents, accents.Contents)
	}
	lower := engine.Rect{X0: want.Rect.X0, Y0: want.Rect.Y0 + 20, X1: want.Rect.X1, Y1: want.Rect.Y1}
	if n := painted(t, more, 0, lower, red); n < 50 {
		t.Errorf("the second line of the text has %d red pixels", n)
	}
	// The library has no letters for other scripts and would write question
	// marks, so such a text is refused, when it is new and when it is typed
	// into a text that is there.
	other := want
	other.Contents = "\u041f\u0440\u0438\u0432\u0435\u0442"
	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{add(0, other)}); err == nil {
		t.Error("a text was written in letters that the library does not have")
	}
	edit := engine.Change{Op: engine.EditAnnot, Page: 0, Index: got.Index, Annot: engine.NewAnnot{Contents: other.Contents}}
	if _, err := engine.Apply(applied(t, testpdf.Sample(), add(0, want)), "", []engine.Change{edit}); err == nil {
		t.Error("a text was changed to letters that the library does not have")
	}
	// A note keeps its text in the file only, so there every letter goes.
	note := engine.NewAnnot{Type: engine.Note, Rect: want.Rect, Contents: other.Contents}
	if got := last(t, load(t, applied(t, testpdf.Sample(), add(0, note))), 0); got.Contents != other.Contents {
		t.Errorf("the note says %q, want %q", got.Contents, other.Contents)
	}
	// And the text itself can be changed and moved.
	to := engine.Rect{X0: 100, Y0: 600, X1: 400, Y1: 640}
	edit.Annot = engine.NewAnnot{Rect: to, Contents: "Typed again"}
	moved := load(t, applied(t, applied(t, testpdf.Sample(), add(0, want)), edit))
	if got := last(t, moved, 0); got.Contents != "Typed again" || !same(got.Rect, to) || got.Author != want.Author {
		t.Errorf("the text is now %+v", got)
	}
	if n := painted(t, moved, 0, to, red); n < 50 {
		t.Errorf("the text has %d red pixels in its new place", n)
	}
	if n := inked(t, moved, 0, want.Rect); n != 0 {
		t.Errorf("the text left %d pixels of ink behind", n)
	}
}

func TestInk(t *testing.T) {
	before := load(t, testpdf.Sample())
	want := engine.NewAnnot{
		Type: engine.Ink, Color: blue, Width: 3, Contents: "A scribble", Author: "Ada",
		Strokes: [][]engine.Point{
			{{X: 100, Y: 600}, {X: 150, Y: 640}, {X: 200, Y: 600}, {X: 250, Y: 640}},
			{{X: 300, Y: 620}}, // a dot
		},
	}
	after := load(t, applied(t, testpdf.Sample(), add(0, want)))
	got := last(t, after, 0)
	checkAnnot(t, got, "Ink", want)
	strokes := engine.Rect{X0: 100, Y0: 600, X1: 300, Y1: 640}
	if !around(got.Rect, strokes, want.Width+2) {
		t.Errorf("the drawing is at %v, want it around %v", got.Rect, strokes)
	}
	zigzag := engine.Rect{X0: 95, Y0: 595, X1: 255, Y1: 645}
	if was, is := inked(t, before, 0, zigzag), painted(t, after, 0, zigzag, blue); was != 0 || is < 500 {
		t.Errorf("the line has %d blue pixels, on %d pixels of ink before", is, was)
	}
	dot := engine.Rect{X0: 296, Y0: 616, X1: 304, Y1: 624}
	if n := painted(t, after, 0, dot, blue); n == 0 {
		t.Error("the dot is not drawn")
	}
	// A drawing without lines is not one.
	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{add(0, engine.NewAnnot{Type: engine.Ink})}); err == nil {
		t.Error("a drawing without lines was made")
	}
}

func TestShapes(t *testing.T) {
	before := load(t, testpdf.Sample())
	square := engine.NewAnnot{
		Type: engine.Square, Rect: engine.Rect{X0: 100, Y0: 660, X1: 200, Y1: 720},
		Color: red, Width: 2, Contents: "A box", Author: "Ada",
	}
	circle := engine.NewAnnot{
		Type: engine.Circle, Rect: engine.Rect{X0: 250, Y0: 660, X1: 350, Y1: 720},
		Color: blue, Width: 2, Contents: "A ring", Author: "Ada",
	}
	line := engine.NewAnnot{
		Type: engine.Line, From: engine.Point{X: 400, Y: 660}, To: engine.Point{X: 500, Y: 720},
		Color: red, Width: 2, Contents: "A line", Author: "Ada",
	}
	after := load(t, applied(t, testpdf.Sample(), add(0, square), add(0, circle), add(0, line)))
	annots := after.Annots(0)
	if len(annots) != 4 {
		t.Fatalf("the page has %d annotations, want the highlight and three more", len(annots))
	}

	checkAnnot(t, annots[1], "Square", square)
	if !same(annots[1].Rect, square.Rect) {
		t.Errorf("the square is at %v, want %v", annots[1].Rect, square.Rect)
	}
	if was, is := inked(t, before, 0, square.Rect), painted(t, after, 0, square.Rect, red); was != 0 || is < 500 {
		t.Errorf("the square has %d red pixels, on %d pixels of ink before", is, was)
	}

	checkAnnot(t, annots[2], "Circle", circle)
	if !same(annots[2].Rect, circle.Rect) {
		t.Errorf("the circle is at %v, want %v", annots[2].Rect, circle.Rect)
	}
	if n := painted(t, after, 0, circle.Rect, blue); n < 500 {
		t.Errorf("the circle has %d blue pixels", n)
	}
	// Neither is filled.
	for _, r := range []engine.Rect{{X0: 140, Y0: 680, X1: 160, Y1: 700}, {X0: 290, Y0: 680, X1: 310, Y1: 700}} {
		if n := inked(t, after, 0, r); n != 0 {
			t.Errorf("the middle of a shape has %d pixels of ink", n)
		}
	}

	checkAnnot(t, annots[3], "Line", line)
	ends := engine.Rect{X0: 400, Y0: 660, X1: 500, Y1: 720}
	// The library leaves room around a line for the arrows it can have.
	if !around(annots[3].Rect, ends, 20) {
		t.Errorf("the line is at %v, want it around %v", annots[3].Rect, ends)
	}
	// It runs from the top left to the bottom right, so it crosses the
	// middle and stays out of the other two corners.
	if n := painted(t, after, 0, engine.Rect{X0: 440, Y0: 680, X1: 460, Y1: 700}, red); n == 0 {
		t.Error("the line does not cross the middle of its box")
	}
	if n := inked(t, after, 0, engine.Rect{X0: 470, Y0: 660, X1: 500, Y1: 675}); n != 0 {
		t.Errorf("the line runs the wrong way: %d pixels of ink in the top right corner", n)
	}
}

func TestStamp(t *testing.T) {
	before := load(t, testpdf.Sample())
	named := engine.NewAnnot{
		Type: engine.Stamp, Rect: engine.Rect{X0: 100, Y0: 740, X1: 250, Y1: 790},
		Stamp: "Approved", Color: red, Contents: "Seen", Author: "Ada",
	}
	signed := engine.NewAnnot{
		Type: engine.Stamp, Rect: engine.Rect{X0: 300, Y0: 740, X1: 400, Y1: 790},
		Image: picture(t), Color: blue, Contents: "My signature", Author: "Ada",
	}
	after := load(t, applied(t, testpdf.Sample(), add(0, named), add(0, signed)))
	annots := after.Annots(0)
	if len(annots) != 3 {
		t.Fatalf("the page has %d annotations, want the highlight and two stamps", len(annots))
	}

	checkAnnot(t, annots[1], "Stamp", named)
	if !same(annots[1].Rect, named.Rect) {
		t.Errorf("the stamp is at %v, want %v", annots[1].Rect, named.Rect)
	}
	if was, is := inked(t, before, 0, named.Rect), inked(t, after, 0, named.Rect); was != 0 || is < 2000 {
		t.Errorf("the stamp has %d pixels of ink, %d before", is, was)
	}

	checkAnnot(t, annots[2], "Stamp", signed)
	if !same(annots[2].Rect, signed.Rect) {
		t.Errorf("the picture is at %v, want %v", annots[2].Rect, signed.Rect)
	}
	// The left half of the picture is black and the right half is not there.
	left := engine.Rect{X0: 302, Y0: 742, X1: 348, Y1: 788}
	right := engine.Rect{X0: 352, Y0: 742, X1: 398, Y1: 788}
	if n := inked(t, after, 0, left); n < int(left.W()*left.H()*4)*9/10 {
		t.Errorf("the left half of the picture has %d pixels of ink", n)
	}
	if n := inked(t, after, 0, right); n != 0 {
		t.Errorf("the right half of the picture has %d pixels of ink", n)
	}

	// A name with a space in it is the same stamp; a name that no program
	// knows is refused.
	spaced := named
	spaced.Stamp = "Not approved"
	applied(t, testpdf.Sample(), add(0, spaced))
	unknown := named
	unknown.Stamp = "Nonsense"
	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{add(0, unknown)}); err == nil {
		t.Error("a stamp that does not exist was made")
	}
}

// TestTurnedPage shows that page space is taken back to the file the way
// the read side brought it out, on the page that the file turns a quarter.
func TestTurnedPage(t *testing.T) {
	before := load(t, testpdf.Sample())
	if size := before.PageSize(1); !near(size.W, 842) || !near(size.H, 595) {
		t.Fatalf("the turned page is %v", size)
	}
	// The boxes of the text come from the read side, so a highlight on a
	// line must come back as the box of that line and cover its letters.
	lines := lineBoxes(t, before, 1)
	if len(lines) < 2 {
		t.Fatalf("the turned page has %d lines of text", len(lines))
	}
	title := lines[0]
	highlight := engine.NewAnnot{Type: engine.Highlight, Rect: title, Quads: []engine.Rect{title}, Color: yellow}
	square := engine.NewAnnot{Type: engine.Square, Rect: engine.Rect{X0: 600, Y0: 300, X1: 700, Y1: 380}, Color: red, Width: 2}
	scribble := engine.NewAnnot{
		Type: engine.Ink, Color: blue, Width: 2,
		Strokes: [][]engine.Point{{{X: 100, Y: 450}, {X: 300, Y: 450}, {X: 300, Y: 550}}},
	}
	signed := engine.NewAnnot{Type: engine.Stamp, Rect: engine.Rect{X0: 400, Y0: 450, X1: 500, Y1: 500}, Image: picture(t)}
	arrow := engine.NewAnnot{Type: engine.Line, From: engine.Point{X: 50, Y: 50}, To: engine.Point{X: 150, Y: 50}, Color: red, Width: 2}
	after := load(t, applied(t, testpdf.Sample(),
		add(1, highlight), add(1, square), add(1, scribble), add(1, signed), add(1, arrow)))
	annots := after.Annots(1)
	if len(annots) != 5 {
		t.Fatalf("the turned page has %d annotations, want 5", len(annots))
	}

	if !same(annots[0].Rect, title) {
		t.Errorf("the highlight is at %v, want it on the title at %v", annots[0].Rect, title)
	}
	if was, is := inked(t, before, 1, title), inked(t, after, 1, title); is < int(title.W()*title.H()*4)*9/10 || was >= is {
		t.Errorf("the title has %d pixels of ink, %d before: it is not covered", is, was)
	}

	if !same(annots[1].Rect, square.Rect) {
		t.Errorf("the square is at %v, want %v", annots[1].Rect, square.Rect)
	}
	if n := painted(t, after, 1, square.Rect, red); n < 500 {
		t.Errorf("the square has %d red pixels in its box", n)
	}

	// The scribble goes right and then down, as it was drawn.
	strokes := engine.Rect{X0: 100, Y0: 450, X1: 300, Y1: 550}
	if !around(annots[2].Rect, strokes, 4) {
		t.Errorf("the drawing is at %v, want it around %v", annots[2].Rect, strokes)
	}
	if n := painted(t, after, 1, engine.Rect{X0: 150, Y0: 445, X1: 250, Y1: 455}, blue); n < 300 {
		t.Errorf("the first part of the drawing has %d blue pixels", n)
	}
	if n := painted(t, after, 1, engine.Rect{X0: 295, Y0: 480, X1: 305, Y1: 540}, blue); n < 150 {
		t.Errorf("the second part of the drawing has %d blue pixels", n)
	}
	if n := inked(t, after, 1, engine.Rect{X0: 100, Y0: 470, X1: 280, Y1: 550}); n != 0 {
		t.Errorf("the drawing is mirrored: %d pixels of ink below its first part", n)
	}

	// The picture stands upright on the page as it is shown: black on the
	// left and nothing on the right.
	if !same(annots[3].Rect, signed.Rect) {
		t.Errorf("the picture is at %v, want %v", annots[3].Rect, signed.Rect)
	}
	if n := inked(t, after, 1, engine.Rect{X0: 402, Y0: 452, X1: 448, Y1: 498}); n < 46*46*4*9/10 {
		t.Errorf("the left half of the picture has %d pixels of ink", n)
	}
	if n := inked(t, after, 1, engine.Rect{X0: 452, Y0: 452, X1: 498, Y1: 498}); n != 0 {
		t.Errorf("the right half of the picture has %d pixels of ink", n)
	}

	if n := painted(t, after, 1, engine.Rect{X0: 60, Y0: 45, X1: 140, Y1: 55}, red); n < 100 {
		t.Errorf("the line has %d red pixels", n)
	}

	// Nothing is drawn anywhere else: all that was added is in the boxes
	// of the annotations.
	added := inked(t, after, 1, pageBox(after, 1)) - inked(t, before, 1, pageBox(before, 1))
	inBoxes := 0
	for _, a := range annots {
		box := grown(a.Rect, 1)
		inBoxes += inked(t, after, 1, box) - inked(t, before, 1, box)
	}
	if added != inBoxes || added == 0 {
		t.Errorf("%d pixels of ink were added to the page and %d inside the annotations", added, inBoxes)
	}
}

// TestTurnedRules is about the three kinds of markup that the library
// cannot draw on a turned page; see ruled.
func TestTurnedRules(t *testing.T) {
	before := load(t, testpdf.Sample())
	line := engine.Rect{X0: 100, Y0: 300, X1: 400, Y1: 316}
	top := engine.Rect{X0: 100, Y0: 296, X1: 400, Y1: 305}
	middle := engine.Rect{X0: 100, Y0: 305, X1: 400, Y1: 311}
	bottom := engine.Rect{X0: 100, Y0: 311, X1: 400, Y1: 318}
	kinds := []engine.AnnotType{engine.Underline, engine.StrikeOut, engine.Squiggly}
	places := []engine.Rect{bottom, middle, bottom}
	for i, kind := range kinds {
		want := engine.NewAnnot{
			Type: kind, Rect: line, Quads: []engine.Rect{line},
			Color: red, Contents: "A rule", Author: "Ada",
		}
		after := load(t, applied(t, testpdf.Sample(), add(1, want)))
		got := last(t, after, 1)
		checkAnnot(t, got, "Ink", want)
		if !around(grown(line, 3), got.Rect, 20) {
			t.Errorf("the %s is at %v, want it inside %v", kind, got.Rect, line)
		}
		if n := painted(t, after, 1, places[i], red); n < int(line.W()) {
			t.Errorf("the %s has %d red pixels where its line belongs", kind, n)
		}
		if was, is := inked(t, before, 1, top), inked(t, after, 1, top); is != was {
			t.Errorf("the %s drew over the top of the text: %d pixels of ink, %d before", kind, is, was)
		}
	}
	// A highlight fills its box and is a real highlight on a turned page too.
	want := engine.NewAnnot{Type: engine.Highlight, Rect: line, Quads: []engine.Rect{line}, Color: yellow}
	after := load(t, applied(t, testpdf.Sample(), add(1, want)))
	if got := last(t, after, 1); got.Type != "Highlight" || !same(got.Rect, line) {
		t.Errorf("the highlight is a %s at %v", got.Type, got.Rect)
	}
}

// TestTurnedText is about the two kinds that the library can only write
// along the sheet: on a turned page their letters would lie on their side,
// so they are refused there. A note has no letters on the page.
func TestTurnedText(t *testing.T) {
	box := engine.Rect{X0: 100, Y0: 300, X1: 400, Y1: 340}
	text := engine.NewAnnot{Type: engine.FreeText, Rect: box, Color: red, Contents: "Typed on the page"}
	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{add(1, text)}); !errors.Is(err, errTurned) {
		t.Errorf("text on the turned page gave %v", err)
	}
	named := engine.NewAnnot{Type: engine.Stamp, Rect: box, Stamp: "Approved"}
	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{add(1, named)}); !errors.Is(err, errTurned) {
		t.Errorf("a stamp with a name on the turned page gave %v", err)
	}
	note := engine.NewAnnot{Type: engine.Note, Rect: box, Color: yellow, Contents: "Do not forget"}
	after := load(t, applied(t, testpdf.Sample(), add(1, note)))
	if got := last(t, after, 1); got.Type != "Text" || !same(got.Rect, engine.Rect{X0: 100, Y0: 300, X1: 120, Y1: 320}) {
		t.Errorf("the note is a %s at %v", got.Type, got.Rect)
	}
}

// TestCroppedPage is the same proof on the page of which the file shows a
// part: 400 by 500 points out of the middle of the sheet.
func TestCroppedPage(t *testing.T) {
	before := load(t, testpdf.Sample())
	if size := before.PageSize(3); !near(size.W, 400) || !near(size.H, 500) {
		t.Fatalf("the cropped page is %v", size)
	}
	lines := lineBoxes(t, before, 3)
	if len(lines) == 0 {
		t.Fatal("the cropped page shows no text")
	}
	text := lines[len(lines)-1]
	highlight := engine.NewAnnot{Type: engine.Highlight, Rect: text, Quads: []engine.Rect{text}, Color: yellow}
	square := engine.NewAnnot{Type: engine.Square, Rect: engine.Rect{X0: 20, Y0: 30, X1: 120, Y1: 90}, Color: red, Width: 2}
	corner := engine.NewAnnot{Type: engine.Circle, Rect: engine.Rect{X0: 370, Y0: 470, X1: 400, Y1: 500}, Color: blue, Width: 2}
	scribble := engine.NewAnnot{
		Type: engine.Ink, Color: blue, Width: 2,
		Strokes: [][]engine.Point{{{X: 200, Y: 300}, {X: 300, Y: 300}, {X: 300, Y: 400}}},
	}
	after := load(t, applied(t, testpdf.Sample(), add(3, highlight), add(3, square), add(3, corner), add(3, scribble)))
	annots := after.Annots(3)
	if len(annots) != 4 {
		t.Fatalf("the cropped page has %d annotations, want 4", len(annots))
	}
	if !same(annots[0].Rect, text) {
		t.Errorf("the highlight is at %v, want it on the text at %v", annots[0].Rect, text)
	}
	if was, is := inked(t, before, 3, text), inked(t, after, 3, text); is < int(text.W()*text.H()*4)*9/10 || was >= is {
		t.Errorf("the text has %d pixels of ink, %d before: it is not covered", is, was)
	}
	if !same(annots[1].Rect, square.Rect) {
		t.Errorf("the square is at %v, want %v", annots[1].Rect, square.Rect)
	}
	if n := painted(t, after, 3, square.Rect, red); n < 500 {
		t.Errorf("the square has %d red pixels in its box", n)
	}
	if !same(annots[2].Rect, corner.Rect) {
		t.Errorf("the circle is at %v, want %v", annots[2].Rect, corner.Rect)
	}
	if n := painted(t, after, 3, corner.Rect, blue); n < 100 {
		t.Errorf("the circle in the corner has %d blue pixels", n)
	}
	if n := painted(t, after, 3, engine.Rect{X0: 295, Y0: 330, X1: 305, Y1: 390}, blue); n < 150 {
		t.Errorf("the second part of the drawing has %d blue pixels", n)
	}
	added := inked(t, after, 3, pageBox(after, 3)) - inked(t, before, 3, pageBox(before, 3))
	inBoxes := 0
	for _, a := range annots {
		box := grown(a.Rect, 1)
		inBoxes += inked(t, after, 3, box) - inked(t, before, 3, box)
	}
	if added != inBoxes || added == 0 {
		t.Errorf("%d pixels of ink were added to the page and %d inside the annotations", added, inBoxes)
	}
}

// TestEveryTurn makes a cropped page for each of the four turns a file can
// ask for, and puts a square, a drawing and a picture on it.
func TestEveryTurn(t *testing.T) {
	for _, turn := range []int{0, 90, 180, 270} {
		s := testpdf.NewSimple(testpdf.Page{
			Rotate: turn, Crop: [4]float64{50, 300, 450, 800},
			Content: testpdf.Text(72, 690, 12, "A page that is turned and cropped."),
		})
		data := s.Bytes()
		before := load(t, data)
		size := before.PageSize(0)
		if turn%180 == 0 && (!near(size.W, 400) || !near(size.H, 500)) || turn%180 != 0 && (!near(size.W, 500) || !near(size.H, 400)) {
			t.Fatalf("turn %d: the page is %v", turn, size)
		}
		lines := lineBoxes(t, before, 0)
		if len(lines) != 1 {
			t.Fatalf("turn %d: the page has %d lines of text", turn, len(lines))
		}
		highlight := engine.NewAnnot{Type: engine.Highlight, Rect: lines[0], Quads: lines, Color: yellow}
		square := engine.NewAnnot{Type: engine.Square, Rect: engine.Rect{X0: 10, Y0: 20, X1: 90, Y1: 60}, Color: red, Width: 2}
		scribble := engine.NewAnnot{
			Type: engine.Ink, Color: blue, Width: 2,
			Strokes: [][]engine.Point{{{X: 150, Y: 250}, {X: 250, Y: 250}, {X: 250, Y: 350}}},
		}
		signed := engine.NewAnnot{Type: engine.Stamp, Rect: engine.Rect{X0: 300, Y0: 100, X1: 380, Y1: 140}, Image: picture(t)}
		after := load(t, applied(t, data, add(0, highlight), add(0, square), add(0, scribble), add(0, signed)))
		annots := after.Annots(0)
		if len(annots) != 4 {
			t.Fatalf("turn %d: the page has %d annotations, want 4", turn, len(annots))
		}
		if !same(annots[0].Rect, lines[0]) {
			t.Errorf("turn %d: the highlight is at %v, want it on the text at %v", turn, annots[0].Rect, lines[0])
		}
		if was, is := inked(t, before, 0, lines[0]), inked(t, after, 0, lines[0]); is < int(lines[0].W()*lines[0].H()*4)*9/10 || was >= is {
			t.Errorf("turn %d: the text has %d pixels of ink, %d before: it is not covered", turn, is, was)
		}
		if !same(annots[1].Rect, square.Rect) {
			t.Errorf("turn %d: the square is at %v, want %v", turn, annots[1].Rect, square.Rect)
		}
		if n := painted(t, after, 0, square.Rect, red); n < 500 {
			t.Errorf("turn %d: the square has %d red pixels in its box", turn, n)
		}
		if !around(annots[2].Rect, engine.Rect{X0: 150, Y0: 250, X1: 250, Y1: 350}, 4) {
			t.Errorf("turn %d: the drawing is at %v", turn, annots[2].Rect)
		}
		if n := painted(t, after, 0, engine.Rect{X0: 170, Y0: 245, X1: 230, Y1: 255}, blue); n < 200 {
			t.Errorf("turn %d: the first part of the drawing has %d blue pixels", turn, n)
		}
		if n := painted(t, after, 0, engine.Rect{X0: 245, Y0: 280, X1: 255, Y1: 340}, blue); n < 200 {
			t.Errorf("turn %d: the second part of the drawing has %d blue pixels", turn, n)
		}
		if !same(annots[3].Rect, signed.Rect) {
			t.Errorf("turn %d: the picture is at %v, want %v", turn, annots[3].Rect, signed.Rect)
		}
		if n := inked(t, after, 0, engine.Rect{X0: 302, Y0: 102, X1: 338, Y1: 138}); n < 36*36*4*9/10 {
			t.Errorf("turn %d: the left half of the picture has %d pixels of ink", turn, n)
		}
		if n := inked(t, after, 0, engine.Rect{X0: 342, Y0: 102, X1: 378, Y1: 138}); n != 0 {
			t.Errorf("turn %d: the right half of the picture has %d pixels of ink", turn, n)
		}
		added := inked(t, after, 0, pageBox(after, 0)) - inked(t, before, 0, pageBox(before, 0))
		inBoxes := 0
		for _, a := range annots {
			box := grown(a.Rect, 1)
			inBoxes += inked(t, after, 0, box) - inked(t, before, 0, box)
		}
		if added != inBoxes || added == 0 {
			t.Errorf("turn %d: %d pixels of ink were added to the page and %d inside the annotations", turn, added, inBoxes)
		}
	}
}

// field finds a form field by its name.
func field(t *testing.T, d engine.Document, name string) engine.Field {
	t.Helper()
	for _, f := range d.Fields() {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("there is no field %q", name)
	return engine.Field{}
}

// set is the change that gives a field a value.
func set(name, value string) engine.Change {
	return engine.Change{Op: engine.SetField, Field: name, Value: value}
}

func TestFields(t *testing.T) {
	before := load(t, testpdf.Sample())
	if f := field(t, before, "newsletter"); f.Value != "Off" || f.OnValue != "Yes" {
		t.Fatalf("the check box is %q and stands for %q", f.Value, f.OnValue)
	}
	out := applied(t, testpdf.Sample(),
		set("name", "Grace Hopper"), set("newsletter", "Yes"), set("country", "Belgium"))
	after := load(t, out)

	name := field(t, after, "name")
	if name.Value != "Grace Hopper" || name.Type != engine.FieldText {
		t.Errorf("the name is %q", name.Value)
	}
	box := field(t, after, "newsletter")
	if box.Value != "Yes" || box.Type != engine.FieldCheck {
		t.Errorf("the check box is %q, want Yes", box.Value)
	}
	country := field(t, after, "country")
	if country.Value != "Belgium" || len(country.Options) != 3 {
		t.Errorf("the country is %q out of %v", country.Value, country.Options)
	}
	// The fields are drawn with their new values.
	if was, is := inked(t, before, 2, box.Rect), inked(t, after, 2, box.Rect); is <= was {
		t.Errorf("the check box has %d pixels of ink, %d before: it is not ticked", is, was)
	}
	if n := inked(t, after, 2, name.Rect); n < 200 {
		t.Errorf("the name has %d pixels of ink", n)
	}
	if n := inked(t, after, 2, country.Rect); n < 200 {
		t.Errorf("the country has %d pixels of ink", n)
	}
	// A longer name is drawn with more letters.
	longer := load(t, applied(t, out, set("name", "Rear Admiral Grace Brewster Hopper")))
	if short, long := inked(t, after, 2, name.Rect), inked(t, longer, 2, name.Rect); long <= short {
		t.Errorf("the longer name has %d pixels of ink and the shorter %d", long, short)
	}

	// The box is cleared again, on top of the file in which it was set.
	cleared := load(t, applied(t, out, set("newsletter", "Off"), set("name", "")))
	if f := field(t, cleared, "newsletter"); f.Value != "Off" {
		t.Errorf("the cleared check box is %q", f.Value)
	}
	if f := field(t, cleared, "name"); f.Value != "" {
		t.Errorf("the cleared name is %q", f.Value)
	}
	if ticked, empty := inked(t, after, 2, box.Rect), inked(t, cleared, 2, box.Rect); empty >= ticked {
		t.Errorf("the cleared check box has %d pixels of ink and the ticked one %d", empty, ticked)
	}
	// The annotations of the page are as they were.
	if annots := after.Annots(2); len(annots) != 1 || annots[0].Index != 3 || annots[0].Contents != "Fill this in" {
		t.Errorf("the note of the form is now %+v", annots)
	}
	if errs := after.Errors(); len(errs) != 0 {
		t.Errorf("errors on reading: %v", errs)
	}

	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{set("nobody", "x")}); err == nil {
		t.Error("a field that does not exist was set")
	}
	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{set("country", "Atlantis")}); err == nil {
		t.Error("the country was set to one that is not in the list")
	}
}

// sheet writes a file of one page by hand. fill adds the objects that the
// page needs and returns what goes into the /Annots of the page and into
// the catalog.
func sheet(fill func(b *testpdf.Builder, page, font int) (annots, catalog string)) []byte {
	b := &testpdf.Builder{}
	font := b.Add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	tree, root, page := b.Reserve(), b.Reserve(), b.Reserve()
	content := b.Stream("", testpdf.Text(72, 740, 12, "A page of a test"))
	annots, catalog := fill(b, page, font)
	b.Set(page, fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 595 842] /Contents %d 0 R"+
		" /Resources << /Font << /F1 %d 0 R >> >> /Annots [%s] >>", tree, content, font, annots))
	b.Set(tree, fmt.Sprintf("<< /Type /Pages /Count 1 /Kids [%d 0 R] >>", page))
	b.Set(root, fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R %s >>", tree, catalog))
	return b.Bytes(root, 0)
}

// choices is a form with a group of radio buttons and a list, which the
// sample does not have.
func choices() []byte {
	return sheet(func(b *testpdf.Builder, page, font int) (string, string) {
		const form = "/Type /XObject /Subtype /Form /BBox [0 0 16 16]"
		on, off := b.Stream(form, "0 g 4 4 8 8 re f"), b.Stream(form, "")
		group := b.Reserve()
		button := func(name string, x int) int {
			return b.Add(fmt.Sprintf("<< /Type /Annot /Subtype /Widget /Parent %d 0 R /Rect [%d 700 %d 716] /AS /Off /F 4"+
				" /AP << /N << /%s %d 0 R /Off %d 0 R >> >> /P %d 0 R >>", group, x, x+16, name, on, off, page))
		}
		small, large := button("Small", 100), button("Large", 140)
		b.Set(group, fmt.Sprintf("<< /FT /Btn /Ff 49152 /T (size) /V /Off /Kids [%d 0 R %d 0 R] >>", small, large))
		list := b.Add(fmt.Sprintf("<< /Type /Annot /Subtype /Widget /FT /Ch /T (colour) /V (Red) /Opt [(Red) (Green) (Blue)]"+
			" /Rect [100 600 300 660] /DA (/F1 12 Tf 0 g) /F 4 /P %d 0 R >>", page))
		return fmt.Sprintf("%d 0 R %d 0 R %d 0 R", small, large, list),
			fmt.Sprintf("/AcroForm << /Fields [%d 0 R %d 0 R] /DA (/F1 12 Tf 0 g) /DR << /Font << /F1 %d 0 R >> >> >>", group, list, font)
	})
}

func TestRadioAndList(t *testing.T) {
	data := choices()
	before := load(t, data)
	if f := field(t, before, "size"); f.Type != engine.FieldRadio || f.Value != "Off" {
		t.Fatalf("the radio buttons are a field of type %d with the value %q", f.Type, f.Value)
	}
	if f := field(t, before, "colour"); f.Type != engine.FieldList || f.Value != "Red" {
		t.Fatalf("the list is a field of type %d with the value %q", f.Type, f.Value)
	}
	out := applied(t, data, set("size", "Large"), set("colour", "Blue"))
	after := load(t, out)
	if f := field(t, after, "size"); f.Value != "Large" {
		t.Errorf("the size is %q, want Large", f.Value)
	}
	if f := field(t, after, "colour"); f.Value != "Blue" {
		t.Errorf("the colour is %q, want Blue", f.Value)
	}
	// The library draws both buttons again as rings, with a dot in the one
	// that is on.
	large := engine.Rect{X0: 140, Y0: 842 - 716, X1: 156, Y1: 842 - 700}
	small := engine.Rect{X0: 100, Y0: 842 - 716, X1: 116, Y1: 842 - 700}
	if on, off := inked(t, after, 0, large), inked(t, after, 0, small); off == 0 || on < off+50 {
		t.Errorf("the button that is on has %d pixels of ink and the other %d", on, off)
	}
	off := load(t, applied(t, out, set("size", "Off")))
	if f := field(t, off, "size"); f.Value != "Off" {
		t.Errorf("the size is %q after it was switched off", f.Value)
	}
	if was, is := inked(t, off, 0, large), inked(t, off, 0, small); was != is {
		t.Errorf("the button that was switched off has %d pixels of ink and the other %d", was, is)
	}
	// And the other way around, on top of that.
	back := load(t, applied(t, out, set("size", "Small")))
	if f := field(t, back, "size"); f.Value != "Small" {
		t.Errorf("the size is %q, want Small", f.Value)
	}
	if on, off := inked(t, back, 0, small), inked(t, back, 0, large); on < off+50 {
		t.Errorf("the button that is on has %d pixels of ink and the other %d", on, off)
	}
	if _, err := engine.Apply(data, "", []engine.Change{set("size", "Huge")}); err == nil {
		t.Error("a radio button that does not exist was switched on")
	}
	if _, err := engine.Apply(data, "", []engine.Change{set("colour", "Pink")}); err == nil {
		t.Error("the list was set to a value that is not in it")
	}
}

func TestDelete(t *testing.T) {
	square := engine.NewAnnot{Type: engine.Square, Rect: engine.Rect{X0: 100, Y0: 400, X1: 200, Y1: 460}, Color: red, Width: 2, Contents: "one"}
	circle := engine.NewAnnot{Type: engine.Circle, Rect: engine.Rect{X0: 250, Y0: 400, X1: 350, Y1: 460}, Color: blue, Width: 2, Contents: "two"}
	line := engine.NewAnnot{Type: engine.Line, From: engine.Point{X: 400, Y: 400}, To: engine.Point{X: 500, Y: 460}, Color: red, Contents: "three"}
	// Page 2 has three form fields and a note in its list.
	full := applied(t, testpdf.Sample(), add(2, square), add(2, circle), add(2, line))
	d := load(t, full)
	annots := d.Annots(2)
	if len(annots) != 4 || annots[1].Index != 4 || annots[1].Contents != "one" {
		t.Fatalf("the page has %+v", annots)
	}

	// The square goes, in a second save on top of the first.
	out := applied(t, full, engine.Change{Op: engine.DeleteAnnot, Page: 2, Index: annots[1].Index, Was: annots[1]})
	after := load(t, out)
	annots = after.Annots(2)
	if len(annots) != 3 {
		t.Fatalf("the page has %d annotations after one was removed, want 3", len(annots))
	}
	if annots[0].Contents != "Fill this in" || annots[1].Contents != "two" || annots[2].Contents != "three" {
		t.Errorf("the order changed: %q, %q, %q", annots[0].Contents, annots[1].Contents, annots[2].Contents)
	}
	if annots[0].Index != 3 || annots[1].Index != 4 || annots[2].Index != 5 {
		t.Errorf("the indexes are %d, %d and %d, want 3, 4 and 5", annots[0].Index, annots[1].Index, annots[2].Index)
	}
	if n := inked(t, after, 2, square.Rect); n != 0 {
		t.Errorf("the square is still drawn: %d pixels of ink", n)
	}
	if n := inked(t, after, 2, circle.Rect); n == 0 {
		t.Error("the circle is gone as well")
	}
	if got := len(after.Fields()); got != 3 {
		t.Errorf("the form has %d fields after an annotation was removed, want 3", got)
	}

	// Added and removed in one go leaves the file with what was there.
	none := load(t, applied(t, testpdf.Sample(), add(2, square), engine.Change{Op: engine.DeleteAnnot, Page: 2, Index: 4}))
	if annots := none.Annots(2); len(annots) != 1 || annots[0].Contents != "Fill this in" {
		t.Errorf("the page has %+v", annots)
	}

	// The highlight that was in the file goes, and the links stay.
	plain := load(t, applied(t, testpdf.Sample(), engine.Change{Op: engine.DeleteAnnot, Page: 0, Index: 2}))
	if annots := plain.Annots(0); len(annots) != 0 {
		t.Errorf("the first page still has %+v", annots)
	}
	if links := plain.Links(0); len(links) != 2 {
		t.Errorf("the first page has %d links, want 2", len(links))
	}

	for _, index := range []int{-1, 7, 100} {
		if _, err := engine.Apply(full, "", []engine.Change{{Op: engine.DeleteAnnot, Page: 2, Index: index}}); err == nil {
			t.Errorf("annotation %d, which is not there, was removed", index)
		}
	}
	// A form field and a link are not annotations of the read side.
	if _, err := engine.Apply(full, "", []engine.Change{{Op: engine.DeleteAnnot, Page: 2, Index: 0}}); err == nil {
		t.Error("a form field was removed as an annotation")
	}
	if _, err := engine.Apply(full, "", []engine.Change{{Op: engine.DeleteAnnot, Page: 0, Index: 0}}); err == nil {
		t.Error("a link was removed as an annotation")
	}
	if _, err := engine.Apply(full, "", []engine.Change{{Op: engine.DeleteAnnot, Page: 9, Index: 0}}); err == nil {
		t.Error("an annotation was removed from a page that is not there")
	}
}

// inline is a page that lists a link inside its /Annots, the way some
// programs write their links, in front of two squares that are objects of
// their own.
func inline() []byte {
	return sheet(func(b *testpdf.Builder, page, font int) (string, string) {
		one := b.Add("<< /Type /Annot /Subtype /Square /Rect [100 100 200 200] /C [1 0 0] /Contents (one) >>")
		two := b.Add("<< /Type /Annot /Subtype /Square /Rect [300 100 400 200] /C [0 0 1] /Contents (two) >>")
		return fmt.Sprintf("<< /Type /Annot /Subtype /Link /Rect [72 730 300 750] /Border [0 0 0]"+
			" /A << /S /URI /URI (https://example.org/) >> >> %d 0 R %d 0 R", one, two), ""
	})
}

// TestInlineAnnotation is about a file in which the two sides do not count
// the annotations of a page alike; see annot. With what the read side said
// of an annotation in the change, the right one is found all the same.
func TestInlineAnnotation(t *testing.T) {
	data := inline()
	before := load(t, data)
	annots := before.Annots(0)
	if len(annots) != 2 || annots[0].Index != 1 || annots[0].Contents != "one" || annots[1].Index != 2 {
		t.Fatalf("the page has %+v", annots)
	}

	after := load(t, applied(t, data, engine.Change{Op: engine.DeleteAnnot, Page: 0, Index: annots[0].Index, Was: annots[0]}))
	if left := after.Annots(0); len(left) != 1 || left[0].Contents != "two" {
		t.Errorf("after the first square was removed the page has %+v", left)
	}
	if links := after.Links(0); len(links) != 1 {
		t.Errorf("the page has %d links, want 1", len(links))
	}

	to := engine.Rect{X0: 300, Y0: 300, X1: 400, Y1: 400}
	after = load(t, applied(t, data, engine.Change{
		Op: engine.EditAnnot, Page: 0, Index: annots[1].Index, Was: annots[1],
		Annot: engine.NewAnnot{Rect: to, Contents: "moved"},
	}))
	now := after.Annots(0)
	if len(now) != 2 || now[0].Contents != "one" || !same(now[0].Rect, annots[0].Rect) {
		t.Errorf("the first square changed: %+v", now)
	}
	if len(now) != 2 || now[1].Contents != "moved" || !same(now[1].Rect, to) {
		t.Errorf("the second square is not moved: %+v", now)
	}

	// An annotation that is added to such a page can be removed again.
	circle := engine.NewAnnot{Type: engine.Circle, Rect: engine.Rect{X0: 100, Y0: 300, X1: 200, Y1: 400}, Color: blue, Contents: "three"}
	added := applied(t, data, add(0, circle))
	third := last(t, load(t, added), 0)
	if third.Index != 3 || third.Contents != "three" {
		t.Fatalf("the new circle is %+v", third)
	}
	after = load(t, applied(t, added, engine.Change{Op: engine.DeleteAnnot, Page: 0, Index: third.Index, Was: third}))
	if left := after.Annots(0); len(left) != 2 || left[0].Contents != "one" || left[1].Contents != "two" {
		t.Errorf("after the circle was removed the page has %+v", left)
	}

	// An annotation that is not where the read side saw it is left alone.
	gone := annots[0]
	gone.Rect = engine.Rect{X0: 10, Y0: 10, X1: 20, Y1: 20}
	if _, err := engine.Apply(data, "", []engine.Change{{Op: engine.DeleteAnnot, Page: 0, Index: gone.Index, Was: gone}}); err == nil {
		t.Error("an annotation was removed that is not the one of the read side")
	}
	other := annots[0]
	other.Type = "Circle"
	if _, err := engine.Apply(data, "", []engine.Change{{Op: engine.DeleteAnnot, Page: 0, Index: other.Index, Was: other}}); err == nil {
		t.Error("a square was removed as a circle")
	}
}

func TestEdit(t *testing.T) {
	before := load(t, testpdf.Sample())
	was := before.Annots(0)[0]
	if was.Type != "Highlight" || was.Index != 2 {
		t.Fatalf("the first page starts with %+v", was)
	}
	// Only the text: the box stays.
	out := applied(t, testpdf.Sample(), engine.Change{
		Op: engine.EditAnnot, Page: 0, Index: 2, Annot: engine.NewAnnot{Contents: "Changed"},
	})
	after := load(t, out)
	got := after.Annots(0)[0]
	if got.Contents != "Changed" || got.Author != was.Author || got.Type != "Highlight" || !same(got.Rect, was.Rect) {
		t.Errorf("the highlight is now %+v", got)
	}
	if !got.HasColor || got.Color != was.Color {
		t.Errorf("the colour went from %v to %v", was.Color, got.Color)
	}

	// The highlight moves down the page, and is drawn there.
	to := engine.Rect{X0: 100, Y0: 600, X1: 400, Y1: 620}
	moved := load(t, applied(t, out, engine.Change{
		Op: engine.EditAnnot, Page: 0, Index: 2, Annot: engine.NewAnnot{Rect: to, Contents: "Moved"},
	}))
	got = moved.Annots(0)[0]
	if got.Contents != "Moved" || !same(got.Rect, to) || got.Index != 2 {
		t.Errorf("the highlight is now %+v, want it at %v", got, to)
	}
	if n := painted(t, moved, 0, to, yellow); n < int(to.W()*to.H()*4)*9/10 {
		t.Errorf("the highlight has %d yellow pixels in its new place", n)
	}

	// A drawing takes its lines along.
	scribble := engine.NewAnnot{
		Type: engine.Ink, Color: blue, Width: 2, Contents: "A scribble",
		Strokes: [][]engine.Point{{{X: 100, Y: 400}, {X: 200, Y: 400}, {X: 200, Y: 450}}},
	}
	drawn := applied(t, testpdf.Sample(), add(0, scribble))
	from := last(t, load(t, drawn), 0)
	there := engine.Rect{X0: from.Rect.X0 + 200, Y0: from.Rect.Y0 + 150, X1: from.Rect.X1 + 200, Y1: from.Rect.Y1 + 150}
	shifted := load(t, applied(t, drawn, engine.Change{
		Op: engine.EditAnnot, Page: 0, Index: from.Index, Annot: engine.NewAnnot{Rect: there, Contents: "A scribble"},
	}))
	got = last(t, shifted, 0)
	if got.Type != "Ink" || !same(got.Rect, there) {
		t.Errorf("the drawing is a %s at %v, want it at %v", got.Type, got.Rect, there)
	}
	if n := painted(t, shifted, 0, engine.Rect{X0: 320, Y0: 545, X1: 380, Y1: 555}, blue); n < 200 {
		t.Errorf("the drawing has %d blue pixels in its new place", n)
	}
	if n := inked(t, shifted, 0, from.Rect); n != 0 {
		t.Errorf("the drawing left %d pixels of ink behind", n)
	}

	// A line does too, and so does a square.
	line := engine.NewAnnot{Type: engine.Line, From: engine.Point{X: 100, Y: 400}, To: engine.Point{X: 200, Y: 400}, Color: red, Width: 2}
	lined := applied(t, testpdf.Sample(), add(0, line))
	from = last(t, load(t, lined), 0)
	there = engine.Rect{X0: from.Rect.X0, Y0: from.Rect.Y0 + 200, X1: from.Rect.X1, Y1: from.Rect.Y1 + 200}
	shifted = load(t, applied(t, lined, engine.Change{
		Op: engine.EditAnnot, Page: 0, Index: from.Index, Annot: engine.NewAnnot{Rect: there},
	}))
	if got = last(t, shifted, 0); !same(got.Rect, there) {
		t.Errorf("the line is at %v, want %v", got.Rect, there)
	}
	if n := painted(t, shifted, 0, engine.Rect{X0: 110, Y0: 595, X1: 190, Y1: 605}, red); n < 100 {
		t.Errorf("the line has %d red pixels in its new place", n)
	}
	if n := inked(t, shifted, 0, from.Rect); n != 0 {
		t.Errorf("the line left %d pixels of ink behind", n)
	}

	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{{Op: engine.EditAnnot, Page: 0, Index: 7}}); err == nil {
		t.Error("an annotation that is not there was changed")
	}
}

// TestOtherStamp is about a stamp that another program drew itself, under a
// name of its own. The library would draw an empty frame in its place when
// it moves, so it stays where it is; its text can change and it can go.
func TestOtherStamp(t *testing.T) {
	data := sheet(func(b *testpdf.Builder, page, font int) (string, string) {
		drawing := b.Stream("/Type /XObject /Subtype /Form /BBox [0 0 100 50]", "1 0 0 rg 0 0 100 50 re f")
		stamp := b.Add(fmt.Sprintf("<< /Type /Annot /Subtype /Stamp /Name /MyOwn /Rect [100 600 200 650]"+
			" /Contents (custom) /F 4 /AP << /N %d 0 R >> >>", drawing))
		return fmt.Sprintf("%d 0 R", stamp), ""
	})
	before := load(t, data)
	was := last(t, before, 0)
	if was.Type != "Stamp" || painted(t, before, 0, was.Rect, red) < 15000 {
		t.Fatalf("the stamp is %+v", was)
	}
	to := engine.Rect{X0: 300, Y0: 400, X1: 400, Y1: 450}
	move := engine.Change{Op: engine.EditAnnot, Page: 0, Index: was.Index, Was: was, Annot: engine.NewAnnot{Rect: to, Contents: "custom"}}
	if _, err := engine.Apply(data, "", []engine.Change{move}); err == nil {
		t.Error("a stamp of another program was moved, and drawn again as another stamp")
	}
	says := engine.Change{Op: engine.EditAnnot, Page: 0, Index: was.Index, Was: was, Annot: engine.NewAnnot{Contents: "seen"}}
	after := load(t, applied(t, data, says))
	if got := last(t, after, 0); got.Contents != "seen" || !same(got.Rect, was.Rect) {
		t.Errorf("the stamp is now %+v", got)
	}
	if n := painted(t, after, 0, was.Rect, red); n < 15000 {
		t.Errorf("the stamp lost its drawing: %d red pixels", n)
	}
	gone := load(t, applied(t, data, engine.Change{Op: engine.DeleteAnnot, Page: 0, Index: was.Index, Was: was}))
	if annots := gone.Annots(0); len(annots) != 0 {
		t.Errorf("the stamp is still there: %+v", annots)
	}

	// The stamps of this package do move, with their drawing.
	named := engine.NewAnnot{Type: engine.Stamp, Rect: engine.Rect{X0: 100, Y0: 320, X1: 250, Y1: 370}, Stamp: "Approved"}
	signed := engine.NewAnnot{Type: engine.Stamp, Rect: engine.Rect{X0: 300, Y0: 320, X1: 400, Y1: 370}, Image: picture(t)}
	stamped := applied(t, testpdf.Sample(), add(0, named), add(0, signed))
	annots := load(t, stamped).Annots(0)
	down := func(r engine.Rect) engine.Rect {
		return engine.Rect{X0: r.X0, Y0: r.Y0 + 300, X1: r.X1, Y1: r.Y1 + 300}
	}
	moved := load(t, applied(t, stamped,
		engine.Change{Op: engine.EditAnnot, Page: 0, Index: annots[1].Index, Was: annots[1], Annot: engine.NewAnnot{Rect: down(named.Rect)}},
		engine.Change{Op: engine.EditAnnot, Page: 0, Index: annots[2].Index, Was: annots[2], Annot: engine.NewAnnot{Rect: down(signed.Rect)}}))
	now := moved.Annots(0)
	if !same(now[1].Rect, down(named.Rect)) || !same(now[2].Rect, down(signed.Rect)) {
		t.Errorf("the stamps are at %v and %v", now[1].Rect, now[2].Rect)
	}
	if n := inked(t, moved, 0, down(named.Rect)); n < 2000 {
		t.Errorf("the stamp with a name has %d pixels of ink in its new place", n)
	}
	left := down(signed.Rect)
	left.X1 = left.X0 + left.W()/2 - 2
	if n := inked(t, moved, 0, left); n < int(left.W()*left.H()*4)*8/10 {
		t.Errorf("the picture has %d pixels of ink in its new place", n)
	}
	if n := inked(t, moved, 0, named.Rect) + inked(t, moved, 0, signed.Rect); n != 0 {
		t.Errorf("the stamps left %d pixels of ink behind", n)
	}
}

func TestNoChanges(t *testing.T) {
	out := applied(t, testpdf.Sample())
	if !bytes.Equal(out, testpdf.Sample()) {
		t.Error("the file changed without a change")
	}
	d := load(t, out)
	if d.NumPages() != 4 {
		t.Errorf("the file has %d pages", d.NumPages())
	}
}

// TestStacked saves twice, the second time on top of the first, as the
// program does when the user goes on after a save.
func TestStacked(t *testing.T) {
	square := engine.NewAnnot{Type: engine.Square, Rect: engine.Rect{X0: 100, Y0: 400, X1: 200, Y1: 460}, Color: red, Width: 2, Contents: "one"}
	circle := engine.NewAnnot{Type: engine.Circle, Rect: engine.Rect{X0: 250, Y0: 400, X1: 350, Y1: 460}, Color: blue, Width: 2, Contents: "two"}
	first := applied(t, testpdf.Sample(), add(0, square), set("name", "Grace"))
	second := applied(t, first, add(0, circle), set("country", "Germany"))
	d := load(t, second)
	annots := d.Annots(0)
	if len(annots) != 3 || annots[1].Contents != "one" || annots[2].Contents != "two" {
		t.Fatalf("the page has %+v", annots)
	}
	if annots[1].Index != 3 || annots[2].Index != 4 {
		t.Errorf("the indexes are %d and %d, want 3 and 4", annots[1].Index, annots[2].Index)
	}
	if n := painted(t, d, 0, square.Rect, red); n < 500 {
		t.Errorf("the square of the first save has %d red pixels", n)
	}
	if n := painted(t, d, 0, circle.Rect, blue); n < 500 {
		t.Errorf("the circle of the second save has %d blue pixels", n)
	}
	if f := field(t, d, "name"); f.Value != "Grace" {
		t.Errorf("the name of the first save is %q", f.Value)
	}
	if f := field(t, d, "country"); f.Value != "Germany" {
		t.Errorf("the country of the second save is %q", f.Value)
	}
	if d.NumPages() != 4 || len(d.Outline()) == 0 || len(d.Labels()) != 4 || len(d.Links(0)) != 2 {
		t.Errorf("the file lost something: %d pages, %d bookmarks, %d labels, %d links",
			d.NumPages(), len(d.Outline()), len(d.Labels()), len(d.Links(0)))
	}
	if errs := d.Errors(); len(errs) != 0 {
		t.Errorf("errors on reading: %v", errs)
	}
	// Each save leaves the bytes that were there alone and adds to them.
	if !bytes.HasPrefix(first, testpdf.Sample()) || !bytes.HasPrefix(second, first) {
		t.Error("a save changed the bytes of the file it started from")
	}
}

// everything is a change of every kind, for the tests of the file as a whole.
func everything(t *testing.T) []engine.Change {
	line := engine.Rect{X0: 72, Y0: 141, X1: 300, Y1: 155}
	return []engine.Change{
		add(0, engine.NewAnnot{Type: engine.Highlight, Rect: line, Quads: []engine.Rect{line}, Color: yellow, Contents: "highlight", Author: "Ada"}),
		add(0, engine.NewAnnot{Type: engine.Underline, Rect: line, Quads: []engine.Rect{line}, Color: red, Contents: "underline"}),
		add(0, engine.NewAnnot{Type: engine.StrikeOut, Rect: line, Quads: []engine.Rect{line}, Color: red, Contents: "strike-out"}),
		add(0, engine.NewAnnot{Type: engine.Squiggly, Rect: line, Quads: []engine.Rect{line}, Color: red, Contents: "squiggle"}),
		add(0, engine.NewAnnot{Type: engine.Note, Rect: engine.Rect{X0: 300, Y0: 400, X1: 320, Y1: 420}, Color: yellow, Contents: "note"}),
		add(0, engine.NewAnnot{Type: engine.FreeText, Rect: engine.Rect{X0: 300, Y0: 480, X1: 540, Y1: 520}, Color: red, Contents: "Café (free) text", FontSize: 14}),
		add(0, engine.NewAnnot{Type: engine.Ink, Color: blue, Width: 2, Contents: "ink", Strokes: [][]engine.Point{{{X: 100, Y: 600}, {X: 150, Y: 640}, {X: 200, Y: 600}}}}),
		add(0, engine.NewAnnot{Type: engine.Square, Rect: engine.Rect{X0: 100, Y0: 660, X1: 200, Y1: 720}, Color: red, Width: 2, Contents: "square"}),
		add(0, engine.NewAnnot{Type: engine.Circle, Rect: engine.Rect{X0: 250, Y0: 660, X1: 350, Y1: 720}, Color: blue, Width: 2, Contents: "circle"}),
		add(0, engine.NewAnnot{Type: engine.Line, From: engine.Point{X: 400, Y: 660}, To: engine.Point{X: 500, Y: 720}, Color: red, Width: 2, Contents: "line"}),
		add(0, engine.NewAnnot{Type: engine.Stamp, Rect: engine.Rect{X0: 100, Y0: 740, X1: 250, Y1: 790}, Stamp: "Draft", Contents: "stamp"}),
		add(0, engine.NewAnnot{Type: engine.Stamp, Rect: engine.Rect{X0: 300, Y0: 740, X1: 400, Y1: 790}, Image: picture(t), Contents: "picture"}),
		add(1, engine.NewAnnot{Type: engine.Underline, Rect: line, Quads: []engine.Rect{line}, Color: red, Contents: "turned"}),
		add(1, engine.NewAnnot{Type: engine.Stamp, Rect: engine.Rect{X0: 300, Y0: 300, X1: 400, Y1: 350}, Image: picture(t), Contents: "turned picture"}),
		add(3, engine.NewAnnot{Type: engine.Square, Rect: engine.Rect{X0: 20, Y0: 30, X1: 120, Y1: 90}, Color: red, Contents: "cropped"}),
		{Op: engine.EditAnnot, Page: 0, Index: 2, Annot: engine.NewAnnot{Rect: engine.Rect{X0: 100, Y0: 560, X1: 300, Y1: 580}, Contents: "moved"}},
		{Op: engine.DeleteAnnot, Page: 2, Index: 3},
		set("name", "Grace Hopper"), set("country", "Belgium"),
	}
}

// checkEverything reads the file that everything made.
func checkEverything(t *testing.T, data []byte) {
	t.Helper()
	d := load(t, data)
	want := []string{"moved", "highlight", "underline", "strike-out", "squiggle", "note", "Café (free) text",
		"ink", "square", "circle", "line", "stamp", "picture"}
	kinds := []string{"Highlight", "Highlight", "Underline", "StrikeOut", "Squiggly", "Text", "FreeText",
		"Ink", "Square", "Circle", "Line", "Stamp", "Stamp"}
	annots := d.Annots(0)
	if len(annots) != len(want) {
		t.Fatalf("the first page has %d annotations, want %d", len(annots), len(want))
	}
	for i, a := range annots {
		if a.Contents != want[i] || a.Type != kinds[i] || a.Index != i+2 {
			t.Errorf("annotation %d is a %s that says %q, want a %s that says %q", a.Index, a.Type, a.Contents, kinds[i], want[i])
		}
	}
	if annots := d.Annots(1); len(annots) != 2 || annots[0].Type != "Ink" || annots[1].Type != "Stamp" {
		t.Errorf("the turned page has %+v", annots)
	}
	if annots := d.Annots(2); len(annots) != 0 {
		t.Errorf("the note of the form is still there: %+v", annots)
	}
	if annots := d.Annots(3); len(annots) != 1 || annots[0].Contents != "cropped" {
		t.Errorf("the cropped page has %+v", annots)
	}
	if f := field(t, d, "name"); f.Value != "Grace Hopper" {
		t.Errorf("the name is %q", f.Value)
	}
	if f := field(t, d, "country"); f.Value != "Belgium" {
		t.Errorf("the country is %q", f.Value)
	}
	for i := range d.NumPages() {
		box := pageBox(d, i)
		if n := inked(t, d, i, box); n < 1000 {
			t.Errorf("page %d has %d pixels of ink", i, n)
		}
	}
	if d.NumPages() != 4 || len(d.Outline()) == 0 || len(d.Labels()) != 4 || len(d.Links(0)) != 2 {
		t.Errorf("the file lost something: %d pages, %d bookmarks, %d labels, %d links",
			d.NumPages(), len(d.Outline()), len(d.Labels()), len(d.Links(0)))
	}
	if errs := d.Errors(); len(errs) != 0 {
		t.Errorf("errors on reading: %v", errs)
	}
}

func TestEverything(t *testing.T) {
	out := applied(t, testpdf.Sample(), everything(t)...)
	checkEverything(t, out)
	if !bytes.HasPrefix(out, testpdf.Sample()) {
		t.Error("the save changed the bytes of the file it started from")
	}
}

// TestWholeFile is the other way to save, for a file that cannot be added
// to: everything is written again.
func TestWholeFile(t *testing.T) {
	out, err := applyTo(testpdf.Sample(), "", everything(t), false)
	if err != nil {
		t.Fatal(err)
	}
	checkEverything(t, out)
	if bytes.HasPrefix(out, testpdf.Sample()) {
		t.Error("the file was added to, not written again")
	}
}

// TestDamagedFile changes a file whose table of objects is wrong, which the
// library has to rebuild and then refuses to add to.
func TestDamagedFile(t *testing.T) {
	data := testpdf.Sample()
	at := bytes.LastIndex(data, []byte("startxref"))
	if at < 0 {
		t.Fatal("the sample has no startxref")
	}
	damaged := append(bytes.Clone(data[:at]), []byte("startxref\n7\n%%EOF\n")...)
	square := engine.NewAnnot{Type: engine.Square, Rect: engine.Rect{X0: 100, Y0: 400, X1: 200, Y1: 460}, Color: red, Width: 2, Contents: "one"}
	out, err := engine.Apply(damaged, "", []engine.Change{add(0, square)})
	if err != nil {
		t.Fatal(err)
	}
	d := load(t, out)
	if got := last(t, d, 0); got.Contents != "one" || !same(got.Rect, square.Rect) {
		t.Errorf("the square is %+v", got)
	}
	if d.NumPages() != 4 {
		t.Errorf("the file has %d pages", d.NumPages())
	}
}

func TestBadInput(t *testing.T) {
	if _, err := engine.Apply([]byte("this is not a PDF"), "", []engine.Change{set("name", "x")}); err == nil {
		t.Error("a file that is not a PDF was changed")
	}
	square := engine.NewAnnot{Type: engine.Square, Rect: engine.Rect{X0: 100, Y0: 400, X1: 200, Y1: 460}}
	for _, page := range []int{-1, 4} {
		if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{add(page, square)}); err == nil {
			t.Errorf("an annotation was put on page %d, which is not there", page)
		}
	}
	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{{Op: engine.Op(99)}}); err == nil {
		t.Error("a change of a kind that does not exist was made")
	}
	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{add(0, engine.NewAnnot{Type: engine.AnnotType(99)})}); err == nil {
		t.Error("an annotation of a kind that does not exist was made")
	}
	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{add(0, engine.NewAnnot{Type: engine.Square})}); !errors.Is(err, errNoSize) {
		t.Errorf("a square without a size gave %v", err)
	}
}

// poppler has the poppler tools read a file and returns what they find wrong
// with it. It is a second opinion on what was written, from a library that
// is neither the one that wrote it nor the one of the read side.
func poppler(t *testing.T, data []byte, password string) []string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "out.pdf")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	var wrong []string
	note := func(tool string, out []byte, err error) {
		if err != nil {
			wrong = append(wrong, fmt.Sprintf("%s: %v", tool, err))
		}
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, "Syntax Error") && !slices.Contains(wrong, line) {
				wrong = append(wrong, line)
			}
		}
	}
	out, err := exec.Command("pdfinfo", "-upw", password, path).CombinedOutput()
	note("pdfinfo", out, err)
	if !strings.Contains(string(out), "Pages:") {
		wrong = append(wrong, "pdfinfo does not count the pages")
	}
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		return wrong
	}
	// Drawing every page reads the annotations and the form.
	out, err = exec.Command("pdftoppm", "-upw", password, "-r", "40", "-png", path, filepath.Join(dir, "page")).CombinedOutput()
	note("pdftoppm", out, err)
	if pages, _ := filepath.Glob(filepath.Join(dir, "page*.png")); len(pages) == 0 {
		wrong = append(wrong, "pdftoppm drew no pages")
	}
	return wrong
}

func TestPoppler(t *testing.T) {
	if _, err := exec.LookPath("pdfinfo"); err != nil {
		t.Skip("pdfinfo is not installed")
	}
	sample := testpdf.Sample()
	if wrong := poppler(t, sample, ""); len(wrong) != 0 {
		t.Fatalf("poppler does not like the sample itself: %v", wrong)
	}
	// A change of every kind, saved by adding to the file.
	first := applied(t, sample, everything(t)...)
	if wrong := poppler(t, first, ""); len(wrong) != 0 {
		t.Errorf("poppler on the changed file: %v", wrong)
	}
	// The same, with the file written again as a whole.
	whole, err := applyTo(sample, "", everything(t), false)
	if err != nil {
		t.Fatal(err)
	}
	if wrong := poppler(t, whole, ""); len(wrong) != 0 {
		t.Errorf("poppler on the file that was written again: %v", wrong)
	}
	// A second save on top of the first.
	second := applied(t, first, set("name", "Ada"), engine.Change{Op: engine.DeleteAnnot, Page: 0, Index: 3},
		add(2, engine.NewAnnot{Type: engine.Circle, Rect: engine.Rect{X0: 100, Y0: 400, X1: 200, Y1: 460}, Color: blue}))
	if wrong := poppler(t, second, ""); len(wrong) != 0 {
		t.Errorf("poppler on the second save: %v", wrong)
	}
	// A form with radio buttons and a list.
	if wrong := poppler(t, applied(t, choices(), set("size", "Large"), set("colour", "Blue")), ""); len(wrong) != 0 {
		t.Errorf("poppler on the form with choices: %v", wrong)
	}
	// A file with a password.
	secret := locked(t, "secret")
	out, err := engine.Apply(secret, "secret", everything(t))
	if err != nil {
		t.Fatal(err)
	}
	if wrong := poppler(t, out, "secret"); len(wrong) != 0 {
		t.Errorf("poppler on the file with a password: %v", wrong)
	}

	// The check box is apart. The form of the sample asks the viewer to draw
	// its fields (/NeedAppearances) and gives it no font for a tick, so
	// poppler has one complaint as soon as the box is ticked. It has it
	// about the sample that is ticked by hand in its bytes, without this
	// package, and nothing may be added to it.
	ticked := bytes.Replace(sample, []byte("/V /Off /AS /Off"), []byte("/V /Yes /AS /Yes"), 1)
	known := poppler(t, ticked, "")
	for _, line := range poppler(t, applied(t, sample, set("newsletter", "Yes")), "") {
		if !slices.Contains(known, line) {
			t.Errorf("poppler on the ticked check box: %s", line)
		}
	}
}
