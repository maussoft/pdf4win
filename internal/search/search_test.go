package search

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	_ "github.com/mevdschee/pdf4win/internal/folio"
	"github.com/mevdschee/pdf4win/internal/testpdf"
)

func folder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, data []byte) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.pdf", testpdf.Sample())
	write("sub/B.PDF", testpdf.Sample())
	write("broken.pdf", []byte{0, 1, 2, 3, 0xFF, 0xFE, 0x80, 0, 0, 7}) // not a document of any kind
	write("notes.doc", testpdf.Sample())                               // another kind of file
	write(".cache/c.pdf", testpdf.Sample())                            // a hidden folder
	write("sub/readme.txt", []byte("zebras"))                          // not asked for
	return dir
}

func TestFiles(t *testing.T) {
	dir := folder(t)
	got := Files(dir, Options{Exts: []string{".pdf"}})
	var names []string
	for _, p := range got {
		rel, _ := filepath.Rel(dir, p)
		names = append(names, filepath.ToSlash(rel))
	}
	if want := "a.pdf broken.pdf sub/B.PDF"; strings.Join(names, " ") != want {
		t.Errorf("got %v, want %s", names, want)
	}
	if got := Files(dir, Options{Exts: []string{".pdf"}, MaxFiles: 2}); len(got) != 2 {
		t.Errorf("the limit of two files gave %d", len(got))
	}
}

func TestFolder(t *testing.T) {
	dir := folder(t)
	var paths []string
	hits := map[string][]Hit{}
	last := 0
	res := Folder(dir, "zebras", Options{Exts: []string{".pdf"}}, nil,
		func(path string, h []Hit) {
			paths = append(paths, filepath.Base(path))
			hits[filepath.Base(path)] = h
		},
		func(done, total int) {
			if total != 3 {
				t.Errorf("total %d", total)
			}
			last = max(last, done)
		})
	sort.Strings(paths)
	if strings.Join(paths, " ") != "B.PDF a.pdf" {
		t.Errorf("found in %v", paths)
	}
	if res.Files != 2 || res.Skipped != 1 || res.Found != 2 || res.Hits != 2 || last != 3 {
		t.Errorf("result %+v, progress to %d", res, last)
	}
	h := hits["a.pdf"]
	if len(h) != 1 || h[0].Page != 0 || !strings.Contains(h[0].Text, "daft zebras jump") {
		t.Errorf("hits %+v", h)
	}
}

func TestFileOptions(t *testing.T) {
	path := filepath.Join(folder(t), "a.pdf")
	if hits, ok := File(path, "ZEBRAS", Options{}, nil); !ok || len(hits) != 1 {
		t.Errorf("without match case: %v %v", hits, ok)
	}
	if hits, ok := File(path, "ZEBRAS", Options{MatchCase: true}, nil); !ok || len(hits) != 0 {
		t.Errorf("with match case: %v %v", hits, ok)
	}
	if hits, _ := File(path, "zebra", Options{WholeWord: true}, nil); len(hits) != 0 {
		t.Errorf("whole words: %v", hits)
	}
	// "page" is on several pages; the limit ends the search.
	all, _ := File(path, "page", Options{}, nil)
	if len(all) < 3 {
		t.Fatalf("the sample has %d lines with \"page\"", len(all))
	}
	if hits, _ := File(path, "page", Options{MaxHits: 2}, nil); len(hits) != 2 {
		t.Errorf("a limit of two gave %d", len(hits))
	}
	var stop atomic.Bool
	stop.Store(true)
	if hits, ok := File(path, "page", Options{}, &stop); !ok || len(hits) != 0 {
		t.Errorf("a search that was stopped found %d", len(hits))
	}
	if _, ok := File(filepath.Join(filepath.Dir(path), "broken.pdf"), "x", Options{}, nil); ok {
		t.Error("a broken file was read")
	}
}
