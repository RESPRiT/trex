// This file is derived from tmux 3.8's window-copy.c: window_copy_move_mouse,
// window_copy_start_drag, window_copy_drag_update, window_copy_drag_release
// and window_copy_mouse_in_selection. Its copyright and permission notice
// follow.
//
// Copyright (c) 2007 Nicholas Marriott <nicholas.marriott@gmail.com>
//
// Permission to use, copy, modify, and distribute this software for any
// purpose with or without fee is hereby granted, provided that the above
// copyright notice and this permission notice appear in all copies.
//
// THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
// WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
// MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
// ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
// WHATSOEVER RESULTING FROM LOSS OF MIND, USE, DATA OR PROFITS, WHETHER
// IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING
// OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.

package copymode

// The mouse: the cursor moved to the pointer, and a selection made by
// dragging. Positions here are viewport cells (column, row from the
// view's top); the pointer's may be outside the view while the button is
// held, and is clamped to it.
//
// A drag's auto-scroll differs from tmux's beyond the view. On the
// view's top or bottom row it is tmux's (DragTo): with mode-keys vi a
// line per qualifying motion. tmux ignores a pointer outside the pane;
// here, with the pointer beyond the view's top or bottom, the scroll
// continues, the cursor (and the selection's end) staying on the edge
// row; the caller runs the steps (DragScroll) on a timer.

// PointerTo moves the cursor to viewport cell (x, y), no further right
// than the line allows, as tmux does before a copy-mode command run by a
// mouse binding (window_copy_move_mouse). A cell outside the view is
// ignored: tmux moves the cursor only when the pointer is on the pane.
func (v *View) PointerTo(x, y int) {
	if x < 0 || y < 0 || x >= v.sx || y >= v.sy {
		return
	}
	v.updateCursor(x, y)
}

// StartDrag starts a mouse selection at viewport cell (px, py), where the
// button went down, and drags it to (x, y), where the pointer is now
// (window_copy_start_drag, then window_copy_drag_update). A press on the
// selection drags its nearer end; anywhere else starts a new character
// selection there. It reports which edge the pointer is at or beyond,
// as DragTo does. Dragging is set until EndDrag.
func (v *View) StartDrag(px, py, x, y int) (edge int) {
	px, py = clamp(px, 0, v.sx-1), clamp(py, 0, v.sy-1)
	onStart, onEnd, inside := v.mouseInSelection(px, py)
	// tmux resets the selection's kind whenever the press is on the
	// selection (one of the ends is then always nearer) or off it, so a
	// mouse selection is always one of characters.
	v.sel.line = lineNone
	v.sel.lineMode = false
	v.updateCursor(px, py)
	if !inside {
		v.startSelection()
	} else {
		switch {
		case onStart:
			v.sel.drag = dragStart
		case onEnd:
			v.sel.drag = dragEnd
		}
		v.updateSelection(false)
	}
	v.Dragging = true
	return v.DragTo(x, y)
}

// DragTo moves the cursor, and the end of the selection being dragged,
// to viewport cell (x, y), clamped to the view (window_copy_drag_update).
// On the view's top or bottom row it does as tmux there: a line of
// scroll (window_copy_cursor_up or _down, scroll only) when the motion
// changed the cursor's row or left its column as it was, so a drag
// along the row selects just what it passes over. Beyond the view (y
// above its top or below its bottom) it scrolls a line toward it and
// reports the edge, -1 or 1, for the caller to repeat DragScroll while
// the pointer stays there; otherwise it reports 0.
func (v *View) DragTo(x, y int) (edge int) {
	oldX, oldY := v.cx, v.cy
	v.updateCursor(clamp(x, 0, v.sx-1), clamp(y, 0, v.sy-1))
	v.updateSelection(false)
	switch {
	case y < 0:
		edge = -1
	case y > v.sy-1:
		edge = 1
	}
	if edge != 0 {
		v.DragScroll(x, edge)
		return edge
	}
	if oldY != v.cy || oldX == v.cx {
		switch {
		case y == 0:
			v.cursorUp(true)
		case y == v.sy-1:
			v.cursorDown(true)
		}
	}
	return 0
}

// DragScroll scrolls the view a line toward edge (-1 up into the
// history, 1 down), the cursor staying on that edge's row at column x
// (clamped), and the selection's dragged end with it. It reports whether
// the view moved: false at the top of the history or the bottom.
func (v *View) DragScroll(x, edge int) bool {
	oy := v.oy
	row := 0
	if edge < 0 {
		v.scrollDown(1)
	} else {
		v.scrollUp(1)
		row = v.sy - 1
	}
	v.updateCursor(clamp(x, 0, v.sx-1), row)
	v.updateSelection(false)
	return v.oy != oy
}

// EndDrag ends a mouse selection when the button is let go: the
// selection stays, but no end follows the cursor any more
// (window_copy_drag_release).
func (v *View) EndDrag() {
	v.sel.drag = dragNone
	v.Dragging = false
}

// mouseInSelection is window_copy_mouse_in_selection, for viewport cell
// (x, y): whether it is on the selection (the cursor's cell counts), and
// if so which end is nearer: the start on a tie.
func (v *View) mouseInSelection(x, y int) (onStart, onEnd, inside bool) {
	if !v.sel.on {
		return false, false, false
	}
	top := v.Top()
	if s := v.sel.start; s.Y >= top && s.Y-top < v.sy && x == s.X && y == s.Y-top {
		return true, false, true
	}
	if e := v.sel.end; e.Y >= top && e.Y-top < v.sy && x == e.X && y == e.Y-top {
		return false, true, true
	}
	if x != v.cx || y != v.cy {
		r, ok := v.Selection()
		if !ok || !r.Contains(x, y) {
			return false, false, false
		}
	}
	pos := func(p Pos) int64 { return int64(p.Y)*int64(v.sx+1) + int64(p.X) }
	m := pos(Pos{Y: top + y, X: x})
	ds, de := abs64(m-pos(v.sel.start)), abs64(m-pos(v.sel.end))
	if ds <= de {
		return true, false, true
	}
	return false, true, true
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
