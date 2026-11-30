package client

import (
	"encoding/json"
	"time"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/layout"
)

// Moving and resizing floating panes with the mouse, as tmux 3.8 binds
// it (measured): MouseDrag1Border (resize-pane -M) on a floating pane's
// box resizes it by the edge or corner pressed, the opposite edges
// staying, except its top edge, which moves the whole pane (its title
// bar); M-MouseDrag1Pane and M-MouseDrag1Border (move-pane -M) move it
// from anywhere on it; C-MouseDrag1Pane (new-pane -M) drags out a new
// floating pane's box, from the press to the pointer. A floating pane's
// split border resizes that split, as a tiled border does (borderdrag.go).
//
// Each motion computes the box from its box at the press and the
// pointer's movement since the press, inside the pane area and at least
// 3x3, and asks for it (layerMove: at most one session.resize_layer out
// per layer, the newest box sent when it is answered). The release asks
// for the final box once more. The pane is focused and raised at the
// press: a press on its box does it as a click does, a move does it
// itself. Each of these drags is use (see use): at its start trex takes
// the panes shown, the window's other panes with the floating one; the
// window keeps the size drawn at the press until the release
// (gestureFreeze), and the drag ends if that size changes anyway.
// Unlike tmux, a floating pane never leaves the window (Rex keeps its
// layers inside it), and a box dragged past its least size, 3x3 as in
// tmux, stays pinned there, where tmux pushes it along with the
// pointer.

func init() {
	bindDefault("root", "M-MouseDrag1Pane", "move-pane -M", "Move a floating pane by dragging it")
	bindDefault("root", "M-MouseDrag1Border", "move-pane -M", "Move a floating pane by dragging it")
	bindDefault("root", "C-MouseDrag1Pane", "new-pane -M", "Drag out a new floating pane")
}

// The edges of a box a drag moves.
const (
	edgeLeft = 1 << iota
	edgeRight
	edgeTop
	edgeBottom
)

// floatDrag is a floating pane's move or resize in progress, the drag
// handler's state.
type floatDrag struct {
	layer  string        // the layer's ID ("" until a new-pane -M's is known)
	edges  int           // the edges that follow the pointer; 0 moves the box
	box    layout.Rect   // its box at the press, in the pane area (floatArea)
	px, py int           // the press's cell
	sess   *sessionState // the session and window at the press
	win    string
	// want is the newest box asked for, for a new-pane -M whose layer
	// isn't known yet.
	want  layout.Rect
	isNew bool
	// area is the window's area as laid out at the press (floatArea),
	// which box and the press's cell are measured in: the drag ends if
	// it changes (the gesture's freeze keeps it across a take).
	area layout.Rect
}

// startFloatDrag makes me's gesture a floating pane's drag, if its press
// was on a floating pane's box (resize by the edges there, or move by
// its top edge) or, with move, anywhere on a floating pane. It raises
// the pane, and moves the box at once for a drag.
//
// TODO: a corner's grab zone is its one cell; tmux's is wider (the cell
// beside a corner resizes both edges too). And Top is read here, at the
// first motion (MouseDrag1Border's binding runs then), not at the press.
func (c *Client) startFloatDrag(me *mouseEvent, move bool) {
	win := c.activeWindow()
	if c.lay == nil || win == nil {
		return
	}
	t := c.lay.Top(me.DownX, me.DownY)
	fi, pressed := t.Float, me.Hit.Block // a pane beside the box pressed
	switch {
	case t.Kind == layout.TopPane && move && c.lay.Panes[t.Pane].Floating:
		fi, pressed = c.lay.Panes[t.Pane].Float, c.lay.Panes[t.Pane].BlockID
	case t.Kind == layout.TopFloatBox, t.Kind == layout.TopFloatSplit && move:
	default:
		return
	}
	if fi < 0 || fi >= len(c.lay.Floats) {
		return // a zoomed floating pane covers the window: no box
	}
	f := &c.lay.Floats[fi]
	area := c.windowArea(win)
	o := f.Outer
	fd := &floatDrag{layer: f.LayerID, px: me.DownX, py: me.DownY, sess: c.sessionState, win: win.WindowID,
		box: layout.Rect{X: o.X - area.X, Y: o.Y - area.Y, W: o.W, H: o.H}, area: c.floatArea()}
	if !move {
		if me.DownX == o.X {
			fd.edges |= edgeLeft
		}
		if me.DownX == o.X+o.W-1 {
			fd.edges |= edgeRight
		}
		if me.DownY == o.Y+o.H-1 {
			fd.edges |= edgeBottom
		}
		if me.DownY == o.Y && fd.edges != 0 {
			fd.edges |= edgeTop // a top corner; the top edge alone moves
		}
	}
	if !c.startFloatHandler(fd, me) {
		return
	}
	// The drag is use, as a key or a click is: it takes the panes shown
	// (the window's other panes too), though the binding that started it
	// runs at the first motion (SrcModeKey) and its calls aren't use.
	c.use()
	// A press on the box ran MouseDown1Border's select-pane -t =, which
	// focused and raised the pane; an Alt press runs nothing, so a move
	// focuses and raises it here, as tmux makes it the active pane.
	if move && pressed != "" {
		x := c.newCtx(SrcModeKey)
		x.selectBlock(pressed, false)
		x.raiseIfFloating(pressed)
	}
	if me.Kind == keys.MouseDrag {
		c.dragFloat(fd, me)
	}
}

// startFloatHandler makes fd the gesture's drag handler.
func (c *Client) startFloatHandler(fd *floatDrag, me *mouseEvent) bool {
	d := &mouseDrag{block: c.mouse.owner, button: me.Button, owner: fd}
	d.update = func(me *mouseEvent) { c.dragFloat(fd, me) }
	d.release = func(me *mouseEvent) {
		if me != nil {
			c.dragFloat(fd, me)
		}
	}
	return c.startDrag(d)
}

// floatBox is fd's box for the pointer at (x, y): moved, or its edges
// moved, by the pointer's movement since the press, inside the window
// (windowArea) and at least 3x3.
func (c *Client) floatBox(fd *floatDrag, x, y int) layout.Rect {
	a := c.floatArea()
	dx, dy := x-fd.px, y-fd.py
	r := fd.box
	if fd.isNew {
		// From the press to the pointer, both cells inside.
		wa := c.windowArea(c.activeWindow())
		x0, y0 := fd.px-wa.X, fd.py-wa.Y
		x1, y1 := x-wa.X, y-wa.Y
		l, rr := min(x0, x1), max(x0, x1)+1
		t, b := min(y0, y1), max(y0, y1)+1
		l, t = max(l, 0), max(t, 0)
		rr, b = min(max(rr, l+3), a.W), min(max(b, t+3), a.H)
		l, t = max(min(l, rr-3), 0), max(min(t, b-3), 0)
		return layout.Rect{X: l, Y: t, W: rr - l, H: b - t}
	}
	if fd.edges == 0 {
		r.X = min(max(r.X+dx, 0), a.W-r.W)
		r.Y = min(max(r.Y+dy, 0), a.H-r.H)
		return r
	}
	left, right, top, bottom := r.X, r.X+r.W, r.Y, r.Y+r.H
	if fd.edges&edgeLeft != 0 {
		left = min(max(left+dx, 0), right-3)
	}
	if fd.edges&edgeRight != 0 {
		right = max(min(right+dx, a.W), left+3)
	}
	if fd.edges&edgeTop != 0 {
		top = min(max(top+dy, 0), bottom-3)
	}
	if fd.edges&edgeBottom != 0 {
		bottom = max(min(bottom+dy, a.H), top+3)
	}
	return layout.Rect{X: left, Y: top, W: right - left, H: bottom - top}
}

// dragFloat asks for fd's box at me's pointer, or ends the drag if it
// can't go on (floatDragLive).
func (c *Client) dragFloat(fd *floatDrag, me *mouseEvent) {
	if !c.floatDragLive(fd) {
		c.mouse.dropDrag(fd)
		return
	}
	r := c.floatBox(fd, me.X, me.Y)
	if fd.layer == "" {
		fd.want = r // new-pane -M: sent once its layer is known
		return
	}
	c.moveLayer(fd.layer, c.bounds(r, c.floatArea()))
}

// floatDragLive reports whether fd can go on: the same session and window
// as at the press, laid out in the same area, no overlay, no zoom of a
// floating pane, and its layer still there and not minimized (a new-pane
// -M's, once the view shows it).
func (c *Client) floatDragLive(fd *floatDrag) bool {
	win := c.activeWindow()
	if c.sessionState != fd.sess || win == nil || win.WindowID != fd.win || c.overlay != nil || c.floatArea() != fd.area ||
		win.ZoomedBlockID != "" && win.ZoomedBlockID != win.TiledZoomedBlockID {
		return false
	}
	if fd.layer == "" {
		return fd.isNew
	}
	for _, l := range win.Layers {
		if l.LayerID == fd.layer {
			return l.State != "minimized"
		}
	}
	// A new-pane -M's layer, named by new_layer's answer before the view
	// that shows it has come.
	// TODO: if that view never shows it (another client closed it at
	// once), the drag goes on sending calls the server refuses.
	return fd.isNew
}

// checkFloatDrag ends a floating pane's drag that can't go on, when the
// view or the overlay changes.
func (c *Client) checkFloatDrag() {
	if d := c.mouse.drag; d != nil {
		if fd, ok := d.owner.(*floatDrag); ok && !c.floatDragLive(fd) {
			c.mouse.dropDrag(fd)
		}
	}
}

// movePaneMouse is move-pane -M: run by a binding for a press or a drag
// on a floating pane or its box, it makes that gesture a move of the
// pane. On a tiled pane, and run any other way, it does nothing, as
// tmux's does.
//
// TODO: over a program that reports the mouse, the press went to it and
// the release follows, measured from where the pane was at the press,
// not where the drag left it.
func movePaneMouse(x *Ctx) {
	if me := x.Mouse; me != nil && (me.Kind == keys.MouseDown || me.Kind == keys.MouseDrag) {
		x.c.startFloatDrag(me, true)
	}
}

// newPaneMouse is new-pane -M: run by a binding for a drag, it makes a
// floating pane whose box goes from the press to the pointer, and the
// rest of the gesture moves that corner. Run any other way it does
// nothing.
//
// TODO: a Ctrl-drag one cell up or left of the press pokes one cell past
// the press (the 3x3 minimum grows right and down first).
func newPaneMouse(x *Ctx, a *command.Args) error {
	me := x.Mouse
	c := x.c
	win := c.activeWindow()
	if me == nil || me.Kind != keys.MouseDrag || win == nil || c.mouse.drag != nil {
		return nil
	}
	fd := &floatDrag{isNew: true, px: me.DownX, py: me.DownY, sess: c.sessionState, win: win.WindowID, area: c.floatArea()}
	if !c.startFloatHandler(fd, me) {
		return nil
	}
	c.use() // as for a drag of a floating pane (startFloatDrag)
	r := c.floatBox(fd, me.X, me.Y)
	fd.want = r
	block := map[string]any{"flavor": "com.superlogical.terminal.shell"}
	if t, ok := a.Get('T'); ok && t != "" {
		block["label"] = t
	}
	sess := c.sessionState
	followed := x.followWindow(win.WindowID) // trex's own: focus makes it the session's
	x.goViewThen("session.new_layer", map[string]any{
		"session_id": c.session, "window_id": win.WindowID, "bounds": c.bounds(r, c.floatArea()),
		"layout": map[string]any{"block": block}, "focus": true,
	}, func(result json.RawMessage, err error) {
		followed(result, err)
		var res struct {
			LayerID string `json:"layer_id"`
		}
		if err != nil || c.sessionState != sess || json.Unmarshal(result, &res) != nil || res.LayerID == "" {
			return
		}
		fd.layer = res.LayerID
		if fd.want != r {
			c.moveLayer(fd.layer, c.bounds(fd.want, c.floatArea()))
		}
	})
	return nil
}

// layerMove is session.resize_layer for one layer: whether a call is
// out (on connection gen), and the newest bounds asked for meanwhile,
// sent when it is answered. Like resize_pane (resize.go), resize_layer
// isn't one of the server's ordered methods: calls sent together land in
// any order, and the bounds are absolute, so a layer has at most one
// call out and the newest bounds wait. rev is the highest revision an
// answer named: the move is kept until the view shows it, so that the
// panes' sizes wait for it (sizesHeld).
type layerMove struct {
	gen  uint64
	busy bool
	next []float64
	rev  uint64
}

// settleLayerMoves forgets the layers' moves that are answered and
// shown: no call out, and the view at or past the revision the answers
// named (or on a later connection).
func (c *Client) settleLayerMoves() {
	for id, m := range c.layerMoves {
		if !m.busy && (m.gen != c.gen || c.view == nil || c.view.Revision >= m.rev) {
			delete(c.layerMoves, id)
		}
	}
}

// moveLayer asks for layer's bounds, or keeps them for when its call out
// is answered (replacing any kept before).
func (c *Client) moveLayer(layer string, bounds []float64) {
	if c.layerMoves == nil {
		c.layerMoves = map[string]*layerMove{}
	}
	m := c.layerMoves[layer]
	if m == nil || m.gen != c.gen {
		m = &layerMove{gen: c.gen}
		c.layerMoves[layer] = m
	}
	if m.busy {
		m.next = bounds
		return
	}
	m.busy = true
	c.holdAt = time.Now()
	sess := c.sessionState
	c.newCtx(SrcModeKey).goViewThen("session.resize_layer", map[string]any{
		"session_id": c.session, "layer_id": layer, "bounds": bounds,
	}, func(result json.RawMessage, err error) {
		if c.sessionState != sess || c.layerMoves[layer] != m {
			return
		}
		m.busy = false
		c.holdAt = time.Now()
		var r struct {
			Revision uint64 `json:"revision"`
		}
		if err == nil && json.Unmarshal(result, &r) == nil {
			m.rev = max(m.rev, r.Revision) // a refusal shows nothing to wait for
		}
		if n := m.next; n != nil {
			m.next = nil
			c.moveLayer(layer, n)
		} else {
			c.settleLayerMoves()
		}
	})
}
