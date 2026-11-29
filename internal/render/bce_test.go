package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.mitchellh.com/libghostty"
)

// Background colour erase: erasing, inserting, deleting and scrolling with
// a background colour set leave cells that hold the colour alone, with no
// text (content tags BG_COLOR_PALETTE and BG_COLOR_RGB). PaneDrawer draws
// them as blanks of that background, and the outer terminal must show
// what the pane holds.

// rawCell is a cell of a libghostty terminal as the terminal holds it,
// read through GridRef, not PaneDrawer: its content tag, its text ("" for
// none) and how it looks: a text or empty cell's style, a background-only
// cell's colour as its background.
type rawCell struct {
	tag   libghostty.CellContentTag
	text  string
	wide  libghostty.CellWide
	style Style
}

// rawCells reads the w×h viewport of term. A background-only cell must
// carry nothing but its colour: no style, no hyperlink.
func rawCells(t *testing.T, term *libghostty.Terminal, w, h int) []rawCell {
	t.Helper()
	cells := make([]rawCell, 0, w*h)
	for y := range h {
		for x := range w {
			ref, err := term.GridRef(libghostty.Point{Tag: libghostty.PointTagViewport, X: uint16(x), Y: uint32(y)})
			if err != nil {
				t.Fatalf("cell %d,%d: %v", x, y, err)
			}
			c, err := ref.Cell()
			if err != nil {
				t.Fatal(err)
			}
			var rc rawCell
			if rc.tag, err = c.ContentTag(); err != nil {
				t.Fatal(err)
			}
			if rc.wide, err = c.Wide(); err != nil {
				t.Fatal(err)
			}
			g, err := ref.Graphemes()
			if err != nil {
				t.Fatal(err)
			}
			for _, cp := range g {
				rc.text += string(rune(cp))
			}
			switch rc.tag {
			case libghostty.CellContentBgColorPalette:
				p, err := c.ColorPalette()
				if err != nil {
					t.Fatal(err)
				}
				rc.style.Bg = Color{Kind: ColorPalette, V: uint32(p)}
			case libghostty.CellContentBgColorRGB:
				rgb, err := c.ColorRGB()
				if err != nil {
					t.Fatal(err)
				}
				rc.style.Bg = Color{Kind: ColorRGB, V: uint32(rgb.R)<<16 | uint32(rgb.G)<<8 | uint32(rgb.B)}
			default:
				st, err := ref.Style()
				if err != nil {
					t.Fatal(err)
				}
				if !st.IsDefault() {
					rc.style = convertStyle(st)
				}
			}
			if rc.tag == libghostty.CellContentBgColorPalette || rc.tag == libghostty.CellContentBgColorRGB {
				sid, _ := c.StyleID()
				link, _ := c.HasHyperlink()
				if sid != 0 || link || rc.text != "" || rc.wide != libghostty.CellWideNarrow {
					t.Errorf("cell %d,%d: background-only, with style %d, link %v, text %q, wide %v", x, y, sid, link, rc.text, rc.wide)
				}
			}
			cells = append(cells, rc)
		}
	}
	return cells
}

// look is what a cell shows: its text, a blank for none, and its style.
func (c rawCell) look() string {
	text := c.text
	if text == "" {
		text = " "
	}
	return fmt.Sprintf("%+q %v", text, c.style)
}

// bgRows describes the backgrounds of f, a row to a string, a cell to a
// character: '.' the default, '0' to '9' a palette colour below 10, 'C'
// palette 12, 'P' palette 200, 'R' RGB 0a141e, '_' a wide character's
// spacer, '?' anything else.
func bgRows(f *Frame) []string {
	var rows []string
	for y := range f.H {
		var b strings.Builder
		for x := range f.W {
			c := f.At(x, y)
			bg := c.Style.Bg
			switch {
			case c.Width == 0:
				b.WriteByte('_')
			case bg.Kind == ColorDefault:
				b.WriteByte('.')
			case bg.Kind == ColorPalette && bg.V < 10:
				b.WriteByte(byte('0' + bg.V))
			case bg == Color{Kind: ColorPalette, V: 12}:
				b.WriteByte('C')
			case bg == Color{Kind: ColorPalette, V: 200}:
				b.WriteByte('P')
			case bg == Color{Kind: ColorRGB, V: 0x0a141e}:
				b.WriteByte('R')
			default:
				b.WriteByte('?')
			}
		}
		rows = append(rows, b.String())
	}
	return rows
}

// drawnAsHeld fails unless every cell of f, drawn by PaneDrawer from
// term, shows what term holds (rawCells), but for wide spacers.
func drawnAsHeld(t *testing.T, f *Frame, term *libghostty.Terminal) {
	t.Helper()
	raw := rawCells(t, term, f.W, f.H)
	for i, c := range f.Cells {
		if c.Width == 0 {
			continue
		}
		want := raw[i].look()
		if raw[i].wide == libghostty.CellWideSpacerHead {
			want = rawCell{style: raw[i].style}.look()
		}
		if got := (rawCell{text: c.Text, style: c.Style}).look(); got != want {
			t.Errorf("cell %d,%d: drawn %s, held %s", i%f.W, i/f.W, got, want)
		}
	}
}

// bceCases are panes left holding background-only cells, and the
// backgrounds PaneDrawer must draw (bgRows). 5×3 unless w is set.
var bceCases = []struct {
	name string
	w, h int
	seq  string
	want []string
}{
	{"EL 0", 0, 0, "abc\x1b[44m\x1b[K", []string{"...44", ".....", "....."}},
	{"EL 1", 0, 0, "abcd\x1b[3G\x1b[44m\x1b[1K", []string{"444..", ".....", "....."}},
	{"EL 2", 0, 0, "ab\x1b[44m\x1b[2K", []string{"44444", ".....", "....."}},
	{"ED 0", 0, 0, "\x1b[2;3H\x1b[44m\x1b[J", []string{".....", "..444", "44444"}},
	{"ED 1", 0, 0, "\x1b[2;3H\x1b[44m\x1b[1J", []string{"44444", "444..", "....."}},
	{"ED 2", 0, 0, "x\x1b[44m\x1b[2J", []string{"44444", "44444", "44444"}},
	{"ECH", 0, 0, "ab\x1b[44m\x1b[2X", []string{"..44.", ".....", "....."}},
	{"ICH", 0, 0, "abcd\x1b[1G\x1b[44m\x1b[2@", []string{"44...", ".....", "....."}},
	{"DCH", 0, 0, "abcd\x1b[1G\x1b[44m\x1b[2P", []string{"...44", ".....", "....."}},
	{"IL", 0, 0, "a\r\nb\x1b[44m\x1b[H\x1b[L", []string{"44444", ".....", "....."}},
	{"DL", 0, 0, "a\r\nb\x1b[44m\x1b[H\x1b[M", []string{".....", ".....", "44444"}},
	{"SU", 0, 0, "a\r\nb\x1b[44m\x1b[S", []string{".....", ".....", "44444"}},
	{"SD", 0, 0, "a\r\nb\x1b[44m\x1b[T", []string{"44444", ".....", "....."}},
	{"newline at the bottom", 0, 0, "\x1b[44m\r\n\r\n\r\n", []string{".....", ".....", "44444"}},
	{"scroll region", 0, 0, "\x1b[1;2r\x1b[44m\x1b[2;1H\n", []string{".....", "44444", "....."}},
	{"default after coloured", 0, 0, "\x1b[44m\x1b[2J\x1b[0m\x1b[K", []string{".....", "44444", "44444"}},
	{"palette 16", 0, 0, "\x1b[104m\x1b[2K", []string{"CCCCC", ".....", "....."}},
	{"palette 256", 0, 0, "\x1b[48;5;200m\x1b[2K", []string{"PPPPP", ".....", "....."}},
	{"RGB", 0, 0, "\x1b[48;2;10;20;30m\x1b[2J", []string{"RRRRR", "RRRRR", "RRRRR"}},
	{"RGB scrolled in", 0, 0, "\x1b[48;2;10;20;30m\r\n\r\n\r\n", []string{".....", ".....", "RRRRR"}},
	{"hyperlink and underline", 0, 0, "\x1b]8;;https://x\x1b\\\x1b[4;44m\x1b[2K\x1b]8;;\x1b\\", []string{"44444", ".....", "....."}},
	{"reverse", 0, 0, "\x1b[7m\x1b[2K", []string{".....", ".....", "....."}},
	{"reverse with a background", 0, 0, "\x1b[7;44m\x1b[2K", []string{"44444", ".....", "....."}},
	{"reverse text", 0, 0, "\x1b[7;31;44mab\x1b[K", []string{"44444", ".....", "....."}},
	{"alternate screen", 0, 0, "\x1b[?1049h\x1b[44m\x1b[2J", []string{"44444", "44444", "44444"}},
	{"vim", 6, 3, "\x1b[?1049h\x1b[44m\x1b[2J\x1b[H\x1b[37mtext\x1b[K\r\n~\x1b[K\r\n:q!\x1b[K\x1b[0m", []string{"444444", "444444", "444444"}},
	{"wide then erased", 0, 0, "\x1b[44m日\x1b[K", []string{"4_444", ".....", "....."}},
	{"wide wrapped, its spacer head styled", 5, 2, "\x1b[4;44mabcd日\x1b[0m", []string{"44444", "4_..."}},
	{"wide over coloured", 0, 0, "\x1b[44m\x1b[2K\x1b[0m日", []string{"._444", ".....", "....."}},
	{"status bar", 10, 2, "\x1b[42mstatus\x1b[K\x1b[0m\r\n$ ", []string{"2222222222", ".........."}},
}

// caseSize is a bceCases entry's size.
func caseSize(w, h int) (int, int) {
	if w == 0 {
		return 5, 3
	}
	return w, h
}

// TestContentTags checks that PaneDrawer handles every content tag the
// binding defines (the C library's own list, from TypeJSON, must be the
// constants below and no more: a new tag fails here until emptyBg and
// this list handle it), and draws a real cell of each.
func TestContentTags(t *testing.T) {
	handled := map[libghostty.CellContentTag]string{
		libghostty.CellContentCodepoint:         "CODEPOINT",
		libghostty.CellContentCodepointGrapheme: "CODEPOINT_GRAPHEME",
		libghostty.CellContentBgColorPalette:    "BG_COLOR_PALETTE",
		libghostty.CellContentBgColorRGB:        "BG_COLOR_RGB",
	}
	var types struct {
		Types map[string]json.RawMessage `json:"types"`
	}
	if err := json.Unmarshal([]byte(libghostty.TypeJSON()), &types); err != nil {
		t.Fatal(err)
	}
	var enum struct {
		Kind   string           `json:"kind"`
		Values map[string]int64 `json:"values"`
	}
	if err := json.Unmarshal(types.Types["GhosttyCellContentTag"], &enum); err != nil || enum.Kind != "enum" || len(enum.Values) == 0 {
		t.Fatalf("no GhosttyCellContentTag enum in TypeJSON: %+v", enum)
	}
	for name, v := range enum.Values {
		if name == "TAG_MAX_VALUE" {
			continue // the sentinel that sizes the enum
		}
		if h, ok := handled[libghostty.CellContentTag(v)]; !ok || h != name {
			t.Errorf("libghostty defines content tag %s = %d, which PaneDrawer doesn't handle (emptyBg)", name, v)
		}
	}
	for tag, name := range handled {
		if v, ok := enum.Values[name]; !ok || libghostty.CellContentTag(v) != tag {
			t.Errorf("binding constant %s = %d, library %d (%v)", name, tag, v, ok)
		}
	}

	// A real cell of each tag, and what is drawn of it.
	d := newDrawer(t)
	for _, tc := range []struct {
		seq  string
		tag  libghostty.CellContentTag
		want Cell
	}{
		{"\x1b[31ma", libghostty.CellContentCodepoint, Cell{Text: "a", Width: 1, Style: Style{Fg: Color{ColorPalette, 1}}}},
		{"\x1b[4m\x1b[44m\x1b[0m", libghostty.CellContentCodepoint, blank}, // empty
		{"\x1b[?2027h\x1b[32me\u0301", libghostty.CellContentCodepointGrapheme, Cell{Text: "e\u0301", Width: 1, Style: Style{Fg: Color{ColorPalette, 2}}}},
		{"\x1b[45m\x1b[K", libghostty.CellContentBgColorPalette, Cell{Text: " ", Width: 1, Style: Style{Bg: Color{ColorPalette, 5}}}},
		{"\x1b[48;5;123m\x1b[K", libghostty.CellContentBgColorPalette, Cell{Text: " ", Width: 1, Style: Style{Bg: Color{ColorPalette, 123}}}},
		{"\x1b[48;2;1;2;3m\x1b[K", libghostty.CellContentBgColorRGB, Cell{Text: " ", Width: 1, Style: Style{Bg: Color{ColorRGB, 0x010203}}}},
	} {
		term := paneTerm(t, 3, 1, tc.seq)
		if raw := rawCells(t, term, 3, 1); raw[0].tag != tc.tag {
			t.Errorf("%+q: tag %d, want %d", tc.seq, raw[0].tag, tc.tag)
		}
		if got := drawPane(t, d, term, 3, 1, "p").At(0, 0); got != tc.want {
			t.Errorf("%+q: drawn %+v, want %+v", tc.seq, got, tc.want)
		}
	}
}

// PaneDrawer draws the background of each background-only cell, as a
// palette index or RGB as the pane holds it, and every cell as the
// terminal holds it.
func TestPaneBackgroundOnly(t *testing.T) {
	d := newDrawer(t)
	for _, tc := range bceCases {
		t.Run(tc.name, func(t *testing.T) {
			w, h := caseSize(tc.w, tc.h)
			term := paneTerm(t, w, h, tc.seq)
			f := drawPane(t, d, term, w, h, "p")
			if got := bgRows(f); !slices.Equal(got, tc.want) {
				t.Errorf("backgrounds %q, want %q", got, tc.want)
			}
			drawnAsHeld(t, f, term)
			for i, c := range f.Cells {
				if c.Link != nil {
					t.Errorf("cell %d: link %q", i, c.Link.uri)
				}
			}
		})
	}
	// Erased cells carry their colour alone: no underline, no reverse.
	term := paneTerm(t, 3, 1, "\x1b]8;;https://x\x1b\\\x1b[4;7;44m\x1b[2K")
	if c := drawPane(t, d, term, 3, 1, "p").At(1, 0); c != (Cell{Text: " ", Width: 1, Style: Style{Bg: Color{ColorPalette, 4}}}) {
		t.Errorf("erased under a link, underline and reverse: %+v", c)
	}
}

// Resizing: cells a grown terminal adds have the default background,
// background-only cells kept keep theirs.
func TestPaneBackgroundOnlyResize(t *testing.T) {
	d := newDrawer(t)
	term := paneTerm(t, 5, 3, "\x1b[44m\x1b[2J")
	if err := term.Resize(8, 4, 0, 0); err != nil {
		t.Fatal(err)
	}
	f := drawPane(t, d, term, 8, 4, "p")
	if got, want := bgRows(f), []string{"44444...", "44444...", "44444...", "........"}; !slices.Equal(got, want) {
		t.Errorf("grown: %q, want %q", got, want)
	}
	drawnAsHeld(t, f, term)
	if err := term.Resize(3, 2, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := term.Resize(6, 3, 0, 0); err != nil {
		t.Fatal(err)
	}
	f = drawPane(t, d, term, 6, 3, "p")
	drawnAsHeld(t, f, term)
	if got := bgRows(f); !strings.Contains(strings.Join(got, ""), "444") {
		t.Errorf("shrunk and grown: %q", got)
	}
}

// reduced is st as the renderer writes it with Truecolor off: RGB colours
// reduced to the 256-colour palette.
func reduced(st Style) Style {
	for _, c := range []*Color{&st.Fg, &st.Bg} {
		if c.Kind == ColorRGB {
			*c = Color{Kind: ColorPalette, V: uint32(rgbTo256(c.V))}
		}
	}
	return st
}

// outerRaw draws frames in turn with one renderer, feeds all it wrote
// to a libghostty terminal standing in for the outer one (autowrap off,
// as Enter leaves it), and returns that terminal's cells, read raw, and
// what the last Draw wrote.
func outerRaw(t *testing.T, truecolor bool, frames ...*Frame) ([]rawCell, []byte) {
	t.Helper()
	var out bytes.Buffer
	r := New(&out)
	r.Truecolor = truecolor
	last := 0
	for _, f := range frames {
		last = out.Len()
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
	}
	f := frames[len(frames)-1]
	term := scanTerm(t, f.W, f.H, "\x1b[?7l"+out.String())
	defer term.Close()
	return rawCells(t, term, f.W, f.H), out.Bytes()[last:]
}

// outerShowsPane fails unless the outer terminal's cells look as the
// pane's (rawCells of both), RGB reduced unless truecolor.
func outerShowsPane(t *testing.T, outer, pane []rawCell, w int, truecolor bool, wrote []byte) {
	t.Helper()
	for i := range pane {
		if pane[i].wide == libghostty.CellWideSpacerTail {
			continue
		}
		want := pane[i]
		if !truecolor {
			want.style = reduced(want.style)
		}
		if outer[i].look() != want.look() {
			t.Errorf("cell %d,%d: outer shows %s, pane holds %s\n%q", i%w, i/w, outer[i].look(), want.look(), wrote)
			return
		}
	}
}

// End to end: a pane holding background-only cells, drawn, written and
// replayed into a second libghostty terminal as the outer one, looks the
// same there, cell for cell, as a full redraw and as a diff over other
// screens, with truecolor on and off.
func TestOuterBackgroundOnly(t *testing.T) {
	d := newDrawer(t)
	for _, tc := range bceCases {
		t.Run(tc.name, func(t *testing.T) {
			w, h := caseSize(tc.w, tc.h)
			term := paneTerm(t, w, h, tc.seq)
			pane := rawCells(t, term, w, h)
			f := drawPane(t, d, term, w, h, "p")
			befores := map[string]*Frame{
				"blank":  NewFrame(w, h),
				"green":  drawPane(t, d, paneTerm(t, w, h, "\x1b[42m\x1b[2J"), w, h, "q"),
				"text":   drawPane(t, d, paneTerm(t, w, h, "\x1b[44mxxxxxxxxxx\x1b[0myyyyyyyyyy\x1b[45mzzzzzzzzzz"), w, h, "q"),
				"RGB":    drawPane(t, d, paneTerm(t, w, h, "\x1b[48;2;10;20;31m\x1b[2J"), w, h, "q"),
				"itself": f,
			}
			for _, tcol := range []bool{false, true} {
				outer, wrote := outerRaw(t, tcol, f)
				outerShowsPane(t, outer, pane, w, tcol, wrote)
				for name, before := range befores {
					outer, wrote := outerRaw(t, tcol, before, f)
					t.Run(name, func(t *testing.T) { outerShowsPane(t, outer, pane, w, tcol, wrote) })
				}
			}
		})
	}
}

// The cursor's cell keeps its background; the cursor is placed on it.
func TestOuterBackgroundOnlyCursor(t *testing.T) {
	d := newDrawer(t)
	term := paneTerm(t, 5, 3, "\x1b[44m\x1b[2J\x1b[2;3H")
	rs, err := libghostty.NewRenderState()
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	if err := rs.Update(term); err != nil {
		t.Fatal(err)
	}
	f := NewFrame(5, 3)
	cur, err := d.Draw(f, rs, 0, 0, 5, 3, true, Links{})
	if err != nil {
		t.Fatal(err)
	}
	if cur.X != 2 || cur.Y != 1 || !cur.Visible {
		t.Fatalf("cursor %+v", cur)
	}
	f.Cursor = cur
	if c := f.At(2, 1); c.Style.Bg != (Color{ColorPalette, 4}) {
		t.Errorf("cursor cell %+v", c)
	}
	outer, wrote := outerRaw(t, true, f)
	outerShowsPane(t, outer, rawCells(t, term, 5, 3), 5, true, wrote)
	if !bytes.HasSuffix(wrote, []byte("\x1b[2;3H\x1b[2 q\x1b[?25h\x1b[?2026l")) {
		t.Errorf("cursor not placed: %q", wrote)
	}
}

// What is drawn over a pane (an overlay, the status line, Fill) replaces
// its background-only cells, and the outer terminal shows the frame.
func TestOuterBackgroundOnlyOverlay(t *testing.T) {
	d := newDrawer(t)
	term := paneTerm(t, 8, 3, "\x1b[44m\x1b[2J")
	f := drawPane(t, d, term, 8, 3, "p")
	f.Fill(1, 1, 3, 1, blank)
	f.Text(5, 2, "st", Style{Fg: Color{ColorPalette, 3}})
	if got, want := bgRows(f), []string{"44444444", "4...4444", "44444..4"}; !slices.Equal(got, want) {
		t.Errorf("frame %q, want %q", got, want)
	}
	outer, wrote := outerRaw(t, false, NewFrame(8, 3), drawPane(t, d, term, 8, 3, "p"), f)
	for i, c := range f.Cells {
		if want := (rawCell{text: c.Text, style: c.Style}).look(); outer[i].look() != want {
			t.Errorf("cell %d,%d: outer %s, frame %s\n%q", i%8, i/8, outer[i].look(), want, wrote)
		}
	}
}

// A background-only blank is a cell of its own in the diff: unlike the
// default blank and unlike a blank of another colour, so each change
// is written; and a full redraw writes it, though the default blank is
// skipped.
func TestDrawBackgroundOnlyDiff(t *testing.T) {
	bg := func(c Color) Cell { return Cell{Text: " ", Width: 1, Style: Style{Bg: c}} }
	blue, green, rgb := bg(Color{ColorPalette, 4}), bg(Color{ColorPalette, 2}), bg(Color{ColorRGB, 0x0a141e})
	if blue == blank || blue == green || blue == rgb {
		t.Fatal("coloured blanks compare equal")
	}
	frame := func(c Cell) *Frame {
		f := NewFrame(4, 1)
		f.Set(1, 0, c)
		return f
	}
	var frames []*Frame
	for _, c := range []Cell{blank, blue, green, rgb, blue, blank} {
		frames = append(frames, frame(c))
	}
	for _, tcol := range []bool{false, true} {
		for i := 1; i < len(frames); i++ {
			outer, wrote := outerRaw(t, tcol, frames[:i+1]...)
			want := frames[i].At(1, 0).Style
			if !tcol {
				want = reduced(want)
			}
			if got := outer[1].style; got != want {
				t.Errorf("truecolor %v, frame %d: outer %v, want %v\n%q", tcol, i, got, want, wrote)
			}
			if !bytes.Contains(wrote, []byte("\x1b[1;2H")) {
				t.Errorf("truecolor %v, frame %d: the cell not written: %q", tcol, i, wrote)
			}
		}
	}
	// Full redraws: the coloured blank written, the default ones skipped.
	var out bytes.Buffer
	if err := New(&out).Draw(frame(blue)); err != nil {
		t.Fatal(err)
	}
	if want := "\x1b[?2026h\x1b[?25l" + linkClose + "\x1b[0m\x1b[H\x1b[2J\x1b[1;2H\x1b[0;44m \x1b[0m\x1b[?2026l"; out.String() != want {
		t.Errorf("full redraw %q, want %q", out.String(), want)
	}
}

// An RGB background-only blank is written as any RGB colour: 48;2 with
// truecolor, else reduced to the 256-colour palette by rgbTo256.
func TestDrawBackgroundOnlyRGB(t *testing.T) {
	d := newDrawer(t)
	f := drawPane(t, d, paneTerm(t, 2, 1, "\x1b[48;2;10;20;30m\x1b[K"), 2, 1, "p")
	for _, tc := range []struct {
		truecolor bool
		sgr       string
	}{
		{true, "\x1b[0;48;2;10;20;30m  "},
		{false, fmt.Sprintf("\x1b[0;48;5;%dm  ", rgbTo256(0x0a141e))},
	} {
		var out bytes.Buffer
		r := New(&out)
		r.Truecolor = tc.truecolor
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), tc.sgr) {
			t.Errorf("truecolor %v: %q, want %q in it", tc.truecolor, out.String(), tc.sgr)
		}
	}
	if rgbTo256(0x0a141e) != 233 {
		t.Errorf("rgbTo256(0a141e) = %d", rgbTo256(0x0a141e))
	}
}

// A screen cleared blue is written as one SGR and a space per cell, a
// cursor move per row: no SGR per cell.
func TestDrawBackgroundOnlyRuns(t *testing.T) {
	d := newDrawer(t)
	for _, tc := range []struct {
		seq, sgr  string
		truecolor bool
	}{
		{"\x1b[44m\x1b[2J", "\x1b[0;44m", false},
		{"\x1b[48;2;10;20;30m\x1b[2J", "\x1b[0;48;2;10;20;30m", true},
		{"\x1b[48;2;10;20;30m\x1b[2J", "\x1b[0;48;5;233m", false},
	} {
		f := drawPane(t, d, paneTerm(t, benchW, benchH, tc.seq), benchW, benchH, "p")
		var out bytes.Buffer
		r := New(&out)
		r.Truecolor = tc.truecolor
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
		s := out.String()
		if n := strings.Count(s, "\x1b[0;"); n != 1 || !strings.Contains(s, tc.sgr) {
			t.Errorf("%+q: %d SGRs, want one, %+q", tc.seq, n, tc.sgr)
		}
		if n := strings.Count(s, " "); n != benchW*benchH {
			t.Errorf("%+q: %d spaces", tc.seq, n)
		}
		t.Logf("%+q, truecolor %v: a full %dx%d redraw writes %d bytes", tc.seq, tc.truecolor, benchW, benchH, len(s))
	}
}

// The last column: a cluster ending next to it is written over the row
// erased from there (CSI K), and the last cell, a background-only blank
// from the pane, is written again after it in its own colour.
func TestOuterBackgroundOnlyLastColumn(t *testing.T) {
	d := newDrawer(t)
	w := 6
	prevTerm := paneTerm(t, w, 1, "\x1b[?2027habcdx\x1b[44m\x1b[K")
	term := paneTerm(t, w, 1, "\x1b[?2027habcde\u0301\x1b[44m\x1b[K")
	prev, f := drawPane(t, d, prevTerm, w, 1, "p"), drawPane(t, d, term, w, 1, "p")
	if got := bgRows(f); got[0] != "....."+"4" {
		t.Fatalf("pane %q", got)
	}
	for _, tcol := range []bool{false, true} {
		outer, wrote := outerRaw(t, tcol, prev, f)
		if !bytes.Contains(wrote, []byte("\x1b[K")) {
			t.Errorf("no CSI K: %q", wrote)
		}
		outerShowsPane(t, outer, rawCells(t, term, w, 1), w, tcol, wrote)
	}
}

// equivScreen is a 64x60 screen of every kind of cell: background-only
// cells of each palette index 0 to 255 and of a spread of RGB values
// (ECH), EL, ED and scroll fills, text cells, styled text and blanks,
// graphemes, wide cells and their spacers, a spacer head, and linked
// cells.
func equivScreen() string {
	var b strings.Builder
	b.WriteString("\x1b[?2027h")
	for n := range 256 {
		fmt.Fprintf(&b, "\x1b[%d;%dH\x1b[48;5;%dm\x1b[X", n/64+1, n%64+1, n)
	}
	vs := []int{0, 1, 7, 8, 85, 127, 128, 170, 254, 255}
	k := 0
	for _, r := range vs {
		for _, g := range vs {
			for _, bl := range vs {
				fmt.Fprintf(&b, "\x1b[%d;%dH\x1b[48;2;%d;%d;%dm\x1b[X", 5+k/64+1, k%64+1, r, g, bl)
				k++
			}
		}
	}
	b.WriteString("\x1b[0m\x1b[22;1Htext \x1b[1;31;43mstyled\x1b[4;45m \x1b[0m é \U0001F468‍\U0001F469 \x1b[44m日本\x1b[K")
	b.WriteString("\x1b[23;1H\x1b]8;;https://x\x1b\\linked\x1b[46m\x1b[K\x1b]8;;\x1b\\")
	b.WriteString("\x1b[24;60H\x1b[0;42m\x1b[1K\x1b[25;1H\x1b[48;5;200mabcd\x1b[J")
	b.WriteString("\x1b[40;1H\x1b[0m" + strings.Repeat("x", 63) + "日")
	b.WriteString("\x1b[45;50r\x1b[45;1H\x1b[48;2;9;99;199m\x1b[2S\x1b[r\x1b[55;60r\x1b[60;1H\x1b[48;5;17m\n\n\x1b[r\x1b[0m")
	return b.String()
}

// The packed decode gives, for every cell of equivScreen, what the
// binding's getters give, field for field: the tag, and the palette
// index or r, g and b of a background-only cell. A libghostty that moved
// the bits but kept the names would fail here.
func TestPackedCellEquivalence(t *testing.T) {
	l := packedCell()
	if !l.ok {
		t.Fatalf("libghostty's cell layout not understood: %+v", l)
	}
	if d := newDrawer(t); !d.layout.ok {
		t.Fatal("NewPaneDrawer doesn't use the packed layout")
	}
	checkEquivalent(t, l, func(err error) { t.Error(err) })
}

// checkEquivalent compares l's decode of every cell of equivScreen with
// the getters, reporting each difference, and fails unless it saw every
// tag, every palette index and every RGB value of the screen.
func checkEquivalent(t *testing.T, l cellLayout, report func(error)) {
	t.Helper()
	const w, h = 64, 60
	term := paneTerm(t, w, h, equivScreen())
	tags := map[libghostty.CellContentTag]int{}
	palette := map[uint8]bool{}
	rgbs := map[libghostty.ColorRGB]bool{}
	for y := range h {
		for x := range w {
			ref, err := term.GridRef(libghostty.Point{Tag: libghostty.PointTagViewport, X: uint16(x), Y: uint32(y)})
			if err != nil {
				t.Fatal(err)
			}
			c, err := ref.Cell()
			if err != nil {
				t.Fatal(err)
			}
			v := c.PackedValue()
			tag, err := c.ContentTag()
			if err != nil {
				t.Fatal(err)
			}
			tags[tag]++
			if got := libghostty.CellContentTag(l.tag.get(v)); got != tag {
				report(fmt.Errorf("%d,%d: tag %d, getter %d", x, y, got, tag))
			}
			switch tag {
			case libghostty.CellContentBgColorPalette:
				p, err := c.ColorPalette()
				if err != nil {
					t.Fatal(err)
				}
				palette[p] = true
				if l.index.get(v) != uint64(p) {
					report(fmt.Errorf("%d,%d: palette %d, getter %d", x, y, l.index.get(v), p))
				}
			case libghostty.CellContentBgColorRGB:
				rgb, err := c.ColorRGB()
				if err != nil {
					t.Fatal(err)
				}
				rgbs[rgb] = true
				if l.red.get(v) != uint64(rgb.R) || l.grn.get(v) != uint64(rgb.G) || l.blu.get(v) != uint64(rgb.B) {
					report(fmt.Errorf("%d,%d: rgb %d %d %d, getter %+v", x, y, l.red.get(v), l.grn.get(v), l.blu.get(v), rgb))
				}
			}
		}
	}
	if len(tags) != 4 || len(palette) != 256 || len(rgbs) < 1000 {
		t.Fatalf("the screen holds tags %v, %d palette indexes, %d RGB values", tags, len(palette), len(rgbs))
	}
}

// The equivalence check fails for a layout whose bits are moved.
func TestPackedCellEquivalenceShifted(t *testing.T) {
	l := packedCell()
	for name, bad := range map[string]cellLayout{
		"tag":   func() cellLayout { b := l; b.tag.lsb++; return b }(),
		"index": func() cellLayout { b := l; b.index.lsb++; return b }(),
		"green": func() cellLayout { b := l; b.grn.lsb += 8; return b }(),
	} {
		n := 0
		checkEquivalent(t, bad, func(error) { n++ })
		if n == 0 {
			t.Errorf("%s moved: no difference found", name)
		}
	}
}

// A description this code doesn't understand is refused: another schema
// version, missing parts, renumbered tags, wider fields, and positions
// that wrap past 64 bits.
func TestPackedCellLayoutRefused(t *testing.T) {
	doc := libghostty.TypeJSON()
	if !parseCellLayout(doc).ok || parseCellLayout(doc) != packedCell() {
		t.Fatal("this libghostty's layout is refused")
	}
	for name, bad := range map[string]string{
		"empty":                 "",
		"schema 2":              strings.Replace(doc, `"schema":1,`, `"schema":2,`, 1),
		"no schema":             strings.Replace(doc, `"schema":1,`, ``, 1),
		"no cell":               strings.Replace(doc, `"GhosttyCell":`, `"GhosttyCellX":`, 1),
		"renumbered":            strings.Replace(doc, `"BG_COLOR_RGB":3`, `"BG_COLOR_RGB":4`, 1),
		"wide index":            strings.Replace(doc, `"index":{"lsb":0,"width":8`, `"index":{"lsb":0,"width":9`, 1),
		"no RGB arm":            strings.Replace(doc, `"BG_COLOR_RGB":{`, `"BG_COLOR_RGBX":{`, 1),
		"not packed":            strings.Replace(doc, `"GhosttyCell":{"kind":"packed"`, `"GhosttyCell":{"kind":"struct"`, 1),
		"tag lsb wraps":         strings.Replace(doc, `"content_tag":{"lsb":0,`, `"content_tag":{"lsb":18446744073709551615,`, 1),
		"content lsb wraps":     strings.Replace(doc, `"content":{"lsb":2,`, `"content":{"lsb":18446744073709551615,`, 1),
		"index lsb wraps":       strings.Replace(doc, `"index":{"lsb":0,`, `"index":{"lsb":18446744073709551608,`, 1),
		"content past 64":       strings.Replace(doc, `"content":{"lsb":2,"width":24`, `"content":{"lsb":2,"width":63`, 1),
		"content width wraps":   strings.Replace(doc, `"content":{"lsb":2,"width":24`, `"content":{"lsb":2,"width":18446744073709551614`, 1),
		"blue past the content": strings.Replace(doc, `"b":{"lsb":16,`, `"b":{"lsb":20,`, 1),
		"tag of 1 bit":          strings.Replace(doc, `"content_tag":{"lsb":0,"width":2`, `"content_tag":{"lsb":0,"width":1`, 1),
		"tag of 0 bits":         strings.Replace(doc, `"content_tag":{"lsb":0,"width":2`, `"content_tag":{"lsb":0,"width":0`, 1),
		"tag of 32 bits":        strings.Replace(doc, `"content_tag":{"lsb":0,"width":2`, `"content_tag":{"lsb":26,"width":32`, 1),
		"content over the tag":  strings.Replace(doc, `"content":{"lsb":2,`, `"content":{"lsb":0,`, 1),
		"red over green":        strings.Replace(doc, `"r":{"lsb":0,`, `"r":{"lsb":2,`, 1),
		"union of another tag":  strings.Replace(doc, `"tag":"content_tag"`, `"tag":"wide"`, 1),
	} {
		if bad == doc {
			t.Errorf("%s: the document has no such text to change", name)
		}
		if l := parseCellLayout(bad); l.ok {
			t.Errorf("%s: understood as %+v", name, l)
		}
	}
}

// A layout not understood is logged once, however many drawers and
// cells use it; one understood isn't logged.
func TestPackedCellLayoutLogged(t *testing.T) {
	var logged []string
	old := layoutLog
	layoutLog = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	t.Cleanup(func() { layoutLog = old })

	good := newPackedCell(libghostty.TypeJSON)
	bad := newPackedCell(func() string { return strings.Replace(libghostty.TypeJSON(), `"schema":1,`, `"schema":2,`, 1) })
	for range 3 {
		if !good().ok || bad().ok {
			t.Fatal("layouts")
		}
	}
	d := newDrawer(t)
	d.layout = bad()
	for range 3 {
		drawPane(t, d, paneTerm(t, 20, 5, "\x1b[44m\x1b[2J"), 20, 5, "p")
		bad()
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "slower") {
		t.Errorf("logged %q, want one line", logged)
	}
}

// drawers returns a drawer reading cells through the packed layout and
// one forced to the getters.
func drawers(t *testing.T) (packed, getters *PaneDrawer) {
	packed, getters = newDrawer(t), newDrawer(t)
	getters.layout = cellLayout{}
	if !packed.layout.ok {
		t.Fatal("NewPaneDrawer doesn't use the packed layout")
	}
	return packed, getters
}

// Without the packed layout, the getters draw identical frames: every
// cell, link by URI, of every case and of equivScreen.
func TestPaneBackgroundOnlyGetters(t *testing.T) {
	packed, getters := drawers(t)
	screens := []struct {
		name string
		w, h int
		seq  string
	}{{"every kind of cell", 64, 60, equivScreen()}}
	for _, tc := range bceCases {
		w, h := caseSize(tc.w, tc.h)
		screens = append(screens, struct {
			name string
			w, h int
			seq  string
		}{tc.name, w, h, tc.seq})
	}
	for _, s := range screens {
		term := paneTerm(t, s.w, s.h, s.seq)
		a, b := drawPane(t, packed, term, s.w, s.h, "p"), drawPane(t, getters, term, s.w, s.h, "p")
		for i := range a.Cells {
			ca, cb := a.Cells[i], b.Cells[i]
			if uriOf(ca.Link) != uriOf(cb.Link) {
				t.Errorf("%s: cell %d,%d: link %q, getters %q", s.name, i%s.w, i/s.w, uriOf(ca.Link), uriOf(cb.Link))
			}
			ca.Link, cb.Link = nil, nil
			if ca != cb {
				t.Errorf("%s: cell %d,%d: packed %+v, getters %+v", s.name, i%s.w, i/s.w, ca, cb)
			}
		}
	}
}

// The packed layout costs an empty cell no allocation: an empty pane
// allocates no more than a pane of text, and less than the getters. The
// drawers read every row on every Draw (reread), as a Draw of rows that
// changed does: an unchanged row isn't read at all.
func TestPaneDrawAllocs(t *testing.T) {
	packed, getters := drawers(t)
	packed.reread, getters.reread = true, true
	allocs := func(d *PaneDrawer, seq string) float64 {
		term := paneTerm(t, 40, 10, seq)
		rs, err := libghostty.NewRenderState()
		if err != nil {
			t.Fatal(err)
		}
		defer rs.Close()
		if err := rs.Update(term); err != nil {
			t.Fatal(err)
		}
		f := NewFrame(40, 10)
		return testing.AllocsPerRun(5, func() {
			if _, err := d.Draw(f, rs, 0, 0, 40, 10, false, Links{}); err != nil {
				t.Fatal(err)
			}
		})
	}
	text := strings.Repeat("x", 400)
	empty, full, viaGetters := allocs(packed, ""), allocs(packed, text), allocs(getters, "")
	if empty > full || viaGetters <= empty {
		t.Errorf("allocations: empty pane %v, text pane %v, empty pane through the getters %v", empty, full, viaGetters)
	}
	if blue := allocs(packed, "\x1b[44m\x1b[2J"); blue > empty {
		t.Errorf("allocations: blue pane %v, empty %v", blue, empty)
	}
}
