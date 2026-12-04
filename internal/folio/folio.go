// Package folio puts the folio library (github.com/gen2brain/folio,
// Apache-2.0) behind engine.Document. It is the read side of pdf4win and the
// only package that imports folio: PDF files, the reflowable books (EPUB,
// MOBI, AZW3, CHM, FB2) and SVG drawings are opened here.
//
// A page is not rendered as a whole. The first tile of a page at a zoom has
// the page recorded into a display list, which costs about as much as
// reading the page; after that every tile is the list played back into a
// bitmap of the size of the tile, on any number of goroutines at once.
package folio

import (
	"errors"
	"math"
	"sync"

	"github.com/gen2brain/folio/doc"
	"github.com/gen2brain/folio/gfx"
	"github.com/gen2brain/folio/html"
	"github.com/gen2brain/folio/pdf"
	"github.com/gen2brain/folio/raster"
	"github.com/gen2brain/folio/syntax"
	"github.com/mevdschee/pdf4win/internal/engine"
)

func init() { engine.Register(open) }

// PixelLimit bounds what one page may allocate while it is drawn, which is
// what stops a file that asks for a picture of a million by a million.
const PixelLimit = 1 << 27

// maxLists is how many recorded pages are kept. A window shows a few pages
// at one zoom, and each of them needs its list for every tile.
const maxLists = 12

type document struct {
	kind engine.Kind
	doc  doc.Document
	pdf  *pdf.Document  // nil unless it is a PDF
	book *html.Document // nil unless it is a book
	file *syntax.File   // the objects of a PDF

	// layout guards the pages of a book: laying it out again replaces them.
	layout sync.RWMutex
	sizes  []engine.Size
	closed bool

	mu         sync.Mutex
	lists      map[listKey]*list
	tick       int64
	layers     []pdf.Layer
	annots     bool // annotations are drawn
	fields     []engine.Field
	fieldsRead bool
}

type listKey struct {
	page int
	zoom float64
	turn int
}

// list is a recorded page: what it draws, at one zoom and rotation.
type list struct {
	once sync.Once
	dev  *gfx.ListDevice
	err  error
	used int64
}

func open(data []byte, name, password string) (engine.Document, error) {
	d := &document{lists: map[listKey]*list{}, annots: true}
	switch doc.Detect(data[:min(len(data), 1024)]) {
	case doc.KindPDF:
		p, err := pdf.Load(data, password)
		if err != nil {
			if errors.Is(err, syntax.ErrPassword) {
				return nil, engine.ErrPassword
			}
			return nil, err
		}
		d.kind, d.pdf, d.file, d.doc = engine.KindPDF, p, p.File(), pdfDoc{p}
		d.layers = p.Layers()
	case doc.KindBook:
		b, err := html.Load(data)
		if err != nil {
			return nil, err
		}
		b.PixelLimit = PixelLimit
		d.kind, d.book, d.doc = engine.KindBook, b, bookDoc{b}
	case doc.KindSVG:
		s, err := doc.Load(data)
		if err != nil {
			return nil, err
		}
		d.kind, d.doc = engine.KindDrawing, s
	default:
		return nil, engine.ErrUnsupported
	}
	d.measure()
	if len(d.sizes) == 0 {
		d.doc.Close()
		return nil, errors.New("the document has no pages")
	}
	return d, nil
}

// page is what the pages of the three kinds of document share beyond
// doc.Page.
type page interface {
	doc.Page
	Matrix(dpi float64) raster.Matrix
}

func (d *document) page(i int) (page, error) {
	p, err := d.doc.Page(i)
	if err != nil {
		return nil, err
	}
	pg, ok := p.(page)
	if !ok {
		return nil, errors.New("the page cannot be drawn")
	}
	return pg, nil
}

// measure reads the size of every page, which takes a fraction of a
// millisecond for a thousand pages of a PDF.
func (d *document) measure() {
	n := d.doc.NumPages()
	d.sizes = make([]engine.Size, n)
	for i := range d.sizes {
		d.sizes[i] = engine.Size{W: 612, H: 792}
		if p, err := d.page(i); err == nil {
			r := p.Matrix(72).ApplyRect(p.Bounds())
			if w, h := float64(r.X1-r.X0), float64(r.Y1-r.Y0); w >= 1 && h >= 1 {
				d.sizes[i] = engine.Size{W: w, H: h}
			}
		}
	}
}

func (d *document) Kind() engine.Kind { return d.kind }

func (d *document) NumPages() int {
	d.layout.RLock()
	defer d.layout.RUnlock()
	return len(d.sizes)
}

func (d *document) PageSize(i int) engine.Size {
	d.layout.RLock()
	defer d.layout.RUnlock()
	if i < 0 || i >= len(d.sizes) {
		return engine.Size{W: 612, H: 792}
	}
	return d.sizes[i]
}

// matrix maps the space of a page to its pixels at a zoom, turned clockwise
// by so many quarters around the page.
func matrix(p page, size engine.Size, zoom float64, turn int) raster.Matrix {
	m := raster.Concat(p.Matrix(72), raster.Scale(float32(zoom), float32(zoom)))
	w, h := float32(size.W*zoom), float32(size.H*zoom)
	switch turn & 3 {
	case 1:
		m = raster.Concat(m, raster.Matrix{A: 0, B: 1, C: -1, D: 0, E: h, F: 0})
	case 2:
		m = raster.Concat(m, raster.Matrix{A: -1, B: 0, C: 0, D: -1, E: w, F: h})
	case 3:
		m = raster.Concat(m, raster.Matrix{A: 0, B: -1, C: 1, D: 0, E: 0, F: w})
	}
	return m
}

// samples are the bitmaps a tile is drawn in before it is copied to the
// tile in the byte order of Windows; they are used again and again.
var samples sync.Pool

func (d *document) Render(i int, zoom float64, turn int, t *engine.Tile) error {
	if t.W <= 0 || t.H <= 0 || t.W*t.H > PixelLimit || len(t.Pix) < (t.H-1)*t.Stride+t.W*4 {
		return errors.New("the tile has no room")
	}
	d.layout.RLock()
	defer d.layout.RUnlock()
	if d.closed {
		return errClosed
	}
	if i < 0 || i >= len(d.sizes) || zoom <= 0 || math.IsInf(zoom, 0) || math.IsNaN(zoom) {
		return errors.New("there is no such page")
	}
	size := d.sizes[i]

	n := t.W * t.H * 3
	buf, _ := samples.Get().([]byte)
	if cap(buf) < n {
		buf = make([]byte, n)
	}
	buf = buf[:n]
	defer samples.Put(buf)
	px := &raster.Pixmap{W: t.W, H: t.H, N: 3, Stride: t.W * 3, X: t.X, Y: t.Y, Samples: buf, Model: gfx.DeviceRGB.Model()}
	px.ClearWhite()

	var err error
	turned := size
	if turn&1 == 1 {
		turned.W, turned.H = size.H, size.W
	}
	whole := t.X <= 0 && t.Y <= 0 && float64(t.X+t.W) >= turned.W*zoom && float64(t.Y+t.H) >= turned.H*zoom
	if whole {
		// A thumbnail or a page that fits in one tile: the list would be
		// used once, so the page is drawn as it is read.
		var p page
		if p, err = d.page(i); err == nil {
			err = d.run(p, d.device(px), matrix(p, size, zoom, turn))
		}
	} else {
		var l *gfx.ListDevice
		if l, err = d.list(i, size, zoom, turn); l != nil {
			dev := d.device(px)
			l.ReplayClip(dev, dev.Clip())
			dev.Close()
		}
	}
	toBGRA(t, buf)
	return err
}

func (d *document) device(px *raster.Pixmap) *gfx.DrawDevice {
	if d.pdf != nil {
		return pdf.NewDrawDevice(d.pdf, px)
	}
	return gfx.NewDrawDevice(px)
}

// run draws a page into a device, with or without its annotations.
func (d *document) run(p page, dev gfx.Device, m raster.Matrix) error {
	defer dev.Close()
	d.mu.Lock()
	annots := d.annots
	d.mu.Unlock()
	if pp, ok := p.(pdfPage); ok && !annots {
		pp.RunContents(dev, m)
		return nil
	}
	return p.Run(dev, m)
}

// list returns the recording of a page, making it when it is not there. Two
// tiles of one page that are asked for at the same time share one recording.
func (d *document) list(i int, size engine.Size, zoom float64, turn int) (*gfx.ListDevice, error) {
	key := listKey{i, zoom, turn & 3}
	d.mu.Lock()
	l := d.lists[key]
	if l == nil {
		l = &list{}
		d.lists[key] = l
		for len(d.lists) > maxLists {
			var oldest listKey
			var used int64 = math.MaxInt64
			for k, v := range d.lists {
				if k != key && v.used < used {
					oldest, used = k, v.used
				}
			}
			delete(d.lists, oldest)
		}
	}
	d.tick++
	l.used = d.tick
	d.mu.Unlock()

	l.once.Do(func() {
		p, err := d.page(i)
		if err != nil {
			l.err = err
			return
		}
		dev := gfx.NewListDevice()
		l.err = d.run(p, dev, matrix(p, size, zoom, turn))
		l.dev = dev
	})
	return l.dev, l.err
}

// forget drops the recordings, after something changed what a page draws.
func (d *document) forget() {
	d.mu.Lock()
	d.lists = map[listKey]*list{}
	d.mu.Unlock()
}

// toBGRA copies red, green and blue samples to a tile, in the order of a
// Windows bitmap.
func toBGRA(t *engine.Tile, rgb []byte) {
	for y := 0; y < t.H; y++ {
		src := rgb[y*t.W*3 : (y+1)*t.W*3]
		dst := t.Pix[y*t.Stride : y*t.Stride+t.W*4]
		for x := 0; x < t.W; x++ {
			dst[x*4+0] = src[x*3+2]
			dst[x*4+1] = src[x*3+1]
			dst[x*4+2] = src[x*3+0]
			dst[x*4+3] = 0xFF
		}
	}
}

func (d *document) Reflow(w, h, fontSize float64) bool {
	if d.book == nil || w < 72 || h < 72 {
		return false
	}
	d.layout.Lock()
	defer d.layout.Unlock()
	// A book is laid out in CSS pixels, 96 to the inch.
	const px = 96.0 / 72
	opts := &html.LayoutOptions{
		Width: float32(w * px), Height: float32(h * px),
		Margin:   float32(min(w, h) * px * 0.07),
		FontSize: float32(fontSize * px),
	}
	if _, err := d.book.Layout(opts); err != nil {
		return false
	}
	d.forget()
	d.measure()
	return true
}

func (d *document) Layers() []engine.Layer {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]engine.Layer, len(d.layers))
	for i, l := range d.layers {
		out[i] = engine.Layer{Name: l.Name, On: l.On}
	}
	return out
}

func (d *document) SetLayers(layers []engine.Layer) {
	if d.pdf == nil {
		return
	}
	d.mu.Lock()
	for i := range d.layers {
		if i < len(layers) {
			d.layers[i].On = layers[i].On
		}
	}
	d.pdf.SetLayers(d.layers)
	d.mu.Unlock()
	d.forget()
}

func (d *document) SetAnnotations(show bool) {
	d.mu.Lock()
	changed := d.annots != show
	d.annots = show
	d.mu.Unlock()
	if changed {
		d.forget()
	}
}

func (d *document) Errors() []error {
	if d.pdf != nil {
		return d.pdf.Err()
	}
	return nil
}

// Close waits for the pages that are being drawn. What is asked of the
// document after it fails without harm, because the goroutines that draw
// and search may not have heard of it yet.
func (d *document) Close() error {
	d.layout.Lock()
	defer d.layout.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	d.forget()
	return d.doc.Close()
}

var errClosed = errors.New("the document is closed")

// pdfDoc and bookDoc are doc.Document over a document that is already open,
// so that the pages keep the methods of their own kind.
type pdfDoc struct{ d *pdf.Document }

type pdfPage struct{ *pdf.Page }

func (p pdfPage) Links() []doc.Link { return nil } // read from the *pdf.Page, see Links

func (d pdfDoc) Kind() doc.Kind         { return doc.KindPDF }
func (d pdfDoc) Underlying() any        { return d.d }
func (d pdfDoc) NumPages() int          { return d.d.NumPages() }
func (d pdfDoc) Metadata() doc.Metadata { return doc.Metadata{} }
func (d pdfDoc) Outline() []doc.Outline { return nil }
func (d pdfDoc) Close() error           { return d.d.Close() }
func (d pdfDoc) Page(i int) (doc.Page, error) {
	p, err := d.d.Page(i)
	if err != nil {
		return nil, err
	}
	return pdfPage{p}, nil
}

type bookDoc struct{ d *html.Document }

type bookPage struct {
	*html.Page
	doc *html.Document
}

func (p bookPage) Links() []doc.Link {
	src := p.Page.Links()
	out := make([]doc.Link, len(src))
	for i, l := range src {
		out[i] = doc.Link{Rect: l.Rect, URI: l.URI, Page: -1}
		if l.URI == "" && l.Path != "" {
			out[i].Page = p.doc.PageOf(l.Path, l.Fragment)
		}
	}
	return out
}

func (d bookDoc) Kind() doc.Kind         { return doc.KindBook }
func (d bookDoc) Underlying() any        { return d.d }
func (d bookDoc) NumPages() int          { return d.d.NumPages() }
func (d bookDoc) Metadata() doc.Metadata { return doc.Metadata{} }
func (d bookDoc) Close() error           { return d.d.Close() }
func (d bookDoc) Outline() []doc.Outline {
	var conv func(src []html.Outline) []doc.Outline
	conv = func(src []html.Outline) []doc.Outline {
		out := make([]doc.Outline, len(src))
		for i, o := range src {
			out[i] = doc.Outline{Title: o.Title, Page: d.d.PageOf(o.Path, o.Fragment), Children: conv(o.Children)}
		}
		return out
	}
	return conv(d.d.Outline())
}
func (d bookDoc) Page(i int) (doc.Page, error) {
	p, err := d.d.Page(i)
	if err != nil {
		return nil, err
	}
	return bookPage{p, d.d}, nil
}
