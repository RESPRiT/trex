package layout

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/RESPRiT/trex/internal/rex"
)

// floating returns a floating layer at bounds holding root.
func floating(id string, bounds [4]float64, root rex.Node) rex.Layer {
	var blocks []rex.Block
	var walk func(n *rex.Node)
	walk = func(n *rex.Node) {
		if n.Split != nil {
			walk(&n.Split.Before)
			walk(&n.Split.After)
		} else if n.BlockID != "" {
			blocks = append(blocks, rex.Block{BlockID: n.BlockID})
		}
	}
	walk(&root)
	return rex.Layer{LayerID: id, Kind: "floating", Bounds: bounds, Layout: &root, Blocks: blocks}
}

// twoTiled is the captured window's tiled layer: l | r.
func twoTiled() *rex.Window {
	return window(rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
		Before: rex.Node{BlockID: "l"}, After: rex.Node{BlockID: "r"}}})
}

// picture draws res as Top sees it, one letter a cell: the pane's block
// ID's first letter, '|' a tiled border, '#' a float's box, '+' a
// float's split border, '.' nothing.
func picture(res *Result) string {
	var b strings.Builder
	a := res.Area
	for y := a.Y; y < a.Y+a.H; y++ {
		for x := a.X; x < a.X+a.W; x++ {
			t := res.Top(x, y)
			switch t.Kind {
			case TopPane:
				b.WriteByte(res.Panes[t.Pane].BlockID[0])
			case TopBorder:
				b.WriteByte('|')
			case TopFloatBox:
				b.WriteByte('#')
			case TopFloatSplit:
				b.WriteByte('+')
			default:
				b.WriteByte('.')
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// The tiled panes and borders are Compute's, unchanged; the floats come
// after, back to front, the front one on top where they overlap.
func TestComputeWindowOverlap(t *testing.T) {
	w := twoTiled()
	w.Layers = append(w.Layers,
		floating("A", [4]float64{0.1, 0.1, 0.5, 0.5}, rex.Node{BlockID: "A"}),
		floating("B", [4]float64{0.3, 0.3, 0.6, 0.6}, rex.Node{Split: &rex.Split{Direction: "vertical", Ratio: 0.5,
			Before: rex.Node{BlockID: "B"}, After: rex.Node{BlockID: "C"}}}))
	area := Rect{0, 0, 20, 10}
	tiled := Compute(w, area)
	res := ComputeWindow(w, area)
	for i, p := range tiled.Panes {
		if res.Panes[i] != p {
			t.Errorf("tiled pane %d = %+v, want Compute's %+v", i, res.Panes[i], p)
		}
	}
	for i := range tiled.Borders {
		if res.Borders[i] != tiled.Borders[i] {
			t.Fatalf("tiled borders differ from Compute's at %d", i)
		}
	}
	want := `` +
		"llllllllll|rrrrrrrrr\n" +
		"ll##########rrrrrrrr\n" +
		"ll#AAAAAAAA#rrrrrrrr\n" +
		"ll#AAA############rr\n" +
		"ll#AAA#BBBBBBBBBB#rr\n" +
		"ll#####BBBBBBBBBB#rr\n" +
		"llllll#++++++++++#rr\n" +
		"llllll#CCCCCCCCCC#rr\n" +
		"llllll############rr\n" +
		"llllllllll|rrrrrrrrr\n"
	if got := picture(res); got != want {
		t.Errorf("got\n%swant\n%s", got, want)
	}
	if len(res.Floats) != 2 || res.Floats[0].LayerID != "A" || res.Floats[1].Layer != 2 {
		t.Fatalf("floats: %+v", res.Floats)
	}
	f := res.Floats[1]
	if f.Outer != (Rect{6, 3, 12, 6}) || f.Inner != (Rect{7, 4, 10, 4}) || !f.Box {
		t.Errorf("float B: outer %+v inner %+v box %v", f.Outer, f.Inner, f.Box)
	}
	if p := res.Panes[len(res.Panes)-1]; p.BlockID != "C" || !p.Floating || p.Float != 1 {
		t.Errorf("last pane %+v", p)
	}
	if res.Panes[0].Floating {
		t.Error("a tiled pane is floating")
	}
	if !res.Visible("A") || !res.Visible("l") || !res.Shown("C") || res.Shown("x") {
		t.Error("Visible/Shown")
	}
}

// Inside a float, the panes and the borders between them tile Inner with
// no gap and no overlap, whatever the size.
func TestFloatSplitTiles(t *testing.T) {
	for wd := 1; wd <= 30; wd++ {
		for ht := 1; ht <= 12; ht++ {
			w := twoTiled()
			w.Layers = append(w.Layers, floating("F", [4]float64{0.13, 0.21, 0.71, 0.66}, rex.Node{Split: &rex.Split{
				Direction: "horizontal", Ratio: 0.37,
				Before: rex.Node{BlockID: "a"},
				After: rex.Node{Split: &rex.Split{Direction: "vertical", Ratio: 0.5,
					Before: rex.Node{BlockID: "b"}, After: rex.Node{BlockID: "c"}}},
			}}))
			res := ComputeWindow(w, Rect{0, 0, wd, ht})
			if len(res.Floats) == 0 {
				continue
			}
			f := res.Floats[0]
			seen := make([]int, f.Inner.W*f.Inner.H)
			for _, p := range f.Lay.Panes {
				if p.Rect.W < 1 || p.Rect.H < 1 {
					t.Fatalf("%dx%d: pane %+v under 1x1", wd, ht, p)
				}
				for y := p.Rect.Y; y < p.Rect.Y+p.Rect.H; y++ {
					for x := p.Rect.X; x < p.Rect.X+p.Rect.W; x++ {
						if !f.Inner.Contains(x, y) {
							t.Fatalf("%dx%d: pane %+v outside %+v", wd, ht, p, f.Inner)
						}
						seen[(y-f.Inner.Y)*f.Inner.W+(x-f.Inner.X)]++
					}
				}
			}
			for i, n := range seen {
				border := f.Lay.Borders[i]
				if border && n != 0 || !border && n != 1 {
					t.Fatalf("%dx%d: cell %d of %+v covered %d times (border %v)", wd, ht, i, f.Inner, n, border)
				}
			}
		}
	}
}

// A float flush with an edge of the window is flush with the area's, on
// every edge, and so is the whole window; floats sharing an edge in
// fractions share it in cells.
func TestFloatEdges(t *testing.T) {
	area := Rect{0, 0, 37, 13}
	for _, tc := range []struct {
		b    [4]float64
		want Rect
	}{
		{[4]float64{0, 0, 0.5, 0.5}, Rect{0, 0, 19, 7}},
		{[4]float64{0.5, 0, 0.5, 0.5}, Rect{19, 0, 18, 7}},
		{[4]float64{0, 0.5, 0.5, 0.5}, Rect{0, 7, 19, 6}},
		{[4]float64{0.5, 0.5, 0.5, 0.5}, Rect{19, 7, 18, 6}},
		{[4]float64{0, 0, 1, 1}, area},
		{[4]float64{0.3, 0.3, 0.6, 0.6}, Rect{11, 4, 22, 8}},
	} {
		if got := cells(tc.b, area); got != tc.want {
			t.Errorf("cells(%v) = %+v, want %+v", tc.b, got, tc.want)
		}
	}
	// Off the origin, too: the status line is below, nothing above.
	if got := cells([4]float64{0.5, 0.5, 0.5, 0.5}, Rect{2, 3, 10, 10}); got != (Rect{7, 8, 5, 5}) {
		t.Errorf("offset area: %+v", got)
	}
}

// A float under 3x3 has no box; one that rounds to nothing isn't drawn
// (its block has no pane); a minimized layer isn't drawn; a layer of a
// kind trex doesn't know is drawn as floating.
func TestFloatTiny(t *testing.T) {
	w := twoTiled()
	w.Layers = append(w.Layers,
		floating("small", [4]float64{0, 0, 0.2, 0.2}, rex.Node{BlockID: "s"}),
		floating("none", [4]float64{0.5, 0.5, 0.01, 0.01}, rex.Node{BlockID: "n"}),
		floating("min", [4]float64{0, 0, 1, 1}, rex.Node{BlockID: "m"}),
		floating("odd", [4]float64{0.6, 0.6, 0.4, 0.4}, rex.Node{BlockID: "o"}),
	)
	w.Layers[3].State = "minimized"
	w.Layers[4].Kind = "sideways"
	res := ComputeWindow(w, Rect{0, 0, 10, 10})
	if len(res.Floats) != 2 {
		t.Fatalf("floats: %+v", res.Floats)
	}
	if f := res.Floats[0]; f.Box || f.Outer != (Rect{0, 0, 2, 2}) || f.Inner != f.Outer {
		t.Errorf("small: %+v", f)
	}
	if f := res.Floats[1]; !f.Box || f.LayerID != "odd" || f.Inner != (Rect{7, 7, 2, 2}) {
		t.Errorf("odd: %+v", f)
	}
	if res.Shown("n") || res.Shown("m") || !res.Shown("s") || !res.Shown("o") {
		t.Error("shown panes wrong")
	}
	// A 3x3 window: the float's box takes the edge, its pane the middle.
	w = twoTiled()
	w.Layers = append(w.Layers, floating("F", [4]float64{0, 0, 1, 1}, rex.Node{BlockID: "f"}))
	res = ComputeWindow(w, Rect{0, 0, 3, 3})
	if got, want := picture(res), "###\n#f#\n###\n"; got != want {
		t.Errorf("3x3: got\n%swant\n%s", got, want)
	}
	if res.Visible("l") || res.Visible("r") || !res.Visible("f") {
		t.Error("3x3 visibility")
	}
	// An empty area: nothing, and no panic.
	if res := ComputeWindow(w, Rect{0, 0, 0, 0}); len(res.Panes) != 0 || res.Top(0, 0).Kind != TopNone {
		t.Errorf("empty area: %+v", res.Panes)
	}
}

// A floating layer's zoom covers everything with no box, and is the only
// pane; a tiled zoom stays behind the floats.
func TestFloatZoom(t *testing.T) {
	w := twoTiled()
	w.Layers = append(w.Layers, floating("A", [4]float64{0.25, 0.25, 0.5, 0.5}, rex.Node{BlockID: "A"}))
	w.ZoomedBlockID, w.FocusedBlockID = "A", "A"
	res := ComputeWindow(w, Rect{0, 0, 8, 4})
	if len(res.Panes) != 1 || res.Panes[0] != (Pane{BlockID: "A", Rect: Rect{0, 0, 8, 4}, Floating: true, Float: -1}) || len(res.Floats) != 0 {
		t.Fatalf("float zoom: %+v %+v", res.Panes, res.Floats)
	}
	if got := picture(res); got != strings.Repeat("AAAAAAAA\n", 4) {
		t.Errorf("float zoom picture:\n%s", got)
	}
	// Under 3 rows, the float has no box.
	w.ZoomedBlockID, w.TiledZoomedBlockID = "l", "l"
	res = ComputeWindow(w, Rect{0, 0, 8, 4})
	want := "llllllll\n" + "llAAAAll\n" + "llAAAAll\n" + "llllllll\n"
	if got := picture(res); got != want {
		t.Errorf("tiled zoom: got\n%swant\n%s", got, want)
	}
	// Focus in the float, the tiled zoom still on: both drawn.
	w.ZoomedBlockID, w.FocusedBlockID = "", "A"
	res = ComputeWindow(w, Rect{0, 0, 8, 6})
	want = "llllllll\n" + "llllllll\n" + "ll####ll\n" + "ll#AA#ll\n" + "ll####ll\n" + "llllllll\n"
	if got := picture(res); got != want {
		t.Errorf("tiled zoom, float focused: got\n%swant\n%s", got, want)
	}
}

// A hand-made Result (no z-buffer) answers Top from its panes and
// borders, as a tiled layout from Compute does.
func TestTopTiled(t *testing.T) {
	res := Compute(twoTiled(), Rect{0, 0, 5, 1})
	if got := picture(res); got != "ll|rr\n" {
		t.Errorf("got %q", got)
	}
	if res.Top(9, 9).Kind != TopNone {
		t.Error("outside")
	}
}

// Fractions out of range, infinite or NaN become cells the same way on
// every platform: they are clamped before becoming ints (converting
// 1e300 or -Inf to an int saturates on arm64 but gives math.MinInt64 on
// amd64, which would put a layer off the window there).
func TestCellsHostile(t *testing.T) {
	area := Rect{0, 0, 40, 20}
	inf, nan := math.Inf(1), math.NaN()
	for _, tc := range []struct {
		b    [4]float64
		want Rect
	}{
		{[4]float64{-1e300, -1e300, 1e300, 1e300}, Rect{0, 0, 0, 0}}, // x+w is 0
		{[4]float64{-1e300, 0, 2e300, 1}, Rect{0, 0, 40, 20}},        // x+w is 1e300
		{[4]float64{1e300, 1e300, 1, 1}, Rect{40, 20, 0, 0}},         // right of the window
		{[4]float64{-inf, -inf, inf, inf}, Rect{0, 0, 0, 0}},         // -Inf+Inf is NaN
		{[4]float64{0, 0, inf, inf}, Rect{0, 0, 40, 20}},             // Inf fills
		{[4]float64{nan, nan, 0.5, 0.5}, Rect{0, 0, 0, 0}},           // NaN is 0
		{[4]float64{0.25, 0.25, nan, nan}, Rect{10, 5, 0, 0}},        // x+NaN is NaN: 0, no width
		{[4]float64{-0.5, -0.5, 1, 1}, Rect{0, 0, 20, 10}},           // clamped at the left
		{[4]float64{0.5, 0.5, 9, 9}, Rect{20, 10, 20, 10}},           // clamped at the right
		{[4]float64{math.MaxFloat64, 0, math.MaxFloat64, 1}, Rect{40, 0, 0, 20}},
	} {
		if got := cells(tc.b, area); got != tc.want {
			t.Errorf("cells(%v) = %+v, want %+v", tc.b, got, tc.want)
		}
	}
	// And none of it breaks ComputeWindow.
	w := twoTiled()
	w.Layers = append(w.Layers, floating("F", [4]float64{-1e300, nan, inf, -inf}, rex.Node{BlockID: "f"}))
	res := ComputeWindow(w, area)
	for _, f := range res.Floats {
		if f.Outer.X < 0 || f.Outer.Y < 0 || f.Outer.X+f.Outer.W > 40 || f.Outer.Y+f.Outer.H > 20 {
			t.Errorf("float off the window: %+v", f.Outer)
		}
	}
}

// A block a view places twice (in two layers, or twice in one tree) is
// laid out at its first place in layout order only, and listed in Dups;
// its other places are empty.
func TestDuplicateBlocks(t *testing.T) {
	w := twoTiled()
	w.Layers = append(w.Layers,
		floating("A", [4]float64{0, 0, 0.5, 1}, rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
			Before: rex.Node{BlockID: "r"}, After: rex.Node{BlockID: "A"}}}),
		floating("B", [4]float64{0.5, 0, 0.5, 1}, rex.Node{Split: &rex.Split{Direction: "vertical", Ratio: 0.5,
			Before: rex.Node{BlockID: "B"}, After: rex.Node{BlockID: "B"}}}))
	res := ComputeWindow(w, Rect{0, 0, 20, 8})
	count := map[string]int{}
	for _, p := range res.Panes {
		count[p.BlockID]++
	}
	for id, n := range count {
		if n != 1 {
			t.Errorf("%s has %d panes", id, n)
		}
	}
	if !slices.Equal(res.Dups, []string{"r", "B"}) {
		t.Errorf("Dups = %v, want [r B]", res.Dups)
	}
	if p := res.Panes[slices.IndexFunc(res.Panes, func(p Pane) bool { return p.BlockID == "r" })]; p.Floating {
		t.Errorf("r's pane is the floating one: %+v", p)
	}
	// r's place in A is empty: nothing there, not A's box.
	a := res.Floats[0].Lay.Panes[0].Rect // A's only pane, right of the empty place
	if got := res.Top(a.X-2, a.Y); got.Kind != TopNone {
		t.Errorf("r's second place: %+v, want nothing", got)
	}
	// Twice in the tiled tree, and the tiled tree's blocks under a zoom.
	w = window(rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
		Before: rex.Node{BlockID: "x"}, After: rex.Node{BlockID: "x"}}})
	if res := Compute(w, Rect{0, 0, 9, 3}); len(res.Panes) != 1 || !slices.Equal(res.Dups, []string{"x"}) {
		t.Errorf("tiled twice: %+v, dups %v", res.Panes, res.Dups)
	}
	w = twoTiled()
	w.TiledZoomedBlockID = "l"
	w.Layers = append(w.Layers, floating("F", [4]float64{0, 0, 1, 1}, rex.Node{BlockID: "r"}))
	if res := ComputeWindow(w, Rect{0, 0, 9, 5}); len(res.Panes) != 1 || !slices.Equal(res.Dups, []string{"r"}) {
		t.Errorf("a zoomed layout's block in a float: %+v, dups %v", res.Panes, res.Dups)
	}
	// A view without duplicates has none.
	if res := ComputeWindow(twoTiled(), Rect{0, 0, 9, 5}); res.Dups != nil {
		t.Errorf("Dups = %v", res.Dups)
	}
}

// Equal tells layouts apart by what they lay out, and two computations
// of one view apart from nothing.
func TestEqual(t *testing.T) {
	mk := func(x float64) *Result {
		w := twoTiled()
		w.Layers = append(w.Layers, floating("F", [4]float64{x, 0.2, 0.5, 0.5}, rex.Node{BlockID: "f"}))
		return ComputeWindow(w, Rect{0, 0, 40, 20})
	}
	if a, b := mk(0.1), mk(0.1); !a.Equal(b) {
		t.Error("the same view twice is not Equal")
	}
	if a, b := mk(0.1), mk(0.3); a.Equal(b) {
		t.Error("a moved float is Equal")
	}
	var nilRes *Result
	if mk(0.1).Equal(nil) || !nilRes.Equal(nil) {
		t.Error("nil")
	}
}

// Every rectangle of cells inside an area goes to fractions and back to
// itself, and its fractions fit the window (x+w and y+h at most 1).
func TestFractionsRoundTrip(t *testing.T) {
	for _, n := range []int{1, 3, 7, 24, 29, 80, 99, 100, 211, 317} {
		for at := 0; at < n; at++ {
			for size := 1; at+size <= n; size++ {
				// The same numbers across and down: every value compared.
				r := Rect{at, at, size, size}
				area := Rect{0, 0, n, n}
				b := Fractions(r, area)
				if got := Cells(b, area); got != r {
					t.Fatalf("n %d: %+v -> %v -> %+v", n, r, b, got)
				}
				if b[0]+b[2] > 1 || b[1]+b[3] > 1 || b[0] < 0 || b[1] < 0 || b[2] <= 0 || b[3] <= 0 {
					t.Fatalf("n %d: %+v -> %v: doesn't fit", n, r, b)
				}
				// And a different height down, in a wider area.
				r2 := Rect{at, n - size, size, size}
				area2 := Rect{0, 0, n, n + 7}
				if got := Cells(Fractions(r2, area2), area2); got != r2 {
					t.Fatalf("n %d: %+v -> %+v", n, r2, got)
				}
			}
		}
	}
	// Off the origin, as an area under nothing but beside nothing.
	area := Rect{0, 0, 100, 29}
	r := Rect{40, 12, 20, 6}
	if got := Cells(Fractions(r, area), area); got != r {
		t.Errorf("%+v -> %+v", r, got)
	}
}
