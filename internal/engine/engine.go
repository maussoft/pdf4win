// Package engine is the one interface between pdf4win and the libraries that
// read documents. The window, the tile cache and the search only know the
// types of this package; a library is reached through an adapter package
// that registers itself here (internal/folio and internal/pictures for
// reading, internal/aspose for writing), so swapping a library touches one
// package.
//
// Everything is in page space: points (1/72 inch) with the origin in the top
// left corner of the page as it is shown and y going down. The rotation and
// the crop box of the file are already applied.
package engine

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// Kind is what a file turned out to be.
type Kind int

const (
	KindPDF     Kind = iota
	KindBook         // an e-book, an office document, a web page or text: laid out again for every page size
	KindDrawing      // SVG
	KindImage        // a picture, or a comic book of pictures
)

func (k Kind) String() string {
	switch k {
	case KindPDF:
		return "PDF"
	case KindBook:
		return "Book"
	case KindDrawing:
		return "Drawing"
	case KindImage:
		return "Picture"
	}
	return "Unknown"
}

var (
	// ErrPassword is returned for an encrypted file when the password is
	// missing or wrong.
	ErrPassword = errors.New("the password is not correct")
	// ErrUnsupported is returned for a file that no adapter reads.
	ErrUnsupported = errors.New("this kind of file is not supported")
)

// Size is the size of a page in points.
type Size struct{ W, H float64 }

// Point is a place on a page.
type Point struct{ X, Y float64 }

// Rect is a rectangle on a page; X0, Y0 is its top left corner.
type Rect struct{ X0, Y0, X1, Y1 float64 }

func (r Rect) W() float64 { return r.X1 - r.X0 }
func (r Rect) H() float64 { return r.Y1 - r.Y0 }

// Empty reports whether r has no area.
func (r Rect) Empty() bool { return r.X1 <= r.X0 || r.Y1 <= r.Y0 }

// Contains reports whether p is inside r.
func (r Rect) Contains(p Point) bool {
	return p.X >= r.X0 && p.X < r.X1 && p.Y >= r.Y0 && p.Y < r.Y1
}

// Union returns the smallest rectangle that holds both; an empty one adds
// nothing.
func (r Rect) Union(s Rect) Rect {
	if r.Empty() {
		return s
	}
	if s.Empty() {
		return r
	}
	return Rect{min(r.X0, s.X0), min(r.Y0, s.Y0), max(r.X1, s.X1), max(r.Y1, s.Y1)}
}

// Intersects reports whether the two overlap.
func (r Rect) Intersects(s Rect) bool {
	return r.X0 < s.X1 && s.X0 < r.X1 && r.Y0 < s.Y1 && s.Y0 < r.Y1
}

// Normalized returns r with its corners in order.
func (r Rect) Normalized() Rect {
	return Rect{min(r.X0, r.X1), min(r.Y0, r.Y1), max(r.X0, r.X1), max(r.Y0, r.Y1)}
}

// Tile is the part of a rendered page that Render fills: W by H pixels whose
// top left pixel is pixel X, Y of the page at the zoom asked for. Pix holds
// rows of Stride bytes in the order of a Windows bitmap: blue, green, red and
// an unused fourth byte.
type Tile struct {
	X, Y, W, H int
	Stride     int
	Pix        []byte
}

// Char is one character with the box it covers.
type Char struct {
	Rune rune
	Box  Rect
}

// TextLine is a run of characters on one baseline.
type TextLine struct {
	Box   Rect
	Chars []Char
}

// Block is a paragraph: lines that belong together.
type Block struct {
	Box   Rect
	Lines []TextLine
}

// Text is what a page says, in reading order.
type Text struct {
	Blocks []Block
}

// Link is an area of a page that leads somewhere: to a place in the
// document (Page is zero or more) or out of it (URI).
type Link struct {
	Rect Rect
	URI  string
	Page int
	At   Point // where on that page
}

// Outline is one entry of the bookmarks tree.
type Outline struct {
	Title    string
	Page     int // -1 when it leads nowhere in the document
	At       Point
	URI      string
	Open     bool // the file asks for it to start expanded
	Children []Outline
}

// Meta is what a document says about itself.
type Meta struct {
	Title, Author, Subject, Keywords string
	Creator, Producer                string
	Created, Modified                time.Time
}

// Layer is a part of the pages that can be shown or hidden.
type Layer struct {
	Name string
	On   bool
}

// Annot is an annotation that is in the file.
type Annot struct {
	Index    int    // its place in the list of the page, for the write side
	Type     string // the PDF subtype: Highlight, Text, FreeText, Ink, ...
	Rect     Rect
	Contents string
	Author   string
	Color    [3]float64
	HasColor bool
	Modified time.Time
	// Bare tells that the file has no picture of the annotation, so Render
	// does not draw it: the program draws it itself, over the page.
	Bare bool
	// Quads are the boxes of the lines of text under a Highlight, an
	// Underline, a StrikeOut or a Squiggly, when the file has them.
	Quads []Rect
}

// Field is a form field with one of its places on a page.
type Field struct {
	Name     string // the full name
	Type     FieldType
	Page     int
	Rect     Rect
	Value    string
	Options  []string // of a list or a drop-down
	Multi    bool     // a text field of more than one line
	Password bool
	ReadOnly bool
	MaxLen   int
	OnValue  string // of a check box or a radio button: the value it stands for
	// Bare tells that the file has no picture of the field as it is filled
	// in, so Render leaves it empty: the program draws the value itself.
	Bare bool
}

// FieldType is the kind of a form field.
type FieldType int

const (
	FieldText FieldType = iota
	FieldCheck
	FieldRadio
	FieldCombo
	FieldList
	FieldButton
	FieldSignature
)

// Signature is what a signed document says about one signature. It is read,
// not checked.
type Signature struct {
	Field    string
	Signer   string
	Reason   string
	Location string
	Time     time.Time
	Page     int
}

// Document is an open document. Its methods may be called from several
// goroutines at once.
type Document interface {
	Kind() Kind
	NumPages() int
	// PageSize is the size of page i, counting from zero.
	PageSize(i int) Size
	// Render draws a part of page i into t, with zoom pixels for a point
	// and the page turned clockwise by turn quarters.
	Render(i int, zoom float64, turn int, t *Tile) error
	// Text returns what page i says, with the box of every character.
	Text(i int) (*Text, error)
	Links(i int) []Link
	Outline() []Outline
	// Labels are the page numbers as the document prints them ("iv", "A-1"),
	// one for each page, or nil when they are 1, 2, 3.
	Labels() []string
	Meta() Meta
	Layers() []Layer
	// SetLayers shows and hides layers, by the On of each.
	SetLayers(layers []Layer)
	// SetAnnotations chooses whether Render draws the annotations.
	SetAnnotations(show bool)
	Annots(i int) []Annot
	Fields() []Field
	Signatures() []Signature
	// NamedDest finds a place by its name, for links from other programs.
	NamedDest(name string) (page int, at Point, ok bool)
	// Reflow lays a book out again on pages of w by h points with a font
	// size in points; it reports whether the pages changed. Other kinds
	// return false.
	Reflow(w, h, fontSize float64) bool
	// Errors are the things that went wrong while reading; a damaged file
	// shows the part that could be read.
	Errors() []error
	Close() error
}

// Opener is how an adapter reads a document: from the bytes of a file, with
// a password that is empty unless the user was asked for one. It returns
// ErrUnsupported for bytes that are not its kind of file.
type Opener func(data []byte, name, password string) (Document, error)

var (
	mu      sync.RWMutex
	openers []Opener
)

// Register adds an adapter. Adapters call it when the program starts.
func Register(o Opener) {
	mu.Lock()
	defer mu.Unlock()
	openers = append(openers, o)
}

// MaxFileSize is the largest file that is opened. A file is read into
// memory as a whole, so that it is not kept open: another program can
// replace it while it is shown.
const MaxFileSize = 1 << 31

// Open reads the named file.
func Open(path, password string) (Document, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a folder", path)
	}
	if info.Size() > MaxFileSize {
		return nil, fmt.Errorf("the file is larger than %d MB", MaxFileSize>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Load(data, path, password)
}

// Load reads a document from the bytes of a file; name is the name of that
// file, which tells some kinds apart. Every adapter gets a try, because two
// kinds of file can start alike: a comic book and an EPUB are both ZIP
// archives. When none reads the file, the first one that knew the kind says
// what is wrong with it.
func Load(data []byte, name, password string) (Document, error) {
	mu.RLock()
	defer mu.RUnlock()
	failed := ErrUnsupported
	for _, open := range openers {
		d, err := open(data, name, password)
		if err == nil {
			return d, nil
		}
		if errors.Is(failed, ErrUnsupported) {
			failed = err
		}
	}
	return nil, failed
}
