package layout

import "github.com/RESPRiT/trex/internal/rex"

// A window smaller than the cells a client shows it in, because another
// client sized its panes, is drawn as tmux 3.8 draws a window smaller than
// its client (window-size latest, measured with two clients of different
// sizes): at the top-left, with a one-cell border down its right edge and
// along its bottom edge where it falls short of them, and a fill outside
// it. The border is a pane border like the others: it joins the borders
// between panes (┤, ┴), meets itself in ┘, and is a border to the mouse.

// Within lays out w as ComputeWindow does, in a window of size (ww, wh)
// at screen's top-left, cut to screen where it is larger. When that is
// smaller than screen either way, the Result's Screen is screen (see
// Result.Screen); otherwise Within is ComputeWindow in screen.
func Within(w *rex.Window, screen Rect, ww, wh int) *Result {
	area := Rect{X: screen.X, Y: screen.Y, W: min(max(ww, 0), screen.W), H: min(max(wh, 0), screen.H)}
	if area == screen || area.W <= 0 || area.H <= 0 {
		return ComputeWindow(w, screen)
	}
	res := ComputeWindow(w, area)
	res.Screen = screen
	return res
}

// Outside reports whether r's window is smaller than its Screen.
func (r *Result) Outside() bool {
	return r.Screen != (Rect{}) && r.Screen != r.Area
}

// OuterBorder reports whether the cell (x, y) is on the window's outer
// border: the column right of Area and the row below it, as far as they
// are in Screen, with the corner where both are. Only a Result with an
// Outside has one.
func (r *Result) OuterBorder(x, y int) bool {
	if !r.Outside() {
		return false
	}
	a, s := r.Area, r.Screen
	right, bottom := a.X+a.W, a.Y+a.H
	if !s.Contains(x, y) {
		return false
	}
	return x == right && y >= a.Y && y <= bottom || y == bottom && x >= a.X && x <= right
}

// FillRects returns the parts of Screen outside the window and its outer
// border, which tmux fills: the columns right of the border, the full
// height of Screen, and the rows below it, as wide as the window and its
// border. Either may be empty.
func (r *Result) FillRects() (right, below Rect) {
	if !r.Outside() {
		return Rect{}, Rect{}
	}
	a, s := r.Area, r.Screen
	bx := a.X + a.W + 1 // past the right border
	right = Rect{X: bx, Y: s.Y, W: max(s.X+s.W-bx, 0), H: s.H}
	by := a.Y + a.H + 1
	below = Rect{X: s.X, Y: by, W: min(bx, s.X+s.W) - s.X, H: max(s.Y+s.H-by, 0)}
	return right, below
}

// Extent is the size of the window w as a client that sized its panes
// lays it out, from each pane's size (size: its columns and rows, ok
// false if unknown): a zoomed block's size, or the tiled layout's, its
// splits adding up their sides and the one-cell line between them along
// their direction and taking the larger side across it. ok is false if
// any pane's size is unknown, or there is no layout.
//
// TODO: a pane the sizing client hides (a split with no room for both
// sides, see Compute) keeps an old size, which is added in all the same;
// and Rex.app lays panes out in pixels, so its panes' sizes may not add
// up to a window exactly. Either way the window is laid out by its ratios
// in the size found, as any window is.
func Extent(w *rex.Window, size func(block string) (cols, rows int, ok bool)) (cols, rows int, ok bool) {
	if z := w.ZoomedBlockID; z != "" {
		return size(z)
	}
	if z := w.TiledZoomedBlockID; z != "" {
		return size(z)
	}
	t := w.Tiled()
	if t == nil || t.Layout == nil {
		return 0, 0, false
	}
	return extent(t.Layout, size)
}

func extent(n *rex.Node, size func(string) (int, int, bool)) (int, int, bool) {
	if n.Split == nil {
		if n.BlockID == "" {
			return 0, 0, false
		}
		return size(n.BlockID)
	}
	bw, bh, ok := extent(&n.Split.Before, size)
	if !ok {
		return 0, 0, false
	}
	aw, ah, ok := extent(&n.Split.After, size)
	if !ok {
		return 0, 0, false
	}
	if n.Split.Direction == "vertical" {
		return max(bw, aw), bh + 1 + ah, true
	}
	return bw + 1 + aw, max(bh, ah), true
}
