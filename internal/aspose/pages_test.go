package aspose

import (
	"bytes"
	"compress/zlib"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/testpdf"
)

// says returns the text of every page.
func says(t *testing.T, d engine.Document) []string {
	t.Helper()
	var out []string
	for i := range d.NumPages() {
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
		out = append(out, sb.String())
	}
	return out
}

// order checks what the pages start with; "" is an empty page.
func order(t *testing.T, d engine.Document, want ...string) {
	t.Helper()
	got := says(t, d)
	if len(got) != len(want) {
		t.Fatalf("%d pages, want %d", len(got), len(want))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) || want[i] == "" && strings.TrimSpace(got[i]) != "" {
			t.Errorf("page %d says %q, want %q", i+1, got[i], want[i])
		}
	}
	if errs := d.Errors(); len(errs) > 0 {
		t.Errorf("errors on reading: %v", errs)
	}
}

func fine(t *testing.T, data []byte, password string) {
	t.Helper()
	if wrong := poppler(t, data, password); len(wrong) > 0 {
		t.Errorf("poppler: %v", wrong)
	}
}

const p1, p2, p3, p4 = "pdf4win sample", "A page on its side", "A form", "A cropped page"

func letters() []byte {
	return testpdf.NewSimple(testpdf.Page{Content: testpdf.Text(72, 700, 12, "Letter A")},
		testpdf.Page{W: 300, H: 400, Content: testpdf.Text(72, 300, 12, "Letter B")}).Bytes()
}

func TestDeletePages(t *testing.T) {
	out := applied(t, testpdf.Sample(), engine.Change{Op: engine.DeletePages, Pages: []int{1, 3, 1}})
	d := load(t, out)
	order(t, d, p1, p3)
	if l := d.Labels(); !slices.Equal(l, []string{"i", "1"}) {
		t.Errorf("the labels are %q", l)
	}
	if f := field(t, d, "name"); f.Page != 1 {
		t.Errorf("the name is on page %d", f.Page)
	}
	fine(t, out, "")

	for _, pages := range [][]int{nil, {4}, {-1}, {0, 1, 2, 3}} {
		if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{{Op: engine.DeletePages, Pages: pages}}); err == nil {
			t.Errorf("removing pages %v gives no error", pages)
		}
	}
}

// TestDeletedIsGone removes the page with the form, which a bookmark, a
// named place and the form all lead to, and looks for it in the file.
func TestDeletedIsGone(t *testing.T) {
	out := applied(t, testpdf.Sample(), engine.Change{Op: engine.DeletePages, Pages: []int{2}})
	d := load(t, out)
	order(t, d, p1, p2, p4)
	if f := d.Fields(); len(f) != 0 {
		t.Errorf("fields are left: %+v", f)
	}
	fine(t, out, "")
	plain := unpacked(t, out)
	for _, s := range []string{"Newsletter:", "(Ada)", "Fill this in"} {
		if bytes.Contains(plain, []byte(s)) {
			t.Errorf("%q is still in the file", s)
		}
	}
	for _, o := range d.Outline() {
		for _, o := range append(o.Children, o) {
			if o.Page < 0 {
				t.Errorf("the bookmark %q leads nowhere", o.Title)
			}
		}
	}
}

func TestInsertBlank(t *testing.T) {
	for at, want := range map[int][]string{0: {"", p1, p2, p3, p4}, 2: {p1, p2, "", p3, p4}, 4: {p1, p2, p3, p4, ""}} {
		out := applied(t, testpdf.Sample(), engine.Change{Op: engine.InsertBlank, Page: at, Size: engine.Size{W: 300, H: 200}})
		d := load(t, out)
		order(t, d, want...)
		if s := d.PageSize(at); s.W != 300 || s.H != 200 {
			t.Errorf("the empty page is %v", s)
		}
		if labels := d.Labels(); !slices.Equal(slices.Delete(slices.Clone(labels), at, at+1), []string{"i", "ii", "1", "2"}) {
			t.Errorf("at %d: the labels are %q", at, labels)
		}
		if o := d.Outline(); len(o) != 2 || o[0].Page != slices.Index(want, p1) || o[1].Page != slices.Index(want, p2) {
			t.Errorf("at %d: the bookmarks are %+v", at, o)
		}
		fine(t, out, "")
	}
	for _, c := range []engine.Change{{Page: 5, Size: engine.Size{W: 9, H: 9}}, {Page: -1, Size: engine.Size{W: 9, H: 9}}, {Page: 1}} {
		c.Op = engine.InsertBlank
		if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{c}); err == nil {
			t.Errorf("%+v gives no error", c)
		}
	}
}

func TestInsertPages(t *testing.T) {
	for at, want := range map[int][]string{
		0: {"Letter A", "Letter B", p1, p2, p3, p4},
		3: {p1, p2, p3, "Letter A", "Letter B", p4},
		4: {p1, p2, p3, p4, "Letter A", "Letter B"},
	} {
		out := applied(t, testpdf.Sample(), engine.Change{Op: engine.InsertPages, Page: at, File: letters()})
		d := load(t, out)
		order(t, d, want...)
		if s := d.PageSize(at + 1); s.W != 300 || s.H != 400 {
			t.Errorf("the second page is %v", s)
		}
		if !bytes.HasPrefix(out, testpdf.Sample()) {
			t.Error("the bytes of the file changed")
		}
		fine(t, out, "")
	}
}

// TestInsertForm puts the sample in itself: every field name is there twice.
func TestInsertForm(t *testing.T) {
	out := applied(t, testpdf.Sample(), engine.Change{Op: engine.InsertPages, Page: 1, File: testpdf.Sample()}, set("name", "Grace"))
	d := load(t, out)
	order(t, d, p1, p1, p2, p3, p4, p2, p3, p4)
	if f := d.Fields(); len(f) != 3 {
		t.Errorf("there are %d fields, want those of the file itself", len(f))
	}
	if f := field(t, d, "name"); f.Value != "Grace" || f.Page != 6 {
		t.Errorf("the name is %q on page %d", f.Value, f.Page)
	}
	if got := says(t, d)[3]; !strings.Contains(got, "Ada") {
		t.Errorf("what was filled in is not on the page that was put in: %q", got)
	}
	fine(t, out, "")
}

func TestInsertLocked(t *testing.T) {
	secret := locked(t, "secret")
	out := applied(t, testpdf.Sample(), engine.Change{Op: engine.InsertPages, Page: 4, File: secret, Password: "secret"})
	order(t, load(t, out), p1, p2, p3, p4, p1, p2, p3, p4)
	fine(t, out, "")
	if _, err := engine.Apply(testpdf.Sample(), "", []engine.Change{{Op: engine.InsertPages, File: secret}}); err == nil {
		t.Error("a locked file is put in without its password")
	}
	// And the other way around: the file stays locked.
	for _, c := range []engine.Change{{Op: engine.InsertPages, File: letters()}, {Op: engine.DeletePages, Pages: []int{0}}} {
		out, err := engine.Apply(secret, "secret", []engine.Change{c})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Load(out, "", ""); err != engine.ErrPassword {
			t.Errorf("the file opens without its password: %v", err)
		}
		fine(t, out, "secret")
	}
}

// TestPagesAndAnnotations mixes the changes: a page number is that of the
// document at that moment.
func TestPagesAndAnnotations(t *testing.T) {
	square := func(s string) engine.NewAnnot {
		return engine.NewAnnot{Type: engine.Square, Rect: engine.Rect{X0: 80, Y0: 100, X1: 150, Y1: 150}, Color: red, Width: 2, Contents: s}
	}
	out := applied(t, testpdf.Sample(),
		add(3, square("cropped")),
		engine.Change{Op: engine.DeletePages, Pages: []int{0}},
		engine.Change{Op: engine.InsertPages, Page: 1, File: letters()},
		add(1, square("letter")),
		engine.Change{Op: engine.InsertBlank, Page: 0, Size: engine.Size{W: 595, H: 842}},
		add(0, square("empty")),
		set("name", "Grace"))
	d := load(t, out)
	order(t, d, "", p2, "Letter A", "Letter B", p3, p4)
	for page, s := range map[int]string{0: "empty", 2: "letter", 5: "cropped"} {
		if a := last(t, d, page); a.Contents != s {
			t.Errorf("page %d has %q, want %q", page+1, a.Contents, s)
		}
	}
	if f := field(t, d, "name"); f.Value != "Grace" || f.Page != 4 {
		t.Errorf("the name is %q on page %d", f.Value, f.Page)
	}
	fine(t, out, "")
}

func TestNumber(t *testing.T) {
	for l, want := range map[string]struct {
		prefix string
		n      int
	}{"12": {"", 12}, "A-3": {"A-", 3}, "iv": {"iv", -1}, "": {"", -1}, "007": {"00", 7}, "0": {"", 0}} {
		if p, n := number(l); p != want.prefix || n != want.n {
			t.Errorf("number(%q) is %q, %d", l, p, n)
		}
	}
}

// unpacked is a file followed by what its packed streams hold.
func unpacked(t *testing.T, data []byte) []byte {
	t.Helper()
	out := bytes.Clone(data)
	for _, part := range bytes.Split(data, []byte("stream\n"))[1:] {
		r, err := zlib.NewReader(bytes.NewReader(part))
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(r)
		out = append(append(out, '\n'), b...)
	}
	return out
}

// TestDeletedIsGoneTagged removes a page that the structure of the document
// and a link on another page refer to.
func TestDeletedIsGoneTagged(t *testing.T) {
	s := testpdf.NewSimple(
		testpdf.Page{Content: testpdf.Text(72, 700, 12, "Stays"), Annots: []string{"<< /Type /Annot /Subtype /Link /Rect [72 600 200 620] /Dest [9 0 R /Fit] >>"}},
		testpdf.Page{Content: testpdf.Text(72, 700, 12, "Secret")},
		testpdf.Page{Content: testpdf.Text(72, 700, 12, "Last")})
	root := s.Reserve()
	s.Set(root, "<< /Type /StructTreeRoot /K ["+
		s.Ref(s.Add("<< /Type /StructElem /S /P /Pg "+s.Ref(s.Pages[0])+" /P "+s.Ref(root)+" /K 0 >>"))+" "+
		s.Ref(s.Add("<< /Type /StructElem /S /P /Pg "+s.Ref(s.Pages[1])+" /P "+s.Ref(root)+" /K 0 >>"))+"] >>")
	s.Catalog("/MarkInfo << /Marked true >> /StructTreeRoot " + s.Ref(root))
	out := applied(t, s.Bytes(), engine.Change{Op: engine.DeletePages, Pages: []int{1}})
	order(t, load(t, out), "Stays", "Last")
	if bytes.Contains(unpacked(t, out), []byte("Secret")) {
		t.Error("the text is still in the file")
	}
}

// TestDeleteFields has a name that is on two pages.
func TestDeleteFields(t *testing.T) {
	widget := func(parent string) string {
		return "<< /Type /Annot /Subtype /Widget /Parent " + parent + " /Rect [160 682 400 704] /P %PAGE% >>"
	}
	// The objects are numbered in order: the fonts 1 and 2, the tree 3, the
	// root 4, and then of every page the content, the page and the widget.
	s := testpdf.NewSimple(
		testpdf.Page{Content: testpdf.Text(72, 700, 12, "One"), Annots: []string{widget("11 0 R")}},
		testpdf.Page{Content: testpdf.Text(72, 700, 12, "Two"), Annots: []string{widget("11 0 R")}})
	if n := s.Add("<< /FT /Tx /T (name) /V (Ada) /DA (/F1 12 Tf 0 g) /Kids [7 0 R 10 0 R] >>"); n != 11 {
		t.Fatalf("the field is object %d", n)
	}
	s.Catalog("/AcroForm << /Fields [11 0 R] /NeedAppearances true /DA (/F1 12 Tf 0 g) /DR << /Font << /F1 1 0 R >> >> >>")
	for page, stays := range []string{"Two", "One"} {
		out := applied(t, s.Bytes(), engine.Change{Op: engine.DeletePages, Pages: []int{page}}, set("name", "Grace"))
		d := load(t, out)
		if got := says(t, d); len(got) != 1 || !strings.HasPrefix(got[0], stays) {
			t.Errorf("the pages say %q", got)
		}
		if f := field(t, d, "name"); f.Value != "Grace" || f.Page != 0 {
			t.Errorf("the name is %q on page %d", f.Value, f.Page)
		}
		fine(t, out, "")
	}
}
