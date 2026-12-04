// Package view works out where the pages of a document are in the window:
// side by side or one below the other, at which zoom, turned or not, and
// which part of that is in sight. It knows nothing of Windows and nothing of
// PDF; it is arithmetic, tested on any platform.
//
// There are three spaces. Page space is that of the engine: points, with the
// origin at the top left of a page. The canvas is all pages laid out at the
// current zoom, in pixels. The viewport is the part of the canvas that the
// window shows; X and Y of the view are its top left corner on the canvas.
package view

import (
	"math"

	"github.com/mevdschee/pdf4win/internal/engine"
)

// Layout is how pages are put next to each other.
type Layout int

const (
	Single Layout = iota // one page in a row
	Facing               // two pages in a row: 1-2, 3-4
	Book                 // the first page alone, as a cover: 1, 2-3, 4-5
)

// Fit is how the zoom is chosen.
type Fit int

const (
	FitNone  Fit = iota // the zoom that was asked for
	FitPage             // a whole row of pages is in sight
	FitWidth            // a row of pages is as wide as the window
)

// The zoom is a factor: 1 shows a page at its real size on a screen with
// the right DPI setting.
const (
	MinZoom = 0.1
	MaxZoom = 64
)

// Rect is a rectangle of pixels.
type Rect struct{ X, Y, W, H int }

func (r Rect) Right() int  { return r.X + r.W }
func (r Rect) Bottom() int { return r.Y + r.H }

// Intersects reports whether two rectangles share a pixel.
func (r Rect) Intersects(s Rect) bool {
	return r.X < s.Right() && s.X < r.Right() && r.Y < s.Bottom() && s.Y < r.Bottom()
}

// Contains reports whether the pixel x, y is in r.
func (r Rect) Contains(x, y int) bool {
	return x >= r.X && x < r.Right() && y >= r.Y && y < r.Bottom()
}

// View is the state of one document in a window.
type View struct {
	sizes []engine.Size

	layout     Layout
	continuous bool
	rtl        bool // the first page of a row is on the right
	fit        Fit
	zoom       float64 // what was asked for; used when fit is FitNone
	turn       int     // quarters clockwise
	dpi        float64
	vw, vh     int // the viewport
	margin     int // around the pages, in pixels
	gap        int // between pages

	// Worked out by arrange.
	scale float64 // pixels for a point
	pages []Rect  // where every page is on the canvas; W is 0 for a page that is not laid out
	rows  [][2]int
	cw    int // the canvas
	ch    int
	row   int // the row that is shown when not continuous

	X, Y int // the top left of the viewport on the canvas
}

// New makes a view of pages of these sizes: single pages below each other,
// as wide as the window.
func New(sizes []engine.Size) *View {
	v := &View{sizes: sizes, continuous: true, fit: FitWidth, zoom: 1, dpi: 96, vw: 800, vh: 600, margin: 8, gap: 8}
	v.arrange()
	return v
}

func (v *View) NumPages() int     { return len(v.sizes) }
func (v *View) Layout() Layout    { return v.layout }
func (v *View) Continuous() bool  { return v.continuous }
func (v *View) RightToLeft() bool { return v.rtl }
func (v *View) Fit() Fit          { return v.fit }
func (v *View) Turn() int         { return v.turn }

// Zoom is the zoom in use, whether it was asked for or follows from the
// window.
func (v *View) Zoom() float64 { return v.scale * 72 / v.dpi }

// Scale is the number of pixels for a point.
func (v *View) Scale() float64 { return v.scale }

// Canvas is the size of all that can be scrolled to.
func (v *View) Canvas() (w, h int) { return v.cw, v.ch }

// Viewport is the size of the part that is shown.
func (v *View) Viewport() (w, h int) { return v.vw, v.vh }

// anchor remembers which point of which page is at a place in the viewport,
// to put it back there after the pages have been arranged again.
type anchor struct {
	page   int
	at     engine.Point
	vx, vy int
}

func (v *View) anchorAt(vx, vy int) anchor {
	if len(v.pages) == 0 {
		return anchor{page: -1}
	}
	// Between the pages the nearest point of a page is taken, with the
	// place where that one is.
	page, at := v.Nearest(vx, vy)
	x, y := v.canvasPoint(page, at)
	return anchor{page, at, x - v.X, y - v.Y}
}

func (v *View) restore(a anchor) {
	if a.page < 0 || a.page >= len(v.pages) {
		return
	}
	if !v.continuous {
		v.row = v.rowOf(a.page)
		v.arrange()
	}
	x, y := v.canvasPoint(a.page, a.at)
	v.X, v.Y = x-a.vx, y-a.vy
	v.clamp()
}

// change runs a change of the settings and keeps the top of what was shown
// in its place.
func (v *View) change(fn func()) {
	a := v.anchorAt(v.vw/2, 0)
	fn()
	v.arrange()
	v.restore(a)
}

// SetViewport tells the size of the window's page area.
func (v *View) SetViewport(w, h int) {
	w, h = max(w, 1), max(h, 1)
	if w == v.vw && h == v.vh {
		return
	}
	v.change(func() { v.vw, v.vh = w, h })
}

// SetDPI tells the resolution of the screen, and the spacing that goes
// with it.
func (v *View) SetDPI(dpi float64) {
	if dpi <= 0 || dpi == v.dpi {
		return
	}
	v.change(func() {
		v.dpi = dpi
		v.margin = int(math.Round(8 * dpi / 96))
		v.gap = v.margin
	})
}

func (v *View) SetLayout(l Layout) {
	if l != v.layout {
		v.change(func() { v.layout = l })
	}
}

func (v *View) SetContinuous(on bool) {
	if on != v.continuous {
		page := v.Current()
		v.change(func() {
			v.continuous = on
			v.row = v.rowOf(page)
		})
	}
}

func (v *View) SetRightToLeft(on bool) {
	if on != v.rtl {
		v.change(func() { v.rtl = on })
	}
}

// SetFit makes the zoom follow the window.
func (v *View) SetFit(f Fit) {
	if f == v.fit {
		return
	}
	v.change(func() {
		if f == FitNone {
			v.zoom = v.Zoom()
		}
		v.fit = f
	})
}

// SetZoom sets the zoom, keeping the point of the page that is at vx, vy of
// the viewport where it is: under the mouse, for one.
func (v *View) SetZoom(zoom float64, vx, vy int) {
	zoom = max(MinZoom, min(zoom, MaxZoom))
	if v.fit == FitNone && zoom == v.zoom {
		return
	}
	a := v.anchorAt(vx, vy)
	v.fit, v.zoom = FitNone, zoom
	v.arrange()
	v.restore(a)
}

// SetTurn turns the pages to so many quarters clockwise.
func (v *View) SetTurn(turn int) {
	turn &= 3
	if turn == v.turn {
		return
	}
	page := v.Current()
	v.turn = turn
	v.arrange()
	v.GoTo(page, nil)
}

// SetSizes replaces the pages, after a book was laid out again.
func (v *View) SetSizes(sizes []engine.Size) {
	page := v.Current()
	v.sizes = sizes
	v.row = 0
	v.arrange()
	v.GoTo(min(page, len(sizes)-1), nil)
}

// turned is the size of a page as it is shown.
func (v *View) turned(i int) engine.Size {
	s := v.sizes[i]
	if v.turn&1 == 1 {
		s.W, s.H = s.H, s.W
	}
	return s
}

// perRow is how many pages are side by side.
func (v *View) perRow() int {
	if v.layout == Single {
		return 1
	}
	return 2
}

// rowOf is the row a page is in.
func (v *View) rowOf(page int) int {
	switch v.layout {
	case Facing:
		return page / 2
	case Book:
		return (page + 1) / 2
	}
	return page
}

// arrange lays the pages out on the canvas.
func (v *View) arrange() {
	n := len(v.sizes)
	v.pages = make([]Rect, n)
	v.rows = v.rows[:0]
	if n == 0 {
		v.scale, v.cw, v.ch = v.dpi/72, v.vw, v.vh
		return
	}
	// The rows: the first and the last page of each.
	for first := 0; first < n; {
		last := first
		if v.layout == Facing || v.layout == Book && first > 0 {
			last = min(first+1, n-1)
		}
		v.rows = append(v.rows, [2]int{first, last})
		first = last + 1
	}
	v.row = max(0, min(v.row, len(v.rows)-1))
	shown := v.rows
	if !v.continuous {
		shown = v.rows[v.row : v.row+1]
	}

	// The largest page decides the zoom that fits, so that the zoom does
	// not change from row to row.
	var maxW, maxH float64
	for i := range v.sizes {
		s := v.turned(i)
		maxW, maxH = max(maxW, s.W), max(maxH, s.H)
	}
	per := float64(v.perRow())
	roomW := float64(v.vw - 2*v.margin - (v.perRow()-1)*v.gap)
	roomH := float64(v.vh - 2*v.margin)
	fitW := roomW / (maxW * per)
	fitH := roomH / maxH
	switch v.fit {
	case FitWidth:
		v.scale = fitW
	case FitPage:
		v.scale = min(fitW, fitH)
	default:
		v.scale = v.zoom * v.dpi / 72
	}
	lo, hi := MinZoom*v.dpi/72, MaxZoom*v.dpi/72
	if !(v.scale >= lo) { // also when it is not a number
		v.scale = lo
	}
	v.scale = min(v.scale, hi)

	px := func(points float64) int { return max(1, int(math.Round(points*v.scale))) }
	// The spine of two pages is in the middle of the canvas; a row of one
	// page has that page in the middle.
	rowW := px(maxW)*v.perRow() + (v.perRow()-1)*v.gap
	v.cw = max(v.vw, rowW+2*v.margin)
	mid := v.cw / 2
	y := v.margin
	for _, r := range shown {
		rowH := 0
		for i := r[0]; i <= r[1]; i++ {
			rowH = max(rowH, px(v.turned(i).H))
		}
		for i := r[0]; i <= r[1]; i++ {
			s := v.turned(i)
			w, h := px(s.W), px(s.H)
			x := mid - w/2
			if v.perRow() == 2 {
				left := i == r[0]
				if r[0] == r[1] {
					// A page on its own in a row of two: the cover of a
					// book is a right page, a last page a left one.
					left = !(v.layout == Book && i == 0)
				}
				if left != v.rtl {
					x = mid - v.gap/2 - w
				} else {
					x = mid + v.gap - v.gap/2
				}
			}
			v.pages[i] = Rect{x, y + (rowH-h)/2, w, h}
		}
		y += rowH + v.gap
	}
	v.ch = y - v.gap + v.margin
	if v.ch < v.vh { // little to show: in the middle of the window
		shift := (v.vh - v.ch) / 2
		for _, r := range shown {
			for i := r[0]; i <= r[1]; i++ {
				v.pages[i].Y += shift
			}
		}
		v.ch = v.vh
	}
	v.clamp()
}

// clamp keeps the viewport on the canvas.
func (v *View) clamp() {
	v.X = max(0, min(v.X, v.cw-v.vw))
	v.Y = max(0, min(v.Y, v.ch-v.vh))
}

// ScrollTo moves the viewport; it reports whether it moved.
func (v *View) ScrollTo(x, y int) bool {
	ox, oy := v.X, v.Y
	v.X, v.Y = x, y
	v.clamp()
	return v.X != ox || v.Y != oy
}

// ScrollBy moves the viewport by so many pixels. Without continuous
// scrolling, going on at the bottom of a row shows the next row and going on
// at the top the previous one.
func (v *View) ScrollBy(dx, dy int) bool {
	if v.ScrollTo(v.X+dx, v.Y+dy) {
		return true
	}
	if !v.continuous && dx == 0 {
		switch {
		case dy > 0 && v.row < len(v.rows)-1:
			v.showRow(v.row+1, false)
			return true
		case dy < 0 && v.row > 0:
			v.showRow(v.row-1, true)
			return true
		}
	}
	return false
}

// showRow shows another row when not continuous, at its top or its bottom.
func (v *View) showRow(row int, bottom bool) {
	v.row = max(0, min(row, len(v.rows)-1))
	v.arrange()
	v.Y = 0
	if bottom {
		v.Y = v.ch
	}
	v.clamp()
}

// Page returns where a page is in the viewport; ok is false for a page that
// is not laid out (another row, when not continuous).
func (v *View) Page(i int) (Rect, bool) {
	if i < 0 || i >= len(v.pages) || v.pages[i].W == 0 {
		return Rect{}, false
	}
	r := v.pages[i]
	r.X -= v.X
	r.Y -= v.Y
	return r, true
}

// Visible returns the pages of which a part is in the viewport, in order.
func (v *View) Visible() []int {
	var out []int
	port := Rect{0, 0, v.vw, v.vh}
	first, last := 0, len(v.pages)-1
	if !v.continuous && len(v.rows) > 0 {
		first, last = v.rows[v.row][0], v.rows[v.row][1]
	} else if len(v.pages) > 64 {
		// Rows are in order from top to bottom: look near the first one
		// that reaches into the viewport.
		lo, hi := 0, len(v.rows)-1
		for lo < hi {
			m := (lo + hi) / 2
			if p := v.pages[v.rows[m][1]]; p.Bottom()+v.gap <= v.Y {
				lo = m + 1
			} else {
				hi = m
			}
		}
		first = v.rows[max(0, lo-1)][0]
	}
	for i := first; i <= last; i++ {
		r, ok := v.Page(i)
		if !ok {
			continue
		}
		if r.Intersects(port) {
			out = append(out, i)
		} else if r.Y >= v.vh {
			break
		}
	}
	return out
}

// Current is the page that the window is "on": the one that has the middle
// of the viewport, or else the one nearest to it.
func (v *View) Current() int {
	if len(v.pages) == 0 {
		return 0
	}
	page, _ := v.Nearest(v.vw/2, v.vh/3)
	return page
}

// Rows returns the number of rows and the row that is shown or current.
func (v *View) Rows() (count, current int) {
	if v.continuous {
		return len(v.rows), v.rowOf(v.Current())
	}
	return len(v.rows), v.row
}

// GoTo shows a page at the top of the viewport, or the point at of it.
func (v *View) GoTo(page int, at *engine.Point) {
	if len(v.pages) == 0 {
		return
	}
	page = max(0, min(page, len(v.pages)-1))
	if !v.continuous && v.rowOf(page) != v.row {
		v.row = v.rowOf(page)
		v.arrange()
	}
	r := v.pages[page]
	y := r.Y - v.margin
	if at != nil && (at.X != 0 || at.Y != 0) {
		_, py := v.canvasPoint(page, *at)
		y = py - v.margin
	}
	x := v.X
	if r.X < v.X || r.Right() > v.X+v.vw { // not in sight sideways
		x = r.X - v.margin
		if r.W < v.vw {
			x = r.X - (v.vw-r.W)/2
		}
	}
	v.X, v.Y = x, y
	v.clamp()
}

// Reveal scrolls as little as needed to bring a rectangle of a page in
// sight, with some room around it.
func (v *View) Reveal(page int, r engine.Rect) {
	if page < 0 || page >= len(v.pages) {
		return
	}
	if !v.continuous && v.rowOf(page) != v.row {
		v.row = v.rowOf(page)
		v.arrange()
	}
	box := v.canvasRect(page, r)
	pad := v.vh / 6
	if box.Y < v.Y+pad/2 || box.Bottom() > v.Y+v.vh-pad/2 {
		v.Y = box.Y - pad
	}
	if box.X < v.X || box.Right() > v.X+v.vw {
		v.X = box.X - v.vw/4
	}
	v.clamp()
}

// StepRow goes to the first page of a row further on (delta above zero) or
// back, for Page Down and Page Up when a row fits in the window.
func (v *View) StepRow(delta int) {
	_, cur := v.Rows()
	row := max(0, min(cur+delta, len(v.rows)-1))
	if len(v.rows) > 0 {
		v.GoTo(v.rows[row][0], nil)
	}
}

// canvasPoint is the pixel of the canvas where a point of a page is.
func (v *View) canvasPoint(page int, at engine.Point) (int, int) {
	r := v.pages[page]
	x, y := TurnPoint(v.sizes[page], at, v.turn)
	return r.X + int(math.Round(x*v.scale)), r.Y + int(math.Round(y*v.scale))
}

// canvasRect is the rectangle of the canvas that a rectangle of a page
// covers.
func (v *View) canvasRect(page int, r engine.Rect) Rect {
	x0, y0 := TurnPoint(v.sizes[page], engine.Point{X: r.X0, Y: r.Y0}, v.turn)
	x1, y1 := TurnPoint(v.sizes[page], engine.Point{X: r.X1, Y: r.Y1}, v.turn)
	x0, x1 = min(x0, x1), max(x0, x1)
	y0, y1 = min(y0, y1), max(y0, y1)
	p := v.pages[page]
	left, top := int(math.Floor(x0*v.scale)), int(math.Floor(y0*v.scale))
	right, bottom := int(math.Ceil(x1*v.scale)), int(math.Ceil(y1*v.scale))
	return Rect{p.X + left, p.Y + top, right - left, bottom - top}
}

// FromPage is where a rectangle of a page is in the viewport.
func (v *View) FromPage(page int, r engine.Rect) (Rect, bool) {
	if page < 0 || page >= len(v.pages) || v.pages[page].W == 0 {
		return Rect{}, false
	}
	out := v.canvasRect(page, r)
	out.X -= v.X
	out.Y -= v.Y
	return out, true
}

// ToPage tells which point of which page is at a pixel of the viewport; ok
// is false between and around the pages.
func (v *View) ToPage(vx, vy int) (page int, at engine.Point, ok bool) {
	for _, i := range v.Visible() {
		if r, _ := v.Page(i); r.Contains(vx, vy) {
			return i, v.pagePoint(i, vx, vy), true
		}
	}
	return 0, engine.Point{}, false
}

// Nearest is ToPage that always answers: off the pages it gives the nearest
// point of the nearest page.
func (v *View) Nearest(vx, vy int) (int, engine.Point) {
	best, bestDist := -1, math.MaxFloat64
	consider := func(i int) {
		r, ok := v.Page(i)
		if !ok {
			return
		}
		dx := float64(max(r.X-vx, 0, vx-(r.Right()-1)))
		dy := float64(max(r.Y-vy, 0, vy-(r.Bottom()-1)))
		if d := dx*dx + dy*dy; d < bestDist {
			best, bestDist = i, d
		}
	}
	for _, i := range v.Visible() {
		consider(i)
	}
	if best < 0 { // nothing in sight: a gap, or an empty window
		for i := range v.pages {
			consider(i)
		}
	}
	if best < 0 {
		return 0, engine.Point{}
	}
	r, _ := v.Page(best)
	vx = max(r.X, min(vx, r.Right()-1))
	vy = max(r.Y, min(vy, r.Bottom()-1))
	return best, v.pagePoint(best, vx, vy)
}

func (v *View) pagePoint(page, vx, vy int) engine.Point {
	r, _ := v.Page(page)
	return UnturnPoint(v.sizes[page], float64(vx-r.X)/v.scale, float64(vy-r.Y)/v.scale, v.turn)
}

// TurnPoint turns a point of a page of a size clockwise by so many
// quarters: it returns where the point is on the page as it is shown, in
// points.
func TurnPoint(size engine.Size, p engine.Point, turn int) (x, y float64) {
	switch turn & 3 {
	case 1:
		return size.H - p.Y, p.X
	case 2:
		return size.W - p.X, size.H - p.Y
	case 3:
		return p.Y, size.W - p.X
	}
	return p.X, p.Y
}

// UnturnPoint is the opposite of TurnPoint.
func UnturnPoint(size engine.Size, x, y float64, turn int) engine.Point {
	switch turn & 3 {
	case 1:
		return engine.Point{X: y, Y: size.H - x}
	case 2:
		return engine.Point{X: size.W - x, Y: size.H - y}
	case 3:
		return engine.Point{X: size.W - y, Y: x}
	}
	return engine.Point{X: x, Y: y}
}

// ZoomSteps are the zooms that zooming in and out stops at.
var ZoomSteps = []float64{0.1, 0.125, 0.25, 0.33, 0.5, 0.67, 0.75, 1, 1.25, 1.5, 2, 3, 4, 6, 8, 12, 16, 24, 32, 48, 64}

// NextZoom is the next stop above (dir > 0) or below a zoom.
func NextZoom(zoom float64, dir int) float64 {
	const eps = 1e-3
	if dir > 0 {
		for _, s := range ZoomSteps {
			if s > zoom*(1+eps) {
				return s
			}
		}
		return MaxZoom
	}
	for i := len(ZoomSteps) - 1; i >= 0; i-- {
		if ZoomSteps[i] < zoom*(1-eps) {
			return ZoomSteps[i]
		}
	}
	return MinZoom
}

// PointOn tells which point of a page is at a pixel of the viewport; beside
// the page it gives the nearest point of it. ok is false for a page that is
// not laid out.
func (v *View) PointOn(page, vx, vy int) (at engine.Point, ok bool) {
	r, ok := v.Page(page)
	if !ok {
		return engine.Point{}, false
	}
	vx = max(r.X, min(vx, r.Right()-1))
	vy = max(r.Y, min(vy, r.Bottom()-1))
	return v.pagePoint(page, vx, vy), true
}

// PointAt is the pixel of the viewport where a point of a page is.
func (v *View) PointAt(page int, at engine.Point) (vx, vy int, ok bool) {
	if page < 0 || page >= len(v.pages) || v.pages[page].W == 0 {
		return 0, 0, false
	}
	x, y := v.canvasPoint(page, at)
	return x - v.X, y - v.Y, true
}

// ZoomTo shows a rectangle of a page as large as fits in the window.
func (v *View) ZoomTo(page int, r engine.Rect) {
	if page < 0 || page >= len(v.pages) || r.Empty() {
		return
	}
	x0, y0 := TurnPoint(v.sizes[page], engine.Point{X: r.X0, Y: r.Y0}, v.turn)
	x1, y1 := TurnPoint(v.sizes[page], engine.Point{X: r.X1, Y: r.Y1}, v.turn)
	w, h := math.Abs(x1-x0), math.Abs(y1-y0)
	if w < 1 || h < 1 {
		return
	}
	scale := min(float64(v.vw)/w, float64(v.vh)/h)
	v.fit, v.zoom = FitNone, max(MinZoom, min(scale*72/v.dpi, MaxZoom))
	if !v.continuous {
		v.row = v.rowOf(page)
	}
	v.arrange()
	box := v.canvasRect(page, r)
	v.X = box.X - (v.vw-box.W)/2
	v.Y = box.Y - (v.vh-box.H)/2
	v.clamp()
}
