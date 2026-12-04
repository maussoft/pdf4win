package aspose

import (
	"bytes"
	"errors"
	"testing"

	asposepdf "github.com/aspose-pdf-foss/aspose-pdf-foss-for-go"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/testpdf"
)

// locked returns the sample with a password on it. The files of testpdf are
// written by hand and cannot be encrypted that way, so this one is made with
// the library of the write side.
func locked(t *testing.T, password string) []byte {
	t.Helper()
	doc, err := asposepdf.OpenStream(bytes.NewReader(testpdf.Sample()))
	if err != nil {
		t.Fatal(err)
	}
	doc.SetPassword(password, "owner")
	var buf bytes.Buffer
	if _, err := doc.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPassword(t *testing.T) {
	data := locked(t, "secret")
	if _, err := engine.Load(data, "locked.pdf", ""); !errors.Is(err, engine.ErrPassword) {
		t.Fatalf("the locked file opened without its password: %v", err)
	}
	square := engine.NewAnnot{
		Type: engine.Square, Rect: engine.Rect{X0: 100, Y0: 400, X1: 200, Y1: 460},
		Color: red, Width: 2, Contents: "Behind the lock", Author: "Ada",
	}
	changes := []engine.Change{add(0, square), set("name", "Grace Hopper")}
	for _, password := range []string{"", "wrong"} {
		if _, err := engine.Apply(data, password, changes); !errors.Is(err, engine.ErrPassword) {
			t.Errorf("the password %q gave %v, want the error for a wrong password", password, err)
		}
	}
	out, err := engine.Apply(data, "secret", changes)
	if err != nil {
		t.Fatal(err)
	}
	// The file is still locked, with the same password.
	if _, err := engine.Load(out, "locked.pdf", ""); !errors.Is(err, engine.ErrPassword) {
		t.Errorf("the changed file opened without its password: %v", err)
	}
	d, err := engine.Load(out, "locked.pdf", "secret")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	got := last(t, d, 0)
	checkAnnot(t, got, "Square", square)
	if !same(got.Rect, square.Rect) {
		t.Errorf("the square is at %v, want %v", got.Rect, square.Rect)
	}
	if n := painted(t, d, 0, square.Rect, red); n < 500 {
		t.Errorf("the square has %d red pixels", n)
	}
	if f := field(t, d, "name"); f.Value != "Grace Hopper" {
		t.Errorf("the name is %q", f.Value)
	}
	if n := inked(t, d, 0, pageBox(d, 0)); n < 2000 {
		t.Errorf("the first page has %d pixels of ink", n)
	}
	if errs := d.Errors(); len(errs) != 0 {
		t.Errorf("errors on reading: %v", errs)
	}
	if !bytes.HasPrefix(out, data) {
		t.Error("the save changed the bytes of the file it started from")
	}
}

// TestCompressLocked checks that a smaller copy asks for the same password.
func TestCompressLocked(t *testing.T) {
	out, err := engine.Compress(locked(t, "secret"), "secret", engine.Compression{DPI: 150, Quality: 75, Fonts: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Load(out, "a.pdf", ""); !errors.Is(err, engine.ErrPassword) {
		t.Errorf("without the password: %v", err)
	}
	if d, err := engine.Load(out, "a.pdf", "secret"); err != nil || d.NumPages() != 4 {
		t.Errorf("with the password: %v", err)
	}
}
