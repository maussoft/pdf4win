// Package pagesel keeps which pages are selected in the side bar and works
// out where they go when they are moved. Pages count from zero.
package pagesel

import "slices"

// Selection is a set of pages. The zero value has none: then the page that
// is read counts as the selected one.
type Selection struct {
	pages  []int // in order
	anchor int   // where a range starts
}

// Of selects pages.
func Of(pages ...int) Selection {
	s := Selection{pages: slices.Clone(pages)}
	slices.Sort(s.pages)
	s.pages = slices.Compact(s.pages)
	if len(s.pages) > 0 {
		s.anchor = s.pages[0]
	}
	return s
}

// Pages returns the selected pages in order.
func (s Selection) Pages() []int { return slices.Clone(s.pages) }

// Len is the number of selected pages.
func (s Selection) Len() int { return len(s.pages) }

// Has reports whether a page is selected.
func (s Selection) Has(page int) bool {
	_, ok := slices.BinarySearch(s.pages, page)
	return ok
}

// Toggle is a click with Ctrl: it adds the page or takes it out. Without a
// selection it adds to the page that is read.
func (s Selection) Toggle(page, current int) Selection {
	if len(s.pages) == 0 {
		s = Of(current)
	}
	if i, ok := slices.BinarySearch(s.pages, page); ok {
		s.pages = slices.Delete(slices.Clone(s.pages), i, i+1)
	} else {
		s.pages = slices.Insert(slices.Clone(s.pages), i, page)
	}
	s.anchor = page
	return s
}

// Extend is a click with Shift: it selects from the page that was clicked
// before, or from the page that is read, up to this one. With Ctrl as well,
// add, the pages that were selected stay so.
func (s Selection) Extend(page, current int, add bool) Selection {
	from := current
	if len(s.pages) > 0 {
		from = s.anchor
	}
	out := Selection{anchor: from}
	for i := min(from, page); i <= max(from, page); i++ {
		out.pages = append(out.pages, i)
	}
	if add {
		out.pages = Of(append(out.pages, s.pages...)...).pages
	}
	return out
}

// Shift moves pages one place up (dir -1) or down (dir 1) in a document of n
// pages. The result holds, for every place, the page that comes there. Pages
// next to each other stay together, and those that are at the end already
// stay there. It is nil when nothing moves.
func Shift(n int, pages []int, dir int) []int {
	s := Of(pages...)
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	moved := false
	// From the end that the pages go to, so that each finds room.
	for k := range n {
		i := k
		if dir > 0 {
			i = n - 1 - k
		}
		to := i + dir
		if s.Has(order[i]) && to >= 0 && to < n && !s.Has(order[to]) {
			order[i], order[to] = order[to], order[i]
			moved = true
		}
	}
	if !moved {
		return nil
	}
	return order
}

// Reverse puts pages in reverse order, in the places that they have
// together. It is nil when there are not two of them.
func Reverse(n int, pages []int) []int {
	s := Of(pages...)
	if s.Len() < 2 {
		return nil
	}
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	for i, page := range s.pages {
		order[page] = s.pages[len(s.pages)-1-i]
	}
	return order
}

// Interleave takes turns between the n pages of a document and m pages that
// come after them: the first, the first of the others, the second and so on.
// What one has more than the other comes at the end. With reverse the others
// go from the last to the first, as when a stack of paper was turned over as
// a whole to scan the backs.
func Interleave(n, m int, reverse bool) []int {
	order := make([]int, 0, n+m)
	for i := range max(n, m) {
		if i < n {
			order = append(order, i)
		}
		if i < m {
			other := i
			if reverse {
				other = m - 1 - i
			}
			order = append(order, n+other)
		}
	}
	return order
}

// Follow returns where the selected pages are after Shift.
func (s Selection) Follow(order []int) Selection {
	var out []int
	for i, page := range order {
		if s.Has(page) {
			out = append(out, i)
		}
	}
	return Of(out...)
}

// Invert returns the order that undoes an order.
func Invert(order []int) []int {
	out := make([]int, len(order))
	for i, page := range order {
		out[page] = i
	}
	return out
}
