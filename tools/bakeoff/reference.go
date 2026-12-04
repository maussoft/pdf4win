package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The reference pictures come from pdftoppm of Poppler, a mature renderer
// that is not a candidate. It is asked for the crop box, which is what a
// viewer shows and what the libraries draw.

// refName is the file name of the reference picture of a page.
func refName(page int) string { return fmt.Sprintf("page-%d.png", page) }

// reference draws the first pages of a file into dir and returns how many
// pictures there are. An error can come with pictures: pdftoppm keeps going
// in a damaged file.
func reference(path string, pages int, dpi float64, dir string, timeout time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pdftoppm", "-cropbox", "-r", strconv.FormatFloat(dpi, 'f', -1, 64),
		"-f", "1", "-l", strconv.Itoa(pages), "-png", path, filepath.Join(dir, "ref"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		err = errors.New("pdftoppm took too long")
	} else if err != nil {
		err = fmt.Errorf("pdftoppm: %v: %s", err, firstLine(stderr.String()))
	}

	// pdftoppm names its pictures ref-1.png, ref-01.png or ref-001.png, by
	// the number of pages of the file.
	made, _ := filepath.Glob(filepath.Join(dir, "ref-*.png"))
	n := 0
	for _, name := range made {
		num := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(name), "ref-"), ".png")
		page, convErr := strconv.Atoi(num)
		if convErr != nil || page < 1 {
			continue
		}
		if os.Rename(name, filepath.Join(dir, refName(page-1))) == nil {
			n++
		}
	}
	if n == 0 && err == nil {
		err = errors.New("pdftoppm made no pictures")
	}
	return n, err
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
