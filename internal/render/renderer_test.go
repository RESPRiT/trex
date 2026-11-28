package render

import (
	"bytes"
	"errors"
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
