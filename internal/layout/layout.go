// Package layout turns a Rex split tree into whole-cell rectangles for a
// character grid, with one-cell borders between panes, the way tmux lays
// out panes.
package layout

import (
	"math"
	"slices"

	"github.com/RESPRiT/trex/internal/rex"
)

// Rect is a rectangle of cells.
type Rect struct{ X, Y, W, H int }

// Contains reports whether the cell (x, y) is inside r.
func (r Rect) Contains(x, y int) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// Pane is a block placed at a rectangle.
type Pane struct {
	BlockID string
	Rect    Rect
	// Floating is set for a pane of a floating layer, or a floating
	// layer's zoomed block. Float is then the index of its layer in
	// Result.Floats, or -1 for the zoomed block, which has no box.
	Floating bool
	Float    int
}

// Result is a computed layout: panes plus a mask of border cells.
//
// Compute fills in the window's tiled layer only. ComputeWindow adds the
// floating layers: their panes follow the tiled ones in Panes, back to
// front, and Floats describes each layer drawn. Borders, IsBorder and
// BorderRune are always the tiled layer's alone (a floating layer's
// borders are in its Float's Lay), and a tiled border cell may be under
// a float: Top says what is in front at a cell.
type Result struct {
	Area    Rect
	Panes   []Pane
	Borders []bool // len Area.W*Area.H, true for border cells
	Floats  []Float
	// Screen is set when the window is smaller than the cells it is
	// shown in (Within): those cells, with Area at their top-left. The
	// window's outer border, on its right and bottom edges, is then
	// outside Area but a border cell (IsBorder, Top), and the rest of
	// Screen is the fill outside the window (Outside). It is zero
	// otherwise.
	Screen Rect
	// Dups lists the blocks a buggy view places more than once (in two
	// layers, or twice in one tree), in layout order: only the first
	// place is laid out, so a block has at most one pane.
	Dups []string
	top  []int32 // ComputeWindow's z-buffer: see Top
	once *dedup  // the blocks placed so far, shared by a window's layers
	// TODO: once is only needed while computing; it stays on the Result.

	lines  []Border     // every drawn split line, in tree order (parents first)
	splits []*rex.Split // the split of each line
	root   *rex.Node
}

// dedup is the blocks placed so far in a window's layout, and the places
// left empty because their block was placed already.
type dedup struct {
	seen    map[string]bool
	dups    []string
	skipped []Rect
}

// Float is a floating layer as drawn, from ComputeWindow.
type Float struct {
	Layer   int    // the layer's index in the window's Layers
	LayerID string // its layer_id
	Outer   Rect   // its bounds in cells, the box included
	Box     bool   // whether it has a box: only if Outer is at least 3x3
	Inner   Rect   // inside the box, or Outer without one
	// Lay is the layer's own layout in Inner: its panes (the same as
	// in Result.Panes) and the borders between them.
	Lay *Result
}

// TopKind is what is in front at a cell (see Top).
type TopKind uint8

const (
	TopNone       TopKind = iota // nothing: outside the area, or an empty one
	TopPane                      // Panes[Top.Pane]
	TopBorder                    // a border of the tiled layer (IsBorder)
	TopFloatBox                  // the box of Floats[Top.Float]
	TopFloatSplit                // a border between panes of Floats[Top.Float] (its Lay.IsBorder)
)

// Top is what is in front at a cell: Pane is set for TopPane, Float for
// TopFloatBox and TopFloatSplit; the other is -1.
type Top struct {
	Kind        TopKind
	Pane, Float int
}

// The z-buffer's values: a pane's index, or one of these.
const (
	zNone   = -1
	zBorder = -2
	// A float's box is zFloat-2i, its split borders zFloat-2i-1.
	zFloat = -3
)

// Top returns what is in front at the cell (x, y), in absolute
// coordinates: a pane, a border of the tiled layer, or a floating
// layer's box or one of its borders.
func (r *Result) Top(x, y int) Top {
	none := Top{Kind: TopNone, Pane: -1, Float: -1}
	if !r.Area.Contains(x, y) {
		if r.OuterBorder(x, y) {
			return Top{Kind: TopBorder, Pane: -1, Float: -1}
		}
		return none
	}
	if r.top == nil {
		// A tiled layout, or one made by hand: the panes and borders.
		for i, p := range r.Panes {
			if p.Rect.Contains(x, y) {
				return Top{Kind: TopPane, Pane: i, Float: -1}
			}
		}
		if r.IsBorder(x, y) {
			return Top{Kind: TopBorder, Pane: -1, Float: -1}
		}
		return none
	}
	switch v := r.top[(y-r.Area.Y)*r.Area.W+(x-r.Area.X)]; {
	case v >= 0:
		return Top{Kind: TopPane, Pane: int(v), Float: -1}
	case v == zNone:
		return none
	case v == zBorder:
		return Top{Kind: TopBorder, Pane: -1, Float: -1}
	default:
		i := int(zFloat - v)
		if i%2 == 0 {
			return Top{Kind: TopFloatBox, Pane: -1, Float: i / 2}
		}
		return Top{Kind: TopFloatSplit, Pane: -1, Float: i / 2}
	}
}

// Visible reports whether any cell of block's pane is in front.
func (r *Result) Visible(block string) bool {
	for i, p := range r.Panes {
		if p.BlockID != block {
			continue
		}
		if r.top == nil {
			return p.Rect.W > 0 && p.Rect.H > 0
		}
		for y := p.Rect.Y; y < p.Rect.Y+p.Rect.H; y++ {
			for x := p.Rect.X; x < p.Rect.X+p.Rect.W; x++ {
				if t := r.Top(x, y); t.Kind == TopPane && t.Pane == i {
					return true
				}
			}
		}
		return false
	}
	return false
}

// Equal reports whether r and o lay out the same: the same area, panes,
// floating layers and borders, and so the same answer from Top at every
// cell. It is cheap next to reflect.DeepEqual: it compares slices, never
// following a pointer but a Float's Lay.
//
// It compares what is drawn, not what the borders name: two Results
// that draw the same may still differ in their lines' split IDs, exact
// ratios or side minimums (FindBorder's Border), so don't keep an old
// Result in place of a new one that is Equal to it for border lookups.
func (r *Result) Equal(o *Result) bool {
	if r == nil || o == nil {
		return r == o
	}
	if r.Area != o.Area || r.Screen != o.Screen || !slices.Equal(r.Panes, o.Panes) || !slices.Equal(r.Borders, o.Borders) ||
		!slices.Equal(r.top, o.top) || len(r.Floats) != len(o.Floats) {
		return false
	}
	for i := range r.Floats {
		a, b := &r.Floats[i], &o.Floats[i]
		if a.Layer != b.Layer || a.LayerID != b.LayerID || a.Outer != b.Outer || a.Box != b.Box || a.Inner != b.Inner ||
			!a.Lay.Equal(b.Lay) {
			return false
		}
	}
	return true
}

// Shown reports whether block has a pane in r.
func (r *Result) Shown(block string) bool {
	for _, p := range r.Panes {
		if p.BlockID == block {
			return true
		}
	}
	return false
}

// IsBorder reports whether the cell (x, y), in absolute coordinates, is a
// border cell: one between panes, or of the window's outer border
// (OuterBorder).
func (r *Result) IsBorder(x, y int) bool {
	if !r.Area.Contains(x, y) {
		return r.OuterBorder(x, y)
	}
	return r.Borders[(y-r.Area.Y)*r.Area.W+(x-r.Area.X)]
}

// Compute lays out a window's tiled layer in area. If zoomed is set, that
// block fills the whole area.
//
// A block the tree places more than once is laid out at its first place
// only (see Result.Dups).
func Compute(w *rex.Window, area Rect) *Result {
	res := &Result{Area: area, Borders: make([]bool, max(area.W*area.H, 0)), once: &dedup{seen: map[string]bool{}}}
	defer func() { res.Dups = res.once.dups }()
	if area.W <= 0 || area.H <= 0 {
		return res
	}
	tiled := w.Tiled()
	if w.TiledZoomedBlockID != "" {
		res.Panes = []Pane{{BlockID: w.TiledZoomedBlockID, Rect: area}}
		// The layout's blocks come first in layout order, shown or not:
		// a floating layer can't take one of them.
		res.once.seen[w.TiledZoomedBlockID] = true
		if tiled != nil && tiled.Layout != nil {
			var mark func(n *rex.Node)
			mark = func(n *rex.Node) {
				if n.Split != nil {
					mark(&n.Split.Before)
					mark(&n.Split.After)
				} else if n.BlockID != "" {
					res.once.seen[n.BlockID] = true
				}
			}
			mark(tiled.Layout)
		}
		return res
	}
	if tiled == nil || tiled.Layout == nil {
		return res
	}
	res.root = tiled.Layout
	res.place(tiled.Layout, area)
	return res
}

// ComputeWindow lays out a window in area: its tiled layer as Compute
// does, then each floating layer in front of it, back to front, as
// session.view describes them.
//
// A layer is floating if it isn't the window's tiled layer (Window.Tiled),
// whatever its kind says, as the reference has a client draw a kind it
// doesn't know. A minimized layer isn't drawn. A floating layer's bounds,
// fractions of the window, become cells by one rule, on each edge alone:
// edge = round(fraction × size), with halves rounded up, clamped to the
// area. So two layers that share an edge in fractions share it in cells,
// and a layer flush with an edge of the window is flush with the area's.
// A layer that rounds to no width or no height isn't drawn. A layer at
// least 3x3 cells gets a one-cell box, and its blocks are laid out inside
// it as the tiled layer's are (by the splits' ratios, one-cell borders
// between them; the nodes' own rects are ignored); a smaller one has no
// box. A pane is never smaller than 1x1: a split with no room for both
// sides shows only its first, as in the tiled layer.
//
// A zoomed block of a floating layer (zoomed_block_id that isn't
// tiled_zoomed_block_id) covers the whole area in front of everything,
// with no box: it is then the only pane, as a tiled zoom is in Compute.
// A tiled zoom stays behind the floating layers.
func ComputeWindow(w *rex.Window, area Rect) *Result {
	if z := w.ZoomedBlockID; z != "" && z != w.TiledZoomedBlockID && area.W > 0 && area.H > 0 {
		res := &Result{Area: area, Borders: make([]bool, area.W*area.H)}
		res.Panes = []Pane{{BlockID: z, Rect: area, Floating: true, Float: -1}}
		res.top = make([]int32, area.W*area.H) // all pane 0
		return res
	}
	res := Compute(w, area)
	if area.W <= 0 || area.H <= 0 {
		return res
	}
	res.top = make([]int32, area.W*area.H)
	for i := range res.top {
		res.top[i] = zNone
	}
	for i, p := range res.Panes {
		res.fill(p.Rect, int32(i))
	}
	for i, b := range res.Borders {
		if b {
			res.top[i] = zBorder
		}
	}
	tiled := w.Tiled()
	for li := range w.Layers {
		l := &w.Layers[li]
		if l == tiled || l.State == "minimized" {
			continue
		}
		outer := cells(l.Bounds, area)
		if outer.W <= 0 || outer.H <= 0 {
			continue
		}
		f := Float{Layer: li, LayerID: l.LayerID, Outer: outer, Inner: outer}
		if outer.W >= 3 && outer.H >= 3 {
			f.Box = true
			f.Inner = Rect{outer.X + 1, outer.Y + 1, outer.W - 2, outer.H - 2}
		}
		f.Lay = &Result{Area: f.Inner, Borders: make([]bool, f.Inner.W*f.Inner.H), once: res.once}
		skipped := len(res.once.skipped)
		if l.Layout != nil {
			f.Lay.place(l.Layout, f.Inner)
			f.Lay.root = l.Layout // its borders, for FindBorders and DragRatios
		}
		fi := len(res.Floats)
		box, split := int32(zFloat-2*fi), int32(zFloat-2*fi-1)
		res.fill(outer, box)
		for y := f.Inner.Y; y < f.Inner.Y+f.Inner.H; y++ {
			for x := f.Inner.X; x < f.Inner.X+f.Inner.W; x++ {
				if f.Lay.IsBorder(x, y) {
					res.top[(y-area.Y)*area.W+(x-area.X)] = split
				}
			}
		}
		for _, r := range res.once.skipped[skipped:] {
			res.fill(r, zNone) // a block placed already: an empty place
		}
		for i := range f.Lay.Panes {
			f.Lay.Panes[i].Floating, f.Lay.Panes[i].Float = true, fi
			res.fill(f.Lay.Panes[i].Rect, int32(len(res.Panes)))
			res.Panes = append(res.Panes, f.Lay.Panes[i])
		}
		f.Lay.once = nil
		res.Floats = append(res.Floats, f)
	}
	res.Dups = res.once.dups
	return res
}

// cells turns bounds, [x, y, w, h] fractions of the window, into a
// rectangle of area's cells (see ComputeWindow).
func cells(b [4]float64, area Rect) Rect {
	// The fraction is clamped before it becomes an int: converting a
	// float out of int's range is up to the platform (arm64 saturates,
	// amd64 gives math.MinInt64). NaN counts as 0.
	edge := func(f float64, n int) int {
		v := math.Floor(f*float64(n) + 0.5)
		if math.IsNaN(v) || v <= 0 {
			return 0
		}
		if v >= float64(n) {
			return n
		}
		return int(v)
	}
	x0, x1 := edge(b[0], area.W), edge(b[0]+b[2], area.W)
	y0, y1 := edge(b[1], area.H), edge(b[1]+b[3], area.H)
	return Rect{area.X + x0, area.Y + y0, max(x1-x0, 0), max(y1-y0, 0)}
}

// Cells is the rectangle of area's cells a floating layer's bounds (as
// session.view gives them) cover, as ComputeWindow lays it out.
func Cells(bounds [4]float64, area Rect) Rect { return cells(bounds, area) }

// Fractions is the bounds, [x, y, w, h] fractions of area, that Cells
// turns back into r exactly: each edge is a cell edge, which the
// rounding in cells keeps. r must lie inside area. A rectangle flush
// with area's right or bottom edge gets a width or height that adds up
// to exactly 1, so the bounds fit the window as Rex requires.
func Fractions(r Rect, area Rect) [4]float64 {
	axis := func(at, size, n int) (float64, float64) {
		if n <= 0 {
			return 0, 0
		}
		f0 := float64(at) / float64(n)
		if at+size >= n {
			return f0, 1 - f0
		}
		return f0, float64(at+size)/float64(n) - f0
	}
	x, w := axis(r.X-area.X, r.W, area.W)
	y, h := axis(r.Y-area.Y, r.H, area.H)
	return [4]float64{x, y, w, h}
}

// fill sets the z-buffer to v over r, clipped to the area.
func (res *Result) fill(r Rect, v int32) {
	a := res.Area
	for y := max(r.Y, a.Y); y < min(r.Y+r.H, a.Y+a.H); y++ {
		for x := max(r.X, a.X); x < min(r.X+r.W, a.X+a.W); x++ {
			res.top[(y-a.Y)*a.W+(x-a.X)] = v
		}
	}
}

func (res *Result) place(n *rex.Node, r Rect) {
	if n.Split == nil {
		if n.BlockID != "" && r.W > 0 && r.H > 0 {
			if o := res.once; o != nil {
				if o.seen[n.BlockID] {
					o.dups = append(o.dups, n.BlockID)
					o.skipped = append(o.skipped, r)
					return
				}
				o.seen[n.BlockID] = true
			}
			res.Panes = append(res.Panes, Pane{BlockID: n.BlockID, Rect: r})
		}
		return
	}
	s := n.Split
	if s.Direction == "vertical" {
		before, after, ok := divide(r.H, s.Ratio)
		if !ok {
			res.place(&s.Before, r)
			return
		}
		res.addLine(s, Rect{r.X, r.Y + before, r.W, 1}, r)
		res.place(&s.Before, Rect{r.X, r.Y, r.W, before})
		res.markRow(r.Y+before, r.X, r.W)
		res.place(&s.After, Rect{r.X, r.Y + before + 1, r.W, after})
		return
	}
	before, after, ok := divide(r.W, s.Ratio)
	if !ok {
		res.place(&s.Before, r)
		return
	}
	res.addLine(s, Rect{r.X + before, r.Y, 1, r.H}, r)
	res.place(&s.Before, Rect{r.X, r.Y, before, r.H})
	res.markCol(r.X+before, r.Y, r.H)
	res.place(&s.After, Rect{r.X + before + 1, r.Y, after, r.H})
}

// addLine records split s, drawn as line inside rect r.
func (res *Result) addLine(s *rex.Split, line, r Rect) {
	res.lines = append(res.lines, newBorder(s, line, r))
	res.splits = append(res.splits, s)
}

// newBorder is split s's Border, its line drawn at line in rect r.
func newBorder(s *rex.Split, line, r Rect) Border {
	col := s.Direction != "vertical"
	return Border{
		SplitID:   s.SplitID,
		Direction: s.Direction,
		Before:    edgeBlock(&s.Before, false),
		After:     edgeBlock(&s.After, true),
		Ratio:     s.Ratio,
		Line:      line,
		Split:     r,
		MinBefore: minExtent(&s.Before, col),
		MinAfter:  minExtent(&s.After, col),
	}
}

// minExtent is the fewest cells n needs along an axis (columns if col,
// else rows) for Compute to draw every pane in it, whatever its ratios
// in that direction: a pane needs 1, a split along the axis both sides
// and its line, a split across it the larger side. It is a lower bound:
// see Border.MinBefore.
//
// TODO: Compute divides an inner split by its ratio, not by its sides'
// minimums, so a side at its minimum can still hide a pane: repro:
// x/(y/w) at 5 rows with the inner ratio 0.9 gives w no row.
func minExtent(n *rex.Node, col bool) int {
	if n.Split == nil {
		return 1
	}
	b, a := minExtent(&n.Split.Before, col), minExtent(&n.Split.After, col)
	if (n.Split.Direction != "vertical") == col {
		return b + 1 + a
	}
	return max(b, a)
}

// edgeBlock returns a block of n's subtree next to the border beside it:
// the first leaf (before sides all the way down) when first is set,
// otherwise the last.
func edgeBlock(n *rex.Node, first bool) string {
	for n.Split != nil {
		if first {
			n = &n.Split.Before
		} else {
			n = &n.Split.After
		}
	}
	return n.BlockID
}

// divide splits n cells into before, a one-cell border, and after. It fails
// when there is no room for both sides. before is round((n-1)*ratio),
// kept within [1, n-2], so that each side has a cell; RatioFor is its
// inverse. The ratio is clamped to [0, 1] first, which changes no result
// (the clamp to [1, n-2] did as much) but keeps the rounding defined
// for ±Inf and huge ratios on every platform; NaN, which JSON can't
// carry, divides evenly.
func divide(n int, ratio float64) (before, after int, ok bool) {
	if n < 3 {
		return 0, 0, false
	}
	if math.IsNaN(ratio) {
		ratio = 0.5
	}
	ratio = min(max(ratio, 0), 1)
	avail := n - 1
	before = int(math.Round(float64(avail) * ratio))
	before = min(max(before, 1), avail-1)
	return before, avail - before, true
}

func (res *Result) markRow(y, x, w int) {
	for i := 0; i < w; i++ {
		res.set(x+i, y)
	}
}

func (res *Result) markCol(x, y, h int) {
	for i := 0; i < h; i++ {
		res.set(x, y+i)
	}
}

func (res *Result) set(x, y int) {
	if res.Area.Contains(x, y) {
		res.Borders[(y-res.Area.Y)*res.Area.W+(x-res.Area.X)] = true
	}
}

// BorderRune picks the box-drawing character for a border cell from which
// of its neighbors are also border cells.
func (res *Result) BorderRune(x, y int) rune {
	u, d := res.IsBorder(x, y-1), res.IsBorder(x, y+1)
	l, r := res.IsBorder(x-1, y), res.IsBorder(x+1, y)
	switch {
	case u && d && l && r:
		return '┼'
	case u && d && r:
		return '├'
	case u && d && l:
		return '┤'
	case l && r && d:
		return '┬'
	case l && r && u:
		return '┴'
	case u || d:
		if l || r {
			// corner pieces only appear at ragged edges; draw as lines
			if u && r {
				return '└'
			} else if u && l {
				return '┘'
			} else if d && r {
				return '┌'
			}
			return '┐'
		}
		return '│'
	default:
		return '─'
	}
}

// Adjacent reports whether the border cell (x, y) touches pane rect r,
// including diagonally (see ActiveBorder for which cells are drawn as
// the active pane's).
func Adjacent(r Rect, x, y int) bool {
	return x >= r.X-1 && x <= r.X+r.W && y >= r.Y-1 && y <= r.Y+r.H
}

// ActiveBorder reports whether the border cell (x, y) of r's tiled
// layer, its outer border (OuterBorder) included, is the active pane's,
// drawn in pane-active-border-style, when the pane at focus is active,
// as tmux 3.8 colours borders (measured from its screen at even and odd
// sizes, status line on top, at the bottom or off; the rule is the same
// relative to the pane area):
//
//   - halves (pane-border-indicators colour, the default, or both) with
//     exactly two tiled panes: a cell of the line between them, or of
//     its continuation across the outer border, is the first pane's
//     (left or above) for the first len/2+1 cells of the line (len its
//     cells, len/2 rounded down), the second pane's for the rest and the
//     outer border's cell: the first pane has the top (or left) part,
//     one cell more than half at an even length, the larger part at an
//     odd one. A cell off that line (the outer border's) is the pane's
//     where it touches it, as below.
//   - otherwise a cell touching the pane, diagonally too (Adjacent),
//     except a ┼ diagonally above-left of the pane's top-left cell.
//     That exception approximates tmux: at a four-way crossing its
//     choice follows the order the panes were created (in a 2x2 grid
//     the newest pane, sometimes the second newest too, goes without
//     the ┼, wherever it sits), which a Rex view doesn't give. The rule
//     matches the usual build order (splitting right and down, tiled
//     layouts) and misses some others (docs/untested.md).
func (r *Result) ActiveBorder(focus Rect, x, y int, halves bool) bool {
	if halves {
		if l, ok := r.twoPaneLine(); ok {
			ln := l.Line
			if l.Vertical() && x == ln.X && y >= ln.Y && y <= ln.Y+ln.H {
				return (y-ln.Y <= ln.H/2) == (focus.X < ln.X)
			}
			if !l.Vertical() && y == ln.Y && x >= ln.X && x <= ln.X+ln.W {
				return (x-ln.X <= ln.W/2) == (focus.Y < ln.Y)
			}
		}
	}
	if !Adjacent(focus, x, y) {
		return false
	}
	return x != focus.X-1 || y != focus.Y-1 || r.BorderRune(x, y) != '┼'
}

// twoPaneLine is the line between r's tiled panes when there are
// exactly two, and one line: a view placing a block twice can leave a
// line beside no second pane, and then no line is split in halves.
func (r *Result) twoPaneLine() (Border, bool) {
	if len(r.lines) != 1 {
		return Border{}, false
	}
	n := 0
	for _, p := range r.Panes {
		if !p.Floating {
			n++
		}
	}
	return r.lines[0], n == 2
}

// Border is one split's border line in a computed layout: the line of
// cells Compute draws between the split's two sides. Nothing in it is
// particular to the tiled layer: a Result for a floating layer's split
// tree would give the same.
//
// It names the split two ways. SplitID is the server's ID, which stays the
// same while the split exists (session.view; populated and stable on the
// current server, API revision 24), so it finds the same split in a later
// Result (Result.Border) after the view changes, as it may between a mouse
// press and the next motion. Before and After are a block on each side of
// the line, which is what session.resize_pane takes: the server picks the
// innermost split in Direction with Before on its before side and After
// on its after side. Any block of each side names this split and only it,
// since no other split has them on opposite sides; these are the blocks
// of each side nearest the line. For a view without split IDs,
// Result.BorderBetween(Before, After) finds the split again.
//
// Line and Split are where the split is now, for this Result's area; Ratio
// is the ratio the view gave. Read them from a fresh Result after a view
// change: another client, a window resize or a closed pane can move the
// line or remove the split.
type Border struct {
	SplitID string
	// Direction is the split's direction as the view gives it:
	// "vertical" for one side above the other, so the line is a row;
	// anything else ("horizontal") for side by side, so the line is a
	// column, as Compute draws it.
	Direction     string
	Before, After string
	Ratio         float64
	Line          Rect // the line's cells: one column (W 1) or one row (H 1)
	Split         Rect // the cells the split divides, the line included
	// MinBefore and MinAfter are the fewest cells each side needs along
	// the line's axis for Compute to draw all its panes (minExtent): 1
	// for a pane, both sides and the line for a split along the axis,
	// the larger side for one across it. RatioFor keeps the line within
	// them, so moving it never takes a side below what its own nesting
	// needs. They are a lower bound, not a guarantee: Compute divides an
	// inner split by its ratio, not by its sides' minimums, so a side at
	// its minimum still loses a pane when an inner split along the axis
	// has a ratio far from even (x/(y/w) at 5 rows with the inner ratio
	// 0.9 gives w no row). A side whose minimum is at most 3 (no more
	// than one split along the axis on any path down it) is always
	// drawn whole at its minimum or more.
	MinBefore, MinAfter int
}

// Vertical reports whether the line is a column, between a left and a
// right side (a "horizontal" split).
func (b Border) Vertical() bool { return b.Direction != "vertical" }

// Pos is the line's position: its column if Vertical, else its row.
func (b Border) Pos() int {
	if b.Vertical() {
		return b.Line.X
	}
	return b.Line.Y
}

// span returns the split's first cell and its length along the axis the
// line moves on.
func (b Border) span() (start, n int) {
	if b.Vertical() {
		return b.Split.X, b.Split.W
	}
	return b.Split.Y, b.Split.H
}

// Cells is the number of cells the before side gets with ratio, as
// Compute lays it out in the split's current size: 0 for a split too
// small to divide; for NaN, the cells it has now.
func (b Border) Cells(ratio float64) int {
	start, n := b.span()
	if math.IsNaN(ratio) && n >= 3 {
		return b.Pos() - start
	}
	before, _, ok := divide(n, ratio)
	if !ok {
		return 0
	}
	return before
}

// RatioFor is the ratio that gives the before side exactly before cells
// in the split's current size, the inverse of Compute's rounding:
// before/(n-1) for a split n cells across (the line takes one), which
// Compute puts exactly there (the round trip is exact, not within a
// cell). before is clamped to [MinBefore, n-1-MinAfter], and always to
// [1, n-2], so the ratio is inside (0, 1) as session.resize_pane
// requires. Where the split is already too small for both minimums, the
// range widens to take in where the line is now: the line may stay, or
// move to give the short side more, never less.
func (b Border) RatioFor(before int) float64 {
	start, n := b.span()
	avail := n - 1
	if avail < 2 {
		return b.Ratio // never drawn so: Compute needs 3 cells
	}
	lo, hi := max(b.MinBefore, 1), avail-max(b.MinAfter, 1)
	if cur := b.Pos() - start; cur >= 1 && cur <= avail-1 {
		lo, hi = min(lo, cur), max(hi, cur)
	}
	lo, hi = max(lo, 1), min(hi, avail-1)
	before = min(max(before, lo), hi)
	return float64(before) / float64(avail)
}

// RatioAt is the ratio that puts the line at pos: a column for a Vertical
// border, a row otherwise, in the Result's absolute coordinates, clamped
// as RatioFor clamps. A drag uses DragRatios, which calls it for each
// line it moves.
func (b Border) RatioAt(pos int) float64 {
	start, n := b.span()
	pos = min(max(pos, start-1), start+n) // no overflow; RatioFor clamps
	return b.RatioFor(pos - start)
}

// Shift is the ratio that moves the line by cells (negative: left or up),
// clamped as RatioFor clamps.
func (b Border) Shift(cells int) float64 {
	start, n := b.span()
	cells = min(max(cells, -n), n) // no overflow: Shift(math.MaxInt)
	return b.RatioFor(b.Pos() - start + cells)
}

// FindBorder reports which split's line the cell (x, y) is on. It is ok
// exactly when IsBorder(x, y): the window's outer edge, pane cells, a
// zoomed layout and a split too small to divide (which Compute doesn't
// draw) have none. Whether the cell is visible is the caller's question:
// a border cell under a floating pane is still a border cell here.
//
// Every border cell belongs to exactly one line: a split's line runs the
// whole length of the split, and the splits inside each side stop at it,
// so a junction (├ ┤ ┬ ┴ ┼) belongs to the line that runs through it,
// the outer split's, never to the one that ends against it. That is the
// cell tmux's layout_search_by_border finds; FindBorders adds the lines
// tmux also drags from a junction.
//
// It allocates nothing: it is meant for every mouse motion.
func (r *Result) FindBorder(x, y int) (Border, bool) {
	if i := r.lineAt(x, y); i >= 0 {
		return r.lines[i], true
	}
	return Border{}, false
}

// lineAt returns the index of the line holding (x, y), or -1.
func (r *Result) lineAt(x, y int) int {
	for i := range r.lines {
		if r.lines[i].Line.Contains(x, y) {
			return i
		}
	}
	return -1
}

// FindBorders appends to dst the lines a press at (x, y) picks up, as
// tmux 3.4 picks them for a drag's first motion
// (cmd_resize_pane_mouse_update): FindBorder's line for the cell itself
// and for each of its four neighbours, each once, the cell's own first.
// So a press on a junction, or on the end of a line next to another
// line, drags both; a press on the middle of a line drags that line
// alone. It appends nothing when the cell is not a border cell. A cell
// of the window's outer border (OuterBorder) is on no line, so it picks
// up only a neighbour's: the line that ends against it, as tmux 3.8
// drags the line ending at a ┤ or ┴ there, and nothing elsewhere on it
// (measured). With room in dst it allocates nothing.
//
// The set is fixed at the press, where tmux picks again at the previous
// pointer position on every motion, so this is tmux's set for the first
// motion only. Move the set with DragRatios on each motion; a line of it
// that the current Result no longer draws (Border(id) false: hidden by a
// window too small, or its split closed) is skipped for that motion,
// which doesn't end the drag.
func (r *Result) FindBorders(x, y int, dst []Border) []Border {
	own := r.lineAt(x, y)
	var seen [5]int
	n := 0
	switch {
	case own >= 0:
		dst = append(dst, r.lines[own])
		seen[0] = own
		n = 1
	case !r.OuterBorder(x, y):
		return dst
	}
	for _, d := range [4][2]int{{0, 1}, {1, 0}, {0, -1}, {-1, 0}} {
		i := r.lineAt(x+d[0], y+d[1])
		if i < 0 || slices.Contains(seen[:n], i) {
			continue
		}
		seen[n] = i
		n++
		dst = append(dst, r.lines[i])
	}
	return dst
}

// Border returns the line of the split with id, if this Result draws it:
// the way to find a Border again after the view changes. An empty id
// finds nothing.
func (r *Result) Border(id string) (Border, bool) {
	if id == "" {
		return Border{}, false
	}
	for i := range r.lines {
		if r.lines[i].SplitID == id {
			return r.lines[i], true
		}
	}
	return Border{}, false
}

// BorderBetween returns the line of the split with before in its before
// subtree and after in its after subtree, the two blocks' lowest common
// ancestor when it separates them that way, if this Result draws it: the
// split session.resize_pane picks for the pair, and the way to find a
// Border again for a view without split IDs. It still finds the split
// after a pane next to the line has been split, since the blocks stay
// on their sides.
func (r *Result) BorderBetween(before, after string) (Border, bool) {
	if r.root == nil || before == "" || after == "" || before == after {
		return Border{}, false
	}
	s := separating(r.root, before, after)
	if s == nil {
		return Border{}, false
	}
	for i, l := range r.splits {
		if l == s {
			return r.lines[i], true
		}
	}
	return Border{}, false
}

// separating returns the split under n with before in its before
// subtree and after in its after subtree, or nil.
func separating(n *rex.Node, before, after string) *rex.Split {
	for n.Split != nil {
		s := n.Split
		bb, ab := holds(&s.Before, before), holds(&s.Before, after)
		switch {
		case bb && ab:
			n = &s.Before
		case !bb && !ab:
			n = &s.After
		case bb && holds(&s.After, after):
			return s
		default:
			return nil
		}
	}
	return nil
}

// holds reports whether block is a leaf under n.
func holds(n *rex.Node, block string) bool {
	if n.Split == nil {
		return n.BlockID == block
	}
	return holds(&n.Split.Before, block) || holds(&n.Split.After, block)
}

// Target is a line a drag moves and the ratio to ask for it: pass both to
// session.resize_pane as they are (the client's setSplitRatio). Border is
// the line where it is once the lines before it in the drag (its
// ancestors) have moved: its Split is the split's rectangle then, which
// the ratio is relative to.
type Target struct {
	Border Border
	Ratio  float64
}

// DragRatios appends to dst the ratios that move lines, the set a press
// picked up (FindBorders, kept from the press), by the pointer's
// movement since the press, dx columns and dy rows: a Vertical line to
// its column at the press plus dx, any other to its row plus dy, each
// clamped as RatioFor clamps. The lines are taken in tree order, parents
// first, whatever their order in lines, and each one's ratio is computed
// in the layout its ancestors' new ratios make, so two parallel lines
// dragged together (an outer split's and one inside its side) both land
// on the pointer, where ratios all taken from this layout would move the
// inner one about twice as far. That matches tmux 3.4, which moves each
// line by the pointer's motion.
//
// This Result is the layout of the current view, each motion: lines it
// doesn't draw are skipped (see FindBorders). A line is found by its
// SplitID, or without one by its Before and After (BorderBetween). It
// allocates nothing beyond dst.
func (r *Result) DragRatios(lines []Border, dx, dy int, dst []Target) []Target {
	if r.root == nil || len(lines) == 0 {
		return dst
	}
	return dragNode(r.root, r.Area, lines, dx, dy, dst)
}

// dragNode is DragRatios for the subtree n laid out in rect, as place
// lays it out, with the new ratios of the lines moved above it.
func dragNode(n *rex.Node, rect Rect, lines []Border, dx, dy int, dst []Target) []Target {
	if n.Split == nil || rect.W <= 0 || rect.H <= 0 {
		return dst
	}
	s := n.Split
	col := s.Direction != "vertical"
	size, d := rect.H, dy
	if col {
		size, d = rect.W, dx
	}
	before, _, ok := divide(size, s.Ratio)
	if !ok {
		return dragNode(&s.Before, rect, lines, dx, dy, dst)
	}
	if i := matchLine(s, lines); i >= 0 {
		line := Rect{rect.X, rect.Y + before, rect.W, 1}
		if col {
			line = Rect{rect.X + before, rect.Y, 1, rect.H}
		}
		b := newBorder(s, line, rect)
		ratio := b.RatioAt(lines[i].Pos() + d)
		dst = append(dst, Target{b, ratio})
		before, _, _ = divide(size, ratio)
	}
	if col {
		dst = dragNode(&s.Before, Rect{rect.X, rect.Y, before, rect.H}, lines, dx, dy, dst)
		return dragNode(&s.After, Rect{rect.X + before + 1, rect.Y, size - before - 1, rect.H}, lines, dx, dy, dst)
	}
	dst = dragNode(&s.Before, Rect{rect.X, rect.Y, rect.W, before}, lines, dx, dy, dst)
	return dragNode(&s.After, Rect{rect.X, rect.Y + before + 1, rect.W, size - before - 1}, lines, dx, dy, dst)
}

// matchLine returns the index of the line in lines that is split s's, or
// -1: by split ID, or for a line without one, by its blocks.
func matchLine(s *rex.Split, lines []Border) int {
	for i := range lines {
		l := &lines[i]
		if l.SplitID != "" {
			if l.SplitID == s.SplitID {
				return i
			}
			continue
		}
		if holds(&s.Before, l.Before) && holds(&s.After, l.After) {
			return i
		}
	}
	return -1
}

// Dir is the way resize-pane moves a border: -L, -R, -U or -D.
type Dir int

// The directions of Dir.
const (
	Left Dir = iota
	Right
	Up
	Down
)

// PaneBorder returns the border that tmux's resize-pane -L, -R, -U or -D
// moves for the pane of block, and the signed number of cells to move it
// per cell asked (-1 for Left and Up, 1 for Right and Down): move it N
// cells with the client's shiftSplit(b, sign*N), or b.Shift(sign*N) for
// the ratio from where the view has it.
//
// As in tmux (layout_resize_pane), the border is one of the pane's own:
// its right one (bottom for Up and Down), unless the pane is the last of
// its row (column), then its left (top) one, whichever way it moves. Rex
// splits are binary where tmux's are n-ary, so a tmux row is a chain of
// splits of the same direction with no split of the other direction
// between them: walking up from the pane, the first split of the
// direction asked starts the chain, the first split of the chain with the
// pane on its before side has the pane's right border, and with none
// (the pane is last in the row) the chain's first split has its left
// border. A pane with no split of that direction above it has no border
// to move, and neither does one whose border Compute doesn't draw (too
// small, or a zoomed layout: compute one without the zoom to resize a
// zoomed window's panes). Unlike tmux, the line stops at the sides'
// minimums (Border.MinBefore); tmux goes on to shrink the panes on the
// far side.
func (r *Result) PaneBorder(block string, d Dir) (b Border, sign int, ok bool) {
	if r.root == nil || block == "" {
		return Border{}, 0, false
	}
	vertical := d == Left || d == Right // the line is a column
	sign = 1
	if d == Left || d == Up {
		sign = -1
	}
	path, found := pathTo(r.root, block, nil)
	if !found {
		return Border{}, 0, false
	}
	// path[0] is the root's split; walk from the pane up.
	first := -1
	for i := len(path) - 1; i >= 0; i-- {
		col := path[i].s.Direction != "vertical"
		if first < 0 {
			if col != vertical {
				continue
			}
			first = i
		} else if col != vertical {
			break // the chain (a tmux row or column) ends
		}
		if path[i].before {
			first = i
			break
		}
	}
	if first < 0 {
		return Border{}, 0, false
	}
	for i, s := range r.splits {
		if s == path[first].s {
			return r.lines[i], sign, true
		}
	}
	return Border{}, 0, false
}

// step is one split on the way from the root to a block, and the side
// the block is on.
type step struct {
	s      *rex.Split
	before bool
}

// pathTo appends to path the splits from n down to block's leaf, and
// reports whether block is under n.
func pathTo(n *rex.Node, block string, path []step) ([]step, bool) {
	if n.Split == nil {
		return path, n.BlockID == block
	}
	if p, ok := pathTo(&n.Split.Before, block, append(path, step{n.Split, true})); ok {
		return p, true
	}
	return pathTo(&n.Split.After, block, append(path, step{n.Split, false}))
}
