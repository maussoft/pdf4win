// Package pictures puts picture files and comic books behind
// engine.Document: every picture is a page. A picture file (PNG, JPEG, GIF,
// BMP, TIFF, WebP or JPEG 2000) is a document of one page, a comic book is a
// ZIP or TAR archive of pictures (.cbz, .cbt) with a page for each of them, in
// the order of their names.
//
// The decoders are those of Go and of golang.org/x/image (BSD-3-Clause) and
// github.com/go-images/jpeg2000 (Apache-2.0). Of a GIF that moves and of a
// TIFF with more pages only the first picture is shown.
package pictures

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"io"
	"math"
	"path"
	"sort"
	"strings"
	"sync"

	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	_ "github.com/go-images/jpeg2000"
	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"github.com/mevdschee/pdf4win/internal/engine"
)

func init() { engine.Register(open) }

// PixelLimit is the largest picture that is decoded, in pixels. A picture
// takes four bytes for each of them, so this is what stops a small file that
// says it is a million by a million.
const PixelLimit = 1 << 27

// pointsPerPixel makes a pixel of a picture a pixel of the screen at 100%:
// Windows counts 96 pixels to the inch and a page 72 points.
const pointsPerPixel = 72.0 / 96.0

// maxDecoded is how many decoded pictures are kept. A window shows one or two
// pages of a comic book at a time.
const maxDecoded = 3

// headSize is how much of a picture in an archive is read to find its size.
const headSize = 256 << 10

var errClosed = errors.New("the document is closed")

// picture is one page: where its bytes are and what its header says.
type picture struct {
	name   string
	read   func() ([]byte, error)
	w, h   int // as stored
	orient int // the EXIF orientation, 1 to 8
}

// size is the size of the picture as it is shown, in pixels: orientations 5
// to 8 lie on their side.
func (p *picture) size() (w, h int) {
	if p.orient >= 5 {
		return p.h, p.w
	}
	return p.w, p.h
}

// decoded is a picture that is in memory.
type decoded struct {
	once sync.Once
	img  image.Image
	err  error
	used int64
}

type document struct {
	pages []picture
	errs  []error

	mu     sync.Mutex
	closed bool
	cache  map[int]*decoded
	tick   int64
}

func open(data []byte, name, password string) (engine.Document, error) {
	d := &document{cache: map[int]*decoded{}}
	switch {
	case isPicture(data):
		p := picture{name: name, read: func() ([]byte, error) { return data, nil }}
		if err := p.measure(data); err != nil {
			return nil, err
		}
		d.pages = []picture{p}
	case len(data) >= 4 && string(data[:4]) == "PK\x03\x04":
		if err := d.openZip(data); err != nil {
			return nil, err
		}
	case isTar(data):
		d.openTar(data)
	default:
		return nil, engine.ErrUnsupported
	}
	if len(d.pages) == 0 {
		return nil, engine.ErrUnsupported
	}
	return d, nil
}

// isPicture reports whether the bytes start as one of the picture formats.
func isPicture(data []byte) bool {
	_, _, err := image.DecodeConfig(bytes.NewReader(data[:min(len(data), 4096)]))
	return !errors.Is(err, image.ErrFormat)
}

// isTar reports whether the bytes are a TAR archive, by the magic word of its
// first header.
func isTar(data []byte) bool {
	return len(data) >= 512 && string(data[257:262]) == "ustar"
}

// pictureName reports whether a name in an archive is that of a picture. The
// files that macOS adds for its own use are not.
func pictureName(name string) bool {
	base := path.Base(name)
	if strings.HasPrefix(base, ".") || strings.HasPrefix(name, "__MACOSX/") {
		return false
	}
	switch strings.ToLower(path.Ext(base)) {
	case ".png", ".jpg", ".jpeg", ".jfif", ".gif", ".bmp", ".tif", ".tiff", ".webp", ".jp2", ".j2k":
		return true
	}
	return false
}

// openZip reads the pictures of a ZIP archive. An archive that is a book or
// an office document is left to the adapter that reads those.
func (d *document) openZip(data []byte) error {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return engine.ErrUnsupported
	}
	var files []*zip.File
	for _, f := range z.File {
		switch f.Name {
		case "mimetype", "META-INF/container.xml", "[Content_Types].xml":
			return engine.ErrUnsupported
		}
		if !f.FileInfo().IsDir() && pictureName(f.Name) {
			files = append(files, f)
		}
	}
	sort.SliceStable(files, func(i, j int) bool { return natural(files[i].Name, files[j].Name) })
	for _, f := range files {
		p := picture{name: f.Name, read: func() ([]byte, error) { return readZip(f, int64(f.UncompressedSize64)) }}
		head, err := readZip(f, headSize)
		if err == nil {
			err = p.measure(head)
		}
		if err != nil && f.UncompressedSize64 > headSize {
			// The size is past the part that was read: read all of it.
			if head, err = p.read(); err == nil {
				err = p.measure(head)
			}
		}
		d.add(p, err)
	}
	return nil
}

// readZip reads at most limit bytes of a file in a ZIP archive.
func readZip(f *zip.File, limit int64) ([]byte, error) {
	if f.UncompressedSize64 > engine.MaxFileSize {
		return nil, errors.New("the picture is too large")
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, limit))
	if err != nil && len(b) == 0 {
		return nil, err
	}
	return b, nil
}

// openTar reads the pictures of a TAR archive. The archive is in memory, so
// a page is a part of it and nothing is copied.
func (d *document) openTar(data []byte) {
	src := bytes.NewReader(data)
	t := tar.NewReader(src)
	var pages []picture
	for {
		h, err := t.Next()
		if err != nil {
			break
		}
		start := int64(len(data)) - int64(src.Len())
		if h.Typeflag != tar.TypeReg || !pictureName(h.Name) || h.Size <= 0 || start+h.Size > int64(len(data)) {
			continue
		}
		part := data[start : start+h.Size]
		pages = append(pages, picture{name: h.Name, read: func() ([]byte, error) { return part, nil }})
	}
	sort.SliceStable(pages, func(i, j int) bool { return natural(pages[i].name, pages[j].name) })
	for _, p := range pages {
		b, _ := p.read()
		d.add(p, p.measure(b))
	}
}

// add takes a page that could be measured and notes one that could not.
func (d *document) add(p picture, err error) {
	if err != nil {
		d.errs = append(d.errs, fmt.Errorf("%s: %w", p.name, err))
		return
	}
	d.pages = append(d.pages, p)
}

// measure reads the size and the orientation from the start of a picture.
func (p *picture) measure(head []byte) error {
	c, _, err := image.DecodeConfig(bytes.NewReader(head))
	if err != nil {
		return err
	}
	if c.Width <= 0 || c.Height <= 0 {
		return errors.New("the picture is empty")
	}
	if c.Width > PixelLimit/c.Height {
		return errors.New("the picture is too large")
	}
	p.w, p.h, p.orient = c.Width, c.Height, orientation(head)
	return nil
}

// natural orders names as people do: "page2" comes before "page10". Letters
// compare without their case.
func natural(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	for a != "" && b != "" {
		if isDigit(a[0]) && isDigit(b[0]) {
			i, j := digits(a), digits(b)
			x, y := strings.TrimLeft(a[:i], "0"), strings.TrimLeft(b[:j], "0")
			if len(x) != len(y) {
				return len(x) < len(y)
			}
			if x != y {
				return x < y
			}
			a, b = a[i:], b[j:]
			continue
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		a, b = a[1:], b[1:]
	}
	return len(a) < len(b)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// digits is the length of the number that s starts with.
func digits(s string) int {
	i := 0
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return i
}

// orientation reads the EXIF orientation of a JPEG file: how a camera that
// was held on its side asks for the picture to be turned. It is 1, as stored,
// for a file that does not say.
func orientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	for i := 2; i+4 <= len(b) && b[i] == 0xFF; {
		marker, n := b[i+1], int(b[i+2])<<8|int(b[i+3])
		if marker == 0xDA || n < 2 || i+2+n > len(b) { // the picture itself starts
			break
		}
		if seg := b[i+4 : i+2+n]; marker == 0xE1 && len(seg) > 6 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

// tiffOrientation finds tag 0x0112 in the first directory of the TIFF
// structure that EXIF is.
func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var u16 func([]byte) int
	var u32 func([]byte) int
	switch string(t[:2]) {
	case "II":
		u16 = func(b []byte) int { return int(b[0]) | int(b[1])<<8 }
		u32 = func(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 | int(b[3])<<24 }
	case "MM":
		u16 = func(b []byte) int { return int(b[0])<<8 | int(b[1]) }
		u32 = func(b []byte) int { return int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3]) }
	default:
		return 1
	}
	at := u32(t[4:8])
	if at < 8 || at+2 > len(t) {
		return 1
	}
	n := u16(t[at:])
	for i := 0; i < n; i++ {
		e := at + 2 + i*12
		if e+12 > len(t) {
			break
		}
		if u16(t[e:]) == 0x0112 {
			if o := u16(t[e+8:]); o >= 1 && o <= 8 {
				return o
			}
			break
		}
	}
	return 1
}

// picture decodes page i, or takes it from the pictures that are kept.
func (d *document) picture(i int) (image.Image, error) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, errClosed
	}
	d.tick++
	e := d.cache[i]
	if e == nil {
		e = &decoded{}
		d.cache[i] = e
		for len(d.cache) > maxDecoded {
			oldest := -1
			for k, v := range d.cache {
				if k != i && (oldest < 0 || v.used < d.cache[oldest].used) {
					oldest = k
				}
			}
			delete(d.cache, oldest)
		}
	}
	e.used = d.tick
	d.mu.Unlock()

	e.once.Do(func() {
		b, err := d.pages[i].read()
		if err != nil {
			e.err = err
			return
		}
		img, _, err := image.Decode(bytes.NewReader(b))
		if err != nil {
			e.err = err
			return
		}
		e.img = fast(img)
	})
	return e.img, e.err
}

// fast returns the picture in a form that is scaled quickly: the scaler has
// a short path for the common kinds of picture and reads the others pixel by
// pixel through an interface.
func fast(img image.Image) image.Image {
	switch img.(type) {
	case *image.RGBA, *image.NRGBA, *image.YCbCr, *image.Gray:
		return img
	}
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	return out
}

func (d *document) Kind() engine.Kind { return engine.KindImage }
func (d *document) NumPages() int     { return len(d.pages) }

func (d *document) PageSize(i int) engine.Size {
	if i < 0 || i >= len(d.pages) {
		return engine.Size{}
	}
	w, h := d.pages[i].size()
	return engine.Size{W: float64(w) * pointsPerPixel, H: float64(h) * pointsPerPixel}
}

// Render draws a part of page i into t.
func (d *document) Render(i int, zoom float64, turn int, t *engine.Tile) error {
	if t.W <= 0 || t.H <= 0 || t.W > PixelLimit/t.H || len(t.Pix) < (t.H-1)*t.Stride+t.W*4 {
		return errors.New("the tile has no room")
	}
	if i < 0 || i >= len(d.pages) || zoom <= 0 || math.IsInf(zoom, 0) || math.IsNaN(zoom) {
		return errors.New("there is no such page")
	}
	out := image.NewRGBA(image.Rect(0, 0, t.W, t.H))
	for k := range out.Pix {
		out.Pix[k] = 0xFF // white, which is what shows through a picture with holes
	}
	img, err := d.picture(i)
	if err == nil {
		m := place(&d.pages[i], img.Bounds().Min, zoom*pointsPerPixel, turn, t.X, t.Y)
		xdraw.BiLinear.Transform(out, m, img, img.Bounds(), xdraw.Over, nil)
	}
	for y := 0; y < t.H; y++ {
		src := out.Pix[y*out.Stride : y*out.Stride+t.W*4]
		dst := t.Pix[y*t.Stride : y*t.Stride+t.W*4]
		for x := 0; x < len(src); x += 4 {
			dst[x], dst[x+1], dst[x+2], dst[x+3] = src[x+2], src[x+1], src[x], 0xFF
		}
	}
	return err
}

// then returns the mapping that is first followed by next.
func then(first, next f64.Aff3) f64.Aff3 {
	return f64.Aff3{
		next[0]*first[0] + next[1]*first[3], next[0]*first[1] + next[1]*first[4], next[0]*first[2] + next[1]*first[5] + next[2],
		next[3]*first[0] + next[4]*first[3], next[3]*first[1] + next[4]*first[4], next[3]*first[2] + next[4]*first[5] + next[5],
	}
}

// place is where the pixels of a picture go in a tile: the picture is moved
// to the origin, turned as its orientation asks, turned clockwise by turn
// quarters, scaled and moved by the place of the tile on the page.
func place(p *picture, origin image.Point, scale float64, turn, x, y int) f64.Aff3 {
	w, h := float64(p.w), float64(p.h)
	m := f64.Aff3{1, 0, -float64(origin.X), 0, 1, -float64(origin.Y)}
	switch p.orient {
	case 2: // mirrored
		m = then(m, f64.Aff3{-1, 0, w, 0, 1, 0})
	case 3: // upside down
		m = then(m, f64.Aff3{-1, 0, w, 0, -1, h})
	case 4: // flipped
		m = then(m, f64.Aff3{1, 0, 0, 0, -1, h})
	case 5: // mirrored along the diagonal
		m = then(m, f64.Aff3{0, 1, 0, 1, 0, 0})
	case 6: // a quarter to the right
		m = then(m, f64.Aff3{0, -1, h, 1, 0, 0})
	case 7: // mirrored along the other diagonal
		m = then(m, f64.Aff3{0, -1, h, -1, 0, w})
	case 8: // a quarter to the left
		m = then(m, f64.Aff3{0, 1, 0, -1, 0, w})
	}
	sw, sh := p.size()
	w, h = float64(sw), float64(sh)
	switch turn & 3 {
	case 1:
		m = then(m, f64.Aff3{0, -1, h, 1, 0, 0})
	case 2:
		m = then(m, f64.Aff3{-1, 0, w, 0, -1, h})
	case 3:
		m = then(m, f64.Aff3{0, 1, 0, -1, 0, w})
	}
	return then(m, f64.Aff3{scale, 0, -float64(x), 0, scale, -float64(y)})
}

func (d *document) Text(i int) (*engine.Text, error) { return &engine.Text{}, nil }
func (d *document) Links(i int) []engine.Link        { return nil }
func (d *document) Outline() []engine.Outline        { return nil }
func (d *document) Labels() []string                 { return nil }
func (d *document) Meta() engine.Meta                { return engine.Meta{} }
func (d *document) Layers() []engine.Layer           { return nil }
func (d *document) SetLayers(layers []engine.Layer)  {}
func (d *document) SetAnnotations(show bool)         {}
func (d *document) Annots(i int) []engine.Annot      { return nil }
func (d *document) Fields() []engine.Field           { return nil }
func (d *document) Signatures() []engine.Signature   { return nil }
func (d *document) Errors() []error                  { return d.errs }

func (d *document) NamedDest(name string) (int, engine.Point, bool) {
	return 0, engine.Point{}, false
}

func (d *document) Reflow(w, h, fontSize float64) bool { return false }

func (d *document) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	d.cache = map[int]*decoded{}
	return nil
}
