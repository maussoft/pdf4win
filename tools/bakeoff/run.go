package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// runner is the main process: it starts the workers and collects their rows.
type runner struct {
	exe     string // this program
	pages   int
	dpi     float64
	timeout time.Duration // for a page; opening gets twice as long
	maxHeap uint64
	images  string // the folder for the pictures, or empty
}

// run draws the first pages of one file with one library and returns a row
// for the opening and a row for every page that was tried.
func (r *runner) run(lib string, f pdfFile, refDir string) []Row {
	var rows []Row
	label := func(rows []Row) []Row {
		for i := range rows {
			rows[i].File, rows[i].Size, rows[i].Reader = f.Index, f.Size, lib
			rows[i].Error = scrub(rows[i].Error, f.Path)
		}
		return rows
	}
	total := r.pages
	for from, first := 0, true; first || from < total; first = false {
		got, end, note := r.start(job{Library: lib, Path: f.Path, From: from, Pages: r.pages, DPI: r.dpi,
			RefDir: refDir, MaxHeap: r.maxHeap, Images: r.imageName(f)})
		if end == "" {
			// Only used when a row is missing after a worker that ended well.
			end, note = resultCrash, "the worker ended early"
		}
		var open *Row
		if len(got) > 0 && got[0].Stage == stageOpen {
			open, got = &got[0], got[1:]
		}
		if open == nil {
			open = &Row{Stage: stageOpen, Result: end, Error: note}
		}
		if first {
			rows = append(rows, *open)
			if open.Result != resultOK {
				break
			}
			total = min(total, open.Pages)
		} else if open.Result != resultOK {
			// It opened before and does not now: the pages that are left
			// fail the way the opening did.
			for ; from < total; from++ {
				rows = append(rows, Row{Stage: stageRender, Page: from, Diff: -1, Result: open.Result, Error: "opening again: " + open.Error})
			}
			break
		}
		rows = append(rows, got...)
		from += len(got)
		if from >= total {
			break
		}
		if len(got) > 0 && got[len(got)-1].Result == resultMemory {
			continue // the worker stopped itself and said so
		}
		// The worker ended in the middle of a page.
		rows = append(rows, Row{Stage: stageRender, Page: from, Diff: -1, Result: end, Error: note})
		from++
	}
	return label(rows)
}

func (r *runner) imageName(f pdfFile) string {
	if r.images == "" {
		return ""
	}
	return filepath.Join(r.images, fmt.Sprintf("%03d", f.Index))
}

// start runs one worker and returns the rows it printed. When it did not
// end well, end says how, resultTimeout or resultCrash, and note has what
// it last said.
func (r *runner) start(j job) (rows []Row, end, note string) {
	args := []string{"-worker", j.Library, "-file", j.Path, "-from", strconv.Itoa(j.From),
		"-pages", strconv.Itoa(j.Pages), "-dpi", strconv.FormatFloat(j.DPI, 'f', -1, 64),
		"-ref", j.RefDir, "-save", j.Images, "-max-heap-mb", strconv.FormatUint(j.MaxHeap>>20, 10)}
	cmd := exec.Command(r.exe, args...)
	var stderr tail
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, resultCrash, err.Error()
	}
	if err := cmd.Start(); err != nil {
		return nil, resultCrash, err.Error()
	}
	lines := make(chan Row)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		for sc.Scan() {
			var row Row
			if json.Unmarshal(sc.Bytes(), &row) == nil && row.Stage != "" {
				lines <- row
			}
		}
	}()

	timer := time.NewTimer(2 * r.timeout)
	defer timer.Stop()
	for {
		select {
		case row, ok := <-lines:
			if !ok {
				if err := cmd.Wait(); err != nil {
					return rows, resultCrash, crashNote(stderr.String(), err)
				}
				return rows, "", ""
			}
			rows = append(rows, row)
			timer.Reset(r.timeout)
		case <-timer.C:
			cmd.Process.Kill()
			for range lines {
			}
			cmd.Wait()
			return rows, resultTimeout, fmt.Sprintf("no result after %s", r.timeout)
		}
	}
}

// crashNote is the line that says why a worker died: the fatal error or the
// panic that the Go runtime printed.
func crashNote(stderr string, err error) string {
	for _, l := range strings.Split(stderr, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "fatal error:") || strings.HasPrefix(l, "panic:") || strings.HasPrefix(l, "runtime:") {
			return l
		}
	}
	if l := firstLine(stderr); l != "" {
		return l
	}
	return err.Error()
}

// scrub takes the name of the file out of a message and keeps it short, so
// that the results say nothing about the documents.
func scrub(msg, path string) string {
	if msg == "" {
		return ""
	}
	base := filepath.Base(path)
	for _, s := range []string{path, base, strings.TrimSuffix(base, filepath.Ext(base))} {
		if len(s) > 2 {
			msg = strings.ReplaceAll(msg, s, "<file>")
		}
	}
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) > 200 {
		msg = msg[:200] + "..."
	}
	return msg
}

// tail keeps the first part of what a worker writes to its standard error.
type tail struct{ buf bytes.Buffer }

func (t *tail) Write(p []byte) (int, error) {
	if room := 64<<10 - t.buf.Len(); room > 0 {
		t.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (t *tail) String() string { return t.buf.String() }

// self is the path of this program, to start the workers with.
func self() string {
	exe, err := os.Executable()
	if err != nil {
		return os.Args[0]
	}
	return exe
}
