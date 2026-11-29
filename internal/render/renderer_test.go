package render

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"go.mitchellh.com/libghostty"
)

func TestOSC52(t *testing.T) {
	for _, tc := range []struct {
		sel  string
		data string
		want string
	}{
		{"", "hello", "\x1b]52;;aGVsbG8=\a"},
		{"c", "short\n", "\x1b]52;c;c2hvcnQK\a"},
		{"", "", "\x1b]52;;\a"},
		{"", "漢字", "\x1b]52;;5ryi5a2X\a"},
	} {
		got, err := OSC52(tc.sel, []byte(tc.data))
		if err != nil || string(got) != tc.want {
			t.Errorf("OSC52(%q, %q) = %q, %v, want %q", tc.sel, tc.data, got, err, tc.want)
		}
	}
	if got, err := OSC52("pq01s7", []byte("x")); err != nil || string(got) != "\x1b]52;pq01s7;eA==\a" {
		t.Errorf("every selection character: %q, %v", got, err)
	}
	// A selection can't put other bytes in the sequence.
	for _, sel := range []string{"\a", "c;\x1b]0;title\a", "8", "C", " ", ";", "c\x00"} {
		if got, err := OSC52(sel, []byte("x")); got != nil || !errors.Is(err, ErrBadSelection) {
			t.Errorf("OSC52(%q) = %q, %v", sel, got, err)
		}
	}
}

// secondDraw draws a frame, then another that changes some cells, with send
// called between them, and returns what the second Draw wrote.
func secondDraw(t *testing.T, send func(r *Renderer, out *bytes.Buffer)) []byte {
	t.Helper()
	var out bytes.Buffer
	r := New(&out)
	f1 := NewFrame(10, 3)
	f1.Text(0, 0, "hello", Style{Fg: Color{Kind: ColorPalette, V: 2}})
	f1.Cursor = Cursor{X: 2, Y: 1, Visible: true}
	if err := r.Draw(f1); err != nil {
		t.Fatal(err)
	}
	send(r, &out)
	out.Reset()
	f2 := NewFrame(10, 3)
	f2.Text(0, 0, "help", Style{Fg: Color{Kind: ColorPalette, V: 2}})
	f2.Text(3, 2, "x", Style{Attrs: AttrBold})
	f2.Cursor = Cursor{X: 5, Y: 2, Visible: true}
	if err := r.Draw(f2); err != nil {
		t.Fatal(err)
	}
	return bytes.Clone(out.Bytes())
}

// A Send writes its sequence as it is, outside any frame, and leaves the
// next Draw's output byte for byte what it would have been without it.
func TestSendBetweenDraws(t *testing.T) {
	seq, _ := OSC52("", []byte("copied text"))
	var sent []byte
	with := secondDraw(t, func(r *Renderer, out *bytes.Buffer) {
		before := out.Len()
		if err := r.Send(seq); err != nil {
			t.Fatal(err)
		}
		sent = bytes.Clone(out.Bytes()[before:])
	})
	without := secondDraw(t, func(*Renderer, *bytes.Buffer) {})
	if !bytes.Equal(sent, seq) {
		t.Errorf("Send wrote %q, want %q", sent, seq)
	}
	if !bytes.Equal(with, without) {
		t.Errorf("Draw after Send wrote %q, without %q", with, without)
	}
	if len(with) == 0 {
		t.Error("the second Draw wrote nothing")
	}
}

// After a cell of more than one rune, whose width the terminal may not
// share, the next cell is placed with an explicit cursor position; after
// a single-rune cell, narrow or wide, it is not.
func TestClusterRepositions(t *testing.T) {
	draw := func(cells ...Cell) string {
		var out bytes.Buffer
		f := NewFrame(10, 1)
		x := 0
		for _, c := range cells {
			f.Set(x, 0, c)
			x += int(c.Width)
		}
		if err := New(&out).Draw(f); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := draw(Cell{Text: "ｶ\uff9e", Width: 1}, Cell{Text: "x", Width: 1}); !bytes.Contains([]byte(got), []byte("ｶ\uff9e\x1b[1;2Hx")) {
		t.Errorf("after a cluster: %q", got)
	}
	if got := draw(Cell{Text: "e\u0301", Width: 1}, Cell{Text: "日", Width: 2}, Cell{Text: "x", Width: 1}); !bytes.Contains([]byte(got), []byte("e\u0301\x1b[1;2H日x")) {
		t.Errorf("after a combining cluster, then a wide rune: %q", got)
	}
	if got := draw(Cell{Text: "a", Width: 1}, Cell{Text: "日", Width: 2}, Cell{Text: "x", Width: 1}); !bytes.Contains([]byte(got), []byte("a日x")) {
		t.Errorf("single runes: %q", got)
	}
}

// With Mouse set, Enter turns on mouse reporting (1000, 1002, SGR) and
// Leave turns it off, 1003 included; without it, neither mentions it.
func TestEnterLeaveMouse(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		var b bytes.Buffer
		r := New(&b)
		r.Mouse = mouse
		if err := r.Enter(); err != nil {
			t.Fatal(err)
		}
		enter := b.String()
		b.Reset()
		if err := r.Leave(); err != nil {
			t.Fatal(err)
		}
		leave := b.String()
		on := bytes.HasSuffix([]byte(enter), []byte("\x1b[?1000h\x1b[?1002h\x1b[?1006h"))
		off := bytes.HasPrefix([]byte(leave), []byte(linkClose+"\x1b[?1006l\x1b[?1003l\x1b[?1002l\x1b[?1000l"))
		if !bytes.HasPrefix([]byte(leave), []byte(linkClose)) {
			t.Errorf("mouse %v: leave %q doesn't close a hyperlink first", mouse, leave)
		}
		if on != mouse || off != mouse {
			t.Errorf("mouse %v: enter %q, leave %q", mouse, enter, leave)
		}
		if !mouse && bytes.Contains([]byte(enter+leave), []byte("?1000")) {
			t.Errorf("mouse off: enter %q, leave %q", enter, leave)
		}
		// The kitty keyboard protocol: pushed with disambiguate (1) and
		// alternate keys (4), popped once.
		if strings.Count(enter, "\x1b[>") != 1 || !strings.Contains(enter, "\x1b[>5u") || strings.Count(leave, "\x1b[<u") != 1 {
			t.Errorf("mouse %v: kitty keyboard: enter %q, leave %q", mouse, enter, leave)
		}
	}
}

// drawCells draws cells left to right on a fresh renderer, after prev if
// it isn't nil, and returns what the last Draw wrote.
func drawCells(t *testing.T, prev *Frame, cells ...Cell) string {
	t.Helper()
	var out bytes.Buffer
	r := New(&out)
	if prev != nil {
		if err := r.Draw(prev); err != nil {
			t.Fatal(err)
		}
		out.Reset()
	}
	f := NewFrame(10, 1)
	x := 0
	for _, c := range cells {
		f.Set(x, 0, c)
		x += max(int(c.Width), 1)
	}
	if err := r.Draw(f); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// A cell the filter changed, or left with nothing (written as blanks over
// its width), is followed by an explicit cursor position; one it left
// alone, a single code point, is not.
func TestFilteredCellRepositions(t *testing.T) {
	for _, tc := range []struct {
		name  string
		drop  bool
		cells []Cell
		want  string
	}{
		{"a dropped override", true, []Cell{{Text: "a\u202e", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;1Ha\x1b[1;2Hx"},
		{"DEL", true, []Cell{{Text: "a", Width: 1}, {Text: "\x7f", Width: 1}, {Text: "x", Width: 1}}, "a \x1b[1;3Hx"},
		{"an emptied wide cell", true, []Cell{{Text: "\u202a", Width: 2}, {Text: "x", Width: 1}}, "  \x1b[1;3Hx"},
		{"a wide cell with a dropped mark", true, []Cell{{Text: "日\u200b", Width: 2}, {Text: "x", Width: 1}}, "  \x1b[1;1H日\x1b[1;3Hx"},
		{"a wide cell left with a narrow rune", true, []Cell{{Text: "a\u202e", Width: 2}, {Text: "x", Width: 1}}, "  \x1b[1;1Ha\x1b[1;3Hx"},
		{"a mark left alone", true, []Cell{{Text: "a", Width: 1}, {Text: "\x01\u0301", Width: 1}, {Text: "x", Width: 1}}, "a \x1b[1;3Hx"},
		{"a soft hyphen's mark left alone", true, []Cell{{Text: "\u00ad\u0301", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"an enclosing mark left alone", true, []Cell{{Text: "\x01\u20dd", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"a spacing mark left alone", true, []Cell{{Text: "\x01\u093e", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"a format character left first", true, []Cell{{Text: "\x01\u0600", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"a Hangul vowel left alone", true, []Cell{{Text: "\x01\u1161", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"a base dropped, all after it goes", true, []Cell{{Text: "\u202e\u0301\u0300b", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"an empty cell", true, []Cell{{Text: "", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"an escape", true, []Cell{{Text: "\x1b", Width: 1}, {Text: "[", Width: 1}, {Text: "2", Width: 1}, {Text: "J", Width: 1}}, " \x1b[1;2H[2J"},
		{"a raw C1 byte", true, []Cell{{Text: "\x9b", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"a mark dropped", true, []Cell{{Text: "a\u200e", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;1Ha\x1b[1;2Hx"},
		{"a mark kept", false, []Cell{{Text: "a\u200e", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;1Ha\u200e\x1b[1;2Hx"},
		{"a soft hyphen dropped", true, []Cell{{Text: "\u00ad", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"a soft hyphen kept", false, []Cell{{Text: "\u00ad", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"a zero-width space kept", false, []Cell{{Text: "a", Width: 1}, {Text: "\u200b", Width: 1}, {Text: "x", Width: 1}}, "a \x1b[1;3Hx"},
		{"clean single code points", true, []Cell{{Text: "a", Width: 1}, {Text: "م", Width: 1}, {Text: "日", Width: 2}, {Text: "\U0001F600", Width: 2}, {Text: "x", Width: 1}}, "aم日\U0001F600\x1b[1;7Hx"}, // an emoji's width is uncertain: x is placed
		{"a hieroglyph format control", true, []Cell{{Text: "\U00013430", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"one after a hieroglyph", true, []Cell{{Text: "\U00013000\U00013431", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;1H\U00013000\U00013431\x1b[1;2Hx"},
		{"format characters glibc gives a column", true, []Cell{{Text: "\u0600", Width: 1}, {Text: "\u06dd", Width: 1}, {Text: "\u070f", Width: 1}, {Text: "\u0890", Width: 1}, {Text: "\u08e2", Width: 1}, {Text: "\U000110BD", Width: 1}, {Text: "\U000110CD", Width: 1}, {Text: "x", Width: 1}}, "\u0600\x1b[1;2H\u06dd\x1b[1;3H\u070f\x1b[1;4H\u0890\x1b[1;5H\u08e2\x1b[1;6H\U000110BD\x1b[1;7H\U000110CD\x1b[1;8Hx"}, // a column to glibc, none to Unicode: each next cell is placed
		{"a flag", true, []Cell{{Text: flagScotland, Width: 2}, {Text: "x", Width: 1}}, flagScotland + "\x1b[1;3Hx"},
	} {
		setDropLocal(t, tc.drop)
		got := drawCells(t, nil, tc.cells...)
		if want := "\x1b[1;1H" + tc.want + "\x1b[0m"; !strings.Contains(got, want) {
			t.Errorf("%s: wrote %q, want %q in it", tc.name, got, want)
		}
	}
}

// The reviewer's probe: a cell left with only a mark, over a row that
// held other text, shows as a blank, and the mark joins nothing outside
// it; a wide cell left with a narrow rune leaves no stale column.
func TestFilteredCellOverOldText(t *testing.T) {
	setDropLocal(t, true)
	for i, tc := range []struct {
		cells []Cell
		want  []string
	}{
		{[]Cell{{Text: "a", Width: 1}, {Text: "\x01\u0301", Width: 1}, {Text: "b", Width: 1}, {Text: "c", Width: 1}}, []string{"a", " ", "b", "c"}},
		{[]Cell{{Text: "a\u202e", Width: 2}, {Width: 0}, {Text: "b", Width: 1}, {Text: "c", Width: 1}}, []string{"a", " ", "b", "c"}},
		{[]Cell{{Text: "\u00ad\u0301", Width: 2}, {Width: 0}, {Text: "b", Width: 1}, {Text: "c", Width: 1}}, []string{" ", " ", "b", "c"}},
	} {
		var out bytes.Buffer
		r := New(&out)
		prev := NewFrame(4, 1)
		prev.Text(0, 0, "wxyz", Style{})
		if err := r.Draw(prev); err != nil {
			t.Fatal(err)
		}
		f := NewFrame(4, 1)
		for x, c := range tc.cells {
			if c.Width != 0 {
				f.Set(x, 0, c)
			}
		}
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
		e := newEmu(4, 1)
		if err := e.feed(out.Bytes()); err != nil {
			t.Fatalf("%q: %v", out.Bytes(), err)
		}
		for x, want := range tc.want {
			if got := e.cells[x].text; got != want {
				t.Errorf("case %d: column %d shows %+q, want %+q\n%q", i, x, got, want, out.Bytes())
			}
		}
	}
}

// A cell holding a code point a terminal may give no width, a kept
// local ignorable or a hieroglyph format control at its start, drawn over
// old text, shows as a blank in its own column, joins nothing to its
// left, and pulls nothing after it left; one after a visible base stays
// in the base's cell. Under both settings.
func TestUnsureCellOverOldText(t *testing.T) {
	for _, drop := range []bool{true, false} {
		setDropLocal(t, drop)
		for _, tc := range []struct {
			cell, want string
		}{
			{"\u200b", " "}, {"\u200e", " "}, {"\u2060", " "}, {"\ufeff", " "}, {"\u00ad", " "},
			{"\U00013430", " "}, {"\U0001343f", " "},
			{"\U00013000\U00013431", "\U00013000\U00013431"},
		} {
			var out bytes.Buffer
			r := New(&out)
			prev := NewFrame(4, 1)
			prev.Text(0, 0, "wxyz", Style{})
			if err := r.Draw(prev); err != nil {
				t.Fatal(err)
			}
			f := NewFrame(4, 1)
			for x, s := range []string{"|", tc.cell, "b", "c"} {
				f.Set(x, 0, Cell{Text: s, Width: 1})
			}
			if err := r.Draw(f); err != nil {
				t.Fatal(err)
			}
			e := newEmu(4, 1) // fed both frames
			if err := e.feed(out.Bytes()); err != nil {
				t.Fatalf("%q: %v", out.Bytes(), err)
			}
			got := []string{e.cells[0].text, e.cells[1].text, e.cells[2].text, e.cells[3].text}
			if want := []string{"|", tc.want, "b", "c"}; strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("drop %v, %+q: shows %+q, want %+q\n%q", drop, tc.cell, got, want, out.Bytes())
			}
		}
	}
}

// An emptied wide cell covers both its columns, whatever was in the
// second before.
func TestEmptiedWideCellCoversBoth(t *testing.T) {
	prev := NewFrame(10, 1)
	prev.Text(0, 0, "abc", Style{})
	got := drawCells(t, prev, Cell{Text: "\u2067", Width: 2}, Cell{Text: "c", Width: 1})
	if !strings.Contains(got, "\x1b[1;1H  \x1b[?2026l") {
		t.Errorf("wrote %q", got)
	}
}

// drawnText returns the text in what Draw wrote, the Renderer's own
// sequences taken out: CSI with parameters from "0123456789;?" and the
// finals Draw uses, the cursor shape's " q", and OSC 8 ended by ESC \.
// Anything else starting with ESC is an error.
func drawnText(b []byte) (string, error) {
	var text []byte
	for i := 0; i < len(b); {
		switch {
		case b[i] == 0x1b && i+1 < len(b) && b[i+1] == '[':
			j := i + 2
			for j < len(b) && strings.IndexByte("0123456789;?", b[j]) >= 0 {
				j++
			}
			switch {
			case j+1 < len(b) && b[j] == ' ' && b[j+1] == 'q':
				i = j + 2
			case j < len(b) && strings.IndexByte("HJKmhl", b[j]) >= 0:
				i = j + 1
			default:
				return "", fmt.Errorf("unknown CSI at %d in %q", i, b)
			}
		case b[i] == 0x1b && bytes.HasPrefix(b[i:], []byte("\x1b]8;")):
			end := bytes.Index(b[i:], []byte("\x1b\\"))
			if end < 0 {
				return "", fmt.Errorf("unterminated OSC 8 in %q", b)
			}
			for _, c := range b[i+4 : i+end] {
				if c < 0x20 || c > 0x7e {
					return "", fmt.Errorf("byte %#x in OSC 8 in %q", c, b)
				}
			}
			i += end + 2
		case b[i] == 0x1b:
			return "", fmt.Errorf("ESC at %d in %q", i, b)
		default:
			text = append(text, b[i])
			i++
		}
	}
	return string(text), nil
}

// hostile is text for the property test: legitimate sequences, every
// class the filter drops, and escapes that no Renderer sequence starts
// with, so a cell's escape left in would show.
var hostile = []string{
	"a", "b", " ", "日", "e\u0301", "\u0301", "می\u200cخ", "\U0001F468\u200d\U0001F469\u200d\U0001F467",
	"❤\ufe0f\u200d\U0001F525", "1\ufe0f\u20e3", flagScotland, "\U0001F1EB\U0001F1F7", "\U0001F44D\U0001F3FD",
	"\u202a", "\u202b", "\u202c", "\u202d", "\u202e", "\u2066", "\u2067", "\u2068", "\u2069",
	"\u200e", "\u200f", "\u061c", "\u00ad", "\u200b", "\u2060", "\u2063", "\ufeff", "\u3164", "\u115f", "\uffa0", "\u034f",
	"\u2028", "\u2029", "\ufff9", "\ufffa", "\ufffb", "\U000E0041", "\U000E0067", "\U000E007F", "\U0001F3F4",
	"\u200d", "\u200c", "\ufe0f", "\x7f", "\u0085", "\u009b", "\x07", "\x00", "\x1bX", "\x1b",
	"\xff", "\xc3", "\xed\xa0\x80", "\u00ad\u0301", "\x01\u0301",
}

func hostileText(rng *rand.Rand, n int) string {
	var b strings.Builder
	for range n {
		b.WriteString(hostile[rng.IntN(len(hostile))])
	}
	return b.String()
}

// Whatever cells hold, from a pane's terminal fed hostile text or set
// directly, what Draw writes has, once its own sequences are taken out,
// nothing the filter drops, under either setting.
func TestDrawWritesNothingDropped(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	d := newDrawer(t)
	changed := 0
	for _, drop := range []bool{true, false} {
		setDropLocal(t, drop)
		for i := range 150 {
			w, h := 1+rng.IntN(30), 1+rng.IntN(4)
			var f *Frame
			if i%2 == 0 {
				pre := ""
				if rng.IntN(2) == 0 {
					pre = "\x1b[?2027h" // grapheme clustering
				}
				// A pane's terminal interprets C0 and ESC itself, so
				// they don't reach its cells; the rest does.
				f = drawPane(t, d, paneTerm(t, w, h, pre+hostileText(rng, 1+rng.IntN(60))), w, h, "p")
			} else {
				f = NewFrame(w, h)
				for y := range h {
					if rng.IntN(2) == 0 {
						f.Text(rng.IntN(w), y, hostileText(rng, 1+rng.IntN(20)), Style{Attrs: AttrBold})
					}
					for x := 0; x < w; x++ {
						if rng.IntN(3) == 0 {
							c := Cell{Text: hostileText(rng, rng.IntN(4)), Width: uint8(1 + rng.IntN(2))}
							f.Set(x, y, c)
						}
					}
				}
			}
			for _, c := range f.Cells {
				if clean, _, _ := cleanCellText(c.Text); !clean && c.Width != 0 {
					changed++
				}
			}
			var out bytes.Buffer
			r := New(&out)
			if err := r.Draw(f); err != nil {
				t.Fatal(err)
			}
			// and drawn again over another frame: the diff path
			g := NewFrame(w, h)
			g.Text(0, 0, hostileText(rng, w), Style{})
			if err := r.Draw(g); err != nil {
				t.Fatal(err)
			}
			if err := r.Draw(f); err != nil {
				t.Fatal(err)
			}
			text, err := drawnText(out.Bytes())
			if err != nil {
				t.Fatalf("drop %v, frame %d: %v", drop, i, err)
			}
			if bad := badOutput(text, drop); bad != "" {
				t.Fatalf("drop %v, frame %d: %s in %+q", drop, i, bad, text)
			}
		}
	}
	if changed < 100 {
		t.Errorf("only %d cells the filter changes", changed)
	}
}

// A full redraw allocates nothing once the renderer's buffer has grown,
// whatever the columns, colors or cells the filter changes.
func TestDrawAllocs(t *testing.T) {
	styled := screen{"styled", "\x1b[38;5;123;48;2;200;100;7ma\x1b[0m \x1b[1;38;5;255mb\x1b[0m ", false, true, 0}
	for _, s := range append(drawScreens[:len(drawScreens):len(drawScreens)], styled) {
		f := s.frame(t, benchW, 4)
		f.Cursor = Cursor{X: 150, Y: 3, Visible: true, Shape: 2}
		for _, tc := range []bool{false, true} {
			r := New(io.Discard)
			r.Truecolor = tc
			if n := testing.AllocsPerRun(5, func() {
				r.Invalidate()
				if err := r.Draw(f); err != nil {
					t.Fatal(err)
				}
			}); n != 0 {
				t.Errorf("%s, truecolor %v: %v allocations", s.name, tc, n)
			}
		}
	}
}

// outerShows feeds what Draw wrote to a libghostty terminal standing in
// for the outer one, with autowrap off as Enter leaves it and grapheme
// clustering on, as Ghostty has it by default, and returns its screen.
func outerShows(t *testing.T, d *PaneDrawer, w, h int, out []byte) *Frame {
	t.Helper()
	return drawPane(t, d, paneTerm(t, w, h, "\x1b[?7l\x1b[?2027h"+string(out)), w, h, "outer")
}

// pairs are the cells libghostty splits with clustering off that a
// clustering terminal joins, among other text. Not U+2764 U+FE0F: a
// pane with clustering off gives it one column, a terminal with it on
// two, a disagreement over width that no cursor move repairs.
var pairs = []string{
	"\U0001F44D", "\U0001F3FD", "\U0001F1EB", "\U0001F1F7", "\u1100", "\uac00", "\uac01", "\u1161", "\u11a8",
	"\U0001F468\u200d\U0001F469", "a", "b", "|", " ", "\u65e5", "e\u0301", "o\u0323\u0302", "\u00ad",
	"\u0903", "\u0915\u093f", "\u0e33",
}

// The pairs a clustering terminal joins, as cells of their own (a pane
// with clustering off), replayed through such a terminal: what follows
// stays in its column, and the joined cell's own columns are blank,
// whether written in full or as a diff over old text.
func TestOuterClusteringPairs(t *testing.T) {
	d := newDrawer(t)
	for _, tc := range []struct{ pane, want string }{
		{"\U0001F44D\U0001F3FDbc|", "[\U0001F44D\U0001F3FD][ ][ ][b][c][|]"},
		{"\U0001F1EB\U0001F1F7bc|", "[\U0001F1EB\U0001F1F7][ ][ ][b][c][|]"},
		{"\u1100\uac00bc|", "[\u1100\uac00][ ][ ][b][c][|]"},
		{"\uac00\uac01bc|", "[\uac00][\uac01][b][c][|]"},
		{"\uac00\u0903bc|", "[\uac00\u0903][ ][b][c][|]"},
		{"\U0001F44D \U0001F389bc|", "[\U0001F44D][ ][\U0001F389][b][c][|]"},
	} {
		for _, diff := range []bool{false, true} {
			w := 10
			f := drawPane(t, d, paneTerm(t, w, 1, "\x1b[?2027l"+tc.pane), w, 1, "p")
			var out bytes.Buffer
			r := New(&out)
			if diff {
				old := NewFrame(w, 1)
				old.Text(0, 0, "xxxxxxxxxx", Style{})
				if err := r.Draw(old); err != nil {
					t.Fatal(err)
				}
			}
			if err := r.Draw(f); err != nil {
				t.Fatal(err)
			}
			o := outerShows(t, d, w, 1, out.Bytes())
			var got strings.Builder
			for x := 0; x < w; x++ {
				if c := o.At(x, 0); c.Width != 0 {
					got.WriteString("[" + c.Text + "]")
				}
			}
			if !strings.HasPrefix(got.String(), tc.want) {
				t.Errorf("%+q, diff %v: shows %+q, want %+q first\n%q", tc.pane, diff, got.String(), tc.want, out.Bytes())
			}
		}
	}
}

// Frames from panes with clustering off, holding the pairs a clustering
// terminal joins, drawn and then redrawn as a diff, and replayed through
// such a terminal: every cell of one code point shows exactly its text
// in its own column (with the cell after it, if that joined it), a
// cluster at least its first code point, and a cell the terminal may
// have joined to the cell on its left, blanks.
func TestOuterClusteringColumns(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	d := newDrawer(t)
	pane := func(w, h int) *Frame {
		var b strings.Builder
		b.WriteString("\x1b[?2027l\x1b[?7l")
		for y := range h {
			if y > 0 {
				b.WriteString("\r\n")
			}
			for range w {
				b.WriteString(pairs[rng.IntN(len(pairs))])
			}
		}
		return drawPane(t, d, paneTerm(t, w, h, b.String()), w, h, "p")
	}
	for i := range 300 {
		w, h := 3+rng.IntN(14), 1+rng.IntN(3)
		var out bytes.Buffer
		r := New(&out)
		f := pane(w, h)
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
		if rng.IntN(2) == 0 {
			f = pane(w, h)
			if err := r.Draw(f); err != nil {
				t.Fatal(err)
			}
		}
		o := outerShows(t, d, w, h, out.Bytes())
		if err := outerMatches(f, o); err != nil {
			t.Fatalf("frame %d: %v\n%q", i, err, out.Bytes())
		}
	}
}

// Draw never turns autowrap on: a cluster that a terminal splits could
// then wrap its last part to the next row, or scroll the whole screen
// from the last. Random frames, wide clusters among them, ending in the
// last two columns of every row, the last row included.
func TestDrawNeverAutowraps(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 8))
	d := newDrawer(t)
	wide := []string{"\U0001F44D\U0001F3FD", "\U0001F1EB\U0001F1F7", "\U0001F468\u200d\U0001F469", "\u65e5", "\U0001F600"}
	narrow := []string{"a", "e\u0301", "o\u0323\u0302", "\u202e", "\u00ad\u0301", " "}
	for i := range 200 {
		w, h := 3+rng.IntN(10), 1+rng.IntN(3)
		var f *Frame
		if i%2 == 0 {
			f = NewFrame(w, h)
			for y := range h {
				for x := 0; x < w; {
					c := Cell{Text: narrow[rng.IntN(len(narrow))], Width: 1}
					if x == w-2 || x == w-3 || rng.IntN(3) == 0 {
						c = Cell{Text: wide[rng.IntN(len(wide))], Width: 2}
					}
					f.Set(x, y, c)
					x += int(c.Width)
				}
			}
		} else {
			var b strings.Builder
			b.WriteString("\x1b[?7l\x1b[?2027h")
			for y := range h {
				b.WriteString(fmt.Sprintf("\x1b[%d;%dH", y+1, 1+rng.IntN(w)))
				for range w {
					b.WriteString(append(wide, narrow...)[rng.IntN(len(wide)+len(narrow))])
				}
			}
			f = drawPane(t, d, paneTerm(t, w, h, b.String()), w, h, "p")
		}
		var out bytes.Buffer
		r := New(&out)
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
		if err := r.Draw(NewFrame(w, h)); err != nil {
			t.Fatal(err)
		}
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(out.Bytes(), []byte("\x1b[?7h")) {
			t.Fatalf("frame %d: Draw turned autowrap on: %q", i, out.Bytes())
		}
	}
}

// outerMatches fails unless o, what a clustering terminal shows after
// the frames up to f were drawn, has every cell of f where it should be:
// a cell of one code point exactly (with the cell after it, if that
// joins it), a cluster at least its first code point, and a cell the
// terminal may have joined to the cell before, blanks.
func outerMatches(f, o *Frame) error {
	w := f.W
	for j, c := range f.Cells {
		if c.Width == 0 {
			continue
		}
		x := j % w
		got, want := o.Cells[j].Text, cellText(c.Text)
		clean, _, unsure := cleanCellText(c.Text)
		if p, _ := utf8.DecodeRuneInString(want); want == "" || joinsLeft(p) && (!clean || unsure) && !joined(f.leftOf(j, x), c.Text) {
			want = " " // the changed-cell rule
		}
		ok := got == want
		if !ok && utf8.RuneCountInString(c.Text) > 1 {
			// A cluster may not be one to the outer terminal (a
			// zero-width code point the pane joined, which it
			// doesn't): its first code point must still be here.
			first, _ := utf8.DecodeRuneInString(want)
			ok = strings.HasPrefix(got, string(first))
		}
		if !ok && joined(f.leftOf(j, x), c.Text) {
			// blanks (which the cell after may join in turn), or
			// the spacer of the cell before, which the join made
			// wide (a base and a spacing mark)
			ok = strings.HasPrefix(got, " ") || o.Cells[j].Width == 0
		}
		if n := j + int(c.Width); !ok && x+int(c.Width) < w && joined(c.Text, f.Cells[n].Text) {
			// The next cell joined it: exactly that, or, if the
			// next is a cluster or itself joined by the one after
			// it, starting with its first code point.
			next := cellText(f.Cells[n].Text)
			first, _ := utf8.DecodeRuneInString(next)
			more := n+int(f.Cells[n].Width) < len(f.Cells) && (n+int(f.Cells[n].Width))%w != 0 &&
				joined(f.Cells[n].Text, f.Cells[n+int(f.Cells[n].Width)].Text)
			ok = got == want+next || (utf8.RuneCountInString(next) > 1 || more) && strings.HasPrefix(got, want+string(first))
		}
		if !ok {
			var row strings.Builder
			for x := 0; x < w; x++ {
				fmt.Fprintf(&row, "[%+q|%+q]", f.Cells[j/w*w+x].Text, o.Cells[j/w*w+x].Text)
			}
			return fmt.Errorf("cell %d,%d %+q shows %+q\nframe|outer: %s", x, j/w, c.Text, got, row.String())
		}
	}
	return nil
}

// A cell a clustering terminal joined to the one before it, then
// changed or emptied, leaves no join behind: the cell before is written
// again. And through a run of regional indicators. Full and as a diff.
func TestOuterJoinGoesStale(t *testing.T) {
	d := newDrawer(t)
	for _, tc := range []struct{ a, b string }{
		{"\U0001F44D\U0001F3FDbc|", "\U0001F44Dx bc|"},
		{"\U0001F1EB\U0001F1F7bc|", "\U0001F1EBx bc|"},
		{"\U0001F44D\U0001F3FDbc|", "\U0001F44D\U0001F3FFbc|"},
		{"\U0001F44D\U0001F3FDbc|", "\U0001F44D  bc|"},
		{"\U0001F1EB\U0001F1F7\U0001F1E9\U0001F1EAb|", "\U0001F1EB\U0001F1F7\U0001F1E9x b|"},
		{"\U0001F1EB\U0001F1F7\U0001F1E9\U0001F1EAb|", "x \U0001F1F7\U0001F1E9\U0001F1EAb|"},
		{"\u1100\uac00bc|", "\u1100x bc|"},
		{"\uac00\u0903bc|", "\uac00xbc|"},
		{"\U0001F44D\U0001F3FDbc|", "\U0001F44E\U0001F3FDbc|"},
		{"\U0001F1EB\U0001F1F7bc|", "\U0001F1E9\U0001F1F7bc|"},
		{"\u1100\uac00bc|", "\u1101\uac00bc|"},
		{"\U0001F468\u200d\u0903bc|", "\U0001F468\u200dxbc|"},
	} {
		w := 12
		pane := func(s string) *Frame {
			return drawPane(t, d, paneTerm(t, w, 1, "\x1b[?2027l"+s), w, 1, "p")
		}
		for _, diff := range []bool{false, true} {
			var out bytes.Buffer
			r := New(&out)
			if diff {
				if err := r.Draw(pane(tc.a)); err != nil {
					t.Fatal(err)
				}
			}
			f := pane(tc.b)
			if err := r.Draw(f); err != nil {
				t.Fatal(err)
			}
			if err := outerMatches(f, outerShows(t, d, w, 1, out.Bytes())); err != nil {
				t.Errorf("%+q then %+q, diff %v: %v\n%q", tc.a, tc.b, diff, err, out.Bytes())
			}
		}
	}
}

// scanTerm returns a terminal fed s, which the caller closes: the scan
// makes thousands.
func scanTerm(t *testing.T, cols, rows int, s string) *libghostty.Terminal {
	t.Helper()
	term, err := libghostty.NewTerminal(libghostty.WithSize(uint16(cols), uint16(rows)))
	if err != nil {
		t.Fatal(err)
	}
	term.VTWrite([]byte(s))
	return term
}

// scanMissed are the code points that still move the cells after them,
// after a wide cell, on a clustering terminal: unassigned in Go's
// Unicode 17 tables, which spacingMark asks, but joined by libghostty's.
var scanMissed = map[rune]bool{0x1d250: true, 0x1d251: true, 0x1d252: true, 0x1d25f: true, 0x1d280: true, 0x1d281: true}

// Code points as the cell after a wide cell, a narrow one, one ending in
// a joiner, and Hangul syllables and jamo of each type and lead byte, in
// a pane with clustering off, drawn and replayed through a clustering
// terminal: the two cells after it are in their columns. By default a
// sample: every 61st code point, and every spacing mark, Hangul jamo,
// first and last syllable of each LV and its LVTs, regional indicator
// and emoji modifier. Every code point with TREX_SCAN_ALL=1 in the
// environment (about a minute): after changing the hand-written classes
// in celltext.go or upgrading Go.
func TestOuterScan(t *testing.T) {
	d := newDrawer(t)
	const w, h = 16, 256
	all := os.Getenv("TREX_SCAN_ALL") == "1"
	for _, left := range []string{"\u65e5", "a", "\U0001F468\u200d", "\u1100", "\u1161", "\u11a8", "\uac00", "\ub099", "\ud7a3", "\uac01\u11a8"} {
		var batch []rune
		shifted := 0
		flush := func() {
			var b strings.Builder
			b.WriteString("\x1b[?2027l\x1b[?7l")
			for y, cp := range batch {
				fmt.Fprintf(&b, "\x1b[%dH%s%cxy", y+1, left, cp)
			}
			term := scanTerm(t, w, h, b.String())
			f := drawPane(t, d, term, w, h, "p")
			term.Close()
			var out bytes.Buffer
			if err := New(&out).Draw(f); err != nil {
				t.Fatal(err)
			}
			term = scanTerm(t, w, h, "\x1b[?7l\x1b[?2027h"+out.String())
			o := drawPane(t, d, term, w, h, "outer")
			term.Close()
			for y, cp := range batch {
				for x := 0; x < w; x++ {
					c := f.At(x, y)
					if c.Text != "x" && c.Text != "y" || o.At(x, y).Text == c.Text {
						continue
					}
					if scanMissed[cp] { // after a wide cell
						break
					}
					if shifted++; shifted <= 20 {
						t.Errorf("after %+q, %U moves %q from column %d\npane  %s\nouter %s", left, cp, c.Text, x, rowText(f, y), rowText(o, y))
					}
					break
				}
			}
			batch = batch[:0]
		}
		for cp := rune(0xa0); cp <= 0xe0fff; cp++ {
			if cp >= 0xd800 && cp <= 0xdfff || cp >= 0x40000 && cp < 0xe0000 {
				continue
			}
			ht := hangul(cp)
			if !all && cp%61 != 0 && !spacingMark(cp) && !isRI(cp) && !emojiModifier(cp) &&
				(ht == 0 || (ht == hangulLV || ht == hangulLVT) && (cp-0xac00)%28 > 1 && (cp-0xac00)%28 < 27) {
				continue
			}
			if batch = append(batch, cp); len(batch) == h {
				flush()
			}
		}
		flush()
		if shifted > 0 {
			t.Errorf("after %+q: %d code points move the cells after them", left, shifted)
		}
	}
}

// rowText is row y of f, a cell to a pair of brackets.
func rowText(f *Frame, y int) string {
	var b strings.Builder
	for x := 0; x < f.W; x++ {
		if c := f.At(x, y); c.Width != 0 {
			fmt.Fprintf(&b, "[%+q]", c.Text)
		}
	}
	return b.String()
}

// outerAfter draws frames in turn with one renderer and returns what a
// clustering terminal shows after all the bytes, and the bytes.
func outerAfter(t *testing.T, d *PaneDrawer, frames ...*Frame) (*Frame, []byte) {
	t.Helper()
	var out bytes.Buffer
	r := New(&out)
	for _, f := range frames {
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
	}
	w, h := frames[len(frames)-1].W, frames[len(frames)-1].H
	term := scanTerm(t, w, h, "\x1b[?7l\x1b[?2027h"+out.String())
	defer term.Close()
	return drawPane(t, d, term, w, h, "outer"), out.Bytes()
}

// gridText is f's cells, text and width.
func gridText(f *Frame) string {
	var b strings.Builder
	for i, c := range f.Cells {
		if i > 0 && i%f.W == 0 {
			b.WriteString("/")
		}
		fmt.Fprintf(&b, "[%+q %d]", c.Text, c.Width)
	}
	return b.String()
}

// The regression gate for the row diff: frames from panes with
// clustering off holding runs of cells a clustering terminal joins
// (regional indicators, emoji modifiers, Hangul jamo, joiner chains,
// spacing marks after a wide cell and after one ending in a joiner),
// each with one cell edited (changed, emptied, restyled, linked, or
// swapped for another of its kind), at every position, both ways, and
// with two cells changed, at every pair of positions. What
// the terminal shows after the first frame and then the second as a diff
// is what it shows after the second drawn in full; and there, every cell
// that no join touches shows its text in its own columns. With -short,
// every seventh case.
func TestOuterOneEdit(t *testing.T) {
	d := newDrawer(t)
	every := 1
	if testing.Short() {
		every = 7
	}
	kinds := []struct {
		name      string
		unit, alt []string
	}{
		{"ri", []string{"\U0001F1EB", "\U0001F1F7", "\U0001F1E9", "\U0001F1EA", "\U0001F1EF", "\U0001F1F5"}, []string{"\U0001F1FA", "\U0001F1F8"}},
		{"modifier", []string{"\U0001F44D", "\U0001F3FD", "\U0001F3FD", "\U0001F3FB", "\U0001F3FF", "\U0001F3FC"}, []string{"\U0001F3FE", "\U0001F44E"}},
		{"jamo", []string{"\u1100", "\u1100", "\u1161", "\u11a8", "\u11a8", "\u11a8"}, []string{"\u1102", "\u1165", "\u11ab"}},
		{"jamo-lv", []string{"\u1100", "\uac00", "\u11a8", "\u11a8", "\u11a8", "\u11a8"}, []string{"\uac01", "\u11ab"}},
		{"zwj", []string{"\U0001F468\u200d", "\U0001F469\u200d", "\U0001F467\u200d", "\U0001F466\u200d", "\u2764\u200d", "\U0001F466"}, []string{"\U0001F466", "\U0001F469\u200d"}},
		{"mark-wide", []string{"\u65e5", "\u0903", "\u0903", "\u0903", "\u0903", "\u0903"}, []string{"\u0a03", "\u0e33"}},
		{"mark-joiner", []string{"\U0001F468\u200d", "\u0903", "\u0903", "\u0903", "\u0903", "\u0903"}, []string{"\u0a03"}},
		{"extend-wide", []string{"\u65e5", "\u09be", "\u09be", "\u09be", "\u09be", "\u09be"}, []string{"\u0bbe"}},
	}
	link := &Link{id: "L", uri: "http://l"}
	widths := map[string]uint8{}
	width := func(s string) uint8 {
		if w, ok := widths[s]; ok {
			return w
		}
		term := scanTerm(t, 4, 1, "\x1b[?2027l"+s)
		defer term.Close()
		widths[s] = drawPane(t, d, term, 4, 1, "w").Cells[0].Width
		return widths[s]
	}
	pane := func(w int, s string) *Frame {
		term := scanTerm(t, w, 1, "\x1b[?2027l\x1b[?7l"+s)
		defer term.Close()
		return drawPane(t, d, term, w, 1, "p")
	}
	cases, failed, seen := 0, 0, 0
	for _, k := range kinds {
		for n := 1; n <= 6; n++ {
			for _, lead := range []string{"a", "|"} {
				w := 2*n + 8
				base := pane(w, lead+strings.Join(k.unit[:n], "")+"bc|")
				for x := 0; x < w; x++ {
					c := base.Cells[x]
					if c.Width == 0 {
						continue
					}
					edits := []Cell{{Text: "q", Width: 1}, blank, c, c}
					edits[2].Style.Attrs ^= AttrBold
					edits[3].Link = link
					for _, a := range append(k.alt, k.unit...) {
						if a != c.Text && slices.Contains(k.unit, c.Text) && width(a) == c.Width {
							edits = append(edits, Cell{Text: a, Width: c.Width})
						}
					}
					var eds []*Frame
					for _, e := range edits {
						ed := &Frame{W: w, H: 1, Cells: slices.Clone(base.Cells)}
						if c.Width == 2 && e.Width == 1 {
							ed.Set(x+1, 0, blank)
						}
						ed.Set(x, 0, e)
						eds = append(eds, ed)
					}
					// And two cells changed, this one and one after it:
					// a cascade can start from either end.
					for x2 := x + int(c.Width); x2 < w; x2++ {
						if base.Cells[x2].Width == 0 {
							continue
						}
						ed := &Frame{W: w, H: 1, Cells: slices.Clone(base.Cells)}
						for _, xe := range []int{x, x2} {
							if base.Cells[xe].Width == 2 {
								ed.Set(xe+1, 0, blank)
							}
							ed.Set(xe, 0, Cell{Text: "q", Width: 1})
						}
						eds = append(eds, ed)
					}
					for _, ed := range eds {
						e := ed.Cells[x]
						for _, seq := range [][2]*Frame{{base, ed}, {ed, base}} {
							if seen++; seen%every != 0 {
								continue
							}
							cases++
							full, _ := outerAfter(t, d, seq[1])
							diff, out := outerAfter(t, d, seq[0], seq[1])
							err := ""
							if !sameOutside(full, diff, afterBlank(seq[1])) {
								err = fmt.Sprintf("the diff shows\n %s\nthe full redraw\n %s", gridText(diff), gridText(full))
							} else if e := unjoinedInPlace(seq[1], full); e != "" {
								err = "full: " + e
							} else if e := unjoinedInPlace(seq[1], diff); e != "" {
								err = "diff: " + e
							}
							if err != "" {
								if failed++; failed <= 10 {
									t.Errorf("%s, %d, lead %q, cell %d edited to %+q: %s\nfrom %s\nto   %s\n%q", k.name, n, lead, x, e.Text, err, gridText(seq[0]), gridText(seq[1]), out)
								}
							}
						}
					}
				}
			}
		}
	}
	if failed > 0 {
		t.Errorf("%d of %d cases failed", failed, cases)
	}
	if cases < 5000/every {
		t.Errorf("only %d cases", cases)
	}
	t.Logf("%d cases of %d", cases, seen)
}

// afterBlank returns the columns of f's runs of cells joined to a blank
// cell, the blank included. Where the clustering terminal shows such a
// run differs between a full redraw, which leaves the blank unwritten
// after clearing the screen (so there is nothing to join the first cell
// of the run to, and it shows in its own column), and a diff that wrote
// the blank (so the run joins it, a column left of where it would be):
// a difference inside the join, which extendsLeft doesn't promise to
// show right. The cells after the run are in their columns either way.
func afterBlank(f *Frame) map[int]bool {
	loose := map[int]bool{}
	for j, c := range f.Cells {
		x := j % f.W
		if c.Width == 0 || cellText(c.Text) != " " && c.Text != "" {
			continue
		}
		for l, n := j, j+int(c.Width); n%f.W > x && n < len(f.Cells) && joined(f.Cells[l].Text, f.Cells[n].Text); l, n = n, n+int(f.Cells[n].Width) {
			for k := l; k < n+int(f.Cells[n].Width); k++ {
				loose[k] = true
			}
		}
	}
	return loose
}

// sameOutside reports whether a and b show the same in every cell not
// in loose: text, width, style and link.
func sameOutside(a, b *Frame, loose map[int]bool) bool {
	uri := func(l *Link) string {
		if l == nil {
			return ""
		}
		return l.uri
	}
	for j, c := range a.Cells {
		d := b.Cells[j]
		if !loose[j] && (c.Text != d.Text || c.Width != d.Width || c.Style != d.Style || uri(c.Link) != uri(d.Link)) {
			return false
		}
	}
	return true
}

// unjoinedInPlace returns "" if every cell of f that no join touches (it
// joins no cell before it, and the cell after it doesn't join it) shows
// its text in o, in its own column, or a description of the first that
// doesn't.
func unjoinedInPlace(f, o *Frame) string {
	for j, c := range f.Cells {
		x := j % f.W
		if c.Width == 0 || x > 0 && joined(f.leftOf(j, x), c.Text) {
			continue
		}
		if n := x + int(c.Width); n < f.W && joined(c.Text, f.Cells[j-x+n].Text) {
			continue
		}
		want := cellText(c.Text)
		if want == "" {
			want = " "
		}
		if got := o.Cells[j].Text; !strings.HasPrefix(got, want) {
			return fmt.Sprintf("cell %d %+q shows %+q", x, c.Text, got)
		}
	}
	return ""
}

// The row diff without joining pairs is main's single-pass one: random
// frame sequences of text with no cell a clustering terminal joins to
// the one before (ASCII, CJK and kana, wide cells and their spacers, a
// spacer overwritten, combining clusters, cells the filter changes,
// styles, links, emptied cells, size changes, Invalidate), and for each
// row a diff draws, the cells dirtyRow marks are the cells written by
// the rule before the two-pass diff: a cell is written if it changed,
// or if it is wide and its spacer half was something else; with one
// addition since, the last cell, if the cell ending in the column before
// it is written and has more than one code point (see writeText). (What
// a written cell writes is writeText's, the same as before for a cell
// that joins nothing; TestDrawGolden holds the bytes of clean screens.)
func TestDiffWritesAsBefore(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 10))
	narrow := []string{"a", "b", "|", " ", "e\u0301", "o\u0323\u0302", "a\u202e", "\u00ad", "\u202e", "x\u200b", ""}
	wide := []string{"\u65e5", "\u672c", "\u3042", "\u30ab", "\ud55c", "\uad6d", "\U0001F600"}
	links := []*Link{nil, {id: "1", uri: "http://a"}, {id: "2", uri: "http://b"}}
	styles := []Style{{}, {Attrs: AttrBold}, {Fg: Color{Kind: ColorPalette, V: 3}}, {Bg: Color{Kind: ColorRGB, V: 0x102030}}}
	cell := func() Cell {
		c := Cell{Text: narrow[rng.IntN(len(narrow))], Width: 1}
		if rng.IntN(3) == 0 {
			c = Cell{Text: wide[rng.IntN(len(wide))], Width: 2}
		}
		if rng.IntN(4) == 0 {
			c.Style = styles[rng.IntN(len(styles))]
		}
		if rng.IntN(4) == 0 {
			c.Link = links[rng.IntN(len(links))]
		}
		return c
	}
	fill := func(w, h int) *Frame {
		f := NewFrame(w, h)
		for y := range h {
			for x := 0; x < w; {
				c := cell()
				f.Set(x, y, c)
				x += int(c.Width)
			}
		}
		return f
	}
	rows, written := 0, 0
	for seq := range 3000 {
		w, h := 2+rng.IntN(12), 1+rng.IntN(3)
		r := New(io.Discard)
		f := fill(w, h)
		for step := range 2 + rng.IntN(5) {
			switch rng.IntN(8) {
			case 0:
				w, h = 2+rng.IntN(12), 1+rng.IntN(3)
				f = fill(w, h)
			case 1:
				r.Invalidate()
			case 2:
				f = fill(w, h)
			default:
				// a few cells edited, as most frames are
				g := &Frame{W: f.W, H: f.H, Cells: slices.Clone(f.Cells)}
				for range 1 + rng.IntN(4) {
					g.Set(rng.IntN(w), rng.IntN(h), cell())
				}
				f = g
			}
			for j, c := range f.Cells {
				if x := j % f.W; c.Width != 0 && x > 0 && joined(f.leftOf(j, x), c.Text) {
					t.Fatalf("sequence %d: the frame has a joining pair at %d,%d: %s", seq, x, j/f.W, gridText(f))
				}
			}
			if p := r.prev; p != nil && p.W == f.W && p.H == f.H {
				if cap(r.dirty) < f.W {
					r.dirty = make([]bool, f.W)
				}
				for y := range f.H {
					rows++
					any := r.dirtyRow(f, y)
					anyWant := false
					wants := make([]bool, f.W)
					for x := range f.W {
						i := y*f.W + x
						c := f.Cells[i]
						wants[x] = c.Width != 0 && (c != p.Cells[i] || c.Width == 2 && x+1 < f.W && p.Cells[i+1].Width != 0)
					}
					// and the last cell after a cell of more than one
					// code point that ends next to it and is written
					for x := range f.W - 1 {
						c := f.Cells[y*f.W+x]
						if wants[x] && x+int(c.Width) == f.W-1 && utf8.RuneCountInString(c.Text) > 1 {
							wants[f.W-1] = true
						}
					}
					for x := range f.W {
						i := y*f.W + x
						c := f.Cells[i]
						want := wants[x]
						anyWant = anyWant || want
						if c.Width != 0 && any && r.dirty[x] != want {
							t.Fatalf("sequence %d, step %d, row %d, cell %d: dirtyRow %v, want %v\nfrom %s\nto   %s", seq, step, y, x, r.dirty[x], want, gridText(p), gridText(f))
						}
						if want {
							written++
						}
					}
					if any != anyWant {
						t.Fatalf("sequence %d, step %d, row %d: dirtyRow says any %v\nfrom %s\nto   %s", seq, step, y, any, gridText(p), gridText(f))
					}
				}
			}
			if err := r.Draw(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	if rows < 5000 || written < 5000 {
		t.Errorf("only %d rows diffed, %d cells written", rows, written)
	}
	t.Logf("%d rows diffed, %d cells written", rows, written)
}

// oracleRows feeds each of lines, a row each, to a w-column terminal,
// clustering on if on, and returns its screen.
func oracleRows(t *testing.T, d *PaneDrawer, w int, on bool, lines []string) *Frame {
	t.Helper()
	var b strings.Builder
	b.WriteString("\x1b[?7l\x1b[?2027l")
	if on {
		b.WriteString("\x1b[?2027h")
	}
	for y, l := range lines {
		fmt.Fprintf(&b, "\x1b[%dH%s", y+1, l)
	}
	term := scanTerm(t, w, len(lines), b.String())
	defer term.Close()
	return drawPane(t, d, term, w, len(lines), "o")
}

// The hand-written classes against libghostty with clustering on, the
// stand-in for a terminal that clusters: a code point spacingMark takes
// joins the wide character before it, and one it doesn't take doesn't,
// for every Mc and Other_Grapheme_Extend code point and every one UAX
// #29's list adds or takes out; and a Hangul jamo or syllable joins an
// L, an LV or an LVT before it exactly as their types say (GB6 to GB8).
// Left out: marks that a pane with clustering off gives no cell of their
// own (it joins them itself, so they never start a cell), and code
// points unassigned in Go's tables.
func TestClassesAgainstOracle(t *testing.T) {
	d := newDrawer(t)
	const w, batch = 8, 256
	var noCell []rune // spacing code points a pane with clustering off joins itself
	check := func(cps []rune, line func(rune) string, own func(rune, *Frame, int) bool, want func(rune) bool, joined func(rune, *Frame, int) bool) (n int) {
		for i := 0; i < len(cps); i += batch {
			part := cps[i:min(i+batch, len(cps))]
			lines := make([]string, len(part))
			for y, cp := range part {
				lines[y] = line(cp)
			}
			off, on := oracleRows(t, d, w, false, lines), oracleRows(t, d, w, true, lines)
			for y, cp := range part {
				if own != nil && !own(cp, off, y) {
					if unicode.In(cp, unicode.Mc, unicode.Lo, unicode.Lm) {
						noCell = append(noCell, cp)
					}
					continue
				}
				n++
				if got := joined(cp, on, y); got != want(cp) {
					t.Errorf("%s: the terminal joins it %v, the class says %v\nclustering on: %s", line(cp), got, want(cp), rowText(on, y))
				}
			}
		}
		return n
	}

	var marks []rune
	seen := map[rune]bool{}
	for _, tab := range []*unicode.RangeTable{unicode.Mc, unicode.Other_Grapheme_Extend, spacingMarkAlso, spacingMarkNot} {
		eachRune(tab, func(r rune) {
			if !seen[r] {
				seen[r] = true
				marks = append(marks, r)
			}
		})
	}
	n := check(marks,
		func(r rune) string { return "\u65e5" + string(r) + "x" },
		func(r rune, off *Frame, y int) bool { return strings.HasPrefix(off.At(2, y).Text, string(r)) },
		spacingMark,
		func(r rune, on *Frame, y int) bool { return strings.HasPrefix(on.At(0, y).Text, "\u65e5"+string(r)) })
	if n < 400 {
		t.Errorf("only %d marks have a cell of their own", n)
	}
	t.Logf("%d of %d marks checked; spacing ones with no cell of their own: %U", n, len(marks), noCell)

	var jamo []rune
	for _, block := range [][2]rune{{0x1100, 0x11ff}, {0xa960, 0xa97f}, {0xac00, 0xd7ff}} {
		for r := block[0]; r <= block[1]; r++ {
			if unicode.Is(unicode.Hangul, r) && unicode.Is(unicode.Lo, r) {
				jamo = append(jamo, r)
			}
		}
	}
	for _, left := range []struct {
		s     string
		joins []int
	}{
		{"\u1100", []int{hangulL, hangulV, hangulLV, hangulLVT}},
		{"\uac00", []int{hangulV, hangulT}},
		{"\uac01", []int{hangulT}},
	} {
		check(jamo,
			func(r rune) string { return left.s + string(r) + "x" },
			nil,
			func(r rune) bool { return slices.Contains(left.joins, hangul(r)) },
			func(r rune, on *Frame, y int) bool { return strings.HasPrefix(on.At(0, y).Text, left.s+string(r)) })
	}
}

// Pinned so a change is noticed: a cell ending in a Prepend code point
// (UAX #29 GB9b), in a pane with clustering off, followed by a wide
// character or another Prepend, makes libghostty with clustering on
// join the two, and the rest of the row would land a column to the
// left. A Prepend code point has no width to Unicode, so the cell after
// such a cell is placed explicitly (Renderer.uncertain): a following
// Prepend or emoji, itself uncertain, then shifts nothing after it. A
// following wide character still does (not handled): it joins the cell
// before wherever it is placed, and the cell after it, trusted, follows
// the cursor a column to the left. Before a narrow letter it joins too,
// but draws the cluster over both columns; before ASCII it joins
// nothing.
func TestPrependShifts(t *testing.T) {
	d := newDrawer(t)
	for _, tc := range []struct {
		pane  string
		shift int
	}{
		{"\u0600x|", 0},
		{"\u0600\u65e5|", 1},
		{"\u0600\u0600x|", 0},
		{"\u0600\u0915|", 0},
		{"\u0600\U0001F600|", 0},
		{"\u0d4ex|", 0},
		{"\u0d4e\u65e5|", 1},
		{"\u06dd\u65e5|", 1},
		{"\U000110bd\u65e5|", 1},
		{"\u06dd\u0915|", 0},
		{"\U000110bd\u0915|", 0},
	} {
		f := oracleRows(t, d, 8, false, []string{tc.pane})
		o, _ := outerAfter(t, d, f)
		if got := colOf(f, "|") - colOf(o, "|"); got != tc.shift {
			t.Errorf("%+q: the row shifts %d columns, not %d\npane  %s\nouter %s", tc.pane, got, tc.shift, rowText(f, 0), rowText(o, 0))
		}
	}
}

// colOf returns the column of the first cell of row 0 of f holding s.
func colOf(f *Frame, s string) int {
	for x := range f.W {
		if f.At(x, 0).Text == s {
			return x
		}
	}
	return -1
}
