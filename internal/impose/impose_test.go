package impose

import (
	"reflect"
	"testing"
)

func TestParseRange(t *testing.T) {
	tests := []struct {
		in   string
		n    int
		want []int
		bad  bool
	}{
		{"", 3, []int{0, 1, 2}, false},
		{"2", 5, []int{1}, false},
		{"1-3, 5", 5, []int{0, 1, 2, 4}, false},
		{"4-", 6, []int{3, 4, 5}, false},
		{"-2", 6, []int{0, 1}, false},
		{"3-1", 6, []int{2, 1, 0}, false},
		{"2-99", 4, []int{1, 2, 3}, false},
		{"1;3 4", 4, []int{0, 2, 3}, false},
		{"9", 4, nil, true},
		{"a", 4, nil, true},
		{"0", 4, nil, true},
		{"1-b", 4, nil, true},
	}
	for _, tt := range tests {
		got, err := ParseRange(tt.in, tt.n)
		if (err != nil) != tt.bad || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("ParseRange(%q, %d) = %v, %v; want %v", tt.in, tt.n, got, err, tt.want)
		}
	}
}

func TestSheets(t *testing.T) {
	got := Sheets([]int{0, 1, 2, 3, 4}, 4)
	want := [][]int{{0, 1, 2, 3}, {4, Blank, Blank, Blank}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if got := Sheets(nil, 2); len(got) != 0 {
		t.Errorf("no pages: %v", got)
	}
}

func TestBooklet(t *testing.T) {
	// Eight pages on two sheets: the outer sheet has 8 and 1 on the front
	// and 2 and 7 on the back; the inner one 6, 3 and 4, 5.
	pages := []int{0, 1, 2, 3, 4, 5, 6, 7}
	want := [][]int{{7, 0}, {1, 6}, {5, 2}, {3, 4}}
	if got := Booklet(pages); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	// Five pages need two sheets too, with three blanks at the end.
	want = [][]int{{Blank, 0}, {1, Blank}, {Blank, 2}, {3, 4}}
	if got := Booklet(pages[:5]); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	// Every page is printed once.
	seen := map[int]int{}
	for _, side := range Booklet(pages[:7]) {
		for _, p := range side {
			seen[p]++
		}
	}
	for p := 0; p < 7; p++ {
		if seen[p] != 1 {
			t.Errorf("page %d is printed %d times", p, seen[p])
		}
	}
}

func TestGridAndCells(t *testing.T) {
	if c, r := Grid(2, true); c != 2 || r != 1 {
		t.Errorf("two on a sheet on its side: %d by %d", c, r)
	}
	if c, r := Grid(6, false); c != 2 || r != 3 {
		t.Errorf("six on an upright sheet: %d by %d", c, r)
	}
	if !Landscape(2, 595, 842) || Landscape(4, 595, 842) || Landscape(1, 595, 842) || !Landscape(1, 842, 595) {
		t.Error("the sheet lies the wrong way")
	}
	cells := Cells(Rect{10, 20, 210, 100}, 2, 1, 10)
	want := []Rect{{10, 20, 100, 100}, {120, 20, 100, 100}}
	if !reflect.DeepEqual(cells, want) {
		t.Errorf("got %v", cells)
	}
}

func TestPlace(t *testing.T) {
	cell := Rect{0, 0, 200, 100}
	if got := Place(cell, 50, 50, Fit); got != (Rect{50, 0, 100, 100}) {
		t.Errorf("fit: %v", got)
	}
	if got := Place(cell, 50, 50, Shrink); got != (Rect{75, 25, 50, 50}) {
		t.Errorf("shrink a small page: %v", got)
	}
	if got := Place(cell, 400, 400, Shrink); got != (Rect{50, 0, 100, 100}) {
		t.Errorf("shrink a large page: %v", got)
	}
	if got := Place(cell, 400, 50, Actual); got != (Rect{-100, 25, 400, 50}) {
		t.Errorf("actual size: %v", got)
	}
}

func TestBands(t *testing.T) {
	got := Bands(1000, 2500, 4_000_000)
	want := []int{0, 1000, 2000, 2500}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if got := Bands(100, 50, 1<<20); !reflect.DeepEqual(got, []int{0, 50}) {
		t.Errorf("one strip: %v", got)
	}
}
