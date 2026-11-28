package copymode

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// within runs fn and fails if it doesn't return in time (a hang would
// otherwise stop the test run).
func within(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s didn't return", what)
	}
}

// One match that marks every cell of a view with no history: n, N and a
// new search return, after a bounded amount of work.
func TestSearchWholeViewMatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		w, h   int
		text   string
		search []string
	}{
		{"40 x in 10x4, x+", 10, 4, strings.Repeat("x", 40), []string{"search-forward", "x+"}},
		{"a wrapped line filling 80x24, .+", 80, 24, longLine(80 * 24)[:80*24], []string{"search-forward", ".+"}},
		{"a 40-character literal in 10x4", 10, 4, strings.Repeat("x", 40), []string{"search-forward-text", strings.Repeat("x", 40)}},
	} {
		g := newGrid(tc.w, tc.h, tc.text)
		if _, rows := g.Size(); rows != tc.h {
			t.Fatalf("%s: %d rows", tc.name, rows)
		}
		r := &searcher{v: New(g, tc.h, 0, 0), count: -1}
		workBytes.Store(0)
		within(t, tc.name, func() {
			for _, argv := range [][]string{tc.search, {"search-again"}, {"search-again"}, {"search-reverse"}, {"-N", "1000", "search-again"}, tc.search} {
				if err := r.do(argv); err != nil {
					t.Errorf("%s: %v: %v", tc.name, argv, err)
				}
			}
		})
		// Each of the 1,005 searches looks at no more than a regex's
		// window a row, for a few rows.
		if w := workBytes.Load(); w > int64(1005*4*(maxLine+2*tc.w)) || r.s.scanned > 1005*4 {
			t.Errorf("%s: %d bytes, %d rows", tc.name, w, r.s.scanned)
		}
	}
}

// A search with no match over rows that each hold a non-ASCII character
// maps cells for O(1) rows, not one per row; the map cache stays small.
func TestSearchRowMapsBounded(t *testing.T) {
	var b strings.Builder
	for i := range 50000 {
		if i%2 == 0 {
			b.WriteString("é abc\n")
		} else {
			b.WriteString("é abd\n")
		}
	}
	r := newSearcher(b.String(), 10, 5)
	r.v.Do("history-top", 1)
	r.v.Do("cursor-right", 2)
	rowMapsBuilt = 0
	if err := r.do([]string{"search-forward", "zzz"}); err != nil {
		t.Fatal(err)
	}
	if rowMapsBuilt > 2 {
		t.Errorf("a search with no match mapped %d rows", rowMapsBuilt)
	}
	if err := r.do([]string{"-N", "5000", "search-forward", "abd"}); err != nil {
		t.Fatal(err)
	}
	if len(r.s.rowMaps) > maxRowMaps {
		t.Errorf("%d row maps kept", len(r.s.rowMaps))
	}
}

// A match ending inside a cluster's cell highlights that cell.
func TestSearchHighlightClusterEnd(t *testing.T) {
	g := cellGrid(10, 3, []string{"c", "a", "f", "é", " ", "x"})
	r := &searcher{v: New(g, 3, 0, 2), count: -1}
	if err := r.do([]string{"search-backward-text", "cafe"}); err != nil {
		t.Fatal(err)
	}
	marks, cur := r.s.Highlights(r.v, NewText(g, 0, 3))
	n := 0
	for _, m := range marks {
		if m != 0 {
			n++
		}
	}
	if n != 4 || cur != [2]int{0, 3} {
		t.Errorf("%d cells highlighted, current %v", n, cur)
	}
}

// An invalid regex is reported as it was typed.
func TestSearchInvalidMessage(t *testing.T) {
	r := newSearcher(textS, 12, 6)
	err := r.do([]string{"search-forward", "^(foo"})
	if err == nil || err.Error() != "invalid regex: missing closing ): `^(foo`" {
		t.Errorf("error %v", err)
	}
}

// A huge repeat count cycling through a few matches ends without running
// out of time, where the count says.
func TestSearchRepeatCycle(t *testing.T) {
	fakeClock(t, 0) // the clock never moves: no budget runs out
	text := "a1\nb\na2\nc\na3\n"
	for _, n := range []int{1, 2, 3, 4, 1000000, 1000001, 1000002} {
		r := newSearcher(text, 10, 6)
		r.v.Do("history-top", 1)
		if err := r.do([]string{"-N", "1", "search-forward", "a"}); err != nil {
			t.Fatal(err)
		}
		// The first search goes on from a1 to a2; n repeats from there
		// land on a(2+n), counting round.
		if err := r.do([]string{"-N", strconv.Itoa(n), "search-again"}); err != nil {
			t.Fatal(err)
		}
		want := []int{0, 2, 4}[(1+n)%3]
		if got := r.v.Cursor().Y; got != want || r.s.scanned > 1000 {
			t.Errorf("-N %d: row %d, want %d; scanned %d rows", n, got, want, r.s.scanned)
		}
	}
}
