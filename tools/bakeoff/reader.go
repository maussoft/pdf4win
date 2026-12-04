package main

import (
	"errors"
	"image"
	"image/draw"
	"math"
)

// Reader is a document as one of the libraries has opened it. These four
// methods are all the bake-off asks of a library. Pages count from zero.
type Reader interface {
	NumPages() int
	// PageSize is the size of a page in points, as it is shown.
	PageSize(page int) (w, h float64)
	// Render draws a whole page at dpi dots to the inch.
	Render(page int, dpi float64) (*image.RGBA, error)
	Close() error
}

// A library is one of the readers that are compared.
type library struct {
	Name string
	Open func(path string) (Reader, error)
}

// libraries are the readers, in the order of the report.
var libraries = []library{
	{"folio", openFolio},
	{"aspose", openAspose},
	{"pdfkit", openPdfkit},
}

func findLibrary(name string) (library, bool) {
	for _, l := range libraries {
		if l.Name == name {
			return l, true
		}
	}
	return library{}, false
}

// maxPixels is the largest page that is drawn. A page of a file that claims
// to be kilometres wide is an error, not a reason to run out of memory.
const maxPixels = 1 << 26

var errTooLarge = errors.New("the page is too large to draw")

// pixels is the number of pixels of a length in points. It rounds up, as
// pdftoppm does, so a page has the size of its reference picture.
func pixels(points, zoom float64) int {
	return max(1, int(math.Ceil(points*zoom-0.001)))
}

// toRGBA returns a picture as RGBA, without copying one that already is.
func toRGBA(img image.Image) *image.RGBA {
	if rgba, ok := img.(*image.RGBA); ok {
		return rgba
	}
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	return out
}
