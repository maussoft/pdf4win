// Command bakeoff is phase 0 of the plan: it runs the libraries that could
// read PDF files for pdf4win over a pile of real documents and measures
// them, before anything is built on one of them.
//
//	cd tools/bakeoff
//	go run . ~/Documents ~/Downloads               # a hundred files, the first three pages of each
//	go run . -n 20 -pages 1 -images ~/Documents    # fewer, and keep the pictures
//	go run . -summary /tmp/pdf4win-bakeoff/bakeoff.csv
//	go run . -jpeg                                 # the kinds of JPEG, see jpeg.go
//
// The readers are folio, through the engine interface of pdf4win, the
// renderer of Aspose.PDF FOSS and go-pdfkit. Each is behind the same four
// methods (see Reader). The first pages of every file are drawn at 96 dots
// to the inch by each reader, and by pdftoppm of Poppler as the reference.
// For every page the time, the memory, the error or the panic and the
// difference with the reference go into a CSV file (see Row and score.go
// for what the numbers mean), and a summary for every reader is printed.
//
// The files are picked out of the folders by size, at even steps from the
// smallest to the largest. The results name no file: a file is a number and
// a size. Use -names to see which file has which number.
//
// This is a module of its own, so that the libraries that lose the
// bake-off never get into the go.mod of pdf4win.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	n := flag.Int("n", 100, "the number of files")
	pages := flag.Int("pages", 3, "draw the first `pages` of every file")
	dpi := flag.Float64("dpi", 96, "the resolution of the pictures")
	maxMB := flag.Int64("max-mb", 100, "leave out files of more megabytes than this")
	timeout := flag.Duration("timeout", 30*time.Second, "the time a page may take; opening may take twice as long")
	maxHeapMB := flag.Uint64("max-heap-mb", 4096, "stop a reader whose heap grows past this")
	out := flag.String("out", filepath.Join(os.TempDir(), "pdf4win-bakeoff"), "the `folder` for bakeoff.csv, summary.txt and the pictures")
	images := flag.Bool("images", false, "keep the pictures of every page")
	readers := flag.String("readers", "", "the readers to run, with commas between them (default all)")
	only := flag.Int("only", 0, "run only the file with this number")
	names := flag.Bool("names", false, "print the numbers of the files with their names, and stop")
	summary := flag.String("summary", "", "print the summary of this CSV `file` of an earlier run, and stop")
	jpegs := flag.Bool("jpeg", false, "decode a sample of every kind of JPEG, and the files that are named, and stop (see jpeg.go)")
	// What the main process tells a worker; see worker.go.
	worker := flag.String("worker", "", "")
	file := flag.String("file", "", "")
	from := flag.Int("from", 0, "")
	ref := flag.String("ref", "", "")
	save := flag.String("save", "", "")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: bakeoff [flags] folder-or-file...")
		flag.VisitAll(func(f *flag.Flag) {
			if f.Usage != "" {
				name, usage := flag.UnquoteUsage(f)
				fmt.Fprintf(os.Stderr, "  -%s %s\n    \t%s (default %q)\n", f.Name, name, usage, f.DefValue)
			}
		})
	}
	flag.Parse()

	if *worker != "" {
		work(job{Library: *worker, Path: *file, From: *from, Pages: *pages, DPI: *dpi, RefDir: *ref, Images: *save, MaxHeap: *maxHeapMB << 20})
		return
	}
	if *summary != "" {
		rows, err := readCSV(*summary)
		if err != nil {
			fatal(err)
		}
		summarize(os.Stdout, rows, 0)
		return
	}
	if *jpegs {
		if err := jpegCheck(os.Stdout, flag.Args()); err != nil {
			fatal(err)
		}
		return
	}
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}

	libs := libraries
	if *readers != "" {
		libs = nil
		for _, name := range strings.Split(*readers, ",") {
			lib, ok := findLibrary(strings.TrimSpace(name))
			if !ok {
				fatal(fmt.Errorf("there is no reader %q", name))
			}
			libs = append(libs, lib)
		}
	}
	files := spread(find(flag.Args(), *maxMB<<20), *n)
	if len(files) == 0 {
		fatal(fmt.Errorf("no PDF files found"))
	}
	if *names {
		for _, f := range files {
			fmt.Printf("%3d  %8s  %s\n", f.Index, megabytes(f.Size), f.Path)
		}
		return
	}
	if *only > 0 {
		if *only > len(files) {
			fatal(fmt.Errorf("there are %d files", len(files)))
		}
		files = files[*only-1 : *only]
	}
	_, err := exec.LookPath("pdftoppm")
	hasReference := err == nil
	if !hasReference {
		fmt.Fprintln(os.Stderr, "bakeoff: pdftoppm is not installed, so there is no reference and no difference")
	}

	if err := os.MkdirAll(*out, 0o755); err != nil {
		fatal(err)
	}
	r := &runner{exe: self(), pages: *pages, dpi: *dpi, timeout: *timeout, maxHeap: *maxHeapMB << 20}
	if *images {
		r.images = filepath.Join(*out, "images")
		if err := os.MkdirAll(r.images, 0o755); err != nil {
			fatal(err)
		}
	}
	csvPath := filepath.Join(*out, "bakeoff.csv")
	var rows []Row
	// The file is written again after every document, so that a run that
	// is stopped keeps what it has.
	flush := func() {
		f, err := os.Create(csvPath)
		if err != nil {
			fatal(err)
		}
		if err := writeCSV(f, rows); err != nil {
			fatal(err)
		}
		if err := f.Close(); err != nil {
			fatal(err)
		}
	}

	for i, f := range files {
		refDir, err := os.MkdirTemp("", "bakeoff-ref-")
		if err != nil {
			fatal(err)
		}
		progress := fmt.Sprintf("%3d/%d  %8s ", i+1, len(files), megabytes(f.Size))
		if hasReference {
			start := time.Now()
			made, err := reference(f.Path, *pages, *dpi, refDir, 4**timeout)
			row := Row{File: f.Index, Size: f.Size, Reader: "pdftoppm", Stage: stageReference, Pages: made, Diff: -1,
				Result: resultOK, Ms: float64(time.Since(start).Microseconds()) / 1000}
			if err != nil {
				row.Result, row.Error = resultError, scrub(err.Error(), f.Path)
			}
			rows = append(rows, row)
			progress += fmt.Sprintf(" reference %d", made)
			if r.images != "" {
				for p := 0; p < made; p++ {
					if img, err := readPNG(filepath.Join(refDir, refName(p))); err == nil {
						writePNG(fmt.Sprintf("%s-%d-reference.png", r.imageName(f), p+1), img)
					}
				}
			}
		}
		for _, lib := range libs {
			got := r.run(lib.Name, f, refDir)
			rows = append(rows, got...)
			progress += "  " + lib.Name + " " + outcome(got)
		}
		os.RemoveAll(refDir)
		fmt.Fprintln(os.Stderr, progress)
		flush()
	}

	text := &strings.Builder{}
	summarize(text, rows, *pages)
	fmt.Print(text.String())
	if err := os.WriteFile(filepath.Join(*out, "summary.txt"), []byte(text.String()), 0o644); err != nil {
		fatal(err)
	}
	fmt.Fprintf(os.Stderr, "\nthe results are in %s\n", csvPath)
}

// outcome says in a few characters how a reader did on a file, for the
// line of progress.
func outcome(rows []Row) string {
	if len(rows) == 0 {
		return "-"
	}
	if rows[0].Result != resultOK {
		return rows[0].Result
	}
	ok, bad := 0, ""
	for _, r := range rows[1:] {
		if r.Result == resultOK {
			ok++
		} else {
			bad += " " + r.Result
		}
	}
	return fmt.Sprintf("%d/%d%s", ok, len(rows)-1, bad)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "bakeoff:", err)
	os.Exit(1)
}
