// Package shrink makes a smaller copy of a PDF file and checks it: every page
// of the copy is drawn and read and compared with the page it was made of.
// What does not come out right is left as it was.
package shrink

import (
	"errors"
	"reflect"
	"runtime"
	"sync"

	"github.com/mevdschee/pdf4win/internal/engine"
)

var (
	// ErrStopped is returned when the work was stopped.
	ErrStopped = errors.New("stopped")
	// ErrNoGain is returned for a file that does not get smaller.
	ErrNoGain = errors.New("the file cannot be made smaller")
)

// Level is how far to go.
type Level struct {
	DPI     float64 // zero leaves the pictures as they are
	Quality int
}

// File returns a smaller copy of a file. It asks stop now and then whether
// to give up.
func File(data []byte, password string, l Level, stop func() bool) ([]byte, error) {
	before, err := engine.Load(data, "a.pdf", password)
	if err != nil {
		return nil, err
	}
	defer before.Close()
	c := engine.Compression{DPI: l.DPI, Quality: l.Quality, Fonts: true, Keep: map[int]bool{}}
	// First with everything, then without the pictures of the pages that
	// came out wrong, then without touching the fonts, then without both.
	for try := range 4 {
		if stop() {
			return nil, ErrStopped
		}
		out, err := engine.Compress(data, password, c)
		if err == nil {
			var bad []int
			if bad, err = compare(before, out, password, stop); err == nil && len(bad) == 0 {
				if len(out) > len(data)*98/100 {
					return nil, ErrNoGain
				}
				return out, nil
			}
			for _, i := range bad {
				c.Keep[i] = true
			}
		}
		if errors.Is(err, ErrStopped) {
			return nil, err
		}
		if try >= 1 {
			c.Fonts = false
		}
		if try == 2 || err != nil {
			c.DPI = 0
		}
	}
	return nil, errors.New("the copy does not look the same, so it was not kept")
}

// compare returns the pages of a copy that are not like they were.
func compare(before engine.Document, data []byte, password string, stop func() bool) ([]int, error) {
	after, err := engine.Load(data, "a.pdf", password)
	if err != nil {
		return nil, err
	}
	defer after.Close()
	n := before.NumPages()
	if after.NumPages() != n {
		return nil, errors.New("the copy has another number of pages")
	}
	bad := make([]bool, n)
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(4, runtime.NumCPU()) {
		wg.Go(func() {
			for i := range next {
				bad[i] = !alike(before, after, i)
			}
		})
	}
	stopped := false
	for i := range n {
		if stopped = stop(); stopped {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	if stopped {
		return nil, ErrStopped
	}
	var out []int
	for i, b := range bad {
		if b {
			out = append(out, i)
		}
	}
	return out, nil
}

const (
	block  = 8  // pixels, at one pixel to the point
	slack  = 24 // of 255: what the average colour of a block may differ
	widest = 1600
)

// alike reports whether a page says the same and looks the same. The
// averages of small blocks are compared: those stay when a picture loses
// detail and change when a letter or a colour is lost.
func alike(before, after engine.Document, i int) bool {
	s := before.PageSize(i)
	if after.PageSize(i) != s {
		return false
	}
	x, errX := before.Text(i)
	y, errY := after.Text(i)
	if (errX == nil) != (errY == nil) || errX == nil && !reflect.DeepEqual(letters(x), letters(y)) {
		return false
	}
	zoom := min(1, widest/max(s.W, s.H, 1))
	w, h := int(s.W*zoom), int(s.H*zoom)
	if w < 1 || h < 1 {
		return true
	}
	draw := func(d engine.Document) ([]byte, error) {
		t := engine.Tile{W: w, H: h, Stride: w * 4, Pix: make([]byte, w*h*4)}
		err := d.Render(i, zoom, 0, &t)
		return t.Pix, err
	}
	p, errP := draw(before)
	q, errQ := draw(after)
	if (errP == nil) != (errQ == nil) {
		return false
	}
	for y := 0; y < h; y += block {
		for x := 0; x < w; x += block {
			var sum [3]int
			count := 0
			for yy := y; yy < min(y+block, h); yy++ {
				for xx := x; xx < min(x+block, w); xx++ {
					at := (yy*w + xx) * 4
					for k := range sum {
						sum[k] += int(p[at+k]) - int(q[at+k])
					}
					count++
				}
			}
			for _, d := range sum {
				// The blocks at the edges are small: one pixel may weigh more.
				if max(d, -d) > slack*max(count, block*block/2) {
					return false
				}
			}
		}
	}
	return true
}

func letters(t *engine.Text) []rune {
	var out []rune
	for _, b := range t.Blocks {
		for _, l := range b.Lines {
			for _, c := range l.Chars {
				out = append(out, c.Rune)
			}
		}
	}
	return out
}
