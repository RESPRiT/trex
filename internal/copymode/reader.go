// This file is derived from tmux 3.8's grid-reader.c (the grid reader motions),
// whose copyright and permission notice follow.
//
// Copyright (c) 2020 Anindya Mukherjee <anindya49@hotmail.com>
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

// reader is tmux's grid_reader: a position in the grid that the word and
// line motions move without regard to the viewport.
type reader struct {
	v      *View
	cx, cy int
}

func (r *reader) maxY() int { return r.v.rows - 1 }

func (r *reader) lineLength() int { return r.v.lineLength(r.cy) }

func (r *reader) inSet(set string) bool { return r.v.inSet(r.cx, r.cy, set) > 0 }

// offPadding steps left off the padding of a wide character.
func (r *reader) offPadding() {
	for r.cx > 0 && isPadding(r.v.cell(r.cx, r.cy)) {
		r.cx--
	}
}

func (r *reader) up() {
	if r.cy > 0 {
		r.cy--
	}
	r.offPadding()
}

func (r *reader) down() {
	if r.cy < r.maxY() {
		r.cy++
	}
	r.offPadding()
}

// startOfLine moves to column 0, with wrap to the start of the wrapped
// line this row belongs to.
func (r *reader) startOfLine(wrap bool) {
	if wrap {
		for r.cy > 0 && r.v.wrapped(r.cy-1) {
			r.cy--
		}
	}
	r.cx = 0
}

// endOfLine moves past the row's last character, with wrap to the end of
// the wrapped line, and with all to the last column.
func (r *reader) endOfLine(wrap, all bool) {
	if wrap {
		for r.cy < r.maxY() && r.v.wrapped(r.cy) {
			r.cy++
		}
	}
	if all {
		r.cx = r.v.sx
	} else {
		r.cx = r.lineLength()
	}
}

func (r *reader) left(wrap bool) {
	r.offPadding()
	if r.cx == 0 && r.cy > 0 && (wrap || r.v.wrapped(r.cy-1)) {
		r.up()
		r.endOfLine(false, false)
	} else if r.cx > 0 {
		r.cx--
	}
}

// right moves right, up to the last character (vi) or, with onemore, one
// past it, or with all to the last column.
func (r *reader) right(wrap, all, onemore bool) {
	var px int
	switch {
	case all:
		px = r.v.sx
	case onemore:
		px = r.lineLength()
	default:
		px = r.v.lineLimit(r.cy)
	}
	if wrap && r.cx >= px && r.cy < r.maxY() {
		r.startOfLine(false)
		r.down()
	} else if r.cx < px {
		r.cx++
		for r.cx < px && isPadding(r.v.cell(r.cx, r.cy)) {
			r.cx++
		}
	}
}

// lineEnd is the last column a word motion visits on the current row: the
// last column of a wrapped row, so words aren't broken, else the length.
func (r *reader) lineEnd() int {
	if r.v.wrapped(r.cy) {
		return r.v.sx - 1
	}
	return r.lineLength()
}

// handleWrap moves to the start of the next row once past xx, updating
// xx for it. It reports false at the end of the grid.
func (r *reader) handleWrap(xx *int) bool {
	for r.cx > *xx {
		if r.cy == r.maxY() {
			return false
		}
		r.startOfLine(false)
		r.down()
		*xx = r.lineEnd()
	}
	return true
}

// nextWord moves to the start of the next word: past the rest of this
// word (or run of separators), then past whitespace.
func (r *reader) nextWord(seps string) {
	xx := r.lineEnd()
	if !r.handleWrap(&xx) {
		return
	}
	if !r.inSet(whitespace) {
		if r.inSet(seps) {
			for {
				r.cx++
				if !(r.handleWrap(&xx) && r.inSet(seps) && !r.inSet(whitespace)) {
					break
				}
			}
		} else {
			for {
				r.cx++
				if !(r.handleWrap(&xx) && !(r.inSet(seps) || r.inSet(whitespace))) {
					break
				}
			}
		}
	}
	for r.handleWrap(&xx) {
		w := r.v.inSet(r.cx, r.cy, whitespace)
		if w == 0 {
			break
		}
		r.cx += w
	}
}

// nextWordEnd moves past the end of the next word.
func (r *reader) nextWordEnd(seps string) {
	xx := r.lineEnd()
	for r.handleWrap(&xx) {
		switch {
		case r.inSet(whitespace):
			r.cx++
		case r.inSet(seps):
			for {
				r.cx++
				if !(r.handleWrap(&xx) && r.inSet(seps) && !r.inSet(whitespace)) {
					break
				}
			}
			return
		default:
			for {
				r.cx++
				if !(r.handleWrap(&xx) && !(r.inSet(whitespace) || r.inSet(seps))) {
					break
				}
			}
			return
		}
	}
}

// previousWord moves to the start of this word, or of the previous one if
// already at a start (or, with already, always back at least one word
// character first).
func (r *reader) previousWord(seps string, already, stopAtEOL bool) {
	var wordIsLetters bool
	if already || r.inSet(whitespace) {
		for {
			if r.cx > 0 {
				r.cx--
				if !r.inSet(whitespace) {
					wordIsLetters = !r.inSet(seps)
					break
				}
			} else {
				if r.cy == 0 {
					return
				}
				r.up()
				r.endOfLine(false, false)
				if stopAtEOL && r.cx > 0 {
					oldx := r.cx
					r.cx--
					atEOL := r.inSet(whitespace)
					r.cx = oldx
					if atEOL {
						wordIsLetters = false
						break
					}
				}
			}
		}
	} else {
		wordIsLetters = !r.inSet(seps)
	}

	for {
		oldx, oldy := r.cx, r.cy
		if r.cx == 0 {
			if r.cy == 0 || !r.v.wrapped(r.cy-1) {
				break
			}
			r.up()
			r.endOfLine(false, true)
		}
		if r.cx > 0 {
			r.cx--
		}
		if r.inSet(whitespace) || wordIsLetters == r.inSet(seps) {
			r.cx, r.cy = oldx, oldy
			break
		}
	}
}

// backToIndentation moves to the first non-blank character of the wrapped
// line, or stays put if it is all blank.
func (r *reader) backToIndentation() {
	oldx, oldy := r.cx, r.cy
	r.startOfLine(true)
	for py := r.cy; py <= r.maxY(); py++ {
		xx := r.v.lineLength(py)
		for px := 0; px < xx; px++ {
			if c := r.v.cell(px, py); !isBlank(c) && !isPadding(c) {
				r.cx, r.cy = px, py
				return
			}
		}
		if !r.v.wrapped(py) {
			break
		}
	}
	r.cx, r.cy = oldx, oldy
}
