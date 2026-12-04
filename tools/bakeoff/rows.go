package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strconv"
)

// The stages of a Row and the ways it can end.
const (
	stageReference = "reference" // the pictures of pdftoppm
	stageOpen      = "open"
	stageRender    = "render"

	resultOK      = "ok"
	resultError   = "error"   // the library returned an error
	resultPanic   = "panic"   // the library panicked, and the panic was caught
	resultTimeout = "timeout" // the worker was stopped after the time for a page
	resultCrash   = "crash"   // the worker died: a fatal error of the Go runtime
	resultMemory  = "memory"  // the worker stopped itself as its heap grew too large
)

// Row is one line of the results: the opening of a file by a library, or
// one page. A file is known by its number and its size only.
type Row struct {
	File   int    `json:"-"`
	Size   int64  `json:"-"`
	Reader string `json:"-"`
	Stage  string `json:"stage"`
	Page   int    `json:"page"`            // from zero; the CSV counts from one
	Pages  int    `json:"pages,omitempty"` // of the document, in the row of the opening
	Result string `json:"result"`

	Ms    float64 `json:"ms"`    // the time it took
	Alloc uint64  `json:"alloc"` // the bytes that were allocated meanwhile
	Peak  uint64  `json:"peak"`  // the most the heap grew by

	PointsW, PointsH    float64 // the size of the page in points
	Width, Height       int     // the size of the picture
	RefWidth, RefHeight int     // the size of the reference picture

	Diff   float64 `json:"diff"`            // the difference score, or -1 without a reference
	RefInk float64 `json:"ink,omitempty"`   // the score that a blank page would have
	Blank  bool    `json:"blank,omitempty"` // nothing was drawn
	Error  string  `json:"error,omitempty"`
}

var header = []string{"file", "size", "reader", "stage", "page", "pages", "result", "ms", "alloc_bytes", "peak_bytes",
	"points_w", "points_h", "width", "height", "ref_width", "ref_height", "diff", "ref_ink", "blank", "error"}

func (r Row) record() []string {
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }
	page, pages, diff, ink := "", "", "", ""
	switch r.Stage {
	case stageRender:
		page = strconv.Itoa(r.Page + 1)
		if r.Diff >= 0 {
			diff, ink = num(r.Diff), num(r.RefInk)
		}
	default:
		pages = strconv.Itoa(r.Pages)
	}
	return []string{strconv.Itoa(r.File), strconv.FormatInt(r.Size, 10), r.Reader, r.Stage, page, pages, r.Result,
		num(r.Ms), strconv.FormatUint(r.Alloc, 10), strconv.FormatUint(r.Peak, 10),
		num(r.PointsW), num(r.PointsH), strconv.Itoa(r.Width), strconv.Itoa(r.Height),
		strconv.Itoa(r.RefWidth), strconv.Itoa(r.RefHeight), diff, ink, strconv.FormatBool(r.Blank), r.Error}
}

func parseRecord(rec []string) (Row, error) {
	if len(rec) != len(header) {
		return Row{}, fmt.Errorf("a line has %d fields, not %d", len(rec), len(header))
	}
	var r Row
	var err error
	integer := func(s string) int {
		if s == "" {
			return 0
		}
		v, e := strconv.ParseInt(s, 10, 64)
		if e != nil {
			err = e
		}
		return int(v)
	}
	number := func(s string) float64 {
		if s == "" {
			return 0
		}
		v, e := strconv.ParseFloat(s, 64)
		if e != nil {
			err = e
		}
		return v
	}
	r.File, r.Size, r.Reader, r.Stage = integer(rec[0]), int64(integer(rec[1])), rec[2], rec[3]
	r.Page, r.Pages, r.Result = integer(rec[4])-1, integer(rec[5]), rec[6]
	r.Ms, r.Alloc, r.Peak = number(rec[7]), uint64(integer(rec[8])), uint64(integer(rec[9]))
	r.PointsW, r.PointsH, r.Width, r.Height = number(rec[10]), number(rec[11]), integer(rec[12]), integer(rec[13])
	r.RefWidth, r.RefHeight = integer(rec[14]), integer(rec[15])
	r.Diff, r.RefInk, r.Blank, r.Error = -1, number(rec[17]), rec[18] == "true", rec[19]
	if rec[16] != "" {
		r.Diff = number(rec[16])
	}
	if r.Stage != stageRender {
		r.Page = 0
	}
	return r, err
}

func writeCSV(w io.Writer, rows []Row) error {
	cw := csv.NewWriter(w)
	cw.Write(header)
	for _, r := range rows {
		cw.Write(r.record())
	}
	cw.Flush()
	return cw.Error()
}

func readCSV(path string) ([]Row, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	recs, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, err
	}
	var rows []Row
	for i, rec := range recs {
		if i == 0 {
			continue
		}
		r, err := parseRecord(rec)
		if err != nil {
			return nil, fmt.Errorf("line %d: %v", i+1, err)
		}
		rows = append(rows, r)
	}
	return rows, nil
}
