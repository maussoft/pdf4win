package pictures_test

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"slices"
	"testing"

	_ "github.com/mevdschee/pdf4win/internal/aspose"
	"github.com/mevdschee/pdf4win/internal/engine"
	_ "github.com/mevdschee/pdf4win/internal/folio"
	"github.com/mevdschee/pdf4win/internal/pictures"
)

// corners is a picture with red top left, green top right, blue bottom left
// and black bottom right.
func corners(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			m.Set(x, y, [...]color.RGBA{{255, 0, 0, 255}, {0, 192, 0, 255}, {0, 0, 255, 255}, {0, 0, 0, 255}}[x*2/w+y*2/h*2])
		}
	}
	return m
}

func jpg(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// exif puts an orientation and a secret in a JPEG file.
func exif(file []byte, orient uint16) []byte {
	b := []byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01")
	b = binary.BigEndian.AppendUint16(b, orient)
	b = append(b, "\x00\x00\x00\x00\x00\x00SECRET PLACE"...)
	head := binary.BigEndian.AppendUint16([]byte{0xFF, 0xD8, 0xFF, 0xE1}, uint16(len(b)+2))
	return slices.Concat(head, b, file[2:])
}

// look returns the page of a file with the letters of the colours in its
// corners, from the top left in the order of reading.
func look(t *testing.T, file []byte) (engine.Size, string) {
	t.Helper()
	out, err := pictures.PDF(file, pictures.A4)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte("SECRET")) {
		t.Error("the notes of the camera are in the file")
	}
	d, err := engine.Load(out, "a.pdf", "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Kind() != engine.KindPDF || d.NumPages() != 1 {
		t.Fatalf("it is a %v of %d pages", d.Kind(), d.NumPages())
	}
	s := d.PageSize(0)
	w, h := int(s.W), int(s.H)
	tile := engine.Tile{W: w, H: h, Stride: w * 4, Pix: make([]byte, w*h*4)}
	if err := d.Render(0, 1, 0, &tile); err != nil {
		t.Fatal(err)
	}
	p, err := pictures.ForPage(file, pictures.A4)
	if err != nil {
		t.Fatal(err)
	}
	at := func(fx, fy float64) [2]int {
		return [2]int{int(p.At.X0 + p.At.W()*fx), int(p.At.Y0 + p.At.H()*fy)}
	}
	name := ""
	for _, p := range [][2]int{at(.25, .25), at(.75, .25), at(.25, .75), at(.75, .75)} {
		px := tile.Pix[(p[1]*w+p[0])*4:]
		b, g, r := px[0] > 128, px[1] > 128, px[2] > 128
		switch {
		case r && g && b:
			name += "W"
		case r:
			name += "R"
		case g:
			name += "G"
		case b:
			name += "B"
		default:
			name += "K"
		}
	}
	return s, name
}

func TestPage(t *testing.T) {
	var p, see bytes.Buffer
	png.Encode(&p, corners(400, 200))
	m := image.NewNRGBA(image.Rect(0, 0, 40, 40)) // see-through, but for the top left
	for i := range 20 * 20 {
		m.Set(i%20, i/20, color.NRGBA{255, 0, 0, 255})
	}
	png.Encode(&see, m)
	plain := jpg(t, corners(400, 200))
	for _, c := range []struct {
		name string
		file []byte
		want string
		w, h float64
	}{
		{"png", p.Bytes(), "RGBK", 841.89, 595.28},
		{"see-through", see.Bytes(), "RWWW", 595.28, 841.89},
		{"jpeg", plain, "RGBK", 841.89, 595.28},
		{"a large one that lies", jpg(t, corners(3000, 1500)), "RGBK", 841.89, 595.28},
		{"a large one that stands", jpg(t, corners(1000, 3000)), "RGBK", 595.28, 841.89},
		{"with notes", exif(plain, 1), "RGBK", 841.89, 595.28},
		{"upside down", exif(plain, 3), "KBGR", 841.89, 595.28},
		{"turned to the right", exif(plain, 6), "BRKG", 595.28, 841.89},
		{"turned to the left", exif(plain, 8), "GKRB", 595.28, 841.89},
		{"a second one behind it", slices.Concat(plain, exif(plain, 1)), "RGBK", 841.89, 595.28},
	} {
		s, got := look(t, c.file)
		if got != c.want || math.Abs(s.W-c.w) > 0.1 || math.Abs(s.H-c.h) > 0.1 {
			t.Errorf("%s: %s on %v, want %s on %v by %v", c.name, got, s, c.want, c.w, c.h)
		}
	}
	for name, file := range map[string][]byte{"text": []byte("no picture"), "half": plain[:len(plain)/2], "empty": nil} {
		if _, err := pictures.PDF(file, pictures.A4); err == nil {
			t.Errorf("%s gives no error", name)
		}
	}
}

func TestSort(t *testing.T) {
	files := []string{"b/scan10.jpg", "a/scan2.jpg", "c/Scan1.jpg"}
	if pictures.Sort(files); !slices.Equal(files, []string{"c/Scan1.jpg", "a/scan2.jpg", "b/scan10.jpg"}) {
		t.Errorf("sorted: %q", files)
	}
}

func TestOnPaper(t *testing.T) {
	a5 := engine.Size{W: 419.53, H: 595.28}
	const m = 28.35 // 10 mm
	for _, c := range []struct {
		name  string
		w, h  int
		paper engine.Size
		page  engine.Size
		at    engine.Rect
	}{
		{"a scan of the sheet", 2480, 3508, pictures.A4, pictures.A4, engine.Rect{X1: 595.28, Y1: 841.89}},
		{"one that lies", 3508, 2480, pictures.A4, engine.Size{W: 841.89, H: 595.28}, engine.Rect{X1: 841.89, Y1: 595.28}},
		{"a photo", 3000, 4000, pictures.A4, pictures.A4, engine.Rect{X0: m, Y0: 62, X1: 595.28 - m, Y1: 779.9}},
		{"a photo on Letter", 3000, 4000, pictures.Letter, pictures.Letter, engine.Rect{X0: 30.3, Y0: m, X1: 581.7, Y1: 792 - m}},
		{"paper that lies", 3000, 4000, engine.Size{W: 841.89, H: 595.28}, pictures.A4, engine.Rect{X0: m, Y0: 62, X1: 595.28 - m, Y1: 779.9}},
		{"a small one", 100, 100, pictures.A4, pictures.A4, engine.Rect{X0: 260.14, Y0: 383.4, X1: 335.14, Y1: 458.4}},
		{"small paper", 2000, 2000, a5, a5, engine.Rect{X0: 20.98, Y0: 108.9, X1: 398.55, Y1: 486.4}},
		{"no paper", 2480, 3508, engine.Size{}, pictures.A4, engine.Rect{X1: 595.28, Y1: 841.89}},
	} {
		p, err := pictures.ForPage(jpg(t, image.NewGray(image.Rect(0, 0, c.w, c.h))), c.paper)
		if err != nil {
			t.Fatal(err)
		}
		far := max(math.Abs(p.At.X0-c.at.X0), math.Abs(p.At.Y0-c.at.Y0), math.Abs(p.At.X1-c.at.X1), math.Abs(p.At.Y1-c.at.Y1))
		if p.Page != c.page || far > 0.5 {
			t.Errorf("%s: at %v on %v, want %v on %v", c.name, p.At, p.Page, c.at, c.page)
		}
	}
}
