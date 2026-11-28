// This file is derived from tmux 3.8's window-copy.c (copy mode's search:
// window_copy_search, window_copy_search_jump, window_copy_search_lr,
// window_copy_search_rl and their regex forms, window_copy_last_regex,
// window_copy_search_back_overlap, window_copy_search_marks and its
// helpers, window_copy_move_left and window_copy_move_right, and
// window_copy_match_at_cursor), whose copyright and permission notice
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

import (
	"bytes"
	"context"
	"errors"
	"math"
	"regexp"
	"regexp/syntax"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/clipperhouse/displaywidth"
)

// Search follows tmux's copy mode with mode-keys vi and wrap-search on,
// with two differences of engine: patterns are Go regular expressions (RE2,
// matched leftmost-longest as POSIX does) rather than POSIX extended ones,
// and the text is libghostty's, which keeps a tab as the blank cells it
// skipped, so a tab reads as spaces.

// maxLine is how many cells of wrapped rows a regex search joins
// (WINDOW_COPY_SEARCH_MAX_LINE).
const maxLine = 2000

// SearchBudget bounds one search's work on the loop; past it the search
// stops with ErrSearchTimeout (tmux allows 10 seconds).
var SearchBudget = time.Second

// clock is the time source for the search budgets, a seam for tests.
var clock = time.Now

// checkEvery is how many rows a search scans between looks at the clock.
const checkEvery = 256

// ErrSearchTimeout is returned when a search runs out of SearchBudget.
var ErrSearchTimeout = errors.New("search timed out")

// workBytes counts the bytes matched against, and rowMapsBuilt the rows
// whose cells were mapped, for tests that bound the work a search does.
var (
	workBytes    atomic.Int64
	rowMapsBuilt int
)

// maxRowMaps bounds the row maps kept: they are only needed near matches
// and the view.
const maxRowMaps = 256

// Text is a grid's characters as one byte string to search, as tmux's
// window_copy_stringify reads them: each row is its cells' text, a row
// that ends a line padded with spaces to the grid's width (tmux reads the
// cells past a line's end as spaces) and followed by a newline, and a row
// that wraps (it is full) running straight on into the next. A Text never
// changes, so any goroutine may read it.
type Text struct {
	sx    int
	first int    // the grid row of the first row held
	off   []int  // off[i] is where row first+i starts; off[n] is len(buf)
	wrap  []bool // row first+i continues on the next row
	buf   []byte

	foldOnce sync.Once
	fold     []byte // buf with ASCII letters lowercased
}

// NewText reads rows from up to to (exclusive) of g into a Text: the
// rows a search of them needs. If to ends inside a wrapped line, the Text
// runs on through it, but no more than maxLine cells (a regex search joins
// no more, and a search of the view needs no more). It reads row text
// through g's RowTexter if it has one. The last row of g never wraps.
func NewText(g Grid, from, to int) *Text {
	t, _ := NewTextUntil(g, from, to, time.Time{})
	return t
}

// NewTextUntil is NewText that gives up with ErrSearchTimeout once past
// deadline (the zero time is none), as reading rows cell by cell can take
// seconds.
func NewTextUntil(g Grid, from, to int, deadline time.Time) (*Text, error) {
	sx, rows := g.Size()
	sx = max(sx, 1)
	from, to = clamp(from, 0, rows), clamp(to, 0, rows)
	for n := 0; to > 0 && to < rows && wrapped(g, to-1) && n < maxLine; n += sx {
		to++
	}
	t := &Text{sx: sx, first: from}
	n := max(0, to-from)
	t.off = make([]int, 0, n+1)
	t.wrap = make([]bool, 0, n)
	t.buf = make([]byte, 0, n*(sx+1))
	rt, _ := g.(RowTexter)
	for y := from; y < to; y++ {
		if !deadline.IsZero() && (y-from)%checkEvery == checkEvery-1 && clock().After(deadline) {
			return nil, ErrSearchTimeout
		}
		w := y+1 < rows && wrapped(g, y)
		t.off = append(t.off, len(t.buf))
		t.buf = appendRow(t.buf, g, rt, y, sx, w)
		t.wrap = append(t.wrap, w)
		if !w {
			t.buf = append(t.buf, '\n')
		}
	}
	t.off = append(t.off, len(t.buf))
	return t, nil
}

// appendRow appends row y's text. A row that ends a line is padded to sx
// cells; a row that wraps is full, so it gets its own trailing blank
// cells, exactly, and no padding.
func appendRow(buf []byte, g Grid, rt RowTexter, y, sx int, wraps bool) []byte {
	if rt != nil {
		if text, ok := rt.RowText(y); ok {
			buf = append(buf, text...)
			if wraps {
				for range rt.RowTail(y) {
					buf = append(buf, ' ')
				}
				return buf
			}
			w := len(text)
			if !isASCII(text) {
				// An estimate: libghostty's own widths would mean
				// reading the row's cells. A wrong one only moves
				// where the padding of a row that ends a line ends, so
				// it can only affect a match that runs to the end of
				// that row; where a match starts is found by walking
				// the row's cells (rowMap).
				w = displaywidth.Bytes(text)
			}
			for ; w < sx; w++ {
				buf = append(buf, ' ')
			}
			return buf
		}
	}
	l := g.Line(y)
	for x := range sx {
		c := cellOf(l, x)
		switch {
		case c.Width == 0:
		case c.Text == "":
			buf = append(buf, ' ')
		default:
			buf = append(buf, c.Text...)
		}
	}
	return buf
}

func cellOf(l Line, x int) Cell {
	if x < len(l.Cells) {
		return l.Cells[x]
	}
	return Cell{Width: 1}
}

func isASCII(b []byte) bool {
	for _, c := range b {
		if c >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// rows is how many rows t holds.
func (t *Text) rows() int { return len(t.wrap) }

// has reports whether t holds grid row y.
func (t *Text) has(y int) bool { return y >= t.first && y < t.first+t.rows() }

// rowEnd is where row i's text ends: before its newline, if it has one.
func (t *Text) rowEnd(i int) int {
	if t.wrap[i] {
		return t.off[i+1]
	}
	return t.off[i+1] - 1
}

// reach is how far a search from byte b of row i may look: on to the end
// of its line, but no further than byte want, and no more than cells
// cells past b. It walks only the rows it reaches.
func (t *Text) reach(i, b, want, cells int) int {
	r, n := i, t.sx-min(b-t.off[i], t.sx)
	for t.wrap[r] && r+1 < t.rows() && t.rowEnd(r) < want && n < cells {
		r++
		n += t.sx
	}
	return min(t.rowEnd(r), want)
}

// window is how far a search from byte b of row i looks, so that each
// row costs a bounded amount: a regex no more than maxLine cells on, as
// tmux joins no more of a wrapped line; a literal no further than a match
// starting on row i can reach.
func (q *Query) window(t *Text, i, b int) int {
	if q.Regex {
		return t.reach(i, b, math.MaxInt, maxLine)
	}
	return t.reach(i, b, t.rowEnd(i)+len(q.needle)-1, math.MaxInt)
}

// folded returns the text with ASCII letters lowercased, made once. Only
// ASCII is folded so offsets stay the same.
func (t *Text) folded() []byte {
	t.foldOnce.Do(func() {
		t.fold = make([]byte, len(t.buf))
		for i, c := range t.buf {
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			t.fold[i] = c
		}
	})
	return t.fold
}

// Size is how many bytes t holds, with its folded copy if made.
func (t *Text) Size() int { return len(t.buf) + len(t.fold) }

// Query is a compiled search.
type Query struct {
	Pattern string
	// Regex reports whether the pattern is matched as a regular
	// expression: asked for, and with one of tmux's special characters.
	Regex bool
	// Fold is tmux's smart case: no ASCII capital, so case is ignored.
	// A literal is matched against the text with ASCII folded, which is
	// what tmux's per-character tolower does; a regex is compiled to
	// ignore case ((?i)), so it is right for any pattern ([[:upper:]],
	// \x41) at some cost in speed.
	Fold bool

	needle []byte
	re     *regexp.Regexp // at the start of a line
	reMid  *regexp.Regexp // from inside one (REG_NOTBOL): ^ never matches
}

// Compile compiles a search for pattern. As tmux, a pattern without any
// of ^$*+()?[].\ is matched literally even when regex is asked for, and
// one without capitals ignores case.
func Compile(pattern string, regex bool) (*Query, error) {
	q := &Query{Pattern: pattern, Fold: isLower(pattern)}
	q.Regex = regex && strings.ContainsAny(pattern, `^$*+()?[].\`)
	if !q.Regex {
		q.needle = []byte(pattern)
		return q, nil
	}
	expr := pattern
	if q.Fold {
		expr = "(?i)" + expr
	}
	var err error
	if q.re, err = regexp.Compile(expr); err != nil {
		return nil, err
	}
	if q.reMid, err = notBOL(expr); err != nil {
		return nil, err
	}
	q.re.Longest()
	q.reMid.Longest()
	return q, nil
}

// isLower is tmux's window_copy_is_lowercase.
func isLower(s string) bool {
	for i := range len(s) {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return false
		}
	}
	return true
}

// notBOL compiles expr so that it never matches at the start of the
// text, as regexec with REG_NOTBOL.
func notBOL(expr string) (*regexp.Regexp, error) {
	re, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		return nil, err
	}
	var walk func(r *syntax.Regexp)
	walk = func(r *syntax.Regexp) {
		if r.Op == syntax.OpBeginText || r.Op == syntax.OpBeginLine {
			r.Op = syntax.OpNoMatch
		}
		for _, s := range r.Sub {
			walk(s)
		}
	}
	walk(re)
	return regexp.Compile(re.String())
}

func (q *Query) hay(t *Text) []byte {
	if q.Fold && !q.Regex {
		return t.folded()
	}
	return t.buf
}

// first returns the first match that starts on row i at or after byte b
// (window_copy_search_lr and window_copy_search_lr_regex), looking no
// further than window allows. An empty match is no match, as in tmux.
func (q *Query) first(t *Text, i, b int) (s, e int, ok bool) {
	if b >= t.rowEnd(i) {
		return 0, 0, false
	}
	h := q.hay(t)[b:max(b, q.window(t, i, b))]
	if q.Regex {
		workBytes.Add(int64(len(h)))
		re := q.re
		if b != t.off[i] {
			re = q.reMid
		}
		loc := re.FindIndex(h)
		if loc == nil || loc[0] == loc[1] {
			return 0, 0, false
		}
		s, e = b+loc[0], b+loc[1]
	} else {
		if len(q.needle) == 0 || bytes.IndexByte(q.needle, '\n') >= 0 {
			return 0, 0, false
		}
		k := bytes.Index(h, q.needle)
		if k < 0 {
			workBytes.Add(int64(len(h)))
			return 0, 0, false
		}
		workBytes.Add(int64(k + len(q.needle)))
		s, e = b+k, b+k+len(q.needle)
	}
	if s >= t.rowEnd(i) {
		return 0, 0, false // it starts on a later row
	}
	return s, e, true
}

// last returns the last match that starts on row i before byte limit
// (window_copy_search_rl, and window_copy_search_rl_regex with
// window_copy_last_regex: regex matches are taken left to right without
// overlapping, and one that runs past limit is taken at once).
func (q *Query) last(t *Text, i, limit int) (s, e int, ok bool) {
	start := t.off[i]
	if q.Regex {
		h := q.hay(t)[start:q.window(t, i, start)]
		workBytes.Add(int64(len(h)))
		for px := 0; px <= len(h); {
			loc := q.re.FindIndex(h[px:])
			if loc == nil || loc[0] == loc[1] {
				break
			}
			ms, me := start+px+loc[0], start+px+loc[1]
			if ms >= limit {
				break
			}
			s, e, ok = ms, me, true
			if me >= limit {
				break
			}
			px += loc[1]
		}
		return s, e, ok
	}
	if len(q.needle) == 0 || bytes.IndexByte(q.needle, '\n') >= 0 {
		return 0, 0, false
	}
	end := t.reach(i, start, limit-1+len(q.needle), math.MaxInt)
	if end-start < len(q.needle) {
		return 0, 0, false
	}
	workBytes.Add(int64(end - start))
	k := bytes.LastIndex(q.hay(t)[start:end], q.needle)
	if k < 0 {
		return 0, 0, false
	}
	return start + k, start + k + len(q.needle), true
}

// Count counts the matches in t as tmux's window_copy_search_marks does
// over the whole history, left to right without overlapping on each row.
// If counting takes longer than budget it stops and, as tmux, reports a
// partial count rounded down to 1000, 100 or 10, or -1 for no count at
// all. It returns -1 if ctx is done first. It only reads t, so it may run
// on any goroutine.
func (q *Query) Count(ctx context.Context, t *Text, budget time.Duration) (n int, partial bool) {
	start := clock()
	for i := range t.rows() {
		for b := t.off[i]; ; {
			s, e, ok := q.first(t, i, b)
			if !ok {
				break
			}
			n++
			b = max(e, s+1)
		}
		if i%checkEvery != checkEvery-1 {
			continue
		}
		if ctx.Err() != nil {
			return -1, false
		}
		if clock().Sub(start) > budget {
			switch {
			case n > 1000:
				return 1000, true
			case n > 100:
				return 100, true
			case n > 10:
				return 10, true
			}
			return -1, true
		}
	}
	return n, false
}

// Search is copy mode's search state, as tmux keeps it in
// window_copy_mode_data. Its zero value has searched for nothing.
//
// Its caches (the marks for the view, the rows' cell maps) are keyed on
// the identity of the Text they were made from, so any change to the grid
// must come with a new Text.
type Search struct {
	// Query is the last search, nil if none.
	Query *Query
	// Forward is the last search's direction (searchtype).
	Forward bool
	// Marking means matches are highlighted (tmux's searchmark is set).
	Marking bool
	// TimedOut means a search ran out of time; until a new search
	// command (not search-again) clears it, searches do nothing.
	TimedOut bool

	shown    *Query // the search highlights were last made for (wp->searchstr)
	searched bool   // a search has run since the mode began (!searchall)

	// rowMaps are the byte offsets of the cells of rows that aren't all
	// ASCII, for mapText.
	mapText *Text
	rowMaps map[int][]int
	// vis caches the marks for the view; they depend only on these.
	vis struct {
		t         *Text
		q         *Query
		top, w, h int
		marks     []uint8
	}
	// scanned counts rows searched, for the budget and for tests.
	scanned int
}

// Clear removes the highlights (window_copy_clear_marks).
func (s *Search) Clear() { s.Marking = false }

// clears are the commands that clear the highlights in vi mode: those
// tmux's command table marks WINDOW_COPY_CMD_CLEAR_ALWAYS. The motions
// (CLEAR_EMACS_ONLY) and toggle-position and refresh-now (CLEAR_NEVER)
// keep them.
var clears = map[string]bool{
	"back-to-indentation": true, "cancel": true, "clear-selection": true, "scroll-middle": true,
	"page-down-and-cancel": true, "halfpage-down-and-cancel": true, "scroll-down-and-cancel": true,
	"begin-selection": true, "select-line": true, "rectangle-on": true, "rectangle-off": true, "rectangle-toggle": true,
	"copy-selection": true, "copy-selection-and-cancel": true, "copy-pipe": true, "copy-pipe-and-cancel": true,
	"append-selection": true, "append-selection-and-cancel": true,
	"copy-line": true, "copy-line-and-cancel": true, "copy-pipe-line": true, "copy-pipe-line-and-cancel": true,
	"copy-end-of-line": true, "copy-end-of-line-and-cancel": true,
	"copy-pipe-end-of-line": true, "copy-pipe-end-of-line-and-cancel": true,
}

// ClearsSearch reports whether running cmd clears the highlights.
func ClearsSearch(cmd string) bool { return clears[cmd] }

// Run searches t once from the cursor for q, forward or back, and moves
// the cursor to the match, as tmux's window_copy_search with mode-keys vi
// and wrap-search on. t must hold all of v's grid. It reports whether it
// found a match, and whether the match count should be made again (the
// search is new: tmux counts then). It stops with ErrSearchTimeout after
// SearchBudget.
func (s *Search) Run(v *View, t *Text, q *Query, forward bool) (found, recount bool, err error) {
	return s.run(v, t, q, forward, clock().Add(SearchBudget))
}

func (s *Search) run(v *View, t *Text, q *Query, forward bool, deadline time.Time) (found, recount bool, err error) {
	if s.TimedOut {
		return false, false, nil
	}
	if s.mapText != t {
		s.mapText, s.rowMaps = t, nil
	}
	visibleOnly := s.searched && s.shown != nil && s.shown.Regex == q.Regex && s.shown.Pattern == q.Pattern
	s.searched = true
	if !visibleOnly {
		s.Marking = false
	}
	s.shown = q

	fx, fy := v.cx, v.Cursor().Y
	endline := 0
	if forward {
		// The cursor stays at the start of a match, so the next search
		// starts after the match it is on, or after the cursor. Every
		// match marks at least its cell, so the cursor is on a mark
		// after a search; should it not be, step on anyway, so that
		// repeating always gets past it.
		nx, ny := fx, fy
		if s.Marking {
			nx, ny = s.afterMark(v, t, q, s.marks(v, t, q), fx, fy, true)
		}
		if nx == fx && ny == fy {
			nx, ny = v.moveRight(fx, fy, true)
		}
		fx, fy = nx, ny
		endline = v.rows - 1
	} else {
		fx, fy = v.moveLeft(fx, fy, true)
	}
	found, err = s.jump(v, t, q, fx, fy, endline, true, forward, deadline)
	if err != nil {
		s.TimedOut, s.Marking = true, false
		return false, false, err
	}
	if !found {
		return false, false, nil
	}
	s.Marking = true
	marks := s.marks(v, t, q)
	fx, fy = v.cx, v.Cursor().Y
	if forward {
		// A match that starts inside another (overlapping matches):
		// search again from after it.
		if at, ok := v.markAt(fx, fy); ok && at > 0 && at < len(marks) && marks[at] == marks[at-1] {
			fx, fy = s.afterMark(v, t, q, marks, fx, fy, true)
			if _, err := s.jump(v, t, q, fx, fy, endline, true, forward, deadline); err != nil {
				s.TimedOut, s.Marking = true, false
				return false, false, err
			}
		}
	} else if at, ok := v.markAt(fx, fy); ok && at < len(marks) {
		// Back to the start of the match: each step goes one cell left,
		// at most once round the view.
		start := marks[at]
		for range len(marks) {
			at, ok := v.markAt(fx, fy)
			if !ok || at >= len(marks) || marks[at] != start {
				break
			}
			v.cx, v.cy = fx, fy-v.Top()
			if at == 0 {
				break
			}
			fx, fy = v.moveLeft(fx, fy, false)
		}
	}
	return true, !visibleOnly, nil
}

// jump is window_copy_search_jump: it moves the cursor to the first match
// from (fx, fy) toward endline, and with wrap, then from the other end
// back to fy.
func (s *Search) jump(v *View, t *Text, q *Query, fx, fy, endline int, wrap, forward bool, deadline time.Time) (bool, error) {
	at, found := Pos{}, false
	if forward {
		for i := fy; i <= endline && !found; i++ {
			if err := s.tick(deadline); err != nil {
				return false, err
			}
			if !t.has(i) {
				fx = 0
				continue
			}
			if ms, _, ok := q.first(t, i-t.first, s.byteOf(v, t, i, fx)); ok {
				at, found = s.posOf(v, t, ms), true
			}
			fx = 0
		}
	} else {
		for i := fy + 1; endline < i && !found; i-- {
			if err := s.tick(deadline); err != nil {
				return false, err
			}
			row := i - 1
			if !t.has(row) {
				fx = v.sx - 1
				continue
			}
			ms, me, ok := q.last(t, row-t.first, s.byteOf(v, t, row, fx+1))
			if ok {
				if q.Regex {
					ms = s.backOverlap(v, t, q, ms, me, row, endline)
				}
				at, found = s.posOf(v, t, ms), true
			}
			fx = v.sx - 1
		}
	}
	if found {
		v.MoveTo(at)
		return true, nil
	}
	if wrap {
		if forward {
			return s.jump(v, t, q, 0, 0, fy, false, true, deadline)
		}
		return s.jump(v, t, q, v.sx-1, v.rows-1, fy, false, false, deadline)
	}
	return false, nil
}

func (s *Search) tick(deadline time.Time) error {
	s.scanned++
	if s.scanned%checkEvery == 0 && clock().After(deadline) {
		return ErrSearchTimeout
	}
	return nil
}

// backOverlap is window_copy_search_back_overlap: a backward regex match
// at the start of a row that continues a wrapped one may be the tail of a
// longer match starting on an earlier row, ending in the same place; take
// the earliest such start.
func (s *Search) backOverlap(v *View, t *Text, q *Query, ms, me, row, endline int) int {
	oldEnd, end := me, me
	px := s.posOf(v, t, ms).X
	for py := row + 1; px == 0 && py-1 > endline && t.has(py-2) && t.wrap[py-2-t.first] && end == oldEnd; {
		py--
		i := py - 1 - t.first
		ns, ne, ok := q.last(t, i, t.rowEnd(i))
		if !ok {
			break
		}
		px, end = s.posOf(v, t, ns).X, ne
		if ne == oldEnd {
			ms = ns
		}
	}
	return ms
}

// marks returns tmux's search marks for the rows in view: for each cell,
// row by row, 0 or the number of the match covering it, numbering from 1
// (window_copy_search_marks with visible_only). Matches are found left to
// right without overlapping on each row. tmux starts at the top of the
// wrapped line the view begins in, but a match is marked only if it
// starts in view, so the rows above change nothing: this starts at the
// view's top row, and costs the same whatever the length of the line.
// Every match marks at least the cell it starts in, even one narrower
// than its cell (an e inside é). The marks are kept until the view, text
// or query changes.
func (s *Search) marks(v *View, t *Text, q *Query) []uint8 {
	if s.mapText != t {
		s.mapText, s.rowMaps = t, nil
	}
	c := &s.vis
	if c.marks != nil && c.t == t && c.q == q && c.top == v.Top() && c.w == v.sx && c.h == v.sy {
		return c.marks
	}
	marks := make([]uint8, v.sx*v.sy)
	gen := uint8(1)
	for py := max(v.Top(), t.first); py < v.Top()+v.sy && t.has(py); py++ {
		for px := 0; ; {
			ms, me, ok := q.first(t, py-t.first, s.byteOf(v, t, py, px))
			if !ok {
				break
			}
			p, e := s.posOf(v, t, ms), s.posOf(v, t, me)
			if e.X < v.sx && s.byteOf(v, t, e.Y, e.X) < me {
				e.X++ // the match ends inside this cell's cluster: mark it
			}
			width := max((e.Y-p.Y)*v.sx+e.X-p.X, 1)
			w := width
			if at, ok := v.markAt(p.X, p.Y); ok {
				w = min(width, len(marks)-at)
				for i := at; i < at+w; i++ {
					if marks[i] == 0 {
						marks[i] = gen
					}
				}
				if gen++; gen == 0 {
					gen = 1
				}
			}
			px = max(px+1, p.X+max(w, 1)) // on, at least a cell: at most sx matches a row
		}
	}
	c.t, c.q, c.top, c.w, c.h, c.marks = t, q, v.Top(), v.sx, v.sy, marks
	return marks
}

// markAt is window_copy_search_mark_at: the index in the marks of the cell
// at (px, py), if its row is in view.
func (v *View) markAt(px, py int) (int, bool) {
	top := v.Top()
	if py < top || py > top+v.sy-1 {
		return 0, false
	}
	return (py-top)*v.sx + px, true
}

// afterMark is window_copy_move_after_search_mark: past the match at
// (fx, fy), if there is one.
func (s *Search) afterMark(v *View, t *Text, q *Query, marks []uint8, fx, fy int, wrap bool) (int, int) {
	start, ok := v.markAt(fx, fy)
	if !ok || start >= len(marks) || marks[start] == 0 {
		return fx, fy
	}
	// Each step moves to another cell of the view, or out of it, so it
	// visits each at most once: a match marking every cell (wrapping
	// round a view with no history) can't hold it.
	for range len(marks) {
		at, ok := v.markAt(fx, fy)
		if !ok || at >= len(marks) || marks[at] != marks[start] {
			break
		}
		if !wrap && fx == v.sx-1 && fy == v.rows-1 {
			break
		}
		fx, fy = v.moveRight(fx, fy, wrap)
	}
	return fx, fy
}

// moveLeft is window_copy_move_left: one cell back, to the end of the row
// above, or with wrap from the top to the bottom.
func (v *View) moveLeft(fx, fy int, wrap bool) (int, int) {
	switch {
	case fx > 0:
		return fx - 1, fy
	case fy > 0:
		return v.sx - 1, fy - 1
	case wrap:
		return v.sx - 1, v.rows - 1
	}
	return fx, fy
}

// moveRight is window_copy_move_right.
func (v *View) moveRight(fx, fy int, wrap bool) (int, int) {
	switch {
	case fx < v.sx-1:
		return fx + 1, fy
	case fy < v.rows-1:
		return 0, fy + 1
	case wrap:
		return 0, 0
	}
	return fx, fy
}

// Highlights returns what to highlight in view: the marks (see marks),
// cut at each row's last character so that no padding or blank row is
// painted, and the index range of the current match, the one under the
// cursor (-1, -1 if none). Nothing is highlighted unless Marking. t need
// only hold the rows in view (NewText of them).
func (s *Search) Highlights(v *View, t *Text) (paint []uint8, cur [2]int) {
	cur = [2]int{-1, -1}
	if !s.Marking || s.shown == nil {
		return nil, cur
	}
	marks := s.marks(v, t, s.shown)
	paint = make([]uint8, len(marks))
	for y := range v.sy {
		row := marks[y*v.sx : (y+1)*v.sx]
		n := v.lineLength(v.Top() + y)
		copy(paint[y*v.sx:], row[:min(n, len(row))])
	}
	at, ok := v.markAt(v.cx, v.Cursor().Y)
	if !ok || at >= len(marks) || marks[at] == 0 {
		return paint, cur
	}
	// window_copy_match_start_end
	m, start, end := marks[at], at, at
	for start > 0 && marks[start-1] == m {
		start--
	}
	for end < len(marks)-1 && marks[end+1] == m {
		end++
	}
	return paint, [2]int{start, end}
}

// MatchAtCursor is the text of the highlighted match under the cursor, or
// just left of it, or nil (window_copy_match_at_cursor): what a copy
// copies when there is no selection. t need only hold the rows in view.
func (s *Search) MatchAtCursor(v *View, t *Text) []byte {
	if !s.Marking || s.shown == nil {
		return nil
	}
	marks := s.marks(v, t, s.shown)
	at, ok := v.markAt(min(v.cx, v.sx-1), v.Cursor().Y)
	if !ok || at >= len(marks) {
		return nil
	}
	if v.cx >= v.sx {
		// One past a full row is the position after its last cell
		// (tmux reads the next row's first cell there).
		if marks[at] == 0 {
			return nil
		}
	} else if marks[at] == 0 {
		// Allow one position after the match.
		if at == 0 || marks[at-1] == 0 {
			return nil
		}
		at--
	}
	m, start, end := marks[at], at, at
	for start > 0 && marks[start-1] == m {
		start--
	}
	for end < len(marks)-1 && marks[end+1] == m {
		end++
	}
	var buf []byte
	for i := start; i <= end; i++ {
		switch c := v.cell(i%v.sx, v.Top()+i/v.sx); {
		case isPadding(c):
		case c.Text == "":
			buf = append(buf, ' ')
		default:
			buf = append(buf, c.Text...)
		}
	}
	return buf
}

// byteOf is where the cell at (x, y) starts in t; x may be sx, the end of
// the row.
func (s *Search) byteOf(v *View, t *Text, y, x int) int {
	i := y - t.first
	switch {
	case x <= 0:
		return t.off[i]
	case x >= t.sx:
		return t.rowEnd(i)
	}
	if m := s.rowMap(v, t, y); m != nil {
		return t.off[i] + m[x]
	}
	return min(t.off[i]+x, t.rowEnd(i))
}

// posOf is the cell byte b of t is in. The end of a row is its column
// sx.
func (s *Search) posOf(v *View, t *Text, b int) Pos {
	i := sort.Search(t.rows(), func(i int) bool { return t.off[i+1] > b }) // the row b is in
	i = min(i, t.rows()-1)
	y, rel := t.first+i, b-t.off[i]
	m := s.rowMap(v, t, y)
	if m == nil {
		return Pos{Y: y, X: min(rel, t.sx)}
	}
	if rel >= m[t.sx] {
		return Pos{Y: y, X: t.sx}
	}
	l := v.line(y)
	x := sort.Search(t.sx, func(x int) bool { return m[x+1] > rel })
	for x > 0 && cellOf(l, x).Width == 0 {
		x--
	}
	return Pos{Y: y, X: x}
}

// rowMap returns the byte offsets in row y of t of each of its cells, and
// of the row's end, or nil if each byte is a cell (the row is all ASCII).
// It walks the row's cells along its text, so a cell whose text differs
// from the Text's (a blank with a combining mark that the text dropped)
// stays aligned.
func (s *Search) rowMap(v *View, t *Text, y int) []int {
	i := y - t.first
	row := t.buf[t.off[i]:t.rowEnd(i)]
	if isASCII(row) {
		return nil
	}
	if m, ok := s.rowMaps[y]; ok {
		return m
	}
	rowMapsBuilt++
	l := v.line(y)
	m := make([]int, t.sx+1)
	bi := 0
	for x := range t.sx {
		m[x] = bi
		c := cellOf(l, x)
		if c.Width == 0 || bi >= len(row) {
			continue
		}
		text := c.Text
		if text == "" {
			text = " "
		}
		switch {
		case bytes.HasPrefix(row[bi:], []byte(text)):
			bi += len(text)
		case row[bi] == ' ':
			bi++
		default:
			_, n := utf8.DecodeRune(row[bi:])
			bi += n
		}
	}
	m[t.sx] = len(row)
	if s.rowMaps == nil || len(s.rowMaps) >= maxRowMaps {
		s.rowMaps = map[int][]int{}
	}
	s.rowMaps[y] = m
	return m
}

// IsSearchCommand reports whether cmd is one Search.Do runs.
func IsSearchCommand(cmd string) bool {
	switch cmd {
	case "search-forward", "search-backward", "search-forward-text", "search-backward-text",
		"search-again", "search-reverse":
		return true
	}
	return false
}

// Do runs a search command n times (below 1 is 1), as tmux's copy-mode
// commands do: search-forward and search-backward take a regular
// expression (args[0]), the -text forms a literal string, and
// search-again and search-reverse repeat the last search in its
// direction or the other way. A missing or empty pattern does nothing.
// text returns a Text of all of v's grid, giving up past deadline; it is
// called only when a search needs one. Do reports whether a new match
// count is due (see Run).
//
// All n searches share one SearchBudget, making the text included, and
// stop at the first that doesn't move the cursor (no match, or the only
// one). An invalid pattern is an error, where tmux says nothing; as in
// tmux, it clears the highlights and the search.
func (s *Search) Do(v *View, text func(deadline time.Time) (*Text, error), cmd string, args []string, n int) (recount bool, err error) {
	n = max(n, 1)
	deadline := clock().Add(SearchBudget)
	forward := s.Forward
	switch cmd {
	case "search-forward", "search-backward", "search-forward-text", "search-backward-text":
		if len(args) == 0 || args[0] == "" {
			return false, nil
		}
		q, err := Compile(args[0], !strings.HasSuffix(cmd, "-text"))
		if err != nil {
			s.Query, s.shown, s.Marking = nil, nil, false
			// The pattern as typed: the compiled one has (?i) or
			// rewritten anchors.
			var se *syntax.Error
			if errors.As(err, &se) {
				return false, errors.New("invalid regex: " + string(se.Code) + ": `" + args[0] + "`")
			}
			return false, errors.New("invalid regex: `" + args[0] + "`")
		}
		s.Query, s.Forward, s.TimedOut = q, strings.HasPrefix(cmd, "search-forward"), false
		forward = s.Forward
	case "search-again":
	case "search-reverse":
		forward = !s.Forward
	default:
		return false, errors.New("not a search command: " + cmd)
	}
	if s.Query == nil {
		return false, nil
	}
	if s.TimedOut {
		return false, nil
	}
	t, err := text(deadline)
	if err != nil {
		if errors.Is(err, ErrSearchTimeout) {
			s.TimedOut, s.Marking = true, false
		}
		return false, err
	}
	// After the first search the state is fixed but for the cursor and
	// the view's top, so once those come round again the searches only
	// cycle: the rest of the count is taken modulo the cycle, and a huge
	// count ends as tmux's would, without running out of time.
	type state struct {
		cur Pos
		top int
	}
	var first state
	for i := 0; i < n; i++ {
		before := v.Cursor()
		found, again, err := s.run(v, t, s.Query, forward, deadline)
		if err != nil {
			return false, err
		}
		recount = recount || again
		if !found || v.Cursor() == before {
			break
		}
		now := state{v.Cursor(), v.Top()}
		switch {
		case i == 0:
			first = now
		case now == first:
			// Searches 1..i came round in a cycle of i.
			left := (n - 1 - i) % i
			n = i + 1 + left
		}
	}
	return recount, nil
}
