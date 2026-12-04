package pictures

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"testing"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"

	"github.com/mevdschee/pdf4win/internal/engine"
)

var (
	red   = color.RGBA{0xFF, 0, 0, 0xFF}
	green = color.RGBA{0, 0xC0, 0, 0xFF}
	blue  = color.RGBA{0, 0, 0xFF, 0xFF}
	black = color.RGBA{0, 0, 0, 0xFF}
)

// quarters is a picture of w by h with a colour in each corner: red top
// left, green top right, blue bottom left and black bottom right.
func quarters(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := red
			switch {
			case x >= w/2 && y < h/2:
				c = green
			case x < w/2 && y >= h/2:
				c = blue
			case x >= w/2:
				c = black
			}
			m.SetRGBA(x, y, c)
		}
	}
	return m
}

func encode(t *testing.T, kind string, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	var err error
	switch kind {
	case "png":
		err = png.Encode(&b, m)
	case "jpeg":
		err = jpeg.Encode(&b, m, &jpeg.Options{Quality: 95})
	case "gif":
		err = gif.Encode(&b, m, nil)
	case "bmp":
		err = bmp.Encode(&b, m)
	case "tiff":
		err = tiff.Encode(&b, m, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// zoomOne draws a pixel of the picture on a pixel of the tile.
const zoomOne = 96.0 / 72.0

// render draws all of page i at one pixel for a pixel.
func render(t *testing.T, d engine.Document, i, turn int) (w, h int, at func(x, y int) color.RGBA) {
	t.Helper()
	size := d.PageSize(i)
	w, h = int(size.W*zoomOne+0.5), int(size.H*zoomOne+0.5)
	if turn&1 == 1 {
		w, h = h, w
	}
	tile := &engine.Tile{W: w, H: h, Stride: w * 4, Pix: make([]byte, w*h*4)}
	if err := d.Render(i, zoomOne, turn, tile); err != nil {
		t.Fatal(err)
	}
	return w, h, func(x, y int) color.RGBA {
		p := tile.Pix[y*tile.Stride+x*4:]
		return color.RGBA{p[2], p[1], p[0], 0xFF}
	}
}

// near allows for what JPEG and a palette do to a colour.
func near(a, b color.RGBA) bool {
	d := func(x, y uint8) int { return max(int(x)-int(y), int(y)-int(x)) }
	return d(a.R, b.R) < 40 && d(a.G, b.G) < 40 && d(a.B, b.B) < 40
}

// corners checks the colours in the four corners of a drawn page, in the
// order top left, top right, bottom left, bottom right.
func corners(t *testing.T, name string, w, h int, at func(x, y int) color.RGBA, want [4]color.RGBA) {
	t.Helper()
	got := [4]color.RGBA{at(2, 2), at(w-3, 2), at(2, h-3), at(w-3, h-3)}
	for i := range want {
		if !near(got[i], want[i]) {
			t.Errorf("%s: corner %d is %v, want %v", name, i, got[i], want[i])
		}
	}
}

func TestPictureFormats(t *testing.T) {
	for _, kind := range []string{"png", "jpeg", "gif", "bmp", "tiff"} {
		d, err := engine.Load(encode(t, kind, quarters(40, 20)), "picture."+kind, "")
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if d.Kind() != engine.KindImage || d.NumPages() != 1 {
			t.Fatalf("%s: kind %v with %d pages", kind, d.Kind(), d.NumPages())
		}
		if s := d.PageSize(0); s.W != 30 || s.H != 15 {
			t.Errorf("%s: the page is %v by %v points, want 30 by 15", kind, s.W, s.H)
		}
		w, h, at := render(t, d, 0, 0)
		if w != 40 || h != 20 {
			t.Fatalf("%s: drawn as %d by %d", kind, w, h)
		}
		corners(t, kind, w, h, at, [4]color.RGBA{red, green, blue, black})
		d.Close()
	}
}

func TestFilesMadeElsewhere(t *testing.T) {
	// A WebP and a JPEG 2000 file made with ImageMagick: red on the left,
	// blue on the right.
	for _, name := range []string{"redblue.webp", "redblue.jp2"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		d, err := engine.Load(data, name, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		w, h, at := render(t, d, 0, 0)
		if w != 16 || h != 8 {
			t.Fatalf("%s: drawn as %d by %d", name, w, h)
		}
		corners(t, name, w, h, at, [4]color.RGBA{red, blue, red, blue})
		d.Close()
	}
}

func TestTurn(t *testing.T) {
	d, err := engine.Load(encode(t, "png", quarters(40, 20)), "picture.png", "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	want := map[int][4]color.RGBA{
		1: {blue, red, black, green},
		2: {black, blue, green, red},
		3: {green, black, red, blue},
	}
	for turn, colours := range want {
		w, h, at := render(t, d, 0, turn)
		if turn&1 == 1 && (w != 20 || h != 40) {
			t.Errorf("turn %d: drawn as %d by %d", turn, w, h)
		}
		corners(t, "turned", w, h, at, colours)
	}
}

// exif is the part of a JPEG file that holds the orientation.
func exif(order binary.ByteOrder, orient uint16) []byte {
	t := make([]byte, 8+2+12+4)
	if order == binary.LittleEndian {
		copy(t, "II*\x00")
	} else {
		copy(t, "MM\x00*")
	}
	order.PutUint32(t[4:], 8)
	order.PutUint16(t[8:], 1)
	order.PutUint16(t[10:], 0x0112)
	order.PutUint16(t[12:], 3)
	order.PutUint32(t[14:], 1)
	order.PutUint16(t[18:], orient)
	seg := append([]byte("Exif\x00\x00"), t...)
	out := []byte{0xFF, 0xE1, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)}
	return append(out, seg...)
}

// withExif puts the orientation in a JPEG file, after the marker it starts
// with.
func withExif(file []byte, order binary.ByteOrder, orient uint16) []byte {
	out := append([]byte{}, file[:2]...)
	out = append(out, exif(order, orient)...)
	return append(out, file[2:]...)
}

func TestOrientation(t *testing.T) {
	file := encode(t, "jpeg", quarters(48, 32))
	if o := orientation(file); o != 1 {
		t.Errorf("a file without EXIF has orientation %d", o)
	}
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		for o := uint16(1); o <= 8; o++ {
			if got := orientation(withExif(file, order, o)); got != int(o) {
				t.Errorf("%v: orientation %d is read as %d", order, o, got)
			}
		}
	}
	want := map[uint16][4]color.RGBA{
		1: {red, green, blue, black},
		2: {green, red, black, blue},
		3: {black, blue, green, red},
		4: {blue, black, red, green},
		5: {red, blue, green, black},
		6: {blue, red, black, green},
		7: {black, green, blue, red},
		8: {green, black, red, blue},
	}
	for o, colours := range want {
		d, err := engine.Load(withExif(file, binary.BigEndian, o), "photo.jpg", "")
		if err != nil {
			t.Fatal(err)
		}
		w, h, at := render(t, d, 0, 0)
		if side := o >= 5; side != (w == 32 && h == 48) || !side != (w == 48 && h == 32) {
			t.Errorf("orientation %d: drawn as %d by %d", o, w, h)
		}
		corners(t, "orientation", w, h, at, colours)
		d.Close()
	}
}

func TestPartOfAPage(t *testing.T) {
	d, err := engine.Load(encode(t, "png", quarters(64, 64)), "picture.png", "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	// Twice the size, and only the bottom right quarter of it.
	tile := &engine.Tile{X: 64, Y: 64, W: 64, H: 64, Stride: 64 * 4, Pix: make([]byte, 64*64*4)}
	if err := d.Render(0, 2*zoomOne, 0, tile); err != nil {
		t.Fatal(err)
	}
	for _, at := range [][2]int{{5, 5}, {32, 32}, {60, 60}} {
		p := tile.Pix[at[1]*tile.Stride+at[0]*4:]
		if got := (color.RGBA{p[2], p[1], p[0], 0xFF}); !near(got, black) {
			t.Errorf("pixel %v is %v, want black", at, got)
		}
	}
	if err := d.Render(0, zoomOne, 0, &engine.Tile{W: 4, H: 4, Stride: 16, Pix: make([]byte, 8)}); err == nil {
		t.Error("a tile without room is drawn")
	}
	if err := d.Render(3, zoomOne, 0, tile); err == nil {
		t.Error("a page that is not there is drawn")
	}
}

// plain is a small picture of one colour.
func plain(t *testing.T, c color.RGBA) []byte {
	m := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := 0; i < len(m.Pix); i += 4 {
		m.Pix[i], m.Pix[i+1], m.Pix[i+2], m.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return encode(t, "png", m)
}

func TestComicBookZip(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	add := func(name string, data []byte) {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(data)
	}
	add("book/page10.png", plain(t, black))
	add("book/page2.png", plain(t, green))
	add("book/Page1.png", plain(t, red))
	add("book/page3.png", []byte("\x89PNG\r\n\x1a\nthis is not a picture"))
	add("__MACOSX/book/._page1.png", plain(t, blue))
	add("book/.hidden.png", plain(t, blue))
	add("book/readme.txt", []byte("Three pages."))
	z.Close()

	d, err := engine.Load(b.Bytes(), "book.cbz", "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Kind() != engine.KindImage || d.NumPages() != 3 {
		t.Fatalf("kind %v with %d pages, want 3 pictures", d.Kind(), d.NumPages())
	}
	for i, want := range []color.RGBA{red, green, black} {
		_, _, at := render(t, d, i, 0)
		if got := at(4, 4); !near(got, want) {
			t.Errorf("page %d is %v, want %v", i+1, got, want)
		}
	}
	if len(d.Errors()) != 1 {
		t.Errorf("the errors are %v, want one for the broken page", d.Errors())
	}
	// More pages than are kept in memory, read from several goroutines.
	done := make(chan bool)
	for g := 0; g < 4; g++ {
		go func() {
			for i := 0; i < 30; i++ {
				tile := &engine.Tile{W: 8, H: 8, Stride: 32, Pix: make([]byte, 256)}
				d.Render(i%3, zoomOne, 0, tile)
			}
			done <- true
		}()
	}
	for g := 0; g < 4; g++ {
		<-done
	}
}

func TestComicBookTar(t *testing.T) {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	add := func(name string, data []byte) {
		w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Format: tar.FormatUSTAR})
		w.Write(data)
	}
	add("2.png", plain(t, green))
	add("notes.txt", []byte("Two pages."))
	add("1.png", plain(t, red))
	w.Close()

	d, err := engine.Load(b.Bytes(), "book.cbt", "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.NumPages() != 2 {
		t.Fatalf("%d pages, want 2", d.NumPages())
	}
	for i, want := range []color.RGBA{red, green} {
		_, _, at := render(t, d, i, 0)
		if got := at(4, 4); !near(got, want) {
			t.Errorf("page %d is %v, want %v", i+1, got, want)
		}
	}
}

func TestNotForThisAdapter(t *testing.T) {
	// An EPUB is a ZIP archive too, and it has pictures in it.
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create("mimetype")
	w.Write([]byte("application/epub+zip"))
	w, _ = z.Create("cover.png")
	w.Write(plain(t, red))
	z.Close()
	for name, data := range map[string][]byte{
		"book.epub":  b.Bytes(),
		"notes.txt":  []byte("Just some text."),
		"file.pdf":   []byte("%PDF-1.7\n"),
		"empty.zip":  []byte("PK\x05\x06" + string(make([]byte, 18))),
		"nothing.gz": {},
	} {
		if _, err := open(data, name, ""); !errors.Is(err, engine.ErrUnsupported) {
			t.Errorf("%s: the error is %v, want that it is not supported", name, err)
		}
	}
}

func TestTooLarge(t *testing.T) {
	// A PNG file of a few bytes that says it is 100000 by 100000 pixels.
	head := make([]byte, 13)
	binary.BigEndian.PutUint32(head[0:], 100000)
	binary.BigEndian.PutUint32(head[4:], 100000)
	head[8], head[9] = 8, 6
	chunk := append([]byte("IHDR"), head...)
	file := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0d")
	file = append(file, chunk...)
	file = binary.BigEndian.AppendUint32(file, crc32.ChecksumIEEE(chunk))
	if _, err := open(file, "huge.png", ""); err == nil || errors.Is(err, engine.ErrUnsupported) {
		t.Errorf("the error is %v, want that the picture is too large", err)
	}
}

func TestNatural(t *testing.T) {
	order := []string{"1.png", "2.png", "02b.png", "10.png", "a/1.png", "a/2.png", "a/11.png", "B/1.png", "page9.jpg", "page10.jpg", "page10a.jpg"}
	for i := range order {
		for j := range order {
			if got := natural(order[i], order[j]); got != (i < j) {
				t.Errorf("natural(%q, %q) is %v", order[i], order[j], got)
			}
		}
	}
}
