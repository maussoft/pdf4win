package main

import (
	"image"

	asposepdf "github.com/aspose-pdf-foss/aspose-pdf-foss-for-go"
)

// asposeDoc reads with the renderer that Aspose.PDF FOSS has of its own.
// pdf4win uses that library to write; this is its read side as a fallback.
type asposeDoc struct{ doc *asposepdf.Document }

func openAspose(path string) (Reader, error) {
	d, err := asposepdf.Open(path)
	if err != nil {
		return nil, err
	}
	return asposeDoc{d}, nil
}

func (d asposeDoc) NumPages() int { return d.doc.PageCount() }

func (d asposeDoc) PageSize(page int) (w, h float64) {
	p, err := d.doc.Page(page + 1)
	if err != nil {
		return 0, 0
	}
	size, err := p.Size()
	if err != nil {
		return 0, 0
	}
	// Size is that of the media box; a page that is turned a quarter is
	// shown on its side.
	if r := int(p.Rotation()); r%180 != 0 {
		return size.Height, size.Width
	}
	return size.Width, size.Height
}

func (d asposeDoc) Render(page int, dpi float64) (*image.RGBA, error) {
	if w, h := d.PageSize(page); pixels(w, dpi/72)*pixels(h, dpi/72) > maxPixels {
		return nil, errTooLarge
	}
	img, err := d.doc.RenderImage(page+1, asposepdf.RenderOptions{DPI: dpi})
	if err != nil {
		return nil, err
	}
	return toRGBA(img), nil
}

// Close does nothing: the library keeps no file open.
func (d asposeDoc) Close() error { return nil }
