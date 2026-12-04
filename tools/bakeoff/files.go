package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// pdfFile is a file of the bake-off. Index is its number in the results,
// which is all they say about it besides its size.
type pdfFile struct {
	Index int
	Path  string
	Size  int64
}

// find lists the PDF files in the folders, and the files that are named,
// that are not empty and not larger than maxSize. A file that is there
// twice, a download and its copy, is listed once.
func find(roots []string, maxSize int64) []pdfFile {
	var files []pdfFile
	seen := map[string]bool{}
	add := func(path string, size int64) {
		if size <= 0 || size > maxSize || !strings.EqualFold(filepath.Ext(path), ".pdf") {
			return
		}
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		if !seen[path] {
			seen[path] = true
			files = append(files, pdfFile{Path: path, Size: size})
		}
	}
	for _, root := range roots {
		filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.Type().IsRegular() {
				if info, err := d.Info(); err == nil {
					add(path, info.Size())
				}
			}
			return nil
		})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].Size != files[j].Size {
			return files[i].Size < files[j].Size
		}
		return files[i].Path < files[j].Path
	})
	// Files of the same size are compared by their contents.
	var out []pdfFile
	for i := 0; i < len(files); {
		j := i
		for j < len(files) && files[j].Size == files[i].Size {
			j++
		}
		if j-i == 1 {
			out = append(out, files[i])
		} else {
			sums := map[string]bool{}
			for _, f := range files[i:j] {
				if sum := checksum(f.Path); !sums[sum] {
					sums[sum] = true
					out = append(out, f)
				}
			}
		}
		i = j
	}
	return out
}

// checksum is a hash of a file, or its path when it cannot be read.
func checksum(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return path
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return path
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// spread picks n files out of a list that is sorted by size, at even steps,
// so that the small, the usual and the large ones are all there. It numbers
// them from one.
func spread(files []pdfFile, n int) []pdfFile {
	var out []pdfFile
	switch {
	case n <= 0 || len(files) == 0:
		return nil
	case n >= len(files):
		out = append(out, files...)
	case n == 1:
		out = append(out, files[len(files)/2])
	default:
		for i := 0; i < n; i++ {
			out = append(out, files[i*(len(files)-1)/(n-1)])
		}
	}
	for i := range out {
		out[i].Index = i + 1
	}
	return out
}

// megabytes writes a size for people.
func megabytes(size int64) string {
	switch {
	case size < 1<<20:
		return fmt.Sprintf("%d KB", (size+1023)>>10)
	case size < 10<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	}
	return fmt.Sprintf("%d MB", size>>20)
}
