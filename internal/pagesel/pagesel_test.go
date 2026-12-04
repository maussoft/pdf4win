package pagesel

import (
	"slices"
	"testing"
)

func TestClicks(t *testing.T) {
	var s Selection
	check := func(what string, want ...int) {
		t.Helper()
		if got := s.Pages(); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}
	s = s.Toggle(3, 1)
	check("Ctrl adds to the page that is read", 1, 3)
	s = s.Toggle(0, 1)
	check("Ctrl adds", 0, 1, 3)
	s = s.Toggle(1, 1)
	check("Ctrl takes out", 0, 3)
	s = s.Extend(4, 0, false)
	check("Shift goes from the last click", 1, 2, 3, 4)
	s = s.Extend(0, 0, false)
	check("Shift again keeps the start", 0, 1)
	s = Selection{}.Extend(1, 3, false)
	check("Shift goes from the page that is read", 1, 2, 3)
	s = Of(0, 1).Toggle(4, 0).Extend(6, 0, true)
	check("Ctrl and Shift add a range", 0, 1, 4, 5, 6)
	s = Selection{}.Toggle(2, 2)
	check("Ctrl on the page that is read")
	before := Of(1, 2)
	before.Toggle(3, 0)
	if !slices.Equal(before.Pages(), []int{1, 2}) {
		t.Error("a click changes the selection that it came from")
	}
}

func TestShift(t *testing.T) {
	for _, c := range []struct {
		pages []int
		dir   int
		want  []int
	}{
		{[]int{1}, -1, []int{1, 0, 2, 3, 4}},
		{[]int{1}, 1, []int{0, 2, 1, 3, 4}},
		{[]int{1, 2}, -1, []int{1, 2, 0, 3, 4}},
		{[]int{1, 2}, 1, []int{0, 3, 1, 2, 4}},
		{[]int{1, 3}, 1, []int{0, 2, 1, 4, 3}},
		{[]int{0, 2}, -1, []int{0, 2, 1, 3, 4}}, // the first cannot go up
		{[]int{2, 4}, 1, []int{0, 1, 3, 2, 4}},
		{[]int{0, 1}, -1, nil},
		{[]int{3, 4}, 1, nil},
		{[]int{0, 1, 2, 3, 4}, 1, nil},
		{nil, 1, nil},
	} {
		got := Shift(5, c.pages, c.dir)
		if !slices.Equal(got, c.want) {
			t.Errorf("Shift(%v, %d) is %v, want %v", c.pages, c.dir, got, c.want)
			continue
		}
		if got == nil {
			continue
		}
		s := Of(c.pages...)
		after := s.Follow(got)
		if after.Len() != s.Len() {
			t.Errorf("%v became %v", c.pages, after.Pages())
		}
		if back := after.Follow(Invert(got)); !slices.Equal(back.Pages(), s.Pages()) {
			t.Errorf("undo selects %v, want %v", back.Pages(), s.Pages())
		}
	}
}

func TestReverse(t *testing.T) {
	for _, c := range []struct{ pages, want []int }{
		{[]int{0, 1, 2, 3, 4}, []int{4, 3, 2, 1, 0}},
		{[]int{1, 2}, []int{0, 2, 1, 3, 4}},
		{[]int{0, 2, 4}, []int{4, 1, 2, 3, 0}},
		{[]int{3}, nil},
		{nil, nil},
	} {
		if got := Reverse(5, c.pages); !slices.Equal(got, c.want) {
			t.Errorf("Reverse(%v) is %v, want %v", c.pages, got, c.want)
		}
	}
}

func TestInterleave(t *testing.T) {
	for _, c := range []struct {
		n, m    int
		reverse bool
		want    []int
	}{
		{3, 3, false, []int{0, 3, 1, 4, 2, 5}},
		{3, 3, true, []int{0, 5, 1, 4, 2, 3}},
		{3, 1, false, []int{0, 3, 1, 2}},
		{1, 3, false, []int{0, 1, 2, 3}},
		{1, 3, true, []int{0, 3, 2, 1}},
	} {
		if got := Interleave(c.n, c.m, c.reverse); !slices.Equal(got, c.want) {
			t.Errorf("Interleave(%d, %d, %v) is %v, want %v", c.n, c.m, c.reverse, got, c.want)
		}
	}
}
