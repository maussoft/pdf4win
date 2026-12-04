// Package pagetext is the text of a page as one row of characters, which is
// what selecting with the mouse, copying and searching work on. The engine
// gives blocks of lines of characters with their boxes; here they become a
// row with a line break after every line, and the questions are answered:
// which character is at this point, which boxes does this range cover and
// where is this word.
package pagetext

import (
	"strings"
	"unicode"

	"github.com/mevdschee/pdf4win/internal/engine"
)

// Char is one character of the row. A line break, which is not on the page,
// has no box.
type Char struct {
	Rune rune
	Box  engine.Rect
	Line int // the line it is on
}

// Line is a line of the page: the characters From up to To, without the
// line break that follows them.
type Line struct {
	From, To int
	Box      engine.Rect
	Block    int
}

// Page is the text of one page.
type Page struct {
	Chars []Char
	Lines []Line
	fold  []rune // Chars in lower case with every kind of space as ' '
}

// New lays the text of a page out as a row.
func New(t *engine.Text) *Page {
	p := &Page{}
	if t == nil {
		return p
	}
	for bi, b := range t.Blocks {
		for _, l := range b.Lines {
			if len(l.Chars) == 0 {
				continue
			}
			if len(p.Chars) > 0 {
				p.Chars = append(p.Chars, Char{Rune: '\n', Line: len(p.Lines) - 1})
			}
			line := Line{From: len(p.Chars), Box: l.Box, Block: bi}
			for _, c := range l.Chars {
				p.Chars = append(p.Chars, Char{Rune: c.Rune, Box: c.Box, Line: len(p.Lines)})
			}
			line.To = len(p.Chars)
			p.Lines = append(p.Lines, line)
		}
	}
	p.fold = make([]rune, len(p.Chars))
	for i, c := range p.Chars {
		p.fold[i] = foldRune(c.Rune)
	}
	return p
}

func foldRune(r rune) rune {
	if unicode.IsSpace(r) || r == 0xA0 {
		return ' '
	}
	return unicode.ToLower(r)
}

// Len is the number of characters, line breaks included.
func (p *Page) Len() int { return len(p.Chars) }

// At returns the character that a point is on.
func (p *Page) At(pt engine.Point) (int, bool) {
	for _, l := range p.Lines {
		if !grow(l.Box, 1).Contains(pt) {
			continue
		}
		for i := l.From; i < l.To; i++ {
			if p.Chars[i].Box.Contains(pt) {
				return i, true
			}
		}
	}
	return 0, false
}

func grow(r engine.Rect, by float64) engine.Rect {
	return engine.Rect{X0: r.X0 - by, Y0: r.Y0 - by, X1: r.X1 + by, Y1: r.Y1 + by}
}

// distance is how far a point is from a box, squared; zero inside it. Going
// up or down counts more than going sideways, so that a point beside a line
// belongs to that line and not to the one above it.
func distance(r engine.Rect, pt engine.Point) float64 {
	dx := max(r.X0-pt.X, 0, pt.X-r.X1)
	dy := max(r.Y0-pt.Y, 0, pt.Y-r.Y1) * 4
	return dx*dx + dy*dy
}

// Caret returns the place between two characters that is nearest to a
// point, from 0 to Len: where a selection that is dragged to that point
// starts or ends.
func (p *Page) Caret(pt engine.Point) int {
	if len(p.Lines) == 0 {
		return 0
	}
	best, bestDist := 0, distance(p.Lines[0].Box, pt)
	for i, l := range p.Lines[1:] {
		if d := distance(l.Box, pt); d < bestDist {
			best, bestDist = i+1, d
		}
	}
	l := p.Lines[best]
	vertical := isVertical(l.Box, l.To-l.From)
	for i := l.From; i < l.To; i++ {
		b := p.Chars[i].Box
		if b.Empty() {
			continue
		}
		if vertical {
			if pt.Y < (b.Y0+b.Y1)/2 {
				return i
			}
		} else if pt.X < (b.X0+b.X1)/2 {
			return i
		}
	}
	return l.To
}

// isVertical tells a line that runs down the page from one that runs across.
func isVertical(box engine.Rect, chars int) bool {
	return chars > 1 && box.H() > box.W()*1.5
}

// Word returns the word that character i is in or next to, as a range.
// Something that is not a letter or a digit is a word of its own.
func (p *Page) Word(i int) (from, to int) {
	if len(p.Chars) == 0 {
		return 0, 0
	}
	i = max(0, min(i, len(p.Chars)-1))
	if !isWord(p.Chars[i].Rune) {
		return i, i + 1
	}
	from, to = i, i+1
	for from > 0 && isWord(p.Chars[from-1].Rune) {
		from--
	}
	for to < len(p.Chars) && isWord(p.Chars[to].Rune) {
		to++
	}
	return from, to
}

func isWord(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '\'' || r == 0x2019
}

// LineOf returns the line of character i as a range.
func (p *Page) LineOf(i int) (from, to int) {
	if len(p.Chars) == 0 {
		return 0, 0
	}
	l := p.Lines[p.Chars[max(0, min(i, len(p.Chars)-1))].Line]
	return l.From, l.To
}

// Rects returns the boxes that the characters from up to to cover, one for
// every line, to paint a selection or a search result with.
func (p *Page) Rects(from, to int) []engine.Rect {
	from, to = max(0, from), min(to, len(p.Chars))
	var out []engine.Rect
	for i := from; i < to; {
		l := p.Lines[p.Chars[i].Line]
		end := min(to, l.To)
		var box engine.Rect
		for j := i; j < end; j++ {
			box = box.Union(p.Chars[j].Box)
		}
		if !box.Empty() {
			// As high as the line, so that a selection is one even band.
			if isVertical(l.Box, l.To-l.From) {
				box.X0, box.X1 = l.Box.X0, l.Box.X1
			} else {
				box.Y0, box.Y1 = min(box.Y0, l.Box.Y0), max(box.Y1, l.Box.Y1)
			}
			out = append(out, box)
		}
		i = max(end, i+1)
	}
	return out
}

// String returns the characters from up to to as text, with "\n" between
// lines.
func (p *Page) String(from, to int) string {
	from, to = max(0, from), min(to, len(p.Chars))
	if from >= to {
		return ""
	}
	var sb strings.Builder
	for _, c := range p.Chars[from:to] {
		sb.WriteRune(c.Rune)
	}
	return sb.String()
}

// Match is a place where a search found its text.
type Match struct{ From, To int }

// Find returns the places where needle is on the page, in order. Spaces and
// line breaks are the same thing, so words that are on two lines are found
// as well.
func (p *Page) Find(needle string, matchCase, wholeWord bool) []Match {
	want := []rune(strings.Join(strings.Fields(needle), " "))
	if len(want) == 0 {
		return nil
	}
	if !matchCase {
		for i, r := range want {
			want[i] = unicode.ToLower(r)
		}
	}
	text := p.fold
	at := func(i int) rune {
		if matchCase && text[i] != ' ' {
			return p.Chars[i].Rune
		}
		return text[i]
	}
	var out []Match
	for start := 0; start < len(text); start++ {
		if text[start] == ' ' {
			continue
		}
		i, j := start, 0
		for i < len(text) && j < len(want) {
			if want[j] == ' ' {
				if text[i] != ' ' {
					break
				}
				for i < len(text) && text[i] == ' ' { // any run of spaces
					i++
				}
				j++
				continue
			}
			if at(i) != want[j] {
				break
			}
			i++
			j++
		}
		if j < len(want) {
			continue
		}
		if wholeWord && (start > 0 && isWord(p.Chars[start-1].Rune) && isWord(p.Chars[start].Rune) ||
			i < len(text) && isWord(p.Chars[i].Rune) && isWord(p.Chars[i-1].Rune)) {
			continue
		}
		out = append(out, Match{start, i})
		start = i - 1
	}
	return out
}
