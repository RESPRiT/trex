package layout

import (
	"fmt"
	"math"
	"math/rand"
	"testing"

	"github.com/RESPRiT/trex/internal/rex"
)

func leaf(id string) rex.Node { return rex.Node{BlockID: id} }

func split(id, dir string, ratio float64, before, after rex.Node) rex.Node {
	return rex.Node{Split: &rex.Split{SplitID: id, Direction: dir, Ratio: ratio, Before: before, After: after}}
}

// four is (a / d) | (b / c): the 4-pane layout the live probe used.
func four() rex.Node {
	return split("root", "horizontal", 0.5,
		split("left", "vertical", 0.5, leaf("a"), leaf("d")),
		split("right", "vertical", 0.5, leaf("b"), leaf("c")))
}

func TestFindBorderTwoPanes(t *testing.T) {
	for _, tt := range []struct {
		dir        string
		line       Rect
		vertical   bool
		in, out    [][2]int
		area       Rect
		wantBefore int
	}{
		{"horizontal", Rect{40, 0, 1, 24}, true, [][2]int{{40, 0}, {40, 23}, {40, 12}},
			[][2]int{{39, 0}, {41, 0}, {40, 24}, {40, -1}, {0, 0}, {80, 0}}, Rect{0, 0, 81, 24}, 40},
		{"vertical", Rect{0, 12, 80, 1}, false, [][2]int{{0, 12}, {79, 12}},
			[][2]int{{0, 11}, {0, 13}, {80, 12}, {0, 0}, {0, 24}}, Rect{0, 0, 80, 25}, 12},
	} {
		res := Compute(window(split("s", tt.dir, 0.5, leaf("a"), leaf("b"))), tt.area)
		for _, c := range tt.in {
			b, ok := res.FindBorder(c[0], c[1])
			if !ok {
				t.Fatalf("%s: (%d,%d) not a border", tt.dir, c[0], c[1])
			}
			want := Border{SplitID: "s", Direction: tt.dir, Before: "a", After: "b", Ratio: 0.5, Line: tt.line, Split: tt.area, MinBefore: 1, MinAfter: 1}
			if b != want {
				t.Errorf("%s: (%d,%d) = %+v, want %+v", tt.dir, c[0], c[1], b, want)
			}
			if b.Vertical() != tt.vertical || b.Cells(b.Ratio) != tt.wantBefore {
				t.Errorf("%s: vertical %v cells %d", tt.dir, b.Vertical(), b.Cells(b.Ratio))
			}
		}
		for _, c := range tt.out {
			if b, ok := res.FindBorder(c[0], c[1]); ok {
				t.Errorf("%s: (%d,%d) found %+v, want none", tt.dir, c[0], c[1], b)
			}
		}
	}
}

// The junctions belong to the line that runs through them; FindBorders
// adds the lines ending against them, as tmux drags both.
func TestFindBorderJunctions(t *testing.T) {
	// a | (b / c), 81x25: the ├ at (40, 12).
	res := Compute(window(split("root", "horizontal", 0.5, leaf("a"),
		split("right", "vertical", 0.5, leaf("b"), leaf("c")))), Rect{0, 0, 81, 25})
	if r := res.BorderRune(40, 12); r != '├' {
		t.Fatalf("rune %q", r)
	}
	for _, tt := range []struct {
		x, y int
		own  string
		all  []string
	}{
		{40, 12, "root", []string{"root", "right"}},  // ├
		{41, 12, "right", []string{"right", "root"}}, // the row's end, next to the column
		{60, 12, "right", []string{"right"}},
		{40, 3, "root", []string{"root"}},
		{80, 12, "right", []string{"right"}}, // the row's end at the window's edge
	} {
		b, ok := res.FindBorder(tt.x, tt.y)
		if !ok || b.SplitID != tt.own {
			t.Errorf("(%d,%d) = %q %v, want %q", tt.x, tt.y, b.SplitID, ok, tt.own)
		}
		var got []string
		for _, b := range res.FindBorders(tt.x, tt.y, nil) {
			got = append(got, b.SplitID)
		}
		if fmt.Sprint(got) != fmt.Sprint(tt.all) {
			t.Errorf("(%d,%d) FindBorders = %v, want %v", tt.x, tt.y, got, tt.all)
		}
	}

	// (a / d) | (b / c), 81x25: the ┼ at (40, 12).
	res = Compute(window(four()), Rect{0, 0, 81, 25})
	if r := res.BorderRune(40, 12); r != '┼' {
		t.Fatalf("rune %q", r)
	}
	b, _ := res.FindBorder(40, 12)
	if b.SplitID != "root" || b.Before != "d" || b.After != "b" {
		t.Errorf("┼ = %+v, want root between d and b", b)
	}
	var got []string
	for _, b := range res.FindBorders(40, 12, nil) {
		got = append(got, b.SplitID)
	}
	if fmt.Sprint(got) != "[root right left]" {
		t.Errorf("┼ FindBorders = %v", got)
	}
	if l, _ := res.FindBorder(10, 12); l.SplitID != "left" || l.Before != "a" || l.After != "d" || l.Split != (Rect{0, 0, 40, 25}) || l.Line != (Rect{0, 12, 40, 1}) {
		t.Errorf("left = %+v", l)
	}
	if got := res.FindBorders(10, 10, nil); len(got) != 0 {
		t.Errorf("a pane cell: %v", got)
	}
}

// Splits too small to divide draw nothing and have no border; a zoomed
// layout has none.
func TestFindBorderMinimum(t *testing.T) {
	w := window(split("s", "horizontal", 0.5, leaf("a"), leaf("b")))
	res := Compute(w, Rect{0, 0, 3, 2})
	if b, ok := res.FindBorder(1, 0); !ok || b.Line != (Rect{1, 0, 1, 2}) || b.RatioFor(5) != 0.5 || b.RatioFor(-3) != 0.5 {
		t.Errorf("3 wide: %+v %v", b, ok)
	}
	res = Compute(w, Rect{0, 0, 2, 2})
	for x := range 2 {
		if _, ok := res.FindBorder(x, 0); ok {
			t.Errorf("2 wide: border at %d", x)
		}
	}
	if _, _, ok := res.PaneBorder("a", Right); ok {
		t.Error("2 wide: PaneBorder found one")
	}
	// nested: the inner split has no room, the outer one does
	res = Compute(window(split("o", "vertical", 0.5,
		split("i", "horizontal", 0.5, leaf("a"), leaf("b")), leaf("c"))), Rect{0, 0, 2, 5})
	if b, ok := res.FindBorder(0, 2); !ok || b.SplitID != "o" || b.Before != "b" {
		t.Errorf("outer: %+v %v", b, ok)
	}
	if _, _, ok := res.PaneBorder("a", Right); ok {
		t.Error("undrawn inner split: PaneBorder found one")
	}

	z := window(four())
	z.TiledZoomedBlockID = "a"
	res = Compute(z, Rect{0, 0, 81, 25})
	if _, ok := res.FindBorder(40, 12); ok || len(res.FindBorders(40, 12, nil)) != 0 {
		t.Error("zoomed: found a border")
	}
	if _, _, ok := res.PaneBorder("a", Right); ok {
		t.Error("zoomed: PaneBorder found one")
	}
	if _, ok := res.Border("root"); ok {
		t.Error("zoomed: Border found one")
	}
	if _, ok := res.BorderBetween("a", "b"); ok {
		t.Error("zoomed: BorderBetween found one")
	}
	full := Compute(window(four()), Rect{0, 0, 81, 25})
	if got := res.DragRatios(full.FindBorders(40, 12, nil), 3, 3, nil); len(got) != 0 {
		t.Errorf("zoomed: DragRatios %+v", got)
	}
	for y := range 25 {
		for x := range 81 {
			if _, ok := res.FindBorder(x, y); ok {
				t.Fatalf("zoomed: border at (%d,%d)", x, y)
			}
		}
	}
	// a view without split IDs: Border finds nothing by ""
	res = Compute(window(split("", "horizontal", 0.5, leaf("a"), leaf("b"))), Rect{0, 0, 81, 25})
	if _, ok := res.FindBorder(40, 0); !ok {
		t.Error("no split ID: no border")
	}
	if b, ok := res.Border(""); ok {
		t.Errorf("Border(\"\") = %+v", b)
	}
}

// randomTree builds a tree of n leaves with random directions and ratios.
func randomTree(r *rand.Rand, n int, next *int) rex.Node {
	if n == 1 {
		*next++
		return leaf(fmt.Sprintf("b%d", *next))
	}
	k := 1 + r.Intn(n-1)
	dir := "horizontal"
	if r.Intn(2) == 0 {
		dir = "vertical"
	}
	*next++
	id := fmt.Sprintf("s%d", *next)
	ratio := r.Float64()
	if r.Intn(5) == 0 { // extremes the server accepts
		ratio = []float64{0.001, 0.999, 0.5}[r.Intn(3)]
	}
	return split(id, dir, ratio, randomTree(r, k, next), randomTree(r, n-k, next))
}

// FindBorder agrees with what is drawn, over random trees and sizes, small
// ones included where splits can't divide.
func TestFindBorderMatchesIsBorder(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for iter := range 400 {
		next := 0
		root := randomTree(r, 1+r.Intn(8), &next)
		area := Rect{r.Intn(3), r.Intn(3), 1 + r.Intn(60), 1 + r.Intn(30)}
		res := Compute(window(root), area)
		for y := area.Y - 1; y <= area.Y+area.H; y++ {
			for x := area.X - 1; x <= area.X+area.W; x++ {
				b, ok := res.FindBorder(x, y)
				if ok != res.IsBorder(x, y) {
					t.Fatalf("iter %d %+v: (%d,%d) FindBorder %v, IsBorder %v", iter, area, x, y, ok, res.IsBorder(x, y))
				}
				if !ok {
					continue
				}
				if !b.Line.Contains(x, y) || !b.Split.Contains(x, y) || b.Before == "" || b.After == "" {
					t.Fatalf("iter %d: (%d,%d) = %+v", iter, x, y, b)
				}
				if got, _ := res.Border(b.SplitID); got != b {
					t.Fatalf("iter %d: Border(%s) = %+v, want %+v", iter, b.SplitID, got, b)
				}
				n := 0 // exactly one line holds the cell
				for _, l := range res.lines {
					if l.Line.Contains(x, y) {
						n++
					}
				}
				if n != 1 {
					t.Fatalf("iter %d: (%d,%d) on %d lines", iter, x, y, n)
				}
			}
		}
	}
}

// setRatio returns root with split id's ratio set.
func setRatio(n *rex.Node, id string, ratio float64) {
	if n.Split == nil {
		return
	}
	if n.Split.SplitID == id {
		n.Split.Ratio = ratio
	}
	setRatio(&n.Split.Before, id, ratio)
	setRatio(&n.Split.After, id, ratio)
}

// Asking for the line at a position and laying out the ratio puts it
// there exactly (clamped to leave each side a cell); the ratio read back
// from that position is the same ratio.
func TestRatioRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for iter := range 150 {
		next := 0
		root := randomTree(r, 2+r.Intn(5), &next)
		area := Rect{0, 0, 3 + r.Intn(100), 3 + r.Intn(50)}
		var ids []string
		for _, l := range Compute(window(root), area).lines {
			ids = append(ids, l.SplitID)
		}
		for _, id := range ids {
			// fresh: an ancestor's new ratio moves the splits inside it
			b, ok := Compute(window(root), area).Border(id)
			if !ok {
				continue // an ancestor left it no room
			}
			start, n := b.span()
			for pos := start - 2; pos <= start+n+1; pos++ {
				ratio := b.RatioAt(pos)
				if !(ratio > 0 && ratio < 1) {
					t.Fatalf("ratio %v out of (0,1)", ratio)
				}
				setRatio(&root, b.SplitID, ratio)
				got, ok := Compute(window(root), area).Border(b.SplitID)
				want := start + clampRule(b, pos-start)
				if !ok || got.Pos() != want {
					t.Fatalf("iter %d %s: asked %d (span %d+%d) got %d %v", iter, b.SplitID, pos, start, n, got.Pos(), ok)
				}
				if back := got.RatioAt(got.Pos()); back != ratio {
					t.Fatalf("iter %d: ratio %v back as %v", iter, ratio, back)
				}
				if got.Cells(ratio) != want-start {
					t.Fatalf("Cells %d, want %d", got.Cells(ratio), want-start)
				}
			}
		}
	}
	b := Border{Direction: "vertical", Ratio: 0.5, Line: Rect{0, 12, 80, 1}, Split: Rect{0, 0, 80, 25}}
	for _, tt := range []struct{ shift, want int }{{0, 12}, {3, 15}, {-5, 7}, {-100, 1}, {100, 23}} {
		if got := b.Cells(b.Shift(tt.shift)); got != tt.want {
			t.Errorf("Shift(%d): %d cells, want %d", tt.shift, got, tt.want)
		}
	}
	if b.RatioFor(12) != 0.5 || b.RatioFor(6) != 0.25 {
		t.Errorf("RatioFor: %v %v", b.RatioFor(12), b.RatioFor(6))
	}
}

// clampRule is RatioFor's clamp, written out: [MinBefore, n-1-MinAfter],
// widened to take in the line's cell now, within [1, n-2].
func clampRule(b Border, before int) int {
	start, n := b.span()
	lo, hi := max(b.MinBefore, 1), n-1-max(b.MinAfter, 1)
	cur := b.Pos() - start
	lo, hi = max(min(lo, cur), 1), min(max(hi, cur), n-2)
	return min(max(before, lo), hi)
}

// PaneBorder picks the border tmux 3.4's resize-pane moves (checked on a
// private tmux server: see the cases).
func TestPaneBorder(t *testing.T) {
	area := Rect{0, 0, 81, 25}
	type want struct {
		split string
		sign  int
	}
	none := want{}
	for _, tt := range []struct {
		name string
		root rex.Node
		want map[string]map[Dir]want // block -> dir -> border
	}{
		{
			// a | (b | c): tmux's three columns, nested to the right.
			"chain right", split("o", "horizontal", 0.33, leaf("a"), split("i", "horizontal", 0.5, leaf("b"), leaf("c"))),
			map[string]map[Dir]want{
				"a": {Left: {"o", -1}, Right: {"o", 1}, Up: none, Down: none},
				"b": {Left: {"i", -1}, Right: {"i", 1}}, // the middle pane: its right border
				"c": {Left: {"i", -1}, Right: {"i", 1}}, // the last: its left border, either way
			},
		},
		{
			// (a | b) | c: the same columns, nested to the left.
			"chain left", split("o", "horizontal", 0.66, split("i", "horizontal", 0.5, leaf("a"), leaf("b")), leaf("c")),
			map[string]map[Dir]want{
				"a": {Right: {"i", 1}},
				"b": {Left: {"o", -1}, Right: {"o", 1}}, // not last in the row: its right border is the outer split
				"c": {Left: {"o", -1}},
			},
		},
		{
			// ((a | b) / d) | x: tmux's B -R moved A|B, not the root
			// (the row {a, b} ends at the vertical split); D -R the
			// root; A -D the a/d border; X -L the root; X -D nothing.
			"nested", split("root", "horizontal", 0.5,
				split("v", "vertical", 0.5, split("ab", "horizontal", 0.5, leaf("a"), leaf("b")), leaf("d")), leaf("x")),
			map[string]map[Dir]want{
				"b": {Right: {"ab", 1}, Left: {"ab", -1}, Down: {"v", 1}},
				"a": {Right: {"ab", 1}, Down: {"v", 1}, Up: {"v", -1}},
				"d": {Right: {"root", 1}, Up: {"v", -1}},
				"x": {Left: {"root", -1}, Right: {"root", 1}, Down: none, Up: none},
			},
		},
		{"one pane", leaf("a"), map[string]map[Dir]want{"a": {Left: none, Right: none, Up: none, Down: none}}},
		{"four", four(), map[string]map[Dir]want{
			"a": {Right: {"root", 1}, Down: {"left", 1}},
			"c": {Left: {"root", -1}, Up: {"right", -1}, Down: {"right", 1}},
		}},
	} {
		res := Compute(window(tt.root), area)
		for block, dirs := range tt.want {
			for d, w := range dirs {
				b, sign, ok := res.PaneBorder(block, d)
				if ok != (w.split != "") || b.SplitID != w.split || sign != w.sign {
					t.Errorf("%s: %s dir %d = %q %d %v, want %q %d", tt.name, block, d, b.SplitID, sign, ok, w.split, w.sign)
				}
			}
		}
		if _, _, ok := res.PaneBorder("nope", Right); ok {
			t.Errorf("%s: a block not in the layout has a border", tt.name)
		}
	}

	// the tmux numbers: three columns 26|26|27 of 81, -R 3 on the middle
	// pane makes 26|29|24, on the last 26|29|24, -L 3 on the last
	// 26|23|30, as in tmux. -L 3 on the first makes 23|27|29 where tmux
	// makes 23|29|27: the same border moves, but Rex keeps the inner
	// split's ratio, so b and c share the cells, where tmux gives them
	// to b alone.
	root := split("o", "horizontal", 26.0/80, leaf("a"), split("i", "horizontal", 26.0/54, leaf("b"), leaf("c")))
	widths := func(rt rex.Node) string {
		var s []int
		for _, p := range Compute(window(rt), area).Panes {
			s = append(s, p.Rect.W)
		}
		return fmt.Sprint(s)
	}
	if got := widths(root); got != "[26 26 27]" {
		t.Fatalf("start %s", got)
	}
	for _, tt := range []struct {
		block string
		d     Dir
		want  string
	}{{"b", Right, "[26 29 24]"}, {"c", Right, "[26 29 24]"}, {"a", Left, "[23 27 29]"}, {"c", Left, "[26 23 30]"}} {
		rt := split("o", "horizontal", 26.0/80, leaf("a"), split("i", "horizontal", 26.0/54, leaf("b"), leaf("c")))
		res := Compute(window(rt), area)
		b, sign, _ := res.PaneBorder(tt.block, tt.d)
		setRatio(&rt, b.SplitID, b.Shift(sign*3))
		if got := widths(rt); got != tt.want {
			t.Errorf("%s dir %d by 3: %s, want %s", tt.block, tt.d, got, tt.want)
		}
	}
}

func TestFindBorderAllocs(t *testing.T) {
	res := Compute(window(four()), Rect{0, 0, 81, 25})
	buf := make([]Border, 0, 5)
	if n := testing.AllocsPerRun(100, func() {
		res.FindBorder(40, 12)
		res.FindBorder(10, 10)
		buf = res.FindBorders(40, 12, buf[:0])
	}); n != 0 {
		t.Errorf("%v allocations", n)
	}
}

func BenchmarkFindBorder(b *testing.B) {
	next := 0
	root := randomTree(rand.New(rand.NewSource(3)), 12, &next)
	res := Compute(window(root), Rect{0, 0, 200, 60})
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		res.FindBorder(i%200, (i/200)%60)
	}
}

func BenchmarkFindBorders(b *testing.B) {
	res := Compute(window(four()), Rect{0, 0, 200, 60})
	buf := make([]Border, 0, 5)
	b.ReportAllocs()
	for b.Loop() {
		buf = res.FindBorders(100, 30, buf[:0])
	}
}

// leaves counts the panes in n.
func leaves(n *rex.Node) int {
	if n.Split == nil {
		return 1
	}
	return leaves(&n.Split.Before) + leaves(&n.Split.After)
}

// clone copies a tree, so a test can change its ratios.
func clone(n rex.Node) rex.Node {
	if n.Split == nil {
		return n
	}
	s := *n.Split
	s.Before, s.After = clone(s.Before), clone(s.After)
	n.Split = &s
	return n
}

// Moving a line never takes a side below the cells its own splits need:
// (x / y) / z, z's top border dragged all the way up, stops with x and y
// one row each, as tmux stops it, where a one-cell minimum hid y.
func TestMinExtentProof(t *testing.T) {
	root := split("o", "vertical", 0.6, split("i", "vertical", 0.5, leaf("x"), leaf("y")), leaf("z"))
	area := Rect{0, 0, 40, 21}
	res := Compute(window(root), area)
	b, sign, ok := res.PaneBorder("z", Up)
	if !ok || b.SplitID != "o" || b.MinBefore != 3 || b.MinAfter != 1 {
		t.Fatalf("border %+v %v", b, ok)
	}
	setRatio(&root, "o", b.Shift(sign*100))
	got := map[string]Rect{}
	for _, p := range Compute(window(root), area).Panes {
		got[p.BlockID] = p.Rect
	}
	want := map[string]Rect{"x": {0, 0, 40, 1}, "y": {0, 2, 40, 1}, "z": {0, 4, 40, 17}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("panes %v, want %v", got, want)
	}
	// across the axis, the larger side: (a | (b / c)) above d needs 3 rows
	n := split("v", "vertical", 0.5, split("h", "horizontal", 0.5, leaf("a"), split("v2", "vertical", 0.5, leaf("b"), leaf("c"))), leaf("d"))
	if l, _ := Compute(window(n), area).Border("v"); l.MinBefore != 3 || l.MinAfter != 1 {
		t.Errorf("across: %+v", l)
	}
	if l, _ := Compute(window(n), area).Border("h"); l.MinBefore != 1 || l.MinAfter != 1 {
		t.Errorf("h: %+v", l)
	}
}

// What moving a line guarantees, over random trees whose panes are all
// drawn: the line lands within [MinBefore, n-1-MinAfter] (it was within
// it before), and when neither side has more than one split along the
// axis on any path (both minimums at most 3), every pane is still drawn.
// Deeper sides depend on their own ratios (the gap Border.MinBefore
// describes).
func TestMinExtentProperty(t *testing.T) {
	r := rand.New(rand.NewSource(4))
	checked := 0
	for iter := range 300 {
		next := 0
		root := randomTree(r, 2+r.Intn(7), &next)
		area := Rect{0, 0, 3 + r.Intn(60), 3 + r.Intn(30)}
		res := Compute(window(root), area)
		if len(res.Panes) != leaves(&root) {
			continue
		}
		for _, b := range res.lines {
			start, n := b.span()
			cur := b.Pos() - start
			if cur < b.MinBefore || cur > n-1-b.MinAfter {
				continue
			}
			for _, ratio := range []float64{b.Shift(-1000), b.Shift(-3), b.Shift(2), b.Shift(1000), b.RatioAt(start + r.Intn(n))} {
				c := clone(root)
				setRatio(&c, b.SplitID, ratio)
				after := Compute(window(c), area)
				got, ok := after.Border(b.SplitID)
				if !ok {
					t.Fatalf("iter %d: %s gone", iter, b.SplitID)
				}
				if k := got.Pos() - start; k < b.MinBefore || k > n-1-b.MinAfter {
					t.Fatalf("iter %d: %s at %d, outside [%d, %d]", iter, b.SplitID, k, b.MinBefore, n-1-b.MinAfter)
				}
				if b.MinBefore <= 3 && b.MinAfter <= 3 && len(after.Panes) != leaves(&c) {
					t.Fatalf("iter %d: %s to %v hid a pane: %d of %d", iter, b.SplitID, ratio, len(after.Panes), leaves(&c))
				}
				checked++
			}
		}
	}
	if checked < 500 {
		t.Errorf("only %d moves checked", checked)
	}
}

// Shift and RatioAt don't overflow; divide and Cells are defined for
// NaN, ±Inf and huge ratios.
func TestRatioExtremes(t *testing.T) {
	b := Border{Direction: "vertical", Ratio: 0.5, Line: Rect{0, 12, 80, 1}, Split: Rect{0, 0, 80, 25}, MinBefore: 1, MinAfter: 1}
	for _, tt := range []struct {
		name  string
		ratio float64
		want  int
	}{
		{"Shift(MaxInt)", b.Shift(math.MaxInt), 23}, {"Shift(MinInt)", b.Shift(math.MinInt), 1},
		{"RatioAt(MaxInt)", b.RatioAt(math.MaxInt), 23}, {"RatioAt(MinInt)", b.RatioAt(math.MinInt), 1},
		{"+Inf", math.Inf(1), 23}, {"-Inf", math.Inf(-1), 1}, {"1e300", 1e300, 23}, {"-1e300", -1e300, 1},
		{"NaN: where it is", math.NaN(), 12},
	} {
		if got := b.Cells(tt.ratio); got != tt.want {
			t.Errorf("%s: %d cells, want %d", tt.name, got, tt.want)
		}
	}
	// a split not at the origin: pos - start would wrap
	o := Border{Direction: "vertical", Ratio: 0.5, Line: Rect{0, 17, 80, 1}, Split: Rect{0, 5, 80, 25}, MinBefore: 1, MinAfter: 1}
	if lo, hi := o.Cells(o.RatioAt(math.MinInt)), o.Cells(o.RatioAt(math.MaxInt)); lo != 1 || hi != 23 {
		t.Errorf("offset split: RatioAt(MinInt) %d cells, RatioAt(MaxInt) %d", lo, hi)
	}
	if lo, hi := o.Cells(o.Shift(math.MinInt)), o.Cells(o.Shift(math.MaxInt)); lo != 1 || hi != 23 {
		t.Errorf("offset split: Shift(MinInt) %d cells, Shift(MaxInt) %d", lo, hi)
	}
	if before, after, ok := divide(25, math.NaN()); !ok || before != 12 || after != 12 {
		t.Errorf("divide NaN: %d %d %v", before, after, ok)
	}
	// every in-range result is what it was: exactly before/(n-1)
	for n := 3; n <= 300; n++ {
		for before := 1; before <= n-2; before++ {
			if got, _, _ := divide(n, float64(before)/float64(n-1)); got != before {
				t.Fatalf("divide(%d, %d/%d) = %d", n, before, n-1, got)
			}
		}
	}
}

func TestBorderBetween(t *testing.T) {
	for _, ids := range []bool{true, false} {
		id := func(s string) string {
			if ids {
				return s
			}
			return ""
		}
		mk := func(d rex.Node) rex.Node {
			return split(id("root"), "horizontal", 0.5,
				split(id("left"), "vertical", 0.5, leaf("a"), d),
				split(id("right"), "vertical", 0.5, leaf("b"), leaf("c")))
		}
		for _, d := range []rex.Node{leaf("d"), split(id("de"), "horizontal", 0.5, leaf("d"), leaf("e"))} {
			res := Compute(window(mk(d)), Rect{0, 0, 81, 25})
			for _, tt := range []struct {
				before, after string
				want          Rect // the line, zero for none
			}{
				{"a", "d", Rect{0, 12, 40, 1}}, {"d", "b", Rect{40, 0, 1, 25}}, {"a", "c", Rect{40, 0, 1, 25}},
				{"b", "c", Rect{41, 12, 40, 1}}, {"b", "a", Rect{}}, {"d", "a", Rect{}}, {"a", "a", Rect{}},
				{"a", "nope", Rect{}}, {"", "b", Rect{}},
			} {
				b, ok := res.BorderBetween(tt.before, tt.after)
				if ok != (tt.want != Rect{}) || b.Line != tt.want {
					t.Errorf("ids %v, d %v: (%s, %s) = %+v %v, want %+v", ids, d.Split != nil, tt.before, tt.after, b.Line, ok, tt.want)
				}
			}
		}
	}
}

// drag picks up the lines at a press, moves them by (dx, dy) with
// DragRatios, applies the ratios to a copy of the tree as the server
// would, and returns the lines' positions in the new layout, by split ID.
func drag(t *testing.T, root rex.Node, area Rect, px, py, dx, dy int) (press []Border, moved map[string]int, panes map[string]Rect) {
	t.Helper()
	res := Compute(window(root), area)
	press = res.FindBorders(px, py, nil)
	c := clone(root)
	for _, tg := range res.DragRatios(press, dx, dy, nil) {
		setRatio(&c, tg.Border.SplitID, tg.Ratio)
	}
	after := Compute(window(c), area)
	moved = map[string]int{}
	for _, b := range press {
		if l, ok := after.Border(b.SplitID); ok {
			moved[b.SplitID] = l.Pos()
		}
	}
	panes = map[string]Rect{}
	for _, p := range after.Panes {
		panes[p.BlockID] = p.Rect
	}
	return press, moved, panes
}

// Two parallel lines dragged together both land on the pointer: top /
// ((a|b) / bottom), the press on the a|b row's one-cell │ picks up a|b,
// the inner row and the outer row; dragged down 1, 3 and 6 rows, both
// rows move as far, and the a|b row stays one row tall.
func TestDragParallel(t *testing.T) {
	mk := func() rex.Node {
		return split("o", "vertical", 0.25, leaf("top"),
			split("i", "vertical", 1.0/14, split("ab", "horizontal", 0.5, leaf("a"), leaf("b")), leaf("bottom")))
	}
	area := Rect{0, 0, 40, 21}
	for _, dy := range []int{1, 3, 6} {
		press, moved, panes := drag(t, mk(), area, 20, 6, 0, dy)
		var ids []string
		for _, b := range press {
			ids = append(ids, b.SplitID)
		}
		if fmt.Sprint(ids) != "[ab i o]" {
			t.Fatalf("picked up %v", ids)
		}
		if moved["o"] != 5+dy || moved["i"] != 7+dy || moved["ab"] != 20 {
			t.Errorf("dy %d: moved %v, want o %d i %d ab 20", dy, moved, 5+dy, 7+dy)
		}
		if panes["a"].H != 1 || panes["b"].H != 1 || panes["a"].Y != 6+dy {
			t.Errorf("dy %d: a %+v b %+v", dy, panes["a"], panes["b"])
		}
	}
}

// Junctions: each line picked up moves along its own axis only, by the
// pointer's motion, whatever order the lines are given in.
func TestDragJunctions(t *testing.T) {
	area := Rect{0, 0, 81, 25}
	for _, tt := range []struct {
		name   string
		mk     func() rex.Node
		px, py int
		rune   rune
	}{
		{"├", func() rex.Node {
			return split("root", "horizontal", 0.5, leaf("a"), split("r", "vertical", 0.5, leaf("b"), leaf("c")))
		}, 40, 12, '├'},
		{"┤", func() rex.Node {
			return split("root", "horizontal", 0.5, split("l", "vertical", 0.5, leaf("a"), leaf("b")), leaf("c"))
		}, 40, 12, '┤'},
		{"┬", func() rex.Node {
			return split("root", "vertical", 0.5, leaf("a"), split("lo", "horizontal", 0.5, leaf("b"), leaf("c")))
		}, 40, 12, '┬'},
		{"┴", func() rex.Node {
			return split("root", "vertical", 0.5, split("up", "horizontal", 0.5, leaf("a"), leaf("b")), leaf("c"))
		}, 40, 12, '┴'},
		{"┼", four, 40, 12, '┼'},
	} {
		if r := Compute(window(tt.mk()), area).BorderRune(tt.px, tt.py); r != tt.rune {
			t.Fatalf("%s: rune %q", tt.name, r)
		}
		for _, d := range [][2]int{{3, 0}, {0, 2}, {3, 2}, {-5, -4}} {
			press, moved, _ := drag(t, tt.mk(), area, tt.px, tt.py, d[0], d[1])
			if len(press) < 2 {
				t.Fatalf("%s: picked up %d lines", tt.name, len(press))
			}
			for _, b := range press {
				want := b.Pos() + d[1]
				if b.Vertical() {
					want = b.Pos() + d[0]
				}
				if moved[b.SplitID] != want {
					t.Errorf("%s by %v: %s (vertical %v) at %d, want %d", tt.name, d, b.SplitID, b.Vertical(), moved[b.SplitID], want)
				}
			}
		}
	}

	// order doesn't matter; lines the layout lacks are skipped
	res := Compute(window(four()), area)
	press := res.FindBorders(40, 12, nil)
	rev := []Border{press[2], {SplitID: "gone", Direction: "vertical"}, press[1], press[0]}
	a, b := res.DragRatios(press, 3, 2, nil), res.DragRatios(rev, 3, 2, nil)
	if fmt.Sprint(a) != fmt.Sprint(b) || len(a) != 3 || a[0].Border.SplitID != "root" {
		t.Errorf("order: %+v vs %+v", a, b)
	}
	// without split IDs, by the blocks
	noIDs := split("", "horizontal", 0.5, leaf("a"), split("", "vertical", 0.5, leaf("b"), leaf("c")))
	res = Compute(window(noIDs), area)
	if got := res.DragRatios(res.FindBorders(40, 12, nil), 3, 2, nil); len(got) != 2 || got[0].Ratio != 43.0/80 || got[1].Ratio != 14.0/24 {
		t.Errorf("no IDs: %+v", got)
	}
}

func TestDragRatiosAllocs(t *testing.T) {
	res := Compute(window(four()), Rect{0, 0, 81, 25})
	press := res.FindBorders(40, 12, nil)
	dst := make([]Target, 0, 5)
	if n := testing.AllocsPerRun(100, func() { dst = res.DragRatios(press, 3, 2, dst[:0]) }); n != 0 {
		t.Errorf("%v allocations", n)
	}
}

func BenchmarkDragRatios(b *testing.B) {
	res := Compute(window(four()), Rect{0, 0, 200, 60})
	press := res.FindBorders(100, 30, nil)
	dst := make([]Target, 0, 5)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		dst = res.DragRatios(press, i%7-3, i%5-2, dst[:0])
	}
}

// A window with a floating layer: the borders are the tiled layer's, as
// Compute gives them; a border cell under the float is still found
// (visibility is the caller's question, Top's answer), and a floating
// block has no tiled border to move.
func TestFindBorderUnderFloat(t *testing.T) {
	w := window(split("s", "horizontal", 0.5, leaf("a"), leaf("b")))
	w.Layers = append(w.Layers, rex.Layer{LayerID: "f", Kind: "floating", Bounds: [4]float64{0.3, 0.3, 0.4, 0.4},
		Layout: &rex.Node{Split: &rex.Split{SplitID: "fs", Direction: "horizontal", Ratio: 0.5,
			Before: rex.Node{BlockID: "f1"}, After: rex.Node{BlockID: "f2"}}}})
	area := Rect{0, 0, 81, 25}
	res := ComputeWindow(w, area)
	if fmt.Sprint(res.lines) != fmt.Sprint(Compute(w, area).lines) {
		t.Errorf("lines %v, want the tiled layer's", res.lines)
	}
	if top := res.Top(40, 12); top.Kind == TopBorder {
		t.Fatalf("(40,12) isn't under the float: %+v", top)
	}
	if b, ok := res.FindBorder(40, 12); !ok || b.SplitID != "s" {
		t.Errorf("under the float: %+v %v", b, ok)
	}
	for _, d := range []Dir{Left, Right, Up, Down} {
		if b, _, ok := res.PaneBorder("f1", d); ok {
			t.Errorf("floating f1 dir %d: %+v", d, b)
		}
	}
	if _, ok := res.BorderBetween("f1", "f2"); ok {
		t.Error("BorderBetween found a floating split")
	}
	if _, ok := res.Border("fs"); ok {
		t.Error("Border found a floating split")
	}
	if b, _, ok := res.PaneBorder("a", Right); !ok || b.SplitID != "s" {
		t.Errorf("tiled a: %+v %v", b, ok)
	}
}
