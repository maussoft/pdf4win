// Package synctex reads the files that TeX writes next to a PDF to tell
// which line of the source made which place on a page. With them a click
// on a page goes to the line in the editor (inverse search) and the editor
// can show the place of a line in the PDF (forward search).
//
// A SyncTeX file lists the source files with a number each and then, page
// by page, the boxes that TeX made: a line of text is a horizontal box
// with words, spaces and formulas in it, and every one of them names the
// file and the line that it came from.
package synctex

import (
	"bufio"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// maxRecords bounds the memory that a file can take: a book of a thousand
// pages has a few million.
const maxRecords = 20_000_000

// record is one line of the file: a box or a thing in a box.
type record struct {
	kind    byte  // '[' '(' 'v' 'h' 'x' 'k' 'g' '$' 'r'
	tag     int32 // the source file
	line    int32
	h, v    int32 // the place: the left end of the base line
	w, t, d int32 // the width, the height above and the depth under the base line
	parent  int32 // the box it is in, as an index in the page; -1 for none
}

// Index is a SyncTeX file that was read.
type Index struct {
	dir     string // where the file is: names in it may count from there
	inputs  map[int32]string
	pages   [][]record // pages[0] is page 1
	unit    float64    // points of a PDF for one unit of the file
	offsetX float64    // in points
	offsetY float64
}

// Find returns the SyncTeX file of a PDF file, or "" when there is none.
func Find(pdf string) string {
	base := strings.TrimSuffix(pdf, filepath.Ext(pdf))
	for _, ext := range []string{".synctex.gz", ".synctex"} {
		if info, err := os.Stat(base + ext); err == nil && !info.IsDir() {
			return base + ext
		}
	}
	return ""
}

// Open reads a SyncTeX file, packed with gzip or not.
func Open(path string) (*Index, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(strings.ToLower(path), ".gz") {
		z, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer z.Close()
		r = z
	}
	ix, err := Parse(r)
	if err != nil {
		return nil, err
	}
	ix.dir = filepath.Dir(path)
	return ix, nil
}

// Parse reads the text of a SyncTeX file.
func Parse(r io.Reader) (*Index, error) {
	ix := &Index{inputs: map[int32]string{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	if !sc.Scan() || !strings.HasPrefix(sc.Text(), "SyncTeX Version:") {
		return nil, errors.New("this is not a SyncTeX file")
	}
	unit, mag := 1.0, 1000.0
	var offX, offY float64
	var page []record
	var stack []int32 // the boxes that are open
	inPage, inForm := false, false
	lastV := int32(0)
	total := 0
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		c := line[0]
		switch {
		case c == 'I' && strings.HasPrefix(line, "Input:"):
			tag, name, ok := strings.Cut(line[len("Input:"):], ":")
			if n, err := strconv.Atoi(tag); ok && err == nil {
				ix.inputs[int32(n)] = name
			}
		case !inPage && strings.HasPrefix(line, "Magnification:"):
			mag = number(line[len("Magnification:"):], 1000)
		case !inPage && strings.HasPrefix(line, "Unit:"):
			unit = number(line[len("Unit:"):], 1)
		case !inPage && strings.HasPrefix(line, "X Offset:"):
			offX = number(line[len("X Offset:"):], 0)
		case !inPage && strings.HasPrefix(line, "Y Offset:"):
			offY = number(line[len("Y Offset:"):], 0)
		case c == '{':
			n, err := strconv.Atoi(line[1:])
			if err != nil || n < 1 || n > 1_000_000 {
				continue
			}
			for len(ix.pages) < n {
				ix.pages = append(ix.pages, nil)
			}
			page, stack, inPage = nil, stack[:0], true
		case c == '}':
			if n, err := strconv.Atoi(line[1:]); err == nil && n >= 1 && n <= len(ix.pages) && inPage {
				ix.pages[n-1] = page
			}
			page, inPage = nil, false
		case c == '<':
			inForm = true // a picture that is used on pages: it has no place of its own
		case c == '>':
			inForm = false
		case !inPage || inForm:
		case c == ']' || c == ')':
			if n := len(stack); n > 0 {
				stack = stack[:n-1]
			}
		case strings.IndexByte("[(vhxkg$r", c) >= 0:
			rec, ok := parseRecord(line, &lastV)
			if !ok {
				continue
			}
			rec.parent = -1
			if n := len(stack); n > 0 {
				rec.parent = stack[n-1]
			}
			if total++; total > maxRecords {
				return nil, errors.New("the SyncTeX file is too large")
			}
			page = append(page, rec)
			if c == '[' || c == '(' {
				stack = append(stack, int32(len(page)-1))
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	// A unit of the file is so many scaled points of TeX, of which 65781.76
	// make a point of a PDF.
	ix.unit = unit * mag / 1000 / 65781.76
	ix.offsetX, ix.offsetY = offX/65781.76, offY/65781.76
	return ix, nil
}

func number(s string, def float64) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v == 0 && def != 0 {
		return def
	}
	return v
}

// parseRecord reads a line such as "(1,12:4736286,6321880:28417720,655360,0":
// the kind, the file and the line, the place and for a box its size. A
// place that is as high as the one before is written "=".
func parseRecord(line string, lastV *int32) (record, bool) {
	rec := record{kind: line[0]}
	parts := strings.Split(line[1:], ":")
	if len(parts) < 2 {
		return rec, false
	}
	link := strings.Split(parts[0], ",") // the file, the line and perhaps the column
	if len(link) < 2 {
		return rec, false
	}
	tag, err1 := strconv.Atoi(link[0])
	ln, err2 := strconv.Atoi(link[1])
	at := strings.Split(parts[1], ",")
	if err1 != nil || err2 != nil || len(at) < 2 {
		return rec, false
	}
	h, err := strconv.Atoi(at[0])
	if err != nil {
		return rec, false
	}
	v := int(*lastV)
	if at[1] != "=" {
		if v, err = strconv.Atoi(at[1]); err != nil {
			return rec, false
		}
	}
	rec.tag, rec.line, rec.h, rec.v = int32(tag), int32(ln), int32(h), int32(v)
	*lastV = rec.v
	if len(parts) >= 3 {
		size := strings.Split(parts[2], ",")
		get := func(i int) int32 {
			if i < len(size) {
				n, _ := strconv.Atoi(size[i])
				return int32(n)
			}
			return 0
		}
		rec.w, rec.t, rec.d = get(0), get(1), get(2)
	}
	return rec, true
}

// NumPages is the number of pages that the file knows.
func (ix *Index) NumPages() int { return len(ix.pages) }

// box is the place of a record in points from the top left of the page.
func (ix *Index) box(r *record) (x0, y0, x1, y1 float64) {
	w := r.w
	if w < 0 { // a box that was set to the left of its place
		return ix.offsetX + float64(r.h+w)*ix.unit, ix.offsetY + float64(r.v-r.t)*ix.unit,
			ix.offsetX + float64(r.h)*ix.unit, ix.offsetY + float64(r.v+r.d)*ix.unit
	}
	return ix.offsetX + float64(r.h)*ix.unit, ix.offsetY + float64(r.v-r.t)*ix.unit,
		ix.offsetX + float64(r.h+w)*ix.unit, ix.offsetY + float64(r.v+r.d)*ix.unit
}

// clean makes names of files comparable: one kind of slash, no "./" in
// front or in the middle, and no difference between capitals and small
// letters, as on Windows.
func clean(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	var parts []string
	for _, p := range strings.Split(name, "/") {
		switch p {
		case ".":
		case "..":
			if n := len(parts); n > 0 && parts[n-1] != ".." && parts[n-1] != "" {
				parts = parts[:n-1]
			} else {
				parts = append(parts, p)
			}
		default:
			if p == "" && len(parts) > 0 {
				continue
			}
			parts = append(parts, p)
		}
	}
	return strings.ToLower(strings.Join(parts, "/"))
}

func baseName(name string) string {
	name = clean(name)
	return name[strings.LastIndexByte(name, '/')+1:]
}

// tags finds the numbers of a source file: the same name, the same name
// counted from the folder of the SyncTeX file, or else the only file that
// is called the same.
func (ix *Index) tags(source string) map[int32]bool {
	want := clean(source)
	out := map[int32]bool{}
	for tag, name := range ix.inputs {
		n := clean(name)
		if n == want || clean(ix.dir+"/"+name) == want || strings.HasSuffix(want, "/"+n) {
			out[tag] = true
		}
	}
	if len(out) == 0 {
		base := baseName(source)
		for tag, name := range ix.inputs {
			if baseName(name) == base {
				out[tag] = true
			}
		}
	}
	return out
}

// Forward finds what a line of a source file became: the page, counting
// from zero, and the box on it in points from the top left. A line that
// made nothing itself, such as an empty one, gives the nearest line that
// did.
func (ix *Index) Forward(source string, line int) (page int, x0, y0, x1, y1 float64, ok bool) {
	tags := ix.tags(source)
	if len(tags) == 0 {
		return 0, 0, 0, 0, 0, false
	}
	// The line that is nearest, with the lines after it before those
	// before it: a paragraph is told by its last line.
	best, bestCost := int32(-1), int64(1)<<62
	for _, recs := range ix.pages {
		for i := range recs {
			r := &recs[i]
			if !tags[r.tag] || r.kind == '[' {
				continue
			}
			cost := int64(r.line) - int64(line)
			if cost < 0 {
				cost = -cost*2 + 1
			} else {
				cost *= 2
			}
			if cost < bestCost {
				best, bestCost = r.line, cost
			}
		}
	}
	if best < 0 {
		return 0, 0, 0, 0, 0, false
	}
	for p, recs := range ix.pages {
		found := false
		for i := range recs {
			r := &recs[i]
			if !tags[r.tag] || r.line != best || r.kind == '[' {
				continue
			}
			// A word or a space stands for the line of text that it is in.
			b := r
			if r.kind != '(' && r.kind != 'h' && r.kind != 'v' && r.parent >= 0 && recs[r.parent].kind == '(' {
				b = &recs[r.parent]
			}
			bx0, by0, bx1, by1 := ix.box(b)
			if b == r && r.kind != '(' && r.kind != 'h' && r.kind != 'v' && r.kind != 'r' {
				by0, bx1 = by0-10, bx0+10 // a thing without a box around it
			}
			if !found {
				x0, y0, x1, y1, found = bx0, by0, bx1, by1, true
				continue
			}
			x0, y0, x1, y1 = min(x0, bx0), min(y0, by0), max(x1, bx1), max(y1, by1)
		}
		if found {
			return p, x0, y0, x1, y1, true
		}
	}
	return 0, 0, 0, 0, 0, false
}

// Inverse finds the line of the source that made a place on a page; the
// page counts from zero and the place is in points from its top left. The
// name of the file is as TeX wrote it, made whole with the folder of the
// SyncTeX file when it is not.
func (ix *Index) Inverse(page int, x, y float64) (source string, line int, ok bool) {
	if page < 0 || page >= len(ix.pages) {
		return "", 0, false
	}
	recs := ix.pages[page]
	// The smallest line of text around the place, or else the nearest one.
	box, boxArea, near, nearDist := -1, 0.0, -1, 0.0
	for i := range recs {
		r := &recs[i]
		if r.kind != '(' {
			continue
		}
		x0, y0, x1, y1 := ix.box(r)
		if x >= x0 && x <= x1 && y >= y0 && y <= y1 {
			if area := (x1 - x0) * (y1 - y0); box < 0 || area < boxArea {
				box, boxArea = i, area
			}
			continue
		}
		dx := max(x0-x, 0, x-x1)
		dy := max(y0-y, 0, y-y1)
		if dist := dx + dy*4; near < 0 || dist < nearDist { // a line beside counts for more than one above
			near, nearDist = i, dist
		}
	}
	if box < 0 {
		if near < 0 || nearDist > 144 {
			return "", 0, false
		}
		box = near
	}
	// In that line, the thing that is nearest to the place.
	best, bestDist := box, -1.0
	for i := box + 1; i < len(recs); i++ {
		r := &recs[i]
		inside := false
		for p := r.parent; p >= 0; p = recs[p].parent {
			if int(p) == box {
				inside = true
				break
			}
		}
		if !inside {
			if r.parent < int32(box) {
				break // past the end of the box
			}
			continue
		}
		if r.kind == '[' || r.kind == '(' {
			continue
		}
		x0, _, x1, _ := ix.box(r)
		dist := max(x0-x, 0, x-x1)
		if bestDist < 0 || dist < bestDist {
			best, bestDist = i, dist
		}
	}
	r := &recs[best]
	name, found := ix.inputs[r.tag]
	if !found || r.line <= 0 {
		return "", 0, false
	}
	return ix.path(name), int(r.line), true
}

// path makes the name of a source file whole.
func (ix *Index) path(name string) string {
	if ix.dir == "" || filepath.IsAbs(name) || strings.HasPrefix(name, "/") || len(name) > 1 && name[1] == ':' {
		return filepath.Clean(name)
	}
	return filepath.Join(ix.dir, filepath.FromSlash(name))
}
