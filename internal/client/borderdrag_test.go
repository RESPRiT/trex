package client

import (
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/rex"
)

// wantResizes is the resize_pane calls setSplitRatio makes for ts, from a
// layout no call has moved yet: none for a line that stays in its cell.
func wantResizes(ts []layout.Target) []resizeArgs {
	var out []resizeArgs
	for _, t := range ts {
		b := t.Border
		if b.Cells(t.Ratio) == b.Cells(b.Ratio) {
			continue
		}
		dir := "horizontal"
		if !b.Vertical() {
			dir = "vertical"
		}
		out = append(out, resizeArgs{"sess", dir, b.Before, b.After, b.RatioFor(b.Cells(t.Ratio))})
	}
	return out
}

func sameResizes(got, want []resizeArgs) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func mpressAt(c *Client, x, y int) { c.handleInput(uv.MouseClickEvent{X: x, Y: y, Button: left}) }
func mreleaseAt(c *Client, x, y int) {
	c.handleInput(uv.MouseReleaseEvent{X: x, Y: y, Button: left})
}

// setLayout replaces window 0's tiled layout with n, holding blocks, and
// lays it out again.
func setLayout(t *testing.T, c *Client, n *rex.Node, blocks ...string) {
	t.Helper()
	l := &c.view.Windows[0].Layers[0]
	l.Layout, l.Blocks = n, nil
	for _, b := range blocks {
		l.Blocks = append(l.Blocks, rex.Block{BlockID: b, Owner: "me"})
		if c.panes[b] == nil {
			c.panes[b] = &paneState{p: modePane(t, b, modeButton)}
		}
	}
	c.applyView()
	redraw(t, c)
}

func leaf(b string) rex.Node { return rex.Node{BlockID: b} }

func split(id, dir string, ratio float64, before, after rex.Node) rex.Node {
	return rex.Node{Split: &rex.Split{SplitID: id, Direction: dir, Ratio: ratio, Before: before, After: after}}
}

// grid is a 2x2 layout: s0 a column between s1 (b0 above b3) and s2 (b2
// above b4), whose rows meet the column at the same row.
func grid(t *testing.T, c *Client) {
	t.Helper()
	n := split("s0", "horizontal", 0.5, split("s1", "vertical", 0.5, leaf("b0"), leaf("b3")),
		split("s2", "vertical", 0.5, leaf("b2"), leaf("b4")))
	setLayout(t, c, &n, "b0", "b2", "b3", "b4")
}

// dragCase presses at from, drags to each of moves and lets go at the
// last, checking that each event sends what DragRatios gives for the
// lines the press picked up (the fake link answers at once and sends no
// view, so the layout stays as it was at the press).
func dragCase(t *testing.T, c *Client, rec *fakeLink, from [2]int, moves ...[2]int) {
	t.Helper()
	lines := c.lay.FindBorders(from[0], from[1], nil)
	if len(lines) == 0 {
		t.Fatalf("no border at %v", from)
	}
	mpressAt(c, from[0], from[1])
	pump(c)
	rec.calls = nil
	for i, m := range moves {
		want := wantResizes(c.lay.DragRatios(lines, m[0]-from[0], m[1]-from[1], nil))
		if len(want) == 0 {
			t.Fatalf("move %v asks for nothing: a useless case", m)
		}
		if i == len(moves)-1 {
			mreleaseAt(c, m[0], m[1])
		} else {
			mdrag(c, m[0], m[1])
		}
		pump(c)
		if got := resizes(t, rec.calls); !sameResizes(got, want) {
			t.Errorf("to %v: %+v, want %+v", m, got, want)
		}
		rec.calls = nil
	}
	if c.mouse.drag != nil || c.mouse.held != 0 {
		t.Errorf("after the release: handler %v, held %b", c.mouse.drag, c.mouse.held)
	}
}

// Dragging a column border, a row border or a junction asks for the
// lines where the pointer is, each motion and at the release.
func TestBorderDrag(t *testing.T) {
	t.Run("column", func(t *testing.T) {
		c, rec := mouseClient(t)
		dragCase(t, c, rec, [2]int{20, 3}, [2]int{25, 3}, [2]int{30, 1}, [2]int{12, 5})
	})
	t.Run("row", func(t *testing.T) {
		c, rec := mouseClient(t)
		n := split("r0", "vertical", 0.5, leaf("b0"), leaf("b2"))
		setLayout(t, c, &n, "b0", "b2")
		b, ok := c.lay.Border("r0")
		if !ok || b.Vertical() {
			t.Fatalf("row %+v %v", b, ok)
		}
		y := b.Pos()
		dragCase(t, c, rec, [2]int{10, y}, [2]int{10, y + 2}, [2]int{30, y - 3}, [2]int{5, y + 1})
	})
	t.Run("junction", func(t *testing.T) {
		c, rec := mouseClient(t)
		grid(t, c)
		col, _ := c.lay.Border("s0")
		row, _ := c.lay.Border("s1")
		at := [2]int{col.Pos(), row.Pos()}
		if n := len(c.lay.FindBorders(at[0], at[1], nil)); n != 3 {
			t.Fatalf("junction picks up %d lines, want 3", n)
		}
		dragCase(t, c, rec, at, [2]int{at[0] + 3, at[1] + 2}, [2]int{at[0] - 4, at[1] - 1})
	})
}

// A burst of motions while a call is out sends one more call, the
// newest, when it is answered; the release's position is sent last.
func TestBorderDragCoalesces(t *testing.T) {
	c, rec := mouseClient(t)
	b := testBorder(t, c)
	hold(rec, "session.resize_pane")
	mpressAt(c, 20, 3)
	for x := 21; x <= 30; x++ {
		mdrag(c, x, 3)
	}
	if got := resizes(t, rec.calls); len(got) != 1 || got[0].Ratio != b.RatioAt(21) {
		t.Fatalf("burst: %+v, want 21 alone", got)
	}
	mreleaseAt(c, 33, 3)
	rec.releaseOne()
	pump(c)
	got := resizes(t, rec.calls)
	if len(got) != 2 || got[1].Ratio != b.RatioAt(33) {
		t.Errorf("after the answer: %+v, want 21 then 33", got)
	}
}

// A click on a border, with no motion, sends no resize; resize-pane -M
// run as a command, with no mouse event, sends nothing and shows no
// message, as tmux's says nothing outside a mouse border drag.
func TestBorderClickNoResize(t *testing.T) {
	c, rec := mouseClient(t)
	click(c, 20, 3, left, 0)
	pump(c)
	if got := resizes(t, rec.calls); len(got) != 0 {
		t.Errorf("click: %+v", got)
	}
	mustRun(t, c, "resize-pane -M")
	pump(c)
	if len(rec.calls) != 0 || c.message != "" {
		t.Errorf("resize-pane -M: %v %q", rec.calls, c.message)
	}
}

// The drag ends, the rest of its gesture doing nothing, when the window
// shown changes or a zoom toggles; the next gesture drags again.
func TestBorderDragEndsEarly(t *testing.T) {
	for _, tt := range []struct {
		name         string
		change, back func(c *Client)
	}{
		{"window", func(c *Client) { setWin(c, "w1") }, func(c *Client) { setWin(c, "w0") }},
		{"zoom", func(c *Client) { v := c.view; v.Windows[0].TiledZoomedBlockID, v.Windows[0].ZoomedBlockID = "b0", "b0" },
			func(c *Client) { v := c.view; v.Windows[0].TiledZoomedBlockID, v.Windows[0].ZoomedBlockID = "", "" }},
		{"split gone", func(c *Client) {
			v := c.view
			v.Windows[0].Layers[0].Layout = &rex.Node{BlockID: "b0"}
		}, func(c *Client) { v := c.view; v.Windows[0].Layers[0].Layout = testView().Windows[0].Layers[0].Layout }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, rec := mouseClient(t)
			c.view.Windows[0].Layers[0].Layout.Split.SplitID = "s0"
			c.applyView()
			mpressAt(c, 20, 3)
			mdrag(c, 25, 3)
			pump(c)
			if got := resizes(t, rec.calls); len(got) != 1 {
				t.Fatalf("first drag: %+v", got)
			}
			rec.calls = nil
			tt.change(c)
			c.applyView()
			tt.back(c)
			c.view.Windows[0].Layers[0].Layout.Split.SplitID = "s0"
			c.applyView()
			mdrag(c, 28, 3)
			mreleaseAt(c, 29, 3)
			pump(c)
			if got := resizes(t, rec.calls); len(got) != 0 {
				t.Errorf("after the change: %+v", got)
			}
			mpressAt(c, 20, 3)
			mdrag(c, 23, 3)
			mreleaseAt(c, 23, 3)
			pump(c)
			if got := resizes(t, rec.calls); len(got) != 1 || got[0].Ratio != 23.0/39 {
				t.Errorf("next gesture: %+v", got)
			}
		})
	}
}

// With the mouse off, or turned off mid-drag, nothing is resized; focus
// out mid-drag sends nothing more either.
func TestBorderDragMouseOff(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	mpressAt(c, 20, 3)
	mdrag(c, 25, 3)
	mreleaseAt(c, 25, 3)
	pump(c)
	if len(rec.calls) != 0 {
		t.Errorf("-mouse off: %v", rec.calls)
	}

	for _, end := range []func(c *Client){
		func(c *Client) { mustRun(t, c, "set -g mouse off") },
		func(c *Client) { c.handleInput(uv.BlurEvent{}) },
	} {
		c, rec := mouseClient(t)
		mustRun(t, c, "set -g mouse on")
		mpressAt(c, 20, 3)
		mdrag(c, 25, 3)
		pump(c)
		rec.calls = nil
		end(c)
		mdrag(c, 28, 3)
		mreleaseAt(c, 28, 3)
		pump(c)
		if got := resizes(t, rec.calls); len(got) != 0 || c.mouse.drag != nil {
			t.Errorf("ended mid-drag: %+v, handler %v", got, c.mouse.drag)
		}
	}
}

// A floating layer's box isn't a border drag (it resizes the layer:
// floatdrag_test.go), its split is (a resize_pane of that split), and a
// tiled border under a float is never hit.
func TestBorderDragFloats(t *testing.T) {
	cover := func(v *rex.View) { viewLayerOf(v, blkA).Bounds = [4]float64{0.4, 0.4, 0.3, 0.3} }
	c, rec := floatClient(t, 40, 14, cover, "")
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	found := map[string]bool{}
	for y := 0; y < c.h-1; y++ {
		for x := 0; x < c.w; x++ {
			var what string
			switch top := c.lay.Top(x, y).Kind; {
			case top == layout.TopFloatBox:
				what = "box"
			case top == layout.TopFloatSplit:
				what = "float split"
			case c.lay.IsBorder(x, y) && top != layout.TopBorder:
				what = "tiled border under a float"
			default:
				continue
			}
			found[what] = true
			rec.calls = nil
			mpressAt(c, x, y)
			mdrag(c, x+2, y+1)
			mreleaseAt(c, x+2, y+1)
			pump(c)
			if got := resizes(t, rec.calls); (len(got) != 0) != (what == "float split") {
				t.Errorf("%s at %d,%d: %+v", what, x, y, got)
			}
		}
	}
	for _, w := range []string{"box", "float split", "tiled border under a float"} {
		if !found[w] {
			t.Errorf("no %s in the layout", w)
		}
	}

	// The visible part of a tiled border still drags with the float there.
	for y := 0; y < c.h-1; y++ {
		if c.lay.Top(20, y).Kind != layout.TopBorder {
			continue
		}
		if b, ok := c.lay.FindBorder(20, y); !ok || !b.Vertical() {
			t.Fatalf("no column border at 20,%d", y)
		}
		rec.calls = nil
		mpressAt(c, 20, y)
		mdrag(c, 23, y)
		mreleaseAt(c, 23, y)
		pump(c)
		if got := resizes(t, rec.calls); len(got) == 0 {
			t.Errorf("visible tiled border at 20,%d: nothing sent", y)
		}
		return
	}
	t.Error("no visible tiled border at column 20")
}

// Against the fake server: the line follows the drag, each view placing
// it where the pointer is, and lands where the button is let go; dragged
// past the window's edge it stops at the minimum.
func TestBorderDragServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, splitIDs)
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		startLoop(t, c)
		synctest.Wait()
		ev := func(e uv.Event) {
			onLoop(t, c, func() { c.handleInput(e) })
			settle(time.Second)
		}
		ev(uv.MouseClickEvent{X: 20, Y: 3, Button: left})
		for _, x := range []int{26, 31, 17} {
			ev(uv.MouseMotionEvent{X: x, Y: 3, Button: left})
			onLoop(t, c, func() {
				if p := linePos(c, "s0"); p != x {
					t.Errorf("dragged to %d: line at %d", x, p)
				}
			})
		}
		l.calls = nil
		ev(uv.MouseReleaseEvent{X: 9, Y: 4, Button: left})
		onLoop(t, c, func() {
			if p := linePos(c, "s0"); p != 9 {
				t.Errorf("released at 9: line at %d", p)
			}
			if r, _ := c.paneRect("b0"); r.W != 9 {
				t.Errorf("b0 %d wide, want 9", r.W)
			}
		})
		if got := resizes(t, l.calls); len(got) != 1 {
			t.Errorf("release: %+v, want one call", got)
		}

		// To the window's edges: the line stops a cell short, each pane
		// keeping one column; the release there sends nothing more.
		ev(uv.MouseClickEvent{X: 9, Y: 3, Button: left})
		for _, m := range [][2]int{{39, 38}, {0, 1}} {
			ev(uv.MouseMotionEvent{X: m[0], Y: 3, Button: left})
			onLoop(t, c, func() {
				if p := linePos(c, "s0"); p != m[1] {
					t.Errorf("dragged to %d: line at %d, want %d", m[0], p, m[1])
				}
			})
		}
		l.calls = nil
		ev(uv.MouseReleaseEvent{X: 0, Y: 3, Button: left})
		if got := resizes(t, l.calls); len(got) != 0 {
			t.Errorf("release at the edge: %+v", got)
		}
	})
}
