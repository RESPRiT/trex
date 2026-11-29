package render

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
)

// drawSeq draws frames with one renderer and returns what each wrote.
func drawSeq(t *testing.T, r *Renderer, out *bytes.Buffer, frames ...*Frame) []string {
	t.Helper()
	var got []string
	for _, f := range frames {
		out.Reset()
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
		if r.Wrote() != (out.Len() > 0) {
			t.Errorf("Wrote %v after writing %q", r.Wrote(), out.Bytes())
		}
		got = append(got, out.String())
	}
	return got
}

// textFrame is a w×h frame showing s on its first row, with cursor c.
func textFrame(w, h int, s string, c Cursor) *Frame {
	f := NewFrame(w, h)
	f.Text(0, 0, s, Style{})
	f.Cursor = c
	return f
}

// The cursor's visibility and shape are written when they change, and
// after Invalidate; an unchanged frame writes nothing; a character typed
// at the cursor, with the cursor after it, is written alone.
func TestCursorWrittenOnChange(t *testing.T) {
	var out bytes.Buffer
	r := New(&out)
	at := func(x int, shape CursorShape) Cursor { return Cursor{X: x, Y: 0, Visible: true, Shape: shape} }
	got := drawSeq(t, r, &out,
		textFrame(10, 2, "$ ", at(2, 0)),     // 0: full
		textFrame(10, 2, "$ ", at(2, 0)),     // 1: unchanged
		textFrame(10, 2, "$ a", at(3, 0)),    // 2: an echo
		textFrame(10, 2, "$ ab", at(4, 0)),   // 3: another
		textFrame(10, 2, "$ ab", at(1, 0)),   // 4: the cursor moves
		textFrame(10, 2, "$ ab", at(1, 5)),   // 5: its shape changes
		textFrame(10, 2, "$ ab", Cursor{}),   // 6: hidden
		textFrame(10, 2, "$ ab", Cursor{}),   // 7: unchanged
		textFrame(10, 2, "$ ab", at(1, 5)),   // 8: shown again, same shape
		textFrame(10, 2, "x ab", at(4, 5)),   // 9: a cell away from the cursor, which moves
		textFrame(10, 2, "x abc", at(5, 5)),  // 10: an echo with a shape
		textFrame(10, 2, "x abc", at(5, 0)),  // 11: back to the terminal's own shape
		textFrame(10, 2, "x abcd", Cursor{}), // 12: a change with the cursor hidden
	)
	want := []string{
		0:  "\x1b[?2026h\x1b[?25l" + linkClose + "\x1b[0m\x1b[H\x1b[2J\x1b[1;1H$\x1b[0m\x1b[1;3H\x1b[0 q\x1b[?25h\x1b[?2026l",
		1:  "",
		2:  "a",
		3:  "b",
		4:  "\x1b[1;2H",
		5:  "\x1b[5 q",
		6:  "\x1b[?25l",
		7:  "",
		8:  "\x1b[?25h",
		9:  "\x1b[?2026h\x1b[?25l\x1b[1;1Hx\x1b[1;5H\x1b[?25h\x1b[?2026l",
		10: "c",
		11: "\x1b[0 q",
		12: "\x1b[?2026h\x1b[?25ld\x1b[?2026l", // from where the cursor was
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("frame %d wrote %q, want %q", i, got[i], want[i])
		}
	}

	// After Invalidate the terminal's cursor is unknown: visibility and
	// shape are written again, even if unchanged.
	r.Invalidate()
	got = drawSeq(t, r, &out, textFrame(10, 2, "x abcd", at(6, 5)))
	if !strings.HasSuffix(got[0], "abcd\x1b[0m\x1b[5 q\x1b[?25h\x1b[?2026l") || !strings.HasPrefix(got[0], "\x1b[?2026h\x1b[?25l") {
		t.Errorf("after Invalidate: %q", got[0])
	}
	r.Invalidate()
	got = drawSeq(t, r, &out, textFrame(10, 2, "x abcd", Cursor{}))
	if !strings.HasPrefix(got[0], "\x1b[?2026h\x1b[?25l") || strings.Contains(got[0], "25h") {
		t.Errorf("after Invalidate, hidden: %q", got[0])
	}
}

var cursorSeq = regexp.MustCompile(`\x1b\[\?25[hl]|\x1b\[(\d+) q|\x1b\[\?2026[hl]`)

// TestCursorModel draws random sequences of frames, with random cells,
// cursors and invalidations, and replays what the renderer wrote: the
// screen shows each frame, the cursor is where the frame puts it, shown
// or hidden as it says, in its shape. And on a terminal without
// synchronized output, the cursor is never seen anywhere but where a
// frame put it or moving along a run of text written from there: a
// frame that writes cells elsewhere hides it first.
func TestCursorModel(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for seq := range 200 {
		w, h := 3+rng.IntN(10), 1+rng.IntN(5)
		var out bytes.Buffer
		r := New(&out)
		e := newEmu(w, h)
		shown, shape := false, CursorShape(-1)
		var f *Frame
		for frame := range 30 {
			ctx := fmt.Sprintf("seq %d frame %d", seq, frame)
			g := NewFrame(w, h)
			if f != nil && rng.IntN(3) > 0 {
				copy(g.Cells, f.Cells)
			}
			for range rng.IntN(4) {
				x, y := rng.IntN(w), rng.IntN(h)
				switch rng.IntN(4) {
				case 0:
					g.Set(x, y, Cell{Text: "日", Width: 2})
				case 1:
					g.Set(x, y, Cell{Text: string(rune('a' + rng.IntN(26))), Width: 1, Style: Style{Attrs: AttrBold}})
				default:
					g.Set(x, y, Cell{Text: string(rune('a' + rng.IntN(26))), Width: 1})
				}
			}
			if f != nil && rng.IntN(3) == 0 {
				// An echo: the cell under the last cursor, and the cursor after it.
				c := f.Cursor
				if c.Visible && c.X+1 < w {
					g.Set(c.X, c.Y, Cell{Text: "e", Width: 1})
					g.Cursor = Cursor{X: c.X + 1, Y: c.Y, Visible: true, Shape: c.Shape}
				}
			} else {
				g.Cursor = Cursor{X: rng.IntN(w), Y: rng.IntN(h), Visible: rng.IntN(4) > 0, Shape: CursorShape(rng.IntN(3) * 2)}
			}
			if f != nil && rng.IntN(4) == 0 {
				g.Cursor = f.Cursor
			}
			if rng.IntN(10) == 0 {
				r.Invalidate()
			}
			wasShown := shown
			out.Reset()
			if err := r.Draw(g); err != nil {
				t.Fatal(err)
			}
			b := out.Bytes()
			if err := e.feed(b); err != nil {
				t.Fatalf("%s: %v in %q", ctx, err, b)
			}
			if err := e.match(g); err != nil {
				t.Fatalf("%s: %v in %q", ctx, err, b)
			}
			for _, m := range cursorSeq.FindAllSubmatch(b, -1) {
				switch s := string(m[0]); {
				case s == "\x1b[?25h":
					shown = true
				case s == "\x1b[?25l":
					shown = false
				case m[1] != nil:
					fmt.Sscan(string(m[1]), &shape)
				}
			}
			show := g.Cursor.Visible
			if shown != show {
				t.Fatalf("%s: cursor shown %v, want %v: %q", ctx, shown, show, b)
			}
			if show && (e.x != g.Cursor.X || e.y != g.Cursor.Y || shape != g.Cursor.Shape) {
				t.Fatalf("%s: cursor at %d,%d shape %d, want %+v: %q", ctx, e.x, e.y, shape, g.Cursor, b)
			}
			// Without synchronized output: a frame that moves the
			// cursor elsewhere and writes cells hides it first, unless
			// the cursor was hidden already.
			body := cursorSeq.ReplaceAll(b, nil)
			if wasShown && bytes.Contains(body, []byte("\x1b[")) && len(body) > 0 && !bytes.HasPrefix(body, []byte("\x1b[")) {
				// Text first, then a move: text written from the cursor,
				// then a move away, while shown.
				if !bytes.HasPrefix(b, []byte("\x1b[?2026h\x1b[?25l")) {
					t.Fatalf("%s: cells written around a shown cursor: %q", ctx, b)
				}
			}
			if wasShown && bytes.Count(body, []byte("H")) > 0 && hasCellText(body) && !bytes.HasPrefix(b, []byte("\x1b[?2026h\x1b[?25l")) {
				t.Fatalf("%s: cells written elsewhere with the cursor shown: %q", ctx, b)
			}
			f = g
		}
	}
}

// hasCellText reports whether b, a frame's bytes with the cursor's
// sequences taken out, writes any text, not just sequences.
func hasCellText(b []byte) bool {
	csi := regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\]8;[^\x1b]*\x1b\\`)
	return len(csi.ReplaceAll(b, nil)) > 0
}
