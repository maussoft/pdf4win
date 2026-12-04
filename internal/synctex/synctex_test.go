package synctex

import (
	"compress/gzip"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sample is a file as pdfTeX writes it for a document of two pages: a
// title and a paragraph of two lines on the first page, one line on the
// second. A point of a PDF is 65781.76 units, so the left margin of
// 4736286 units is at 72 points.
const sample = `SyncTeX Version:1
Input:1:/home/user/paper/main.tex
Input:2:./chapters/intro.tex
Input:3:/usr/share/texmf/tex/latex/base/article.cls
Output:pdf
Magnification:1000
Unit:1
X Offset:0
Y Offset:0
Content:
!325
{1
[1,10:4736286,47362867:22629171,42626581,0
(1,5:4736286,6578176:22629171,786432,196608
x1,5:4736286,6578176
g1,5:6000000,=
x1,5:9000000,=
)
(1,7:4736286,9209446:22629171,655360,131072
x1,7:4736286,9209446
g1,7:7000000,=
$1,7:12000000,=
x1,7:15000000,=
)
(1,8:4736286,10000000:22629171,655360,131072
x1,8:4736286,10000000
k1,8:8000000,=:65536
x1,8:20000000,=
)
]
!410
}1
{2
[2,1:4736286,47362867:22629171,42626581,0
(2,3:4736286,6578176:22629171,655360,131072
x2,3:4736286,6578176
x2,4:13000000,=
)
h2,9:4736286,13156352:6578176,657817,0
]
}2
Postamble:
Count:21
Content:
Post scriptum:
`

func open(t *testing.T) *Index {
	t.Helper()
	ix, err := Parse(strings.NewReader(sample))
	if err != nil {
		t.Fatal(err)
	}
	ix.dir = "/home/user/paper"
	return ix
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.01 }

func TestParse(t *testing.T) {
	ix := open(t)
	if ix.NumPages() != 2 {
		t.Fatalf("pages: %d", ix.NumPages())
	}
	if len(ix.inputs) != 3 || ix.inputs[2] != "./chapters/intro.tex" {
		t.Errorf("inputs: %v", ix.inputs)
	}
	// The "=" of a place means as high as the one before.
	if r := ix.pages[0][3]; r.kind != 'g' || r.v != 6578176 || r.parent != 1 {
		t.Errorf("the space of the title: %+v", r)
	}
	if _, err := Parse(strings.NewReader("%PDF-1.7\n")); err == nil {
		t.Error("a PDF file was read as a SyncTeX file")
	}
}

func TestForward(t *testing.T) {
	ix := open(t)
	// Line 7 of main.tex is the first line of the paragraph: 72 points
	// from the left, with its base line at 140 points from the top.
	page, x0, y0, x1, y1, ok := ix.Forward("/home/user/paper/main.tex", 7)
	if !ok || page != 0 {
		t.Fatalf("page %d, %v", page, ok)
	}
	if !near(x0, 72) || !near(x1, 72+344.0) || !near(y1, 140+1.99) || !near(y0, 140-9.96) {
		t.Errorf("the box is %.2f %.2f %.2f %.2f", x0, y0, x1, y1)
	}
	// Line 6 is empty: the line after it is shown.
	if page, _, _, _, y1b, ok := ix.Forward(`C:\Home\User\paper\MAIN.TEX`, 6); !ok || page != 0 || y1b != y1 {
		if !ok {
			// Another folder: only the name is the same, and that is enough
			// when one file is called so.
			t.Errorf("a file by its name alone is not found")
		} else {
			t.Errorf("line 6 gives page %d, %v", page, y1b)
		}
	}
	// A file that is named from the folder of the SyncTeX file.
	if page, _, _, _, _, ok := ix.Forward("/home/user/paper/chapters/intro.tex", 3); !ok || page != 1 {
		t.Errorf("intro.tex line 3 is on page %d, %v", page+1, ok)
	}
	// A box without anything in it, past the last line of text.
	if page, x0, _, x1, _, ok := ix.Forward("chapters/intro.tex", 20); !ok || page != 1 || !near(x0, 72) || !near(x1, 172) {
		t.Errorf("intro.tex line 20: page %d, %.2f to %.2f, %v", page+1, x0, x1, ok)
	}
	if _, _, _, _, _, ok := ix.Forward("/home/user/paper/other.tex", 1); ok {
		t.Error("a file that is not of the document was found")
	}
}

func TestInverse(t *testing.T) {
	ix := open(t)
	// A click in the title.
	if src, line, ok := ix.Inverse(0, 100, 95); !ok || line != 5 || filepath.ToSlash(src) != "/home/user/paper/main.tex" {
		t.Errorf("the title: %q line %d, %v", src, line, ok)
	}
	// In the second line of the paragraph, left and right.
	if _, line, ok := ix.Inverse(0, 80, 150); !ok || line != 8 {
		t.Errorf("the second line: %d, %v", line, ok)
	}
	// On page 2 the words of one line of text come from two lines of the
	// source: the click finds the nearest word.
	if src, line, ok := ix.Inverse(1, 75, 98); !ok || line != 3 || filepath.ToSlash(src) != "/home/user/paper/chapters/intro.tex" {
		t.Errorf("page 2, left: %q line %d, %v", src, line, ok)
	}
	if _, line, ok := ix.Inverse(1, 300, 98); !ok || line != 4 {
		t.Errorf("page 2, right: line %d, %v", line, ok)
	}
	// Just under a line: the nearest one.
	if _, line, ok := ix.Inverse(0, 100, 160); !ok || line != 8 {
		t.Errorf("under the paragraph: line %d, %v", line, ok)
	}
	// Far from all text and on a page that is not there: nothing.
	if _, _, ok := ix.Inverse(0, 100, 700); ok {
		t.Error("a click in the empty part of a page found a line")
	}
	if _, _, ok := ix.Inverse(5, 100, 100); ok {
		t.Error("a page that is not there found a line")
	}
}

func TestOpenPacked(t *testing.T) {
	dir := t.TempDir()
	pdf := filepath.Join(dir, "paper.pdf")
	if Find(pdf) != "" {
		t.Error("found a file that is not there")
	}
	f, err := os.Create(filepath.Join(dir, "paper.synctex.gz"))
	if err != nil {
		t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	z.Write([]byte(sample))
	z.Close()
	f.Close()
	path := Find(pdf)
	if path == "" {
		t.Fatal("the file next to the PDF is not found")
	}
	ix, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// "./chapters/intro.tex" counts from the folder of the file.
	src, line, ok := ix.Inverse(1, 75, 98)
	if want := filepath.Join(dir, "chapters", "intro.tex"); !ok || line != 3 || src != want {
		t.Errorf("got %q line %d, want %q", src, line, want)
	}
}
