package main

import (
	"image"
	"image/png"
	"os"
)

// The difference between a page and its reference picture is one number:
// both are made gray and averaged down to a grid of gridSize by gridSize
// cells, and the score is the mean of the absolute differences of the cells,
// from 0 (the same) to 255 (white against black). The grid makes the score
// blind to what does not matter, a pixel more or less at an edge and the
// way a library smooths its lines, while a missing picture, a wrong font or
// text in another place still count. A page of text is mostly white, so a
// page that stays blank scores only as much as the reference has ink; that
// number, the ink of the reference, is kept next to the score to tell a
// small difference from an empty page.
const gridSize = 128

// grid averages a picture down to gridSize by gridSize cells of gray.
func grid(img *image.RGBA) []float64 {
	const n = gridSize
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	cells := make([]float64, n*n)
	if w == 0 || h == 0 {
		return cells
	}
	if w < n || h < n {
		// Smaller than the grid: every cell takes the pixel under it.
		for cy := 0; cy < n; cy++ {
			for cx := 0; cx < n; cx++ {
				cells[cy*n+cx] = gray(img, cx*w/n, cy*h/n)
			}
		}
		return cells
	}
	count := make([]int, n*n)
	for y := 0; y < h; y++ {
		row := (y * n / h) * n
		for x := 0; x < w; x++ {
			c := row + x*n/w
			cells[c] += gray(img, x, y)
			count[c]++
		}
	}
	for i := range cells {
		cells[i] /= float64(count[i])
	}
	return cells
}

// gray is the brightness of a pixel on white paper, from 0 to 255.
func gray(img *image.RGBA, x, y int) float64 {
	p := img.Pix[y*img.Stride+x*4:]
	a := int(p[3])
	// The colours are multiplied by the alpha already; the rest is paper.
	r, g, b := int(p[0])+255-a, int(p[1])+255-a, int(p[2])+255-a
	return float64(299*r+587*g+114*b) / 1000
}

// difference is the score of a page against its reference, with the ink of
// the reference: the score that a blank page would have.
func difference(page, ref *image.RGBA) (diff, ink float64) {
	a, b := grid(page), grid(ref)
	for i := range a {
		d := a[i] - b[i]
		if d < 0 {
			d = -d
		}
		diff += d
		ink += 255 - b[i]
	}
	return diff / float64(len(a)), ink / float64(len(a))
}

// blank reports whether a page has nothing on it.
func blank(img *image.RGBA) bool {
	b := img.Bounds()
	for y := 0; y < b.Dy(); y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+b.Dx()*4]
		for i := 0; i < len(row); i += 4 {
			if row[i+3] != 0 && (row[i] < 250 || row[i+1] < 250 || row[i+2] < 250) {
				return false
			}
		}
	}
	return true
}

func readPNG(path string) (*image.RGBA, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	return toRGBA(img), nil
}

func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
