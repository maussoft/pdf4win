// Package testpdf writes small PDF files by hand, object by object, for the
// tests and for the --demo document. It uses no library, so what the read
// side and the write side are tested with does not come from either.
package testpdf

import (
	"bytes"
	"fmt"
	"strings"
)

// Builder collects the objects of a PDF file.
type Builder struct {
	objs []string
}

// Add adds an object and returns its number.
func (b *Builder) Add(body string) int {
	b.objs = append(b.objs, body)
	return len(b.objs)
}

// Reserve makes room for an object that is filled in later with Set, for
// objects that point at each other.
func (b *Builder) Reserve() int { return b.Add("null") }

// Set replaces an object.
func (b *Builder) Set(num int, body string) { b.objs[num-1] = body }

// Stream adds a stream with the entries of dict, which may be empty.
func (b *Builder) Stream(dict, data string) int {
	return b.Add(fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data))
}

// Bytes returns the file, with the catalog root and an optional info
// dictionary (0 for none).
func (b *Builder) Bytes(root, info int) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n%\xE2\xE3\xCF\xD3\n")
	offsets := make([]int, len(b.objs))
	for i, body := range b.objs {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(b.objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root %d 0 R", len(b.objs)+1, root)
	if info != 0 {
		fmt.Fprintf(&buf, " /Info %d 0 R", info)
	}
	fmt.Fprintf(&buf, " >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// Text returns the operators that show lines of text in Helvetica (font F1
// of the page), the first line with its baseline at x, y in the space of
// the PDF page, where y goes up.
func Text(x, y, size float64, lines ...string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "BT /F1 %g Tf %g TL %g %g Td\n", size, size*1.4, x, y)
	for _, line := range lines {
		fmt.Fprintf(&sb, "(%s) Tj T*\n", Escape(line))
	}
	sb.WriteString("ET\n")
	return sb.String()
}

// Escape makes a string safe between the brackets of a PDF string.
func Escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(s)
}

// Page describes one page of Simple.
type Page struct {
	W, H    float64 // 595 by 842 when zero
	Rotate  int
	Crop    [4]float64 // a crop box, unless all zero
	Content string     // operators, see Text
	Annots  []string   // annotation dictionaries, in which %PAGE% is the page
}

// Simple builds a file of pages with a Helvetica font, and returns the
// builder with the numbers of the catalog, of the pages and of the first
// free object, so that a test can add to it before it asks for the bytes.
// The catalog is written by the caller with Catalog.
type Simple struct {
	*Builder
	Root  int
	Pages []int // object numbers
	tree  int
	extra string
}

// NewSimple makes the pages.
func NewSimple(pages ...Page) *Simple {
	s := &Simple{Builder: &Builder{}}
	font := s.Add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	bold := s.Add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	s.tree = s.Reserve()
	s.Root = s.Reserve()
	var kids []string
	for _, p := range pages {
		if p.W == 0 {
			p.W, p.H = 595, 842
		}
		content := s.Stream("", p.Content)
		num := s.Reserve()
		var annots []string
		for _, a := range p.Annots {
			annots = append(annots, fmt.Sprintf("%d 0 R", s.Add(strings.ReplaceAll(a, "%PAGE%", fmt.Sprintf("%d 0 R", num)))))
		}
		dict := fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %g %g] /Contents %d 0 R"+
			" /Resources << /Font << /F1 %d 0 R /F2 %d 0 R >> >>", s.tree, p.W, p.H, content, font, bold)
		if p.Rotate != 0 {
			dict += fmt.Sprintf(" /Rotate %d", p.Rotate)
		}
		if p.Crop != [4]float64{} {
			dict += fmt.Sprintf(" /CropBox [%g %g %g %g]", p.Crop[0], p.Crop[1], p.Crop[2], p.Crop[3])
		}
		if len(annots) > 0 {
			dict += " /Annots [" + strings.Join(annots, " ") + "]"
		}
		s.Set(num, dict+" >>")
		s.Pages = append(s.Pages, num)
		kids = append(kids, fmt.Sprintf("%d 0 R", num))
	}
	s.Set(s.tree, fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(kids), strings.Join(kids, " ")))
	return s
}

// Catalog adds entries to the catalog, such as "/Outlines 12 0 R".
func (s *Simple) Catalog(entries string) { s.extra += " " + entries }

// Ref writes a reference to an object.
func (s *Simple) Ref(num int) string { return fmt.Sprintf("%d 0 R", num) }

// Bytes returns the file.
func (s *Simple) Bytes() []byte {
	s.Set(s.Root, fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R%s >>", s.tree, s.extra))
	info := s.Add("<< /Title (pdf4win sample) /Author (pdf4win) /Subject (A test document)" +
		" /CreationDate (D:20261203120000+01'00') >>")
	return s.Builder.Bytes(s.Root, info)
}

// Sample is a document of four pages with a bit of everything pdf4win shows:
// text, a rotated page, a cropped page, links, bookmarks, page labels, a
// named destination, annotations and a form.
func Sample() []byte {
	title := func(text string) string {
		return fmt.Sprintf("BT /F2 28 Tf 72 740 Td (%s) Tj ET\n", Escape(text))
	}
	lorem := []string{
		"pdf4win shows PDF files and books in a window of its own.",
		"This sample has four pages: this one, a page that lies on its side,",
		"a page with a form and a page that is cut to a smaller size.",
		"",
		"The quick brown fox jumps over the lazy dog. Pack my box with five",
		"dozen liquor jugs. How vexingly quick daft zebras jump!",
	}
	s := NewSimple(
		Page{
			Content: title("pdf4win sample") + Text(72, 690, 12, lorem...) +
				"0 0 1 rg " + Text(72, 560, 12, "Go to the form on page 3", "Open the project page"),
			Annots: []string{
				"<< /Type /Annot /Subtype /Link /Rect [72 556 210 572] /Border [0 0 0] /Dest (form) >>",
				"<< /Type /Annot /Subtype /Link /Rect [72 539 200 555] /Border [0 0 0]" +
					" /A << /S /URI /URI (https://github.com/mevdschee/pdf4win) >> >>",
				"<< /Type /Annot /Subtype /Highlight /Rect [72 686 380 702] /C [1 0.9 0]" +
					" /QuadPoints [72 702 380 702 72 686 380 686] /Contents (A highlight) /T (Maurits)" +
					" /M (D:20261203130000Z) /P %PAGE% >>",
			},
		},
		Page{
			Rotate:  90,
			Content: title("A page on its side") + Text(72, 690, 12, "This page is turned a quarter by the file itself."),
		},
		Page{
			Content: title("A form") + Text(72, 690, 12, "Name:", "", "", "Newsletter:", "", "", "Country:"),
			Annots: []string{
				"<< /Type /Annot /Subtype /Widget /FT /Tx /T (name) /V (Ada) /Rect [160 682 400 704]" +
					" /DA (/F1 12 Tf 0 g) /F 4 /MK << /BC [0.5 0.5 0.5] >> /P %PAGE% >>",
				"<< /Type /Annot /Subtype /Widget /FT /Btn /T (newsletter) /V /Off /AS /Off /Rect [160 632 176 648]" +
					" /F 4 /MK << /BC [0.5 0.5 0.5] /CA (4) >> /P %PAGE% >>",
				"<< /Type /Annot /Subtype /Widget /FT /Ch /Ff 131072 /T (country) /V (Netherlands)" +
					" /Opt [(Belgium) (Germany) (Netherlands)] /Rect [160 580 400 602] /DA (/F1 12 Tf 0 g) /F 4 /P %PAGE% >>",
				"<< /Type /Annot /Subtype /Text /Rect [420 682 440 702] /Contents (Fill this in) /T (Maurits) /C [1 0.8 0] /P %PAGE% >>",
			},
		},
		Page{
			Crop:    [4]float64{50, 300, 450, 800},
			Content: title("A cropped page") + Text(72, 690, 12, "Only a part of this page is shown."),
		},
	)
	// Bookmarks: two at the top, the second with a child.
	outlines := s.Reserve()
	first, second, child := s.Reserve(), s.Reserve(), s.Reserve()
	s.Set(outlines, fmt.Sprintf("<< /Type /Outlines /First %d 0 R /Last %d 0 R /Count 2 >>", first, second))
	s.Set(first, fmt.Sprintf("<< /Title (Introduction) /Parent %d 0 R /Next %d 0 R /Dest [%d 0 R /XYZ 72 770 0] >>",
		outlines, second, s.Pages[0]))
	s.Set(second, fmt.Sprintf("<< /Title (Other pages) /Parent %d 0 R /Prev %d 0 R /First %d 0 R /Last %d 0 R /Count 1"+
		" /Dest [%d 0 R /Fit] >>", outlines, first, child, child, s.Pages[1]))
	s.Set(child, fmt.Sprintf("<< /Title (The form) /Parent %d 0 R /Dest [%d 0 R /XYZ 72 720 0] >>", second, s.Pages[2]))
	// The widgets of page 3 are its first three annotations, which follow
	// the content stream and the page object.
	w := s.Pages[2] + 1
	s.Catalog(fmt.Sprintf("/Outlines %d 0 R /PageMode /UseOutlines", outlines))
	s.Catalog("/PageLabels << /Nums [0 << /S /r >> 2 << /S /D >>] >>")
	s.Catalog(fmt.Sprintf("/Names << /Dests << /Names [(form) [%d 0 R /XYZ 72 720 0]] >> >>", s.Pages[2]))
	s.Catalog(fmt.Sprintf("/AcroForm << /Fields [%d 0 R %d 0 R %d 0 R] /NeedAppearances true"+
		" /DA (/F1 12 Tf 0 g) /DR << /Font << /F1 1 0 R >> >> >>", w, w+1, w+2))
	return s.Bytes()
}
