// Parts of this file are derived from tmux 3.8: lineLength, lineLimit and
// inSet from grid.c, and Refresh from window-copy.c
// (window_copy_do_refresh). Their copyright and permission notices follow.
//
// From grid.c:
//
// Copyright (c) 2008 Nicholas Marriott <nicholas.marriott@gmail.com>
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

// Package copymode is the logic of tmux's copy mode (window-copy.c and
// grid-reader.c) over a frozen grid: cursor motion and scrolling, run by
// tmux's copy-mode command names. It knows nothing of terminals or keys;
// the client adapts a cloned terminal to Grid and binds keys to commands.
//
// Coordinates follow tmux. The grid has Rows rows: the history, then the
// last screenful (the viewport's height). A Pos is an absolute row (0 is
// the oldest row kept) and a cell column. The view is scrolled oy rows up
// from the bottom; the cursor is at viewport row cy, column cx. Column cx
// may equal the line's length (one past its last character), as in tmux.
package copymode

import (
	"errors"
	"strings"
	"unicode"
)

// Cell is one cell of a grid row. A wide character's cell has Width 2 and
// is followed by a padding cell with Width 0. Text "" is a blank cell.
// Spacer marks the blank cell that ends a wrapped row when a wide
// character didn't fit there (libghostty's spacer head): it isn't text,
// so a copy leaves it out, and the line goes on into the next row without
// a newline, where tmux copies a space and a newline (see copyLine).
type Cell struct {
	Text   string
	Width  uint8
	Spacer bool
}

// Line is one grid row. Cells may be fewer than the grid's columns; the
// rest are blank. Wrapped means the row continues on the next one.
type Line struct {
	Cells   []Cell
	Wrapped bool
}

// RowTexter is an optional Grid capability for the commands that read
// many rows (the paragraph motions and search): a row's text and wrap flag
// without reading its cells. A Grid over a large history should have it.
type RowTexter interface {
	// RowText returns row y's characters as text: each cell's text, a
	// blank cell before the last character as a space, and padding cells
	// (the right half of a wide character) as nothing, with trailing
	// blanks trimmed. It is empty exactly when Line(y) has no characters.
	// ok false means the text isn't known; the caller then reads Line(y).
	// A row past the grid is empty.
	RowText(y int) (text []byte, ok bool)
	// RowWrapped is Line(y).Wrapped.
	RowWrapped(y int) bool
	// RowTail is how many blank cells end row y: the blanks RowText
	// trims. It is asked only of rows that wrap, whose text must be
	// complete.
	RowTail(y int) int
}

// ASCIIRower is an optional Grid capability for copying many rows: row
// y's cells as bytes when each is one printable ASCII character or blank,
// trailing blanks trimmed. ok false means the caller reads Line(y). A Grid
// over a large history should have it.
type ASCIIRower interface {
	ASCIIRow(y int) (text []byte, ok bool)
}

// Grid is the text copy mode moves over. Lines must not change while a
// View uses them; after a change (a resize), call View.Resize.
type Grid interface {
	Size() (cols, rows int)
	Line(y int) Line
}

// Pos is an absolute grid position.
type Pos struct{ Y, X int }

// Saved is a View's state, for Restore.
type Saved struct{ v View }

// Save returns the view's state: the cursor, the scroll position, the
// selection, and the rest a command can change.
func (v *View) Save() Saved {
	s := Saved{*v}
	s.v.copied = copyResult{}
	return s
}

// Restore puts back a state Save returned, on the same grid: as before a
// copy command whose copy then couldn't be made. It is valid only if
// there has been no Resize or Refresh since the Save.
func (v *View) Restore(s Saved) {
	g := v.g
	*v = s.v
	v.g = g
}

// Result is what a command did beyond moving.
type Result struct {
	Exit bool // the mode should end
	// Copied means a copy command ran. Text is what it copied, nil for
	// nothing. AtCursor means there was no selection: tmux then copies
	// the search match under the cursor (Search.MatchAtCursor).
	Copied   bool
	Text     []byte
	AtCursor bool
}

// ErrUnknownCommand is returned by Do for a name it doesn't implement.
var ErrUnknownCommand = errors.New("unknown command")

// DefaultSeparators is tmux's default word-separators option.
const DefaultSeparators = "!\"#$%&'()*+,-./:;<=>?@[\\]^`{|}~"

// whitespace is tmux's WHITESPACE. tmux keeps a tab as a tab cell that
// counts as whitespace across its width; libghostty stores the columns a
// tab skips as blank cells, so they count as spaces here, and positions
// and paragraph motion on tab-indented lines can differ from tmux.
const whitespace = " "

// View is copy mode's cursor and scroll position over a Grid.
type View struct {
	g      Grid
	sx     int // grid columns
	sy     int // viewport rows
	rows   int // grid rows, at least sy
	cx, cy int
	oy     int // rows scrolled up from the bottom

	// lastcx and lastsx are tmux's wanted column: the column vertical
	// motion returns to, and the length of the line it was taken on.
	lastcx, lastsx int

	// ExitAtBottom ends the mode when scrolling down reaches the bottom
	// (copy-mode -e).
	ExitAtBottom bool
	// HidePosition hides the position indicator (copy-mode -H,
	// toggle-position).
	HidePosition bool
	// Separators are the word separators for the word motions.
	Separators string
	// Dragging is tmux's mouse_drag_flag: a mouse drag is selecting
	// (StartDrag until EndDrag). The scroll commands then move the
	// cursor, and the selection with it, instead of freezing it.
	Dragging bool

	// sel is the selection, and rect tmux's rectflag, which outlasts a
	// selection until the mode ends.
	sel  selection
	rect bool
	// copied is what the running command copied, for Do.
	copied copyResult
}

// New returns a view of g, sy rows high, scrolled to the bottom with the
// cursor at viewport position (cx, cy), as tmux enters copy mode at the
// program's cursor.
func New(g Grid, sy, cx, cy int) *View {
	v := &View{Separators: DefaultSeparators}
	v.setGrid(g, sy)
	v.cx, v.cy = clamp(cx, 0, v.sx), clamp(cy, 0, v.sy-1)
	return v
}

func (v *View) setGrid(g Grid, sy int) {
	v.g = g
	v.sx, v.rows = g.Size()
	v.sy = max(1, sy)
	v.rows = max(v.rows, v.sy)
	v.sx = max(1, v.sx)
	// A wanted column past a narrower grid would put the cursor off it
	// where nothing moves it back (a rectangle selection keeps its
	// column through page motions).
	v.lastcx = min(v.lastcx, v.sx)
}

func (v *View) hsize() int { return v.rows - v.sy }

// Cursor returns the cursor's absolute position.
func (v *View) Cursor() Pos { return Pos{Y: v.hsize() - v.oy + v.cy, X: v.cx} }

// Top returns the absolute row at the top of the viewport.
func (v *View) Top() int { return v.hsize() - v.oy }

// Position returns what tmux's indicator shows: the rows scrolled up from
// the bottom, and the history size.
func (v *View) Position() (oy, hsize int) { return v.oy, v.hsize() }

// Resize moves the view onto g, now sy rows high, after the grid
// reflowed. cur and top are where the cursor and the view's top row went;
// the caller tracks them through the reflow. Both are kept, clamped to the
// grid, with the top moved as little as needed to keep the cursor in view.
//
// tmux (window_copy_resize) instead jumps the view to the cursor, and
// clears the selection. In trex a resize usually comes from another
// client, at any moment, not from the user, so the view stays where it
// was, and so does the selection: its positions are clamped to the grid
// here, and a caller that tracks them through the reflow puts them back
// with SetSelectionPoints. A rectangle selection is the exception: when
// the width changes, the reflow moves its rows, so its columns no longer
// say what was picked, and it is cleared, as tmux clears every
// selection. A change of height alone keeps it.
func (v *View) Resize(g Grid, sy int, cur Pos, top int) {
	oldSx := v.sx
	v.setGrid(g, sy)
	if v.rect && v.sx != oldSx {
		v.sel = selection{}
	}
	h := v.hsize()
	cur.Y = clamp(cur.Y, 0, v.rows-1)
	top = clamp(top, 0, h)
	if cur.Y < top {
		top = cur.Y
	} else if cur.Y >= top+v.sy {
		top = cur.Y - v.sy + 1
	}
	v.oy = h - top
	v.cy = cur.Y - top
	v.cx = clamp(cur.X, 0, v.sx)
	v.clampSelection()
}

// Refresh moves the view onto a fresh copy of the pane (tmux's
// refresh-now). At the bottom row of an unscrolled view it follows the
// new bottom; otherwise it keeps the same row at the top of the view. As
// in tmux (window_copy_size_changed), the selection is cleared.
func (v *View) Refresh(g Grid, sy int) {
	follow := v.oy == 0 && v.cy == v.sy-1
	top := v.Top()
	v.setGrid(g, sy)
	h := v.hsize()
	switch {
	case follow:
		v.cy = v.sy - 1
		v.cx = v.lineLimit(h + v.cy)
		v.oy = 0
	case top <= h:
		v.oy = h - top
	default:
		v.cy, v.oy = 0, h
	}
	v.cy = clamp(v.cy, 0, v.sy-1)
	v.cx = clamp(v.cx, 0, v.sx)
	v.clearSelection()
}

// A command runs with tmux's repeat count (wme->prefix, at least 1) and
// reports whether the mode should exit. Those tmux doesn't repeat ignore
// the count.
type command func(v *View, n int) bool

var commands = map[string]command{
	"cursor-left":              repeat((*View).cursorLeft),
	"cursor-right":             repeat((*View).cursorRight),
	"cursor-up":                repeat(func(v *View) { v.cursorUp(false) }),
	"cursor-down":              repeat(func(v *View) { v.cursorDown(false) }),
	"start-of-line":            once((*View).startOfLine),
	"end-of-line":              once((*View).endOfLine),
	"back-to-indentation":      once((*View).backToIndentation),
	"next-word":                repeat(func(v *View) { v.nextWord(v.Separators) }),
	"previous-word":            repeat(func(v *View) { v.previousWord(v.Separators) }),
	"next-word-end":            repeat(func(v *View) { v.nextWordEnd(v.Separators) }),
	"next-space":               repeat(func(v *View) { v.nextWord("") }),
	"previous-space":           repeat(func(v *View) { v.previousWord("") }),
	"next-space-end":           repeat(func(v *View) { v.nextWordEnd("") }),
	"top-line":                 once(func(v *View) { v.toLine(0) }),
	"middle-line":              once(func(v *View) { v.toLine((v.sy - 1) / 2) }),
	"bottom-line":              once(func(v *View) { v.toLine(v.sy - 1) }),
	"history-top":              once((*View).historyTop),
	"history-bottom":           once((*View).historyBottom),
	"page-up":                  repeat(func(v *View) { v.pageUp(false) }),
	"halfpage-up":              repeat(func(v *View) { v.pageUp(true) }),
	"page-down":                pageDown(false, false),
	"halfpage-down":            pageDown(true, false),
	"page-down-and-cancel":     pageDown(false, true),
	"halfpage-down-and-cancel": pageDown(true, true),
	"scroll-up":                (*View).cmdScrollUp,
	"scroll-down":              (*View).cmdScrollDown,
	"scroll-down-and-cancel":   (*View).cmdScrollDownAndCancel,
	"scroll-middle":            once((*View).scrollMiddle),
	"previous-paragraph":       repeat((*View).previousParagraph),
	"next-paragraph":           repeat((*View).nextParagraph),
	"toggle-position":          once(func(v *View) { v.HidePosition = !v.HidePosition }),
	"cancel":                   func(*View, int) bool { return true },

	// The selection (selection.go).
	"begin-selection":  once((*View).beginSelection),
	"select-line":      (*View).selectLine,
	"clear-selection":  once((*View).clearSelection),
	"other-end":        (*View).otherEndCommand,
	"rectangle-on":     once(func(v *View) { v.setRectangle(true) }),
	"rectangle-off":    once(func(v *View) { v.setRectangle(false) }),
	"rectangle-toggle": once(func(v *View) { v.setRectangle(!v.rect) }),

	// The copies. Without a command to pipe to (the caller drops it),
	// the copy-pipe forms are the copy-selection ones, as in tmux; and
	// with no paste buffers to append to, so are append-selection's.
	"copy-selection-no-clear":          copyCommand(true, false),
	"copy-selection":                   copyCommand(false, false),
	"copy-selection-and-cancel":        copyCommand(false, true),
	"copy-pipe-no-clear":               copyCommand(true, false),
	"copy-pipe":                        copyCommand(false, false),
	"copy-pipe-and-cancel":             copyCommand(false, true),
	"append-selection":                 copyCommand(false, false),
	"append-selection-and-cancel":      copyCommand(false, true),
	"copy-line":                        copyLineCommand(true, false),
	"copy-line-and-cancel":             copyLineCommand(true, true),
	"copy-pipe-line":                   copyLineCommand(true, false),
	"copy-pipe-line-and-cancel":        copyLineCommand(true, true),
	"copy-end-of-line":                 copyLineCommand(false, false),
	"copy-end-of-line-and-cancel":      copyLineCommand(false, true),
	"copy-pipe-end-of-line":            copyLineCommand(false, false),
	"copy-pipe-end-of-line-and-cancel": copyLineCommand(false, true),
}

// CopyCommand reports whether cmd is one of the copy commands, which take
// tmux's -C and -P flags and a buffer name prefix, and whether it is a
// copy-pipe one, whose first argument is a command to pipe to.
func CopyCommand(cmd string) (isCopy, pipe bool) {
	pipe, isCopy = copyCommands[cmd]
	return isCopy, pipe
}

// copyCommands are the copy commands; true for those that take a command
// to pipe to as their first argument.
var copyCommands = map[string]bool{}

func init() {
	for name := range commands {
		switch {
		case strings.HasPrefix(name, "copy-pipe"):
			copyCommands[name] = true
		case strings.HasPrefix(name, "copy-"), strings.HasPrefix(name, "append-"):
			copyCommands[name] = false
		}
	}
}

// repeat makes a command that runs fn n times, or until it stops moving.
func repeat(fn func(*View)) command {
	return func(v *View, n int) bool {
		return v.steps(n, func() bool { fn(v); return false })
	}
}

// state is everything a command's step depends on besides the grid.
type state struct{ cx, cy, oy, lastcx, lastsx int }

func (v *View) state() state { return state{v.cx, v.cy, v.oy, v.lastcx, v.lastsx} }

// steps runs step up to n times, stopping when it reports an exit or when a
// step changes nothing: a step depends only on the state and the grid, so
// the rest would change nothing either. That keeps a huge count (-N) to
// the grid's extent. The cap on top bounds any cycle: it is the number of
// cursor positions, rows times columns, with +2 for the column one past
// the last (cx may equal sx) and a spare, and +1 row for the same reason.
func (v *View) steps(n int, step func() bool) bool {
	n = min(n, (v.rows+1)*(v.sx+2))
	for range n {
		before := v.state()
		if step() {
			return true
		}
		if v.state() == before {
			break
		}
	}
	return false
}

// once makes a command that runs fn once, whatever the count.
func once(fn func(*View)) command {
	return func(v *View, _ int) bool { fn(v); return false }
}

// Commands returns the names Do implements.
func Commands() []string {
	names := make([]string, 0, len(commands))
	for n := range commands {
		names = append(names, n)
	}
	return names
}

// Do runs the copy-mode command name with a repeat count (below 1 is 1),
// as tmux's send-keys -X -N does. Result.Exit means the mode should end.
func (v *View) Do(name string, n int) (Result, error) {
	c, ok := commands[name]
	if !ok {
		return Result{}, ErrUnknownCommand
	}
	v.copied = copyResult{}
	exit := c(v, max(n, 1))
	r := Result{Exit: exit, Copied: v.copied.done, Text: v.copied.text, AtCursor: v.copied.atCursor}
	v.copied = copyResult{}
	return r, nil
}

// Grid access, as tmux's grid_get_cell and grid_line_length see it.

func (v *View) line(y int) Line {
	if y < 0 || y >= v.rows {
		return Line{}
	}
	return v.g.Line(y)
}

func (v *View) cell(x, y int) Cell {
	l := v.line(y)
	if x < 0 || x >= len(l.Cells) || x >= v.sx {
		return Cell{Text: " ", Width: 1}
	}
	return l.Cells[x]
}

func isPadding(c Cell) bool { return c.Width == 0 }
func isBlank(c Cell) bool   { return !isPadding(c) && (c.Text == "" || c.Text == " ") }

// lineLength is the row's length without trailing blanks.
func (v *View) lineLength(y int) int {
	l := v.line(y)
	px := min(len(l.Cells), v.sx)
	for px > 0 && isBlank(l.Cells[px-1]) {
		px--
	}
	return px
}

// empty reports whether row y has no characters, through the Grid's
// RowTexter if it has one.
func (v *View) empty(y int) bool {
	if y < 0 || y >= v.rows {
		return true
	}
	if rt, ok := v.g.(RowTexter); ok {
		if text, ok := rt.RowText(y); ok {
			return len(text) == 0
		}
	}
	return v.lineLength(y) == 0
}

func (v *View) wrapped(y int) bool { return y >= 0 && y < v.rows && wrapped(v.g, y) }

// wrapped reports whether row y of g continues on the next row, through
// g's RowTexter if it has one.
func wrapped(g Grid, y int) bool {
	if rt, ok := g.(RowTexter); ok {
		return rt.RowWrapped(y)
	}
	return g.Line(y).Wrapped
}

// lineLimit is the column of the row's last character, 0 if it is empty
// (tmux's grid_line_limit): where vi mode's cursor stops.
func (v *View) lineLimit(y int) int {
	px := v.lineLength(y)
	if px == 0 {
		return 0
	}
	px--
	for px > 0 && isPadding(v.cell(px, y)) {
		px--
	}
	return px
}

// inSet is tmux's grid_in_set: nonzero if the cell at (x, y) is one of the
// characters in set. When set has a space, any whitespace matches, and
// the result is the cells left of that character (so a caller can step
// over a wide space); a blank cell is a space. Padding matches only as
// part of a wide whitespace character.
func (v *View) inSet(x, y int, set string) int {
	hasSpace := strings.ContainsRune(set, ' ')
	c := v.cell(x, y)
	if isPadding(c) {
		if !hasSpace {
			return 0
		}
		px := x
		var head Cell
		for {
			px--
			head = v.cell(px, y)
			if px <= 0 || !isPadding(head) {
				break
			}
		}
		if isSpace(head) {
			return max(0, int(head.Width)-(x-px))
		}
		return 0
	}
	if hasSpace && isSpace(c) {
		return max(1, int(c.Width))
	}
	r := []rune(c.Text)
	if len(r) == 1 && strings.ContainsRune(set, r[0]) {
		return 1
	}
	return 0
}

// isSpace reports whether c is a blank or whitespace character.
func isSpace(c Cell) bool {
	if c.Text == "" {
		return true
	}
	r := []rune(c.Text)
	return len(r) == 1 && unicode.IsSpace(r[0])
}

func clamp(n, lo, hi int) int {
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}
