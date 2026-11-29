package client

// TODO: thin spots: TestBorderDragFloats doesn't check which split a
// float's split drag names; no test drags past a limit and back; no test
// has the server refuse a resize_layer.

import (
	"encoding/json"
	"slices"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/rex"
)

// layerBoxes are the boxes, in the 40x13 pane area, of the resize_layer
// calls in calls, and the layers they name.
func layerBoxes(t *testing.T, calls []call) (boxes []layout.Rect, layers []string) {
	t.Helper()
	for _, cl := range calls {
		if cl.Method != "session.resize_layer" {
			continue
		}
		var p struct {
			LayerID string     `json:"layer_id"`
			Bounds  [4]float64 `json:"bounds"`
		}
		if err := json.Unmarshal([]byte(cl.Payload), &p); err != nil {
			t.Fatal(err)
		}
		boxes = append(boxes, layout.Cells(p.Bounds, layout.Rect{W: 40, H: 13}))
		layers = append(layers, p.LayerID)
	}
	return boxes, layers
}

func mouseFloatClient(t *testing.T, edit func(v *rex.View)) (*Client, *fakeLink) {
	t.Helper()
	c, rec := floatClient(t, 40, 14, edit, "")
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	redraw(t, c)
	return c, rec
}

// gesture presses at (x, y) with mod, drags through moves (pumping after
// each, so each call is answered), and releases at the last.
func gesture(c *Client, mod uv.KeyMod, x, y int, moves ...[2]int) {
	c.handleInput(uv.MouseClickEvent{X: x, Y: y, Button: left, Mod: mod})
	pump(c)
	for _, m := range moves {
		c.handleInput(uv.MouseMotionEvent{X: m[0], Y: m[1], Button: left, Mod: mod})
		pump(c)
	}
	last := [2]int{x, y}
	if len(moves) > 0 {
		last = moves[len(moves)-1]
	}
	c.handleInput(uv.MouseReleaseEvent{X: last[0], Y: last[1], Button: left, Mod: mod})
	pump(c)
}

// A floating pane's box resizes by the edge or corner pressed (the
// opposite edges stay), and moves by its top edge, as tmux 3.8's does.
// A's box is 20x7 at 4,1, here in front of B.
func TestFloatDragEdges(t *testing.T) {
	for _, tc := range []struct {
		name  string
		x, y  int
		to    [2]int
		final layout.Rect
	}{
		{"right edge", 23, 3, [2]int{26, 3}, layout.Rect{X: 4, Y: 1, W: 23, H: 7}},
		{"bottom edge", 10, 7, [2]int{10, 9}, layout.Rect{X: 4, Y: 1, W: 20, H: 9}},
		{"left edge", 4, 3, [2]int{2, 3}, layout.Rect{X: 2, Y: 1, W: 22, H: 7}},
		{"top edge moves", 10, 1, [2]int{13, 2}, layout.Rect{X: 7, Y: 2, W: 20, H: 7}},
		{"bottom-right corner", 23, 7, [2]int{25, 8}, layout.Rect{X: 4, Y: 1, W: 22, H: 8}},
		{"top-left corner", 4, 1, [2]int{3, 0}, layout.Rect{X: 3, Y: 0, W: 21, H: 8}},
		{"top-right corner", 23, 1, [2]int{25, 0}, layout.Rect{X: 4, Y: 0, W: 22, H: 8}},
		{"bottom-left corner", 4, 7, [2]int{2, 9}, layout.Rect{X: 2, Y: 1, W: 22, H: 9}},
		{"right edge past the window", 23, 3, [2]int{90, 3}, layout.Rect{X: 4, Y: 1, W: 36, H: 7}},
		{"right edge past the left", 23, 3, [2]int{0, 3}, layout.Rect{X: 4, Y: 1, W: 3, H: 7}},
		{"top-left corner past the bottom-right", 4, 1, [2]int{39, 12}, layout.Rect{X: 21, Y: 5, W: 3, H: 3}},
		{"top edge past the window", 10, 1, [2]int{80, 30}, layout.Rect{X: 20, Y: 6, W: 20, H: 7}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := mouseFloatClient(t, raiseA) // A in front, all its box showing
			gesture(c, 0, tc.x, tc.y, tc.to)
			boxes, layers := layerBoxes(t, rec.calls)
			if len(boxes) == 0 || boxes[len(boxes)-1] != tc.final || layers[0] != layA {
				t.Errorf("boxes %+v (layers %v), want last %+v", boxes, layers, tc.final)
			}
			if c.mouse.drag != nil {
				t.Error("the drag outlived its release")
			}
		})
	}
}

// Alt and a drag anywhere on a floating pane, or its box, moves it,
// focusing and raising it at the press, as tmux makes it the active
// pane; on a tiled pane it does nothing.
func TestFloatDragMove(t *testing.T) {
	c, rec := mouseFloatClient(t, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkB1 }) // B focused, in front
	gesture(c, uv.ModAlt, 6, 3, [2]int{11, 5})
	boxes, _ := layerBoxes(t, rec.calls)
	if len(boxes) == 0 || boxes[len(boxes)-1] != (layout.Rect{X: 9, Y: 3, W: 20, H: 7}) {
		t.Errorf("Alt drag in A: %+v", boxes)
	}
	if len(rec.calls) < 2 || rec.calls[0] != focusCall(blkA) ||
		rec.calls[1] != jcall(t, "session.raise_layer", map[string]any{"session_id": "sess", "layer_id": layA}) {
		t.Errorf("calls %v, want A focused, then raised", rec.calls)
	}
	c, rec = mouseFloatClient(t, nil)
	gesture(c, uv.ModAlt, 4, 4, [2]int{6, 4}) // A's left edge, with Alt: moves
	if boxes, _ := layerBoxes(t, rec.calls); len(boxes) == 0 || boxes[len(boxes)-1] != (layout.Rect{X: 6, Y: 1, W: 20, H: 7}) {
		t.Errorf("Alt drag on A's box: %+v", boxes)
	}
	c, rec = mouseFloatClient(t, nil)
	gesture(c, uv.ModAlt, 1, 11, [2]int{3, 11}) // L, tiled
	if boxes, _ := layerBoxes(t, rec.calls); len(boxes) != 0 {
		t.Errorf("Alt drag on a tiled pane: %+v", boxes)
	}
}

// The pane area is the limit: with the status line on top, a bottom
// edge stops at the terminal's last row.
func TestFloatDragStatusTop(t *testing.T) {
	c, rec := mouseFloatClient(t, nil)
	if err := runCmd(c, SrcPrompt, "set -g status-position top"); err != nil {
		t.Fatal(err)
	}
	pump(c)
	c.applyView()
	redraw(t, c)
	rec.calls = nil
	o := c.lay.Floats[0].Outer // A, a row lower now
	gesture(c, 0, o.X+3, o.Y+o.H-1, [2]int{o.X + 3, 40})
	if boxes, _ := layerBoxes(t, rec.calls); len(boxes) == 0 || boxes[len(boxes)-1] != (layout.Rect{X: 4, Y: 1, W: 20, H: 12}) {
		t.Errorf("bottom edge past the terminal: %+v", boxes)
	}
}

// A burst of motions keeps one call out per layer, the newest box sent
// when it is answered; the release asks for the final box.
func TestFloatDragCoalesces(t *testing.T) {
	c, rec := mouseFloatClient(t, nil)
	mpressAt(c, 23, 3)
	pump(c)
	rec.calls = nil
	for x := 24; x <= 28; x++ {
		mdrag(c, x, 3)
	}
	boxes, _ := layerBoxes(t, rec.calls)
	if len(boxes) != 1 || boxes[0].W != 21 {
		t.Fatalf("burst before any answer: %+v, want the first motion's alone", boxes)
	}
	pump(c) // the answer: the newest box goes out
	if boxes, _ = layerBoxes(t, rec.calls); len(boxes) != 2 || boxes[1].W != 25 {
		t.Fatalf("after the answer: %+v, want the last motion's", boxes)
	}
	mreleaseAt(c, 30, 3)
	pump(c)
	if boxes, _ = layerBoxes(t, rec.calls); boxes[len(boxes)-1].W != 27 {
		t.Errorf("release: %+v, want its box last", boxes)
	}
}

// The drag ends when its layer vanishes (or is minimized, or the window
// changes): the rest of the gesture sends nothing; the next one works.
func TestFloatDragEnds(t *testing.T) {
	for _, end := range []struct {
		name string
		do   func(c *Client)
	}{
		{"layer closed", func(c *Client) {
			w := &c.view.Windows[0]
			w.Layers = slices.Delete(w.Layers, 1, 2) // A gone, B kept
		}},
		{"layer minimized", func(c *Client) { viewLayerOf(c.view, blkA).State = "minimized" }},
		{"zoom", func(c *Client) { c.view.Windows[0].ZoomedBlockID = blkA }},
	} {
		t.Run(end.name, func(t *testing.T) {
			c, rec := mouseFloatClient(t, nil)
			mpressAt(c, 23, 3)
			mdrag(c, 24, 3)
			pump(c)
			end.do(c)
			c.view.Revision++
			c.applyView()
			rec.calls = nil
			mdrag(c, 30, 3)
			mreleaseAt(c, 30, 3)
			pump(c)
			if boxes, _ := layerBoxes(t, rec.calls); len(boxes) != 0 {
				t.Errorf("after the end: %+v", boxes)
			}
		})
	}
	// An overlay opening ends it too; and the next gesture drags again.
	c, rec := mouseFloatClient(t, nil)
	mpressAt(c, 23, 3)
	mdrag(c, 24, 3)
	pump(c)
	if err := runCmd(c, SrcPrompt, "command-prompt"); err != nil {
		t.Fatal(err)
	}
	rec.calls = nil
	mdrag(c, 30, 3)
	mreleaseAt(c, 30, 3)
	pump(c)
	if boxes, _ := layerBoxes(t, rec.calls); len(boxes) != 0 {
		t.Errorf("after an overlay: %+v", boxes)
	}
	c.clearOverlay(c.overlay)
	rec.calls = nil
	gesture(c, 0, 23, 3, [2]int{25, 3})
	if boxes, _ := layerBoxes(t, rec.calls); len(boxes) == 0 {
		t.Error("the next gesture didn't drag")
	}
}

// A plain click on a floating pane's box only focuses (and raises) it.
func TestFloatBoxClick(t *testing.T) {
	c, rec := mouseFloatClient(t, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkL })
	gesture(c, 0, 4, 3) // A's left edge; A is behind B
	checkCalls(t, "click on A's box", rec.calls, focusCall(blkA),
		jcall(t, "session.raise_layer", map[string]any{"session_id": "sess", "layer_id": layA}))
}

// Control and a drag on a pane drag out a new floating pane's box, from
// the press to the pointer.
func TestNewPaneMouse(t *testing.T) {
	c, rec := mouseFloatClient(t, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkR })
	c.handleInput(uv.MouseClickEvent{X: 30, Y: 9, Button: left, Mod: uv.ModCtrl})
	c.handleInput(uv.MouseMotionEvent{X: 35, Y: 11, Button: left, Mod: uv.ModCtrl})
	pump(c)
	var got *call
	for i := range rec.calls {
		if rec.calls[i].Method == "session.new_layer" {
			got = &rec.calls[i]
		}
	}
	want := jcall(t, "session.new_layer", map[string]any{"session_id": "sess", "window_id": winFl,
		"bounds": boundsOf(layout.Rect{X: 30, Y: 9, W: 6, H: 3}), "layout": shellBlock, "focus": true})
	if got == nil || *got != want {
		t.Errorf("new_layer %v, want %v", got, want)
	}
}

// newLayerAnswer is session.new_layer's answer as Rex gives it (seen
// live: {"layer_id": ..., "block_ids": [...], "revision": N}), for a new
// layer "layer:new".
const newLayerAnswer = `{"layer_id":"layer:new","block_ids":["block:new"],"revision":9}`

// addNewLayer shows the layer newLayerAnswer names, as the server's next
// view would.
func addNewLayer(c *Client) {
	w := &c.view.Windows[0]
	w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:new", Kind: "floating", Bounds: [4]float64{0.75, 9.0 / 13, 0.15, 3.0 / 13},
		Layout: &rex.Node{BlockID: "block:new"}, Blocks: []rex.Block{{BlockID: "block:new"}}})
	w.FocusedBlockID = "block:new"
	c.panes["block:new"] = &paneState{}
	c.view.Revision++
	c.applyView()
}

// ctrlDrag starts a Control drag on R with the fake holding its replies,
// and returns new_layer's call, held.
func ctrlDrag(t *testing.T, c *Client, rec *fakeLink) thenCall {
	t.Helper()
	rec.holdReplies = true
	c.handleInput(uv.MouseClickEvent{X: 30, Y: 9, Button: left, Mod: uv.ModCtrl})
	c.handleInput(uv.MouseMotionEvent{X: 35, Y: 11, Button: left, Mod: uv.ModCtrl})
	rec.holdReplies = false
	for i, tc := range rec.waiting {
		if tc.method == "session.new_layer" {
			rec.waiting = slices.Delete(rec.waiting, i, i+1)
			return tc
		}
	}
	t.Fatalf("no new_layer in %v", rec.calls)
	return thenCall{}
}

// Once new_layer names the new layer, the rest of a Control drag moves
// that layer's corner; an answer that comes after the release sends the
// release's box.
func TestNewPaneMouseFollows(t *testing.T) {
	c, rec := mouseFloatClient(t, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkR })
	tc := ctrlDrag(t, c, rec)
	tc.then([]byte(newLayerAnswer), nil)
	pump(c)
	rec.calls = nil
	// A motion before the view shows the new layer, then one after.
	c.handleInput(uv.MouseMotionEvent{X: 38, Y: 12, Button: left, Mod: uv.ModCtrl})
	pump(c)
	addNewLayer(c)
	c.handleInput(uv.MouseReleaseEvent{X: 39, Y: 12, Button: left, Mod: uv.ModCtrl})
	pump(c)
	boxes, layers := layerBoxes(t, rec.calls)
	if len(boxes) != 2 || boxes[0] != (layout.Rect{X: 30, Y: 9, W: 9, H: 4}) || boxes[1] != (layout.Rect{X: 30, Y: 9, W: 10, H: 4}) ||
		layers[0] != "layer:new" || layers[1] != "layer:new" {
		t.Errorf("after the answer: %+v on %v", boxes, layers)
	}

	// The answer after the release: the release's box goes out then.
	c, rec = mouseFloatClient(t, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkR })
	tc = ctrlDrag(t, c, rec)
	c.handleInput(uv.MouseMotionEvent{X: 37, Y: 12, Button: left, Mod: uv.ModCtrl})
	c.handleInput(uv.MouseReleaseEvent{X: 37, Y: 12, Button: left, Mod: uv.ModCtrl})
	pump(c)
	if boxes, _ := layerBoxes(t, rec.calls); len(boxes) != 0 {
		t.Fatalf("before the answer: %+v", boxes)
	}
	tc.then([]byte(newLayerAnswer), nil)
	pump(c)
	if boxes, layers := layerBoxes(t, rec.calls); len(boxes) != 1 || boxes[0] != (layout.Rect{X: 30, Y: 9, W: 8, H: 4}) || layers[0] != "layer:new" {
		t.Errorf("the late answer: %+v on %v", boxes, layers)
	}
}
