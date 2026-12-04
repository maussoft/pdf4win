package tiles

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mevdschee/pdf4win/internal/engine"
)

// fakeDoc fills a tile with the number of its page.
type fakeDoc struct {
	engine.Document
	renders atomic.Int64
	gate    chan struct{} // when set, a render waits for it
}

func (d *fakeDoc) Render(i int, zoom float64, turn int, t *engine.Tile) error {
	if d.gate != nil {
		<-d.gate
	}
	d.renders.Add(1)
	for j := range t.Pix {
		t.Pix[j] = byte(i)
	}
	if i == 13 {
		panic("a page the library cannot stand")
	}
	return nil
}

type fakeBitmap struct {
	pix   []byte
	freed *atomic.Int64
}

func (b *fakeBitmap) Free() { b.freed.Add(1) }

type harness struct {
	c     *Cache
	freed atomic.Int64
	mu    sync.Mutex
	ready []Key
}

func newHarness(maxBytes int64) *harness {
	h := &harness{}
	alloc := func(w, hh int) (Bitmap, []byte, int) {
		b := &fakeBitmap{pix: make([]byte, w*hh*4), freed: &h.freed}
		return b, b.pix, w * 4
	}
	h.c = New(alloc, maxBytes, 4, func(k Key) {
		h.mu.Lock()
		h.ready = append(h.ready, k)
		h.mu.Unlock()
	})
	return h
}

func (h *harness) wait(t *testing.T) {
	t.Helper()
	for i := 0; i < 2000 && h.c.Busy(); i++ {
		time.Sleep(time.Millisecond)
	}
	if h.c.Busy() {
		t.Fatal("the tiles were not drawn")
	}
}

func want(d engine.Document, page, x, y int) Want {
	return Want{Key: Key{Doc: 1, Page: page, Scale: 1, X: x, Y: y}, Doc: d, X: x * Size, Y: y * Size, W: Size, H: Size}
}

func TestDrawAndGet(t *testing.T) {
	h := newHarness(1 << 30)
	defer h.c.Close()
	d := &fakeDoc{}
	wants := []Want{want(d, 7, 0, 0), want(d, 7, 1, 0), want(d, 13, 0, 0)}
	if h.c.Get(wants[0].Key) != nil {
		t.Fatal("a tile that was never drawn is there")
	}
	h.c.Want(wants)
	h.wait(t)
	for _, w := range wants {
		b, _ := h.c.Get(w.Key).(*fakeBitmap)
		if b == nil || b.pix[0] != byte(w.Key.Page) {
			t.Errorf("tile %+v: %v", w.Key, b)
		}
	}
	if len(h.ready) != 3 || h.c.Bytes() != 3*Size*Size*4 {
		t.Errorf("%d tiles were announced, %d bytes are held", len(h.ready), h.c.Bytes())
	}
	// Asking again draws nothing.
	h.c.Want(wants)
	h.wait(t)
	if n := d.renders.Load(); n != 3 {
		t.Errorf("%d renders for 3 tiles", n)
	}
}

func TestTheCacheIsBounded(t *testing.T) {
	const tile = Size * Size * 4
	h := newHarness(4 * tile)
	defer h.c.Close()
	d := &fakeDoc{}
	for page := 0; page < 10; page++ {
		h.c.Want([]Want{want(d, page, 0, 0)})
		h.wait(t)
		h.c.Get(want(d, page, 0, 0).Key)
	}
	h.c.Want(nil)
	if got := h.c.Bytes(); got > 4*tile {
		t.Errorf("the cache holds %d bytes, over its %d", got, 4*tile)
	}
	if h.freed.Load() != 6 {
		t.Errorf("%d bitmaps were freed, want 6", h.freed.Load())
	}
	// The ones used last are the ones that stayed.
	if h.c.Get(want(d, 9, 0, 0).Key) == nil || h.c.Get(want(d, 0, 0, 0).Key) != nil {
		t.Error("the wrong tiles were dropped")
	}
	// What is wanted is not dropped, however full the cache is.
	var all []Want
	for page := 20; page < 30; page++ {
		all = append(all, want(d, page, 0, 0))
	}
	h.c.Want(all)
	h.wait(t)
	h.c.Want(all)
	for _, w := range all {
		if h.c.Get(w.Key) == nil {
			t.Errorf("tile of page %d is wanted and gone", w.Key.Page)
		}
	}
}

func TestWhatLeftTheScreenIsNotKept(t *testing.T) {
	h := newHarness(1 << 30)
	defer h.c.Close()
	d := &fakeDoc{gate: make(chan struct{})}
	var wants []Want
	for page := 0; page < 20; page++ {
		wants = append(wants, want(d, page, 0, 0))
	}
	h.c.Want(wants)
	time.Sleep(20 * time.Millisecond) // four are being drawn, sixteen wait
	h.c.Want([]Want{want(d, 99, 0, 0)})
	close(d.gate)
	h.wait(t)
	if n := d.renders.Load(); n > 5 {
		t.Errorf("%d pages were drawn, the queue was not dropped", n)
	}
	for _, w := range wants {
		if h.c.Get(w.Key) != nil {
			t.Errorf("page %d was kept after it left the screen", w.Key.Page)
		}
	}
	if h.c.Get(want(d, 99, 0, 0).Key) == nil {
		t.Error("the page that is wanted is not there")
	}
}

func TestForget(t *testing.T) {
	h := newHarness(1 << 30)
	defer h.c.Close()
	d := &fakeDoc{}
	a, b := want(d, 1, 0, 0), want(d, 2, 0, 0)
	b.Key.Doc = 2
	h.c.Want([]Want{a, b})
	h.wait(t)
	h.c.Forget(1)
	if h.c.Get(a.Key) != nil || h.c.Get(b.Key) == nil || h.freed.Load() != 1 {
		t.Errorf("after forgetting document 1: %v, %v, %d freed", h.c.Get(a.Key), h.c.Get(b.Key), h.freed.Load())
	}
}

func TestGrid(t *testing.T) {
	// A page of 1200 by 700 pixels, all of it.
	g := Grid(1200, 700, 0, 0, 1200, 700)
	if len(g) != 6 {
		t.Fatalf("%d tiles", len(g))
	}
	if last := g[5]; last.Key.X != 2 || last.Key.Y != 1 || last.X != 1024 || last.Y != 512 || last.W != 176 || last.H != 188 {
		t.Errorf("last tile %+v", last)
	}
	// The part of it that a window shows.
	g = Grid(1200, 700, 500, 100, 100, 100)
	if len(g) != 2 || g[0].Key.X != 0 || g[1].Key.X != 1 || g[0].Key.Y != 0 {
		t.Errorf("a part: %+v", g)
	}
	// A window that reaches past the page.
	if g = Grid(1200, 700, -50, 600, 5000, 5000); len(g) != 3 {
		t.Errorf("past the page: %+v", g)
	}
	if g = Grid(1200, 700, 2000, 0, 100, 100); len(g) != 0 {
		t.Errorf("beside the page: %+v", g)
	}
}
