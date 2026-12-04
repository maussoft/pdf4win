package aspose

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"strings"

	asposepdf "github.com/aspose-pdf-foss/aspose-pdf-foss-for-go"

	"github.com/mevdschee/pdf4win/internal/engine"
)

// noteSize is the side of the icon of a sticky note in points, the size
// that other programs give it.
const noteSize = 20

var (
	errNoSize = errors.New("the annotation has no size")
	// errTurned is for what the library can only draw along the sheet as it
	// lies in the file. On a page that the file turns, the letters of a
	// text or of a stamp would lie on their side, and the library has no
	// way to turn them back or to take a drawing that is made elsewhere.
	errTurned = errors.New("this cannot be put upright on a page that the file turns")
)

// addAnnot puts a new annotation on a page.
func (w *writer) addAnnot(c engine.Change) error {
	page, s, err := w.page(c.Page)
	if err != nil {
		return err
	}
	n := c.Annot
	colour := &asposepdf.Color{R: unit(n.Color[0]), G: unit(n.Color[1]), B: unit(n.Color[2]), A: 1}
	var a asposepdf.Annotation
	switch n.Type {
	case engine.Highlight, engine.Underline, engine.StrikeOut, engine.Squiggly:
		a, err = markup(page, s, n)
	case engine.Note:
		a = note(page, s, n)
	case engine.FreeText:
		a, err = freeText(page, s, n, colour)
	case engine.Ink:
		a, err = ink(page, s, n)
	case engine.Square, engine.Circle:
		a, err = shape(page, s, n)
	case engine.Line:
		line := asposepdf.NewLineAnnotation(page, s.point(n.From), s.point(n.To))
		line.SetBorderWidth(lineWidth(n.Width))
		a = line
	case engine.Stamp:
		a, err = stamp(page, s, n)
	default:
		err = fmt.Errorf("an annotation of kind %d cannot be made", n.Type)
	}
	if err != nil {
		return err
	}
	// The colour of an annotation is /C in the file. For text on the page
	// other programs take that as the colour behind the text, so there the
	// colour is that of the letters only, which freeText has set.
	if n.Type != engine.FreeText {
		a.SetColor(colour)
	}
	if n.Author != "" {
		a.SetTitle(n.Author)
	}
	if n.Contents != "" {
		a.SetContents(n.Contents)
	}
	// The read side draws an annotation from its appearance stream alone, so
	// the drawing is made once more now that everything is set.
	if drawn, ok := a.(interface{ RegenerateAppearance() }); ok {
		drawn.RegenerateAppearance()
	}
	return page.Annotations().Add(a)
}

// unit keeps a part of a colour between 0 and 1.
func unit(v float64) float64 { return min(max(v, 0), 1) }

// lineWidth is the width of a line in points; one that is not given is 1.
func lineWidth(w float64) float64 {
	if w <= 0 {
		return 1
	}
	return w
}

// marker is what the four kinds of text markup have in common.
type marker interface {
	asposepdf.Annotation
	QuadPoints() []asposepdf.QuadPoint
	SetQuadPoints([]asposepdf.QuadPoint)
}

// markup makes a highlight, an underline, a strike-out or a squiggle over
// lines of text. Each line gets its own quad in /QuadPoints: other programs
// call the file damaged without them, and they are how a highlight of three
// lines leaves the margins clean.
func markup(page *asposepdf.Page, s space, n engine.NewAnnot) (asposepdf.Annotation, error) {
	var lines []engine.Rect
	for _, q := range n.Quads {
		if q = q.Normalized(); !q.Empty() {
			lines = append(lines, q)
		}
	}
	box := n.Rect.Normalized()
	if len(lines) == 0 && !box.Empty() {
		lines = append(lines, box)
	}
	if len(lines) == 0 {
		return nil, errNoSize
	}
	// The drawing is cut off at the box, so the box holds every line.
	for _, q := range lines {
		box = box.Union(q)
	}
	if s.turn != 0 && n.Type != engine.Highlight {
		return ruled(page, s, n.Type, lines), nil
	}
	var a marker
	switch n.Type {
	case engine.Underline:
		a = asposepdf.NewUnderlineAnnotation(page, s.rect(box))
	case engine.StrikeOut:
		a = asposepdf.NewStrikeOutAnnotation(page, s.rect(box))
	case engine.Squiggly:
		a = asposepdf.NewSquigglyAnnotation(page, s.rect(box))
	default:
		a = asposepdf.NewHighlightAnnotation(page, s.rect(box))
	}
	quads := make([]asposepdf.QuadPoint, len(lines))
	for i, q := range lines {
		quads[i] = s.quad(q)
	}
	a.SetQuadPoints(quads)
	return a, nil
}

// ruled draws an underline, a strike-out or a squiggle as lines of Ink. It
// is used on a page that the file turns. The library rules these three
// along the bottom of each box as it lies in the file, which on a turned
// page is the side or the top of the text that the reader sees, and it has
// no way to give an annotation another drawing. A highlight fills its box
// and needs none of this. The lines are measured as the library draws them
// on an upright page, so both look the same.
func ruled(page *asposepdf.Page, s space, t engine.AnnotType, lines []engine.Rect) asposepdf.Annotation {
	var strokes [][]asposepdf.Point
	for _, q := range lines {
		var stroke []engine.Point
		switch t {
		case engine.StrikeOut:
			y := (q.Y0 + q.Y1) / 2
			stroke = []engine.Point{{X: q.X0, Y: y}, {X: q.X1, Y: y}}
		case engine.Squiggly:
			wave := min(max(q.H()*0.12, 1), 3)
			y := q.Y1 - wave
			stroke = append(stroke, engine.Point{X: q.X0, Y: y})
			for x, up := q.X0, true; x < q.X1; up = !up {
				x = min(x+2*wave, q.X1)
				if up {
					stroke = append(stroke, engine.Point{X: x, Y: y - wave})
				} else {
					stroke = append(stroke, engine.Point{X: x, Y: y + wave})
				}
			}
		default:
			y := q.Y1 - q.H()*0.08
			stroke = []engine.Point{{X: q.X0, Y: y}, {X: q.X1, Y: y}}
		}
		points := make([]asposepdf.Point, len(stroke))
		for i, p := range stroke {
			points[i] = s.point(p)
		}
		strokes = append(strokes, points)
	}
	a := asposepdf.NewInkAnnotation(page, strokes)
	a.SetBorderWidth(min(max(lines[0].H()*0.07, 0.75), 2))
	return a
}

// note makes a sticky note: an icon in the top left corner of the box, with
// the text in Contents. The library gives a note no appearance stream, as
// the PDF convention is that the viewer draws the icon itself.
func note(page *asposepdf.Page, s space, n engine.NewAnnot) asposepdf.Annotation {
	box := n.Rect.Normalized()
	box.X1, box.Y1 = box.X0+noteSize, box.Y0+noteSize
	a := asposepdf.NewTextAnnotation(page, asposepdf.Point{})
	a.SetRect(s.rect(box))
	a.SetIcon(asposepdf.TextIconNote)
	return a
}

// freeText writes Contents on the page, in the colour of the annotation and
// with no border or background, like a typewriter.
func freeText(page *asposepdf.Page, s space, n engine.NewAnnot, colour *asposepdf.Color) (asposepdf.Annotation, error) {
	box := n.Rect.Normalized()
	if box.Empty() {
		return nil, errNoSize
	}
	if s.turn != 0 {
		return nil, errTurned
	}
	if err := writable(n.Contents); err != nil {
		return nil, err
	}
	size := n.FontSize
	if size <= 0 {
		size = 12
	}
	// No font is named, which is Helvetica. The library draws it in bold:
	// it keeps the font as a name in the file and reads that name back as
	// the bold one.
	style := asposepdf.TextStyle{Size: size, Color: colour}
	a := asposepdf.NewFreeTextAnnotation(page, s.rect(box), n.Contents, style)
	a.SetIntent(asposepdf.FreeTextIntentTypewriter)
	// Without this other programs draw a border of one point around it.
	a.SetBorderWidth(0)
	return a, nil
}

// winAnsi are the letters of the fonts of a PDF that are not in Latin-1.
const winAnsi = "\u20ac\u201a\u0192\u201e\u2026\u2020\u2021\u02c6\u2030\u0160\u2039\u0152\u017d" +
	"\u2018\u2019\u201c\u201d\u2022\u2013\u2014\u02dc\u2122\u0161\u203a\u0153\u017e\u0178"

// writable reports whether text can be written on a page. The library draws
// text on the page with the fonts that every PDF program has, which hold
// the letters of the languages of western Europe, and it puts a question
// mark in the place of every other letter. A line of question marks is not
// what the user typed, so such a text is refused.
func writable(text string) error {
	for _, r := range text {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
		case r >= 0x20 && r < 0x7f, r >= 0xa0 && r <= 0xff:
		case strings.ContainsRune(winAnsi, r):
		default:
			return fmt.Errorf("the letter %q cannot be written on a page", r)
		}
	}
	return nil
}

// ink makes a drawing by hand: every stroke is a line through its points.
func ink(page *asposepdf.Page, s space, n engine.NewAnnot) (asposepdf.Annotation, error) {
	width := lineWidth(n.Width)
	var strokes [][]asposepdf.Point
	for _, stroke := range n.Strokes {
		if len(stroke) == 0 {
			continue
		}
		points := make([]asposepdf.Point, len(stroke))
		for i, p := range stroke {
			points[i] = s.point(p)
		}
		if len(points) == 1 {
			// A dot, as on an i. The library does not draw a stroke of one
			// point, so it becomes a line that is as short as it is wide.
			p := points[0]
			points = []asposepdf.Point{{X: p.X - width/2, Y: p.Y}, {X: p.X + width/2, Y: p.Y}}
		}
		strokes = append(strokes, dense(points))
	}
	if len(strokes) == 0 {
		return nil, errors.New("the drawing has no lines")
	}
	a := asposepdf.NewInkAnnotation(page, strokes)
	a.SetBorderWidth(width)
	return a, nil
}

// inkStep is the most that two points of a stroke lie apart, in points.
const inkStep = 3

// dense puts points on the long stretches of a stroke. The library draws a
// stroke of three points or more as a smooth curve through them, and that
// curve swings wide of a line that was drawn with few points: a corner
// becomes a bow that leaves the box of the annotation and is cut off there.
// With the points close together the curve follows the line as it was drawn.
func dense(stroke []asposepdf.Point) []asposepdf.Point {
	if len(stroke) < 3 {
		return stroke // drawn as a straight line
	}
	out := make([]asposepdf.Point, 0, len(stroke))
	for i, p := range stroke {
		if i > 0 {
			q := stroke[i-1]
			n := int(math.Ceil(math.Hypot(p.X-q.X, p.Y-q.Y) / inkStep))
			for k := 1; k < n; k++ {
				f := float64(k) / float64(n)
				out = append(out, asposepdf.Point{X: q.X + (p.X-q.X)*f, Y: q.Y + (p.Y-q.Y)*f})
			}
		}
		out = append(out, p)
	}
	return out
}

// shape makes a rectangle or an ellipse that fills the box.
func shape(page *asposepdf.Page, s space, n engine.NewAnnot) (asposepdf.Annotation, error) {
	box := n.Rect.Normalized()
	if box.Empty() {
		return nil, errNoSize
	}
	if n.Type == engine.Circle {
		a := asposepdf.NewCircleAnnotation(page, s.rect(box))
		a.SetBorderWidth(lineWidth(n.Width))
		return a, nil
	}
	a := asposepdf.NewSquareAnnotation(page, s.rect(box))
	a.SetBorderWidth(lineWidth(n.Width))
	return a, nil
}

// stampNames are the stamps that every PDF program knows.
var stampNames = []asposepdf.StampName{
	asposepdf.StampNameApproved, asposepdf.StampNameAsIs, asposepdf.StampNameConfidential,
	asposepdf.StampNameDepartmental, asposepdf.StampNameDraft, asposepdf.StampNameExperimental,
	asposepdf.StampNameExpired, asposepdf.StampNameFinal, asposepdf.StampNameForComment,
	asposepdf.StampNameForPublicRelease, asposepdf.StampNameNotApproved,
	asposepdf.StampNameNotForPublicRelease, asposepdf.StampNameSold, asposepdf.StampNameTopSecret,
}

// stamp makes a rubber stamp: a picture, such as a signature, or one of the
// stamps with a name.
func stamp(page *asposepdf.Page, s space, n engine.NewAnnot) (asposepdf.Annotation, error) {
	box := n.Rect.Normalized()
	if box.Empty() {
		return nil, errNoSize
	}
	if len(n.Image) > 0 {
		picture, err := upright(n.Image, s.turn)
		if err != nil {
			return nil, err
		}
		a := asposepdf.NewStampAnnotation(page, s.rect(box), asposepdf.StampNameUnknown)
		if err := a.SetCustomImageFromStream(bytes.NewReader(picture)); err != nil {
			return nil, fmt.Errorf("the picture cannot be used: %w", err)
		}
		return a, nil
	}
	name := strings.ReplaceAll(n.Stamp, " ", "")
	for _, known := range stampNames {
		if strings.EqualFold(known.String(), name) {
			if s.turn != 0 {
				return nil, errTurned // its word would lie on its side
			}
			return asposepdf.NewStampAnnotation(page, s.rect(box), known), nil
		}
	}
	return nil, fmt.Errorf("there is no stamp named %q", n.Stamp)
}

// upright turns a PNG picture against the turn of the page. The library
// draws the picture of a stamp upright on the sheet as it lies in the file,
// so on a page that the file turns a signature would lie on its side.
func upright(data []byte, turn int) ([]byte, error) {
	if turn == 0 {
		return data, nil
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("the picture cannot be read: %w", err)
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	size := image.Rect(0, 0, h, w)
	if turn == 2 {
		size = image.Rect(0, 0, w, h)
	}
	dst := image.NewNRGBA(size)
	for y := range h {
		for x := range w {
			c := src.At(b.Min.X+x, b.Min.Y+y)
			switch turn {
			case 1: // the page turns with the clock, the picture against it
				dst.Set(y, w-1-x, c)
			case 2:
				dst.Set(w-1-x, h-1-y, c)
			case 3:
				dst.Set(h-1-y, x, c)
			}
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
