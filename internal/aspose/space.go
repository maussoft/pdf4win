package aspose

import (
	asposepdf "github.com/aspose-pdf-foss/aspose-pdf-foss-for-go"

	"github.com/mevdschee/pdf4win/internal/engine"
)

// space is how a place on a page as it is shown is found in the file. The
// program works in page space: the origin in the top left corner of the
// visible page and y going down, after the page was cut to its crop box and
// turned by its /Rotate. A PDF keeps its annotations in user space: the
// origin in the bottom left corner of the sheet and y going up, before the
// cut and the turn. This is the reverse of what the read side does to show
// a page, so that an annotation lands where the user put it.
type space struct {
	x0, y0, x1, y1 float64 // the visible box in user space
	turn           int     // quarters that the file turns the page clockwise
}

// spaceOf reads the box and the turn of a page.
func spaceOf(p *asposepdf.Page) (space, error) {
	media, err := p.MediaBox()
	if err != nil {
		return space{}, err
	}
	media = ordered(media)
	box := media
	// The visible box is the crop box where it lies inside the media box; a
	// crop box that misses the sheet is ignored, as the read side does.
	if crop, err := p.CropBox(); err == nil {
		crop = ordered(crop)
		cut := asposepdf.Rectangle{
			LLX: max(crop.LLX, media.LLX), LLY: max(crop.LLY, media.LLY),
			URX: min(crop.URX, media.URX), URY: min(crop.URY, media.URY),
		}
		if cut.URX > cut.LLX && cut.URY > cut.LLY {
			box = cut
		}
	}
	turn := int(p.Rotation()) / 90 % 4
	if turn < 0 {
		turn += 4
	}
	return space{x0: box.LLX, y0: box.LLY, x1: box.URX, y1: box.URY, turn: turn}, nil
}

// ordered returns r with its lower left corner first.
func ordered(r asposepdf.Rectangle) asposepdf.Rectangle {
	return asposepdf.Rectangle{
		LLX: min(r.LLX, r.URX), LLY: min(r.LLY, r.URY),
		URX: max(r.LLX, r.URX), URY: max(r.LLY, r.URY),
	}
}

// point takes a point from page space to user space.
func (s space) point(p engine.Point) asposepdf.Point {
	switch s.turn {
	case 1: // the top left corner that is shown is the bottom left of the sheet
		return asposepdf.Point{X: s.x0 + p.Y, Y: s.y0 + p.X}
	case 2: // it is the bottom right
		return asposepdf.Point{X: s.x1 - p.X, Y: s.y0 + p.Y}
	case 3: // it is the top right
		return asposepdf.Point{X: s.x1 - p.Y, Y: s.y1 - p.X}
	}
	return asposepdf.Point{X: s.x0 + p.X, Y: s.y1 - p.Y}
}

// rect takes a rectangle from page space to user space.
func (s space) rect(r engine.Rect) asposepdf.Rectangle {
	a := s.point(engine.Point{X: r.X0, Y: r.Y0})
	b := s.point(engine.Point{X: r.X1, Y: r.Y1})
	return ordered(asposepdf.Rectangle{LLX: a.X, LLY: a.Y, URX: b.X, URY: b.Y})
}

// quad takes the box of a line of text to user space. A PDF wants the four
// corners in the order of the text: top left, top right, bottom left and
// bottom right as a reader of that line sees them, which on a turned page
// are not the corners that are highest in the file.
func (s space) quad(r engine.Rect) asposepdf.QuadPoint {
	r = r.Normalized()
	ul := s.point(engine.Point{X: r.X0, Y: r.Y0})
	ur := s.point(engine.Point{X: r.X1, Y: r.Y0})
	ll := s.point(engine.Point{X: r.X0, Y: r.Y1})
	lr := s.point(engine.Point{X: r.X1, Y: r.Y1})
	return asposepdf.QuadPoint{
		X1: ul.X, Y1: ul.Y, X2: ur.X, Y2: ur.Y,
		X3: ll.X, Y3: ll.Y, X4: lr.X, Y4: lr.Y,
	}
}
