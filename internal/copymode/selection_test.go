package copymode

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

// selState is copy mode's state with the selection, as tmux reports it
// (display -p, then copy-selection-no-clear and show-buffer).
type selState struct {
	X, Y, OY int
	Exit     bool
	// Sel means there is a selection (tmux's selection_start_x is
	// set); the rest of these are its formats.
	Sel            bool
	SX, SY, EX, EY int
	Active, Rect   bool
	Line           bool // selection_mode is line
	// Copied means a copy-selection-no-clear copied Text.
	Copied bool
	Text   string
}

func (s selState) String() string {
	return fmt.Sprintf("selState{%d, %d, %d, %v, %v, %d, %d, %d, %d, %v, %v, %v, %v, %q}",
		s.X, s.Y, s.OY, s.Exit, s.Sel, s.SX, s.SY, s.EX, s.EY, s.Active, s.Rect, s.Line, s.Copied, s.Text)
}

// viewSelState is v's selState: what a copy-selection-no-clear copies
// now, with nothing to search for.
func viewSelState(v *View, exited bool) selState {
	if exited {
		return selState{Exit: true}
	}
	oy, _ := v.Position()
	s := selState{X: v.cx, Y: v.cy, OY: oy, Rect: v.rect}
	if v.sel.on {
		s.Sel = true
		s.SX, s.SY, s.EX, s.EY = v.sel.start.X, v.sel.start.Y, v.sel.end.X, v.sel.end.Y
		s.Active = v.sel.drag != dragNone
		s.Line = v.sel.lineMode
	}
	r, _ := v.Do("copy-selection-no-clear", 1)
	if r.Text != nil {
		s.Copied, s.Text = true, string(r.Text)
	}
	return s
}

// runSel runs cmds (each a name or "-N n name") on a view of text.
func runSel(t *testing.T, text string, w, h int, cmds []string) selState {
	t.Helper()
	v := start(text, w, h)
	for _, c := range cmds {
		f := strings.Fields(c)
		n := 1
		if len(f) == 3 && f[0] == "-N" {
			fmt.Sscan(f[1], &n)
		}
		r, err := v.Do(f[len(f)-1], n)
		if err != nil {
			t.Fatalf("%s: %v", c, err)
		}
		if r.Exit {
			return viewSelState(v, true)
		}
	}
	return viewSelState(v, false)
}

// textD, 20 columns: a wrapped line, wide characters, a blank line, a line
// printed with trailing spaces, and ragged lines for rectangles.
var textD = "line one\nAAAAAAAAAABBBBBBBBBBCCCCC\nab漢字かcd\n\nfoo   \nshort\nlonger line\nmid\nlast line\n"

// down is n cursor-downs from the top.
func down(n int) []string {
	c := []string{"history-top"}
	for range n {
		c = append(c, "cursor-down")
	}
	return c
}

func cat(parts ...[]string) []string { return slices.Concat(parts...) }

// selectionCases were checked against tmux 3.8 (TestTmuxCompareSelection
// prints them) with mode-keys vi and -f /dev/null.
var selectionCases = []struct {
	name string
	text string
	w, h int
	cmds []string
	want selState
}{
	{"a selection across a wrapped line joins it", textD, 20, 12, cat(down(1), s{"cursor-right", "begin-selection", "cursor-down", "cursor-down", "end-of-line"}), selState{9, 3, 0, false, true, 1, 1, 9, 3, true, false, false, true, "AAAAAAAAABBBBBBBBBBCCCCC\nab漢字かcd"}},
	{"a wrapped line to its end", textD, 20, 12, cat(down(1), s{"begin-selection", "end-of-line"}), selState{4, 2, 0, false, true, 0, 1, 4, 2, true, false, false, true, "AAAAAAAAAABBBBBBBBBBCCCCC"}},
	{"wide characters", textD, 20, 12, cat(down(3), s{"cursor-right", "cursor-right", "begin-selection", "cursor-right", "cursor-right"}), selState{6, 3, 0, false, true, 2, 3, 6, 3, true, false, false, true, "漢字か"}},
	{"a blank line copies a newline", textD, 20, 12, cat(down(4), s{"begin-selection"}), selState{0, 4, 0, false, true, 0, 4, 0, 4, true, false, false, true, "\n"}},
	{"from a blank line", textD, 20, 12, cat(down(4), s{"begin-selection", "cursor-down"}), selState{0, 5, 0, false, true, 0, 4, 0, 5, true, false, false, true, "\nf"}},
	{"trailing spaces are dropped", textD, 20, 12, cat(down(5), s{"begin-selection", "end-of-line"}), selState{2, 5, 0, false, true, 0, 5, 2, 5, true, false, false, true, "foo"}},
	{"a rectangle over ragged lines", textD, 20, 12, cat(down(6), s{"cursor-right", "cursor-right", "begin-selection", "rectangle-toggle", "cursor-down", "cursor-down", "cursor-down", "cursor-right", "cursor-right", "cursor-right", "cursor-right"}), selState{6, 9, 0, false, true, 2, 6, 6, 9, true, true, false, true, "ort\nnger \nd\nst li"}},
	{"a rectangle with the cursor on the left", textD, 20, 12, cat(down(7), s{"end-of-line", "begin-selection", "rectangle-toggle", "cursor-up", "cursor-left", "cursor-left"}), selState{8, 6, 0, false, true, 10, 7, 8, 6, true, true, false, true, "\nine"}},
	{"a rectangle to the end of the line", textD, 20, 12, cat(down(6), s{"begin-selection", "rectangle-toggle", "cursor-down", "cursor-down", "end-of-line"}), selState{20, 8, 0, false, true, 0, 6, 20, 8, true, true, false, true, "short\nlonger line\nmid\n"}},
	{"select-line", textD, 20, 12, cat(down(6), s{"select-line"}), selState{4, 6, 0, false, true, 0, 6, 5, 6, true, false, true, true, "short\n"}},
	{"select-line and down", textD, 20, 12, cat(down(6), s{"select-line", "cursor-down"}), selState{10, 7, 0, false, true, 0, 6, 11, 7, true, false, true, true, "short\nlonger line\n"}},
	{"select-line and up past the start", textD, 20, 12, cat(down(7), s{"select-line", "cursor-up", "cursor-up"}), selState{0, 5, 0, false, true, 0, 5, 11, 7, true, false, true, true, "foo\nshort\nlonger line\n"}},
	{"select-line with a count", textD, 20, 12, cat(down(5), s{"-N 3 select-line"}), selState{10, 7, 0, false, true, 0, 5, 11, 7, true, false, true, true, "foo\nshort\nlonger line\n"}},
	{"a selection made upward", textD, 20, 12, cat(down(7), s{"cursor-right", "cursor-right", "cursor-right", "cursor-right", "cursor-right", "begin-selection", "cursor-up", "cursor-left"}), selState{3, 6, 0, false, true, 5, 7, 3, 6, true, false, false, true, "rt\nlonger"}},
	{"one character", textD, 20, 12, s{"history-top", "begin-selection"}, selState{0, 0, 0, false, true, 0, 0, 0, 0, true, false, false, true, "l"}},
	{"no selection copies nothing", textD, 20, 12, s{"history-top"}, selState{0, 0, 0, false, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"other-end", textD, 20, 12, cat(down(6), s{"cursor-right", "begin-selection", "cursor-down", "cursor-right", "other-end", "cursor-left"}), selState{0, 6, 0, false, true, 0, 6, 2, 7, true, false, false, true, "short\nlon"}},
	{"other-end twice", textD, 20, 12, cat(down(6), s{"cursor-right", "begin-selection", "cursor-down", "-N 2 other-end"}), selState{1, 7, 0, false, true, 1, 6, 1, 7, true, false, false, true, "hort\nlo"}},
	{"clear-selection keeps the rectangle flag", textD, 20, 12, cat(down(6), s{"begin-selection", "rectangle-toggle", "clear-selection", "begin-selection", "cursor-down"}), selState{0, 7, 0, false, true, 0, 6, 0, 7, true, true, false, true, "s\nl"}},
	{"rectangle-off", textD, 20, 12, cat(down(6), s{"begin-selection", "rectangle-on", "cursor-down", "rectangle-off"}), selState{0, 7, 0, false, true, 0, 6, 0, 7, true, false, false, true, "short\nl"}},
	{"scroll-up with a selection freezes it", textB, 10, 6, s{"cursor-up", "cursor-up", "begin-selection", "cursor-up", "scroll-up", "cursor-up"}, selState{2, 1, 1, false, true, 6, 28, 5, 27, false, false, false, true, "x\nl28 xxx"}},
	{"page-up extends a selection", textB, 10, 6, s{"cursor-up", "begin-selection", "page-up"}, selState{2, 4, 4, false, true, 7, 29, 2, 25, true, false, false, true, "5\nl26 x\nl27 xx\nl28 xxx\nl29 xxxx"}},
	{"scroll-down at the bottom with -e keeps a selection", textB, 10, 6, s{"cursor-up", "begin-selection", "scroll-down"}, selState{7, 4, 0, false, true, 7, 29, 7, 29, true, false, false, true, "x"}},
	{"page-down-and-cancel keeps the mode with a selection", textB, 10, 6, s{"page-up", "begin-selection", "page-down-and-cancel"}, selState{0, 5, 0, false, true, 4, 26, 0, 30, true, false, false, true, "x\nl27 xx\nl28 xxx\nl29 xxxx\n\n"}},
	{"copy-selection clears", textD, 20, 12, cat(down(6), s{"begin-selection", "cursor-right", "copy-selection"}), selState{1, 6, 0, false, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"copy-selection-and-cancel exits", textD, 20, 12, cat(down(6), s{"begin-selection", "copy-selection-and-cancel"}), selState{0, 0, 0, true, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"copy-line puts the cursor back", textD, 20, 12, cat(down(6), s{"cursor-right", "copy-line"}), selState{1, 6, 0, false, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"copy-end-of-line puts the cursor back", textD, 20, 12, cat(down(6), s{"cursor-right", "-N 2 copy-end-of-line"}), selState{1, 6, 0, false, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"copy-pipe-and-cancel exits", textD, 20, 12, cat(down(6), s{"copy-pipe-and-cancel"}), selState{0, 0, 0, true, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"append-selection clears", textD, 20, 12, cat(down(6), s{"begin-selection", "append-selection"}), selState{0, 6, 0, false, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"append-selection-and-cancel exits", textD, 20, 12, cat(down(6), s{"begin-selection", "append-selection-and-cancel"}), selState{0, 0, 0, true, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"copy-selection-no-clear keeps it", textD, 20, 12, cat(down(6), s{"begin-selection", "copy-selection-no-clear"}), selState{0, 6, 0, false, true, 0, 6, 0, 6, true, false, false, true, "s"}},
	{"copy-pipe-no-clear keeps it", textD, 20, 12, cat(down(6), s{"begin-selection", "copy-pipe-no-clear"}), selState{0, 6, 0, false, true, 0, 6, 0, 6, true, false, false, true, "s"}},
	{"copy-pipe clears", textD, 20, 12, cat(down(6), s{"begin-selection", "copy-pipe"}), selState{0, 6, 0, false, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"copy-line-and-cancel exits", textD, 20, 12, cat(down(6), s{"copy-line-and-cancel"}), selState{0, 0, 0, true, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"copy-pipe-line", textD, 20, 12, cat(down(6), s{"copy-pipe-line"}), selState{0, 6, 0, false, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"copy-pipe-line-and-cancel exits", textD, 20, 12, cat(down(6), s{"copy-pipe-line-and-cancel"}), selState{0, 0, 0, true, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"copy-end-of-line-and-cancel exits", textD, 20, 12, cat(down(6), s{"copy-end-of-line-and-cancel"}), selState{0, 0, 0, true, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"copy-pipe-end-of-line", textD, 20, 12, cat(down(6), s{"copy-pipe-end-of-line"}), selState{0, 6, 0, false, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"copy-pipe-end-of-line-and-cancel exits", textD, 20, 12, cat(down(6), s{"copy-pipe-end-of-line-and-cancel"}), selState{0, 0, 0, true, false, 0, 0, 0, 0, false, false, false, false, ""}},
	{"rectangle-toggle with no selection lets the cursor past the end", textD, 20, 12, cat(down(9), s{"end-of-line", "rectangle-toggle", "cursor-up"}), selState{3, 8, 0, false, false, 0, 0, 0, 0, false, true, false, false, ""}},
}

func TestSelectionCases(t *testing.T) {
	for _, tc := range selectionCases {
		if got := runSel(t, tc.text, tc.w, tc.h, tc.cmds); got != tc.want {
			t.Errorf("%s:\n got %v\nwant %v", tc.name, got, tc.want)
		}
	}
}

// What each copy command copied, as tmux's show-buffer shows it after
// running it alone (checked by TestTmuxCompareSelection).
func TestCopyCommandsText(t *testing.T) {
	for _, tc := range []struct {
		cmds []string
		want string
	}{
		{cat(down(6), s{"cursor-right", "copy-line"}), "short"},
		{cat(down(6), s{"cursor-right", "-N 2 copy-line"}), "short\nlonger line"},
		{cat(down(6), s{"cursor-right", "copy-end-of-line"}), "hort"},
		{cat(down(1), s{"cursor-right", "copy-end-of-line"}), "AAAAAAAAABBBBBBBBBBCCCCC"},
		{cat(down(4), s{"copy-line"}), "\n"},
	} {
		v := start(textD, 20, 12)
		var got []byte
		for _, c := range tc.cmds {
			f := strings.Fields(c)
			n := 1
			if len(f) == 3 {
				fmt.Sscan(f[1], &n)
			}
			r, _ := v.Do(f[len(f)-1], n)
			if r.Copied {
				got = r.Text
			}
		}
		if string(got) != tc.want {
			t.Errorf("%v: copied %q, want %q", tc.cmds, got, tc.want)
		}
	}
}

// A copy with no selection asks for the match at the cursor.
func TestCopyWithoutSelection(t *testing.T) {
	v := start(textD, 20, 12)
	r, _ := v.Do("copy-pipe-and-cancel", 1)
	if !r.Copied || !r.AtCursor || r.Text != nil || !r.Exit {
		t.Errorf("%+v", r)
	}
	r, _ = v.Do("cursor-up", 1)
	if r.Copied {
		t.Errorf("a motion copied: %+v", r)
	}
}

func TestRegionContains(t *testing.T) {
	// Draws each region on a 6x3 view, # for a selected cell.
	draw := func(r Region) string {
		var b strings.Builder
		for y := range 3 {
			for x := range 6 {
				if r.Contains(x, y) {
					b.WriteByte('#')
				} else {
					b.WriteByte('.')
				}
			}
			b.WriteByte('|')
		}
		return b.String()
	}
	for _, tc := range []struct {
		r    Region
		want string
	}{
		{Region{SX: 2, SY: 0, EX: 3, EY: 2}, "..####|######|####..|"},
		{Region{SX: 3, SY: 2, EX: 2, EY: 0}, "..####|######|####..|"},
		{Region{SX: 0, SY: 2, EX: 2, EY: 0}, "..####|######|#.....|"}, // tmux highlights nothing of row 2, but copies its first cell
		{Region{SX: 4, SY: 1, EX: 1, EY: 1}, "......|.####.|......|"},
		{Region{SX: 1, SY: 1, EX: 4, EY: 1}, "......|.####.|......|"},
		{Region{SX: 1, SY: 0, EX: 3, EY: 2, Rect: true}, ".###..|.###..|.###..|"},
		{Region{SX: 4, SY: 2, EX: 2, EY: 1, Rect: true}, "......|..###.|..###.|"},
	} {
		if got := draw(tc.r); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.r, got, tc.want)
		}
	}
}

// An end below the view selects nothing of the bottom row when the other
// end is one past that row's last column: the copy takes nothing there.
func TestSelectionBelowView(t *testing.T) {
	v := New(newGrid(5, 3, "abcde\nfghij\nklmno"), 1, 4, 0)
	v.Do("history-top", 1)
	v.sel = selection{on: true, start: Pos{Y: 0, X: 5}, end: Pos{Y: 2, X: 1}, drag: dragNone}
	r, _ := v.Do("copy-selection-no-clear", 1)
	if got := highlighted(v); got != "" || string(r.Text) != "\nfghij\nkl" {
		t.Errorf("highlight %q, copied %q", got, r.Text)
	}
	// Short of the last column, the bottom row is highlighted from it.
	v.sel.start.X = 3
	if got := highlighted(v); got != "3,0 4,0" {
		t.Errorf("highlight %q", got)
	}
}

// The region is clipped to the view, and hidden when all off one side.
func TestSelectionRegion(t *testing.T) {
	v := start(textB, 10, 6)
	v.Do("history-top", 1)
	v.Do("begin-selection", 1)
	v.Do("cursor-down", 3)
	if r, ok := v.Selection(); !ok || r != (Region{SX: 0, SY: 0, EX: 0, EY: 3}) {
		t.Errorf("in view: %+v %v", r, ok)
	}
	v.Do("page-down", 1) // the start goes above the view
	if r, ok := v.Selection(); !ok || r.SY != 0 || r.SX != 0 {
		t.Errorf("start above: %+v %v", r, ok)
	}
	v.Do("scroll-down", 20) // freezes it, then scrolls it all out of view
	if _, ok := v.Selection(); ok {
		t.Error("a selection all above the view is shown")
	}
	if !v.HasSelection() {
		t.Error("scrolling dropped the selection")
	}
}

// A resize keeps the selection, clamped or put back; a refresh clears it
// but keeps the rectangle flag, as tmux's clear-selection does.
func TestSelectionResizeRefresh(t *testing.T) {
	v := start(textD, 20, 12)
	for _, c := range cat(down(6), s{"begin-selection", "rectangle-toggle", "rectangle-toggle", "cursor-down", "cursor-right"}) {
		v.Do(c, 1)
	}
	copied := func() string {
		saved := v.Save()
		r, _ := v.Do("copy-selection-no-clear", 1)
		v.Restore(saved)
		return string(r.Text)
	}
	if got := copied(); got != "short\nlo" {
		t.Fatalf("before: copied %q", got)
	}
	ps := v.SelectionPoints()
	if want := []Pos{{Y: 6, X: 0}, {Y: 7, X: 1}, {}, {}, {}}; fmt.Sprint(ps) != fmt.Sprint(want) {
		t.Fatalf("points %v, want %v", ps, want)
	}
	// At 10 columns the wrapped line takes a row more: "short" is row 7
	// and "longer line" row 8, as a caller tracking the points finds.
	g := newGrid(10, 6, textD)
	v.Resize(g, 6, Pos{Y: 8, X: 1}, 5)
	if !v.HasSelection() {
		t.Fatal("resize cleared the selection")
	}
	moved := []Pos{{Y: 7, X: 0}, {Y: 8, X: 1}, {}, {}, {}}
	v.SetSelectionPoints(slices.Clone(moved))
	if got := v.SelectionPoints(); fmt.Sprint(got) != fmt.Sprint(moved) {
		t.Errorf("points after the resize %v, want %v", got, moved)
	}
	if got := copied(); got != "short\nlo" {
		t.Errorf("after: copied %q", got)
	}
	v.Do("rectangle-on", 1)
	v.Refresh(g, 6)
	if v.HasSelection() || !v.rect {
		t.Errorf("refresh: selection %v, rect %v", v.HasSelection(), v.rect)
	}
}

// A change of width clears a rectangle selection (its columns no longer
// mean what was picked); a change of height keeps it, and a change of
// width keeps a normal or line selection.
func TestResizeRectangle(t *testing.T) {
	for _, tc := range []struct {
		cmds []string
		w, h int
		kept bool
	}{
		{s{"begin-selection", "rectangle-toggle", "cursor-down"}, 10, 6, false},
		{s{"begin-selection", "rectangle-toggle", "cursor-down"}, 20, 8, true},
		{s{"begin-selection", "cursor-down"}, 10, 6, true},
		{s{"select-line", "cursor-down"}, 10, 6, true},
	} {
		v := start(textD, 20, 12)
		for _, c := range cat(down(6), tc.cmds) {
			v.Do(c, 1)
		}
		v.Resize(newGrid(tc.w, tc.h, textD), tc.h, v.Cursor(), v.Top())
		if v.HasSelection() != tc.kept {
			t.Errorf("%v to %dx%d: selection %v", tc.cmds, tc.w, tc.h, v.HasSelection())
		}
	}
}

// Every copy, with the largest count, from anywhere, reads a bounded
// number of rows: the selection's rows once each, and the motions'.
func TestCopyHugeCounts(t *testing.T) {
	var b strings.Builder
	for i := range 100000 {
		fmt.Fprintf(&b, "w%d x\n", i%10)
	}
	g := &countingGrid{testGrid: newGrid(10, 24, b.String())}
	rows := len(g.lines)
	names := Commands()
	slices.Sort(names)
	for _, name := range names {
		if isCopy, _ := CopyCommand(name); !isCopy && name != "select-line" {
			continue
		}
		v := New(g, 24, 0, 23)
		v.Do("history-top", 1)
		v.Do("begin-selection", 1)
		v.Do("history-bottom", 1)
		g.reads = 0
		r, _ := v.Do(name, math.MaxInt)
		if g.reads > 50*rows {
			t.Errorf("%s -N max read %d rows of %d", name, g.reads, rows)
		}
		if strings.HasPrefix(name, "copy-selection") || strings.HasPrefix(name, "copy-pipe") && !strings.Contains(name, "line") {
			if len(r.Text) < rows {
				t.Errorf("%s copied %d bytes of %d rows", name, len(r.Text), rows)
			}
		}
	}
}

// A copy reads rows through the grid's ASCIIRower when it has one.
type asciiGrid struct {
	*countingGrid
	ascii int
}

func (g *asciiGrid) ASCIIRow(y int) ([]byte, bool) {
	g.ascii++
	l := g.testGrid.Line(y)
	var b []byte
	for _, c := range l.Cells {
		if len(c.Text) != 1 || c.Text[0] < 0x20 || c.Text[0] > 0x7e {
			return nil, false
		}
		b = append(b, c.Text[0])
	}
	return []byte(strings.TrimRight(string(b), " ")), true
}

func TestCopyASCIIRows(t *testing.T) {
	g := &asciiGrid{countingGrid: &countingGrid{testGrid: newGrid(20, 12, textD)}}
	v := New(g, 12, 0, 11)
	for _, c := range cat(down(5), s{"begin-selection", "cursor-down", "cursor-down", "end-of-line"}) {
		v.Do(c, 1)
	}
	g.ascii = 0
	r, _ := v.Do("copy-selection-no-clear", 1)
	if string(r.Text) != "foo\nshort\nlonger line" || g.ascii < 3 {
		t.Errorf("copied %q, %d rows read as text", r.Text, g.ascii)
	}
}

// highlighted is the view's selected cells, as "x,y" in the view.
func highlighted(v *View) string {
	r, ok := v.Selection()
	if !ok {
		return ""
	}
	var out []string
	for y := range v.sy {
		for x := range v.sx {
			if r.Contains(x, y) {
				out = append(out, fmt.Sprintf("%d,%d", x, y))
			}
		}
	}
	return strings.Join(out, " ")
}

// rowCells is "x,y" for x from x0 to x1 on row y.
func rowCells(y, x0, x1 int) string {
	var out []string
	for x := x0; x <= x1; x++ {
		out = append(out, fmt.Sprintf("%d,%d", x, y))
	}
	return strings.Join(out, " ")
}

// Triggers where tmux 3.8's highlight and copy were checked (its client's
// output decoded by libghostty, and show-buffer). Where tmux highlights
// other cells than it copies (the first three), the highlight here shows
// what is copied; otherwise it is tmux's.
func TestSelectionHighlightMatchesCopy(t *testing.T) {
	t9 := func() string {
		var b strings.Builder
		for i := 1; i <= 30; i++ {
			fmt.Fprintf(&b, "abcdefgh%02d\n", i)
		}
		return b.String()
	}()
	for _, tc := range []struct {
		name      string
		text      string
		w, h      int
		cmds      []string
		copied    string
		highlight string
	}{
		// tmux highlights the whole row.
		{"V, C-v, h h h", "hello world\n", 20, 5, s{"history-top", "select-line", "rectangle-toggle", "cursor-left", "cursor-left", "cursor-left"},
			"hello wo", rowCells(0, 0, 7)},
		// tmux highlights columns 0 to 2.
		{"a rectangle frozen by scroll-up, then moved", t9, 20, 6, s{"cursor-up", "cursor-up", "start-of-line", "begin-selection", "rectangle-toggle", "cursor-right", "cursor-right", "cursor-up", "scroll-up", "cursor-right", "cursor-right", "cursor-right"},
			"cdef\ncdef", rowCells(3, 2, 5) + " " + rowCells(4, 2, 5)},
		{"a rectangle frozen by scroll-down, then moved", t9, 20, 6, s{"page-up", "start-of-line", "begin-selection", "rectangle-toggle", "cursor-right", "cursor-right", "cursor-down", "scroll-down", "cursor-right", "cursor-right", "cursor-right"},
			"cdef\ncdef", rowCells(3, 2, 5) + " " + rowCells(4, 2, 5)},
		// tmux highlights nothing of the second row.
		{"up from a column 0 anchor", "abc\ndef\n", 20, 5, s{"history-top", "cursor-down", "begin-selection", "cursor-up", "cursor-right"},
			"bc\nd", rowCells(0, 1, 19) + " 0,1"},
		{"a vertical motion that can't move", "abcdef\nx\n$ ", 10, 3, s{"history-top", "cursor-down", "begin-selection", "next-paragraph", "cursor-down"},
			"x\n$\n", rowCells(1, 0, 9) + " " + rowCells(2, 0, 1)},
		{"a rectangle through wide characters, columns 1 to 3", "ab\n漢字x\ncdefg\n", 20, 5, s{"history-top", "cursor-right", "begin-selection", "rectangle-toggle", "cursor-down", "cursor-down", "cursor-right", "cursor-right"},
			"b\n字\ndef", rowCells(0, 1, 3) + " " + rowCells(1, 1, 3) + " " + rowCells(2, 1, 3)},
		{"a rectangle through wide characters, columns 0 to 2", "ab\n漢字x\ncdefg\n", 20, 5, s{"history-top", "begin-selection", "rectangle-toggle", "cursor-down", "cursor-down", "cursor-right", "cursor-right"},
			"ab\n漢字\ncde", rowCells(0, 0, 2) + " " + rowCells(1, 0, 2) + " " + rowCells(2, 0, 2)},
	} {
		var v *View
		if tc.text == "abcdef\nx\n$ " {
			// The prompt line has no newline: the cursor stays on it.
			v = New(newGrid(tc.w, tc.h, tc.text), tc.h, 2, 2)
		} else {
			v = start(tc.text, tc.w, tc.h)
		}
		for _, c := range tc.cmds {
			v.Do(c, 1)
		}
		if got := highlighted(v); got != tc.highlight {
			t.Errorf("%s: highlight\n %s\nwant\n %s", tc.name, got, tc.highlight)
		}
		r, _ := v.Do("copy-selection-no-clear", 1)
		if string(r.Text) != tc.copied {
			t.Errorf("%s: copied %q, want %q", tc.name, r.Text, tc.copied)
		}
	}
}

// A wrapped row that ends in a spacer (a wide character didn't fit) ends
// before it: the spacer isn't text, and the row has no line end.
func TestCopySpacer(t *testing.T) {
	g := &testGrid{cols: 6, lines: []Line{
		{Cells: []Cell{{Text: "a", Width: 1}, {Text: "b", Width: 1}, {Text: "c", Width: 1}, {Text: "d", Width: 1}, {Text: "e", Width: 1}, {Width: 1, Spacer: true}}, Wrapped: true},
		{Cells: []Cell{{Text: "漢", Width: 2}, {Width: 0}, {Text: "f", Width: 1}, {Text: "g", Width: 1}}},
		{},
	}}
	for _, tc := range []struct {
		end  Pos
		want string
	}{
		{Pos{Y: 1, X: 0}, "abcde漢"},
		{Pos{Y: 0, X: 4}, "abcde"},
		{Pos{Y: 1, X: 3}, "abcde漢fg"},
	} {
		v := New(g, 3, 0, 0)
		v.Do("begin-selection", 1)
		v.MoveTo(tc.end)
		r, _ := v.Do("copy-selection-no-clear", 1)
		if string(r.Text) != tc.want {
			t.Errorf("to %+v: copied %q, want %q", tc.end, r.Text, tc.want)
		}
	}
}

// The match at a cursor one past a full row is one ending at the row's
// last cell, never one starting on the next row.
func TestMatchAtCursorPastRow(t *testing.T) {
	for _, tc := range []struct {
		pattern, want string
	}{{"xyz", ""}, {"def", "def"}} {
		r := newSearcher("abcdef\nxyz\n", 6, 4)
		if err := r.do([]string{"search-backward", tc.pattern}); err != nil {
			t.Fatal(err)
		}
		r.v.cx, r.v.cy = 6, 0
		if got := r.s.MatchAtCursor(r.v, r.text); string(got) != tc.want {
			t.Errorf("%s: %q, want %q", tc.pattern, got, tc.want)
		}
	}
}

// Save and Restore put back everything a copy command changed.
func TestSaveRestore(t *testing.T) {
	v := start(textB, 10, 6)
	for _, c := range []string{"page-up", "begin-selection", "cursor-down", "rectangle-toggle"} {
		v.Do(c, 1)
	}
	saved := v.Save()
	before, sel, rect := v.state(), v.sel, v.rect
	r, _ := v.Do("copy-selection-and-cancel", 1)
	if !r.Exit || v.HasSelection() {
		t.Fatalf("%+v", r)
	}
	v.Do("history-top", 1)
	v.Restore(saved)
	if v.state() != before || v.sel != sel || v.rect != rect {
		t.Errorf("restored %+v %+v %v, want %+v %+v %v", v.state(), v.sel, v.rect, before, sel, rect)
	}
}

// The selection and copy commands clear the search highlights, as tmux
// marks them CLEAR_ALWAYS; the -no-clear copies and other-end
// (CLEAR_EMACS_ONLY) keep them.
func TestSelectionCommandsClearSearch(t *testing.T) {
	keep := map[string]bool{"copy-selection-no-clear": true, "copy-pipe-no-clear": true, "other-end": true}
	for _, name := range Commands() {
		if isCopy, _ := CopyCommand(name); !isCopy && !strings.Contains(name, "selection") && !strings.HasPrefix(name, "rectangle-") && name != "select-line" && name != "other-end" {
			continue
		}
		r := newSearcher(textD, 20, 12)
		for _, argv := range [][]string{{"history-top"}, {"search-forward", "o"}, {"begin-selection"}, {"search-forward", "o"}, {name}} {
			if err := r.do(argv); err != nil {
				t.Fatal(err)
			}
		}
		if r.s.Marking != keep[name] {
			t.Errorf("%s: highlights %v after it", name, r.s.Marking)
		}
	}
}
