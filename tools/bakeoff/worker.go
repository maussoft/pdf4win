package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"time"
)

// A worker is this program started again for one file and one library. It
// opens the file, draws the pages and prints a Row as a line of JSON for the
// opening and for every page. Running the libraries in a process of their
// own is what makes a page that never ends, or one that takes the process
// down with it, a finding and not the end of the bake-off: the main process
// stops a worker that is late and starts another for the next page.

// job is what a worker is asked to do.
type job struct {
	Library string
	Path    string
	From    int     // the first page to draw
	Pages   int     // draw the pages before this one
	DPI     float64 // of the pictures
	RefDir  string  // where the reference pictures are
	Images  string  // a name to save the pictures under, when they are kept
	MaxHeap uint64  // stop when the heap grows past this
}

// work is the main function of a worker.
func work(j job) {
	out := bufio.NewWriter(os.Stdout)
	emit := func(r Row) {
		line, _ := json.Marshal(r)
		out.Write(line)
		out.WriteByte('\n')
		out.Flush()
	}
	lib, ok := findLibrary(j.Library)
	if !ok {
		emit(Row{Stage: stageOpen, Result: resultError, Error: "no such library: " + j.Library})
		return
	}

	// When the heap grows too large the row is written from here, as the
	// library is still busy. The worker ends; the next page gets a new one.
	current := Row{Stage: stageOpen}
	tooLarge := func(heap uint64) {
		current.Result = resultMemory
		current.Error = fmt.Sprintf("stopped with a heap of %d MB", heap>>20)
		emit(current)
		os.Exit(3)
	}

	var doc Reader
	open := Row{Stage: stageOpen}
	open.measure(j.MaxHeap, tooLarge, func() (err error) {
		doc, err = lib.Open(j.Path)
		return err
	})
	if open.Result != resultOK {
		emit(open)
		return
	}
	open.Pages = doc.NumPages()
	emit(open)
	defer doc.Close()

	for p := j.From; p < j.Pages && p < open.Pages; p++ {
		row := Row{Stage: stageRender, Page: p, Diff: -1}
		current = row
		var img *image.RGBA
		row.measure(j.MaxHeap, tooLarge, func() (err error) {
			img, err = doc.Render(p, j.DPI)
			return err
		})
		if row.Result == resultOK && img == nil {
			row.Result, row.Error = resultError, "no picture and no error"
		}
		if row.Result == resultOK {
			row.PointsW, row.PointsH = pageSize(doc, p)
			row.Width, row.Height = img.Bounds().Dx(), img.Bounds().Dy()
			row.Blank = blank(img)
			if ref, err := readPNG(filepath.Join(j.RefDir, refName(p))); err == nil {
				row.RefWidth, row.RefHeight = ref.Bounds().Dx(), ref.Bounds().Dy()
				row.Diff, row.RefInk = difference(img, ref)
			}
			if j.Images != "" {
				writePNG(fmt.Sprintf("%s-%d-%s.png", j.Images, p+1, j.Library), img)
			}
		}
		emit(row)
	}
}

// pageSize asks a library for the size of a page; one that panics there has
// no size.
func pageSize(doc Reader, page int) (w, h float64) {
	defer func() {
		if recover() != nil {
			w, h = 0, 0
		}
	}()
	return doc.PageSize(page)
}

var heapMetrics = []string{"/memory/classes/heap/objects:bytes", "/gc/heap/allocs:bytes"}

// heap returns the bytes that are on the heap now and the bytes that were
// ever allocated.
func heap() (live, allocated uint64) {
	s := []metrics.Sample{{Name: heapMetrics[0]}, {Name: heapMetrics[1]}}
	metrics.Read(s)
	return s[0].Value.Uint64(), s[1].Value.Uint64()
}

// measure runs fn and fills in how it went: the time it took, the bytes it
// allocated and the most the heap grew by while it ran. The heap is looked
// at every millisecond; it holds what the garbage collector has not got to
// yet, so the peak is what the process really held, which is more than what
// the library needed at the least. A panic is caught and noted with the
// function it came from.
func (r *Row) measure(maxHeap uint64, tooLarge func(heap uint64), fn func() error) {
	runtime.GC()
	before, allocated := heap()
	stop := make(chan struct{})
	peak := make(chan uint64)
	go func() {
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		top := before
		for {
			select {
			case <-stop:
				peak <- top
				return
			case <-tick.C:
				live, _ := heap()
				top = max(top, live)
				if maxHeap > 0 && live > maxHeap {
					tooLarge(live)
				}
			}
		}
	}()

	start := time.Now()
	err := func() (err error) {
		defer func() {
			if v := recover(); v != nil {
				r.Result = resultPanic
				err = fmt.Errorf("%v (in %s)", v, panicSite(debug.Stack()))
			}
		}()
		return fn()
	}()
	r.Ms = float64(time.Since(start).Microseconds()) / 1000
	close(stop)
	top := <-peak
	after, total := heap()
	r.Alloc = total - allocated
	if top = max(top, after); top > before {
		r.Peak = top - before
	}
	switch {
	case err == nil:
		r.Result = resultOK
	case r.Result == resultPanic:
		r.Error = err.Error()
	default:
		r.Result, r.Error = resultError, err.Error()
	}
}

// panicSite finds in a stack trace the function that panicked: the first
// one after the call of panic that is not of the Go runtime.
func panicSite(stack []byte) string {
	lines := strings.Split(string(stack), "\n")
	seen := false
	for _, l := range lines {
		if strings.HasPrefix(l, "\t") || l == "" {
			continue
		}
		if strings.HasPrefix(l, "panic(") {
			seen = true
			continue
		}
		if !seen || strings.HasPrefix(l, "runtime.") {
			continue
		}
		if i := strings.LastIndex(l, "("); i > 0 {
			l = l[:i]
		}
		return l
	}
	return "an unknown place"
}
