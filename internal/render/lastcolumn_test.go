package render

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"go.mitchellh.com/libghostty"
)

// lastColumnKinds are cells of more than one code point, as a pane with
// grapheme clustering on stores them: one cell each, the flag's two
// regional indicators included. The four "filtered" ones are ones the
// filter changes (their override goes), so they are written by the
// changed-cell rule: a keycap and a heart with VS16 are wide with a
// narrow base. A kind with left has that cell before it: "a" and a
// joiner, which the pane doesn't join to a heart or a smiley with VS16
// (a joiner after a letter joins nothing), but extendsLeft, broader on
// purpose, says may join, so the heart is written by the joining rule.
// Only the narrow ones, e acute, 64 marks and filtered e acute, all a base
// and marks, can sit in the last column. Not here: a cell a pane with
// clustering off holds as 👨 ZWJ ZWJ (its 👩 printed in the next cell) is
// drawn as 👨 ZWJ: PaneDrawer reads all three code points, and the filter
// drops the second joiner, as it drops any joiner not directly after a
// visible character (appendCellText).
var lastColumnKinds = []struct{ name, text, left string }{
	{"family", "\U0001F468‍\U0001F469‍\U0001F467‍\U0001F466", ""},
	{"flag", "\U0001F1EF\U0001F1F5", ""},
	{"skin tone", "\U0001F44D\U0001F3FD", ""},
	{"e acute", "é", ""},
	{"64 marks", "e" + strings.Repeat("́", 64), ""},
	{"keycap", "1️⃣", ""},
	{"VS16", "❤️", ""},
	{"conjunct", "क्ष", ""},
	{"jamo", "각", ""},
	{"filtered family", "\U0001F468‍\U0001F469‍\U0001F467‍\U0001F466‮", ""},
	{"filtered keycap", "1️⃣‮", ""},
	{"filtered VS16", "❤️‮", ""},
	{"filtered e acute", "é‮", ""},
	{"VS16 after a ZWJ", "❤️", "a‍"},
	{"filtered VS16 after a ZWJ", "❤️‮", "a‍"},
	{"smiley VS16 after a ZWJ", "☺️", "a‍"},
}

// clusterWidths returns a function giving the width libghostty with
// clustering on gives s, as filtered, in a cell of its own.
func clusterWidths(t *testing.T, d *PaneDrawer) func(string) uint8 {
	widths := map[string]uint8{}
	return func(s string) uint8 {
		s = cellText(s)
		if w, ok := widths[s]; ok {
			return w
		}
		term := scanTerm(t, 4, 1, "\x1b[?2027h"+s)
		defer term.Close()
		f := drawPane(t, d, term, 4, 1, "w")
		if f.Cells[0].Text != s {
			t.Fatalf("%+q: libghostty stores %+q", s, f.Cells[0].Text)
		}
		widths[s] = f.Cells[0].Width
		return widths[s]
	}
}

// replay draws frames in turn with one renderer, feeds all it wrote to a
// libghostty terminal with autowrap off, as Enter leaves it, and grapheme
// clustering on or off, in 24-bit colour, and returns its screen,
// background-only cells included (see erasedBg), and what the last Draw
// wrote.
func replay(t *testing.T, d *PaneDrawer, on bool, frames ...*Frame) (*Frame, []byte) {
	t.Helper()
	var out bytes.Buffer
	r := New(&out)
	r.Truecolor = true
	last := 0
	for _, f := range frames {
		last = out.Len()
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
	}
	mode := "\x1b[?2027l"
	if on {
		mode = "\x1b[?2027h"
	}
	f := frames[len(frames)-1]
	term := scanTerm(t, f.W, f.H, "\x1b[?7l"+mode+out.String())
	defer term.Close()
	o := drawPane(t, d, term, f.W, f.H, "outer")
	erasedBg(t, term, o)
	return o, out.Bytes()[last:]
}

// erasedBg gives each cell of o, drawn from term, that holds only a
// background (what CSI K leaves with a background set) that background,
// as rawCells reads it from the terminal, not as PaneDrawer draws it.
func erasedBg(t *testing.T, term *libghostty.Terminal, o *Frame) {
	t.Helper()
	for i, rc := range rawCells(t, term, o.W, o.H) {
		if o.Cells[i].Width != 0 && (rc.tag == libghostty.CellContentBgColorPalette || rc.tag == libghostty.CellContentBgColorRGB) {
			o.Cells[i].Style.Bg = rc.style.Bg
		}
	}
}

// shownExactly fails unless cell j of o shows cell j of f exactly: its
// text as the filter leaves it (a blank for nothing), width, style and
// link.
func shownExactly(f, o *Frame, j int) error {
	c, g := f.Cells[j], o.Cells[j]
	want := cellText(c.Text)
	if want == "" {
		want = " "
	}
	if c.Width == 0 {
		want = g.Text
	}
	if g.Text != want || g.Width != c.Width || g.Style != c.Style || uriOf(g.Link) != uriOf(c.Link) {
		return fmt.Errorf("cell %d,%d %+q shows %+q, width %d (want %d), style %v (want %v), link %q (want %q)",
			j%f.W, j/f.W, c.Text, g.Text, g.Width, c.Width, g.Style, c.Style, uriOf(g.Link), uriOf(c.Link))
	}
	return nil
}

func uriOf(l *Link) string {
	if l == nil {
		return ""
	}
	return l.uri
}

// sentinelFrame returns a w×h frame whose rows hold text that no frame
// of the test changes, but for row y, which holds row.
func sentinelFrame(w, h, y int, row []Cell) *Frame {
	f := NewFrame(w, h)
	for j := range h {
		if j != y {
			f.Text(0, j, fmt.Sprintf("%d:SENTINEL-ROW-%[1]d-%[1]d-%[1]d-%[1]d", j), Style{})
		}
	}
	for x, c := range row {
		if c.Width != 0 {
			f.Set(x, y, c)
		}
	}
	return f
}

// lastColumnCheck replays prev (if not nil) and then f, which differs
// from it only in row y, on both oracles, and returns what the last Draw
// wrote. With clustering on, every cell of f shows exactly (so a diff
// shows what a full redraw does). With it off (a terminal that splits
// clusters), every row but y shows exactly: nothing wrapped or
// scrolled. If from isn't negative, so does row y left of column from,
// where the cluster starts; the last cell, if from is left of it, shows
// its own first code point first, in its style and link (all of it if
// it is one code point); and the cluster's cell starts with its first
// code point. A cluster in the last column must be a base and marks
// (code points of no width), and shows as splitLastColumn says, with the
// rest of row y exactly; any other cell there is an error, as there is
// no rule for it.
func lastColumnCheck(t *testing.T, d *PaneDrawer, prev, f *Frame, y, from int) ([]byte, error) {
	t.Helper()
	frames := []*Frame{f}
	if prev != nil {
		frames = []*Frame{prev, f}
	}
	o, written := replay(t, d, true, frames...)
	for j := range f.Cells {
		if err := shownExactly(f, o, j); err != nil {
			return nil, fmt.Errorf("clustering: %v\nrow %s\n%q", err, rowText(o, j/f.W), written)
		}
	}
	o, out := replay(t, d, false, frames...)
	w := f.W
	want := f
	if from == w-1 && from > 0 {
		s, ok := splitLastColumn(f, prev, y)
		if !ok {
			return nil, fmt.Errorf("no rule for last-column cell %+q", f.Cells[y*w+from].Text)
		}
		want, from = s, w // all of row y exactly, as s has it
	}
	for j, c := range f.Cells {
		x := j % w
		if j/w == y && from < 0 {
			continue
		}
		if j/w != y || x < from {
			if err := shownExactly(want, o, j); err != nil {
				return nil, fmt.Errorf("splitting: %v\nrow %s\n%q", err, rowText(o, j/w), out)
			}
			continue
		}
		if c.Width == 0 || x != from && x != w-1 {
			continue
		}
		g := o.Cells[j]
		first, _ := utf8.DecodeRuneInString(cellText(c.Text))
		if !strings.HasPrefix(g.Text, string(first)) || x == w-1 && x != from && (g.Style != c.Style || uriOf(g.Link) != uriOf(c.Link) ||
			utf8.RuneCountInString(cellText(c.Text)) == 1 && g.Text != cellText(c.Text)) {
			return nil, fmt.Errorf("splitting: cell %d,%d %+q shows %+q\nrow %s\n%q", x, y, c.Text, g.Text, rowText(o, y), out)
		}
	}
	return written, nil
}

// splitLastColumn returns f as a terminal that splits clusters shows it
// with autowrap off, after f is drawn over prev (nil for a full redraw;
// otherwise f itself, or a frame whose last cell in row y differs), if
// the cell in the last column of row y is a base and marks (code points
// of no width): the base stays in the last column, as does the cursor,
// and the marks attach to the cell before it (the wide character, if
// that is a wide character's second column), after its own text, in
// its style; or they are dropped, if that cell holds no text, a default
// blank nothing wrote (a full redraw clears the screen and skips blanks;
// a diff doesn't write one prev had too). A space written there holds
// text, a coloured blank's among them. Cells are drawn left to right, so
// a cell before is written, if at all, before the last cell. See
// writeText. libghostty keeps at most graphemeMaxLen code points after a
// cell's first. It reports false for any other last cell.
func splitLastColumn(f, prev *Frame, y int) (*Frame, bool) {
	w := f.W
	last := y*w + w - 1
	text := cellText(f.Cells[last].Text)
	base, n := utf8.DecodeRuneInString(text)
	marks := text[n:]
	if marks == "" {
		return nil, false
	}
	for _, r := range marks {
		if !unicode.In(r, unicode.Mn, unicode.Me) {
			return nil, false
		}
	}
	s := &Frame{W: w, H: f.H, Cells: slices.Clone(f.Cells)}
	s.Cells[last].Text = string(base)
	l := last - 1
	if s.Cells[l].Width == 0 {
		l--
	}
	if f.Cells[l] == blank && (prev == nil || prev.Cells[l] == blank) {
		return s, true // the marks are dropped
	}
	joined := []rune(cellText(s.Cells[l].Text) + marks)
	s.Cells[l].Text = string(joined[:min(len(joined), 1+graphemeMaxLen)])
	return s, true
}

// graphemeMaxLen is grapheme_max_len in libghostty's page.zig: how many
// code points a cell keeps after its first.
const graphemeMaxLen = 64

// A cell of more than one code point covering the second-to-last column
// shows whole on a terminal that clusters graphemes (libghostty with
// clustering on), and what follows its base doesn't land on the last
// cell, whatever that holds; on one that splits it, the last cell still
// shows its own text and nothing wraps or scrolls. For every kind of
// cluster, ending in the second-to-last column or (wide) in the last, or
// in the last column itself, there after letters, a blank, a coloured
// blank, a wide character or a narrow cluster (where a splitting
// terminal shows the base in the last column and the marks on the cell
// before, or nowhere: see splitLastColumn); the last cell ASCII, a
// blank, a narrow cluster, styled and linked, or one the filter
// changes; drawn in full, and as a diff where the cluster changed, the
// last cell changed, both, or neither (then nothing is written), or
// over a row of ASCII to the last column (text there that a wide
// cluster starting next to it with a narrow base, a keycap, would
// join); on the top and bottom row of
// three, and the only row of one; 2, 3 and 11 columns. The cluster has
// a background (a palette or an RGB colour) and a link of its own, so a last cell left erased under
// it shows the cluster's background, not its own (default, or its own
// colour).
func TestLastColumnCluster(t *testing.T) {
	d := newDrawer(t)
	width := clusterWidths(t, d)
	link := &Link{id: "L", uri: "http://l"}
	clusterLink := &Link{id: "C", uri: "http://c"}
	lasts := []Cell{
		{Text: ">", Width: 1},
		blank,
		{Text: "é", Width: 1},
		{Text: "z", Width: 1, Style: Style{Bg: Color{Kind: ColorPalette, V: 1}, Attrs: AttrBold}, Link: link},
		{Text: "a‮", Width: 1},
	}
	// What the cell before a narrow cluster in the last column holds,
	// besides the letters every cluster has before it (nil): a terminal
	// that splits clusters attaches the cluster's marks to it or drops
	// them (see splitLastColumn). The last is a cell of more than one
	// code point next to the last column (see nextToLast).
	beforeNames := []string{"letters", "a blank", "a coloured blank", "a wide character", "a cluster"}
	befores := [][]Cell{
		nil,
		{blank},
		{{Text: " ", Width: 1, Style: Style{Bg: Color{Kind: ColorPalette, V: 5}}}},
		{{Text: "日", Width: 2}, {}},
		{{Text: "z\u0301", Width: 1, Style: Style{Attrs: AttrBold}}},
	}
	cases, applied := 0, 0
	for ki, k := range lastColumnKinds {
		cw := int(width(k.text))
		bg := Color{Kind: ColorPalette, V: 22}
		if ki%2 == 1 {
			bg = Color{Kind: ColorRGB, V: 0x0a141e}
		}
		cluster := Cell{Text: k.text, Width: uint8(cw), Style: Style{Fg: Color{Kind: ColorPalette, V: 4}, Bg: bg}, Link: clusterLink}
		for _, w := range []int{2, 3, 11} {
			// where the cluster ends: next to the last column, or in it
			for _, end := range []int{w - 2, w - 1} {
				x := end - cw + 1
				if x < 0 {
					continue
				}
				for _, last := range lasts {
					if end == w-1 && last != lasts[0] {
						continue // no last cell of its own
					}
					for bi, before := range befores {
						if bi > 0 && (end != w-1 || cw != 1 || k.left != "" || x < len(before)) {
							continue // only before a narrow cluster in the last column
						}
						for _, rows := range [][2]int{{3, 0}, {3, 2}, {1, 0}} {
							h, y := rows[0], rows[1]
							row := func(c, l Cell) *Frame {
								cells := make([]Cell, w)
								for i := range x {
									cells[i] = Cell{Text: string("[e] 0:abcdefgh"[i]), Width: 1}
								}
								if k.left != "" && x > 0 {
									cells[x-1] = Cell{Text: k.left, Width: 1}
								}
								copy(cells[x-len(before):], before)
								cells[x] = c
								if x+int(c.Width) < w {
									// the last cell, if c doesn't cover it
									cells[w-1] = l
								}
								return sentinelFrame(w, h, y, cells)
							}
							ascii := make([]Cell, w)
							for i := range ascii {
								ascii[i] = Cell{Text: string("[e] 0:abcdefgh"[i]), Width: 1}
							}
							oldCluster := Cell{Text: "x", Width: 1}
							if cw == 2 {
								oldCluster = Cell{Text: "日", Width: 2}
							}
							f := row(cluster, last)
							prevs := map[string]*Frame{
								"full":         nil,
								"cluster":      row(oldCluster, last),
								"last cell":    row(cluster, Cell{Text: "y", Width: 1}),
								"both":         row(oldCluster, Cell{Text: "y", Width: 1}),
								"neither":      f,
								"ASCII before": row(Cell{Text: "x", Width: 1}, Cell{Text: ">", Width: 1}),
								"all ASCII":    sentinelFrame(w, h, y, ascii),
							}
							for name, prev := range prevs {
								if end == w-1 && (name == "last cell" || name == "both") {
									continue
								}
								cases++
								out, err := lastColumnCheck(t, d, prev, f, y, x)
								if err != nil {
									t.Errorf("%s ending at %d of %d, last %+q, %s before, row %d of %d, %s: %v", k.name, end, w, last.Text, beforeNames[bi], y, h, name, err)
									continue
								}
								if name == "neither" {
									if text, err := drawnText(out); err != nil || text != "" {
										t.Errorf("%s, %d of %d: an unchanged frame wrote %q", k.name, end, w, out)
									}
								}
								if bytes.Contains(out, []byte("\x1b[K")) {
									applied++
								}
							}
						}
					}
				}
			}
		}
	}
	if cases < 1000 || applied < 300 {
		t.Errorf("only %d cases, %d erasing", cases, applied)
	}
	t.Logf("%d cases, %d erasing", cases, applied)
}

// The status line's cut mark: a window list whose last column holds
// ">", where a window is renamed so that a family or a flag ends next
// to it, with no resize. The diff writes the cluster and leaves ">"
// unchanged: a clustering terminal shows both exactly, ">" with nothing
// joined to it, as it does after a full redraw.
func TestLastColumnStatusLine(t *testing.T) {
	d := newDrawer(t)
	width := clusterWidths(t, d)
	status := func(name string) []Cell {
		var cells []Cell
		for _, s := range []string{"[", "e", "]", " ", "0", ":", "a", "b"} {
			cells = append(cells, Cell{Text: s, Width: 1})
		}
		cells = append(cells, Cell{Text: name, Width: width(name)})
		if width(name) == 2 {
			cells = append(cells, Cell{Width: 0})
		}
		return append(cells, Cell{Text: ">", Width: 1})
	}
	old := status("x")
	old = append(old[:9], Cell{Text: "x", Width: 1}, Cell{Text: ">", Width: 1})
	for _, name := range []string{"\U0001F468‍\U0001F469‍\U0001F467‍\U0001F466", "\U0001F1EF\U0001F1F5"} {
		for _, h := range []int{1, 3} {
			prev, f := sentinelFrame(11, h, h-1, old), sentinelFrame(11, h, h-1, status(name))
			if _, err := lastColumnCheck(t, d, prev, f, h-1, 8); err != nil {
				t.Errorf("%+q, %d rows: %v", name, h, err)
			}
			o, _ := replay(t, d, true, prev, f)
			if got := o.At(10, h-1).Text; got != ">" {
				t.Errorf("%+q, %d rows: the cut mark shows %+q", name, h, got)
			}
		}
	}
}

// For every width from 3 to 60, rows of clusters, narrow and wide, at
// every offset, ending in ">" in the last column, drawn in full and as a
// diff over a row of ASCII: a clustering terminal shows every cell
// exactly, so nothing lands on the last column, wherever a cluster ends.
func TestLastColumnSweep(t *testing.T) {
	d := newDrawer(t)
	width := clusterWidths(t, d)
	tokens := []string{
		"\U0001F468‍\U0001F469‍\U0001F467‍\U0001F466", "a", "\U0001F1EF\U0001F1F5", "é",
		"1️⃣", "b", "각", "❤️", "क्ष", "\U0001F44D\U0001F3FD", "日",
	}
	ended := 0
	for w := 3; w <= 60; w++ {
		for shift := range tokens {
			cells := make([]Cell, w)
			for x, i := 0, shift; x < w-1; i++ {
				c := Cell{Text: tokens[i%len(tokens)]}
				c.Width = width(c.Text)
				if x+int(c.Width) > w-1 {
					c = Cell{Text: ".", Width: 1}
				}
				cells[x] = c
				if x+int(c.Width) == w-1 && utf8.RuneCountInString(c.Text) > 1 {
					ended++
				}
				x += int(c.Width)
			}
			cells[w-1] = Cell{Text: ">", Width: 1}
			old := make([]Cell, w)
			for x := range old {
				old[x] = Cell{Text: "x", Width: 1}
			}
			old[w-1] = cells[w-1]
			f := sentinelFrame(w, 2, 1, cells)
			for _, prev := range []*Frame{nil, sentinelFrame(w, 2, 1, old)} {
				if _, err := lastColumnCheck(t, d, prev, f, 1, -1); err != nil {
					t.Fatalf("width %d, shift %d, diff %v: %v", w, shift, prev != nil, err)
				}
			}
		}
	}
	if ended < 200 {
		t.Errorf("only %d rows with a cluster ending next to the last column", ended)
	}
	t.Logf("%d rows with a cluster ending next to the last column", ended)
}

// What it costs: in a diff, CSI K before a cell of more than one code
// point covering the second-to-last column, and the last cell, if that
// is another, written after it; nothing in a full redraw, or for any
// other cell. And CSI K after the blanks of a wide cell the filter
// changes, in the second-to-last column, if more than one code point is
// left to write, in a diff or a full redraw; not after a narrow one's,
// a wide one's left of it, or one with a single code point left; a
// wide one joining the cell before it is erased too.
func TestLastColumnBytes(t *testing.T) {
	// A full redraw hides the cursor and ends with a reset; a diff
	// leaves the cursor hidden, and the style default, as the frame
	// before left them.
	frameBytes := func(full bool, cells string) string {
		if full {
			return "\x1b[?2026h\x1b[?25l" + cells + "\x1b[0m\x1b[?2026l"
		}
		return "\x1b[?2026h" + cells + "\x1b[?2026l"
	}
	family := "\U0001F468‍\U0001F469‍\U0001F467‍\U0001F466"
	for _, tc := range []struct {
		name  string
		cells []Cell // to the end of a row of 7 (from column 4 if 3)
		full  bool
		want  string // what the diff writes, or "" for no CSI K
	}{
		{"a narrow cluster ending next to the last cell", []Cell{{Text: "x", Width: 1}, {Text: "é", Width: 1}, {Text: ">", Width: 1}}, false,
			"\x1b[1;6H\x1b[Ké\x1b[1;7H>"},
		{"a wide one", []Cell{{Text: family, Width: 2}, {}, {Text: ">", Width: 1}}, false,
			"\x1b[1;5H\x1b[K" + family + "\x1b[1;7H>"},
		{"a wide one ending in the last column", []Cell{{Text: "x", Width: 1}, {Text: "1️⃣", Width: 2}, {}}, false,
			"\x1b[1;6H\x1b[K1️⃣"},
		{"a cluster in the last column", []Cell{{Text: "x", Width: 1}, {Text: "x", Width: 1}, {Text: "é", Width: 1}}, false, ""},
		{"a cluster ending two before it", []Cell{{Text: "é", Width: 1}, {Text: "x", Width: 1}, {Text: ">", Width: 1}}, false, ""},
		{"one code point", []Cell{{Text: "x", Width: 1}, {Text: "é", Width: 1}, {Text: ">", Width: 1}}, false, ""},
		{"a wide one of one code point", []Cell{{Text: "日", Width: 2}, {}, {Text: ">", Width: 1}}, false, ""},
		{"a full redraw", []Cell{{Text: family, Width: 2}, {}, {Text: ">", Width: 1}}, true, ""},
		{"a filtered keycap in the second-to-last column", []Cell{{Text: "x", Width: 1}, {Text: "1️⃣‮", Width: 2}, {}}, false,
			"\x1b[1;6H\x1b[K  \x1b[1;6H\x1b[K1️⃣"},
		{"in a full redraw", []Cell{{Text: "x", Width: 1}, {Text: "1️⃣‮", Width: 2}, {}}, true,
			linkClose + "\x1b[0m\x1b[H\x1b[2J\x1b[1;1Habcdx  \x1b[1;6H\x1b[K1️⃣"},
		{"a filtered keycap ending next to the last cell", []Cell{{Text: "1️⃣‮", Width: 2}, {}, {Text: ">", Width: 1}}, false,
			"\x1b[1;5H\x1b[K  \x1b[1;5H1️⃣\x1b[1;7H>"},
		{"a filtered narrow cluster ending next to it", []Cell{{Text: "x", Width: 1}, {Text: "é‮", Width: 1}, {Text: ">", Width: 1}}, false,
			"\x1b[1;6H\x1b[K \x1b[1;6Hé\x1b[1;7H>"},
		{"a filtered keycap left of the last cell", []Cell{{Text: "1️⃣‮", Width: 2}, {}, {Text: ">", Width: 1}}, true,
			linkClose + "\x1b[0m\x1b[H\x1b[2J\x1b[1;1Habcd  \x1b[1;5H1️⃣\x1b[1;7H>"},
		{"a filtered wide cell of one code point there", []Cell{{Text: "x", Width: 1}, {Text: "日‮", Width: 2}, {}}, false,
			"\x1b[1;6H\x1b[K  \x1b[1;6H日"},
		{"a wide cell there joining the one before", []Cell{{Text: "\U0001F468‍", Width: 2}, {}, {Text: "\U0001F469‍", Width: 2}, {}}, false,
			"\x1b[1;4H\U0001F468‍\x1b[1;6H\x1b[K  \x1b[1;6H\x1b[K\U0001F469‍"},
		{"in a full redraw", []Cell{{Text: "\U0001F468‍", Width: 2}, {}, {Text: "\U0001F469‍", Width: 2}, {}}, true,
			linkClose + "\x1b[0m\x1b[H\x1b[2J\x1b[1;1Habc\U0001F468‍\x1b[1;6H  \x1b[1;6H\x1b[K\U0001F469‍"},
	} {
		prev := NewFrame(7, 1)
		prev.Text(0, 0, "abcdxx>", Style{})
		f := NewFrame(7, 1)
		f.Text(0, 0, "abcd", Style{})
		for i, c := range tc.cells {
			if c.Width != 0 {
				f.Set(7-len(tc.cells)+i, 0, c)
			}
		}
		var out bytes.Buffer
		r := New(&out)
		if !tc.full {
			if err := r.Draw(prev); err != nil {
				t.Fatal(err)
			}
			out.Reset()
		}
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
		got := out.String()
		if tc.want == "" {
			if strings.Contains(got, "\x1b[K") {
				t.Errorf("%s: wrote %q", tc.name, got)
			}
		} else if want := frameBytes(tc.full, tc.want); got != want {
			t.Errorf("%s: wrote %q, want %q", tc.name, got, want)
		}
	}
}
