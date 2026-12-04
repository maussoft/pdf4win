// Package search looks for a text in all documents of a folder. It reads
// the files with the adapters that the program registered, a few at a
// time, and tells what it found file by file.
package search

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/mevdschee/pdf4win/internal/engine"
	"github.com/mevdschee/pdf4win/internal/pagetext"
)

// Hit is a place where the text was found.
type Hit struct {
	Page int    // counting from zero
	Text string // the line that it is in
}

// Options say what to look for and where.
type Options struct {
	MatchCase, WholeWord bool
	Exts                 []string // the kinds of files to read, such as ".pdf"; lower case
	MaxFiles             int      // stop looking for files after this many; 0 for 10000
	MaxHits              int      // per file; 0 for 100
	MaxFileSize          int64    // larger files are passed over; 0 for 256 MB
}

// Result is what a search did.
type Result struct {
	Files   int // files that were read
	Skipped int // files that could not be read, such as those with a password
	Found   int // files with the text in them
	Hits    int
}

// Files lists the documents under a folder, in the order of their names.
// Folders that cannot be read are passed over.
func Files(dir string, o Options) []string {
	limit := o.MaxFiles
	if limit <= 0 {
		limit = 10000
	}
	var out []string
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			// Hidden folders hold the files of programs, not documents.
			if name := d.Name(); path != dir && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$")) {
				return fs.SkipDir
			}
			return nil
		}
		if hasExt(d.Name(), o.Exts) {
			out = append(out, path)
			if len(out) >= limit {
				return fs.SkipAll
			}
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func hasExt(name string, exts []string) bool {
	name = strings.ToLower(name)
	for _, e := range exts {
		if strings.HasSuffix(name, e) {
			return true
		}
	}
	return false
}

// File looks for a text in one document. ok is false for a file that could
// not be read.
func File(path, needle string, o Options, stop *atomic.Bool) (hits []Hit, ok bool) {
	maxSize, maxHits := o.MaxFileSize, o.MaxHits
	if maxSize <= 0 {
		maxSize = 256 << 20
	}
	if maxHits <= 0 {
		maxHits = 100
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() > maxSize {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	doc, err := engine.Load(data, filepath.Base(path), "")
	if err != nil {
		return nil, false
	}
	defer doc.Close()
	for page := 0; page < doc.NumPages(); page++ {
		if stop != nil && stop.Load() {
			break
		}
		raw, err := doc.Text(page)
		if err != nil {
			continue
		}
		text := pagetext.New(raw)
		last := -1
		for _, m := range text.Find(needle, o.MatchCase, o.WholeWord) {
			from, to := text.LineOf(m.From)
			if from == last {
				continue // twice in one line is one line to show
			}
			last = from
			line := []rune(strings.Join(strings.Fields(text.String(from, to)), " "))
			if len(line) > 160 {
				line = append(line[:157], []rune("...")...)
			}
			hits = append(hits, Hit{Page: page, Text: string(line)})
			if len(hits) >= maxHits {
				return hits, true
			}
		}
	}
	return hits, true
}

// Folder looks for a text in the documents under a folder. found is called
// for every file that has it and progress after every file, both from one
// goroutine at a time but not the one of the caller's window. Setting stop
// ends the search early.
func Folder(dir, needle string, o Options, stop *atomic.Bool, found func(path string, hits []Hit), progress func(done, total int)) Result {
	files := Files(dir, o)
	workers := max(1, min(runtime.NumCPU()/2, 4))
	var (
		mu   sync.Mutex
		res  Result
		done int
		wg   sync.WaitGroup
		next atomic.Int64
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(files) || stop != nil && stop.Load() {
					return
				}
				hits, ok := File(files[i], needle, o, stop)
				mu.Lock()
				done++
				switch {
				case !ok:
					res.Skipped++
				default:
					res.Files++
					if len(hits) > 0 {
						res.Found++
						res.Hits += len(hits)
						if found != nil {
							found(files[i], hits)
						}
					}
				}
				if progress != nil {
					progress(done, len(files))
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return res
}
