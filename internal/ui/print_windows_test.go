//go:build windows

package ui

import (
	"sync/atomic"
	"testing"

	"github.com/mevdschee/pdf4win/internal/engine"
	_ "github.com/mevdschee/pdf4win/internal/folio"
	"github.com/mevdschee/pdf4win/internal/impose"
	"github.com/mevdschee/pdf4win/internal/testpdf"
)

// paper is a sheet in memory that stands in for a printer: a bitmap of w
// by h dots with dpi dots for an inch, white to begin with.
func paper(t *testing.T, w, h int, dpi float64) (hdc uintptr, pix []byte, s sheet) {
	t.Helper()
	hdc, _, _ = procCreateCompatibleDC.Call(0)
	bmp, bits := newDIB(w, h)
	if hdc == 0 || bmp == 0 {
		t.Fatal("no bitmap to draw on")
	}
	old, _, _ := procSelectObject.Call(hdc, bmp)
	t.Cleanup(func() {
		procSelectObject.Call(hdc, old)
		procDeleteObject.Call(bmp)
		procDeleteDC.Call(hdc)
	})
	for i := range bits {
		bits[i] = 0xFF
	}
	area := impose.Rect{W: float64(w), H: float64(h)}
	return hdc, bits, sheet{area: area, paper: area, dpiX: dpi, dpiY: dpi}
}

// ink counts the dots of a part of the paper that are not white.
func ink(pix []byte, w int, r impose.Rect) int {
	n := 0
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			if p := pix[(y*w+x)*4:]; p[0] < 0x80 || p[1] < 0x80 || p[2] < 0x80 {
				n++
			}
		}
	}
	return n
}

func sample(t *testing.T) engine.Document {
	t.Helper()
	doc, err := engine.Load(testpdf.Sample(), "sample.pdf", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { doc.Close() })
	return doc
}

// A page that is printed alone has its text where the page has it: the
// title of the sample is in the top half and the bottom half is empty.
func TestDrawOnePage(t *testing.T) {
	doc := sample(t)
	const w, h = 850, 1100 // letter paper at 100 dots for an inch
	hdc, pix, s := paper(t, w, h, 100)
	var stop atomic.Bool
	if err := drawSide(hdc, s, doc, []int{0}, impose.Fit, &stop); err != nil {
		t.Fatal(err)
	}
	top := ink(pix, w, impose.Rect{X: 0, Y: 0, W: w, H: h / 2})
	bottom := ink(pix, w, impose.Rect{X: 0, Y: h * 3 / 4, W: w, H: h / 4})
	if top < 500 {
		t.Errorf("the text of the page is not on the paper: %d dark dots", top)
	}
	if bottom != 0 {
		t.Errorf("%d dark dots where the page is empty", bottom)
	}
}

// A fine printer gets the page in strips that join without a gap: the
// picture is the same as in one piece, only larger.
func TestDrawInStrips(t *testing.T) {
	doc := sample(t)
	const w, h = 2550, 3300 // letter paper at 300 dots for an inch
	hdc, pix, s := paper(t, w, h, 300)
	if err := drawSide(hdc, s, doc, []int{0}, impose.Fit, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(impose.Bands(2550, 3300, 8<<20)); n < 4 {
		t.Fatalf("the page is not cut in strips: %d", n-1)
	}
	if got := ink(pix, w, impose.Rect{X: 0, Y: 0, W: w, H: h / 2}); got < 4000 {
		t.Errorf("the text of the page is not on the paper: %d dark dots", got)
	}
	if got := ink(pix, w, impose.Rect{X: 0, Y: h * 3 / 4, W: w, H: h / 4}); got != 0 {
		t.Errorf("%d dark dots where the page is empty", got)
	}
}

// Four pages on a sheet: each quarter has ink, a blank place has none.
func TestDrawFourOnASheet(t *testing.T) {
	doc := sample(t)
	const w, h = 850, 1100
	hdc, pix, s := paper(t, w, h, 100)
	side := []int{0, 2, impose.Blank, 3}
	if err := drawSide(hdc, s, doc, side, impose.Fit, nil); err != nil {
		t.Fatal(err)
	}
	cols, rows := impose.Grid(len(side), false)
	for k, cell := range impose.Cells(s.area, cols, rows, s.dpiX/6) {
		got := ink(pix, w, cell)
		if side[k] == impose.Blank && got != 0 {
			t.Errorf("place %d is not empty: %d dark dots", k+1, got)
		}
		if side[k] != impose.Blank && got < 50 {
			t.Errorf("place %d has no page: %d dark dots", k+1, got)
		}
	}
}

// A job of five pages as a booklet takes two sheets, four sides.
func TestJobSides(t *testing.T) {
	j := &printJob{pages: []int{0, 1, 2, 3, 4}}
	if got := len(j.sides()); got != 4 {
		t.Errorf("a booklet of five pages has %d sides", got)
	}
	j.perSheet = 2
	if got := len(j.sides()); got != 3 {
		t.Errorf("five pages by two take %d sides", got)
	}
}
