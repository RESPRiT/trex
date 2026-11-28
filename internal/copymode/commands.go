// This file is derived from tmux 3.8's window-copy.c (the copy-mode commands),
// whose copyright and permission notice follow.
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

// The commands, transcribed from tmux 3.8's window-copy.c with mode-keys
// vi and no selection. Comments name the tmux function each follows.

func (v *View) reader() *reader {
	return &reader{v: v, cx: v.cx, cy: v.Cursor().Y}
}

// updateCursor moves the cursor to viewport position (cx, cy), no further
// right than the line's last character (window_copy_update_cursor).
func (v *View) updateCursor(cx, cy int) {
	if cy >= 0 && cy < v.sy {
		cx = min(cx, v.lineLimit(v.Top()+cy))
	}
	v.cx, v.cy = cx, cy
}

// rememberColumn records the wanted column unless the cursor is past the
// end of its line (tmux's lastcx and lastsx).
func (v *View) rememberColumn() {
	if ox := v.lineLength(v.Cursor().Y); v.cx != ox {
		v.lastcx, v.lastsx = v.cx, ox
	}
}

// pastWanted reports whether vertical motion left the cursor beyond the
// line, or the wanted column was the end of its line and this one ends
// elsewhere: then the cursor goes to the end of the line.
func (v *View) pastWanted() (px int, ok bool) {
	px = v.lineLength(v.Cursor().Y)
	return px, (v.cx >= v.lastsx && v.cx != px) || v.cx > px
}

// scrollUp moves the view ny rows toward the bottom; the cursor keeps its
// viewport row (window_copy_scroll_up).
func (v *View) scrollUp(ny int) {
	v.oy -= min(ny, v.oy)
}

// scrollDown moves the view ny rows into the history
// (window_copy_scroll_down).
func (v *View) scrollDown(ny int) {
	h := v.hsize()
	if ny > h {
		return
	}
	v.oy += min(ny, h-v.oy)
}

// cursorUp is window_copy_cursor_up. With scrollOnly (scroll-up) it
// scrolls the view, keeping the cursor on its text unless at the edge.
func (v *View) cursorUp(scrollOnly bool) {
	v.rememberColumn()
	if scrollOnly && v.cy < v.sy-1 {
		v.updateCursor(v.cx, v.cy+1)
	}
	if scrollOnly || v.cy == 0 {
		v.cx = v.lastcx
		v.scrollDown(1)
	} else {
		v.updateCursor(v.lastcx, v.cy-1)
	}
	if px, ok := v.pastWanted(); ok {
		v.updateCursor(px, v.cy)
	}
}

// cursorDown is window_copy_cursor_down.
func (v *View) cursorDown(scrollOnly bool) {
	v.rememberColumn()
	if scrollOnly && v.cy > 0 {
		v.updateCursor(v.cx, v.cy-1)
	}
	if scrollOnly || v.cy == v.sy-1 {
		v.cx = v.lastcx
		v.scrollUp(1)
	} else {
		v.updateCursor(v.lastcx, v.cy+1)
	}
	if px, ok := v.pastWanted(); ok {
		v.updateCursor(px, v.cy)
	}
}

// acquireUp moves the cursor to absolute (px, py), scrolling up first if
// py is above the view (window_copy_acquire_cursor_up).
func (v *View) acquireUp(px, py int) {
	top := v.Top()
	cy := py - top
	if py < top {
		cy = 0
		for ny := top - py; ny > 0; ny-- {
			v.cursorUp(true)
		}
	}
	v.updateCursor(px, cy)
}

// acquireDown moves the cursor to absolute (px, py), scrolling down first
// if py is below the view (window_copy_acquire_cursor_down).
func (v *View) acquireDown(px, py int) {
	cy := py - v.Top()
	if cy < 0 {
		// A motion that went back a row above the view (next-word-end
		// stepping left off a wrapped row on a one-row view): tmux would
		// underflow here.
		v.acquireUp(px, py)
		return
	}
	yy := v.sy - 1
	for ny := cy - yy; ny > 0; ny-- {
		v.cursorDown(true)
	}
	v.updateCursor(px, min(cy, yy))
}

// MoveTo puts the cursor at p, scrolling only if its row is out of view,
// as a search does (window_copy_scroll_to).
func (v *View) MoveTo(p Pos) {
	v.scrollTo(clamp(p.X, 0, v.sx), clamp(p.Y, 0, v.rows-1))
}

// scrollTo puts the cursor at (px, py), scrolling only if py is out of
// view (window_copy_scroll_to).
func (v *View) scrollTo(px, py int) {
	v.cx = px
	h := v.hsize()
	if top := v.Top(); py >= top && py < top+v.sy {
		v.cy = py - top
		return
	}
	gap := v.sy / 4
	var offset int
	switch {
	case py < v.sy:
		offset = 0
	case py > h+v.sy-gap:
		offset = h
	default:
		offset = py + gap - v.sy
	}
	// With fewer than 4 rows gap is 0 and tmux puts the cursor one row
	// below the view; keep it on the bottom row instead.
	if py-offset > v.sy-1 {
		offset = py - (v.sy - 1)
	}
	v.cy = py - offset
	v.oy = h - offset
}

func (v *View) cursorLeft() {
	r := v.reader()
	r.left(true)
	v.acquireUp(r.cx, r.cy)
}

func (v *View) cursorRight() {
	r := v.reader()
	r.right(true, false, false)
	v.acquireDown(r.cx, r.cy)
}

func (v *View) startOfLine() {
	r := v.reader()
	r.startOfLine(true)
	v.acquireUp(r.cx, r.cy)
}

// endOfLine goes to the last character of the wrapped line.
func (v *View) endOfLine() {
	r := v.reader()
	r.endOfLine(true, false)
	v.acquireDown(v.lineLimit(r.cy), r.cy)
}

// backToIndentation follows tmux, except that a first non-blank on a
// wrapped row below the view scrolls down to it, where tmux's
// acquire_cursor_up would leave the cursor out of view.
func (v *View) backToIndentation() {
	r := v.reader()
	r.backToIndentation()
	if r.cy >= v.Top()+v.sy {
		v.acquireDown(r.cx, r.cy)
		return
	}
	v.acquireUp(r.cx, r.cy)
}

func (v *View) nextWord(seps string) {
	r := v.reader()
	r.nextWord(seps)
	v.acquireDown(r.cx, r.cy)
}

// nextWordEnd lands on the word's last character, as vi does.
func (v *View) nextWordEnd(seps string) {
	r := v.reader()
	if !r.inSet(whitespace) {
		r.right(false, false, false)
	}
	r.nextWordEnd(seps)
	r.left(true)
	v.acquireDown(r.cx, r.cy)
}

func (v *View) previousWord(seps string) {
	r := v.reader()
	r.previousWord(seps, true, false)
	v.acquireUp(r.cx, r.cy)
}

func (v *View) historyTop() {
	v.cx, v.cy, v.oy = 0, 0, v.hsize()
}

func (v *View) historyBottom() {
	v.cy = v.sy - 1
	v.cx = v.lineLimit(v.hsize() + v.cy)
	v.oy = 0
}

// pageStep is how far a page or half page moves.
func (v *View) pageStep(half bool) int {
	switch {
	case v.sy <= 2:
		return 1
	case half:
		return v.sy / 2
	default:
		return v.sy - 2
	}
}

// pageUp is window_copy_pageup1.
func (v *View) pageUp(half bool) {
	v.rememberColumn()
	v.cx = v.lastcx
	n := v.pageStep(half)
	if v.oy+n > v.hsize() {
		v.oy = v.hsize()
		v.cy = max(0, v.cy-n)
	} else {
		v.oy += n
	}
	if _, ok := v.pastWanted(); ok {
		v.endOfLine()
	}
}

// pageDown is window_copy_pagedown1. It reports whether the view is at
// the bottom.
func (v *View) pageDown(half bool) bool {
	v.rememberColumn()
	v.cx = v.lastcx
	n := v.pageStep(half)
	if v.oy < n {
		v.oy = 0
		v.cy = min(v.cy+n, v.sy-1)
	} else {
		v.oy -= n
	}
	if _, ok := v.pastWanted(); ok {
		v.endOfLine()
	}
	return v.oy == 0
}

// pageDown makes page-down and its kin: they end the mode on reaching the
// bottom with copy-mode -e, or always for the -and-cancel forms.
func pageDown(half, cancel bool) command {
	return func(v *View, n int) bool {
		return v.steps(n, func() bool { return v.pageDown(half) && (cancel || v.ExitAtBottom) })
	}
}

func (v *View) cmdScrollUp(n int) bool {
	if v.oy == v.hsize() {
		return false
	}
	return v.steps(n, func() bool { v.cursorUp(true); return false })
}

func (v *View) cmdScrollDown(n int) bool {
	if v.oy == 0 {
		return v.ExitAtBottom
	}
	v.steps(n, func() bool { v.cursorDown(true); return false })
	return v.ExitAtBottom && v.oy == 0
}

func (v *View) cmdScrollDownAndCancel(n int) bool {
	v.steps(n, func() bool { v.cursorDown(true); return false })
	return v.oy == 0
}

// scrollMiddle scrolls the cursor's row to the middle of the view, but
// only if the history allows all of it (window_copy_cmd_scroll_to).
func (v *View) scrollMiddle() {
	d := v.cy - (v.sy-1)/2
	switch {
	case d > 0 && v.oy >= d:
		v.scrollUp(d)
		v.cy -= d
	case d < 0 && v.hsize()-v.oy >= -d:
		v.scrollDown(-d)
		v.cy -= d
	}
}

func (v *View) previousParagraph() {
	y := v.Cursor().Y
	for y > 0 && v.empty(y) {
		y--
	}
	for y > 0 && !v.empty(y) {
		y--
	}
	v.scrollTo(0, y) // tmux then clamps cx to the line, but it is 0
}

func (v *View) nextParagraph() {
	y, maxy := v.Cursor().Y, v.rows-1
	for y < maxy && v.empty(y) {
		y++
	}
	for y < maxy && !v.empty(y) {
		y++
	}
	v.scrollTo(v.lineLength(y), y)
}
