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
	// Dups lists the blocks a buggy view places more than once (in two
	// layers, or twice in one tree), in layout order: only the first
	// place is laid out, so a block has at most one pane.
	Dups []string
	top  []int32 // ComputeWindow's z-buffer: see Top
	once *dedup  // the blocks placed so far, shared by a window's layers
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
func (r *Result) Equal(o *Result) bool {
	if r == nil || o == nil {
		return r == o
	}
	if r.Area != o.Area || !slices.Equal(r.Panes, o.Panes) || !slices.Equal(r.Borders, o.Borders) ||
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
// border cell.
func (r *Result) IsBorder(x, y int) bool {
	if !r.Area.Contains(x, y) {
		return false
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
	res.place(&s.Before, Rect{r.X, r.Y, before, r.H})
	res.markCol(r.X+before, r.Y, r.H)
	res.place(&s.After, Rect{r.X + before + 1, r.Y, after, r.H})
}

// divide splits n cells into before, a one-cell border, and after. It fails
// when there is no room for both sides.
func divide(n int, ratio float64) (before, after int, ok bool) {
	if n < 3 {
		return 0, 0, false
	}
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
// including diagonally, so the focused pane's border can be highlighted.
func Adjacent(r Rect, x, y int) bool {
	return x >= r.X-1 && x <= r.X+r.W && y >= r.Y-1 && y <= r.Y+r.H
}
