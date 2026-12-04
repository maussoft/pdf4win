package aspose

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math"

	asposepdf "github.com/aspose-pdf-foss/aspose-pdf-foss-for-go"
	xdraw "golang.org/x/image/draw"

	"github.com/mevdschee/pdf4win/internal/engine"
)

func init() {
	engine.RegisterMaker(engine.Maker{Pictures: fromPictures, Compress: compress})
}

// fromPictures makes a document with a page for every picture.
func fromPictures(list []engine.Picture) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("the pictures cannot be used: %v", r)
		}
	}()
	if len(list) == 0 {
		return nil, errors.New("there are no pictures")
	}
	var doc *asposepdf.Document
	for i, p := range list {
		if !(p.Page.W >= 1 && p.Page.H >= 1) {
			return nil, errors.New("the page has no size")
		}
		if i == 0 {
			doc = asposepdf.NewDocument(p.Page.W, p.Page.H)
		} else if err := doc.InsertBlankPage(i+1, p.Page.W, p.Page.H); err != nil {
			return nil, err
		}
		page, err := doc.Page(i + 1)
		if err != nil {
			return nil, err
		}
		at := asposepdf.Rectangle{LLX: p.At.X0, LLY: p.Page.H - p.At.Y1, URX: p.At.X1, URY: p.Page.H - p.At.Y0}
		if err := page.AddImageFromStream(bytes.NewReader(p.Data), at); err != nil {
			return nil, err
		}
	}
	return save(doc, false)
}

// compress writes a file again as a whole: without what nothing refers to,
// with equal parts once and with the small objects packed together. With
// c.DPI the pictures are made smaller as well.
//
// The library can do that itself, but it is not careful enough: it drops the
// mask of a JPEG that is partly transparent, takes a scan in black and white
// for one in grey and does not look whether the result is smaller.
func compress(data []byte, password string, c engine.Compression) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("the document cannot be compressed: %v", r)
		}
	}()
	doc, err := open(data, password)
	if err != nil {
		return nil, err
	}
	if c.DPI > 0 {
		shrinkPictures(doc, c)
	}
	o := asposepdf.DefaultOptimizationOptions()
	o.SubsetFonts = c.Fonts
	if _, err := doc.Optimize(o); err != nil {
		return nil, err
	}
	return save(doc, false)
}

// kind is what is known of a picture without reading it. Pictures of one kind
// may be the same one in several places; the library does not tell.
type kind struct {
	w, h, bpc int
	space     asposepdf.ImageColorSpace
	format    asposepdf.ImageFormat
}

func kindOf(p *asposepdf.ImageInfo) kind {
	return kind{p.Width, p.Height, p.BPC, p.ColorSpace, p.Format}
}

const (
	minPixels = 100 * 100 // smaller pictures are left alone
	maxTries  = 10        // of one kind without a gain, such as a logo on every page
)

func shrinkPictures(doc *asposepdf.Document, c engine.Compression) {
	// A picture that is used in several places keeps the pixels for the
	// largest of them.
	dpi := map[kind]float64{}
	pages := doc.Pages()
	for _, p := range pages {
		infos, err := p.ImageInfos()
		if err != nil {
			continue
		}
		for i := range infos {
			in := &infos[i]
			if in.Inline || in.PageWidth <= 0 || in.PageHeight <= 0 {
				continue
			}
			d := min(float64(in.Width)/in.PageWidth, float64(in.Height)/in.PageHeight) * 72
			if was, ok := dpi[kindOf(in)]; !ok || d < was {
				dpi[kindOf(in)] = d
			}
		}
	}
	done := map[[32]byte]bool{}
	vain := map[kind]int{}
	for i, p := range pages {
		if c.Keep[i] {
			continue
		}
		infos, err := p.ImageInfos()
		if err != nil {
			continue
		}
		for j := range infos {
			in := &infos[j]
			k := kindOf(in)
			d, known := dpi[k]
			if in.Inline || !known || in.BPC != 8 || in.Width*in.Height < minPixels || in.Width > maxPixels/in.Height || vain[k] >= maxTries {
				continue
			}
			small := smaller(in, d, c, done)
			if small == nil {
				vain[k]++
				continue
			}
			if in.ReplaceFromStream(bytes.NewReader(small)) == nil {
				done[sha256.Sum256(small)] = true
				vain[k] = 0
			}
		}
	}
}

// maxPixels is the largest picture that is read, in pixels.
const maxPixels = 1 << 27

// smaller returns a picture as a smaller JPEG file, or nil when it has to
// stay as it is. Left alone are pictures in black and white, which are small
// already, with a palette, which are drawings, in the colours of a printing
// press, and with transparent parts.
func smaller(in *asposepdf.ImageInfo, dpi float64, c engine.Compression, done map[[32]byte]bool) []byte {
	switch in.ColorSpace {
	case asposepdf.ColorSpaceDeviceRGB, asposepdf.ColorSpaceDeviceGray, asposepdf.ColorSpaceICCBased:
	default:
		return nil
	}
	scale := min(1, c.DPI/dpi)
	if scale > 0.8 {
		scale = 1 // not worth the blur
	}
	got, err := in.Extract()
	if err != nil || done[sha256.Sum256(got.Data)] {
		return nil
	}
	var img image.Image
	if got.Format == asposepdf.ImageFormatJPEG {
		img, err = jpeg.Decode(bytes.NewReader(got.Data))
	} else if in.Format == asposepdf.ImageFormatJPEG {
		return nil // a JPEG that does not come out as one has a mask or a colour profile
	} else {
		img, err = png.Decode(bytes.NewReader(got.Data))
	}
	if err != nil {
		return nil
	}
	b := img.Bounds()
	if b.Dx() != in.Width || b.Dy() != in.Height {
		return nil
	}
	_, gray := img.(*image.Gray)
	switch m := img.(type) {
	case *image.CMYK:
		return nil
	case interface{ Opaque() bool }:
		if !m.Opaque() {
			return nil
		}
	}
	if gray && in.ColorSpace == asposepdf.ColorSpaceDeviceRGB || !gray && in.ColorSpace == asposepdf.ColorSpaceDeviceGray {
		return nil // a colour space that the library does not know, such as one ink
	}
	if scale < 1 {
		to := image.Rect(0, 0, max(1, int(math.Round(float64(b.Dx())*scale))), max(1, int(math.Round(float64(b.Dy())*scale))))
		if gray {
			dst := image.NewGray(to)
			xdraw.CatmullRom.Scale(dst, to, img, b, xdraw.Src, nil)
			img = dst
		} else {
			dst := image.NewRGBA(to)
			xdraw.CatmullRom.Scale(dst, to, img, b, xdraw.Src, nil)
			img = dst
		}
	}
	var out bytes.Buffer
	if jpeg.Encode(&out, img, &jpeg.Options{Quality: c.Quality}) != nil {
		return nil
	}
	// A picture that was not stored as JPEG can be a drawing or a picture of
	// a screen, which get stains. Those hardly gain, unlike a photo.
	most := 0.8
	if got.Format != asposepdf.ImageFormatJPEG {
		most = 0.5
	}
	if float64(out.Len()) > most*float64(len(got.Data)) {
		return nil
	}
	return out.Bytes()
}
