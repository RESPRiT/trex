// Package render composites panes into a frame of cells and draws frames to
// the outer terminal, writing only the cells that changed since the last
// frame.
package render

// ColorKind says how a Color is specified.
type ColorKind uint8

const (
	ColorDefault ColorKind = iota
	ColorPalette
	ColorRGB
)

// Color is a cell color.
type Color struct {
	Kind ColorKind
	V    uint32 // palette index, or 0xRRGGBB
}

// Attr is a set of text attributes.
type Attr uint16

const (
	AttrBold Attr = 1 << iota
	AttrFaint
	AttrItalic
	AttrUnderline
	AttrBlink
	AttrInverse
	AttrInvisible
	AttrStrike
	AttrOverline
)

// Style is a cell's colors and attributes.
type Style struct {
	Fg, Bg Color
	Attrs  Attr
}

// Link is a hyperlink (OSC 8) over a run of cells. Only a PaneDrawer makes
// one, and its id and URI are safe to write as they are. Cells of one link
// share the *Link, so frames compare them by pointer.
type Link struct {
	id, uri string
	used    uint64 // the PaneDrawer Draw that last drew it
}

// Cell is one cell of a frame. A wide character occupies its cell (Width 2)
// and the next one, which holds a spacer (Width 0) that is never written.
type Cell struct {
	Text  string
	Width uint8
	Style Style
	Link  *Link // the cell's hyperlink, or nil
	// Fill marks a cell of a fill trex draws itself (the dots outside a
	// window another client sized), never a pane's: its width is trusted
	// (Renderer.uncertain) where the same character in a pane's text
	// isn't. It takes no room: it sits in Width's padding.
	Fill bool
}

var blank = Cell{Text: " ", Width: 1}

// CursorShape is the outer terminal's cursor shape (DECSCUSR values).
type CursorShape int

// Cursor is where the outer terminal's cursor goes after a frame.
type Cursor struct {
	X, Y    int
	Visible bool
	Shape   CursorShape // 0 = terminal default
}

// Frame is a full screen of cells.
type Frame struct {
	W, H   int
	Cells  []Cell
	Cursor Cursor
}

// Clear makes every cell of f blank and hides its cursor, as NewFrame
// returns it.
func (f *Frame) Clear() {
	for i := range f.Cells {
		f.Cells[i] = blank
	}
	f.Cursor = Cursor{}
}

// NewFrame returns a blank frame.
func NewFrame(w, h int) *Frame {
	f := &Frame{W: w, H: h, Cells: make([]Cell, w*h)}
	for i := range f.Cells {
		f.Cells[i] = blank
	}
	return f
}

// Set stores c at (x, y), ignoring writes outside the frame. A wide cell
// that doesn't fit is replaced by a space, with the same style and link.
//
// A wide character that the write cuts in half becomes a space, with its
// style and link, so no spacer is left without its character nor a
// character without its spacer (the renderer never writes a spacer, so
// either would leave a stale glyph on the outer terminal): writing over a
// spacer blanks the character left of it, and writing over a wide
// character's first cell (or, with a wide c, over the next cell's) blanks
// what is left of it on the right. Writing a spacer (Width 0) itself is
// a raw store: the caller puts it after its own wide character.
func (f *Frame) Set(x, y int, c Cell) {
	if x < 0 || y < 0 || x >= f.W || y >= f.H {
		return
	}
	if c.Width == 2 && x+1 >= f.W {
		c = Cell{Text: " ", Width: 1, Style: c.Style, Link: c.Link}
	}
	row := f.Cells[y*f.W : (y+1)*f.W]
	if c.Width != 0 {
		if row[x].Width == 0 && x > 0 && row[x-1].Width == 2 {
			row[x-1] = spaceFor(row[x-1])
		}
		end := x + 1 // the first cell after c
		if c.Width == 2 {
			end = x + 2
		}
		if end < f.W && row[end].Width == 0 && row[end-1].Width == 2 {
			row[end] = spaceFor(row[end-1])
		}
	}
	row[x] = c
	if c.Width == 2 {
		row[x+1] = Cell{Width: 0, Style: c.Style, Link: c.Link}
	}
}

// spaceFor is the space a cut wide character c leaves: c's style and link.
func spaceFor(c Cell) Cell {
	return Cell{Text: " ", Width: 1, Style: c.Style, Link: c.Link}
}

// leftOf returns the text of the cell left of cell i, which is in
// column x (the wide character, if that is a spacer), or "" in the first
// column.
func (f *Frame) leftOf(i, x int) string {
	if x == 0 {
		return ""
	}
	if i--; f.Cells[i].Width == 0 && x > 1 {
		i--
	}
	return f.Cells[i].Text
}

// At returns the cell at (x, y).
func (f *Frame) At(x, y int) Cell { return f.Cells[y*f.W+x] }

// Text writes s starting at (x, y) with style st, one cell per rune, and
// returns the column after the last rune written. A control character (C0
// U+0000-U+001F, DEL U+007F, or C1 U+0080-U+009F) is written as a space,
// so s can't put escape sequences on the outer terminal. Each byte of s
// that isn't valid UTF-8 is written as U+FFFD, as ranging over s gives.
func (f *Frame) Text(x, y int, s string, st Style) int {
	for _, r := range s {
		if x >= f.W {
			break
		}
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			r = ' '
		}
		f.Set(x, y, Cell{Text: string(r), Width: 1, Style: st})
		x++
	}
	return x
}

// Fill fills a rectangle with c, as Set would cell by cell.
func (f *Frame) Fill(x, y, w, h int, c Cell) {
	if c.Width != 1 {
		for j := y; j < y+h; j++ {
			for i := x; i < x+w; i++ {
				f.Set(i, j, c)
			}
		}
		return
	}
	// A narrow cell: Set's repairs matter only at the edges of each row,
	// since every cell between is overwritten.
	i0, i1 := max(x, 0), min(x+w, f.W)
	if i0 >= i1 {
		return
	}
	for j := max(y, 0); j < min(y+h, f.H); j++ {
		row := f.Cells[j*f.W : (j+1)*f.W]
		if i0 > 0 && row[i0].Width == 0 && row[i0-1].Width == 2 {
			row[i0-1] = spaceFor(row[i0-1])
		}
		if i1 < f.W && row[i1].Width == 0 && row[i1-1].Width == 2 {
			row[i1] = spaceFor(row[i1-1])
		}
		for i := i0; i < i1; i++ {
			row[i] = c
		}
	}
}
