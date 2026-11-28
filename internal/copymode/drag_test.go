package copymode

import (
	"fmt"
	"strings"
	"testing"
)

// numbered is lines "l1" to "ln", one a row.
func numbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "l%d\n", i)
	}
	return b.String()
}

func copied(t *testing.T, v *View) string {
	t.Helper()
	r, err := v.Do("copy-selection-no-clear", 1)
	if err != nil {
		t.Fatal(err)
	}
	return string(r.Text)
}

func TestPointerTo(t *testing.T) {
	v := start("abc\nlonger line\n\nx\n", 12, 5) // rows: abc, longer line, "", x, ""
	for _, tc := range []struct {
		x, y         int
		wantX, wantY int
	}{
		{1, 0, 1, 0},
		{9, 0, 2, 0},  // past abc's end: its last character
		{20, 1, 2, 0}, // off the view: ignored
		{-1, 1, 2, 0},
		{4, 5, 2, 0},
		{11, 1, 10, 1},
		{5, 2, 0, 2}, // an empty line
	} {
		v.PointerTo(tc.x, tc.y)
		if v.cx != tc.wantX || v.cy != tc.wantY {
			t.Errorf("PointerTo(%d, %d): cursor %d,%d, want %d,%d", tc.x, tc.y, v.cx, v.cy, tc.wantX, tc.wantY)
		}
	}
}

func TestStartDrag(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(v *View)
		px, py int
		moves  [][2]int
		want   string
		edge   int
	}{
		{"down and left", nil, 1, 1, [][2]int{{2, 1}, {2, 3}, {0, 4}}, "6\nl7\nl8\nl", 0},
		{"up", nil, 2, 3, [][2]int{{1, 2}}, "7\nl8", 0},
		{"one cell", nil, 1, 2, [][2]int{{1, 2}}, "7", 0},
		// A press on a selection's end drags that end; the other stays.
		{"grab the end", func(v *View) {
			v.StartDrag(0, 2, 1, 3)
			v.EndDrag()
		}, 1, 3, [][2]int{{1, 4}}, "l7\nl8\nl9", 0},
		{"grab the start", func(v *View) {
			v.StartDrag(0, 2, 1, 3)
			v.EndDrag()
		}, 0, 2, [][2]int{{0, 1}}, "l6\nl7\nl8", 0},
		// Inside, nearer the start than the end: the start.
		{"inside, nearer the start", func(v *View) {
			v.StartDrag(0, 1, 1, 4)
			v.EndDrag()
		}, 1, 1, [][2]int{{0, 2}}, "l7\nl8\nl9", 0},
		// Off the selection: a new one.
		{"off the selection", func(v *View) {
			v.StartDrag(0, 1, 1, 2)
			v.EndDrag()
		}, 0, 4, [][2]int{{1, 4}}, "l9", 0},
		// A line selection becomes a character one, its start (nearer, on
		// a tie) dragged; the end stays past l6's end.
		{"line selection", func(v *View) {
			v.toLine(1)
			v.Do("select-line", 1)
		}, 1, 1, [][2]int{{0, 2}}, "\nl", 0},
		{"top edge", nil, 1, 2, [][2]int{{1, -3}}, "4\nl5\nl6\nl7", -1},
		{"bottom edge at the bottom", nil, 0, 2, [][2]int{{1, 9}}, "l7\nl8\nl9\n\n", 1},
	} {
		v := start(numbered(9), 6, 6) // view l5..l9 and a blank row
		if tc.setup != nil {
			tc.setup(v)
		}
		edge := v.StartDrag(tc.px, tc.py, tc.px, tc.py)
		for _, m := range tc.moves {
			edge = v.DragTo(m[0], m[1])
		}
		if !v.Dragging {
			t.Errorf("%s: not dragging", tc.name)
		}
		if got := copied(t, v); got != tc.want || edge != tc.edge {
			t.Errorf("%s: copied %q edge %d, want %q edge %d", tc.name, got, edge, tc.want, tc.edge)
		}
		v.EndDrag()
		if v.Dragging || v.sel.drag != dragNone {
			t.Errorf("%s: EndDrag left dragging %v, drag %v", tc.name, v.Dragging, v.sel.drag)
		}
		// The selection stays, and no longer follows the cursor.
		before := copied(t, v)
		v.Do("cursor-up", 1)
		if copied(t, v) != before {
			t.Errorf("%s: the selection followed the cursor after EndDrag", tc.name)
		}
	}
}

// Beyond an edge the view scrolls a line a step, the cursor on the edge
// row and the selection following, until the history ends.
func TestDragScroll(t *testing.T) {
	v := start(numbered(9), 6, 6) // view l5..l9 and a blank row
	if e := v.StartDrag(1, 2, 1, -1); e != -1 {
		t.Fatalf("edge %d", e)
	}
	n := 1
	for v.DragScroll(1, -1) {
		n++
		if n > 10 {
			t.Fatal("no end")
		}
	}
	if oy, h := v.Position(); oy != h || n != 4 || v.cy != 0 {
		t.Errorf("scrolled %d, oy %d of %d, cy %d", n, oy, h, v.cy)
	}
	if got := copied(t, v); got != "1\nl2\nl3\nl4\nl5\nl6\nl7" {
		t.Errorf("copied %q", got)
	}
	// Back down, beyond the bottom: to the bottom and no further.
	for range 4 {
		v.DragTo(0, 9)
	}
	if v.DragScroll(0, 1) {
		t.Error("scrolled past the bottom")
	}
	if got := copied(t, v); got != "7\nl8\nl9\n\n" {
		t.Errorf("copied %q", got)
	}
	// A one-row view scrolls only for a pointer beyond its row.
	v = start(numbered(4), 4, 1)
	if e := v.StartDrag(0, 0, 1, 0); e != 0 {
		t.Errorf("one row: edge %d on the row", e)
	}
	if e := v.DragTo(1, -1); e != -1 {
		t.Errorf("one row: edge %d above", e)
	}
}

// During a drag the scroll commands don't freeze the selection.
func TestDraggingSkipsFreeze(t *testing.T) {
	for _, dragging := range []bool{false, true} {
		v := start(numbered(20), 6, 5)
		v.StartDrag(1, 2, 1, 3)
		if !dragging {
			v.Dragging = false
		}
		v.Do("scroll-up", 2)
		v.Do("scroll-down", 1)
		if frozen := v.sel.drag == dragNone; frozen == dragging {
			t.Errorf("dragging %v: frozen %v", dragging, frozen)
		}
	}
}

// On a wide character's right half, as tmux 3.8 does (checked through a
// pty, mode-keys vi, 漢漢漢): a selection from the first's right half to
// the second's copies the second only; a selection of just a right half
// copies nothing at all (no empty copy).
func TestDragWide(t *testing.T) {
	for _, tc := range []struct {
		px, x int
		want  string
		none  bool
	}{
		{1, 3, "漢", false},
		{1, 1, "", true},
		{3, 3, "", true},
	} {
		v := start("a\nb\n漢漢漢\nxyz\n", 20, 8)
		v.StartDrag(tc.px, 2, tc.px+1, 2)
		v.DragTo(tc.x, 2)
		v.EndDrag()
		r, _ := v.Do("copy-pipe-and-cancel", 1)
		if string(r.Text) != tc.want || (r.Text == nil) != tc.none {
			t.Errorf("%d to %d: copied %q (nil %v)", tc.px, tc.x, r.Text, r.Text == nil)
		}
	}
}

// On the view's top or bottom row the drag does as tmux's
// window_copy_drag_update: a line of scroll only when the motion changed
// the cursor's row or left its column as it was, so dragging along the
// row selects just what is dragged over. Beyond the view, it scrolls.
func TestDragOnEdgeRow(t *testing.T) {
	// The bottom row of a view scrolled back: l29 l30 ... l34 shown.
	v := start(numbered(40), 6, 6)
	v.Do("scroll-up", 7)
	oy, _ := v.Position()
	if e := v.StartDrag(0, 5, 1, 5); e != 0 {
		t.Errorf("bottom row: edge %d", e)
	}
	v.DragTo(2, 5)
	if o, _ := v.Position(); o != oy {
		t.Errorf("bottom row: scrolled from %d to %d", oy, o)
	}
	if got := copied(t, v); got != "l34" {
		t.Errorf("bottom row: copied %q", got)
	}
	// Arriving on the row from above scrolls a line, once.
	v.DragTo(2, 4)
	v.DragTo(2, 5)
	if o, _ := v.Position(); o != oy-1 {
		t.Errorf("arriving on the bottom row: position %d, want %d", o, oy-1)
	}

	// The top row, with history above.
	v = start(numbered(40), 6, 6)
	v.Do("scroll-up", 7)
	oy, _ = v.Position()
	v.StartDrag(0, 0, 1, 0)
	v.DragTo(2, 0)
	if o, _ := v.Position(); o != oy {
		t.Errorf("top row: scrolled from %d to %d", oy, o)
	}
	if got := copied(t, v); got != "l29" {
		t.Errorf("top row: copied %q", got)
	}
	// A motion on the row that leaves the column (and row) unchanged
	// scrolls, as in tmux.
	v.DragTo(9, 0) // clamped to the line's last column, 2: unchanged
	if o, _ := v.Position(); o != oy+1 {
		t.Errorf("top row, column unchanged: position %d, want %d", o, oy+1)
	}
	// A row beyond scrolls (and reports the edge, for the timer).
	if e := v.DragTo(1, -1); e != -1 {
		t.Errorf("beyond the top: edge %d", e)
	}
	if o, _ := v.Position(); o != oy+2 {
		t.Errorf("beyond the top: position %d, want %d", o, oy+2)
	}
}
