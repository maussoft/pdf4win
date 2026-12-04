package main

import (
	"image"
	"os"

	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/render"
)

// kitDoc reads with go-pdfkit: its reader module for the file and its render
// module for the pages.
type kitDoc struct{ doc *reader.Document }

func openPdfkit(path string) (Reader, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	d, err := reader.Open(data)
	if err != nil {
		return nil, err
	}
	return kitDoc{d}, nil
}

func (d kitDoc) NumPages() int { return d.doc.PageCount() }

// PageSize reads the box of the page from its dictionary, as the library
// has no call for it: the crop box, or else the media box, turned by Rotate.
func (d kitDoc) PageSize(page int) (w, h float64) {
	dict, err := d.doc.Page(page + 1)
	if err != nil {
		return 0, 0
	}
	box, ok := d.box(dict, "CropBox")
	if !ok {
		if box, ok = d.box(dict, "MediaBox"); !ok {
			return 0, 0
		}
	}
	w, h = box[2]-box[0], box[3]-box[1]
	if w < 0 {
		w = -w
	}
	if h < 0 {
		h = -h
	}
	if o, err := d.doc.Resolve(dict.Get("Rotate")); err == nil {
		if turn, ok := reader.ToInt(o); ok && turn%180 != 0 {
			w, h = h, w
		}
	}
	return w, h
}

func (d kitDoc) box(dict reader.Dict, name reader.Name) (box [4]float64, ok bool) {
	o, err := d.doc.Resolve(dict.Get(name))
	if err != nil {
		return box, false
	}
	a, ok := reader.ToArray(o)
	if !ok || len(a) != 4 {
		return box, false
	}
	for i := range a {
		v, err := d.doc.Resolve(a[i])
		if err != nil {
			return box, false
		}
		if box[i], ok = reader.ToFloat(v); !ok {
			return box, false
		}
	}
	return box, true
}

func (d kitDoc) Render(page int, dpi float64) (*image.RGBA, error) {
	img, err := render.Page(d.doc, page+1, render.Options{DPI: dpi, MaxPixels: maxPixels})
	if err != nil {
		return nil, err
	}
	// The picture is on opaque white, so its bytes are those of an RGBA.
	return toRGBA(img.ToNRGBA()), nil
}

// Close does nothing: the file was read into memory.
func (d kitDoc) Close() error { return nil }
