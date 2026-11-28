// This file is derived from tmux 3.8: the selection from window-copy.c
// (window_copy_start_selection, window_copy_set_selection,
// window_copy_synchronize_cursor, window_copy_synchronize_cursor_end,
// window_copy_update_selection, window_copy_update_selection_view,
// window_copy_adjust_selection, window_copy_cursor_limit,
// window_copy_get_selection, window_copy_copy_selection,
// window_copy_copy_line, window_copy_clear_selection,
// window_copy_other_end, window_copy_rectangle_set and the selection and
// copy commands) and screen_check_selection from screen.c. Their copyright and permission
// notices follow.
//
// From window-copy.c:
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
//
// From screen.c:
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

// The selection, as tmux keeps it in window_copy_mode_data with mode-keys
// vi. Word selection (select-word) isn't here yet.

// drag is tmux's cursordrag: which end of the selection follows the
// cursor.
type drag uint8

const (
	dragNone  drag = iota // neither: the selection stays (after scroll-up with one)
	dragEnd               // CURSORDRAG_ENDSEL
	dragStart             // CURSORDRAG_SEL
)

// lineSel is tmux's lineflag: a line selection, and which way it runs.
type lineSel uint8

const (
	lineNone lineSel = iota
	lineLeftRight
	lineRightLeft
)

// selection is the selection state. on is tmux's screen.sel being set;
// the rest is kept as tmux keeps it, positions absolute.
type selection struct {
	on       bool
	start    Pos  // selx, sely: the anchor
	end      Pos  // endselx, endsely
	drag     drag // cursordrag
	line     lineSel
	lineMode bool // selflag is SEL_LINE (else SEL_CHAR)
	// d is where select-line began (dx, dy); startR and endR are the
	// line selection's first and last rows' ends (selrx, selry,
	// endselrx, endselry).
	d, startR, endR Pos
}

// copyResult is what a copy command left for Do to report.
type copyResult struct {
	done     bool
	text     []byte
	atCursor bool
}

// Region is the selection in view, as tmux's screen_set_selection keeps
// it: the start and end in viewport coordinates, clipped to the view by
// window_copy_adjust_selection. For a rectangle, Selection sets the
// columns itself (SX and EX are its sides, as selectionText takes them,
// not the ends' columns).
type Region struct {
	SX, SY, EX, EY int
	Rect           bool
}

// HasSelection reports whether there is a selection.
func (v *View) HasSelection() bool { return v.sel.on }

// Selection returns the selection's region in view, or false if there is
// none or it is all above or all below the view (window_copy_set_selection
// hides it then).
func (v *View) Selection() (Region, bool) {
	if !v.sel.on {
		return Region{}, false
	}
	sx, sy, startRel := v.adjustSelection(v.sel.start)
	ex, ey, endRel := v.adjustSelection(v.sel.end)
	if startRel == endRel && startRel != relOnScreen {
		return Region{}, false
	}
	r := Region{SX: sx, SY: sy, EX: ex, EY: ey, Rect: v.rect}
	if v.rect {
		// tmux highlights the columns between the selection's ends but
		// copies those between one end and the cursor (V then C-v and h,
		// or a rectangle frozen by scroll-up and then moved): highlight
		// what a copy copies, the columns selectionText takes.
		r.SX, r.EX = v.rectColumn(), v.cx
	}
	return r, true
}

// rectColumn is the column of a rectangle's side that isn't the cursor's,
// as window_copy_get_selection takes it.
func (v *View) rectColumn() int {
	if v.sel.drag == dragEnd {
		return v.sel.start.X
	}
	return v.sel.end.X
}

const (
	relAbove = iota
	relOnScreen
	relBelow
)

// adjustSelection is window_copy_adjust_selection: p in viewport
// coordinates, clipped to the view, and where it was.
func (v *View) adjustSelection(p Pos) (x, y, rel int) {
	top := v.Top()
	switch {
	case p.Y < top:
		x = p.X
		if !v.rect {
			x = 0
		}
		return x, 0, relAbove
	case p.Y > top+v.sy-1:
		// tmux uses sx-1, which highlights the last column of the bottom
		// row when the other end is there one past it, though the copy
		// takes nothing of that row; sx (one past) highlights the same
		// cells otherwise.
		x = p.X
		if !v.rect {
			x = v.sx
		}
		return x, v.sy - 1, relBelow
	}
	return p.X, p.Y - top, relOnScreen
}

// Contains reports whether the cell at viewport position (px, py) is
// selected (screen_check_selection, mode-keys vi): a rectangle's columns
// on each of its rows; otherwise from the start to the end, both
// included, rows between them all their width.
func (r Region) Contains(px, py int) bool {
	if r.Rect {
		switch {
		case r.SY < r.EY:
			if py < r.SY || py > r.EY {
				return false
			}
		case r.SY > r.EY:
			if py > r.SY || py < r.EY {
				return false
			}
		default:
			if py != r.SY {
				return false
			}
		}
		if r.EX < r.SX {
			return px >= r.EX && px <= r.SX
		}
		return px >= r.SX && px <= r.EX
	}
	switch {
	case r.SY < r.EY:
		if py < r.SY || py > r.EY {
			return false
		}
		if py == r.SY && px < r.SX {
			return false
		}
		if py == r.EY && px > r.EX {
			return false
		}
	case r.SY > r.EY:
		if py > r.SY || py < r.EY {
			return false
		}
		if py == r.EY && px < r.EX {
			return false
		}
		// tmux highlights nothing of the start's row when the start is
		// at column 0, but copies its first cell (abc, def; Space on d,
		// k, l copies bc and d): highlight what is copied.
		if py == r.SY && px > r.SX {
			return false
		}
	default:
		if py != r.SY {
			return false
		}
		if r.EX < r.SX {
			return px <= r.SX && px >= r.EX
		}
		return px >= r.SX && px <= r.EX
	}
	return true
}

// cursorLimit is window_copy_cursor_limit with mode-keys vi: the column
// of the row's last character, or with allowOneMore one past it.
func (v *View) cursorLimit(y int, allowOneMore bool) int {
	if allowOneMore {
		return v.lineLength(y)
	}
	return v.lineLimit(y)
}

// startSelection is window_copy_start_selection.
func (v *View) startSelection() {
	v.sel.start = v.Cursor()
	v.sel.end = v.sel.start
	v.sel.drag = dragEnd
	v.setSelection(false)
}

// updateSelection is window_copy_update_selection: it moves the end being
// dragged to the cursor, if there is a selection.
func (v *View) updateSelection(noReset bool) {
	if !v.sel.on && v.sel.line == lineNone {
		return
	}
	v.setSelection(noReset)
}

// updateSelectionView is window_copy_update_selection_view, after the view
// moved. tmux keeps the ends where they were when no end is being dragged,
// but synchronizing then changes nothing anyway, so it is updateSelection.
func (v *View) updateSelectionView() { v.updateSelection(false) }

// setSelection is window_copy_set_selection; the region is computed when
// asked for (Selection).
func (v *View) setSelection(noReset bool) {
	v.synchronizeCursor(noReset)
	v.sel.on = true
}

// synchronizeCursor is window_copy_synchronize_cursor.
func (v *View) synchronizeCursor(noReset bool) {
	switch v.sel.drag {
	case dragEnd:
		v.synchronizeCursorEnd(false, noReset)
	case dragStart:
		v.synchronizeCursorEnd(true, noReset)
	}
}

// synchronizeCursorEnd is window_copy_synchronize_cursor_end, without word
// selection.
func (v *View) synchronizeCursorEnd(begin, noReset bool) {
	xx, yy := v.cx, v.Cursor().Y
	if v.sel.lineMode && !noReset {
		begin = false
		if v.sel.d.Y > yy {
			// Right to left.
			xx = 0
			begin = true
			v.sel.end = v.sel.endR
		} else {
			if yy < v.sel.endR.Y {
				yy = v.sel.endR.Y
			}
			xx = v.lineLength(yy)
			v.sel.start = v.sel.startR
		}
	}
	if begin {
		v.sel.start = Pos{Y: yy, X: xx}
	} else {
		v.sel.end = Pos{Y: yy, X: xx}
	}
}

// clearSelection is window_copy_clear_selection. The rectangle flag stays,
// as in tmux, until the mode ends.
func (v *View) clearSelection() {
	v.sel = selection{}
	if px := v.cursorLimit(v.Cursor().Y, v.rect); v.cx > px {
		v.updateCursor(px, v.cy)
	}
}

// otherEnd is window_copy_other_end: the cursor moves to the other end of
// the selection, which it then drags.
func (v *View) otherEnd() {
	if !v.sel.on && v.sel.line == lineNone {
		return
	}
	switch v.sel.line {
	case lineLeftRight:
		v.sel.line = lineRightLeft
	case lineRightLeft:
		v.sel.line = lineLeftRight
	}
	if v.sel.drag == dragEnd {
		v.sel.drag = dragStart
	} else {
		v.sel.drag = dragEnd
	}
	p := v.sel.end
	if v.sel.drag == dragStart {
		p = v.sel.start
	}
	cy, yy := v.cy, v.Cursor().Y
	v.cx = p.X
	h := v.hsize()
	switch top := h - v.oy; {
	case p.Y < top:
		v.oy = h - p.Y
		v.cy = 0
	case p.Y >= top+v.sy:
		// tmux tests p.Y > top+sy, leaving the cursor a row below the
		// view when the end is just below it.
		v.oy = h - p.Y + v.sy - 1
		v.cy = v.sy - 1
	default:
		v.cy = cy + p.Y - yy
	}
	if px := v.cursorLimit(v.Cursor().Y, v.rect); v.cx > px {
		v.cx = px
	}
	v.updateSelection(true)
}

// setRectangle is window_copy_rectangle_set.
func (v *View) setRectangle(on bool) {
	v.sel.line = lineNone
	v.rect = on
	if px := v.cursorLimit(v.Cursor().Y, v.rect); v.cx > px {
		v.updateCursor(px, v.cy)
	}
	v.updateSelection(false)
}

// beginSelection is window_copy_cmd_begin_selection.
func (v *View) beginSelection() {
	v.sel.line = lineNone
	v.sel.lineMode = false
	v.startSelection()
}

// selectLine is window_copy_cmd_select_line: the cursor's line, and n-1
// more below.
func (v *View) selectLine(n int) bool {
	v.sel.line = lineLeftRight
	v.rect = false
	v.sel.lineMode = true
	v.sel.d = v.Cursor()
	v.startOfLine()
	v.sel.startR = v.Cursor()
	v.sel.endR.Y = v.sel.startR.Y
	v.startSelection()
	v.endOfLine()
	v.sel.endR.Y = v.Cursor().Y
	v.sel.endR.X = v.lineLength(v.sel.endR.Y)
	v.steps(n-1, func() bool {
		v.cursorDown(false)
		v.endOfLine()
		return false
	})
	return false
}

// copySelection copies the selection, or if there is none says the
// search match at the cursor is wanted (window_copy_copy_selection).
func (v *View) copySelection() {
	v.copied = copyResult{done: true}
	if !v.sel.on && v.sel.line == lineNone {
		v.copied.atCursor = true
		return
	}
	// An empty selection (a wide character's right half alone) copies
	// nothing, as tmux's window_copy_get_selection returns none.
	if text := v.selectionText(); len(text) > 0 {
		v.copied.text = text
	}
}

// copyCommand makes the copy-selection and copy-pipe commands, and
// append-selection (there are no paste buffers to append to, and tmux
// sends the outer terminal just the selection): copy, then clear the
// selection unless noClear, and with cancel end the mode.
func copyCommand(noClear, cancel bool) command {
	return func(v *View, _ int) bool {
		v.copySelection()
		if !noClear {
			v.clearSelection()
		}
		return cancel
	}
}

// copyLineCommand makes copy-line and copy-end-of-line and their kin
// (window_copy_do_copy_line, window_copy_do_copy_end_of_line): select from
// the start of the line (or the cursor) to the end of the line n-1 rows
// down, copy it, and put the cursor back.
func copyLineCommand(fromStart, cancel bool) command {
	return func(v *View, n int) bool {
		cx, cy, oy := v.cx, v.cy, v.oy
		if fromStart {
			v.sel.lineMode = false
			v.startOfLine()
		}
		v.startSelection()
		v.steps(n-1, func() bool { v.cursorDown(false); return false })
		v.endOfLine()
		v.copySelection()
		if cancel {
			return true
		}
		v.clearSelection()
		v.cx, v.cy, v.oy = cx, cy, oy
		return false
	}
}

// otherEndCommand is window_copy_cmd_other_end: an odd count swaps ends.
func (v *View) otherEndCommand(n int) bool {
	v.sel.lineMode = false
	if n%2 != 0 {
		v.otherEnd()
	}
	return false
}

// selectionText is the selection's text, as window_copy_get_selection
// makes it with mode-keys vi, or nil if there is none or it is empty:
// rows that wrap are joined, trailing blanks are dropped, and the final
// newline is kept only when the selection ends past its line's end. It
// reads each selected row once, so it is bounded by the grid's rows.
func (v *View) selectionText() []byte {
	if !v.sel.on && v.sel.line == lineNone {
		return nil
	}
	sx, sy, ex, ey := v.sel.start.X, v.sel.start.Y, v.sel.end.X, v.sel.end.Y
	if ey < sy || (ey == sy && ex < sx) {
		sx, sy, ex, ey = ex, ey, sx, sy
	}
	sy, ey = clamp(sy, 0, v.rows-1), clamp(ey, 0, v.rows-1)
	eyLast := v.copyLength(ey)
	ex = min(ex, eyLast)

	var firstsx, restsx, lastex, restex int
	if v.rect {
		// The cursor's column is the other side of the rectangle.
		selx := v.rectColumn()
		if selx < v.cx {
			firstsx, restsx = selx, selx
			lastex, restex = v.cx+1, v.cx+1
		} else {
			firstsx, restsx = v.cx, v.cx
			lastex, restex = selx+1, selx+1
		}
	} else {
		lastex, restex = ex+1, v.sx
		firstsx, restsx = sx, 0
	}

	var buf []byte
	for y := sy; y <= ey; y++ {
		from, to := restsx, restex
		if y == sy {
			from = firstsx
		}
		if y == ey {
			to = lastex
		}
		buf = v.copyLine(buf, y, from, to)
	}
	if len(buf) == 0 {
		return nil
	}
	// Remove the final newline, unless the selection ends past the end
	// of its line.
	if lastex <= eyLast && (!v.wrapped(ey) || lastex != eyLast) && buf[len(buf)-1] == '\n' {
		buf = buf[:len(buf)-1]
	}
	return buf
}

// copyLength is the length of row y without trailing blanks
// (grid_line_length), from the row's text when the grid has it.
func (v *View) copyLength(y int) int {
	if text, ok := v.asciiRow(y); ok {
		return len(text)
	}
	return v.lineLength(y)
}

// asciiRow returns row y's cells as bytes, through the grid's ASCIIRower.
func (v *View) asciiRow(y int) ([]byte, bool) {
	if ar, ok := v.g.(ASCIIRower); ok && y >= 0 && y < v.rows {
		if text, ok := ar.ASCIIRow(y); ok && len(text) <= v.sx {
			return text, true
		}
	}
	return nil, false
}

// copyLine is window_copy_copy_line: row y's cells from sx up to ex, and
// a newline unless the row wraps and the copy runs to its end. A row that
// wraps keeps its trailing blanks, but not a spacer (Cell.Spacer), which
// isn't text: the row ends before it. tmux copies differently there: the
// blank a wide character left at a wrap is a space, and a copy ending
// just before it ends with a newline (abcdefghi漢字xyz at 10 columns:
// the line copies "abcdefghi 漢字xyz" and the i alone "i\n" in tmux,
// "abcdefghi漢字xyz" and "i" here). A tab is the blanks libghostty
// keeps for it, so it copies as spaces where tmux copies a tab.
func (v *View) copyLine(buf []byte, y, sx, ex int) []byte {
	if sx > ex {
		return buf
	}
	wrapped := v.wrapped(y)
	text, fast := v.asciiRow(y)
	if fast && wrapped && len(text) < v.sx {
		// The text doesn't say whether its blank end is a spacer.
		fast = false
	}
	var l Line
	xx := v.sx
	if !fast {
		l = v.line(y)
		if wrapped && cellOf(l, v.sx-1).Spacer {
			xx = v.sx - 1
		}
	}
	if !wrapped {
		if fast {
			xx = len(text)
		} else {
			xx = v.lineLength(y)
		}
	}
	ex, sx = min(ex, xx), min(sx, xx)
	for i := sx; i < ex; i++ {
		if fast {
			if i < len(text) {
				buf = append(buf, text[i])
			} else {
				buf = append(buf, ' ')
			}
			continue
		}
		switch c := cellOf(l, i); {
		case isPadding(c):
			// A wide character whose first cell is left of a rectangle
			// is neither copied nor highlighted, as in tmux (ab, 漢字x,
			// cdefg: columns 1 to 3 copy 字).
		case c.Text == "":
			buf = append(buf, ' ')
		default:
			buf = append(buf, c.Text...)
		}
	}
	if !wrapped || ex != xx {
		buf = append(buf, '\n')
	}
	return buf
}

// TextEnd is where row y's text ends, for a caller carrying positions
// through a reflow: one past its last character, its trailing blanks not
// counted; but a wrapped row's blanks are text (its line goes on after
// them), so it ends at its last column, or before a spacer there.
func (v *View) TextEnd(y int) int {
	if v.wrapped(y) {
		if cellOf(v.line(y), v.sx-1).Spacer {
			return v.sx - 1
		}
		return v.sx
	}
	return v.lineLength(y)
}

// SelectionPoints returns the positions the selection keeps, for a caller
// to carry through a reflow (see SetSelectionPoints), or nil if there is
// no selection.
func (v *View) SelectionPoints() []Pos {
	if !v.sel.on {
		return nil
	}
	return []Pos{v.sel.start, v.sel.end, v.sel.d, v.sel.startR, v.sel.endR}
}

// SetSelectionPoints puts back the positions SelectionPoints returned,
// moved by a reflow, clamped to the grid, and brings the end being
// dragged back to the cursor. It does nothing without a selection or
// given the wrong number of positions.
//
// tmux clears the selection on a resize (window_copy_size_changed). In
// trex a resize usually comes from another client, at any moment, so the
// selection stays, as the view does (see Resize).
func (v *View) SetSelectionPoints(ps []Pos) {
	if !v.sel.on || len(ps) != 5 {
		return
	}
	for i := range ps {
		ps[i] = Pos{Y: clamp(ps[i].Y, 0, v.rows-1), X: clamp(ps[i].X, 0, v.sx)}
	}
	v.sel.start, v.sel.end, v.sel.d, v.sel.startR, v.sel.endR = ps[0], ps[1], ps[2], ps[3], ps[4]
	v.updateSelection(false)
}

// clampSelection keeps the selection's positions on the grid after it
// changed size.
func (v *View) clampSelection() {
	if !v.sel.on {
		return
	}
	for _, p := range []*Pos{&v.sel.start, &v.sel.end, &v.sel.d, &v.sel.startR, &v.sel.endR} {
		*p = Pos{Y: clamp(p.Y, 0, v.rows-1), X: clamp(p.X, 0, v.sx)}
	}
	v.updateSelection(false)
}
