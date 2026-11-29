package render

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"go.mitchellh.com/libghostty"
)

// outerTerm replays what a Renderer writes into a libghostty terminal,
// standing in for the outer terminal, and reads its screen back.
type outerTerm struct {
	t    *testing.T
	term *libghostty.Terminal
	rs   *libghostty.RenderState
	pd   *PaneDrawer
	w, h int
}

func newOuterTerm(t *testing.T, w, h int) *outerTerm {
	t.Helper()
	term, err := libghostty.NewTerminal(libghostty.WithSize(uint16(w), uint16(h)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(term.Close)
	rs, err := libghostty.NewRenderState()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rs.Close)
	return &outerTerm{t: t, term: term, rs: rs, pd: newDrawer(t), w: w, h: h}
}

// screen is what the outer terminal shows, its cursor included.
func (o *outerTerm) screen() *Frame {
	o.t.Helper()
	if err := o.rs.Update(o.term); err != nil {
		o.t.Fatal(err)
	}
	f := NewFrame(o.w, o.h)
	cur, err := o.pd.Draw(f, o.rs, 0, 0, o.w, o.h, true, Links{})
	if err != nil {
		o.t.Fatal(err)
	}
	f.Cursor = cur
	o.pd.Pending()
	return f
}

// cursorAt fails unless the outer terminal's cursor is where f puts it,
// shown or hidden as f says.
func cursorAt(t *testing.T, ctx string, f, outer *Frame, wrote []byte) {
	t.Helper()
	c, g := f.Cursor, outer.Cursor
	show := c.Visible && c.X >= 0 && c.Y >= 0 && c.X < f.W && c.Y < f.H
	if show != g.Visible || show && (c.X != g.X || c.Y != g.Y) {
		t.Fatalf("%s: cursor %+v, the outer terminal's %+v; wrote %q", ctx, c, g, wrote)
	}
}

// heartFrame is a w×1 frame showing s, with ❤ (U+2764) as a wide cell,
// as an inner terminal giving it emoji presentation would have it, and
// the cursor at column cx.
func heartFrame(w int, s string, cx int) *Frame {
	f := NewFrame(w, 1)
	x := 0
	for _, ch := range s {
		wd := 1
		if ch == '❤' {
			wd = 2
		}
		f.Set(x, 0, Cell{Text: string(ch), Width: uint8(wd)})
		x += wd
	}
	f.Cursor = Cursor{X: cx, Visible: true}
	return f
}

// An outer terminal that gives a character another width than the
// frame does (libghostty, as the outer terminal here, draws ❤ narrow)
// shows that character wrongly, but nothing after it: the echoes that
// follow land where the frame has them, and so does the cursor, while an
// echo of printable ASCII after a frame of printable ASCII is still the
// character alone.
func TestOuterWidthDisagreement(t *testing.T) {
	var out bytes.Buffer
	r := New(&out)
	o := newOuterTerm(t, 10, 1)
	steps := []struct {
		f    *Frame
		bare bool // written as the character alone
	}{
		{heartFrame(10, "$ ", 2), false},
		{heartFrame(10, "$ ❤", 4), false},
		{heartFrame(10, "$ ❤a", 5), false}, // the frame before wrote ❤: the cursor is placed
		{heartFrame(10, "$ ❤ab", 6), true},
		{heartFrame(10, "$ ❤abc", 7), true},
		{heartFrame(10, "$ ", 2), false},
		{heartFrame(10, "$ ❤ab", 6), false}, // ❤ and the cells after it in one diff
	}
	for i, s := range steps {
		ctx := fmt.Sprintf("step %d", i)
		out.Reset()
		if err := r.Draw(s.f); err != nil {
			t.Fatal(err)
		}
		o.term.VTWrite(out.Bytes())
		g := o.screen()
		cursorAt(t, ctx, s.f, g, out.Bytes())
		for x := 4; x < 10; x++ {
			if want, got := s.f.At(x, 0).Text, g.At(x, 0).Text; want != got {
				t.Errorf("%s: column %d shows %q, want %q; wrote %q", ctx, x, got, want, out.Bytes())
			}
		}
		if s.bare && out.Len() != 1 {
			t.Errorf("%s: an ASCII echo wrote %q", ctx, out.Bytes())
		}
	}
}

// Random frames with characters whose width the outer terminal
// disagrees on: after each frame the outer terminal's cursor is where
// the frame puts it, and every printable ASCII cell shows as the frame
// has it, after such a character on its row too; only the character's
// own two columns may show wrongly.
func TestOuterWidthDisagreementModel(t *testing.T) {
	rng := rand.New(rand.NewPCG(8, 1))
	for seq := range 100 {
		w, h := 4+rng.IntN(12), 1+rng.IntN(4)
		var out bytes.Buffer
		r := New(&out)
		o := newOuterTerm(t, w, h)
		f := NewFrame(w, h)
		for frame := range 40 {
			ctx := fmt.Sprintf("seq %d frame %d", seq, frame)
			g := NewFrame(w, h)
			copy(g.Cells, f.Cells)
			c := f.Cursor
			if c.Visible && c.X+1 < w && rng.IntN(2) == 0 {
				// an echo at the cursor
				if rng.IntN(4) == 0 {
					g.Set(c.X, c.Y, Cell{Text: "❤", Width: 2})
					g.Cursor = Cursor{X: min(c.X+2, w-1), Y: c.Y, Visible: true}
				} else {
					g.Set(c.X, c.Y, Cell{Text: string(rune('a' + rng.IntN(26))), Width: 1})
					g.Cursor = Cursor{X: c.X + 1, Y: c.Y, Visible: true}
				}
			} else {
				for range 1 + rng.IntN(3) {
					x, y := rng.IntN(w), rng.IntN(h)
					switch rng.IntN(5) {
					case 0:
						g.Set(x, y, Cell{Text: "❤", Width: 2})
					case 1:
						g.Set(x, y, Cell{Text: "日", Width: 2})
					default:
						g.Set(x, y, Cell{Text: string(rune('a' + rng.IntN(26))), Width: 1})
					}
				}
				g.Cursor = Cursor{X: rng.IntN(w), Y: rng.IntN(h), Visible: rng.IntN(5) > 0}
			}
			out.Reset()
			if err := r.Draw(g); err != nil {
				t.Fatal(err)
			}
			o.term.VTWrite(out.Bytes())
			s := o.screen()
			cursorAt(t, ctx, g, s, out.Bytes())
			for y := range h {
				for x := range w {
					c := g.At(x, y)
					heart := c.Text == "❤" || x > 0 && g.At(x-1, y).Text == "❤"
					if heart || c.Width != 1 || len(c.Text) != 1 {
						continue
					}
					if got := s.At(x, y).Text; got != c.Text {
						t.Fatalf("%s: cell %d,%d shows %q, want %q; wrote %q", ctx, x, y, got, c.Text, out.Bytes())
					}
				}
			}
			f = g
		}
	}
}

// Frames drawn into the frames Spare hands back, replayed into a
// terminal: the terminal shows each frame exactly, so a spare frame
// holds nothing of the frame it was before.
func TestSpareReplay(t *testing.T) {
	rng := rand.New(rand.NewPCG(2, 7))
	for seq := range 30 {
		w, h := 3+rng.IntN(12), 1+rng.IntN(5)
		var out bytes.Buffer
		r := New(&out)
		o := newOuterTerm(t, w, h)
		for frame := range 30 {
			ctx := fmt.Sprintf("seq %d frame %d", seq, frame)
			f := r.Spare(w, h)
			want := NewFrame(w, h) // the frame, drawn afresh
			for range rng.IntN(2 * w) {
				x, y := rng.IntN(w), rng.IntN(h)
				st := Style{}
				if rng.IntN(3) == 0 {
					st.Fg = Color{Kind: ColorPalette, V: uint32(rng.IntN(8))}
				}
				c := Cell{Text: string(rune('a' + rng.IntN(26))), Width: 1, Style: st}
				if rng.IntN(5) == 0 {
					c = Cell{Text: "日", Width: 2, Style: st}
				}
				f.Set(x, y, c)
				want.Set(x, y, c)
			}
			if rng.IntN(2) == 0 {
				f.Cursor = Cursor{X: rng.IntN(w), Y: rng.IntN(h), Visible: true}
			}
			want.Cursor = f.Cursor
			out.Reset()
			if err := r.Draw(f); err != nil {
				t.Fatal(err)
			}
			o.term.VTWrite(out.Bytes())
			s := o.screen()
			for i := range want.Cells {
				a, b := want.Cells[i], s.Cells[i]
				if a.Width == 0 {
					if b.Width != 0 {
						t.Fatalf("%s: cell %d,%d %+v, want a spacer", ctx, i%w, i/w, b)
					}
					continue
				}
				if a != b {
					t.Fatalf("%s: cell %d,%d %+v, want %+v; wrote %q", ctx, i%w, i/w, b, a, out.Bytes())
				}
			}
			cursorAt(t, ctx, want, s, out.Bytes())
		}
	}
}

// Fill is Set cell by cell, over frames holding wide characters, for
// rectangles anywhere, cut by the frame's edges or not.
func TestFillIsSet(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 5))
	for i := range 3000 {
		w, h := 1+rng.IntN(10), 1+rng.IntN(4)
		f := NewFrame(w, h)
		for range rng.IntN(3 * w * h) {
			x, y := rng.IntN(w), rng.IntN(h)
			if rng.IntN(2) == 0 {
				f.Set(x, y, Cell{Text: "日", Width: 2, Style: Style{Attrs: AttrBold}})
			} else {
				f.Set(x, y, Cell{Text: string(rune('a' + rng.IntN(26))), Width: 1})
			}
		}
		g := NewFrame(w, h)
		copy(g.Cells, f.Cells)
		x, y, rw, rh := rng.IntN(w+4)-2, rng.IntN(h+2)-1, rng.IntN(w+3), rng.IntN(h+2)
		c := Cell{Text: " ", Width: 1, Style: Style{Bg: Color{Kind: ColorPalette, V: 4}}}
		f.Fill(x, y, rw, rh, c)
		for j := y; j < y+rh; j++ {
			for k := x; k < x+rw; k++ {
				g.Set(k, j, c)
			}
		}
		for n := range f.Cells {
			if f.Cells[n] != g.Cells[n] {
				t.Fatalf("case %d: Fill(%d,%d,%d,%d) on %dx%d: cell %d,%d %+v, Set gives %+v", i, x, y, rw, rh, w, h, n%w, n/w, f.Cells[n], g.Cells[n])
			}
		}
	}
}

// A pane whose program holds its output is drawn from its render state,
// which the terminal has since moved past: a row the drawer reads then
// gets no link from the terminal (whose cell there may hold another
// link now), and gets its own once the hold ends.
func TestHeldDrawLooksNoLinkUp(t *testing.T) {
	d := newDrawer(t)
	term := paneTerm(t, 12, 2, osc8("https://a", "LINK"))
	rs, err := libghostty.NewRenderState()
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	if err := rs.Update(term); err != nil {
		t.Fatal(err)
	}
	// The hold: the terminal moves on, the render state doesn't.
	term.VTWrite([]byte("\x1b[1;1H" + osc8("https://b", "LINK")))
	f := NewFrame(12, 2)
	if _, err := d.Draw(f, rs, 0, 0, 12, 2, false, Links{Term: term, Scope: "p", Held: true}); err != nil {
		t.Fatal(err)
	}
	if l := f.At(0, 0).Link; l != nil {
		t.Errorf("held: a link %q looked up past the render state", l.uri)
	}
	if d.Pending() {
		t.Error("a held row counted as pending")
	}
	if err := rs.Update(term); err != nil {
		t.Fatal(err)
	}
	g := NewFrame(12, 2)
	if _, err := d.Draw(g, rs, 0, 0, 12, 2, false, Links{Term: term, Scope: "p"}); err != nil {
		t.Fatal(err)
	}
	if l := g.At(0, 0).Link; l == nil || l.uri != "https://b" {
		t.Errorf("after the hold: link %+v, want https://b", l)
	}
}

// An echo of a narrow cell that isn't ASCII is not written bare: the
// outer terminal may give it another width, so the cursor is placed.
func TestNarrowNonASCIIEchoPlaced(t *testing.T) {
	for _, ch := range []string{"é", "·", "م"} { // the last a width Unicode is sure of
		var out bytes.Buffer
		r := New(&out)
		got := drawSeq(t, r, &out, textFrame(10, 1, "$ ", Cursor{X: 2, Visible: true}), textFrame(10, 1, "$ "+ch, Cursor{X: 3, Visible: true}))
		if got[1] == ch || !strings.Contains(got[1], "\x1b[1;4H") {
			t.Errorf("%s: the echo wrote %q", ch, got[1])
		}
	}
}
