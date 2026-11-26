package render

import (
	"go.mitchellh.com/libghostty"
)

// PaneDrawer copies a libghostty render state into a frame. It keeps its
// iterators between frames to avoid reallocating them.
type PaneDrawer struct {
	rows  *libghostty.RenderStateRowIterator
	cells *libghostty.RenderStateRowCells
	gbuf  []uint32
	tbuf  []byte
}

// NewPaneDrawer allocates a drawer.
func NewPaneDrawer() (*PaneDrawer, error) {
	ri, err := libghostty.NewRenderStateRowIterator()
	if err != nil {
		return nil, err
	}
	rc, err := libghostty.NewRenderStateRowCells()
	if err != nil {
		ri.Close()
		return nil, err
	}
	return &PaneDrawer{rows: ri, cells: rc}, nil
}

// Close frees the drawer.
func (d *PaneDrawer) Close() {
	d.rows.Close()
	d.cells.Close()
}

// Draw copies the viewport of rs into f at (x0, y0), clipped to w×h cells.
// Cells of the rectangle that the terminal doesn't cover are left blank. If
// focused, it returns the cursor position in frame coordinates.
func (d *PaneDrawer) Draw(f *Frame, rs *libghostty.RenderState, x0, y0, w, h int, focused bool) (Cursor, error) {
	f.Fill(x0, y0, w, h, blank)
	if err := rs.RowIterator(d.rows); err != nil {
		return Cursor{}, err
	}
	y := 0
	for d.rows.Next() && y < h {
		if err := d.rows.Cells(d.cells); err != nil {
			return Cursor{}, err
		}
		x := 0
		for d.cells.Next() && x < w {
			c, err := d.cell()
			if err != nil {
				return Cursor{}, err
			}
			if c.Width != 0 {
				if c.Width == 2 && x+1 >= w {
					c = Cell{Text: " ", Width: 1, Style: c.Style}
				}
				f.Set(x0+x, y0+y, c)
			}
			x++
		}
		y++
	}
	_ = d.rows.SetDirty(false)

	var cur Cursor
	if focused {
		c, err := rs.Cursor()
		if err == nil && c.ViewportHasValue && int(c.ViewportX) < w && int(c.ViewportY) < h {
			cur = Cursor{X: x0 + int(c.ViewportX), Y: y0 + int(c.ViewportY), Visible: c.Visible, Shape: shape(c.VisualStyle, c.Blinking)}
		}
	}
	return cur, nil
}

func (d *PaneDrawer) cell() (Cell, error) {
	raw, err := d.cells.Raw()
	if err != nil {
		return Cell{}, err
	}
	wide, err := raw.Wide()
	if err != nil {
		return Cell{}, err
	}
	c := Cell{Width: 1}
	switch wide {
	case libghostty.CellWideWide:
		c.Width = 2
	case libghostty.CellWideSpacerTail:
		return Cell{Width: 0}, nil
	case libghostty.CellWideSpacerHead:
		c.Text = " "
	}

	d.gbuf, err = d.cells.GraphemesInto(d.gbuf[:0])
	if err != nil {
		return Cell{}, err
	}
	if len(d.gbuf) == 0 {
		c.Text = " "
	} else if c.Text == "" {
		d.tbuf = d.tbuf[:0]
		for _, cp := range d.gbuf {
			d.tbuf = append(d.tbuf, string(rune(cp))...)
		}
		c.Text = string(d.tbuf)
	}

	st, err := d.cells.Style()
	if err != nil {
		return Cell{}, err
	}
	if st != nil && !st.IsDefault() {
		c.Style = convertStyle(st)
	}
	return c, nil
}

func convertStyle(st *libghostty.Style) Style {
	var s Style
	s.Fg = convertColor(st.FgColor())
	s.Bg = convertColor(st.BgColor())
	flags := []struct {
		on bool
		a  Attr
	}{
		{st.Bold(), AttrBold}, {st.Faint(), AttrFaint}, {st.Italic(), AttrItalic},
		{st.Underline() != libghostty.UnderlineNone, AttrUnderline},
		{st.Blink(), AttrBlink}, {st.Inverse(), AttrInverse}, {st.Invisible(), AttrInvisible},
		{st.Strikethrough(), AttrStrike}, {st.Overline(), AttrOverline},
	}
	for _, fl := range flags {
		if fl.on {
			s.Attrs |= fl.a
		}
	}
	return s
}

func convertColor(c libghostty.StyleColor) Color {
	switch c.Tag {
	case libghostty.StyleColorPalette:
		return Color{Kind: ColorPalette, V: uint32(c.Palette)}
	case libghostty.StyleColorRGB:
		return Color{Kind: ColorRGB, V: uint32(c.RGB.R)<<16 | uint32(c.RGB.G)<<8 | uint32(c.RGB.B)}
	}
	return Color{}
}

func shape(s libghostty.CursorStyle, blink bool) CursorShape {
	var n CursorShape
	switch s {
	case libghostty.CursorStyleUnderline:
		n = 3
	case libghostty.CursorStyleBar:
		n = 5
	default:
		n = 1
	}
	if !blink {
		n++
	}
	return n
}
