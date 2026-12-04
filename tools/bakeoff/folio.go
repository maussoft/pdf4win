package main

import (
	"image"

	"github.com/mevdschee/pdf4win/internal/engine"
	_ "github.com/mevdschee/pdf4win/internal/folio" // registers folio with the engine
)

// folioDoc reads with folio, through the adapter and the interface that
// pdf4win itself uses, so the bake-off measures what the program does.
type folioDoc struct{ doc engine.Document }

func openFolio(path string) (Reader, error) {
	d, err := engine.Open(path, "")
	if err != nil {
		return nil, err
	}
	return folioDoc{d}, nil
}

func (d folioDoc) NumPages() int { return d.doc.NumPages() }

func (d folioDoc) PageSize(page int) (w, h float64) {
	size := d.doc.PageSize(page)
	return size.W, size.H
}

func (d folioDoc) Render(page int, dpi float64) (*image.RGBA, error) {
	size := d.doc.PageSize(page)
	zoom := dpi / 72
	w, h := pixels(size.W, zoom), pixels(size.H, zoom)
	if w*h > maxPixels {
		return nil, errTooLarge
	}
	// One tile that covers the page.
	t := engine.Tile{W: w, H: h, Stride: w * 4, Pix: make([]byte, w*h*4)}
	if err := d.doc.Render(page, zoom, 0, &t); err != nil {
		return nil, err
	}
	// A tile is blue, green, red and a byte that is not used.
	for i := 0; i < len(t.Pix); i += 4 {
		t.Pix[i], t.Pix[i+2], t.Pix[i+3] = t.Pix[i+2], t.Pix[i], 0xFF
	}
	return &image.RGBA{Pix: t.Pix, Stride: t.Stride, Rect: image.Rect(0, 0, w, h)}, nil
}

func (d folioDoc) Close() error { return d.doc.Close() }
