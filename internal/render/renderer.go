package render

import (
	"bytes"
	"io"
	"strconv"
)

// Renderer draws frames to the outer terminal.
type Renderer struct {
	out  io.Writer
	prev *Frame
	buf  bytes.Buffer

	// Truecolor enables 24-bit color; otherwise RGB colors are reduced to
	// the 256-color palette.
	Truecolor bool

	// state of the outer terminal during a draw
	curX, curY int
	style      Style
	styleKnown bool
}

// New returns a renderer writing to out.
func New(out io.Writer) *Renderer { return &Renderer{out: out} }

// Enter switches the outer terminal to the alternate screen and sets the
// modes trex needs. Leave undoes it.
func (r *Renderer) Enter() error {
	// alt screen, hide cursor, no autowrap, bracketed paste, focus events,
	// kitty keyboard (disambiguate escape codes), clear
	_, err := io.WriteString(r.out, "\x1b[?1049h\x1b[?25l\x1b[?7l\x1b[?2004h\x1b[?1004h\x1b[>1u\x1b[H\x1b[2J")
	r.prev = nil
	return err
}

// Leave restores the outer terminal.
func (r *Renderer) Leave() error {
	_, err := io.WriteString(r.out, "\x1b[<u\x1b[?1004l\x1b[?2004l\x1b[?7h\x1b[0m\x1b[0 q\x1b[?25h\x1b[?1049l")
	return err
}

// Invalidate forces the next Draw to repaint every cell.
func (r *Renderer) Invalidate() { r.prev = nil }

// Draw writes the differences between f and the previous frame.
func (r *Renderer) Draw(f *Frame) error {
	b := &r.buf
	b.Reset()
	b.WriteString("\x1b[?2026h\x1b[?25l")
	full := r.prev == nil || r.prev.W != f.W || r.prev.H != f.H
	if full {
		b.WriteString("\x1b[0m\x1b[H\x1b[2J")
		r.styleKnown = true
		r.style = Style{}
	} else {
		r.styleKnown = false
	}
	r.curX, r.curY = -1, -1

	for y := 0; y < f.H; y++ {
		for x := 0; x < f.W; x++ {
			c := f.Cells[y*f.W+x]
			if c.Width == 0 {
				continue // spacer for a wide character
			}
			if !full {
				p := r.prev.Cells[y*f.W+x]
				same := p == c
				if same && c.Width == 2 && x+1 < f.W {
					// the spacer half may have been overwritten
					same = r.prev.Cells[y*f.W+x+1].Width == 0
				}
				if same {
					continue
				}
			} else if c == blank {
				continue // the screen was just cleared
			}
			r.moveTo(x, y)
			r.setStyle(c.Style)
			b.WriteString(c.Text)
			r.curX += int(c.Width)
		}
	}

	b.WriteString("\x1b[0m")
	cur := f.Cursor
	if cur.Visible && cur.X >= 0 && cur.Y >= 0 && cur.X < f.W && cur.Y < f.H {
		b.WriteString("\x1b[")
		b.WriteString(strconv.Itoa(cur.Y + 1))
		b.WriteByte(';')
		b.WriteString(strconv.Itoa(cur.X + 1))
		b.WriteByte('H')
		b.WriteString("\x1b[")
		b.WriteString(strconv.Itoa(int(cur.Shape)))
		b.WriteString(" q\x1b[?25h")
	}
	b.WriteString("\x1b[?2026l")

	r.prev = f
	_, err := r.out.Write(b.Bytes())
	return err
}

func (r *Renderer) moveTo(x, y int) {
	if r.curX == x && r.curY == y {
		return
	}
	b := &r.buf
	b.WriteString("\x1b[")
	b.WriteString(strconv.Itoa(y + 1))
	b.WriteByte(';')
	b.WriteString(strconv.Itoa(x + 1))
	b.WriteByte('H')
	r.curX, r.curY = x, y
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
			b.WriteString(strconv.Itoa(base + int(c.V)))
		case c.V < 16:
			b.WriteByte(';')
			b.WriteString(strconv.Itoa(bright + int(c.V) - 8))
		default:
			b.WriteString(";" + ext + ";5;")
			b.WriteString(strconv.Itoa(int(c.V)))
		}
	case ColorRGB:
		if r.Truecolor {
			b.WriteString(";" + ext + ";2;")
			b.WriteString(strconv.Itoa(int(c.V >> 16 & 0xff)))
			b.WriteByte(';')
			b.WriteString(strconv.Itoa(int(c.V >> 8 & 0xff)))
			b.WriteByte(';')
			b.WriteString(strconv.Itoa(int(c.V & 0xff)))
		} else {
			b.WriteString(";" + ext + ";5;")
			b.WriteString(strconv.Itoa(rgbTo256(c.V)))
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
