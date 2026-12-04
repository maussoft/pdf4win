package folio

import (
	"github.com/gen2brain/folio/doc"
	"github.com/gen2brain/folio/gfx"
	"github.com/gen2brain/folio/html"
	"github.com/gen2brain/folio/pdf"
	"github.com/gen2brain/folio/raster"
	"github.com/mevdschee/pdf4win/internal/engine"
)

func rect(r raster.Rect) engine.Rect {
	return engine.Rect{X0: float64(r.X0), Y0: float64(r.Y0), X1: float64(r.X1), Y1: float64(r.Y1)}
}

func point(p raster.Point) engine.Point { return engine.Point{X: float64(p.X), Y: float64(p.Y)} }

// Text returns the text of a page. folio hands it over in the space of the
// page as it is shown, so the boxes are used as they are.
func (d *document) Text(i int) (*engine.Text, error) {
	d.layout.RLock()
	defer d.layout.RUnlock()
	if d.closed {
		return nil, errClosed
	}
	p, err := d.page(i)
	if err != nil {
		return nil, err
	}
	tp, err := p.StructuredText()
	if tp == nil {
		return &engine.Text{}, err
	}
	return convertText(tp), nil
}

func convertText(tp *gfx.TextPage) *engine.Text {
	out := &engine.Text{}
	for _, b := range tp.Blocks {
		if len(b.Lines) == 0 {
			continue
		}
		block := engine.Block{Box: rect(b.Bounds), Lines: make([]engine.TextLine, 0, len(b.Lines))}
		for _, l := range b.Lines {
			if len(l.Chars) == 0 {
				continue
			}
			line := engine.TextLine{Box: rect(l.Bounds), Chars: make([]engine.Char, len(l.Chars))}
			for j, c := range l.Chars {
				line.Chars[j] = engine.Char{Rune: c.Rune, Box: rect(c.Quad.Bounds())}
			}
			block.Lines = append(block.Lines, line)
		}
		if len(block.Lines) > 0 {
			out.Blocks = append(out.Blocks, block)
		}
	}
	return out
}

func (d *document) Links(i int) []engine.Link {
	d.layout.RLock()
	defer d.layout.RUnlock()
	if d.closed {
		return nil
	}
	p, err := d.page(i)
	if err != nil {
		return nil
	}
	if pp, ok := p.(pdfPage); ok {
		src := pp.Page.Links()
		out := make([]engine.Link, 0, len(src))
		for _, l := range src {
			link := engine.Link{Rect: rect(l.Rect).Normalized(), URI: l.URI, Page: l.Page}
			if l.Page >= 0 {
				link.At = d.destPoint(l.Page, l.Point)
			}
			if link.URI != "" || link.Page >= 0 {
				out = append(out, link)
			}
		}
		return out
	}
	src := p.Links()
	out := make([]engine.Link, 0, len(src))
	for _, l := range src {
		if l.URI != "" || l.Page >= 0 {
			out = append(out, engine.Link{Rect: rect(l.Rect).Normalized(), URI: l.URI, Page: l.Page})
		}
	}
	return out
}

// destPoint turns the place a link or a bookmark leads to, which a PDF
// gives in the space of its page with y going up, into the space of the
// page as it is shown. A place that the file leaves open is the top left.
func (d *document) destPoint(i int, p raster.Point) engine.Point {
	if d.pdf == nil || i < 0 || i >= len(d.sizes) {
		return engine.Point{}
	}
	pg, err := d.pdf.Page(i)
	if err != nil {
		return engine.Point{}
	}
	at := point(pg.Matrix(72).Apply(p))
	size := d.sizes[i]
	if p.X == 0 && p.Y == 0 { // not given
		return engine.Point{}
	}
	at.X = max(0, min(at.X, size.W))
	at.Y = max(0, min(at.Y, size.H))
	return at
}

func (d *document) Outline() []engine.Outline {
	d.layout.RLock()
	defer d.layout.RUnlock()
	if d.pdf != nil {
		return d.pdfOutline(d.pdf.Outline(), 0)
	}
	if d.book != nil {
		return d.bookOutline(d.book.Outline(), 0)
	}
	return nil
}

// maxOutlineDepth stops a bookmarks tree that goes around in circles.
const maxOutlineDepth = 32

func (d *document) pdfOutline(src []pdf.Outline, depth int) []engine.Outline {
	if len(src) == 0 || depth > maxOutlineDepth {
		return nil
	}
	out := make([]engine.Outline, len(src))
	for i, o := range src {
		out[i] = engine.Outline{Title: o.Title, Page: o.Page, URI: o.URI, Open: o.Open,
			Children: d.pdfOutline(o.Children, depth+1)}
		if o.Page >= 0 {
			out[i].At = d.destPoint(o.Page, o.Point)
		}
	}
	return out
}

func (d *document) bookOutline(src []html.Outline, depth int) []engine.Outline {
	if len(src) == 0 || depth > maxOutlineDepth {
		return nil
	}
	out := make([]engine.Outline, len(src))
	for i, o := range src {
		out[i] = engine.Outline{Title: o.Title, Page: d.book.PageOf(o.Path, o.Fragment), Open: depth == 0,
			Children: d.bookOutline(o.Children, depth+1)}
	}
	return out
}

func (d *document) Labels() []string {
	if d.pdf == nil {
		return nil
	}
	labels := d.pdf.PageLabels()
	if len(labels) != d.pdf.NumPages() {
		return nil
	}
	return labels
}

func (d *document) Meta() engine.Meta {
	switch {
	case d.pdf != nil:
		m := d.pdf.Metadata()
		return engine.Meta{Title: m.Title, Author: m.Author, Subject: m.Subject, Keywords: m.Keywords,
			Creator: m.Creator, Producer: m.Producer, Created: m.Created, Modified: m.Modified}
	case d.book != nil:
		var m doc.Metadata = bookMeta(d.book)
		return engine.Meta{Title: m.Title, Author: m.Author, Created: m.Created, Modified: m.Modified}
	}
	m := d.doc.Metadata()
	return engine.Meta{Title: m.Title, Author: m.Author}
}

func bookMeta(b *html.Document) doc.Metadata {
	m := b.Metadata()
	return doc.Metadata{Title: m.Title, Author: m.Author, Created: m.Created, Modified: m.Modified}
}
