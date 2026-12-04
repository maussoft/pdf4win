package folio

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/testpdf"
)

func sample(t *testing.T) engine.Document {
	t.Helper()
	d, err := engine.Load(testpdf.Sample(), "sample.pdf", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func near(a, b float64) bool { return math.Abs(a-b) < 1.5 }

func TestPages(t *testing.T) {
	d := sample(t)
	if d.Kind() != engine.KindPDF || d.NumPages() != 4 {
		t.Fatalf("kind %v, %d pages", d.Kind(), d.NumPages())
	}
	want := []engine.Size{{W: 595, H: 842}, {W: 842, H: 595}, {W: 595, H: 842}, {W: 400, H: 500}}
	for i, w := range want {
		if got := d.PageSize(i); !near(got.W, w.W) || !near(got.H, w.H) {
			t.Errorf("page %d is %v, want %v", i, got, w)
		}
	}
	if errs := d.Errors(); len(errs) != 0 {
		t.Errorf("errors: %v", errs)
	}
	m := d.Meta()
	if m.Title != "pdf4win sample" || m.Author != "pdf4win" || m.Created.Year() != 2026 {
		t.Errorf("meta %+v", m)
	}
}

func newTile(x, y, w, h int) *engine.Tile {
	return &engine.Tile{X: x, Y: y, W: w, H: h, Stride: w * 4, Pix: make([]byte, w*h*4)}
}

// ink counts the pixels of a tile that are not white.
func ink(t *engine.Tile) int {
	n := 0
	for i := 0; i < len(t.Pix); i += 4 {
		if t.Pix[i] < 0xF0 || t.Pix[i+1] < 0xF0 || t.Pix[i+2] < 0xF0 {
			n++
		}
	}
	return n
}

func TestRenderTiles(t *testing.T) {
	d := sample(t)
	// The whole first page in one go, and the same page as tiles: the
	// tiles put together must be the page.
	const zoom = 1.0
	whole := newTile(0, 0, 595, 842)
	if err := d.Render(0, zoom, 0, whole); err != nil {
		t.Fatal(err)
	}
	if ink(whole) < 2000 {
		t.Fatalf("the page is blank: %d pixels of ink", ink(whole))
	}
	const size = 256
	diff := 0
	for ty := 0; ty*size < 842; ty++ {
		for tx := 0; tx*size < 595; tx++ {
			tile := newTile(tx*size, ty*size, size, size)
			if err := d.Render(0, zoom, 0, tile); err != nil {
				t.Fatal(err)
			}
			for y := 0; y < size && ty*size+y < 842; y++ {
				for x := 0; x < size && tx*size+x < 595; x++ {
					a := tile.Pix[(y*size+x)*4:]
					b := whole.Pix[((ty*size+y)*595+tx*size+x)*4:]
					if a[0] != b[0] || a[1] != b[1] || a[2] != b[2] {
						diff++
					}
				}
			}
		}
	}
	if diff > 50 { // an edge may round the other way
		t.Errorf("%d pixels differ between the tiles and the page", diff)
	}
	// The title is at the top of the page: turned a quarter clockwise it is
	// at the right, turned twice at the bottom.
	inkIn := func(turn, x, y, w, h int) int {
		tile := newTile(x, y, w, h)
		if err := d.Render(0, zoom, turn, tile); err != nil {
			t.Fatal(err)
		}
		return ink(tile)
	}
	if top, bottom := inkIn(0, 0, 60, 595, 60), inkIn(0, 0, 722, 595, 60); top < 500 || bottom != 0 {
		t.Errorf("upright: %d at the top, %d at the bottom", top, bottom)
	}
	if right, left := inkIn(1, 722, 0, 60, 595), inkIn(1, 60, 0, 60, 595); right < 500 || left != 0 {
		t.Errorf("turned once: %d at the right, %d at the left", right, left)
	}
	if bottom, top := inkIn(2, 0, 722, 595, 60), inkIn(2, 0, 60, 595, 60); bottom < 500 || top != 0 {
		t.Errorf("turned twice: %d at the bottom, %d at the top", bottom, top)
	}
	if left, right := inkIn(3, 60, 0, 60, 595), inkIn(3, 722, 0, 60, 595); left < 500 || right != 0 {
		t.Errorf("turned three times: %d at the left, %d at the right", left, right)
	}
	if err := d.Render(9, 1, 0, newTile(0, 0, 10, 10)); err == nil {
		t.Error("a page that is not there was drawn")
	}
}

func TestRenderFromManyGoroutines(t *testing.T) {
	d := sample(t)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tile := newTile((i%3)*200, (i%4)*200, 200, 200)
			if err := d.Render(i%4, 1.5, i%2, tile); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

func pageText(t *testing.T, d engine.Document, i int) (string, *engine.Text) {
	t.Helper()
	text, err := d.Text(i)
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	for _, b := range text.Blocks {
		for _, l := range b.Lines {
			for _, c := range l.Chars {
				sb.WriteRune(c.Rune)
			}
			sb.WriteByte('\n')
		}
	}
	return sb.String(), text
}

func TestText(t *testing.T) {
	d := sample(t)
	s, text := pageText(t, d, 0)
	if !strings.Contains(s, "pdf4win sample") || !strings.Contains(s, "quick brown fox") {
		t.Fatalf("text of page 1: %q", s)
	}
	// The title is written 740 points above the bottom of a page of 842.
	title := text.Blocks[0].Lines[0]
	if title.Box.Y0 < 60 || title.Box.Y1 > 120 || title.Box.X0 < 60 || title.Box.X0 > 80 {
		t.Errorf("the title is at %+v", title.Box)
	}
	for _, c := range title.Chars {
		if c.Box.Empty() && c.Rune != ' ' {
			t.Errorf("%q has no box", c.Rune)
		}
	}
	// On the page that the file turns, the text runs down the right side.
	_, text = pageText(t, d, 1)
	if box := text.Blocks[0].Lines[0].Box; box.X0 < 700 || box.H() < box.W() {
		t.Errorf("the title of the turned page is at %+v", box)
	}
	// The cropped page starts 50 from the left and 42 from the top of the
	// full page.
	_, text = pageText(t, d, 3)
	if box := text.Blocks[0].Lines[0].Box; !near(box.X0, 22) || box.Y0 < 20 || box.Y1 > 70 {
		t.Errorf("the title of the cropped page is at %+v", box)
	}
}

func TestLinksOutlineLabels(t *testing.T) {
	d := sample(t)
	links := d.Links(0)
	if len(links) != 2 {
		t.Fatalf("links: %+v", links)
	}
	if l := links[0]; l.Page != 2 || l.URI != "" || !near(l.Rect.X0, 72) || !near(l.Rect.Y0, 842-572) || !near(l.Rect.Y1, 842-556) {
		t.Errorf("the link to the form: %+v", l)
	}
	if l := links[0]; !near(l.At.Y, 842-720) {
		t.Errorf("the link to the form leads to %+v", l.At)
	}
	if l := links[1]; l.Page != -1 || l.URI != "https://github.com/mevdschee/pdf4win" {
		t.Errorf("the link to the web: %+v", l)
	}
	out := d.Outline()
	if len(out) != 2 || out[0].Title != "Introduction" || out[0].Page != 0 || !near(out[0].At.Y, 842-770) {
		t.Fatalf("outline: %+v", out)
	}
	if o := out[1]; o.Page != 1 || len(o.Children) != 1 || o.Children[0].Title != "The form" || o.Children[0].Page != 2 {
		t.Errorf("outline: %+v", o)
	}
	if got := strings.Join(d.Labels(), ","); got != "i,ii,1,2" {
		t.Errorf("labels: %s", got)
	}
	page, at, ok := d.NamedDest("form")
	if !ok || page != 2 || !near(at.Y, 842-720) || !near(at.X, 72) {
		t.Errorf("named destination: %d %+v %v", page, at, ok)
	}
	if _, _, ok := d.NamedDest("nothing"); ok {
		t.Error("a destination that is not there was found")
	}
}

func TestAnnotsAndFields(t *testing.T) {
	d := sample(t)
	annots := d.Annots(0)
	if len(annots) != 1 {
		t.Fatalf("annotations of page 1: %+v", annots)
	}
	a := annots[0]
	if a.Type != "Highlight" || a.Index != 2 || a.Contents != "A highlight" || a.Author != "Maurits" ||
		!a.HasColor || a.Color[0] != 1 || !near(a.Rect.Y0, 842-702) || !near(a.Rect.Y1, 842-686) ||
		!a.Modified.Equal(time.Date(2026, 12, 3, 13, 0, 0, 0, time.UTC)) {
		t.Errorf("highlight: %+v", a)
	}
	// The sample has no picture of its highlight: the program draws it
	// from the box of the line that is under it.
	if !a.Bare || len(a.Quads) != 1 || !near(a.Quads[0].X0, 72) || !near(a.Quads[0].X1, 380) ||
		!near(a.Quads[0].Y0, 842-702) || !near(a.Quads[0].Y1, 842-686) {
		t.Errorf("the highlight without a picture: bare %v, quads %+v", a.Bare, a.Quads)
	}
	if annots := d.Annots(2); len(annots) != 1 || annots[0].Type != "Text" || annots[0].Index != 3 || !annots[0].Bare {
		t.Errorf("annotations of page 3: %+v", annots)
	}
	fields := d.Fields()
	if len(fields) != 3 {
		t.Fatalf("fields: %+v", fields)
	}
	if f := fields[0]; f.Name != "name" || f.Type != engine.FieldText || f.Value != "Ada" || f.Page != 2 ||
		!near(f.Rect.X0, 160) || !near(f.Rect.Y0, 842-704) || !near(f.Rect.Y1, 842-682) {
		t.Errorf("text field: %+v", f)
	}
	if !fields[0].Bare {
		t.Error("the text field has a picture of its value, which the sample does not make")
	}
	if f := fields[1]; f.Name != "newsletter" || f.Type != engine.FieldCheck || f.Value != "Off" {
		t.Errorf("check box: %+v", f)
	}
	if f := fields[2]; f.Type != engine.FieldCombo || f.Value != "Netherlands" || strings.Join(f.Options, ",") != "Belgium,Germany,Netherlands" {
		t.Errorf("drop-down: %+v", f)
	}
}

func TestHideAnnotations(t *testing.T) {
	d := sample(t)
	// The highlight of page 1 has no appearance of its own in the file, so
	// what is counted is the page with and without what folio draws for it.
	with := newTile(0, 0, 595, 842)
	d.Render(0, 1, 0, with)
	d.SetAnnotations(false)
	without := newTile(0, 0, 595, 842)
	d.Render(0, 1, 0, without)
	d.SetAnnotations(true)
	again := newTile(0, 0, 595, 842)
	d.Render(0, 1, 0, again)
	if ink(with) != ink(again) {
		t.Errorf("showing the annotations again: %d and %d pixels of ink", ink(with), ink(again))
	}
	if ink(without) > ink(with) {
		t.Errorf("without annotations there is more ink: %d > %d", ink(without), ink(with))
	}
}

func TestNotADocument(t *testing.T) {
	if _, err := engine.Load([]byte{0, 1, 2, 3, 0xFF, 0xFE, 0, 0, 7, 8}, "x.pdf", ""); err != engine.ErrUnsupported {
		t.Errorf("bytes that are no document: %v", err)
	}
	// Plain text is a book of its own.
	d, err := engine.Load([]byte("Hello.\n\nThis is a text file.\n"), "x.txt", "")
	if err != nil || d.Kind() != engine.KindBook || d.NumPages() != 1 {
		t.Fatalf("plain text: %v", err)
	}
	d.Close()
	if _, err := engine.Load([]byte("%PDF-1.7\nbroken"), "x.pdf", ""); err == nil {
		t.Error("a broken file was opened")
	}
	if _, err := engine.Open(t.TempDir(), ""); err == nil {
		t.Error("a folder was opened")
	}
}

// TestEncrypted and TestBook use the files that folio tests itself with,
// when its source is in the module cache.
func folioTestdata(t *testing.T, name string) []byte {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), "go/pkg/mod/github.com/gen2brain/folio@*/testdata", name))
	if len(matches) == 0 {
		t.Skip("no folio test data")
	}
	data, err := os.ReadFile(matches[len(matches)-1])
	if err != nil {
		t.Skip(err)
	}
	return data
}

func TestEncrypted(t *testing.T) {
	data := folioTestdata(t, "aes-256.pdf")
	if _, err := engine.Load(data, "aes-256.pdf", "wrong"); err != engine.ErrPassword {
		t.Fatalf("with a wrong password: %v", err)
	}
}

func TestBook(t *testing.T) {
	data := folioTestdata(t, "kf8.mobi")
	d, err := engine.Load(data, "kf8.mobi", "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Kind() != engine.KindBook || d.NumPages() < 1 {
		t.Fatalf("kind %v, %d pages", d.Kind(), d.NumPages())
	}
	before := d.NumPages()
	size := d.PageSize(0)
	if !d.Reflow(size.W/2, size.H/2, 12) {
		t.Fatal("the book was not laid out again")
	}
	if got := d.PageSize(0); !near(got.W, size.W/2) || !near(got.H, size.H/2) {
		t.Errorf("after the layout a page is %v", got)
	}
	if d.NumPages() < before {
		t.Errorf("smaller pages made fewer of them: %d, was %d", d.NumPages(), before)
	}
	tile := newTile(0, 0, int(size.W/2), int(size.H/2))
	if err := d.Render(0, 1, 0, tile); err != nil {
		t.Fatal(err)
	}
}
