package client

import (
	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/rex"
)

// Dragging a border with the mouse resizes the panes on each side of it
// (#10), as tmux's MouseDrag1Border binding, resize-pane -M, does: the
// binding runs at the gesture's first drag and starts a drag handler
// (mouseDrag) that takes the rest of the gesture. The handler moves the
// lines the press picked up (layout.Result.FindBorders: the line pressed,
// and at a junction or a line's end the line beside it too) by the
// pointer's movement since the press (DragRatios), one setSplitRatio a
// line per motion, so a burst coalesces to one call out per split. The
// line moves when the view the call makes comes back; nothing is drawn
// meanwhile.
//
// Only a border in front where it was pressed is dragged: a tiled
// border under a float is never hit. A floating pane's split border is
// dragged the same way, in its layer's layout (borderDrag.layer); its box
// resizes or moves the pane (floatdrag.go). The drag ends with the gesture (its
// release asks for the final position once more; focus out, the mouse
// turned off, detach and a reconnect send nothing), and ends early, the
// rest of the gesture then doing nothing, when the window shown changes,
// a zoom toggles, the session changes, an overlay opens, or none of its
// lines' splits is left.

func init() {
	bindDefault("root", "MouseDrag1Border", "resize-pane -M", "Resize the panes by dragging the border")
}

// borderDrag is a border drag in progress, the drag handler's state.
type borderDrag struct {
	layer  string          // the floating layer whose split it is, "" for the layout
	lines  []layout.Border // the lines the press picked up
	px, py int             // the press's cell
	sess   *sessionState   // the session, window and zooms at the press
	win    string
	zoom   [2]string // the window's ZoomedBlockID and TiledZoomedBlockID
	tbuf   []layout.Target
	// area is the window's area as laid out at the press (floatArea),
	// which lines are measured in: the drag ends if it changes (the
	// gesture's freeze keeps it across a take).
	area layout.Rect
}

// resizePaneMouse is resize-pane -M: run by a binding for a press or a
// drag (of any button) on a tiled border, it makes that gesture a border
// drag (startBorderDrag). Run any other way it does nothing, as tmux 3.8's
// does nothing and says nothing (measured) outside a mouse border drag.
func resizePaneMouse(x *Ctx, _ *command.Args) error {
	if me := x.Mouse; me != nil && (me.Kind == keys.MouseDown || me.Kind == keys.MouseDrag) {
		x.c.startBorderDrag(me)
	}
	return nil
}

// startBorderDrag makes me's gesture a border drag, if its press was on a
// tiled border in front, and moves the lines to me's pointer at once for
// a drag.
func (c *Client) startBorderDrag(me *mouseEvent) {
	g := &c.mouse
	win := c.activeWindow()
	if me.Hit.Kind != hitBorder || g.owner != "" || c.lay == nil || win == nil {
		return
	}
	lay, layer := c.lay, ""
	switch t := c.lay.Top(me.DownX, me.DownY); t.Kind {
	case layout.TopBorder:
	case layout.TopFloatSplit:
		lay, layer = c.lay.Floats[t.Float].Lay, c.lay.Floats[t.Float].LayerID
	case layout.TopFloatBox:
		c.startFloatDrag(me, false)
		return
	default:
		return
	}
	// TODO: with the default binding (MouseDrag1Border) this runs at the
	// first motion, so the lines are read from the layout then, not as
	// it was at the press.
	lines := lay.FindBorders(me.DownX, me.DownY, nil)
	if len(lines) == 0 {
		return
	}
	bd := &borderDrag{layer: layer, lines: lines, px: me.DownX, py: me.DownY, sess: c.sessionState, win: win.WindowID,
		zoom: [2]string{win.ZoomedBlockID, win.TiledZoomedBlockID}, area: c.floatArea()}
	d := &mouseDrag{button: me.Button, owner: bd}
	d.update = func(me *mouseEvent) { c.moveBorders(bd, me) }
	d.release = func(me *mouseEvent) {
		if me != nil {
			c.moveBorders(bd, me)
		}
	}
	if !c.startDrag(d) {
		return
	}
	c.use() // use, as a floating pane's box's drag is (startFloatDrag)
	if me.Kind == keys.MouseDrag {
		c.moveBorders(bd, me)
	}
}

// moveBorders moves bd's lines to me's pointer, or ends the drag if it
// can't go on (borderDragLive).
func (c *Client) moveBorders(bd *borderDrag, me *mouseEvent) {
	if !c.borderDragLive(bd) {
		c.mouse.dropDrag(bd)
		return
	}
	x := c.newCtx(SrcModeKey)
	bd.tbuf = c.borderLay(bd).DragRatios(bd.lines, me.X-bd.px, me.Y-bd.py, bd.tbuf[:0])
	for _, t := range bd.tbuf {
		x.setSplitRatio(t.Border, t.Ratio)
	}
}

// borderDragLive reports whether bd can go on: the same session, window
// and zooms as at the press, no overlay, and one of its lines' splits
// still in the window.
func (c *Client) borderDragLive(bd *borderDrag) bool {
	win := c.activeWindow()
	if c.sessionState != bd.sess || win == nil || win.WindowID != bd.win || c.layWin != bd.win || c.lay == nil || c.floatArea() != bd.area ||
		c.overlay != nil || win.ZoomedBlockID != bd.zoom[0] || win.TiledZoomedBlockID != bd.zoom[1] {
		return false
	}
	var root *rex.Node
	if t := win.Tiled(); t != nil && bd.layer == "" {
		root = t.Layout
	}
	lay := c.borderLay(bd)
	if bd.layer != "" {
		if lay == nil {
			return false // its layer is gone, minimized or too small
		}
		for _, l := range win.Layers {
			if l.LayerID == bd.layer {
				root = l.Layout
			}
		}
	}
	for _, l := range bd.lines {
		if l.SplitID != "" && hasSplit(root, l.SplitID) {
			return true
		}
		if _, ok := lay.BorderBetween(l.Before, l.After); l.SplitID == "" && ok {
			return true
		}
	}
	return false
}

// borderLay is the layout bd's lines are in: the window's, or its
// floating layer's (nil if the layer isn't drawn).
func (c *Client) borderLay(bd *borderDrag) *layout.Result {
	if bd.layer == "" {
		return c.lay
	}
	for i := range c.lay.Floats {
		if c.lay.Floats[i].LayerID == bd.layer {
			return c.lay.Floats[i].Lay
		}
	}
	return nil
}

// hasSplit reports whether the tree n has the split id.
func hasSplit(n *rex.Node, id string) bool {
	if n == nil || n.Split == nil {
		return false
	}
	return n.Split.SplitID == id || hasSplit(&n.Split.Before, id) || hasSplit(&n.Split.After, id)
}

// checkBorderDrag ends a border drag that can't go on, when the view or
// the overlay changes, so that it ends then rather than at the next
// motion.
func (c *Client) checkBorderDrag() {
	c.checkFloatDrag()
	if d := c.mouse.drag; d != nil {
		if bd, ok := d.owner.(*borderDrag); ok && !c.borderDragLive(bd) {
			c.mouse.dropDrag(bd)
		}
	}
}
