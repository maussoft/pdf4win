package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode"
)

// median returns the middle of the values, and 0 of none.
func median(values []float64) float64 { return percentile(values, 50) }

// percentile returns the value that p percent of the values are not above.
func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	s := append([]float64(nil), values...)
	sort.Float64s(s)
	i := int(float64(len(s))*p/100+0.999999) - 1
	return s[min(max(i, 0), len(s)-1)]
}

// farOff reports whether a page is far from its reference: by more than
// half of what a blank page would score, and by more than what smoothing
// and small shifts explain.
func farOff(r Row) bool {
	return r.Diff >= 0 && r.Diff > 2 && r.Diff > r.RefInk/2
}

// otherSize reports whether a page has another size than its reference.
func otherSize(r Row) bool {
	if r.RefWidth == 0 {
		return false
	}
	dw, dh := r.Width-r.RefWidth, r.Height-r.RefHeight
	return dw < -2 || dw > 2 || dh < -2 || dh > 2
}

// summarize prints, for every reader, what the rows add up to. limit is the
// number of pages that was asked of every file.
func summarize(w io.Writer, rows []Row, limit int) {
	// The files and the pages that should have been drawn of each: the
	// first pages of the file, counted by whoever could open it.
	size := map[int]int64{}
	want := map[int]int{}
	var readers []string
	known := map[string]bool{}
	for _, r := range rows {
		size[r.File] = r.Size
		if r.Stage == stageRender {
			limit = max(limit, r.Page+1)
		}
	}
	for _, r := range rows {
		switch {
		case r.Stage == stageRender:
			want[r.File] = max(want[r.File], r.Page+1)
		case r.Result == resultOK || r.Stage == stageReference:
			want[r.File] = max(want[r.File], min(r.Pages, limit))
		}
		if r.Stage != stageReference && !known[r.Reader] {
			known[r.Reader] = true
			readers = append(readers, r.Reader)
		}
	}
	wanted := 0
	for _, n := range want {
		wanted += n
	}

	var refMs []float64
	refOK := 0
	for _, r := range rows {
		if r.Stage == stageReference && r.Pages > 0 {
			refOK++
			refMs = append(refMs, r.Ms/float64(r.Pages))
		}
	}
	fmt.Fprintf(w, "%d files, the first %d pages of each: %d pages\n", len(size), limit, wanted)
	fmt.Fprintf(w, "reference: pdftoppm drew %d of the files, median %.0f ms a page with starting it\n", refOK, median(refMs))

	type key struct{ file, page int }
	drawn := map[key]int{}
	for _, name := range readers {
		var opens, pages []Row
		for _, r := range rows {
			if r.Reader != name {
				continue
			}
			switch r.Stage {
			case stageOpen:
				opens = append(opens, r)
			case stageRender:
				pages = append(pages, r)
				if r.Result == resultOK {
					drawn[key{r.File, r.Page}]++
				}
			}
		}
		fmt.Fprintf(w, "\n%s\n", name)
		ok, kinds := count(opens)
		fmt.Fprintf(w, "  files opened     %d of %d%s\n", len(ok), len(size), kinds)
		openMs := column(ok, func(r Row) float64 { return r.Ms })
		fmt.Fprintf(w, "  time to open     median %.1f ms, p95 %.0f ms, most %.0f ms\n", median(openMs), percentile(openMs, 95), percentile(openMs, 100))

		ok, kinds = count(pages)
		if missed := wanted - len(pages); missed > 0 {
			kinds += fmt.Sprintf(", %d not tried", missed)
		}
		fmt.Fprintf(w, "  pages drawn      %d of %d%s\n", len(ok), wanted, kinds)
		ms := column(ok, func(r Row) float64 { return r.Ms })
		fmt.Fprintf(w, "  time for a page  median %.0f ms, p95 %.0f ms, most %.0f ms\n", median(ms), percentile(ms, 95), percentile(ms, 100))
		peak := column(ok, func(r Row) float64 { return float64(r.Peak) / (1 << 20) })
		alloc := column(ok, func(r Row) float64 { return float64(r.Alloc) / (1 << 20) })
		fmt.Fprintf(w, "  memory, a page   heap grew by median %.0f MB, p95 %.0f MB, most %.0f MB; allocated median %.0f MB, p95 %.0f MB\n",
			median(peak), percentile(peak, 95), percentile(peak, 100), median(alloc), percentile(alloc, 95))

		var scored []Row
		far, empty, sizes := 0, 0, 0
		for _, r := range ok {
			if r.Diff < 0 {
				continue
			}
			scored = append(scored, r)
			if farOff(r) {
				far++
			}
			if r.Blank && r.RefInk > 0.5 {
				empty++
			}
			if otherSize(r) {
				sizes++
			}
		}
		diff := column(scored, func(r Row) float64 { return r.Diff })
		fmt.Fprintf(w, "  difference       median %.2f, p95 %.2f, most %.2f, over %d pages with a reference\n",
			median(diff), percentile(diff, 95), percentile(diff, 100), len(scored))
		fmt.Fprintf(w, "                   %d far off, %d blank where the reference is not, %d of another size\n", far, empty, sizes)

		sort.SliceStable(scored, func(i, j int) bool { return scored[i].Diff > scored[j].Diff })
		fmt.Fprintf(w, "  the worst pages by difference:\n")
		for _, r := range scored[:min(10, len(scored))] {
			fmt.Fprintf(w, "    file %3d (%s) page %d: %.2f, where a blank page scores %.2f\n", r.File, megabytes(r.Size), r.Page+1, r.Diff, r.RefInk)
		}
		if msgs := messages(append(opens, pages...)); len(msgs) > 0 {
			fmt.Fprintf(w, "  what went wrong:\n")
			for _, m := range msgs {
				fmt.Fprintf(w, "    %s\n", m)
			}
		}
	}

	// The same pages for everyone: a reader that fails on the hard pages
	// would look fast otherwise.
	common := 0
	for _, n := range drawn {
		if n == len(readers) {
			common++
		}
	}
	if len(readers) > 1 && common > 0 {
		fmt.Fprintf(w, "\non the %d pages that every reader drew:\n", common)
		for _, name := range readers {
			var ms, diff, peak []float64
			for _, r := range rows {
				if r.Reader == name && r.Stage == stageRender && r.Result == resultOK && drawn[key{r.File, r.Page}] == len(readers) {
					ms = append(ms, r.Ms)
					peak = append(peak, float64(r.Peak)/(1<<20))
					if r.Diff >= 0 {
						diff = append(diff, r.Diff)
					}
				}
			}
			fmt.Fprintf(w, "  %-7s time median %.0f ms, p95 %.0f ms; heap median %.0f MB, p95 %.0f MB; difference median %.2f, p95 %.2f\n",
				name, median(ms), percentile(ms, 95), median(peak), percentile(peak, 95), median(diff), percentile(diff, 95))
		}
	}
}

// count splits rows into the ones that went well and a text that counts the
// others by how they ended.
func count(rows []Row) (ok []Row, kinds string) {
	n := map[string]int{}
	for _, r := range rows {
		if r.Result == resultOK {
			ok = append(ok, r)
		} else {
			n[r.Result]++
		}
	}
	var parts []string
	for _, k := range []string{resultError, resultPanic, resultTimeout, resultCrash, resultMemory} {
		if n[k] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n[k], k))
		}
	}
	if len(parts) > 0 {
		kinds = "; failed: " + strings.Join(parts, ", ")
	}
	return ok, kinds
}

func column(rows []Row, value func(Row) float64) []float64 {
	out := make([]float64, len(rows))
	for i, r := range rows {
		out[i] = value(r)
	}
	return out
}

// messages counts the errors of the rows that failed, with the numbers in
// them taken out so that the same error in two places is one line. The most
// frequent come first.
func messages(rows []Row) []string {
	n := map[string]int{}
	for _, r := range rows {
		if r.Result == resultOK {
			continue
		}
		var sb strings.Builder
		digits := false
		for _, c := range r.Error {
			if unicode.IsDigit(c) {
				if !digits {
					sb.WriteByte('N')
				}
				digits = true
				continue
			}
			digits = false
			sb.WriteRune(c)
		}
		n[r.Stage+" "+r.Result+": "+sb.String()]++
	}
	keys := make([]string, 0, len(n))
	for k := range n {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if n[keys[i]] != n[keys[j]] {
			return n[keys[i]] > n[keys[j]]
		}
		return keys[i] < keys[j]
	})
	out := make([]string, 0, len(keys))
	for _, k := range keys[:min(12, len(keys))] {
		out = append(out, fmt.Sprintf("%3d x %s", n[k], k))
	}
	if len(keys) > 12 {
		out = append(out, fmt.Sprintf("      and %d other messages", len(keys)-12))
	}
	return out
}
