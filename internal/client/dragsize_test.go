package client

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/rex"
)

// paneResizes are the sizes of the terminal.resize calls in calls for
// block, in order.
func paneResizes(t *testing.T, calls []call, block string) []size {
	t.Helper()
	var out []size
	for _, cl := range calls {
		if cl.Method != "com.superlogical.terminal.resize" {
			continue
		}
		var p struct {
			Block string `json:"block_id"`
			Args  struct {
				C int `json:"columns"`
				R int `json:"rows"`
			} `json:"args"`
		}
		if err := json.Unmarshal([]byte(cl.Payload), &p); err != nil {
			t.Fatal(err)
		}
		if p.Block == block {
			out = append(out, size{p.Args.C, p.Args.R})
		}
	}
	return out
}

// dragLoopClient is a loop client on a fake server whose window has a
// floating layer layer:f (b9, trex's, focused), the mouse on.
func dragLoopClient(t *testing.T, setup ...func(*fakeRex)) (*Client, *fakeRex, *fakeLink) {
	t.Helper()
	c, f, l := loopClient(t, append([]func(*fakeRex){func(f *fakeRex) {
		w := &f.layout.Windows[0]
		w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:f", Kind: "floating", Bounds: [4]float64{0.1, 0.1, 0.5, 0.5},
			Layout: &rex.Node{BlockID: "b9"}, Blocks: []rex.Block{{BlockID: "b9", Owner: "me"}}})
		w.FocusedBlockID = "b9"
	}}, setup...)...)
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	addDrawer(t, c)
	return c, f, l
}

// Dragging a floating pane's corner around resizes its box at each
// motion, but its terminal only once, to the final size, after the
// release: a burst of resizes makes a shell redraw its prompt for one
// width into a terminal already at another, which garbles the server's
// screen (seen live with zsh, the user's report). The server answers
// each resize_layer and sends its view meanwhile, and the pane's program
// writes output throughout.
func TestFloatDragSizesOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := dragLoopClient(t)
		startLoop(t, c)
		synctest.Wait()
		s := f.mustStream(t, "b9", 0)
		s.data <- snapshot(t, "user@host ~ % ")
		settle(time.Second)
		ev := func(e uv.Event) {
			onLoop(t, c, func() { c.handleInput(e) })
			settle(time.Millisecond)
		}
		var o struct{ x, y int }
		var start size
		onLoop(t, c, func() {
			r := c.lay.Floats[0].Outer
			o.x, o.y = r.X+r.W-1, r.Y+r.H-1
			start = c.sizes["b9"]
		})
		l.sent()
		ev(uv.MouseClickEvent{X: o.x, Y: o.y, Button: left})
		moves := [][2]int{{30, 8}, {8, 3}, {38, 7}, {6, 2}, {25, 8}, {12, 4}, {35, 8}, {20, 6}}
		boxes := map[size]bool{}
		for i, m := range moves {
			ev(uv.MouseMotionEvent{X: m[0], Y: m[1], Button: left})
			s.data <- fmt.Appendf(nil, "\rhaha %d", i)
			settle(time.Millisecond)
			onLoop(t, c, func() {
				r := c.lay.Floats[0].Inner
				boxes[size{r.W, r.H}] = true
			})
		}
		if len(boxes) < 4 {
			t.Fatalf("the box took %d sizes during the drag, want it to follow the pointer", len(boxes))
		}
		if got := paneResizes(t, l.sent(), "b9"); len(got) != 0 {
			t.Errorf("during the drag b9 was resized %v, want not at all", got)
		}
		ev(uv.MouseReleaseEvent{X: 20, Y: 6, Button: left})
		settle(time.Second)
		var want size
		onLoop(t, c, func() {
			r := c.lay.Floats[0].Inner
			want = size{r.W, r.H}
		})
		if want == start {
			t.Fatalf("the drag ended at the size it began: %v", want)
		}
		if got := paneResizes(t, l.sent(), "b9"); len(got) != 1 || got[0] != want {
			t.Errorf("after the release b9 was resized %v, want once, to %v", got, want)
		}
		if got := f.sizeOf("b9"); got != want {
			t.Errorf("b9's terminal is %v, want %v", got, want)
		}
	})
}

// A tiled border's drag holds the panes' sizes the same way: the line
// follows the pointer, the terminals are resized once, after the
// release.
func TestBorderDragSizesOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, splitIDs)
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		startLoop(t, c)
		synctest.Wait()
		ev := func(e uv.Event) {
			onLoop(t, c, func() { c.handleInput(e) })
			settle(time.Millisecond)
		}
		l.sent()
		ev(uv.MouseClickEvent{X: 20, Y: 3, Button: left})
		for _, x := range []int{26, 31, 17, 8, 33, 12} {
			ev(uv.MouseMotionEvent{X: x, Y: 3, Button: left})
			onLoop(t, c, func() {
				if p := linePos(c, "s0"); p != x {
					t.Errorf("dragged to %d: line at %d", x, p)
				}
			})
		}
		calls := l.sent()
		for _, b := range []string{"b0", "b2"} {
			if got := paneResizes(t, calls, b); len(got) != 0 {
				t.Errorf("during the drag %s was resized %v", b, got)
			}
		}
		ev(uv.MouseReleaseEvent{X: 9, Y: 3, Button: left})
		settle(time.Second)
		calls = l.sent()
		onLoop(t, c, func() {
			for _, lp := range c.lay.Panes {
				want := size{lp.Rect.W, lp.Rect.H}
				if got := paneResizes(t, calls, lp.BlockID); len(got) != 1 || got[0] != want {
					t.Errorf("after the release %s was resized %v, want once, to %v", lp.BlockID, got, want)
				}
			}
		})
	})
}

// terminal.resize isn't one of the server's ordered methods: two calls
// for one block out together may land in either order (measured on rex
// 0.1.0-preview.25: 50 sent without waiting were answered scrambled and
// left the terminal at one of the middle sizes). So a block has one call
// out, and the sizes asked meanwhile wait, the newest sent once it is
// answered: the terminal ends at the newest size.
func TestPaneSizeOneCallOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "com.superlogical.terminal.resize")
		for _, w := range []int{50, 60, 70} {
			onLoop(t, c, func() {
				c.w = w
				c.applyView()
			})
			synctest.Wait()
		}
		first := paneResizes(t, l.sent(), "b0")
		if len(first) != 1 {
			t.Fatalf("three sizes with a call out sent %v for b0, want one call", first)
		}
		var want size
		onLoop(t, c, func() {
			for _, lp := range c.lay.Panes {
				if lp.BlockID == "b0" {
					want = size{lp.Rect.W, lp.Rect.H}
				}
			}
		})
		if first[0] == want {
			t.Fatalf("the call out has the newest size already: %v", want)
		}
		l.releaseHeld()
		settle(time.Second)
		if got := paneResizes(t, l.sent(), "b0"); len(got) != 1 || got[0] != want {
			t.Errorf("once answered: sent %v for b0, want the newest, %v", got, want)
		}
		if got := f.sizeOf("b0"); got != want {
			t.Errorf("b0's terminal is %v, want %v", got, want)
		}
	})
}

// A size waiting behind a call out whose answer reaches the loop only
// after the connection dropped was never sent, and the call isn't
// lost: a resumed reattach sends it.
func TestQueuedSizeAcrossResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		pump(c)
		hold(rec, "com.superlogical.terminal.resize")
		c.w = 50
		c.applyView()
		rec.sent()
		c.w = 60
		c.applyView()
		var want size
		for _, lp := range c.lay.Panes {
			if lp.BlockID == "b0" {
				want = size{lp.Rect.W, lp.Rect.H}
			}
		}
		rec.releaseHeld() // answered; the answer is posted
		c.setLink(nil, "")
		pump(c) // the loop runs it with the connection gone
		l2 := newFakeLink()
		l2.resumed = true
		v := *c.view
		c.reattach(attempt{link: l2, clientID: "me", view: v})
		synctest.Wait()
		pump(c)
		if got := paneResizes(t, l2.sent(), "b0"); len(got) == 0 || got[len(got)-1] != want {
			t.Errorf("after the resumed reattach b0 got %v, want its newest size %v", got, want)
		}
	})
}

// A drag holds the panes' sizes for as long as its button is held, with
// no time limit (the user may hold still), and a lost release ends it on
// evidence: motion reporting no button (a terminal reporting every
// motion), a key, or the next press of the button. Then the sizes
// waiting are sent. (Here another client moves the line meanwhile; an
// outer resize would end the drag, its area changed.)
func TestSizeHoldUntilRelease(t *testing.T) {
	for _, ending := range []string{"hover", "key", "press"} {
		t.Run(ending, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t, splitIDs)
				c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
				startLoop(t, c)
				synctest.Wait()
				settle(time.Second)
				ev := func(e uv.Event) {
					onLoop(t, c, func() { c.handleInput(e) })
					settle(time.Millisecond)
				}
				ev(uv.MouseClickEvent{X: 20, Y: 3, Button: left})
				ev(uv.MouseMotionEvent{X: 24, Y: 3, Button: left})
				l.sent()
				f.mu.Lock()
				f.layout.Windows[0].Layers[0].Layout.Split.Ratio = 0.3
				f.changed()
				f.mu.Unlock()
				settle(time.Millisecond)
				var want size
				onLoop(t, c, func() {
					r, _ := c.paneRect("b0")
					want = size{r.W, r.H}
				})
				if got := f.sizeOf("b0"); got == want {
					t.Fatalf("setup: b0 is %v already", want)
				}
				settle(3 * claimTimeout) // held still, the button down
				if got := paneResizes(t, l.sent(), "b0"); len(got) != 0 {
					t.Fatalf("the button held: b0 resized %v", got)
				}
				switch ending {
				case "hover":
					ev(uv.MouseMotionEvent{X: 5, Y: 2})
				case "key":
					ev(uv.KeyPressEvent(key("a")))
				case "press":
					ev(uv.MouseClickEvent{X: 5, Y: 2, Button: left})
				}
				settle(time.Millisecond)
				if got := f.sizeOf("b0"); got != want {
					t.Errorf("after the %s b0 is %v, want %v", ending, got, want)
				}
			})
		})
	}
}

// The calls a drag made hold the sizes only until claimTimeout after the
// last was sent or answered, for an answer or the view it names that
// never comes; then the sizes waiting are sent, at that time and not
// later.
func TestSizeHoldBoundedCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, splitIDs)
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		startLoop(t, c)
		synctest.Wait()
		settle(time.Second)
		hold(l, "session.resize_pane")
		for _, e := range []uv.Event{uv.MouseClickEvent{X: 20, Y: 3, Button: left}, uv.MouseMotionEvent{X: 24, Y: 3, Button: left},
			uv.MouseReleaseEvent{X: 24, Y: 3, Button: left}} {
			onLoop(t, c, func() { c.handleInput(e) })
			settle(time.Millisecond)
		}
		l.sent()
		settle(claimTimeout / 2)
		var want size
		onLoop(t, c, func() {
			c.w = 70
			c.applyView()
			r, _ := c.paneRect("b0")
			want = size{r.W, r.H}
		})
		synctest.Wait()
		if got := paneResizes(t, l.sent(), "b0"); len(got) != 0 {
			t.Fatalf("with the drag's call out: b0 resized %v", got)
		}
		settle(claimTimeout/2 + 10*time.Millisecond) // the bound, from the call
		if got := f.sizeOf("b0"); got != want {
			t.Errorf("at the bound b0 is %v, want %v", got, want)
		}
	})
}

// After a drag's release, while its call is still out and the panes'
// sizes wait (sizesHeld), hover over the floating pane goes to its
// program at the cell as drawn, kept inside the terminal's size: a
// float drawn wider than its terminal (cut or padded until the size is
// sent) gets the terminal's last column for the cells past it, as a
// click does (eventCell).
func TestHoverWhileSizesHeld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := dragLoopClient(t)
		startLoop(t, c)
		synctest.Wait()
		f.mustStream(t, "b9", 0).data <- otherSnapshot(t, 18, 3, modeAny+"$ ")
		settle(time.Second)
		var o layout.Rect
		var cols int
		onLoop(t, c, func() {
			o = c.lay.Floats[0].Outer
			cols = c.panes["b9"].p.Cols
		})
		hold(l, "session.resize_layer")
		ev := func(e uv.Event) {
			onLoop(t, c, func() { c.handleInput(e) })
			settle(time.Millisecond)
		}
		cx, cy := o.X+o.W-1, o.Y+o.H-1
		ev(uv.MouseClickEvent{X: cx, Y: cy, Button: left})
		ev(uv.MouseMotionEvent{X: cx + 6, Y: cy, Button: left})
		ev(uv.MouseReleaseEvent{X: cx + 6, Y: cy, Button: left})
		l.applyHeld() // the server moved it; its answer hasn't come
		settle(time.Millisecond)
		var inner layout.Rect
		var held bool
		onLoop(t, c, func() {
			inner, held = c.lay.Floats[0].Inner, c.sizesHeld()
		})
		if !held || inner.W <= cols {
			t.Fatalf("setup: held %v, the float %d wide over a %d-column terminal", held, inner.W, cols)
		}
		l.sent()
		ev(uv.MouseMotionEvent{X: inner.X + inner.W - 1, Y: inner.Y})
		settle(time.Millisecond)
		evs := blockEvents(l.sent())
		want := fmt.Sprintf(`"x":%d,"y":0`, cols-1)
		if len(evs) != 1 || !strings.Contains(evs[0].Payload, want) {
			t.Errorf("hover past the terminal's last column: %v, want one with %s", evs, want)
		}
		l.answerHeld()
	})
}
