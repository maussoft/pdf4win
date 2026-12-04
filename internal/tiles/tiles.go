// Package tiles keeps the rendered parts of pages and has the missing ones
// drawn in the background. A page is cut into tiles of Size pixels; painting
// the window takes the tiles that are there and asks for the ones that are
// not, so it never waits for a page to be drawn.
//
// The bitmaps are made by the window (DIB sections on Windows), outside the
// memory that Go manages, and the cache is bounded by their bytes.
package tiles

import (
	"sync"

	"github.com/mevdschee/pdf4win/internal/engine"
)

// Size is the width and height of a tile in pixels.
const Size = 512

// Whole is the X and Y of a key that is not a tile but a page as a whole: a
// thumbnail, or the rough picture that is shown until the tiles are drawn.
const Whole = -1

// Key names a rendered tile.
type Key struct {
	Doc   uint64 // a number that changes when the document does
	Page  int
	Scale float64 // pixels for a point
	Turn  int
	X, Y  int // column and row of the tile, or Whole
}

// Bitmap is the picture of a tile.
type Bitmap interface {
	// Free releases the bitmap. It is called once, when nothing draws it.
	Free()
}

// Alloc makes a bitmap of w by h pixels and returns the memory to draw in,
// rows of stride bytes. It is called on the goroutines that render.
type Alloc func(w, h int) (bmp Bitmap, pix []byte, stride int)

// Want is a tile that is needed: its key, the document to draw it from and
// the pixels of the page that it covers at the scale of the key.
type Want struct {
	Key        Key
	Doc        engine.Document
	X, Y, W, H int
}

type entry struct {
	bmp   Bitmap
	bytes int64
	used  int64
}

// Cache holds the tiles. Get, Want, Forget and Trim are for the goroutine of
// the window; bitmaps are only freed there, so one that is being painted
// stays valid.
type Cache struct {
	alloc Alloc
	ready func(Key)
	max   int64
	count int

	mu      sync.Mutex
	wake    *sync.Cond
	tiles   map[Key]*entry
	bytes   int64
	tick    int64
	queue   []Want
	wanted  map[Key]bool
	working map[Key]bool
	closed  bool
	done    sync.WaitGroup
}

// maxBitmaps bounds the number of bitmaps next to their bytes: Windows gives
// a process ten thousand GDI objects.
const maxBitmaps = 4000

// New makes a cache of at most maxBytes of pixels, with so many goroutines
// drawing. ready is called on one of them when a tile has been drawn.
func New(alloc Alloc, maxBytes int64, workers int, ready func(Key)) *Cache {
	c := &Cache{alloc: alloc, ready: ready, max: maxBytes, count: maxBitmaps,
		tiles: map[Key]*entry{}, wanted: map[Key]bool{}, working: map[Key]bool{}}
	c.wake = sync.NewCond(&c.mu)
	for i := 0; i < max(1, workers); i++ {
		c.done.Add(1)
		go c.work()
	}
	return c
}

// Get returns a tile, or nil when it is not drawn yet.
func (c *Cache) Get(k Key) Bitmap {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.tiles[k]
	if e == nil {
		return nil
	}
	c.tick++
	e.used = c.tick
	return e.bmp
}

// Want says which tiles are needed now, the most urgent first. It replaces
// what was asked before: a tile that is no longer wanted is not drawn, and
// one that is being drawn at this moment is thrown away when it is done.
func (c *Cache) Want(wants []Want) {
	c.mu.Lock()
	c.queue = c.queue[:0]
	clear(c.wanted)
	for _, w := range wants {
		c.wanted[w.Key] = true
		if c.tiles[w.Key] == nil && !c.working[w.Key] {
			c.queue = append(c.queue, w)
		}
	}
	free := c.trim()
	c.mu.Unlock()
	for _, b := range free {
		b.Free()
	}
	c.wake.Broadcast()
}

// trim takes the tiles that were used longest ago out of a cache that is
// too full, and returns their bitmaps to be freed. Tiles that are wanted
// now stay.
func (c *Cache) trim() []Bitmap {
	var free []Bitmap
	for c.bytes > c.max || len(c.tiles) > c.count {
		var oldest Key
		var e *entry
		for k, v := range c.tiles {
			if !c.wanted[k] && (e == nil || v.used < e.used) {
				oldest, e = k, v
			}
		}
		if e == nil {
			break
		}
		delete(c.tiles, oldest)
		c.bytes -= e.bytes
		free = append(free, e.bmp)
	}
	return free
}

// Forget drops every tile of a document, when it is closed or changed.
func (c *Cache) Forget(doc uint64) {
	c.mu.Lock()
	var free []Bitmap
	for k, e := range c.tiles {
		if k.Doc == doc {
			delete(c.tiles, k)
			c.bytes -= e.bytes
			free = append(free, e.bmp)
		}
	}
	queue := c.queue[:0]
	for _, w := range c.queue {
		if w.Key.Doc != doc {
			queue = append(queue, w)
		}
	}
	c.queue = queue
	for k := range c.wanted {
		if k.Doc == doc {
			delete(c.wanted, k)
		}
	}
	c.mu.Unlock()
	for _, b := range free {
		b.Free()
	}
}

// Bytes is how much the cache holds.
func (c *Cache) Bytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}

// Busy reports whether tiles are waiting or being drawn.
func (c *Cache) Busy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.queue) > 0 || len(c.working) > 0
}

// Close stops the drawing and frees every tile.
func (c *Cache) Close() {
	c.mu.Lock()
	c.closed = true
	c.queue = nil
	c.mu.Unlock()
	c.wake.Broadcast()
	c.done.Wait()
	for _, e := range c.tiles {
		e.bmp.Free()
	}
	c.tiles = map[Key]*entry{}
	c.bytes = 0
}

func (c *Cache) work() {
	defer c.done.Done()
	for {
		c.mu.Lock()
		for len(c.queue) == 0 && !c.closed {
			c.wake.Wait()
		}
		if c.closed {
			c.mu.Unlock()
			return
		}
		w := c.queue[0]
		c.queue = c.queue[1:]
		c.working[w.Key] = true
		c.mu.Unlock()

		bmp, bytes := c.render(w)

		c.mu.Lock()
		delete(c.working, w.Key)
		keep := bmp != nil && c.wanted[w.Key] && c.tiles[w.Key] == nil && !c.closed
		if keep {
			c.tick++
			c.tiles[w.Key] = &entry{bmp: bmp, bytes: bytes, used: c.tick}
			c.bytes += bytes
		}
		c.mu.Unlock()
		switch {
		case keep:
			c.ready(w.Key)
		case bmp != nil:
			bmp.Free() // it left the screen while it was drawn
		}
	}
}

// render draws one tile. A page that fails to draw gives the tile as far as
// it got, which is white at worst: asking again would fail again.
func (c *Cache) render(w Want) (Bitmap, int64) {
	if w.W <= 0 || w.H <= 0 {
		return nil, 0
	}
	bmp, pix, stride := c.alloc(w.W, w.H)
	if bmp == nil {
		return nil, 0
	}
	t := &engine.Tile{X: w.X, Y: w.Y, W: w.W, H: w.H, Stride: stride, Pix: pix}
	func() {
		defer func() { recover() }() // a file that trips the library must not end the program
		w.Doc.Render(w.Key.Page, w.Key.Scale, w.Key.Turn, t)
	}()
	return bmp, int64(stride) * int64(w.H)
}

// Grid returns the tiles that cover a part of a page: of a page of pw by ph
// pixels, the part x, y, w, h. Each is given as a column, a row and the
// pixels it covers.
func Grid(pw, ph, x, y, w, h int) []Want {
	x0, y0 := max(0, x)/Size, max(0, y)/Size
	x1, y1 := (min(pw, x+w)-1)/Size, (min(ph, y+h)-1)/Size
	var out []Want
	for ty := y0; ty <= y1; ty++ {
		for tx := x0; tx <= x1; tx++ {
			tw, th := min(Size, pw-tx*Size), min(Size, ph-ty*Size)
			if tw <= 0 || th <= 0 {
				continue
			}
			out = append(out, Want{Key: Key{X: tx, Y: ty}, X: tx * Size, Y: ty * Size, W: tw, H: th})
		}
	}
	return out
}
