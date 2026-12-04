package engine

import (
	"errors"
	"sync"
)

// The write side. Edits are not made in the document that is shown: they are
// kept as a list of changes, and a Writer applies that list to the bytes of
// the file and returns the bytes of a new one, which the read side opens
// again. The file on disk changes only when the user saves.

// Op is the kind of a Change.
type Op int

const (
	AddAnnot    Op = iota // a new annotation on Page, described by Annot
	DeleteAnnot           // remove annotation Index of Page
	EditAnnot             // move annotation Index of Page to Annot.Rect, unless that is empty, and set its Contents
	SetField              // give the form field named Field the value Value
	DeletePages           // remove the pages in Pages; at least one page stays
	InsertBlank           // put an empty page of Size before Page; the number of pages puts it at the end
	InsertPages           // put all pages of the PDF file File before Page
)

// Change is one edit of a document.
type Change struct {
	Op    Op
	Page  int
	Index int   // Annot.Index as the read side gave it
	Was   Annot // of DeleteAnnot and EditAnnot: that annotation as the read side gave it, so that the write side can tell that Index means the same one to both; may be left empty
	Annot NewAnnot
	Field string
	Value string // of a check box or a radio button: its OnValue, or "Off"

	Pages    []int  // of DeletePages, counting from zero
	Size     Size   // of InsertBlank, in points
	File     []byte // of InsertPages
	Password string // that File opens with
}

// MovesPages reports whether the change gives the pages other numbers. The
// page numbers of the changes after it are those of the document as it
// leaves it.
func (c *Change) MovesPages() bool {
	return c.Op == DeletePages || c.Op == InsertBlank || c.Op == InsertPages
}

// AnnotType is the kind of a new annotation.
type AnnotType int

const (
	Highlight AnnotType = iota
	Underline
	StrikeOut
	Squiggly
	Note     // a sticky note: an icon at the top left of Rect with Contents
	FreeText // Contents written on the page in Rect
	Ink      // lines drawn by hand
	Square
	Circle
	Line
	Stamp
)

func (t AnnotType) String() string {
	names := [...]string{"Highlight", "Underline", "StrikeOut", "Squiggly", "Text", "FreeText",
		"Ink", "Square", "Circle", "Line", "Stamp"}
	if int(t) < len(names) {
		return names[t]
	}
	return "Unknown"
}

// NewAnnot describes an annotation to add, in page space.
type NewAnnot struct {
	Type     AnnotType
	Rect     Rect       // the box around it
	Quads    []Rect     // of a Highlight, Underline, StrikeOut or Squiggly: one box for every line of text
	Strokes  [][]Point  // of Ink
	From, To Point      // of a Line
	Color    [3]float64 // red, green and blue from 0 to 1
	Width    float64    // of the line of Ink, a Square, a Circle and a Line, in points
	Contents string
	Author   string
	FontSize float64 // of FreeText, in points
	Stamp    string  // of a Stamp: "Approved", "Draft", "Confidential", ..., or empty with Image
	Image    []byte  // of a Stamp: a PNG picture, such as a signature
}

// Writer applies changes to the bytes of a file and returns the new file.
type Writer func(data []byte, password string, changes []Change) ([]byte, error)

var (
	writerMu sync.RWMutex
	writer   Writer
)

// RegisterWriter sets the adapter that writes. It is called when the
// program starts.
func RegisterWriter(w Writer) {
	writerMu.Lock()
	defer writerMu.Unlock()
	writer = w
}

// ErrNoWriter is returned by Apply in a program without a write side.
var ErrNoWriter = errors.New("this build cannot change documents")

// Apply returns the file with the changes made to it.
func Apply(data []byte, password string, changes []Change) ([]byte, error) {
	writerMu.RLock()
	w := writer
	writerMu.RUnlock()
	if w == nil {
		return nil, ErrNoWriter
	}
	return w(data, password, changes)
}
