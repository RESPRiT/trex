// This file is derived from tmux 3.8's prompt.c (prompt_key's emacs
// editing keys, the word motions, and prompt_layout, which View follows)
// and prompt-history.c, whose copyright and permission notice follow.
//
// Copyright (c) 2026 Nicholas Marriott <nicholas.marriott@gmail.com>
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

// Package lineedit is the line editor of tmux's status-line prompt with
// status-keys emacs: a buffer of characters, a cursor, the editing keys
// in tmux's key names, and per-type history. It knows nothing of
// terminals or drawing beyond the width a prompt's input takes.
package lineedit

import (
	"strings"
	"unicode/utf8"

	"github.com/clipperhouse/displaywidth"
)

// DefaultSeparators is tmux's default word-separators option, which the
// prompt's word motions use.
const DefaultSeparators = "!\"#$%&'()*+,-./:;<=>?@[\\]^`{|}~"

// Editor is a line being edited. A character is a grapheme cluster.
type Editor struct {
	buf    []string
	pos    int      // the cursor, 0 to len(buf)
	copied []string // what C-w last cut, for C-y
	// Separators are the word separators for C-w and the word motions.
	Separators string
}

// New returns an editor holding s, with the cursor at its end.
func New(s string) *Editor {
	e := &Editor{Separators: DefaultSeparators}
	e.Set(s)
	return e
}

// Set replaces the line with s and puts the cursor at its end.
func (e *Editor) Set(s string) {
	e.buf = Graphemes(s)
	e.pos = len(e.buf)
}

// Text returns the line.
func (e *Editor) Text() string { return strings.Join(e.buf, "") }

// Cursor returns the cursor's position in characters.
func (e *Editor) Cursor() int { return e.pos }

// Graphemes splits s into characters (grapheme clusters), as the prompt
// both edits and draws them. A zero-width character with nothing to
// attach to as a cluster would (U+200B, U+2060, or a combining mark at
// the start) joins the character before it, or is dropped if there is
// none, so it never takes a cell of its own.
func Graphemes(s string) []string {
	var out []string
	g := displaywidth.StringGraphemes(s)
	for g.Next() {
		c := g.Value()
		if !isControl(c) && displaywidth.String(c) == 0 {
			if len(out) > 0 && !isControl(out[len(out)-1]) {
				out[len(out)-1] += c
			}
			continue
		}
		out = append(out, c)
	}
	return out
}

// isControl reports whether c is one control character: C0, DEL or C1.
func isControl(c string) bool {
	r, n := utf8.DecodeRuneInString(c)
	return n == len(c) && IsControl(r)
}

// IsControl reports whether r is a control character (C0, DEL or C1),
// which must never reach the terminal as it is.
func IsControl(r rune) bool { return r < 0x20 || r >= 0x7f && r <= 0x9f }

// Picture is how a control character is shown: ^ and a letter, ^? for
// DEL, and a C1 control as its C0 counterpart's ^ letter. Any other
// character is itself.
func Picture(c string) string {
	if !isControl(c) {
		return c
	}
	r, _ := utf8.DecodeRuneInString(c)
	switch {
	case r == 0x7f:
		return "^?"
	case r >= 0x80:
		r -= 0x80
	}
	return "^" + string(r^0x40)
}

// Printable is s with each control character shown as its Picture.
func Printable(s string) string {
	if strings.IndexFunc(s, IsControl) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		b.WriteString(Picture(string(r)))
	}
	return b.String()
}

// CellWidth is how many cells a character takes as the prompt draws it: a
// control character shows as its Picture, two; any other at least one.
func CellWidth(c string) int {
	if isControl(c) {
		return 2
	}
	return max(displaywidth.String(c), 1)
}

// Insert inserts s at the cursor and moves the cursor past it.
func (e *Editor) Insert(s string) {
	if s == "" {
		return
	}
	before := strings.Join(e.buf[:e.pos], "") + s
	e.resplit(before+strings.Join(e.buf[e.pos:], ""), len(before))
}

// normalize splits the line into characters again after an edit, which
// may have joined two (a combining mark typed after its letter, the
// halves of a joiner sequence) or parted them. The editor and the
// prompt's drawing then see the same characters.
func (e *Editor) normalize() {
	e.resplit(strings.Join(e.buf, ""), len(strings.Join(e.buf[:e.pos], "")))
}

// resplit makes line the buffer, split into characters, with the cursor
// at the first character boundary at or after byte at of it.
func (e *Editor) resplit(line string, at int) {
	e.buf = Graphemes(line)
	e.pos = len(e.buf)
	n := 0
	for i, c := range e.buf {
		if n >= at {
			e.pos = i
			break
		}
		n += len(c)
	}
}

// Key runs the editing key named name (in tmux's spelling: C-a, Left,
// M-b, BSpace) and reports whether it is one. Keys that only take the
// line (Enter, Escape, history) are the caller's.
func (e *Editor) Key(name string) bool {
	switch name {
	case "Left", "C-b":
		if e.pos > 0 {
			e.pos--
		}
	case "Right", "C-f":
		if e.pos < len(e.buf) {
			e.pos++
		}
	case "Home", "C-a":
		e.pos = 0
	case "End", "C-e":
		e.pos = len(e.buf)
	case "BSpace", "C-h":
		if e.pos > 0 {
			e.buf = append(e.buf[:e.pos-1], e.buf[e.pos:]...)
			e.pos--
		}
	case "DC", "C-d":
		if e.pos < len(e.buf) {
			e.buf = append(e.buf[:e.pos], e.buf[e.pos+1:]...)
		}
	case "C-u":
		e.buf, e.pos = nil, 0
	case "C-k":
		e.buf = e.buf[:e.pos]
	case "C-w":
		idx := e.wordStart()
		e.copied = append([]string(nil), e.buf[idx:e.pos]...)
		e.buf = append(e.buf[:idx], e.buf[e.pos:]...)
		e.pos = idx
	case "C-Right", "M-f":
		e.forwardWord()
	case "C-Left", "M-b":
		e.pos = e.wordStart()
	case "C-y":
		// tmux falls back to the top paste buffer; trex has none.
		if len(e.copied) > 0 {
			e.Insert(strings.Join(e.copied, ""))
		}
	case "C-t":
		idx := e.pos
		if idx < len(e.buf) {
			idx++
		}
		if idx >= 2 {
			e.buf[idx-2], e.buf[idx-1] = e.buf[idx-1], e.buf[idx-2]
			e.pos = idx
		}
	default:
		return false
	}
	e.normalize()
	return true
}

func isSpace(c string) bool { return c == " " }

func (e *Editor) isSep(c string) bool {
	return len(c) == 1 && strings.Contains(e.Separators, c)
}

// wordStart is where C-w and M-b go: back over spaces, then to the start
// of the word, a run of separators or of other characters (prompt.c's
// prompt_backward_word).
func (e *Editor) wordStart() int {
	idx := e.pos
	for idx > 0 {
		idx--
		if !isSpace(e.buf[idx]) {
			break
		}
	}
	if idx >= len(e.buf) {
		return idx
	}
	sep := e.isSep(e.buf[idx])
	for idx > 0 {
		idx--
		if isSpace(e.buf[idx]) || sep != e.isSep(e.buf[idx]) {
			idx++
			break
		}
	}
	return idx
}

// forwardWord is prompt_forward_word in emacs mode: over spaces, then to
// the end of the word.
func (e *Editor) forwardWord() {
	idx, size := e.pos, len(e.buf)
	for idx != size && isSpace(e.buf[idx]) {
		idx++
	}
	if idx == size {
		e.pos = idx
		return
	}
	sep := e.isSep(e.buf[idx]) && !isSpace(e.buf[idx])
	for {
		idx++
		if idx == size || isSpace(e.buf[idx]) || sep != e.isSep(e.buf[idx]) {
			break
		}
	}
	e.pos = idx
}

// View lays the line out in width cells, as tmux's prompt_layout does:
// it returns the visible characters (each CellWidth wide; a wide one cut
// by the left edge becomes spaces) and the cursor's column among them.
// The line scrolls once the cursor would reach the last column.
func (e *Editor) View(width int) (visible []string, cursor int) {
	if width <= 0 {
		return nil, 0
	}
	pcursor := e.width(0, e.pos)
	offset := 0
	if pcursor >= width {
		offset = pcursor - width + 1
	}
	col := 0
	for _, c := range e.buf {
		w := CellWidth(c)
		if col >= offset && col+w-offset <= width {
			visible = append(visible, c)
		} else if col < offset && col+w > offset {
			for range col + w - offset {
				visible = append(visible, " ")
			}
		}
		col += w
	}
	return visible, pcursor - offset
}

func (e *Editor) width(from, to int) int {
	w := 0
	for _, c := range e.buf[from:to] {
		w += CellWidth(c)
	}
	return w
}

// Width is the width of s as the prompt shows it.
func Width(s string) int {
	w := 0
	for _, c := range Graphemes(s) {
		w += CellWidth(c)
	}
	return w
}

// History is the prompt history of one type, oldest first, as tmux keeps
// it (prompt_add_history): at most Limit lines, without a line repeated
// twice in a row.
type History struct {
	lines []string
	Limit int
}

// DefaultHistoryLimit is tmux's prompt-history-limit.
const DefaultHistoryLimit = 100

// Add adds a non-empty line.
func (h *History) Add(s string) {
	if s == "" || len(h.lines) > 0 && h.lines[len(h.lines)-1] == s {
		return
	}
	limit := h.Limit
	if limit <= 0 {
		limit = DefaultHistoryLimit
	}
	h.lines = append(h.lines, s)
	if over := len(h.lines) - limit; over > 0 {
		h.lines = append([]string(nil), h.lines[over:]...)
	}
}

// Lines returns the history, oldest first.
func (h *History) Lines() []string { return h.lines }

// Up returns the line before *idx (0 is the empty line being typed, 1
// the newest) and moves *idx to it; ok false at the oldest.
func (h *History) Up(idx *int) (string, bool) {
	if len(h.lines) == 0 || *idx >= len(h.lines) {
		return "", false
	}
	*idx++
	return h.lines[len(h.lines)-*idx], true
}

// Down returns the line after *idx and moves *idx to it. Past the newest
// it is the empty line, as in tmux, which clears what was typed.
func (h *History) Down(idx *int) string {
	if len(h.lines) == 0 || *idx == 0 {
		return ""
	}
	*idx--
	if *idx == 0 {
		return ""
	}
	return h.lines[len(h.lines)-*idx]
}
