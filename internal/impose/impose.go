// Package impose works out what goes where on the sheets of a printout:
// which pages the user asked for, how many go on a sheet and in which
// order, and how large each one is printed. It only counts; the drawing is
// done by the program.
package impose

import (
	"errors"
	"strconv"
	"strings"
)

// Blank is a place on a sheet that stays empty.
const Blank = -1

// Scale is how a page is fitted to the paper.
type Scale int

const (
	Fit    Scale = iota // as large as fits, larger or smaller than the page is
	Shrink              // smaller when the page is larger than the paper, else its own size
	Actual              // its own size, whatever the paper
)

// Rect is a part of a sheet, in the units of the caller.
type Rect struct{ X, Y, W, H float64 }

// ParseRange reads the pages that a user asks for, such as "1-3, 7, 10-",
// for a document of n pages. The pages come back counting from zero and in
// the order they were asked for; an empty text means all of them. Numbers
// past the end are cut off and a range may run backwards ("5-2").
func ParseRange(s string, n int) ([]int, error) {
	s = strings.TrimSpace(s)
	if n <= 0 {
		return nil, nil
	}
	var out []int
	if s == "" {
		for i := 0; i < n; i++ {
			out = append(out, i)
		}
		return out, nil
	}
	bad := errors.New(`the pages are not understood; write them like "1-3, 7"`)
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		from, to, isRange := strings.Cut(part, "-")
		a, err := number(from, 1)
		if err != nil {
			return nil, bad
		}
		b := a
		if isRange {
			if b, err = number(to, n); err != nil {
				return nil, bad
			}
		}
		if a > n && b > n {
			continue
		}
		a, b = min(a, n), min(b, n)
		step := 1
		if b < a {
			step = -1
		}
		for i := a; ; i += step {
			out = append(out, i-1)
			if i == b {
				break
			}
			if len(out) > 100000 {
				return nil, errors.New("that is too many pages")
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the document has no such pages")
	}
	return out, nil
}

// number reads a page number; an empty one is the end of an open range.
func number(s string, empty int) (int, error) {
	if s == "" {
		return empty, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 1 {
		return 0, errors.New("not a page number")
	}
	return v, nil
}

// Sheets puts pages on sides of sheets, perSheet on each, in reading order.
// The last side is filled up with blanks.
func Sheets(pages []int, perSheet int) [][]int {
	perSheet = max(1, perSheet)
	var out [][]int
	for i := 0; i < len(pages); i += perSheet {
		side := make([]int, perSheet)
		for j := range side {
			side[j] = Blank
			if i+j < len(pages) {
				side[j] = pages[i+j]
			}
		}
		out = append(out, side)
	}
	return out
}

// Booklet puts pages two on a side so that the sheets, printed on both
// sides with the flip on the short edge, laid on each other and folded
// down the middle, make a booklet. The sides come in the order they are
// printed: the front of the first sheet, its back, the front of the second.
func Booklet(pages []int) [][]int {
	n := (len(pages) + 3) / 4 * 4
	at := func(i int) int {
		if i < len(pages) {
			return pages[i]
		}
		return Blank
	}
	var out [][]int
	for i := 0; i < n/2; i += 2 {
		out = append(out, []int{at(n - 1 - i), at(i)})     // front: last, first
		out = append(out, []int{at(i + 1), at(n - 2 - i)}) // back: second, last but one
	}
	return out
}

// Grid is the number of columns and rows for perSheet pages on a sheet
// that is wider than high (landscape) or not.
func Grid(perSheet int, landscape bool) (cols, rows int) {
	switch {
	case perSheet <= 1:
		return 1, 1
	case perSheet == 2:
		cols, rows = 1, 2
	case perSheet <= 4:
		return 2, 2
	case perSheet <= 6:
		cols, rows = 2, 3
	case perSheet <= 9:
		return 3, 3
	default:
		return 4, 4
	}
	if landscape {
		cols, rows = rows, cols
	}
	return cols, rows
}

// Landscape tells whether a sheet should lie on its side for perSheet
// pages of which most are w by h: one page lies as it is, two upright
// pages go side by side on a sheet on its side, four keep the paper as the
// pages are.
func Landscape(perSheet int, w, h float64) bool {
	wide := w > h
	switch {
	case perSheet == 2, perSheet > 4 && perSheet <= 6:
		return !wide
	}
	return wide
}

// Cells cuts the part of a sheet that can be printed on into cols by rows
// cells with a gap between them, in reading order.
func Cells(area Rect, cols, rows int, gap float64) []Rect {
	cols, rows = max(1, cols), max(1, rows)
	w := (area.W - gap*float64(cols-1)) / float64(cols)
	h := (area.H - gap*float64(rows-1)) / float64(rows)
	out := make([]Rect, 0, cols*rows)
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			out = append(out, Rect{area.X + float64(c)*(w+gap), area.Y + float64(r)*(h+gap), w, h})
		}
	}
	return out
}

// Place returns where a page of w by h, in its own size, goes in a cell:
// in the middle, as large as the scale says.
func Place(cell Rect, w, h float64, scale Scale) Rect {
	if w <= 0 || h <= 0 {
		return Rect{cell.X, cell.Y, 0, 0}
	}
	f := min(cell.W/w, cell.H/h)
	switch scale {
	case Shrink:
		f = min(f, 1)
	case Actual:
		f = 1
	}
	return Rect{cell.X + (cell.W-w*f)/2, cell.Y + (cell.H-h*f)/2, w * f, h * f}
}

// Bands cuts a picture of w by h pixels into strips of whole rows of at
// most maxBytes each, for a printer that is given a page in parts. It
// returns the first row of each strip and, last, h.
func Bands(w, h, maxBytes int) []int {
	if w <= 0 || h <= 0 {
		return []int{0}
	}
	rows := max(16, maxBytes/(w*4))
	out := []int{0}
	for y := rows; y < h; y += rows {
		out = append(out, y)
	}
	return append(out, h)
}
