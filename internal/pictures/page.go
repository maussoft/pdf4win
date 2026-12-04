package pictures

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"sort"

	xdraw "golang.org/x/image/draw"

	"github.com/mevdschee/pdf4win/internal/engine"
)

// The sides of a sheet of A4, in points.
const a4Short, a4Long = 595.28, 841.89

// ForPage makes a picture file ready to be a page of a PDF file. A JPEG file
// goes in as it is, without what the camera wrote in it, such as the place
// where the photo was taken. Other pictures are written again.
func ForPage(data []byte) (engine.Picture, error) {
	if !isPicture(data) {
		return engine.Picture{}, engine.ErrUnsupported
	}
	var p picture
	if err := p.measure(data); err != nil {
		return engine.Picture{}, err
	}
	out := engine.Picture{Size: pageSize(p.size())}
	c, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return out, err
	}
	if format == "jpeg" && p.orient == 1 && (c.ColorModel == color.YCbCrModel || c.ColorModel == color.GrayModel) {
		// Reading it tells whether it is whole.
		if _, err := jpeg.Decode(bytes.NewReader(data)); err != nil {
			return out, err
		}
		if bare, ok := withoutExif(data); ok {
			out.Data = bare
			return out, nil
		}
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return out, err
	}
	if p.orient != 1 {
		w, h := p.size()
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		xdraw.NearestNeighbor.Transform(dst, place(&p, img.Bounds().Min, 1, 0, 0, 0), img, img.Bounds(), xdraw.Src, nil)
		img = dst
	}
	var buf bytes.Buffer
	opaque, ok := img.(interface{ Opaque() bool })
	switch photo := format == "jpeg" || format == "webp" || format == "jp2" || format == "j2c"; {
	case photo && (!ok || opaque.Opaque()):
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92})
	default:
		if _, gray := img.(*image.Gray); !gray {
			// One kind of picture that the write side is sure to know.
			dst := image.NewNRGBA(image.Rect(0, 0, img.Bounds().Dx(), img.Bounds().Dy()))
			draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Src)
			img = dst
		}
		err = png.Encode(&buf, img)
	}
	out.Data = buf.Bytes()
	return out, err
}

// pageSize is the size of the page for a picture of w by h pixels: as large
// as fits on A4, standing or lying as the picture does. A small picture does
// not become larger than it is on the screen.
func pageSize(w, h int) engine.Size {
	fw, fh := float64(w), float64(h)
	sheetW, sheetH := a4Short, a4Long
	if w > h {
		sheetW, sheetH = sheetH, sheetW
	}
	scale := min(sheetW/fw, sheetH/fh, pointsPerPixel)
	return engine.Size{W: max(fw*scale, 3), H: max(fh*scale, 3)} // 3 points is the least that a page may have
}

// withoutExif returns a JPEG file without the notes in it: only the parts
// that the picture needs.
func withoutExif(b []byte) ([]byte, bool) {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return nil, false
	}
	out := []byte{0xFF, 0xD8}
	for i := 2; i+2 <= len(b); {
		if b[i] != 0xFF {
			return nil, false
		}
		marker := b[i+1]
		if marker == 0xD9 { // the end; a phone may put another picture after it
			return append(out, 0xFF, 0xD9), true
		}
		if marker == 0xFF { // filling
			i++
			continue
		}
		if i+4 > len(b) {
			return nil, false
		}
		n := int(b[i+2])<<8 | int(b[i+3])
		if n < 2 || i+2+n > len(b) {
			return nil, false
		}
		// APP0 and APP14 say how the colours are stored; the other ones and
		// the comments are notes.
		if app := marker >= 0xE0 && marker <= 0xEF; !(app && marker != 0xE0 && marker != 0xEE) && marker != 0xFE {
			out = append(out, b[i:i+2+n]...)
		}
		i += 2 + n
		if marker == 0xDA { // the picture itself, up to the next marker
			from := i
			for i+1 < len(b) && (b[i] != 0xFF || b[i+1] == 0 || b[i+1] >= 0xD0 && b[i+1] <= 0xD7) {
				i++
			}
			out = append(out, b[from:min(i, len(b))]...)
		}
	}
	return nil, false
}

// PDF makes a PDF file of one page of a picture file.
func PDF(file []byte) ([]byte, error) {
	p, err := ForPage(file)
	if err != nil {
		return nil, err
	}
	return engine.FromPictures([]engine.Picture{p})
}

// Is reports whether the name of a file is that of a picture.
func Is(name string) bool { return pictureName(filepath.Base(name)) }

// Sort puts files in the order of their names, with "page2" before "page10".
func Sort(files []string) {
	sort.SliceStable(files, func(i, j int) bool { return natural(filepath.Base(files[i]), filepath.Base(files[j])) })
}
