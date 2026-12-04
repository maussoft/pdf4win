package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	stdjpeg "image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	overkill "github.com/0verkilll/jpeg"
	forkjpeg "github.com/go-images/jpeg"
	"github.com/go-images/jpeg2000"
	jxl "github.com/kpfaulkner/jxl-go"
	"github.com/mevdschee/pdf4win/internal/testpdf"
)

// The JPEG part of the bake-off, behind the flag -jpeg. The plan has a table
// of the kinds of JPEG that pdf4win should open, with for each the Go
// library that might decode it. This decodes a sample of every kind with
// every candidate, and puts the same sample in a PDF file to see what the
// three readers make of it there.
//
// The samples are made here, out of one drawn picture, with the encoders
// that are installed: convert of ImageMagick, ffmpeg, cjxl, cjpeg and
// JxrEncApp. A kind that nothing on the machine can write is said to be
// missing; sample files of it can be named on the command line. The
// JPEG 2000 files in the test data of folio are added when they are found.
//
// A decoder that returns a picture is not believed on its word: the picture
// is compared with what a decoder that is not a candidate makes of the same
// sample (convert, ffmpeg or djxl), pixel by pixel.

// sample is one file to decode.
type sample struct {
	Name   string
	Family string // "jpeg", "jls", "jp2", "jxl" or "jxr"
	From   string // how it got here
	Data   []byte
}

// recipe is how a sample is made: commands in which {src} is the source
// picture as a PNG file, {tmp} a file to use in between and {out} the
// sample.
type recipe struct {
	Name, Family string
	Steps        [][]string
}

var recipes = []recipe{
	{"baseline.jpg", "jpeg", [][]string{{"convert", "{src}", "-quality", "90", "{out}"}}},
	{"progressive.jpg", "jpeg", [][]string{{"convert", "{src}", "-quality", "90", "-interlace", "JPEG", "{out}"}}},
	{"gray.jpg", "jpeg", [][]string{{"convert", "{src}", "-colorspace", "Gray", "-quality", "90", "{out}"}}},
	{"cmyk.jpg", "jpeg", [][]string{{"convert", "{src}", "-colorspace", "CMYK", "-quality", "90", "{out}"}}},
	{"arithmetic.jpg", "jpeg", [][]string{{"convert", "{src}", "{tmp}.ppm"}, {"cjpeg", "-arithmetic", "-outfile", "{out}", "{tmp}.ppm"}}},
	{"12-bit.jpg", "jpeg", [][]string{{"convert", "{src}", "{tmp}.ppm"}, {"cjpeg", "-precision", "12", "-outfile", "{out}", "{tmp}.ppm"}}},
	{"lossless.jpg", "jpeg", [][]string{{"ffmpeg", "-loglevel", "error", "-y", "-i", "{src}", "-c:v", "ljpeg", "-pix_fmt", "yuvj444p", "-f", "image2", "{out}"}}},
	{"jpeg-ls.jls", "jls", [][]string{{"ffmpeg", "-loglevel", "error", "-y", "-i", "{src}", "-c:v", "jpegls", "-f", "image2", "{out}"}}},
	{"lossless.jp2", "jp2", [][]string{{"convert", "{src}", "{out}"}}},
	{"lossy.jp2", "jp2", [][]string{{"convert", "{src}", "-quality", "40", "{out}"}}},
	{"lossy.j2k", "jp2", [][]string{{"convert", "{src}", "-quality", "40", "{out}"}}},
	{"lossless.jxl", "jxl", [][]string{{"cjxl", "{src}", "{out}", "-d", "0"}}},
	{"lossy.jxl", "jxl", [][]string{{"cjxl", "{src}", "{out}", "-d", "1"}}},
	{"jpeg-xr.jxr", "jxr", [][]string{{"convert", "{src}", "bmp3:{tmp}.bmp"}, {"JxrEncApp", "-i", "{tmp}.bmp", "-o", "{out}"}}},
}

// referees are the programs that say what a sample looks like, by family,
// in the order they are tried. {in} is the sample and {png} what they write.
var referees = map[string][][][]string{
	"jpeg": {
		{{"convert", "{in}", "-depth", "8", "{png}"}},
		{{"ffmpeg", "-loglevel", "error", "-y", "-i", "{in}", "-frames:v", "1", "{png}"}},
	},
	"jls": {{{"ffmpeg", "-loglevel", "error", "-y", "-i", "{in}", "-frames:v", "1", "{png}"}}},
	"jp2": {{{"convert", "{in}", "-depth", "8", "{png}"}}},
	"jxl": {{{"djxl", "{in}", "{png}"}}},
	"jxr": {{{"JxrDecApp", "-i", "{in}", "-o", "{in}.bmp"}, {"convert", "{in}.bmp", "{png}"}}},
}

// decoder is a Go library that might decode a family.
type decoder struct {
	Name     string
	Families string
	Decode   func(data []byte) (image.Image, error)
}

func decodeWith(fn func(io.Reader) (image.Image, error)) func([]byte) (image.Image, error) {
	return func(data []byte) (image.Image, error) { return fn(bytes.NewReader(data)) }
}

var decoders = []decoder{
	{"image/jpeg of Go", "jpeg", decodeWith(stdjpeg.Decode)},
	{"go-images/jpeg", "jpeg", decodeWith(forkjpeg.Decode)},
	{"0verkilll/jpeg", "jpeg jls jp2 jxl jxr", decodeWith(overkill.Decode)},
	{"go-images/jpeg2000", "jp2", decodeWith(jpeg2000.Decode)},
	{"kpfaulkner/jxl-go", "jxl", decodeWith(jxl.Decode)},
}

// jpegCheck is the main function of the JPEG part.
func jpegCheck(w io.Writer, extra []string) error {
	dir, err := os.MkdirTemp("", "bakeoff-jpeg-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "source.png")
	if err := writePNG(src, sourcePicture()); err != nil {
		return err
	}

	var samples []sample
	for _, r := range recipes {
		out := filepath.Join(dir, r.Name)
		if err := runSteps(r.Steps, map[string]string{"{src}": src, "{out}": out, "{tmp}": filepath.Join(dir, "tmp")}); err != nil {
			fmt.Fprintf(w, "%s: no sample: %v\n\n", r.Name, err)
			continue
		}
		data, err := os.ReadFile(out)
		if err != nil {
			fmt.Fprintf(w, "%s: no sample: %v\n\n", r.Name, err)
			continue
		}
		samples = append(samples, sample{r.Name, r.Family, "made with " + r.Steps[len(r.Steps)-1][0], data})
	}
	for _, path := range folioSamples() {
		if data, err := os.ReadFile(path); err == nil {
			samples = append(samples, sample{"folio-" + filepath.Base(path), "jp2", "from the test data of folio", data})
		}
	}
	for _, path := range extra {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		family := familyOf(data)
		if family == "" {
			fmt.Fprintf(w, "%s: not a kind of JPEG that is known here\n\n", filepath.Base(path))
			continue
		}
		samples = append(samples, sample{filepath.Base(path), family, "a file", data})
	}

	for i, s := range samples {
		in := filepath.Join(dir, fmt.Sprintf("sample-%d%s", i, filepath.Ext(s.Name)))
		if err := os.WriteFile(in, s.Data, 0o644); err != nil {
			return err
		}
		truth, referee := refereeDecode(s.Family, in)
		fmt.Fprintf(w, "%s: %s; %s; ", s.Name, describe(s.Family, s.Data), s.From)
		if truth == nil {
			fmt.Fprintf(w, "nothing here can check it\n")
		} else {
			fmt.Fprintf(w, "checked against %s\n", referee)
		}
		for _, d := range decoders {
			if !strings.Contains(" "+d.Families+" ", " "+s.Family+" ") {
				continue
			}
			img, err := attempt(func() (image.Image, error) { return d.Decode(s.Data) })
			fmt.Fprintf(w, "  %-20s %s\n", d.Name, verdict(img, err, truth))
		}
		// The same sample as the only picture on a page of a PDF file.
		if pdf := imagePDF(s, truth); pdf != nil {
			path := filepath.Join(dir, fmt.Sprintf("sample-%d.pdf", i))
			if err := os.WriteFile(path, pdf, 0o644); err != nil {
				return err
			}
			for _, lib := range libraries {
				img, err := attempt(func() (image.Image, error) {
					doc, err := lib.Open(path)
					if err != nil {
						return nil, err
					}
					defer doc.Close()
					return doc.Render(0, 72)
				})
				fmt.Fprintf(w, "  %-20s %s\n", "in a PDF, "+lib.Name, verdict(img, err, truth))
			}
		}
		fmt.Fprintln(w)
	}
	return nil
}

// sourcePicture draws the picture that the samples are made of: smooth
// colours, which the lossy kinds keep well, with a few hard edges.
func sourcePicture() *image.RGBA {
	const w, h = 192, 128
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{uint8(40 + x), uint8(40 + y*3/2), uint8(230 - x/2 - y/2), 255}
			switch {
			case x >= 24 && x < 72 && y >= 24 && y < 56:
				c = color.RGBA{250, 250, 250, 255}
			case x >= 120 && x < 168 && y >= 72 && y < 104:
				c = color.RGBA{20, 20, 20, 255}
			case (x-96)*(x-96)+(y-64)*(y-64) < 400:
				c = color.RGBA{220, 60, 40, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

// runSteps runs commands, with the names in them filled in.
func runSteps(steps [][]string, names map[string]string) error {
	for _, step := range steps {
		if _, err := exec.LookPath(step[0]); err != nil {
			return fmt.Errorf("%s is not installed", step[0])
		}
		args := make([]string, len(step)-1)
		for i, a := range step[1:] {
			for k, v := range names {
				a = strings.ReplaceAll(a, k, v)
			}
			args[i] = a
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		out, err := exec.CommandContext(ctx, step[0], args...).CombinedOutput()
		cancel()
		if err != nil {
			return fmt.Errorf("%s: %v: %s", step[0], err, firstLine(string(out)))
		}
	}
	return nil
}

// refereeDecode returns what a sample looks like according to a program
// that is not a candidate, and the name of that program.
func refereeDecode(family, in string) (*image.RGBA, string) {
	png := in + ".referee.png"
	for _, steps := range referees[family] {
		os.Remove(png)
		if runSteps(steps, map[string]string{"{in}": in, "{png}": png}) != nil {
			continue
		}
		if img, err := readPNG(png); err == nil {
			return img, steps[0][0]
		}
	}
	return nil, ""
}

// folioSamples are the JPEG 2000 files in the test data of folio.
func folioSamples() []string {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/gen2brain/folio").Output()
	if err != nil {
		return nil
	}
	found, _ := filepath.Glob(filepath.Join(strings.TrimSpace(string(out)), "testdata", "*.j2k"))
	return found
}

// attempt runs a decoder, which may panic and may never return.
func attempt(fn func() (image.Image, error)) (image.Image, error) {
	type result struct {
		img image.Image
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if v := recover(); v != nil {
				done <- result{nil, fmt.Errorf("panic: %v", v)}
			}
		}()
		img, err := fn()
		done <- result{img, err}
	}()
	select {
	case r := <-done:
		return r.img, r.err
	case <-time.After(30 * time.Second):
		return nil, fmt.Errorf("no result after 30 seconds")
	}
}

// verdict says how a decoder did: that it failed, or how far its picture is
// from the truth, as the mean difference of the colours of the pixels on a
// scale of 255. Rounding in a lossy kind gives a difference below 2. The
// four inks of a CMYK picture are made into red, green and blue in more
// than one way, which gives about 15 between two decoders that are both
// right: that is "close". A picture in the wrong colours, a negative or
// garbage is far above 25.
func verdict(img image.Image, err error, truth *image.RGBA) string {
	switch {
	case err != nil:
		msg := strings.Join(strings.Fields(err.Error()), " ")
		if len(msg) > 160 {
			msg = msg[:160] + "..."
		}
		if strings.HasPrefix(msg, "panic: ") {
			return msg
		}
		return "error: " + msg
	case img == nil:
		return "error: no picture and no error"
	}
	got := toRGBA(img)
	size := fmt.Sprintf("%dx%d", got.Bounds().Dx(), got.Bounds().Dy())
	if truth == nil {
		if blank(got) {
			return "a blank picture of " + size
		}
		return "a picture of " + size + ", not checked"
	}
	if got.Bounds().Size() != truth.Bounds().Size() {
		return fmt.Sprintf("wrong: a picture of %s, not %dx%d", size, truth.Bounds().Dx(), truth.Bounds().Dy())
	}
	diff := pixelDifference(got, truth)
	switch {
	case blank(got) && !blank(truth):
		return "wrong: the picture is blank"
	case diff > 25:
		return fmt.Sprintf("wrong: the picture differs by %.2f", diff)
	case diff > 4:
		return fmt.Sprintf("close, differs by %.2f", diff)
	case diff == 0:
		return "ok, the same picture"
	}
	return fmt.Sprintf("ok, differs by %.2f", diff)
}

// pixelDifference is the mean absolute difference of the red, green and
// blue of two pictures of one size, on white paper.
func pixelDifference(a, b *image.RGBA) float64 {
	size := a.Bounds().Size()
	sum := 0
	for y := 0; y < size.Y; y++ {
		p, q := a.Pix[y*a.Stride:], b.Pix[y*b.Stride:]
		for x := 0; x < size.X*4; x += 4 {
			for c := 0; c < 3; c++ {
				d := (int(p[x+c]) + 255 - int(p[x+3])) - (int(q[x+c]) + 255 - int(q[x+3]))
				if d < 0 {
					d = -d
				}
				sum += d
			}
		}
	}
	return float64(sum) / float64(size.X*size.Y*3)
}

// frame is what the header of a JPEG file says about its picture.
type frame struct {
	Marker        byte // 0xC0 for SOF0 and so on; 0xF7 is JPEG-LS
	Bits          int
	Width, Height int
	Components    int
	Adobe         bool // it has the marker that Photoshop writes
}

// readFrame finds the frame header of a JPEG or JPEG-LS file.
func readFrame(data []byte) (f frame, ok bool) {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return f, false
	}
	for i := 2; i+4 <= len(data) && data[i] == 0xFF; {
		m := data[i+1]
		n := int(binary.BigEndian.Uint16(data[i+2:]))
		seg := data[i+4:]
		if n < 2 || len(seg) < n-2 {
			break
		}
		seg = seg[:n-2]
		switch {
		case m == 0xEE && bytes.HasPrefix(seg, []byte("Adobe")):
			f.Adobe = true
		case (m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC) || m == 0xF7:
			if len(seg) < 6 {
				return f, false
			}
			f.Marker, f.Bits = m, int(seg[0])
			f.Height, f.Width = int(binary.BigEndian.Uint16(seg[1:])), int(binary.BigEndian.Uint16(seg[3:]))
			f.Components = int(seg[5])
			return f, true
		case m == 0xDA:
			return f, false
		}
		i += 2 + n
	}
	return f, false
}

var frameNames = map[byte]string{
	0xC0: "baseline (SOF0)", 0xC1: "extended sequential (SOF1)", 0xC2: "progressive (SOF2)", 0xC3: "lossless (SOF3)",
	0xC9: "sequential with arithmetic coding (SOF9)", 0xCA: "progressive with arithmetic coding (SOF10)",
	0xCB: "lossless with arithmetic coding (SOF11)", 0xF7: "JPEG-LS (SOF55)",
}

// familyOf tells from the first bytes of a file which family it is of.
func familyOf(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8}):
		if f, ok := readFrame(data); ok && f.Marker == 0xF7 {
			return "jls"
		}
		return "jpeg"
	case bytes.HasPrefix(data, []byte{0xFF, 0x4F, 0xFF, 0x51}), bytes.HasPrefix(data, []byte("\x00\x00\x00\x0CjP  ")):
		return "jp2"
	case bytes.HasPrefix(data, []byte{0xFF, 0x0A}), bytes.HasPrefix(data, []byte("\x00\x00\x00\x0CJXL ")):
		return "jxl"
	case bytes.HasPrefix(data, []byte{'I', 'I', 0xBC}):
		return "jxr"
	}
	return ""
}

// describe says what kind of file a sample is.
func describe(family string, data []byte) string {
	switch family {
	case "jpeg", "jls":
		f, ok := readFrame(data)
		if !ok {
			return "a JPEG file without a frame header"
		}
		name := frameNames[f.Marker]
		if name == "" {
			name = fmt.Sprintf("SOF%d", f.Marker-0xC0)
		}
		return fmt.Sprintf("%s, %d bits, %d components, %dx%d", name, f.Bits, f.Components, f.Width, f.Height)
	case "jp2":
		if bytes.HasPrefix(data, []byte{0xFF, 0x4F}) {
			return "a JPEG 2000 codestream"
		}
		return "a JPEG 2000 file"
	case "jxl":
		if bytes.HasPrefix(data, []byte{0xFF, 0x0A}) {
			return "a JPEG XL codestream"
		}
		return "a JPEG XL file"
	case "jxr":
		return "a JPEG XR file"
	}
	return "unknown"
}

// imagePDF returns a PDF file of one page with the sample as its picture,
// a pixel for every point, or nil for a kind that PDF has no filter for.
// PDF knows JPEG as DCTDecode and JPEG 2000 as JPXDecode.
func imagePDF(s sample, truth *image.RGBA) []byte {
	var dict string
	var w, h int
	switch s.Family {
	case "jpeg":
		f, ok := readFrame(s.Data)
		if !ok {
			return nil
		}
		w, h = f.Width, f.Height
		space := map[int]string{1: "/DeviceGray", 3: "/DeviceRGB", 4: "/DeviceCMYK"}[f.Components]
		if space == "" {
			return nil
		}
		if f.Components == 4 && f.Adobe {
			// Photoshop and the programs that follow it store the four
			// inks the other way around, and a PDF file says so.
			space += " /Decode [1 0 1 0 1 0 1 0]"
		}
		dict = fmt.Sprintf("/ColorSpace %s /BitsPerComponent %d /Filter /DCTDecode", space, f.Bits)
	case "jp2":
		if truth == nil {
			return nil
		}
		w, h = truth.Bounds().Dx(), truth.Bounds().Dy()
		dict = "/Filter /JPXDecode"
	default:
		return nil
	}
	var b testpdf.Builder
	img := b.Stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d %s", w, h, dict), string(s.Data))
	content := b.Stream("", fmt.Sprintf("q %d 0 0 %d 0 0 cm /Im0 Do Q", w, h))
	pages := b.Reserve()
	page := b.Add(fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %d %d] /Resources << /XObject << /Im0 %d 0 R >> >> /Contents %d 0 R >>",
		pages, w, h, img, content))
	b.Set(pages, fmt.Sprintf("<< /Type /Pages /Kids [%d 0 R] /Count 1 >>", page))
	root := b.Add(fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pages))
	return b.Bytes(root, 0)
}
