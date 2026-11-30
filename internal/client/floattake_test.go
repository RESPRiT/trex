package client

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/rex"
)

// tookAll reports whether calls hold a take (own_block, mode take) of
// each of blocks.
func tookAll(t *testing.T, calls []call, blocks ...string) bool {
	t.Helper()
	var took []string
	for _, cl := range calls {
		if cl.Method != "session.own_block" {
			continue
		}
		var p struct {
			IDs  []string `json:"block_ids"`
			Mode string   `json:"mode"`
		}
		if err := json.Unmarshal([]byte(cl.Payload), &p); err != nil {
			t.Fatal(err)
		}
		if p.Mode == "take" {
			took = append(took, p.IDs...)
		}
	}
	for _, b := range blocks {
		if !slices.Contains(took, b) {
			return false
		}
	}
	return true
}

// Every interaction with a floating pane that would take the window on a
// tiled pane takes it, the window's other panes with the floating one,
// under window-size latest: another client owns all four panes (the
// tiled b0 and b2, the floating layer's b9 | b8) when trex's user
// types into the float, clicks it or its box, drags its box, its split
// or (with Alt) the pane, Ctrl-drags out a new one, or runs a float
// command; and so does a drag of a tiled border. Drags were not use
// before: their bindings run at the first motion, and a motion's calls
// aren't use; nor was a click on a floating pane already focused and in
// front, which sends nothing.
func TestFloatInteractionsTake(t *testing.T) {
	type geo struct {
		outer, b9, b0 layout.Rect
	}
	press := func(x, y int, mod uv.KeyMod) uv.Event {
		return uv.MouseClickEvent{X: x, Y: y, Button: left, Mod: mod}
	}
	motion := func(x, y int, mod uv.KeyMod) uv.Event {
		return uv.MouseMotionEvent{X: x, Y: y, Button: left, Mod: mod}
	}
	release := func(x, y int, mod uv.KeyMod) uv.Event {
		return uv.MouseReleaseEvent{X: x, Y: y, Button: left, Mod: mod}
	}
	drag := func(mod uv.KeyMod, from, to [2]int) []uv.Event {
		return []uv.Event{press(from[0], from[1], mod), motion(to[0], to[1], mod), release(to[0], to[1], mod)}
	}
	for _, tc := range []struct {
		name  string
		focus string
		do    func(g geo) []uv.Event
		cmd   string
		// status is pane-border-status, for the box's controls.
		status string
	}{
		{name: "key", focus: "b9", do: func(geo) []uv.Event { return []uv.Event{uv.KeyPressEvent(key("a"))} }},
		{name: "click on the float", focus: "b0", do: func(g geo) []uv.Event {
			return []uv.Event{press(g.b9.X+1, g.b9.Y+1, 0), release(g.b9.X+1, g.b9.Y+1, 0)}
		}},
		{name: "click on the float, focused and in front", focus: "b9", do: func(g geo) []uv.Event {
			return []uv.Event{press(g.b9.X+1, g.b9.Y+1, 0), release(g.b9.X+1, g.b9.Y+1, 0)}
		}},
		{name: "drag the tiled border", focus: "b0", do: func(g geo) []uv.Event {
			x, y := g.b0.X+g.b0.W, g.b0.Y+g.b0.H-1 // below the float
			return drag(0, [2]int{x, y}, [2]int{x + 3, y})
		}},
		{name: "click on its box", focus: "b0", do: func(g geo) []uv.Event {
			return []uv.Event{press(g.outer.X, g.outer.Y+2, 0), release(g.outer.X, g.outer.Y+2, 0)}
		}},
		{name: "resize its box", focus: "b8", do: func(g geo) []uv.Event { // b8 is the corner's pane
			c := [2]int{g.outer.X + g.outer.W - 1, g.outer.Y + g.outer.H - 1}
			return drag(0, c, [2]int{c[0] + 2, c[1] + 1})
		}},
		{name: "move by its top edge", focus: "b9", do: func(g geo) []uv.Event {
			return drag(0, [2]int{g.outer.X + 3, g.outer.Y}, [2]int{g.outer.X + 5, g.outer.Y + 1})
		}},
		{name: "alt drag", focus: "b9", do: func(g geo) []uv.Event {
			return drag(uv.ModAlt, [2]int{g.b9.X + 1, g.b9.Y + 1}, [2]int{g.b9.X + 3, g.b9.Y + 2})
		}},
		{name: "drag its split", focus: "b9", do: func(g geo) []uv.Event {
			x := g.b9.X + g.b9.W
			return drag(0, [2]int{x, g.b9.Y + 1}, [2]int{x + 2, g.b9.Y + 1})
		}},
		{name: "ctrl drag a new one", focus: "b9", do: func(geo) []uv.Event {
			return drag(uv.ModCtrl, [2]int{50, 16}, [2]int{55, 18})
		}},
		{name: "click its zoom control", focus: "b0", status: "top-floating", do: func(g geo) []uv.Event {
			x := g.outer.X + g.outer.W - 6
			return []uv.Event{press(x, g.outer.Y, 0), release(x, g.outer.Y, 0)}
		}},
		{name: "click its kill control", focus: "b0", status: "bottom-floating", do: func(g geo) []uv.Event {
			x, y := g.outer.X+g.outer.W-3, g.outer.Y+g.outer.H-1
			return []uv.Event{press(x, y, 0), release(x, y, 0)}
		}},
		{name: "move-pane", focus: "b9", cmd: "move-pane -X 1"},
		{name: "resize-pane", focus: "b9", cmd: "resize-pane -R 2"},
		{name: "minimize-pane", focus: "b9", cmd: "minimize-pane"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t, func(f *fakeRex) {
					f.paneCalls = true
					w := &f.layout.Windows[0]
					w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:f", Kind: "floating", Bounds: [4]float64{0.1, 0.1, 0.6, 0.6},
						Layout: &rex.Node{Split: &rex.Split{SplitID: "fs", Direction: "horizontal", Ratio: 0.5,
							Before: rex.Node{BlockID: "b9"}, After: rex.Node{BlockID: "b8"}}},
						Blocks: []rex.Block{{BlockID: "b9", Owner: "me"}, {BlockID: "b8", Owner: "me"}}})
					w.FocusedBlockID = tc.focus
				})
				c.w, c.h = 60, 20
				c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
				addDrawer(t, c)
				startLoop(t, c)
				synctest.Wait()
				if tc.status != "" {
					onLoop(t, c, func() {
						if err := runCmd(c, SrcPrompt, "set -g pane-border-status "+tc.status); err != nil {
							t.Error(err)
						}
					})
				}
				for _, b := range []string{"b0", "b2", "b9", "b8"} {
					othersTake(f, b, 20, 5)
				}
				settle(time.Second)
				var g geo
				onLoop(t, c, func() {
					if len(c.lay.Floats) != 1 {
						t.Errorf("floats %+v", c.lay.Floats)
						return
					}
					g.outer = c.lay.Floats[0].Outer
					g.b9, _ = c.paneRect("b9")
					g.b0, _ = c.paneRect("b0")
					if tc.status != "" && len(c.mouse.ctls) != 1 {
						t.Errorf("controls drawn %+v", c.mouse.ctls)
					}
				})
				l.sent()
				if tc.cmd != "" {
					onLoop(t, c, func() {
						if err := runCmd(c, SrcPrompt, tc.cmd); err != nil {
							t.Errorf("%s: %v", tc.cmd, err)
						}
					})
				}
				if tc.do != nil {
					for _, e := range tc.do(g) {
						onLoop(t, c, func() { c.handleInput(e) })
						settle(time.Millisecond)
					}
				}
				settle(time.Second)
				if calls := l.sent(); !tookAll(t, calls, "b0", "b2") {
					t.Errorf("sent %v, want b0 and b2 taken", calls)
				}
			})
		})
	}
}

// The dots outside a window another client sized stay inert under
// window-size latest too: a click, a drag or the wheel there sends
// nothing, a floating pane in the window or not.
func TestOutsideDotsInertLatest(t *testing.T) {
	c, rec := outsideClient(t, 40, 12, floatOutside([4]float64{0.25, 0, 0.5, 0.5}), map[string][2]int{"b0": {20, 6}, "b9": {8, 1}}, modeButton)
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	redraw(t, c)
	rec.calls = nil
	for _, at := range [][2]int{{30, 2}, {5, 9}, {39, 10}} {
		click(c, at[0], at[1], left, 0)
		mpressAt(c, at[0], at[1])
		mdrag(c, at[0]-3, at[1])
		mreleaseAt(c, at[0]-3, at[1])
		wheel(c, at[0], at[1], true)
		pump(c)
		if calls := rec.sent(); len(calls) != 0 {
			t.Errorf("at %v: sent %v", at, calls)
		}
	}
}

// otherSnapshot is a w x h terminal's snapshot showing lines, then the
// resize message every stream sends next: a mirror at another client's
// size.
func otherSnapshot(t *testing.T, w, h int, lines ...string) []byte {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(uint16(w), uint16(h)), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	src.VTWrite([]byte(strings.Join(lines, "\r\n")))
	snap, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return append(snap, fmt.Sprintf(resizeMsg, w, h)...)
}

// Every drag that takes the window works in a window another client
// sized smaller, whenever the take lands: right after the press (a
// press on a floating pane or its box is a click, which takes), after
// the first motion, or after the release. The gesture keeps the window
// at the size drawn at the press (gestureFreeze), so the box, edge or
// line follows the pointer throughout; at the release the window takes
// trex's size. Before, a press that took found no box at its cell by
// the first motion and the drag did nothing, and a take landing
// mid-drag made the box jump and shrink.
func TestDragsAcrossTake(t *testing.T) {
	type geo struct {
		outer, b9, b0 layout.Rect
		outside       bool
	}
	type kind struct {
		name string
		at   func(g geo) (int, int, uv.KeyMod)
		// under is where the dragged thing is, for the pointer to be at
		// (a line's row -1: any).
		under func(g, start geo, px, py int) [2]int
	}
	kinds := []kind{
		{"corner", func(g geo) (int, int, uv.KeyMod) {
			return g.outer.X + g.outer.W - 1, g.outer.Y + g.outer.H - 1, 0
		}, func(g, _ geo, _, _ int) [2]int { return [2]int{g.outer.X + g.outer.W - 1, g.outer.Y + g.outer.H - 1} }},
		{"top edge", func(g geo) (int, int, uv.KeyMod) { return g.outer.X + 3, g.outer.Y, 0 },
			func(g, s geo, px, py int) [2]int {
				return [2]int{g.outer.X + px - s.outer.X, g.outer.Y + py - s.outer.Y}
			}},
		{"alt", func(g geo) (int, int, uv.KeyMod) { return g.b9.X + 1, g.b9.Y + 1, uv.ModAlt },
			func(g, s geo, px, py int) [2]int {
				return [2]int{g.outer.X + px - s.outer.X, g.outer.Y + py - s.outer.Y}
			}},
		{"float split", func(g geo) (int, int, uv.KeyMod) { return g.b9.X + g.b9.W, g.b9.Y + 1, 0 },
			func(g, _ geo, _, _ int) [2]int { return [2]int{g.b9.X + g.b9.W, -1} }},
		{"tiled border", func(g geo) (int, int, uv.KeyMod) { return g.b0.X + g.b0.W, g.b0.Y + g.b0.H - 1, 0 },
			func(g, _ geo, _, _ int) [2]int { return [2]int{g.b0.X + g.b0.W, -1} }},
	}
	for _, k := range kinds {
		for _, lands := range []string{"after the press", "mid-drag", "after the release"} {
			t.Run(k.name+", "+lands, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, f, l := loopClient(t, func(f *fakeRex) {
						f.paneCalls = true
						splitIDs(f)
						w := &f.layout.Windows[0]
						w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:f", Kind: "floating", Bounds: [4]float64{0.1, 0.1, 0.6, 0.6},
							Layout: &rex.Node{Split: &rex.Split{SplitID: "fs", Direction: "horizontal", Ratio: 0.5,
								Before: rex.Node{BlockID: "b9"}, After: rex.Node{BlockID: "b8"}}},
							Blocks: []rex.Block{{BlockID: "b9", Owner: "me"}, {BlockID: "b8", Owner: "me"}}})
						w.FocusedBlockID = "b9"
					})
					c.w, c.h = 60, 20
					c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
					addDrawer(t, c)
					startLoop(t, c)
					synctest.Wait()
					for _, b := range []string{"b0", "b2", "b9", "b8"} {
						othersTake(f, b, 20, 7)
						f.mustStream(t, b, 0).data <- otherSnapshot(t, 20, 7, "other")
					}
					settle(time.Second)
					read := func() (g geo) {
						onLoop(t, c, func() {
							g.outside = c.lay.Outside()
							if len(c.lay.Floats) > 0 {
								g.outer = c.lay.Floats[0].Outer
							}
							g.b9, _ = c.paneRect("b9")
							g.b0, _ = c.paneRect("b0")
						})
						return g
					}
					start := read()
					if !start.outside {
						t.Fatal("setup: the window isn't another client's size")
					}
					x, y, mod := k.at(start)
					l.sent()
					l.mu.Lock()
					l.holdOwn = true
					l.mu.Unlock()
					ev := func(e uv.Event) {
						onLoop(t, c, func() { c.handleInput(e) })
						settle(time.Millisecond)
					}
					ev(uv.MouseClickEvent{X: x, Y: y, Button: left, Mod: mod})
					if lands == "after the press" {
						l.releaseOwn()
						settle(time.Second)
					}
					acted := 0
					for i, d := range [][2]int{{1, 1}, {2, 1}, {3, 1}} {
						px, py := x+d[0], y+d[1]
						if k.name == "tiled border" || k.name == "corner" {
							py = y // along the window's last row, or the box's corner, inside the window drawn
						}
						if k.name == "corner" {
							py = y + d[1] - 1 + i%2
						}
						ev(uv.MouseMotionEvent{X: px, Y: py, Button: left, Mod: mod})
						if i == 0 && lands == "mid-drag" {
							l.releaseOwn()
						}
						settle(time.Second)
						for _, cl := range l.sent() {
							if cl.Method == "session.resize_layer" || cl.Method == "session.resize_pane" {
								acted++
							}
						}
						g := read()
						if !g.outside {
							t.Errorf("motion %d: the window took trex's size mid-drag", i)
						}
						got := k.under(g, start, x, y)
						if got[1] == -1 {
							got[1] = py
						}
						if got != [2]int{px, py} {
							t.Errorf("motion %d to %d,%d: the dragged %s is at %v", i, px, py, k.name, got)
						}
					}
					if acted == 0 {
						t.Errorf("the drag did nothing")
					}
					ev(uv.MouseReleaseEvent{X: x + 3, Y: y, Button: left, Mod: mod})
					settle(time.Second)
					if lands == "after the release" {
						l.releaseOwn()
						settle(time.Second)
					}
					var took bool
					onLoop(t, c, func() {
						ow := blockOwners(c.view)
						took = ow["b0"] == "me" && ow["b2"] == "me"
					})
					if g := read(); g.outside || !took {
						t.Errorf("after the release: outside %v, b0 and b2 trex's %v", g.outside, took)
					}
				})
			})
		}
	}
}

// A gesture's freeze lasts while its button is held, however long it is
// held still, and a lost release ends it on evidence: motion reporting
// no button, a key (so a terminal that never reports motion without a
// button recovers too), or the next press, which is then placed in the
// window as it is now; and so does the mouse turned off. Before, the freeze gave up after claimTimeout
// with the button still down.
func TestGestureFreezeUntilRelease(t *testing.T) {
	for _, ending := range []string{"hover", "key", "press", "mouse off"} {
		t.Run(ending, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t, func(f *fakeRex) { f.paneCalls = true })
				c.w, c.h = 60, 20
				c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
				addDrawer(t, c)
				startLoop(t, c)
				synctest.Wait()
				for _, b := range []string{"b0", "b2"} {
					othersTake(f, b, 20, 7)
					f.mustStream(t, b, 0).data <- otherSnapshot(t, 20, 7, "other")
				}
				settle(time.Second)
				outside := func() (o bool) {
					onLoop(t, c, func() { o = c.lay.Outside() })
					return o
				}
				if !outside() {
					t.Fatal("setup: the window isn't another client's size")
				}
				// A press on b2, unfocused: a click that takes; its release is lost.
				onLoop(t, c, func() { c.handleInput(uv.MouseClickEvent{X: 25, Y: 2, Button: left}) })
				settle(3 * claimTimeout)
				f.mu.Lock()
				took := f.owners["b0"] == "me"
				f.mu.Unlock()
				if !took {
					t.Fatal("the press took nothing")
				}
				if !outside() {
					t.Fatalf("with the button held, the window took trex's size")
				}
				l.sent()
				switch ending {
				case "hover":
					onLoop(t, c, func() { c.handleInput(uv.MouseMotionEvent{X: 40, Y: 15}) })
				case "key":
					onLoop(t, c, func() { c.handleInput(uv.KeyPressEvent(key("a"))) })
				case "press":
					// Where the dots were: in trex's window now, b2.
					onLoop(t, c, func() { c.handleInput(uv.MouseClickEvent{X: 50, Y: 15, Button: left}) })
				case "mouse off": // outside the input path (setMouse)
					onLoop(t, c, func() { c.setMouse(false) })
				}
				settle(time.Millisecond)
				if outside() {
					t.Errorf("after the %s: still another client's size", ending)
				}
				var ps []layout.Pane
				onLoop(t, c, func() { ps = append(ps, c.lay.Panes...) })
				for _, p := range ps {
					if got := f.sizeOf(p.BlockID); got != (size{p.Rect.W, p.Rect.H}) {
						t.Errorf("after the %s: %s's terminal is %v, drawn %dx%d", ending, p.BlockID, got, p.Rect.W, p.Rect.H)
					}
				}
				calls := l.sent()
				if ending == "key" {
					// The gesture ended, and the window was laid out,
					// before the key went.
					if i := slices.IndexFunc(calls, func(cl call) bool { return cl.Method == "client.key" }); i < 0 {
						t.Errorf("the key wasn't sent: %v", calls)
					}
				}
				if ending == "press" {
					var focus string
					onLoop(t, c, func() { focus = c.activeWindow().FocusedBlockID })
					if focus != "b2" {
						t.Errorf("the press, in the window as it is now, focused %q, want b2", focus)
					}
				}
			})
		})
	}
}

// Held still before the first motion, or mid-drag, however long, a drag
// in a window another client sized still works: the window keeps the
// size drawn at the press and the box follows the pointer.
func TestDragHeldStill(t *testing.T) {
	for _, tc := range []struct {
		name        string
		before, mid time.Duration
	}{
		{"2s before", 2 * time.Second, 0},
		{"3.5s before", 3500 * time.Millisecond, 0},
		{"7s before", 7 * time.Second, 0},
		{"4s mid-drag", 0, 4 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t, func(f *fakeRex) {
					f.paneCalls = true
					w := &f.layout.Windows[0]
					w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:f", Kind: "floating", Bounds: [4]float64{0.1, 0.1, 0.6, 0.6},
						Layout: &rex.Node{BlockID: "b9"}, Blocks: []rex.Block{{BlockID: "b9", Owner: "me"}}})
					w.FocusedBlockID = "b9"
				})
				c.w, c.h = 60, 20
				c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
				addDrawer(t, c)
				startLoop(t, c)
				synctest.Wait()
				for _, b := range []string{"b0", "b2", "b9"} {
					othersTake(f, b, 20, 7)
					f.mustStream(t, b, 0).data <- otherSnapshot(t, 20, 7, "other")
				}
				settle(time.Second)
				var o layout.Rect
				onLoop(t, c, func() { o = c.lay.Floats[0].Outer })
				x, y := o.X+3, o.Y // the top edge: a move
				ev := func(e uv.Event) {
					onLoop(t, c, func() { c.handleInput(e) })
					settle(time.Millisecond)
				}
				ev(uv.MouseClickEvent{X: x, Y: y, Button: left})
				settle(tc.before)
				l.sent()
				for i := 1; i <= 3; i++ {
					ev(uv.MouseMotionEvent{X: x + i, Y: y + 1, Button: left})
					settle(200 * time.Millisecond)
					if i == 1 {
						settle(tc.mid)
					}
					var g layout.Rect
					var out bool
					onLoop(t, c, func() { g, out = c.lay.Floats[0].Outer, c.lay.Outside() })
					if !out || g != (layout.Rect{X: o.X + i, Y: o.Y + 1, W: o.W, H: o.H}) {
						t.Errorf("motion %d: box %+v (outside %v), want %dx%d at %d,%d", i, g, out, o.W, o.H, o.X+i, o.Y+1)
					}
				}
				moves := 0
				for _, cl := range l.sent() {
					if cl.Method == "session.resize_layer" {
						moves++
					}
				}
				if moves == 0 {
					t.Errorf("the drag sent no resize_layer")
				}
				ev(uv.MouseReleaseEvent{X: x + 3, Y: y + 1, Button: left})
			})
		})
	}
}

// A press after a lost release, when the other client resized the
// window meanwhile: the stale gesture's freeze ends and the window is
// laid out again before the new press freezes it, so the new gesture
// works in the window as the other client sizes it now.
func TestPressAfterLostReleaseRelayouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := loopClient(t, func(f *fakeRex) { f.paneCalls = true })
		c.w, c.h = 60, 20
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		mustRun(t, c, "set -g window-size manual") // no takes: the other client keeps the window
		addDrawer(t, c)
		startLoop(t, c)
		synctest.Wait()
		for _, b := range []string{"b0", "b2"} {
			othersTake(f, b, 20, 7)
			f.mustStream(t, b, 0).data <- otherSnapshot(t, 20, 7, "other")
		}
		settle(time.Second)
		area := func() (a layout.Rect) {
			onLoop(t, c, func() { a = c.lay.Area })
			return a
		}
		first := area()
		onLoop(t, c, func() { c.handleInput(uv.MouseClickEvent{X: 5, Y: 2, Button: left}) })
		settle(time.Millisecond)
		// The other client resizes; the release was lost.
		for _, b := range []string{"b0", "b2"} {
			othersTake(f, b, 25, 9)
			f.mustStream(t, b, 0).data <- []byte(fmt.Sprintf(resizeMsg, 25, 9))
		}
		settle(time.Second)
		if a := area(); a != first {
			t.Fatalf("frozen: area %+v, want %+v still", a, first)
		}
		onLoop(t, c, func() { c.handleInput(uv.MouseClickEvent{X: 5, Y: 2, Button: left}) })
		settle(time.Millisecond)
		var frozen gestureFreeze
		onLoop(t, c, func() { frozen = c.mouse.freeze })
		if a := area(); a == first || !frozen.on || frozen.w != a.W || frozen.h != a.H {
			t.Errorf("the new press: area %+v, frozen %+v; want the other client's new size", a, frozen)
		}
	})
}

// A take that a hover sent (under window-size latest, hover over a pane
// whose program asks for every motion is use) and that lands mid-drag
// doesn't move the box: the gesture keeps the window at the size drawn
// at the press, as for the drag's own take. (No hover comes during a
// drag: motion reports its button; motion reporting none ends the
// gesture, its release lost.)
func TestHoverTakeMidDrag(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, func(f *fakeRex) {
			f.paneCalls = true
			w := &f.layout.Windows[0]
			w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:f", Kind: "floating", Bounds: [4]float64{0.1, 0.1, 0.5, 0.5},
				Layout: &rex.Node{BlockID: "b9"}, Blocks: []rex.Block{{BlockID: "b9", Owner: "me"}}})
			w.FocusedBlockID = "b9"
		})
		c.w, c.h = 60, 20
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		addDrawer(t, c)
		startLoop(t, c)
		synctest.Wait()
		for _, b := range []string{"b0", "b2", "b9"} {
			othersTake(f, b, 20, 7)
			setup := "other"
			if b == "b2" {
				setup = modeAny + "other"
			}
			f.mustStream(t, b, 0).data <- otherSnapshot(t, 20, 7, setup)
		}
		settle(time.Second)
		var o, b2 layout.Rect
		var outside bool
		onLoop(t, c, func() {
			o, outside = c.lay.Floats[0].Outer, c.lay.Outside()
			b2, _ = c.paneRect("b2")
		})
		if !outside {
			t.Fatal("setup: the window isn't another client's size")
		}
		l.mu.Lock()
		l.holdOwn = true
		l.mu.Unlock()
		l.sent()
		// Hover over b2, below the float: its take is held.
		onLoop(t, c, func() { c.handleInput(uv.MouseMotionEvent{X: b2.X + b2.W - 2, Y: b2.Y + b2.H - 1}) })
		settle(time.Millisecond)
		if calls := l.sent(); !tookAll(t, calls, "b0", "b2") {
			t.Fatalf("the hover took nothing: %v", calls)
		}
		x, y := o.X+3, o.Y // the top edge: a move
		ev := func(e uv.Event) {
			onLoop(t, c, func() { c.handleInput(e) })
			settle(time.Millisecond)
		}
		ev(uv.MouseClickEvent{X: x, Y: y, Button: left})
		for i := 1; i <= 3; i++ {
			ev(uv.MouseMotionEvent{X: x + i, Y: y + 1, Button: left})
			if i == 1 {
				l.releaseOwn() // the hover's take lands
			}
			settle(time.Second)
			var g layout.Rect
			onLoop(t, c, func() { g, outside = c.lay.Floats[0].Outer, c.lay.Outside() })
			if !outside || g.X != o.X+i || g.Y != o.Y+1 || g.W != o.W || g.H != o.H {
				t.Errorf("motion %d: box %+v (outside %v), want %dx%d at %d,%d", i, g, outside, o.W, o.H, o.X+i, o.Y+1)
			}
		}
		ev(uv.MouseReleaseEvent{X: x + 3, Y: y + 1, Button: left})
		settle(time.Second)
		onLoop(t, c, func() { outside = c.lay.Outside() })
		if outside {
			t.Errorf("after the release: still another client's size")
		}
	})
}
