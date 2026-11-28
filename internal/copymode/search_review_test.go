package copymode

import (
	"context"
	"strings"
	"testing"
	"time"
)

// cellGrid builds a grid from rows of cells, each a cell's text (a
// grapheme cluster), wide by runeWidth of its first rune.
func cellGrid(cols, minRows int, rows ...[]string) *testGrid {
	g := &testGrid{cols: cols}
	for _, r := range rows {
		var l Line
		for _, c := range r {
			w := runeWidth([]rune(c)[0])
			l.Cells = append(l.Cells, Cell{Text: c, Width: uint8(w)})
			if w == 2 {
				l.Cells = append(l.Cells, Cell{Width: 0})
			}
		}
		g.lines = append(g.lines, l)
	}
	for len(g.lines) < minRows {
		g.lines = append(g.lines, Line{})
	}
	return g
}

func cells(s string) []string {
	var out []string
	for _, r := range s {
		out = append(out, string(r))
	}
	return out
}

// A match narrower than its cell (an e inside é, a cell of e and a
// combining accent) marks its whole cell, so n moves past it: n visits all
// seven matches, and N visits them in reverse.
func TestSearchNarrowMatch(t *testing.T) {
	acute := func(rest string) []string { return append([]string{"é"}, cells(rest)...) }
	g := cellGrid(12, 7, acute("a one"), cells("zzz"), acute("b two"), cells("plain e here"), cells("last e"))
	v := New(g, 7, 0, 6)
	r := &searcher{v: v, count: -1}
	v.Do("history-top", 1)
	if err := r.do([]string{"search-forward-text", "e"}); err != nil {
		t.Fatal(err)
	}
	var fwd []Pos
	for range 7 {
		fwd = append(fwd, v.Cursor())
		r.do([]string{"search-again"})
	}
	want := []Pos{{0, 5}, {2, 0}, {3, 6}, {3, 9}, {3, 11}, {4, 5}, {0, 0}}
	if !equalPos(fwd, want) || v.Cursor() != want[0] {
		t.Errorf("n visited %v, then %v", fwd, v.Cursor())
	}
	var back []Pos
	for range 7 {
		r.do([]string{"search-reverse"})
		back = append(back, v.Cursor())
	}
	if rev := []Pos{{0, 0}, {4, 5}, {3, 11}, {3, 9}, {3, 6}, {2, 0}, {0, 5}}; !equalPos(back, rev) {
		t.Errorf("N visited %v", back)
	}
}

func equalPos(a, b []Pos) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// longLine is one logical line of n characters, wrapped at 80 columns.
func longLine(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteByte("abcdefghijklmnopqrstuvw"[i%23])
	}
	return b.String() + "\n"
}

// On a long wrapped line, highlights cost in proportion to the rows in
// view, whatever the line's length, and once made are kept until the
// view, text or search changes; counting grows with the text, no faster.
// A literal looks at each byte about once; a regex at most maxLine cells
// a row.
func TestSearchLongLineWork(t *testing.T) {
	const sx, sy = 80, 24
	work := func(n int, args []string) (frame, again, count int64, size int) {
		r := newSearcher(longLine(n), sx, sy)
		r.v.Do("history-top", 1)
		r.v.Do("page-down", 40)
		if err := r.do(args); err != nil {
			t.Fatal(err)
		}
		view := NewText(r.v.g, r.v.Top(), r.v.Top()+sy)
		if view.rows() > sy+maxLine/sx+2 {
			t.Errorf("%v: the text for the view holds %d rows", args, view.rows())
		}
		workBytes.Store(0)
		r.s.Highlights(r.v, view)
		frame = workBytes.Load()
		workBytes.Store(0)
		r.s.Highlights(r.v, view)
		again = workBytes.Load()
		workBytes.Store(0)
		r.s.Query.Count(context.Background(), r.text, time.Hour)
		return frame, again, workBytes.Load(), len(r.text.buf)
	}
	for _, args := range [][]string{{"search-forward-text", "uvw"}, {"search-forward", "q[0-9]|uvw"}} {
		f1, a1, c1, n1 := work(200000, args)
		f2, a2, c2, _ := work(400000, args)
		t.Logf("%v: a frame %d bytes (line twice as long: %d), the next %d, counting %d (%d) of a text of %d", args, f1, f2, a1, c1, c2, n1)
		if f1 != f2 || a1 != 0 || a2 != 0 || c2 > 2*c1+int64(sx*maxLine) {
			t.Errorf("%v: frames %d and %d, again %d %d, counts %d and %d", args, f1, f2, a1, a2, c1, c2)
		}
		if args[0] == "search-forward-text" && (f1 > int64(2*sy*(sx+3)) || c1 > int64(2*n1)) {
			t.Errorf("%v: a literal looked at %d bytes for a frame, %d to count %d", args, f1, c1, n1)
		}
		if args[0] == "search-forward" && f1 > int64(sy*(sx/3+1)*(maxLine+2*sx)) {
			t.Errorf("%v: a frame looked at %d bytes", args, f1)
		}
	}
}

// All repeats of one command share one budget, and stop at the first that
// doesn't move; a search with no match stops at once.
func TestSearchRepeatBudget(t *testing.T) {
	text := func(n int) string {
		gap := strings.Repeat("abc\n", n)
		return "mark\n" + gap + "mark\n" + gap
	}

	r := newSearcher(text(500), 10, 5)
	r.do([]string{"search-backward", "zzz"})
	scanned := r.s.scanned
	if err := r.do([]string{"-N", "2000", "search-again"}); err != nil || r.s.scanned-scanned > scanned+checkEvery {
		t.Errorf("no match repeated: %v, scanned %d rows (one search %d)", err, r.s.scanned-scanned, scanned)
	}

	r = newSearcher("one\n"+text(500), 10, 5)
	r.do([]string{"search-backward", "one"})
	scanned = r.s.scanned
	if err := r.do([]string{"-N", "2000", "search-again"}); err != nil || r.s.scanned-scanned > 2*scanned+checkEvery {
		t.Errorf("one match repeated: %v, scanned %d rows (one search %d)", err, r.s.scanned-scanned, scanned)
	}

	// 40 matches 200 rows apart: each repeat is cheap, but going round
	// them all (8,000 rows) is more than the budget (10 looks at the
	// clock, 2,560 rows), so the shared budget ends the command before
	// the repeats come round.
	fakeClock(t, 100*time.Millisecond)
	r = newSearcher(strings.Repeat("mark\n"+strings.Repeat("abc\n", 199), 40), 10, 5)
	err := r.do([]string{"-N", "1000", "search-forward", "mark"})
	if err != ErrSearchTimeout || r.s.scanned > 12*checkEvery {
		t.Errorf("1000 repeats: %v, scanned %d rows", err, r.s.scanned)
	}
}

// Ignoring case is right for any pattern, not just letters written in
// lowercase.
func TestSearchFoldPatterns(t *testing.T) {
	for _, pat := range []string{`[[:upper:]]+`, `\x41`, `\101`, `\p{Lu}`, `[[:upper:]] [[:upper:]]`} {
		q, err := Compile(pat, true)
		if err != nil {
			t.Fatalf("%q: %v", pat, err)
		}
		if !textMatches(q, "AB ab") {
			t.Errorf("%q doesn't match AB ab", pat)
		}
	}
}

// A wrapped row is full: its text isn't padded from a width estimate.
// Here the grid says ☺ is two cells; its width estimate is one.
func TestSearchWrappedRowNotPadded(t *testing.T) {
	g := texterGrid{&testGrid{cols: 10, lines: []Line{
		{Cells: append([]Cell{{Text: "☺", Width: 2}, {Width: 0}}, cellRow("abcdefgh")...), Wrapped: true},
		{Cells: cellRow("XYZ")},
		{}, {},
	}}}
	v := New(g, 4, 0, 3)
	var s Search
	tx := NewText(g, 0, 4)
	for _, tc := range []struct {
		pat string
		at  Pos
	}{{"hXY", Pos{0, 9}}, {"XYZ", Pos{1, 0}}, {"☺a", Pos{0, 0}}} {
		v.MoveTo(Pos{Y: 3})
		q, _ := Compile(tc.pat, false)
		if found, _, err := s.Run(v, tx, q, true); err != nil || !found || v.Cursor() != tc.at {
			t.Errorf("%q: found %v at %+v, want %+v", tc.pat, found, v.Cursor(), tc.at)
		}
	}
}

func cellRow(s string) []Cell {
	var out []Cell
	for _, r := range s {
		out = append(out, Cell{Text: string(r), Width: 1})
	}
	return out
}

// An invalid regex clears the highlights and the search, so n does
// nothing after it.
func TestSearchInvalidClears(t *testing.T) {
	r := newSearcher(textS, 12, 6)
	r.do([]string{"history-top"})
	r.do([]string{"search-forward", "foo"})
	if err := r.do([]string{"search-forward", "(foo"}); err == nil {
		t.Fatal("no error")
	}
	before := r.state()
	r.do([]string{"search-again"})
	if r.s.Marking || r.s.Query != nil || r.state() != before || r.count != -1 {
		t.Errorf("after an invalid regex: marking %v, query %v, %+v", r.s.Marking, r.s.Query, r.state())
	}
}

// Highlights stop at each row's last character: a match of spaces isn't
// painted past it, nor on blank rows.
func TestSearchHighlightsStopAtText(t *testing.T) {
	r := newSearcher("a  b\n\nend\n", 10, 4)
	r.do([]string{"history-top"})
	if err := r.do([]string{"search-forward-text", "  "}); err != nil || !r.s.Marking {
		t.Fatal(err)
	}
	marks, _ := r.s.Highlights(r.v, r.text)
	painted := 0
	for i, m := range marks {
		if m == 0 {
			continue
		}
		x, y := i%r.v.sx, r.v.Top()+i/r.v.sx
		if x >= r.v.lineLength(y) {
			t.Errorf("painted (%d,%d) past the row's end (%d)", x, y, r.v.lineLength(y))
		}
		painted++
	}
	if painted != 2 {
		t.Errorf("painted %d cells, want the 2 between a and b", painted)
	}
}
