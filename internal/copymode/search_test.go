package copymode

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Texts for the search cases.
var (
	// textS, 12 columns: repeats, case, a wrapped line, wide characters,
	// trailing spaces, overlapping matches.
	textS = "foo bar foo\nFoo baz\nxxxxxxxxxneedle here\n漢字 字ab 字\ntrail   \nnotrail\naaaa\nab\nb a.c abc\n"
	// textT, 10 columns: a regex match that wraps, for the backward
	// overlap.
	textT = "zz\nxyxyxyxyxyxyxy\nend\n"
)

// searchState is the state after a step: the cursor, the scroll, and the
// match count tmux shows (-1 for none).
type searchState struct {
	X, Y, OY, Count int
}

// searchCases were checked against tmux 3.8 (mode-keys vi, -f /dev/null)
// by TestTmuxCompareSearch: each step is the argv of a send-keys -X, and
// want is the state after each.
var searchCases = []struct {
	name  string
	text  string
	w, h  int
	steps [][]string
	want  []searchState
}{
	{"forward lands on the match start; n and N wrap", textS, 12, 6, [][]string{{"history-top"}, {"search-forward", "foo"}, {"search-again"}, {"search-again"}, {"search-reverse"}, {"search-reverse"}}, []searchState{{0, 0, 5, -1}, {8, 0, 5, 3}, {0, 1, 5, 3}, {0, 0, 5, 3}, {0, 1, 5, 3}, {8, 0, 5, 3}}},
	{"smart case: a capital makes it case-sensitive", textS, 12, 6, [][]string{{"history-top"}, {"search-forward", "Foo"}, {"search-again"}, {"search-backward", "fOO"}}, []searchState{{0, 0, 5, -1}, {0, 1, 5, 1}, {0, 1, 5, 1}, {0, 1, 5, -1}}},
	{"a regex only with a special character; -text is literal", textS, 12, 6, [][]string{{"history-top"}, {"search-forward", "a.c"}, {"search-again"}, {"search-forward-text", "a.c"}, {"search-again"}, {"search-backward-text", "ab"}}, []searchState{{0, 0, 5, -1}, {2, 5, 1, 2}, {6, 5, 1, 2}, {2, 5, 1, 1}, {2, 5, 1, 1}, {0, 4, 1, 3}}},
	{"matches across a wrapped line", textS, 12, 6, [][]string{{"history-top"}, {"search-forward", "needle"}, {"search-forward", "e+dle"}, {"search-backward", "x+n"}, {"search-again"}}, []searchState{{0, 0, 5, -1}, {9, 2, 5, 1}, {10, 2, 5, 1}, {0, 2, 5, 1}, {0, 2, 5, 1}}},
	{"wide characters", textS, 12, 6, [][]string{{"history-top"}, {"search-forward", "字"}, {"search-again"}, {"search-again"}, {"search-backward", "ab"}, {"search-forward", "字a"}, {"search-backward", "漢字 "}}, []searchState{{0, 0, 5, -1}, {2, 4, 5, 3}, {5, 4, 5, 3}, {10, 4, 5, 3}, {7, 4, 5, 3}, {5, 4, 5, 1}, {0, 4, 5, 1}}},
	{"a needle ending in spaces matches past the end of a line", textS, 12, 6, [][]string{{"history-top"}, {"search-forward-text", "trail  "}, {"search-again"}, {"search-again"}, {"search-forward", "l +$"}, {"search-again"}, {"search-forward", "foo$"}}, []searchState{{0, 0, 5, -1}, {0, 5, 5, 2}, {2, 5, 4, 2}, {0, 4, 4, 2}, {4, 4, 4, 2}, {6, 5, 4, 2}, {6, 5, 4, -1}}},
	{"no match leaves the cursor", textS, 12, 6, [][]string{{"history-top"}, {"cursor-down"}, {"search-forward", "zzz"}, {"search-again"}, {"search-backward", "q[0-9]"}}, []searchState{{0, 0, 5, -1}, {0, 1, 5, -1}, {0, 1, 5, -1}, {0, 1, 5, -1}, {0, 1, 5, -1}}},
	{"overlapping matches", textS, 12, 6, [][]string{{"history-top"}, {"search-forward", "aa"}, {"search-again"}, {"search-again"}, {"search-reverse"}, {"search-reverse"}, {"search-forward", "a+"}, {"search-again"}}, []searchState{{0, 0, 5, -1}, {0, 5, 3, 2}, {2, 5, 3, 2}, {0, 5, 3, 2}, {2, 5, 3, 2}, {0, 5, 3, 2}, {0, 5, 2, 9}, {2, 5, 1, 9}}},
	{"^ matches only at the start of a line", textS, 12, 6, [][]string{{"history-top"}, {"-N", "8", "cursor-down"}, {"search-forward", "^b"}, {"search-reverse"}, {"search-backward", "^[ab]"}, {"search-again"}}, []searchState{{0, 0, 5, -1}, {0, 5, 2, -1}, {0, 5, 1, 1}, {0, 5, 1, 1}, {1, 4, 1, 3}, {0, 4, 1, 3}}},
	{"searches between motions", textS, 12, 6, [][]string{{"history-top"}, {"search-forward", "foo"}, {"cursor-down"}, {"search-again"}, {"next-word"}, {"search-reverse"}, {"clear-selection"}, {"search-again"}, {"scroll-middle"}, {"search-reverse"}, {"history-bottom"}, {"search-again"}, {"page-up"}, {"search-reverse"}}, []searchState{{0, 0, 5, -1}, {8, 0, 5, 3}, {6, 1, 5, 3}, {0, 0, 5, 3}, {4, 0, 5, 3}, {0, 0, 5, 3}, {0, 0, 5, -1}, {8, 0, 5, -1}, {8, 0, 5, -1}, {0, 0, 5, -1}, {0, 5, 0, -1}, {0, 0, 5, -1}, {0, 0, 5, -1}, {0, 1, 5, -1}}},
	{"repeat counts", textS, 12, 6, [][]string{{"history-top"}, {"-N", "2", "search-forward", "foo"}, {"-N", "2", "search-again"}, {"-N", "3", "search-reverse"}}, []searchState{{0, 0, 5, -1}, {0, 1, 5, 3}, {8, 0, 5, 3}, {8, 0, 5, 3}}},
	{"a backward regex takes the start of a wrapped match", textT, 10, 4, [][]string{{"search-backward", "(xy)+"}, {"search-again"}, {"search-forward", "y(xy)*"}, {"search-reverse"}}, []searchState{{0, 0, 0, 2}, {0, 0, 0, 2}, {1, 0, 0, 2}, {1, 0, 0, 2}}},
	{"search in a short pane scrolls", textB, 10, 5, [][]string{{"history-top"}, {"search-forward", "l2[0-9]"}, {"search-again"}, {"search-backward", "x{4}"}, {"search-again"}, {"search-forward", "L1"}, {"search-forward", "l1"}}, []searchState{{0, 0, 26, -1}, {0, 4, 10, 9}, {0, 4, 9, 9}, {0, 4, 9, -1}, {0, 4, 9, -1}, {0, 4, 9, -1}, {0, 4, 19, 8}}},
}

// searcher runs search and motion commands on a view as the client does,
// keeping the match count as tmux shows it.
type searcher struct {
	v     *View
	s     Search
	text  *Text
	count int
}

func newSearcher(text string, w, h int) *searcher {
	return &searcher{v: start(text, w, h), count: -1}
}

func (r *searcher) do(argv []string) error {
	n := 1
	if len(argv) > 2 && argv[0] == "-N" {
		fmt.Sscan(argv[1], &n)
		argv = argv[2:]
	}
	cmd, args := argv[0], argv[1:]
	if IsSearchCommand(cmd) {
		recount, err := r.s.Do(r.v, func(deadline time.Time) (*Text, error) {
			if r.text == nil {
				_, rows := r.v.g.Size()
				t, err := NewTextUntil(r.v.g, 0, rows, deadline)
				if err != nil {
					return nil, err
				}
				r.text = t
			}
			return r.text, nil
		}, cmd, args, n)
		if recount {
			r.count, _ = r.s.Query.Count(context.Background(), r.text, time.Hour)
		}
		if !r.s.Marking {
			r.count = -1
		}
		return err
	}
	if _, err := r.v.Do(cmd, n); err != nil {
		return err
	}
	if ClearsSearch(cmd) {
		r.s.Clear()
		r.count = -1
	}
	return nil
}

func (r *searcher) state() searchState {
	oy, _ := r.v.Position()
	return searchState{X: r.v.cx, Y: r.v.cy, OY: oy, Count: r.count}
}

func TestSearchCases(t *testing.T) {
	for _, tc := range searchCases {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.want) != len(tc.steps) {
				t.Fatalf("%d steps, %d states", len(tc.steps), len(tc.want))
			}
			r := newSearcher(tc.text, tc.w, tc.h)
			for i, step := range tc.steps {
				if err := r.do(step); err != nil {
					t.Fatalf("step %d %v: %v", i, step, err)
				}
				if got := r.state(); got != tc.want[i] {
					t.Errorf("step %d %v: got %+v, tmux %+v", i, step, got, tc.want[i])
				}
			}
		})
	}
}

func TestSearchCasesCoverCommands(t *testing.T) {
	seen := map[string]bool{}
	for _, tc := range searchCases {
		for _, st := range tc.steps {
			seen[strings.Join(st, " ")] = true
			for _, w := range st {
				seen[w] = true
			}
		}
	}
	for _, c := range []string{"search-forward", "search-backward", "search-forward-text", "search-backward-text", "search-again", "search-reverse"} {
		if !seen[c] {
			t.Errorf("no case runs %s", c)
		}
	}
}

func TestCompile(t *testing.T) {
	for _, tc := range []struct {
		pat         string
		regex       bool
		wantRegex   bool
		wantFold    bool
		matches     []string
		dontMatches []string
	}{
		{"foo", true, false, true, []string{"foo", "FOO", "xFoOx"}, []string{"fo"}},
		{"Foo", true, false, false, []string{"Foo"}, []string{"foo", "FOO"}},
		{"a.c", true, true, true, []string{"abc", "A.C"}, []string{"ac"}},
		{"a.c", false, false, true, []string{"a.c"}, []string{"abc"}},
		{`\S+`, true, true, false, []string{"x"}, []string{" "}},
		{"é", true, false, true, []string{"é"}, []string{"É"}},
		{"é.", true, true, true, []string{"éx", "Éx"}, nil},
		{"x{", true, false, true, []string{"x{"}, nil},
	} {
		q, err := Compile(tc.pat, tc.regex)
		if err != nil {
			t.Errorf("%q: %v", tc.pat, err)
			continue
		}
		if q.Regex != tc.wantRegex || q.Fold != tc.wantFold {
			t.Errorf("%q: regex %v fold %v", tc.pat, q.Regex, q.Fold)
		}
		for _, s := range tc.matches {
			if !textMatches(q, s) {
				t.Errorf("%q doesn't match %q", tc.pat, s)
			}
		}
		for _, s := range tc.dontMatches {
			if textMatches(q, s) {
				t.Errorf("%q matches %q", tc.pat, s)
			}
		}
	}
	if _, err := Compile("(", true); err == nil {
		t.Error("( compiled")
	}
}

func textMatches(q *Query, s string) bool {
	tx := NewText(newGrid(20, 1, s), 0, 1)
	_, _, ok := q.first(tx, 0, 0)
	return ok
}

// Text pads each row to the width and joins wrapped rows.
func TestText(t *testing.T) {
	tx := NewText(newGrid(4, 0, "ab\nabcdef\n漢\n"), 0, 5)
	if got := string(tx.buf); got != "ab  \nabcdef  \n漢  \n    \n" {
		t.Errorf("text %q", got)
	}
	// Part of a grid runs on to the end of a wrapped line, not back.
	g := newGrid(4, 0, "ab\nabcdef\n漢\n")
	if part := NewText(g, 1, 2); part.first != 1 || string(part.buf) != "abcdef  \n" {
		t.Errorf("part from %d: %q", part.first, part.buf)
	}
	if part := NewText(g, 2, 3); part.first != 2 || string(part.buf) != "ef  \n" {
		t.Errorf("part from %d: %q", part.first, part.buf)
	}
}

// fakeClock makes each look at the clock step on by step.
func fakeClock(t *testing.T, step time.Duration) {
	now := time.Unix(0, 0)
	old := clock
	clock = func() time.Time { now = now.Add(step); return now }
	t.Cleanup(func() { clock = old })
}

// A search runs out of its budget after a bounded number of rows, then
// does nothing until a new search; search-again doesn't reset it.
func TestSearchBudget(t *testing.T) {
	fakeClock(t, 100*time.Millisecond) // the budget (1s) is 10 looks
	r := newSearcher(strings.Repeat("abc\n", 20000), 10, 5)
	err := r.do([]string{"search-backward", "z+q"})
	if err != ErrSearchTimeout || !r.s.TimedOut || r.s.Marking {
		t.Fatalf("err %v, timed out %v", err, r.s.TimedOut)
	}
	if limit := 12 * checkEvery; r.s.scanned > limit {
		t.Errorf("scanned %d rows, budget allows %d", r.s.scanned, limit)
	}
	scanned := r.s.scanned
	if err := r.do([]string{"search-again"}); err != nil || r.s.scanned != scanned {
		t.Errorf("search-again after a timeout: %v, scanned %d more", err, r.s.scanned-scanned)
	}
	clock = time.Now
	if err := r.do([]string{"search-backward", "abc"}); err != nil || r.s.TimedOut || !r.s.Marking {
		t.Errorf("a new search after a timeout: %v, timed out %v", err, r.s.TimedOut)
	}
}

// A count past its budget is partial, rounded down as tmux does; a done
// context stops it.
func TestCountPartial(t *testing.T) {
	tx := NewText(newGrid(10, 0, strings.Repeat("ab ab ab\n", 5000)), 0, 5001)
	q, _ := Compile("ab", true)
	if n, partial := q.Count(context.Background(), tx, time.Hour); n != 15000 || partial {
		t.Errorf("count %d partial %v", n, partial)
	}
	fakeClock(t, time.Second)
	if n, partial := q.Count(context.Background(), tx, time.Second/2); n != 100 || !partial {
		t.Errorf("partial count %d partial %v", n, partial) // 256 rows: 768 matches
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, _ := q.Count(ctx, tx, time.Hour); n != -1 {
		t.Errorf("cancelled count %d", n)
	}
}

// texterGrid is a testGrid with a RowTexter whose text a terminal's
// widths may not agree with: here 漢 is one cell.
type texterGrid struct{ *testGrid }

func (g texterGrid) RowText(y int) ([]byte, bool) {
	var b []byte
	for _, c := range g.Line(y).Cells {
		if c.Width > 0 {
			b = append(b, c.Text...)
		}
	}
	return []byte(strings.TrimRight(string(b), " ")), true
}

func (g texterGrid) RowWrapped(y int) bool { return g.Line(y).Wrapped }

func (g texterGrid) RowTail(y int) int {
	l := g.Line(y)
	n := 0
	for x := g.cols - 1; x >= 0; x-- {
		c := cellOf(l, x)
		if c.Width != 1 || c.Text != "" && c.Text != " " {
			break
		}
		n++
	}
	return n
}

// A row's padding is estimated from its text, but where a match starts is
// found by walking the row's cells: a wrong estimate only affects a match
// that runs to the end of the row.
func TestSearchWidthEstimate(t *testing.T) {
	g := texterGrid{&testGrid{cols: 6, lines: []Line{
		{Cells: []Cell{{Text: "漢", Width: 1}, {Text: "x", Width: 1}, {Text: "y", Width: 1}}},
		{}, {}, {},
	}}}
	v := New(g, 4, 0, 3)
	var s Search
	tx := NewText(g, 0, 4)
	for _, tc := range []struct {
		pat   string
		found bool
		x     int
	}{
		{"x", true, 1}, {"y", true, 2}, {"y  ", true, 2},
		// The cells have three spaces after y; the estimate (漢 is two
		// wide) padded two.
		{"y   ", false, 0},
	} {
		v.MoveTo(Pos{Y: 3, X: 0})
		q, _ := Compile(tc.pat, false)
		found, _, err := s.Run(v, tx, q, true)
		if err != nil || found != tc.found || found && (v.Cursor() != Pos{Y: 0, X: tc.x}) {
			t.Errorf("%q: found %v at %+v (%v)", tc.pat, found, v.Cursor(), err)
		}
	}
}

// Do reports a bad regex, and ignores an empty pattern and a repeat with
// no search.
func TestSearchDo(t *testing.T) {
	r := newSearcher(textS, 12, 6)
	if err := r.do([]string{"search-forward", "(foo"}); err == nil || !strings.HasPrefix(err.Error(), "invalid regex: missing closing )") {
		t.Errorf("bad regex: %v", err)
	}
	before := r.state()
	for _, argv := range [][]string{{"search-again"}, {"search-reverse"}, {"search-forward"}, {"search-forward", ""}} {
		if err := r.do(argv); err != nil || r.state() != before || r.s.Query != nil {
			t.Errorf("%v: %v, %+v", argv, err, r.state())
		}
	}
	if !IsSearchCommand("search-again") || IsSearchCommand("cursor-up") || !ClearsSearch("scroll-middle") || ClearsSearch("cursor-up") {
		t.Error("command sets")
	}
}
