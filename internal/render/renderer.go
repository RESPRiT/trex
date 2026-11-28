package render

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Renderer draws frames to the outer terminal.
type Renderer struct {
	out  io.Writer
	prev *Frame
	buf  bytes.Buffer

	// Truecolor enables 24-bit color; otherwise RGB colors are reduced to
	// the 256-color palette.
	Truecolor bool

	// Mouse makes Enter turn on mouse reporting and Leave turn it off;
	// SetMouse changes it at runtime.
	Mouse bool
	// mouseEver says the mouse was turned on in this run (Enter or
	// SetMouse): Leave then turns it off whatever Mouse says now, in case
	// a sequence that turned it off didn't arrive whole.
	mouseEver bool

	// state of the outer terminal during a draw
	curX, curY int
	style      Style
	styleKnown bool
	link       *Link // the hyperlink open in the outer terminal, or nil

	text  []byte // scratch for a cell's filtered text
	dirty []bool // the cells of a row Draw writes (dirtyRow)
}

// linkClose ends the hyperlink open in the outer terminal, if any.
const linkClose = "\x1b]8;;\x1b\\"

// New returns a renderer writing to out.
func New(out io.Writer) *Renderer { return &Renderer{out: out} }

// Enter switches the outer terminal to the alternate screen and sets the
// modes trex needs. Leave undoes it.
func (r *Renderer) Enter() error {
	// alt screen, hide cursor, no autowrap, bracketed paste, focus events,
	// kitty keyboard (disambiguate escape codes, 1, and report alternate
	// keys, 4: a shifted key under ctrl or alt comes with the character
	// shift types, so keys.Translate can send it as a legacy terminal
	// would), clear
	_, err := io.WriteString(r.out, "\x1b[?1049h\x1b[?25l\x1b[?7l\x1b[?2004h\x1b[?1004h\x1b[>5u\x1b[H\x1b[2J")
	if r.Mouse && err == nil {
		r.mouseEver = true
		_, err = io.WriteString(r.out, mouseOn)
	}
	r.prev = nil
	return err
}

// mouseOn turns on mouse reporting as tmux does with its mouse option on:
// presses, releases and the wheel (1000), and motion while a button is
// held (1002), in SGR's encoding (1006). Never motion without a button
// (1003): tmux turns that on while a pane's program asks for it, which
// trex doesn't do yet, so such a program gets no hover events. mouseOff
// undoes it, 1003 included.
const (
	mouseOn  = "\x1b[?1000h\x1b[?1002h\x1b[?1006h"
	mouseOff = "\x1b[?1006l\x1b[?1003l\x1b[?1002l\x1b[?1000l"
)

// MouseReporting is the sequence that turns the outer terminal's mouse
// reporting on or off at runtime, as Enter and Leave do: sent with Send
// between frames, then told to SetMouse.
func MouseReporting(on bool) []byte {
	if on {
		return []byte(mouseOn)
	}
	return []byte(mouseOff)
}

// SetMouse records that MouseReporting(on) was sent. Leave turns the
// mouse off if it was ever on in this run.
func (r *Renderer) SetMouse(on bool) {
	r.Mouse = on
	r.mouseEver = r.mouseEver || on
}

// Leave restores the outer terminal.
func (r *Renderer) Leave() error {
	// The hyperlink close first; then mouse reporting off, so a click
	// while the rest is written isn't reported; then the rest.
	seq := linkClose
	if r.Mouse || r.mouseEver {
		seq += mouseOff
	}
	_, err := io.WriteString(r.out, seq+"\x1b[<u\x1b[?1004l\x1b[?2004l\x1b[?7h\x1b[0m\x1b[0 q\x1b[?25h\x1b[?1049l")
	return err
}

// Invalidate forces the next Draw to repaint every cell.
func (r *Renderer) Invalidate() { r.prev = nil }

// Send writes seq, an out-of-band control sequence such as OSC 52 (see
// OSC52), a title or a bell, to the outer terminal now. It is the one way
// to write anything but frames. Call it only on the goroutine that calls
// Draw: then it always falls between two frames, never inside a frame's
// synchronized output. It changes none of the state the Renderer tracks
// (the previous frame, the cursor, the style), so seq must not move the
// cursor or change the style. Frames end with no hyperlink open, so seq
// never falls inside one.
func (r *Renderer) Send(seq []byte) error {
	_, err := r.out.Write(seq)
	return err
}

// ErrBadSelection is OSC52's error for a selection parameter other than
// characters from cpqs01234567.
var ErrBadSelection = errors.New("OSC 52 selection must be characters from cpqs01234567")

// OSC52 returns the sequence that sets the outer terminal's selection sel
// to data, as tmux's Ms capability writes it: ESC ] 52 ; sel ; data in
// base64 BEL. tmux sends sel "", which terminals take as their default
// (the clipboard, or xterm's configured selection); "c" names the
// clipboard. sel may hold only characters from cpqs01234567, as xterm
// defines them, so it can't put other bytes in the sequence.
func OSC52(sel string, data []byte) ([]byte, error) {
	for _, c := range []byte(sel) {
		if !strings.ContainsRune("cpqs01234567", rune(c)) {
			return nil, ErrBadSelection
		}
	}
	b := make([]byte, 0, len("\x1b]52;;\a")+len(sel)+base64.StdEncoding.EncodedLen(len(data)))
	b = append(b, "\x1b]52;"...)
	b = append(b, sel...)
	b = append(b, ';')
	b = base64.StdEncoding.AppendEncode(b, data)
	return append(b, '\a'), nil
}

// Draw writes the differences between f and the previous frame.
//
// Each cell's text is written as appendCellText filters it, so no cell,
// whoever made it, can write a control character or a bidirectional
// control to the terminal. Frames are compared as they are, unfiltered.
//
// A cell's link is part of it: a cell whose link alone changed is
// written again. An open hyperlink is terminal state, like the style,
// that the terminal gives each cell written while it is open, so each
// cell is written with its own link open, or none; a cursor move links
// nothing, so a link may stay open across one. Every frame ends with no
// link open. A full redraw first closes any link, whatever the previous
// frame left (after Invalidate the terminal's state is unknown), so none
// is open across the clear.
func (r *Renderer) Draw(f *Frame) error {
	b := &r.buf
	b.Reset()
	b.WriteString("\x1b[?2026h\x1b[?25l")
	full := r.prev == nil || r.prev.W != f.W || r.prev.H != f.H
	if full {
		b.WriteString(linkClose + "\x1b[0m\x1b[H\x1b[2J")
		r.styleKnown = true
		r.style = Style{}
	} else {
		r.styleKnown = false
	}
	r.link = nil // the previous frame closed its link
	r.curX, r.curY = -1, -1

	if !full && cap(r.dirty) < f.W {
		r.dirty = make([]bool, f.W)
	}
	for y := 0; y < f.H; y++ {
		if !full && !r.dirtyRow(f, y) {
			continue
		}
		for x := 0; x < f.W; x++ {
			i := y*f.W + x
			c := f.Cells[i]
			if c.Width == 0 {
				continue // spacer for a wide character
			}
			if !full {
				if !r.dirty[x] {
					continue
				}
			} else if c == blank {
				continue // the screen was just cleared
			}
			r.moveTo(x, y)
			r.setStyle(c.Style)
			r.setLink(c.Link)
			if !full && nextToLast(c, x, f.W) {
				// Empty the row from here, the last column
				// with it (see writeText); dirtyRow has the
				// last cell written after this one.
				b.WriteString("\x1b[K")
			}
			r.writeText(c, f, i)
		}
	}

	r.setLink(nil)
	b.WriteString("\x1b[0m")
	cur := f.Cursor
	if cur.Visible && cur.X >= 0 && cur.Y >= 0 && cur.X < f.W && cur.Y < f.H {
		r.writeCUP(cur.X, cur.Y)
		b.WriteString("\x1b[")
		r.writeInt(int(cur.Shape))
		b.WriteString(" q\x1b[?25h")
	}
	b.WriteString("\x1b[?2026l")

	r.prev = f
	_, err := r.out.Write(b.Bytes())
	return err
}

// writeText writes c's text, at the cursor, as appendCellText filters
// it, and leaves curX after the cell, or -1 if the terminal may not have
// put the cursor there. Only a cell the filter changes is copied: a
// printable ASCII byte costs a comparison, a single code point in a
// range always kept a decode and a range check, and any other text one
// pass that also counts its code points.
//
// A cell the filter changes, an empty one, or one cleanCellText is
// unsure of (a hieroglyph format control, or a kept local ignorable,
// which a terminal may give no width) is first written as blanks over
// its width, so none of its columns keeps what was there before.
// What is left is then written from the cell's first column, unless it
// starts with a code point a terminal could join to the character
// before the cursor (a mark, a format character, anything of no width:
// see joinsLeft): then its base is gone, and what extended the base goes
// with it, so the cell is just the blanks. Nothing of such a cell lands
// outside its columns. The next cell is placed explicitly. So such a code
// point is not drawn when it starts a cell, and is kept inside a
// cluster, after a visible base.
//
// A cell that a terminal clustering graphemes itself may join into the
// cluster on its left (see extendsLeft: libghostty with clustering off
// stores a thumbs-up and a skin tone modifier, or two regional
// indicators, as cells of their own) is written the same way, but for
// keeping what it starts with: such a
// terminal joins it to the cell on the left wherever the cursor was
// placed, but then nothing after it shifts left, and its own columns
// show blanks, not what was there before (or the left cell's cluster,
// drawn wider). That is by design something landing outside the cell:
// in a pane's first column, the cell on the left is the border or
// another pane's last cell, which it joins. A clean cell starting with a
// code point that joins leftwards is written as it is and joins the
// same way, as it did before joining was handled at all.
func (r *Renderer) writeText(c Cell, f *Frame, i int) {
	b := &r.buf
	t := c.Text
	x, y := r.curX, r.curY
	r.curX += int(c.Width)
	if len(t) == 1 && t[0]-0x20 < 0x7f-0x20 {
		b.WriteByte(t[0])
		return
	}
	if t != "" && mayExtend(t[0]) && x > 0 {
		if left := f.leftOf(i, x); mayJoin(left, t) && extendsLeft(left, t) {
			r.writeChanged(c, x, y, f.W, true)
			return
		}
	}
	if len(t) > 1 && t[0] >= utf8.RuneSelf {
		if p, n := utf8.DecodeRuneInString(t); n == len(t) && plainRune(p) {
			b.WriteString(t)
			return
		}
	}
	if clean, runes, unsure := cleanCellText(t); clean && runes > 0 && !unsure {
		// With autowrap off, a base ending in the second-to-last
		// column leaves the cursor on the last, and Ghostty joins
		// what follows it (joiners, marks, a flag's second letter)
		// to the cell under the cursor if that holds anything, a
		// space included, instead of to the base: only an empty
		// cell sends it back to the base. So in a diff, a cell of
		// more than one code point covering that column (ending
		// there, or a wide one starting there, such as a keycap or
		// a heart with VS16, whose base is narrow) is written
		// over a row emptied from it to the end (CSI K: an erased
		// cell is empty, whatever its background), and the last
		// cell is written after it (Draw, dirtyRow, nextToLast); a
		// full redraw writes it over a cleared row anyway. Writing
		// a space there first doesn't help, and neither does
		// writing the base, moving back and writing the rest (it
		// joins the cell before the cursor). Turning autowrap on
		// around such a cluster was tried and dropped: a terminal
		// that splits the cluster (xterm, Alacritty) prints its
		// second wide code point in the last column and wraps,
		// which at the status row scrolls the whole screen. Where
		// the splitting terminal spills such a cluster onto the
		// last column, the last cell, written after, repairs it.
		// A cell in the last column itself (only a narrow one fits
		// there) is written as it is, and a terminal that
		// clusters graphemes shows it whole. With autowrap off the
		// cursor stays on the base, and libghostty's print
		// (Terminal.zig, at the commit the Makefile pins as
		// GHOSTTY_COMMIT), with clustering on, joins what follows
		// to the cell under the cursor when the cursor is in the
		// last column and that cell holds text. With clustering off
		// it attaches a code point of no width to the cell under
		// the cursor only if autowrap is on and a wrap is pending,
		// and otherwise to the cell before, skipping a wide
		// character's second column, or drops it if that cell
		// holds no text: never written, or erased (a written space,
		// a coloured blank among them, holds text). So Ghostty when
		// it doesn't cluster (with grapheme-width-method = legacy;
		// other terminals that don't haven't been checked) shows
		// the base alone in the last column and its marks on the
		// cell before, or nowhere. That is left as it is: the only
		// fix found writes the cell with autowrap on, and a
		// terminal that makes it wider than we do would then wrap,
		// and could scroll the screen, as above.
		// TestLastColumnCluster pins both (see splitLastColumn). A
		// cell starting with a code point that joins leftward still
		// joins whatever the last column held. A cell the filter
		// changes writes blanks first: see writeChanged.
		b.WriteString(t)
		if runes > 1 {
			// The terminal may not give a cluster the width we
			// do: place the next cell explicitly, so a row never
			// runs long (and scrolls the screen from the bottom).
			r.curX = -1
		}
		return
	}
	// The filter changes t, or t is empty, or holds a code point the
	// terminal may give no width.
	r.writeChanged(c, x, y, f.W, false)
}

// writeChanged writes c at (x, y), where the cursor is, in a row w
// columns wide, by the rule for a cell the filter changes; if joining, c
// joins the cell before it (extendsLeft), and what it starts with is
// written even if joinsLeft says it joins leftwards: that is the join a
// clustering terminal makes, and one that doesn't draws it in the cell's
// own columns.
//
// A wide cell in the second-to-last column puts its second blank in the
// last column, after any CSI K before it (Draw), and in a full redraw
// too; a narrow base written there would leave the cursor on that blank,
// and Ghostty would join what follows the base to it (see writeText). So
// if more than one code point is left to write, the row is emptied from
// the cell's start before it is written (CSI K). The cell covers the
// last column, so nothing else is lost. Any other cell's blanks stay in
// columns before the last (where a narrow base ending in the
// second-to-last column moves the cursor onto the last cell, which a
// diff empties and a full redraw has cleared, and either writes after
// it). A joining cell is erased too: extendsLeft is broader than real
// clustering, so a cell may only look like it joins (a heart with VS16
// after "a" and a joiner, which no terminal joins), and its base then
// lands in the cell's first column like any other. The erase starts
// after the cell on the left, so it can't hurt a real join; but then the
// two columns are erased cells, keeping the background, without the
// link. The erase carries only the background, so
// a terminal that draws the base narrow (or has no BCE) shows the
// column it leaves in that background alone, not as a blank in the
// cell's full style and link, as Draw's CSI K already does in a diff.
func (r *Renderer) writeChanged(c Cell, x, y, w int, joining bool) {
	b := &r.buf
	r.text, _ = appendCellText(r.text[:0], c.Text)
	out := r.text
	if p, _ := utf8.DecodeRune(out); len(out) > 0 && !joining && joinsLeft(p) {
		out = out[:0] // the base is gone: what extended it goes too
	}
	b.WriteString("  "[:min(max(c.Width, 1), 2)])
	if len(out) > 0 {
		r.writeCUP(x, y)
		if c.Width == 2 && x == w-2 && len(out) > 1 && utf8.RuneCount(out) > 1 {
			b.WriteString("\x1b[K")
		}
		b.Write(out)
	}
	r.curX = -1
}

// dirtyRow sets r.dirty[x] for each cell of row y of f that Draw must
// write over the previous frame, and reports whether there is any. A
// cell is written if it changed, and also, so a terminal that clusters
// graphemes itself shows no join that is gone (see extendsLeft), if
// the cell after it is written and joins it, in this frame or the last
// (then it is written first, fresh, and the cell after joins it again
// or not), or if the cell before it is written and it joins that cell
// (then it is written after it, by the changed-cell rule). Writing the
// first kind spreads left through a run of cells each joined to the one
// before, the second right, and neither goes past the run: a cell
// joined to nothing stops it. And the last cell is written if the cell
// ending next to it is written and has more than one code point (see
// writeText).
func (r *Renderer) dirtyRow(f *Frame, y int) bool {
	row, prev := f.Cells[y*f.W:(y+1)*f.W], r.prev.Cells[y*f.W:(y+1)*f.W]
	any := false
	for x, c := range row {
		d := c.Width != 0 && c != prev[x]
		if !d && c.Width == 2 && x+1 < f.W {
			// the spacer half may have been overwritten
			d = prev[x+1].Width != 0
		}
		r.dirty[x] = d
		any = any || d
	}
	if !any {
		return false
	}
	for x := f.W - 1; x >= 0; x-- {
		c := row[x]
		n := x + int(c.Width)
		if c.Width == 0 || r.dirty[x] || n >= f.W || !r.dirty[n] {
			continue
		}
		r.dirty[x] = joined(c.Text, row[n].Text) || joined(prev[x].Text, prev[n].Text)
	}
	for x, c := range row {
		if c.Width == 0 || r.dirty[x] || x == 0 {
			continue
		}
		l := x - 1
		if row[l].Width == 0 && l > 0 {
			l--
		}
		if r.dirty[l] {
			r.dirty[x] = joined(row[l].Text, c.Text) || joined(r.prev.leftOf(y*f.W+x, x), prev[x].Text)
		}
	}
	if l := f.W - 2; l >= 0 {
		// A cluster ending next to the last cell is written over
		// an emptied last column (see Draw): the last cell too.
		if row[l].Width == 0 && l > 0 {
			l--
		}
		if r.dirty[l] && l+int(row[l].Width) == f.W-1 && nextToLast(row[l], l, f.W) {
			r.dirty[f.W-1] = true
		}
	}
	return true
}

// nextToLast reports whether c, at column x of a row w columns wide, is
// a cell of more than one code point covering the row's second-to-last
// column (see writeText).
func nextToLast(c Cell, x, w int) bool {
	return x <= w-2 && x+int(c.Width) >= w-1 && len(c.Text) > 1 && utf8.RuneCountInString(c.Text) > 1
}

// joined reports whether a clustering terminal may join a cell holding
// right to the cell before it, holding left: extendsLeft, prefiltered.
func joined(left, right string) bool {
	return right != "" && mayExtend(right[0]) && mayJoin(left, right) && extendsLeft(left, right)
}

func (r *Renderer) moveTo(x, y int) {
	if r.curX == x && r.curY == y {
		return
	}
	r.writeCUP(x, y)
	r.curX, r.curY = x, y
}

// writeCUP writes the sequence that moves the cursor to (x, y).
func (r *Renderer) writeCUP(x, y int) {
	b := &r.buf
	b.WriteString("\x1b[")
	r.writeInt(y + 1)
	b.WriteByte(';')
	r.writeInt(x + 1)
	b.WriteByte('H')
}

// writeInt writes n in decimal. Unlike strconv.Itoa it allocates nothing
// for n >= 100.
func (r *Renderer) writeInt(n int) {
	switch {
	case n >= 0 && n < 10:
		r.buf.WriteByte(byte('0' + n))
	case n >= 10 && n < 100:
		r.buf.WriteByte(byte('0' + n/10))
		r.buf.WriteByte(byte('0' + n%10))
	default:
		r.buf.Write(strconv.AppendInt(r.buf.AvailableBuffer(), int64(n), 10))
	}
}

// setLink opens l in the outer terminal, or closes the open link if l is
// nil.
func (r *Renderer) setLink(l *Link) {
	if r.link == l {
		return
	}
	b := &r.buf
	if l == nil {
		b.WriteString(linkClose)
	} else {
		// Opening a link ends the one open before it.
		b.WriteString("\x1b]8;id=")
		b.WriteString(l.id)
		b.WriteByte(';')
		b.WriteString(l.uri)
		b.WriteString("\x1b\\")
	}
	r.link = l
}

func (r *Renderer) setStyle(s Style) {
	if r.styleKnown && r.style == s {
		return
	}
	b := &r.buf
	b.WriteString("\x1b[0")
	a := s.Attrs
	for _, at := range []struct {
		a    Attr
		code string
	}{
		{AttrBold, "1"}, {AttrFaint, "2"}, {AttrItalic, "3"}, {AttrUnderline, "4"},
		{AttrBlink, "5"}, {AttrInverse, "7"}, {AttrInvisible, "8"}, {AttrStrike, "9"},
		{AttrOverline, "53"},
	} {
		if a&at.a != 0 {
			b.WriteByte(';')
			b.WriteString(at.code)
		}
	}
	r.writeColor(s.Fg, 30, 90, "38")
	r.writeColor(s.Bg, 40, 100, "48")
	b.WriteByte('m')
	r.style, r.styleKnown = s, true
}

func (r *Renderer) writeColor(c Color, base, bright int, ext string) {
	b := &r.buf
	switch c.Kind {
	case ColorPalette:
		switch {
		case c.V < 8:
			b.WriteByte(';')
			r.writeInt(base + int(c.V))
		case c.V < 16:
			b.WriteByte(';')
			r.writeInt(bright + int(c.V) - 8)
		default:
			b.WriteString(";" + ext + ";5;")
			r.writeInt(int(c.V))
		}
	case ColorRGB:
		if r.Truecolor {
			b.WriteString(";" + ext + ";2;")
			r.writeInt(int(c.V >> 16 & 0xff))
			b.WriteByte(';')
			r.writeInt(int(c.V >> 8 & 0xff))
			b.WriteByte(';')
			r.writeInt(int(c.V & 0xff))
		} else {
			b.WriteString(";" + ext + ";5;")
			r.writeInt(rgbTo256(c.V))
		}
	}
}

// rgbTo256 maps a 24-bit color to the nearest xterm 256-color index.
func rgbTo256(v uint32) int {
	rr, gg, bb := int(v>>16&0xff), int(v>>8&0xff), int(v&0xff)
	q := func(c int) int {
		if c < 48 {
			return 0
		}
		if c < 115 {
			return 1
		}
		return (c - 35) / 40
	}
	steps := []int{0, 95, 135, 175, 215, 255}
	ci, cj, ck := q(rr), q(gg), q(bb)
	cubeDist := sq(rr-steps[ci]) + sq(gg-steps[cj]) + sq(bb-steps[ck])
	gray := (rr + gg + bb) / 3
	gi := 23
	if gray < 238 {
		gi = max((gray-3)/10, 0)
	}
	gv := 8 + gi*10
	grayDist := sq(rr-gv) + sq(gg-gv) + sq(bb-gv)
	if grayDist < cubeDist {
		return 232 + gi
	}
	return 16 + 36*ci + 6*cj + ck
}

func sq(x int) int { return x * x }
