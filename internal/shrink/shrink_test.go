package shrink

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand"
	"strings"
	"testing"

	_ "github.com/mevdschee/pdf4win/internal/aspose"
	"github.com/mevdschee/pdf4win/internal/engine"
	_ "github.com/mevdschee/pdf4win/internal/folio"
	"github.com/mevdschee/pdf4win/internal/testpdf"
)

func never() bool { return false }

// photo is a picture with soft colours and some noise.
func photo(w, h int) *image.RGBA {
	r := rand.New(rand.NewSource(1))
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			n := r.Intn(24)
			m.Set(x, y, color.RGBA{uint8(x*200/w + n), uint8(y*200/h + n), uint8(60 + n), 255})
		}
	}
	return m
}

func jpg(m image.Image) string {
	var b bytes.Buffer
	jpeg.Encode(&b, m, &jpeg.Options{Quality: 95})
	return b.String()
}

// with is a file with a page of 300 by 300 points for every picture, which
// covers it. A picture is the entries of its dictionary and its data; the
// mask, if any, is what %MASK% in the entries refers to.
func with(pics ...[3]string) []byte {
	b := &testpdf.Builder{}
	tree := b.Reserve()
	font := b.Add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	var kids []string
	for i, p := range pics {
		dict := p[0]
		if p[2] != "" {
			mask := b.Stream("/Type /XObject /Subtype /Image /Width 2 /Height 2 /BitsPerComponent 8 /ColorSpace /DeviceGray", p[2])
			dict = strings.ReplaceAll(dict, "%MASK%", fmt.Sprintf("%d 0 R", mask))
		}
		pic := b.Stream("/Type /XObject /Subtype /Image "+dict, p[1])
		content := b.Stream("", fmt.Sprintf("0 0.6 0 rg 0 0 300 300 re f q 300 0 0 300 0 0 cm /P Do Q BT /F 20 Tf 20 20 Td (Page %d) Tj ET", i+1))
		kids = append(kids, fmt.Sprintf("%d 0 R", b.Add(fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 300 300] /Contents %d 0 R"+
			" /Resources << /Font << /F %d 0 R >> /XObject << /P %d 0 R >> >> >>", tree, content, font, pic))))
	}
	b.Set(tree, fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(kids), strings.Join(kids, " ")))
	return b.Bytes(b.Add(fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", tree)), 0)
}

const dct = "/Filter /DCTDecode /BitsPerComponent 8 /Width 1200 /Height 1200 "

func TestFile(t *testing.T) {
	m := photo(1200, 1200)
	gray := image.NewGray(m.Bounds())
	raw := make([]byte, 0, 3*1200*1200)
	for y := range 1200 {
		for x := range 1200 {
			c := m.RGBAAt(x, y)
			gray.Set(x, y, c)
			raw = append(raw, c.R, c.G, c.B)
		}
	}
	bits := bytes.Repeat([]byte{0xF0, 0x0F, 0xFF}, 1200*1200/8/3)
	for _, c := range []struct {
		name string
		pic  [3]string
		most int // percent that may be left
	}{
		{"a photo", [3]string{dct + "/ColorSpace /DeviceRGB", jpg(m), ""}, 30},
		{"in grey", [3]string{dct + "/ColorSpace /DeviceGray", jpg(gray), ""}, 30},
		{"not compressed", [3]string{"/BitsPerComponent 8 /Width 1200 /Height 1200 /ColorSpace /DeviceRGB", string(raw), ""}, 10},
		// These stay, or the pages would not look the same.
		{"with a mask", [3]string{dct + "/ColorSpace /DeviceRGB /SMask %MASK%", jpg(m), "\x00\xff\xff\x00"}, 100},
		{"turned around", [3]string{dct + "/ColorSpace /DeviceGray /Decode [1 0]", jpg(gray), ""}, 100},
		{"one ink", [3]string{dct + "/ColorSpace [/Separation /Spot /DeviceRGB << /FunctionType 2 /Domain [0 1] /N 1 /C0 [1 1 1] /C1 [1 0 0] >>]", jpg(gray), ""}, 100},
		{"black and white", [3]string{"/BitsPerComponent 1 /Width 1200 /Height 1200 /ColorSpace /DeviceGray", string(bits), ""}, 100},
	} {
		data := with(c.pic, [3]string{dct + "/ColorSpace /DeviceRGB", jpg(photo(1200, 1200)), ""})
		out, err := File(data, "", Level{DPI: 150, Quality: 75}, never)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		// The photo on the second page always gets smaller.
		alone := len(with(c.pic))
		left := (len(out) - 60000) * 100 / alone
		if left > c.most {
			t.Errorf("%s: %d%% of %d bytes is left, want at most %d%%", c.name, left, alone, c.most)
		}
		before, _ := engine.Load(data, "a.pdf", "")
		if bad, err := compare(before, out, "", never); err != nil || len(bad) > 0 {
			t.Errorf("%s: the pages %v are not the same (%v)", c.name, bad, err)
		}
	}
}

func TestCompare(t *testing.T) {
	page := func(text, colour string) []byte {
		return testpdf.NewSimple(testpdf.Page{Content: colour + " rg 100 100 50 50 re f 0 g " + testpdf.Text(72, 700, 12, text)}).Bytes()
	}
	before, err := engine.Load(page("Hello", "1 0 0"), "a.pdf", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		data []byte
		same bool
	}{
		{page("Hello", "1 0 0"), true},
		{page("Hell ", "1 0 0"), false},
		{page("Hello", "0 0 1"), false},
	} {
		if bad, err := compare(before, c.data, "", never); err != nil || (len(bad) == 0) != c.same {
			t.Errorf("the pages %v differ (%v), want the same: %v", bad, err, c.same)
		}
	}
	if _, err := compare(before, testpdf.Sample(), "", never); err == nil {
		t.Error("another number of pages gives no error")
	}
}

func TestNoGainAndStop(t *testing.T) {
	data := with([3]string{dct + "/ColorSpace /DeviceRGB", jpg(photo(1200, 1200)), ""})
	small, err := File(data, "", Level{DPI: 150, Quality: 75}, never)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := File(small, "", Level{DPI: 150, Quality: 75}, never); !errors.Is(err, ErrNoGain) {
		t.Errorf("a second time: %v", err)
	}
	if _, err := File(data, "", Level{DPI: 150, Quality: 75}, func() bool { return true }); !errors.Is(err, ErrStopped) {
		t.Errorf("stopped: %v", err)
	}
	if _, err := File([]byte("no PDF"), "", Level{}, never); err == nil {
		t.Error("a file that is no PDF gives no error")
	}
}

// TestSample keeps what a document has besides its pages.
func TestSample(t *testing.T) {
	data := testpdf.Sample()
	before, _ := engine.Load(data, "a.pdf", "")
	out, err := File(data, "", Level{DPI: 96, Quality: 60}, never)
	if err != nil {
		t.Fatal(err)
	}
	after, err := engine.Load(out, "a.pdf", "")
	if err != nil {
		t.Fatal(err)
	}
	if a, b := len(before.Fields()), len(after.Fields()); a != b {
		t.Errorf("%d fields became %d", a, b)
	}
	if a, b := len(before.Outline()), len(after.Outline()); a != b {
		t.Errorf("%d bookmarks became %d", a, b)
	}
	if a, b := fmt.Sprint(before.Labels()), fmt.Sprint(after.Labels()); a != b {
		t.Errorf("the labels %s became %s", a, b)
	}
	for i := range before.NumPages() {
		if a, b := len(before.Annots(i)), len(after.Annots(i)); a != b {
			t.Errorf("page %d: %d annotations became %d", i+1, a, b)
		}
		if a, b := len(before.Links(i)), len(after.Links(i)); a != b {
			t.Errorf("page %d: %d links became %d", i+1, a, b)
		}
	}
}
