package pagetext

import (
	"testing"

	"github.com/mevdschee/pdf4win/internal/engine"
)

// page makes a page of lines of text: every character 10 wide and 12 high,
// the first line at y 100 and the next ones 20 lower, all starting at x 50.
func page(lines ...string) *Page {
	block := engine.Block{}
	for i, s := range lines {
		y := 100 + 20*float64(i)
		line := engine.TextLine{Box: engine.Rect{X0: 50, Y0: y, X1: 50 + 10*float64(len(s)), Y1: y + 12}}
		for j, r := range s {
			x := 50 + 10*float64(j)
			line.Chars = append(line.Chars, engine.Char{Rune: r, Box: engine.Rect{X0: x, Y0: y, X1: x + 10, Y1: y + 12}})
		}
		block.Lines = append(block.Lines, line)
	}
	return New(&engine.Text{Blocks: []engine.Block{block}})
}

func TestRow(t *testing.T) {
	p := page("Hello world", "second line")
	if p.Len() != 23 || len(p.Lines) != 2 || p.Chars[11].Rune != '\n' || p.Lines[1].From != 12 {
		t.Fatalf("%d characters, lines %+v", p.Len(), p.Lines)
	}
	if got := p.String(6, 18); got != "world\nsecond" {
		t.Errorf("text %q", got)
	}
	if New(nil).Len() != 0 {
		t.Error("no text has characters")
	}
}

func TestAtAndCaret(t *testing.T) {
	p := page("Hello world", "second line")
	if i, ok := p.At(engine.Point{X: 115, Y: 105}); !ok || p.Chars[i].Rune != 'w' {
		t.Errorf("at the w: %d %v", i, ok)
	}
	if _, ok := p.At(engine.Point{X: 400, Y: 105}); ok {
		t.Error("a character beside the line")
	}
	carets := []struct {
		x, y float64
		want int
	}{
		{52, 105, 0},   // left half of the H
		{58, 105, 1},   // right half of the H
		{10, 105, 0},   // left of the first line
		{900, 105, 11}, // right of the first line: its end
		{900, 125, 23}, // right of the second line
		{10, 300, 12},  // below the text, at the left: start of the last line
		{72, 0, 2},     // above the text
	}
	for _, c := range carets {
		if got := p.Caret(engine.Point{X: c.x, Y: c.y}); got != c.want {
			t.Errorf("caret at %v, %v is %d, want %d", c.x, c.y, got, c.want)
		}
	}
}

func TestWordAndLine(t *testing.T) {
	p := page("Hello, world_2 it's", "x")
	for _, c := range []struct {
		i        int
		from, to int
	}{{1, 0, 5}, {5, 5, 6}, {8, 7, 14}, {17, 15, 19}, {99, 20, 21}} {
		if from, to := p.Word(c.i); from != c.from || to != c.to {
			t.Errorf("word at %d is %d to %d, want %d to %d", c.i, from, to, c.from, c.to)
		}
	}
	if from, to := p.LineOf(3); from != 0 || to != 19 {
		t.Errorf("line of 3 is %d to %d", from, to)
	}
}

func TestRects(t *testing.T) {
	p := page("Hello world", "second line")
	rects := p.Rects(6, 18)
	if len(rects) != 2 {
		t.Fatalf("%d boxes", len(rects))
	}
	if r := rects[0]; r.X0 != 110 || r.X1 != 160 || r.Y0 != 100 || r.Y1 != 112 {
		t.Errorf("first box %+v", r)
	}
	if r := rects[1]; r.X0 != 50 || r.X1 != 110 || r.Y0 != 120 {
		t.Errorf("second box %+v", r)
	}
	if len(p.Rects(5, 5)) != 0 || len(p.Rects(11, 12)) != 0 {
		t.Error("nothing, or a line break, has a box")
	}
}

func TestFind(t *testing.T) {
	p := page("The quick brown", "fox. The  Fox", "thefox")
	matches := func(needle string, matchCase, whole bool) int {
		return len(p.Find(needle, matchCase, whole))
	}
	if n := matches("the", false, false); n != 3 {
		t.Errorf("the: %d", n)
	}
	if n := matches("the", false, true); n != 2 {
		t.Errorf("the as a word: %d", n)
	}
	if n := matches("The", true, false); n != 2 {
		t.Errorf("The with its capital: %d", n)
	}
	if n := matches("fox", true, true); n != 1 {
		t.Errorf("fox as a word, lower case: %d", n)
	}
	// Over the end of a line, and over two spaces.
	m := p.Find("brown fox", false, false)
	if len(m) != 1 || m[0].From != 10 || m[0].To != 19 {
		t.Errorf("brown fox: %+v", m)
	}
	if n := matches("the fox", false, false); n != 1 {
		t.Errorf("the fox: %d", n)
	}
	if n := matches("  the   quick ", false, false); n != 1 {
		t.Errorf("with spaces around: %d", n)
	}
	if matches("", false, false) != 0 || matches("   ", false, false) != 0 || matches("zebra", false, false) != 0 {
		t.Error("found what is not there")
	}
}
