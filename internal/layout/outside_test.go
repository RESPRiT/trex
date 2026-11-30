package layout

import (
	"strings"
	"testing"

	"github.com/RESPRiT/trex/internal/rex"
)

// gridWindow is b0 | (b2 / b3), each split at half.
func gridWindow() *rex.Window {
	return &rex.Window{Layers: []rex.Layer{{Kind: "tiled", Layout: &rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
		Before: rex.Node{BlockID: "b0"},
		After: rex.Node{Split: &rex.Split{Direction: "vertical", Ratio: 0.5,
			Before: rex.Node{BlockID: "b2"}, After: rex.Node{BlockID: "b3"}}}}}}}}
}

// borderText is r's border cells over screen, '·' for the fill outside
// the window, ' ' for the rest.
func borderText(r *Result, screen Rect) string {
	var b strings.Builder
	right, below := r.FillRects()
	for y := screen.Y; y < screen.Y+screen.H; y++ {
		for x := screen.X; x < screen.X+screen.W; x++ {
			switch {
			case r.IsBorder(x, y):
				b.WriteRune(r.BorderRune(x, y))
			case right.Contains(x, y) || below.Contains(x, y):
				b.WriteRune('·')
			default:
				b.WriteRune(' ')
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestWithinBorders(t *testing.T) {
	screen := Rect{W: 14, H: 7}
	for _, tc := range []struct {
		name   string
		ww, wh int
		want   string
	}{
		{"both", 9, 5, "" +
			"    │    │····\n" +
			"    │    │····\n" +
			"    ├────┤····\n" +
			"    │    │····\n" +
			"    │    │····\n" +
			"────┴────┘····\n" +
			"··············\n"},
		{"narrower", 9, 7, "" +
			"    │    │····\n" +
			"    │    │····\n" +
			"    │    │····\n" +
			"    ├────┤····\n" +
			"    │    │····\n" +
			"    │    │····\n" +
			"    │    │····\n"},
		{"shorter", 14, 5, "" +
			"       │      \n" +
			"       │      \n" +
			"       ├──────\n" +
			"       │      \n" +
			"       │      \n" +
			"───────┴──────\n" +
			"··············\n"},
		{"fit", 14, 7, "" +
			"       │      \n" +
			"       │      \n" +
			"       │      \n" +
			"       ├──────\n" +
			"       │      \n" +
			"       │      \n" +
			"       │      \n"},
	} {
		r := Within(gridWindow(), screen, tc.ww, tc.wh)
		if got := borderText(r, screen); got != tc.want {
			t.Errorf("%s: got\n%swant\n%s", tc.name, got, tc.want)
		}
	}
	if r := Within(gridWindow(), screen, 30, 30); r.Outside() || r.Screen != (Rect{}) || r.Area != screen {
		t.Errorf("larger: area %+v screen %+v, want ComputeWindow's", r.Area, r.Screen)
	}
	if r := Within(gridWindow(), screen, 14, 7); !r.Equal(ComputeWindow(gridWindow(), screen)) {
		t.Errorf("fit: not ComputeWindow's layout")
	}
}

// The outer border is a border to Top and FindBorders; the fill is
// nothing. A press on the border picks up only a line ending against it.
func TestWithinHits(t *testing.T) {
	r := Within(gridWindow(), Rect{W: 14, H: 7}, 9, 5)
	for _, tc := range []struct {
		x, y  int
		kind  TopKind
		lines int
	}{
		{9, 0, TopBorder, 0}, // right border beside b2
		{9, 2, TopBorder, 1}, // ┤: b2/b3's line
		{4, 5, TopBorder, 1}, // ┴: b0 | b2's line
		{9, 5, TopBorder, 0}, // ┘
		{1, 5, TopBorder, 0}, // bottom border under b0
		{10, 0, TopNone, 0},  // fill
		{0, 6, TopNone, 0},   // fill
		{13, 6, TopNone, 0},  // fill
		{2, 2, TopPane, 0},   // b0
		{4, 2, TopBorder, 2}, // ├: both lines
		{14, 0, TopNone, 0},  // off screen
	} {
		if k := r.Top(tc.x, tc.y).Kind; k != tc.kind {
			t.Errorf("Top(%d,%d) = %d, want %d", tc.x, tc.y, k, tc.kind)
		}
		if n := len(r.FindBorders(tc.x, tc.y, nil)); n != tc.lines {
			t.Errorf("FindBorders(%d,%d) = %d lines, want %d", tc.x, tc.y, n, tc.lines)
		}
	}
}

func TestExtent(t *testing.T) {
	sizes := map[string][2]int{"b0": {10, 6}, "b2": {9, 3}, "b3": {9, 2}}
	size := func(b string) (int, int, bool) { s, ok := sizes[b]; return s[0], s[1], ok }
	if w, h, ok := Extent(gridWindow(), size); !ok || w != 20 || h != 6 {
		t.Errorf("grid: %dx%d %v, want 20x6", w, h, ok)
	}
	// Unequal sides: the smaller side first, so each split takes the
	// larger across it, and adds its line along it.
	for _, tc := range []struct {
		dir    string
		before [2]int
		after  [2]int
		w, h   int
	}{
		{"vertical", [2]int{7, 3}, [2]int{9, 2}, 9, 6},
		{"horizontal", [2]int{10, 5}, [2]int{9, 6}, 20, 6},
	} {
		uneq := map[string][2]int{"x": tc.before, "y": tc.after}
		w := &rex.Window{Layers: []rex.Layer{{Kind: "tiled", Layout: &rex.Node{Split: &rex.Split{Direction: tc.dir, Ratio: 0.5,
			Before: rex.Node{BlockID: "x"}, After: rex.Node{BlockID: "y"}}}}}}
		got, gotH, ok := Extent(w, func(b string) (int, int, bool) { s, ok := uneq[b]; return s[0], s[1], ok })
		if !ok || got != tc.w || gotH != tc.h {
			t.Errorf("%s %v / %v: %dx%d %v, want %dx%d", tc.dir, tc.before, tc.after, got, gotH, ok, tc.w, tc.h)
		}
	}
	z := gridWindow()
	z.TiledZoomedBlockID = "b2"
	if w, h, ok := Extent(z, size); !ok || w != 9 || h != 3 {
		t.Errorf("zoomed: %dx%d %v, want b2's 9x3", w, h, ok)
	}
	delete(sizes, "b3")
	if _, _, ok := Extent(gridWindow(), size); ok {
		t.Errorf("a pane's size unknown: ok")
	}
	if _, _, ok := Extent(&rex.Window{}, size); ok {
		t.Errorf("no layout: ok")
	}
}
