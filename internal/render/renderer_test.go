package render

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"testing"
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
	if got := draw(Cell{Text: "ｶﾞ", Width: 1}, Cell{Text: "x", Width: 1}); !bytes.Contains([]byte(got), []byte("ｶﾞ\x1b[1;2Hx")) {
		t.Errorf("after a cluster: %q", got)
	}
	if got := draw(Cell{Text: "é", Width: 1}, Cell{Text: "日", Width: 2}, Cell{Text: "x", Width: 1}); !bytes.Contains([]byte(got), []byte("é\x1b[1;2H日x")) {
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
		{"clean single code points", true, []Cell{{Text: "a", Width: 1}, {Text: "م", Width: 1}, {Text: "日", Width: 2}, {Text: "\U0001F600", Width: 2}, {Text: "x", Width: 1}}, "aم日\U0001F600x"},
		{"a hieroglyph format control", true, []Cell{{Text: "\U00013430", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;2Hx"},
		{"one after a hieroglyph", true, []Cell{{Text: "\U00013000\U00013431", Width: 1}, {Text: "x", Width: 1}}, " \x1b[1;1H\U00013000\U00013431\x1b[1;2Hx"},
		{"format characters glibc gives a column", true, []Cell{{Text: "\u0600", Width: 1}, {Text: "\u06dd", Width: 1}, {Text: "\u070f", Width: 1}, {Text: "\u0890", Width: 1}, {Text: "\u08e2", Width: 1}, {Text: "\U000110BD", Width: 1}, {Text: "\U000110CD", Width: 1}, {Text: "x", Width: 1}}, "\u0600\u06dd\u070f\u0890\u08e2\U000110BD\U000110CDx"},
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
	if !strings.Contains(got, "\x1b[1;1H\x1b[0m  \x1b[0m") {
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
			case j < len(b) && strings.IndexByte("HJmhl", b[j]) >= 0:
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
