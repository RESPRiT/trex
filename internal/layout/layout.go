// Package layout turns a Rex split tree into whole-cell rectangles for a
// character grid, with one-cell borders between panes, the way tmux lays
// out panes.
package layout

import (
	"math"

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
}

// Result is a computed layout: panes plus a mask of border cells.
type Result struct {
	Area    Rect
	Panes   []Pane
	Borders []bool // len Area.W*Area.H, true for border cells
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
func Compute(w *rex.Window, area Rect) *Result {
	res := &Result{Area: area, Borders: make([]bool, max(area.W*area.H, 0))}
	if area.W <= 0 || area.H <= 0 {
		return res
	}
	if w.TiledZoomedBlockID != "" {
		res.Panes = []Pane{{BlockID: w.TiledZoomedBlockID, Rect: area}}
		return res
	}
	tiled := w.Tiled()
	if tiled == nil || tiled.Layout == nil {
		return res
	}
	res.place(tiled.Layout, area)
	return res
}

func (res *Result) place(n *rex.Node, r Rect) {
	if n.Split == nil {
		if n.BlockID != "" && r.W > 0 && r.H > 0 {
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
