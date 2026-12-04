package engine

// Making files other than by changing one: a document of pictures, and a
// smaller copy of a document.

// Picture is a picture that can be put on a page as it is.
type Picture struct {
	Data []byte // a JPEG file in grey or RGB that stands upright, or a PNG file
	Page Size   // the size of the page
	At   Rect   // where it is on the page
}

// Compression says how small a copy has to become.
type Compression struct {
	DPI     float64      // pictures with more pixels to the inch lose some; zero leaves all pictures as they are
	Quality int          // of the pictures that are written again as JPEG, from 1 to 100
	Fonts   bool         // leave out the characters of a font that are not used
	Keep    map[int]bool // pages of which the pictures stay as they are
}

// Maker makes files.
type Maker struct {
	Pictures func([]Picture) ([]byte, error)
	Compress func(data []byte, password string, c Compression) ([]byte, error)
}

var maker Maker

// RegisterMaker sets the adapter that makes files. It is called when the
// program starts.
func RegisterMaker(m Maker) {
	writerMu.Lock()
	defer writerMu.Unlock()
	maker = m
}

// FromPictures returns a PDF file with a page for every picture.
func FromPictures(list []Picture) ([]byte, error) {
	writerMu.RLock()
	f := maker.Pictures
	writerMu.RUnlock()
	if f == nil {
		return nil, ErrNoWriter
	}
	return f(list)
}

// Compress returns a copy of a PDF file that should be smaller. Use package
// shrink, which also checks that the pages still look the same.
func Compress(data []byte, password string, c Compression) ([]byte, error) {
	writerMu.RLock()
	f := maker.Compress
	writerMu.RUnlock()
	if f == nil {
		return nil, ErrNoWriter
	}
	return f(data, password, c)
}
