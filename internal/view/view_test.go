package view

import (
	"math"
	"testing"

	"github.com/mevdschee/pdf4win/internal/engine"
)

func a4(n int) []engine.Size {
	sizes := make([]engine.Size, n)
	for i := range sizes {
		sizes[i] = engine.Size{W: 595, H: 842}
	}
	return sizes
}

func TestFitWidthAndPage(t *testing.T) {
	v := New(a4(10))
	v.SetViewport(1000, 700)
	// As wide as the window, with the margin on both sides.
	r, ok := v.Page(0)
	if !ok || r.X != 8 || r.W != 984 || r.Y != 8 {
		t.Fatalf("fit width: page 1 at %+v", r)
	}
	if got := v.Scale(); math.Abs(got-984.0/595) > 1e-9 {
		t.Errorf("scale %v", got)
	}
	v.SetFit(FitPage)
	r, _ = v.Page(0)
	if r.H != 684 || r.Y != 8 || r.X != 500-r.W/2 {
		t.Errorf("fit page: page 1 at %+v", r)
	}
	// The second page starts a gap below the first.
	if r2, _ := v.Page(1); r2.Y != r.Bottom()+8 {
		t.Errorf("page 2 at %+v after %+v", r2, r)
	}
	v.SetZoom(1, 0, 0)
	if v.Fit() != FitNone || v.Zoom() != 1 || math.Abs(v.Scale()-96.0/72) > 1e-9 {
		t.Errorf("at 100%%: fit %v zoom %v scale %v", v.Fit(), v.Zoom(), v.Scale())
	}
	v.SetZoom(1000, 0, 0)
	if v.Zoom() != MaxZoom {
		t.Errorf("zoom %v is over the largest", v.Zoom())
	}
}

func TestFacingAndBook(t *testing.T) {
	v := New(a4(5))
	v.SetViewport(1000, 700)
	v.SetFit(FitPage)
	v.SetLayout(Facing)
	p0, _ := v.Page(0)
	p1, _ := v.Page(1)
	p2, _ := v.Page(2)
	p4, _ := v.Page(4)
	if p0.Y != p1.Y || p1.X != p0.Right()+8 || p0.Right() > 500 || p1.X < 500 {
		t.Errorf("facing: %+v and %+v", p0, p1)
	}
	if p2.Y <= p0.Y || p2.X != p0.X || p4.X != p0.X {
		t.Errorf("facing: page 3 at %+v, page 5 at %+v", p2, p4)
	}
	v.SetRightToLeft(true)
	p0, _ = v.Page(0)
	p1, _ = v.Page(1)
	if p0.X != p1.Right()+8 {
		t.Errorf("right to left: %+v and %+v", p0, p1)
	}
	v.SetRightToLeft(false)
	v.SetLayout(Book)
	p0, _ = v.Page(0)
	p1, _ = v.Page(1)
	p2, _ = v.Page(2)
	if p0.X < 500 || p1.Y != p2.Y || p1.Y <= p0.Y || p2.X != p0.X {
		t.Errorf("book: cover %+v, then %+v and %+v", p0, p1, p2)
	}
	if n, _ := v.Rows(); n != 3 {
		t.Errorf("book of 5 pages has %d rows", n)
	}
}

func TestScrollAndVisible(t *testing.T) {
	v := New(a4(1000))
	v.SetViewport(800, 600)
	v.SetZoom(1, 0, 0)
	_, ch := v.Canvas()
	pageH := int(math.Round(842 * 96.0 / 72))
	if want := 1000*pageH + 999*8 + 16; ch != want {
		t.Fatalf("canvas is %d high, want %d", ch, want)
	}
	if vis := v.Visible(); len(vis) != 1 || vis[0] != 0 {
		t.Errorf("at the top: %v", vis)
	}
	v.GoTo(500, nil)
	if vis := v.Visible(); len(vis) < 1 || vis[0] != 500 || v.Current() != 500 {
		t.Errorf("after going to page 501: %v, current %d", vis, v.Current())
	}
	r, _ := v.Page(500)
	if r.Y != 8 {
		t.Errorf("page 501 at %+v", r)
	}
	// Half a page down both pages are in sight.
	v.ScrollBy(0, pageH-300)
	if vis := v.Visible(); len(vis) != 2 || vis[0] != 500 || vis[1] != 501 {
		t.Errorf("between two pages: %v", vis)
	}
	if v.ScrollTo(0, 1<<40) != true || v.Y != ch-600 {
		t.Errorf("scrolled past the end: %d", v.Y)
	}
	if vis := v.Visible(); vis[len(vis)-1] != 999 {
		t.Errorf("at the end: %v", vis)
	}
	if v.ScrollBy(0, 10) {
		t.Error("scrolled beyond the end")
	}
}

func TestPointsThereAndBack(t *testing.T) {
	v := New([]engine.Size{{W: 595, H: 842}, {W: 842, H: 595}})
	v.SetViewport(900, 700)
	for turn := 0; turn < 4; turn++ {
		v.SetTurn(turn)
		v.SetZoom(1.5, 0, 0)
		for page := 0; page < 2; page++ {
			v.GoTo(page, nil)
			v.ScrollBy(37, 211)
			at := engine.Point{X: 100, Y: 200}
			r, ok := v.FromPage(page, engine.Rect{X0: at.X, Y0: at.Y, X1: at.X + 10, Y1: at.Y + 20})
			if !ok {
				t.Fatalf("turn %d: page %d is not laid out", turn, page)
			}
			if turn&1 == 0 && (r.W != 20 || r.H != 40) || turn&1 == 1 && (r.W != 40 || r.H != 20) {
				t.Errorf("turn %d: a box of 10 by 20 points is %+v", turn, r)
			}
			// The middle of that box leads back to the middle of the box.
			gotPage, got := v.Nearest(r.X+r.W/2, r.Y+r.H/2)
			if gotPage != page || math.Abs(got.X-105) > 0.5 || math.Abs(got.Y-210) > 0.5 {
				t.Errorf("turn %d page %d: back at page %d %+v", turn, page, gotPage, got)
			}
		}
	}
	// Turned a quarter, a page is as wide as it was high.
	v.SetTurn(1)
	v.SetZoom(1, 0, 0)
	if r, _ := v.Page(0); r.W != int(math.Round(842*96.0/72)) {
		t.Errorf("turned page is %+v", r)
	}
	if _, _, ok := v.ToPage(-5, -5); ok {
		t.Error("a point outside the window is on a page")
	}
}

func TestZoomKeepsThePointUnderTheMouse(t *testing.T) {
	v := New(a4(20))
	v.SetViewport(800, 600)
	v.SetZoom(1, 0, 0)
	v.ScrollTo(0, 3000)
	v.SetZoom(2, 300, 400)
	for _, zoom := range []float64{4, 3, 0.5, 1, 2} {
		page, at := v.Nearest(300, 400)
		wide := v.Zoom() >= 2 && zoom >= 2
		v.SetZoom(zoom, 300, 400)
		gotPage, got := v.Nearest(300, 400)
		// A page that is narrower than the window stays in its middle, so
		// only a page that is wider keeps its place sideways too.
		if !wide {
			got.X = at.X
		}
		if gotPage != page || math.Abs(got.X-at.X) > 1 || math.Abs(got.Y-at.Y) > 1 {
			t.Errorf("at %v: page %d %+v, was page %d %+v", zoom, gotPage, got, page, at)
		}
	}
}

func TestOnePageAtATime(t *testing.T) {
	v := New(a4(3))
	v.SetViewport(800, 600)
	v.SetZoom(1, 0, 0)
	v.SetContinuous(false)
	if _, ok := v.Page(1); ok {
		t.Error("page 2 is laid out while page 1 is shown")
	}
	// Scrolling on at the bottom of a page shows the next one at its top.
	for i := 0; i < 100 && v.Current() == 0; i++ {
		v.ScrollBy(0, 100)
	}
	if v.Current() != 1 || v.Y != 0 {
		t.Fatalf("after scrolling down: page %d at %d", v.Current()+1, v.Y)
	}
	// And back up shows the bottom of the previous one.
	v.ScrollBy(0, -100)
	_, ch := v.Canvas()
	if v.Current() != 0 || v.Y != ch-600 {
		t.Errorf("after scrolling up: page %d at %d", v.Current()+1, v.Y)
	}
	v.GoTo(2, nil)
	if vis := v.Visible(); len(vis) != 1 || vis[0] != 2 {
		t.Errorf("after going to page 3: %v", vis)
	}
	v.SetContinuous(true)
	if v.Current() != 2 {
		t.Errorf("continuous again: on page %d", v.Current()+1)
	}
}

func TestResizeKeepsThePlace(t *testing.T) {
	v := New(a4(50))
	v.SetViewport(800, 600)
	v.GoTo(20, &engine.Point{X: 0, Y: 400})
	_, before := v.Nearest(400, 0)
	v.SetViewport(1200, 500)
	page, after := v.Nearest(600, 0)
	if page != 20 || math.Abs(after.Y-before.Y) > 2 {
		t.Errorf("after the resize: page %d at %+v, was at %+v", page+1, after, before)
	}
	v.SetDPI(144)
	if page, _ := v.Nearest(600, 0); page != 20 {
		t.Errorf("after the DPI change: page %d", page+1)
	}
}

func TestEmptyAndTiny(t *testing.T) {
	v := New(nil)
	v.SetViewport(0, 0)
	v.GoTo(3, nil)
	v.ScrollBy(10, 10)
	if len(v.Visible()) != 0 || v.Current() != 0 {
		t.Error("an empty view shows pages")
	}
	v = New(a4(2))
	v.SetViewport(3, 3) // smaller than the margins
	if v.Zoom() < MinZoom {
		t.Errorf("zoom %v in a tiny window", v.Zoom())
	}
}

func TestNextZoom(t *testing.T) {
	if got := NextZoom(1, 1); got != 1.25 {
		t.Errorf("above 100%%: %v", got)
	}
	if got := NextZoom(1, -1); got != 0.75 {
		t.Errorf("below 100%%: %v", got)
	}
	if got := NextZoom(1.1, 1); got != 1.25 {
		t.Errorf("above 110%%: %v", got)
	}
	if got := NextZoom(64, 1); got != 64 {
		t.Errorf("above the largest: %v", got)
	}
	if got := NextZoom(0.1, -1); got != 0.1 {
		t.Errorf("below the smallest: %v", got)
	}
}

func TestPointOnAndZoomTo(t *testing.T) {
	v := New(a4(3))
	v.SetViewport(800, 600)
	v.SetZoom(1, 0, 0)
	v.GoTo(1, nil)
	at := engine.Point{X: 200, Y: 300}
	x, y, ok := v.PointAt(1, at)
	if !ok {
		t.Fatal("page 2 is not laid out")
	}
	got, ok := v.PointOn(1, x, y)
	if !ok || math.Abs(got.X-at.X) > 0.5 || math.Abs(got.Y-at.Y) > 0.5 {
		t.Errorf("there and back: %+v", got)
	}
	// Beside the page: the nearest point of it.
	if got, _ := v.PointOn(1, -500, y); got.X != 0 || math.Abs(got.Y-at.Y) > 0.5 {
		t.Errorf("left of the page: %+v", got)
	}
	// A box of 100 by 75 points fills a window of 800 by 600 at 8 pixels
	// for a point.
	v.ZoomTo(1, engine.Rect{X0: 100, Y0: 100, X1: 200, Y1: 175})
	if math.Abs(v.Scale()-8) > 1e-9 || v.Fit() != FitNone {
		t.Errorf("scale %v", v.Scale())
	}
	if r, _ := v.FromPage(1, engine.Rect{X0: 100, Y0: 100, X1: 200, Y1: 175}); r.X != 0 || r.Y != 0 || r.W != 800 || r.H != 600 {
		t.Errorf("the box is at %+v", r)
	}
}
