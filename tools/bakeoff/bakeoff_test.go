package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mevdschee/pdf4win/internal/testpdf"
)

// The tests start this test program again as a worker, with readers that
// fail in every way a library can.
func TestMain(m *testing.M) {
	libraries = append(libraries, library{"moody", openMoody}, library{"dying", openMoody}, library{"closed", openMoody})
	if os.Getenv("BAKEOFF_WORKER") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// moody is a document of five pages that draws the first, panics on the
// second, returns an error for the third and never finishes the fourth. As
// "dying" its first page ends the process, and as "closed" it does not open.
type moody struct{ dying bool }

func openMoody(path string) (Reader, error) {
	if strings.HasSuffix(path, "closed.pdf") {
		return nil, errors.New("cannot read " + path)
	}
	return moody{dying: strings.HasSuffix(path, "dying.pdf")}, nil
}

func (moody) NumPages() int               { return 5 }
func (moody) PageSize(int) (w, h float64) { return 150, 75 }
func (moody) Close() error                { return nil }
func (m moody) Render(page int, dpi float64) (*image.RGBA, error) {
	switch {
	case m.dying && page == 0:
		fmt.Fprintln(os.Stderr, "fatal error: all goroutines are asleep")
		os.Exit(2)
	case page == 1:
		var list []int
		_ = list[page]
	case page == 2:
		return nil, errors.New("page 3 of this file is damaged")
	case page == 3:
		time.Sleep(time.Minute)
	}
	return filled(200, 100, color.Gray{Y: 128}), nil
}

func filled(w, h int, c color.Color) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	return img
}

func TestRunner(t *testing.T) {
	if testing.Short() {
		t.Skip("starts workers and waits for one to be late")
	}
	t.Setenv("BAKEOFF_WORKER", "1")
	refDir := t.TempDir()
	if err := writePNG(filepath.Join(refDir, refName(0)), filled(200, 100, color.Gray{Y: 138})); err != nil {
		t.Fatal(err)
	}
	r := &runner{exe: os.Args[0], pages: 5, dpi: 96, timeout: 2 * time.Second, maxHeap: 1 << 30}

	rows := r.run("moody", pdfFile{Index: 7, Path: "/secret/first.pdf", Size: 1234}, refDir)
	var got []string
	for _, row := range rows {
		got = append(got, fmt.Sprintf("%s %d %s", row.Stage, row.Page, row.Result))
		if row.File != 7 || row.Size != 1234 || row.Reader != "moody" {
			t.Errorf("a row of another file: %+v", row)
		}
	}
	want := []string{"open 0 ok", "render 0 ok", "render 1 panic", "render 2 error", "render 3 timeout", "render 4 ok"}
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Fatalf("rows: %v, want %v", got, want)
	}
	if rows[0].Pages != 5 {
		t.Errorf("pages: %d", rows[0].Pages)
	}
	if p := rows[1]; p.Width != 200 || p.Height != 100 || p.RefWidth != 200 || p.Diff < 9.9 || p.Diff > 10.1 || p.Blank || p.PointsW != 150 {
		t.Errorf("the first page: %+v", p)
	}
	if p := rows[2]; !strings.Contains(p.Error, "index out of range") || !strings.Contains(p.Error, "moody.Render") {
		t.Errorf("the panic: %q", p.Error)
	}
	if p := rows[3]; p.Error != "page 3 of this file is damaged" {
		t.Errorf("the error: %q", p.Error)
	}
	if p := rows[5]; p.Diff != -1 {
		t.Errorf("a page without a reference has the difference %v", p.Diff)
	}

	rows = r.run("dying", pdfFile{Index: 8, Path: "/secret/is dying.pdf", Size: 5}, refDir)
	if len(rows) < 2 || rows[1].Result != resultCrash || rows[1].Error != "fatal error: all goroutines are asleep" {
		t.Errorf("the crash: %+v", rows)
	}
	// The worker for the pages after the crash starts at the second page.
	if len(rows) != 6 || rows[2].Page != 1 || rows[2].Result != resultPanic {
		t.Errorf("after the crash: %+v", rows)
	}

	rows = r.run("closed", pdfFile{Index: 9, Path: "/secret/is closed.pdf", Size: 5}, refDir)
	if len(rows) != 1 || rows[0].Result != resultError || rows[0].Error != "cannot read <file>" {
		t.Errorf("the file that does not open: %+v", rows)
	}

	rows = r.run("nobody", pdfFile{Index: 10, Path: "/secret/x.pdf", Size: 5}, refDir)
	if len(rows) != 1 || rows[0].Result != resultError {
		t.Errorf("the reader that is not there: %+v", rows)
	}
}

// Every library draws the sample document of pdf4win, at the same size.
func TestLibraries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.pdf")
	if err := os.WriteFile(path, testpdf.Sample(), 0o644); err != nil {
		t.Fatal(err)
	}
	var first *image.RGBA
	for _, lib := range libraries[:3] {
		doc, err := lib.Open(path)
		if err != nil {
			t.Errorf("%s: %v", lib.Name, err)
			continue
		}
		if n := doc.NumPages(); n != 4 {
			t.Errorf("%s: %d pages", lib.Name, n)
		}
		w, h := doc.PageSize(0)
		img, err := doc.Render(0, 96)
		if err != nil {
			t.Errorf("%s: %v", lib.Name, err)
			continue
		}
		// A library may round the size of the picture down.
		b := img.Bounds()
		if dw, dh := pixels(w, 96.0/72)-b.Dx(), pixels(h, 96.0/72)-b.Dy(); dw < 0 || dw > 1 || dh < 0 || dh > 1 || w < 100 || h < 100 {
			t.Errorf("%s: a page of %v by %v points is a picture of %v", lib.Name, w, h, b)
		}
		if blank(img) {
			t.Errorf("%s: the page is blank", lib.Name)
		}
		if first == nil {
			first = img
		} else if diff, ink := difference(img, first); diff > ink/2 {
			t.Errorf("%s: the difference with %s is %.2f where a blank page has %.2f", lib.Name, libraries[0].Name, diff, ink)
		}
		if err := doc.Close(); err != nil {
			t.Errorf("%s: %v", lib.Name, err)
		}
	}
}

func TestDifference(t *testing.T) {
	white, black := filled(300, 400, color.White), filled(300, 400, color.Black)
	if d, ink := difference(white, white); d != 0 || ink != 0 {
		t.Errorf("white and white: %v, ink %v", d, ink)
	}
	if d, ink := difference(white, black); d != 255 || ink != 255 {
		t.Errorf("white and black: %v, ink %v", d, ink)
	}
	// Half a page of black, and the same page a pixel larger and smaller
	// than the grid.
	half := func(w, h int) *image.RGBA {
		img := filled(w, h, color.White)
		draw.Draw(img, image.Rect(0, 0, w, h/2), image.NewUniform(color.Black), image.Point{}, draw.Src)
		return img
	}
	if d, ink := difference(white, half(300, 400)); d != 127.5 || ink != 127.5 {
		t.Errorf("white and half black: %v, ink %v", d, ink)
	}
	if d, _ := difference(half(301, 401), half(300, 400)); d > 1 {
		t.Errorf("the same page a pixel larger: %v", d)
	}
	if d, _ := difference(half(60, 80), half(300, 400)); d > 1 {
		t.Errorf("the same page, small: %v", d)
	}
	// A see-through picture is on white paper.
	if d, _ := difference(image.NewRGBA(image.Rect(0, 0, 300, 400)), white); d != 0 {
		t.Errorf("see-through and white: %v", d)
	}
	if !blank(white) || blank(half(300, 400)) || !blank(image.NewRGBA(image.Rect(0, 0, 9, 9))) {
		t.Error("blank")
	}
}

func TestFindAndSpread(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	for name, size := range map[string]int{"a.pdf": 10, "b.PDF": 20, "sub/c.pdf": 30, "sub/copy of c.pdf": 30,
		"d.txt": 40, "e.pdf": 0, "f.pdf": 5000} {
		if err := os.WriteFile(filepath.Join(dir, name), bytes.Repeat([]byte{'x'}, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Two files of one size that are not the same.
	os.WriteFile(filepath.Join(dir, "g.pdf"), bytes.Repeat([]byte{'y'}, 20), 0o644)

	files := find([]string{dir, filepath.Join(dir, "a.pdf"), filepath.Join(dir, "nothing")}, 1000)
	var sizes []int64
	for _, f := range files {
		sizes = append(sizes, f.Size)
	}
	if fmt.Sprint(sizes) != "[10 20 20 30]" {
		t.Errorf("found the sizes %v", sizes)
	}

	var list []pdfFile
	for i := 0; i < 101; i++ {
		list = append(list, pdfFile{Size: int64(i)})
	}
	picked := spread(list, 5)
	sizes = nil
	for i, f := range picked {
		sizes = append(sizes, f.Size)
		if f.Index != i+1 {
			t.Errorf("the number of file %d is %d", i, f.Index)
		}
	}
	if fmt.Sprint(sizes) != "[0 25 50 75 100]" {
		t.Errorf("picked the sizes %v", sizes)
	}
	if len(spread(list, 500)) != 101 || len(spread(list, 0)) != 0 || spread(list, 1)[0].Size != 50 {
		t.Error("spread at the edges")
	}
}

func TestStatistics(t *testing.T) {
	v := []float64{5, 1, 4, 2, 3}
	if median(v) != 3 || percentile(v, 95) != 5 || percentile(v, 0) != 1 || percentile(v, 100) != 5 || median(nil) != 0 {
		t.Errorf("median %v, p95 %v", median(v), percentile(v, 95))
	}
	if median([]float64{1, 2, 3, 4}) != 2 {
		t.Error("the median of an even number of values")
	}
	var hundred []float64
	for i := 1; i <= 100; i++ {
		hundred = append(hundred, float64(i))
	}
	if percentile(hundred, 95) != 95 || median(hundred) != 50 {
		t.Errorf("of a hundred: median %v, p95 %v", median(hundred), percentile(hundred, 95))
	}
}

func TestCSVAndSummary(t *testing.T) {
	rows := []Row{
		{File: 1, Size: 2048, Reader: "pdftoppm", Stage: stageReference, Pages: 2, Result: resultOK, Ms: 100, Diff: -1},
		{File: 1, Size: 2048, Reader: "one", Stage: stageOpen, Pages: 9, Result: resultOK, Ms: 1.5, Alloc: 10, Peak: 5, Diff: -1},
		{File: 1, Size: 2048, Reader: "one", Stage: stageRender, Page: 0, Result: resultOK, Ms: 20, Alloc: 3 << 20, Peak: 2 << 20,
			PointsW: 612, PointsH: 792, Width: 816, Height: 1056, RefWidth: 816, RefHeight: 1056, Diff: 0.25, RefInk: 12},
		{File: 1, Size: 2048, Reader: "one", Stage: stageRender, Page: 1, Result: resultOK, Ms: 40, Width: 816, Height: 1056,
			RefWidth: 1056, RefHeight: 816, Diff: 11, RefInk: 12, Blank: true},
		{File: 1, Size: 2048, Reader: "two", Stage: stageOpen, Pages: 9, Result: resultOK, Ms: 3, Diff: -1},
		{File: 1, Size: 2048, Reader: "two", Stage: stageRender, Page: 0, Result: resultOK, Ms: 30, Width: 816, Height: 1056, Diff: -1},
		{File: 1, Size: 2048, Reader: "two", Stage: stageRender, Page: 1, Result: resultPanic, Diff: -1, Error: "index 12 out of range, with a comma"},
		{File: 2, Size: 4096, Reader: "pdftoppm", Stage: stageReference, Result: resultError, Diff: -1, Error: "pdftoppm: broken"},
		{File: 2, Size: 4096, Reader: "one", Stage: stageOpen, Pages: 1, Result: resultOK, Ms: 2.5, Diff: -1},
		{File: 2, Size: 4096, Reader: "one", Stage: stageRender, Page: 0, Result: resultTimeout, Diff: -1, Error: "no result after 30s"},
		{File: 2, Size: 4096, Reader: "two", Stage: stageOpen, Result: resultError, Diff: -1, Error: "xref 77 is missing"},
	}
	var buf bytes.Buffer
	if err := writeCSV(&buf, rows); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bakeoff.csv")
	os.WriteFile(path, buf.Bytes(), 0o644)
	back, err := readCSV(path)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%+v", back) != fmt.Sprintf("%+v", rows) {
		t.Errorf("the rows are not the same after writing and reading:\n%+v\n%+v", back, rows)
	}
	if lines := strings.Split(buf.String(), "\n"); !strings.HasPrefix(lines[0], "file,size,reader,stage,page,pages,result,ms,") ||
		!strings.HasPrefix(lines[3], "1,2048,one,render,1,,ok,20.000,3145728,2097152,612.000,792.000,816,1056,816,1056,0.250,12.000,false,") {
		t.Errorf("the file:\n%s", buf.String())
	}

	var out strings.Builder
	summarize(&out, back, 0)
	text := out.String()
	for _, want := range []string{
		"2 files, the first 2 pages of each: 3 pages\n",
		"reference: pdftoppm drew 1 of the files, median 50 ms a page",
		"\none\n  files opened     2 of 2\n",
		"  pages drawn      2 of 3; failed: 1 timeout\n",
		"  time for a page  median 20 ms, p95 40 ms, most 40 ms\n",
		"  difference       median 0.25, p95 11.00, most 11.00, over 2 pages with a reference\n",
		"1 far off, 1 blank where the reference is not, 1 of another size\n",
		"    file   1 (2 KB) page 2: 11.00, where a blank page scores 12.00\n",
		"\ntwo\n  files opened     1 of 2; failed: 1 error\n",
		"  pages drawn      1 of 3; failed: 1 panic, 1 not tried\n",
		"      1 x render panic: index N out of range, with a comma\n",
		"      1 x open error: xref N is missing\n",
		"on the 1 pages that every reader drew:\n  one     time median 20 ms",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the summary does not have %q:\n%s", want, text)
		}
	}
}

func TestScrubAndPanicSite(t *testing.T) {
	if got := scrub("open /home/me/My Taxes 2025.pdf: bad\n  header in My Taxes 2025", "/home/me/My Taxes 2025.pdf"); got != "open <file>: bad header in <file>" {
		t.Errorf("scrub: %q", got)
	}
	if got := scrub(strings.Repeat("x", 500), "/a/b.pdf"); len(got) != 203 {
		t.Errorf("a long message has %d characters", len(got))
	}
	stack := "goroutine 1 [running]:\nruntime/debug.Stack()\n\t/go/debug/stack.go:26 +0x5e\nmain.f.func1()\n\t/x.go:1\n" +
		"panic({0x1, 0x2})\n\t/go/runtime/panic.go:860\nruntime.goPanicIndex(0x1, 0x0)\n\t/go/runtime/panic.go:115\n" +
		"example.com/lib.(*Doc).Draw(0xc0000, 0x1)\n\t/lib/draw.go:12 +0x1d\nmain.main()\n"
	if got := panicSite([]byte(stack)); got != "example.com/lib.(*Doc).Draw" {
		t.Errorf("panicSite: %q", got)
	}
}

// A JPEG file as the picture of a PDF page comes out of every library as
// Go's own decoder reads it.
func TestJPEGInPDF(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, sourcePicture(), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	s := sample{Name: "go.jpg", Family: familyOf(buf.Bytes()), Data: buf.Bytes()}
	if s.Family != "jpeg" {
		t.Fatalf("family %q", s.Family)
	}
	if got := describe(s.Family, s.Data); got != "baseline (SOF0), 8 bits, 3 components, 192x128" {
		t.Errorf("describe: %s", got)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(s.Data))
	if err != nil {
		t.Fatal(err)
	}
	truth := toRGBA(decoded)
	path := filepath.Join(t.TempDir(), "picture.pdf")
	if err := os.WriteFile(path, imagePDF(s, truth), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, lib := range libraries[:3] {
		doc, err := lib.Open(path)
		if err != nil {
			t.Errorf("%s: %v", lib.Name, err)
			continue
		}
		img, err := doc.Render(0, 72)
		if got := verdict(img, err, truth); !strings.HasPrefix(got, "ok") {
			t.Errorf("%s: %s", lib.Name, got)
		}
		doc.Close()
	}
	if imagePDF(sample{Family: "jxl"}, truth) != nil {
		t.Error("a PDF file with a JPEG XL picture")
	}
}

func TestVerdict(t *testing.T) {
	truth := sourcePicture()
	negative := image.NewRGBA(truth.Bounds())
	near := image.NewRGBA(truth.Bounds())
	for i := 0; i < len(truth.Pix); i += 4 {
		p := truth.Pix[i : i+4]
		copy(negative.Pix[i:], []byte{255 - p[0], 255 - p[1], 255 - p[2], 255})
		copy(near.Pix[i:], []byte{p[0] - 10, p[1], p[2] + 5, 255})
	}
	tests := []struct {
		img  image.Image
		err  error
		want string
	}{
		{truth, nil, "ok, the same picture"},
		{near, nil, "close, differs by 5.00"},
		{negative, nil, "wrong: the picture differs by "},
		{filled(192, 128, color.White), nil, "wrong: the picture is blank"},
		{filled(1, 1, color.Black), nil, "wrong: a picture of 1x1, not 192x128"},
		{nil, errors.New("unsupported  JPEG\nfeature"), "error: unsupported JPEG feature"},
		{nil, nil, "error: no picture and no error"},
	}
	for _, tt := range tests {
		if got := verdict(tt.img, tt.err, truth); !strings.HasPrefix(got, tt.want) {
			t.Errorf("verdict: %q, want %q", got, tt.want)
		}
	}
	if got := verdict(truth, nil, nil); got != "a picture of 192x128, not checked" {
		t.Errorf("verdict without the truth: %q", got)
	}
	if _, err := attempt(func() (image.Image, error) { panic("boom") }); err == nil || err.Error() != "panic: boom" {
		t.Errorf("attempt: %v", err)
	}
}

func TestReadFrame(t *testing.T) {
	// A header by hand: an Adobe marker and a frame of 12 bits, 4 components.
	data := []byte{0xFF, 0xD8, 0xFF, 0xEE, 0, 14, 'A', 'd', 'o', 'b', 'e', 0, 100, 0, 0, 0, 0, 2,
		0xFF, 0xC9, 0, 8, 12, 0, 149, 0, 227, 4}
	f, ok := readFrame(data)
	if want := (frame{Marker: 0xC9, Bits: 12, Width: 227, Height: 149, Components: 4, Adobe: true}); !ok || f != want {
		t.Errorf("readFrame: %+v", f)
	}
	if got := describe("jpeg", data); got != "sequential with arithmetic coding (SOF9), 12 bits, 4 components, 227x149" {
		t.Errorf("describe: %s", got)
	}
	if _, ok := readFrame([]byte{0xFF, 0xD8, 0xFF, 0xC0, 0, 200}); ok {
		t.Error("a frame in a file that ends too soon")
	}
	for data, want := range map[string]string{
		"\xFF\x4F\xFF\x51": "jp2", "\x00\x00\x00\x0CjP  \r\n": "jp2", "\xFF\x0A": "jxl",
		"\x00\x00\x00\x0CJXL \r\n": "jxl", "II\xBC\x01": "jxr", "\xFF\xD8\xFF\xF7\x00\x08\x08\x00\x01\x00\x01\x01": "jls", "%PDF": "",
	} {
		if got := familyOf([]byte(data)); got != want {
			t.Errorf("familyOf(%q) = %q, want %q", data, got, want)
		}
	}
}
