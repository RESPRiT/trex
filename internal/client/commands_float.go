package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/rex"
)

// Floating panes (features.md #38): tmux 3.8's commands for them, on
// Rex's floating layers, and trex's minimize-pane. tmux 3.8 measures a
// floating pane's size and position by its box: new-pane -x 20 -y 6 -X 5
// -Y 2 makes a 18x4 pane whose box's top-left corner is at column 5, row
// 2; percentages are of the window, rounded down. So does trex, the box
// being the layer's bounds. Unlike tmux, which lets a floating pane go
// past the window's edges, Rex keeps a layer inside the window: a size
// or position that doesn't fit is refused, and a move by -U, -D, -L or
// -R stops at the edge.
func init() {
	commands.Register(command.Spec{Name: "new-pane", Alias: "newp", Flags: "dMT:t:x:y:X:Y:", MaxArgs: -1,
		Usage: "[-dM] [-T title] [-x width] [-y height] [-X x-position] [-Y y-position] [-t target-pane]", ViewChanging: true,
		Check: checkAll(checkNoShellCommand("new-pane"), checkSizes("new-pane", "xyXY"))}, cmdNewPane)
	commands.Register(command.Spec{Name: "break-pane", Alias: "breakp", Flags: "dWs:x:y:X:Y:",
		Usage: "-W [-d] [-s src-pane] [-x width] [-y height] [-X x-position] [-Y y-position]", ViewChanging: true,
		Check: checkAll(checkBreakPane, checkSizes("break-pane", "xyXY"))}, cmdBreakPane)
	commands.Register(command.Spec{Name: "move-pane", Alias: "movep", Flags: "MU?D?L?R?X:Y:P:z:t:",
		Usage:        "[-M] [-D [lines]] [-L [columns]] [-P position] [-R [columns]] [-t target-pane] [-U [lines]] [-X x-position] [-Y y-position] [-z z-index]",
		ViewChanging: true, Check: checkMovePane}, cmdMovePane)
	commands.Register(command.Spec{Name: "minimize-pane", Flags: "t:", Usage: "[-t target-pane]", ViewChanging: true}, cmdMinimizePane)

	bindDefault("prefix", "*", "new-pane", "New floating pane")
	bindDefault("prefix", "g", "switch-client -T move", "Move a floating pane")
	bindDefault("prefix", "@", `if-shell -F "#{pane_floating_flag}" "join-pane" "break-pane -W"`, "Toggle pane between floating and tiled")
	// tmux 3.8's move table, but for its two menus (, and .), which
	// trex lacks: display-menu isn't supported.
	moves := []struct{ key, pos, where string }{
		{"1", "top-left", "top-left corner"}, {"2", "top-right", "top-right corner"},
		{"3", "bottom-left", "bottom-left corner"}, {"4", "bottom-right", "bottom-right corner"},
		{"Up", "top-centre", "top"}, {"Down", "bottom-centre", "bottom"},
		{"Left", "centre-left", "left"}, {"Right", "centre-right", "right"},
	}
	bindDefault("move", "0", `resize-pane -x 100% -y 100% ; move-pane -P top-left`, "Move pane to fill the window")
	for _, m := range moves {
		bindDefault("move", m.key, "move-pane -P "+m.pos, "Move pane to "+m.where)
	}
	for _, m := range moves {
		size := `-x 50% -y 50%`
		switch m.key {
		case "Up", "Down":
			size = `-x 100% -y 50%`
		case "Left", "Right":
			size = `-x 50% -y 100%`
		}
		bindDefault("move", "M-"+m.key, "resize-pane "+size+" ; move-pane -P "+m.pos, "Move pane to "+m.where+" and resize")
	}
}

// checkAll runs each check, and fails with the first error.
func checkAll(checks ...func(*command.Args) error) func(*command.Args) error {
	return func(a *command.Args) error {
		for _, ch := range checks {
			if err := ch(a); err != nil {
				return err
			}
		}
		return nil
	}
}

// checkSizes checks that each of flags given is a size: a number of
// cells, or a percentage of the window (50%).
func checkSizes(name, flags string) func(*command.Args) error {
	return func(a *command.Args) error {
		for _, f := range []byte(flags) {
			if v, ok := a.Get(f); ok {
				if _, _, err := parseSize(v); err != nil {
					return fmt.Errorf("%s: -%c %s", name, f, err)
				}
			}
		}
		return nil
	}
}

// parseSize reads a size: n cells, or with % a percentage of the window.
func parseSize(s string) (n int, percent bool, err error) {
	t, percent := strings.CutSuffix(s, "%")
	n, err = strconv.Atoi(t)
	if err != nil || n < 0 || percent && n > 100 {
		return 0, false, fmt.Errorf("invalid size: %s", s)
	}
	return n, percent, nil
}

// cellsOf is s (a size checkSizes passed) in cells of total.
func cellsOf(s string, total int) int {
	n, percent, _ := parseSize(s)
	if percent {
		return total * n / 100
	}
	return n
}

// checkBreakPane: break-pane only floats a pane (-W): Rex has no call
// that makes a new window of a pane.
func checkBreakPane(a *command.Args) error {
	if !a.Has('W') {
		return fmt.Errorf("%w: break-pane", command.ErrUnsupported)
	}
	return nil
}

// positions are move-pane -P's places: the box's column and row in an
// area w x h for a box bw x bh, as tmux 3.8 puts it (measured: the
// centres round down, a quadrant's centre is the quadrant's halved).
var positions = map[string]func(w, h, bw, bh int) (int, int){
	"top-left":            func(w, h, bw, bh int) (int, int) { return 0, 0 },
	"top-centre":          func(w, h, bw, bh int) (int, int) { return (w - bw) / 2, 0 },
	"top-right":           func(w, h, bw, bh int) (int, int) { return w - bw, 0 },
	"centre-left":         func(w, h, bw, bh int) (int, int) { return 0, (h - bh) / 2 },
	"centre":              func(w, h, bw, bh int) (int, int) { return (w - bw) / 2, (h - bh) / 2 },
	"centre-right":        func(w, h, bw, bh int) (int, int) { return w - bw, (h - bh) / 2 },
	"bottom-left":         func(w, h, bw, bh int) (int, int) { return 0, h - bh },
	"bottom-centre":       func(w, h, bw, bh int) (int, int) { return (w - bw) / 2, h - bh },
	"bottom-right":        func(w, h, bw, bh int) (int, int) { return w - bw, h - bh },
	"top-left-centre":     func(w, h, bw, bh int) (int, int) { return w/2/2 - bw/2, h/2/2 - bh/2 },
	"top-right-centre":    func(w, h, bw, bh int) (int, int) { return w/2 + w/2/2 - bw/2, h/2/2 - bh/2 },
	"bottom-left-centre":  func(w, h, bw, bh int) (int, int) { return w/2/2 - bw/2, h/2 + h/2/2 - bh/2 },
	"bottom-right-centre": func(w, h, bw, bh int) (int, int) { return w/2 + w/2/2 - bw/2, h/2 + h/2/2 - bh/2 },
}

// zMoves are move-pane -P's moves in the stack of floating layers.
var zMoves = []string{"front", "back", "forward", "backward", "forward-loop", "backward-loop"}

// checkMovePane: something to do, numbers where numbers go, a position
// tmux has. move-pane's other use, tmux's join-pane, isn't supported.
func checkMovePane(a *command.Args) error {
	some := false
	for _, f := range []byte("UDLR") {
		if v, ok := a.Get(f); ok {
			some = true
			if _, err := strconv.Atoi(v); v != "" && err != nil {
				return errors.New("offset invalid")
			}
		}
	}
	for _, f := range []byte("XY") {
		if v, ok := a.Get(f); ok {
			some = true
			if _, _, err := parseSize(v); err != nil {
				return fmt.Errorf("move-pane: -%c %s", f, err)
			}
		}
	}
	if p, ok := a.Get('P'); ok {
		some = true
		if positions[p] == nil && !slices.Contains(zMoves, p) {
			return errors.New("invalid position: " + p)
		}
	}
	if z, ok := a.Get('z'); ok {
		some = true
		if n, err := strconv.Atoi(z); err != nil || n < 0 {
			return errors.New("z-index invalid")
		}
	}
	if !some && !a.Has('M') {
		return unsupportedf("move-pane without -X, -Y, -U, -D, -L, -R, -P or -z: %v", command.ErrUnsupported)
	}
	return nil
}

// errNotFloating is tmux's error for a floating pane's command on a
// tiled one.
var errNotFloating = errors.New("pane is not floating")

// floatArea is the size of the cells trex's window's layers are drawn
// in (windowArea), at the origin: boxes here are measured from the pane
// area's top-left corner, as fractions of the window are. A float drag
// measures in it, the pointer's cells being the window's as drawn.
func (c *Client) floatArea() layout.Rect {
	a := c.windowArea(c.activeWindow())
	return layout.Rect{W: a.W, H: a.H}
}

// floatArea is the size of the cells x's command measures floating
// boxes in (commandArea), at the origin.
//
// TODO: it is trex's own window's; a command on a float of another
// window another client sizes measures it in trex's.
func (x *Ctx) floatArea() layout.Rect {
	a := x.commandArea(x.c.activeWindow())
	return layout.Rect{W: a.W, H: a.H}
}

// layerOf returns the layer of w that holds block, and whether it is
// floating (any layer but the window's layout).
func layerOf(w *rex.Window, block string) (*rex.Layer, bool) {
	tiled := w.Tiled()
	for i := range w.Layers {
		l := &w.Layers[i]
		if slices.ContainsFunc(l.Blocks, func(b rex.Block) bool { return b.BlockID == block }) {
			return l, l != tiled
		}
	}
	return nil, false
}

// floatOf is the floating layer of the pane a names (-t, or flag), its
// window and its box in cells; errNotFloating for a tiled pane.
func (x *Ctx) floatOf(a *command.Args, flag byte) (*rex.Window, *rex.Layer, string, layout.Rect, error) {
	block, err := x.PaneArg(a, flag)
	if err != nil || block == "" {
		return nil, nil, "", layout.Rect{}, err
	}
	w := x.c.windowOf(block)
	if w == nil {
		return nil, nil, "", layout.Rect{}, errors.New("can't find pane")
	}
	l, floating := layerOf(w, block)
	if !floating {
		return nil, nil, "", layout.Rect{}, errNotFloating
	}
	return w, l, block, layout.Cells(l.Bounds, x.floatArea()), nil
}

// newBox is a new floating pane's box: -x and -y's size, by default tmux
// 3.8's (a pane half the window wide and a quarter high, in its box),
// at -X and -Y, by default cascaded from the top-left as tmux does (each
// floating layer of the window moves the next one 4 columns right and 2
// rows down). A box that doesn't fit is refused; a cascaded one that
// would leave the window starts again at the top-left.
func (c *Client) newBox(name string, a *command.Args, w *rex.Window, area layout.Rect) (layout.Rect, error) {
	r := layout.Rect{W: min(area.W/2+2, area.W), H: min(area.H/4+2, area.H)}
	if v, ok := a.Get('x'); ok {
		r.W = cellsOf(v, area.W)
	}
	if v, ok := a.Get('y'); ok {
		r.H = cellsOf(v, area.H)
	}
	if r.W < 3 || r.H < 3 {
		return r, fmt.Errorf("%s: a floating pane is at least 3x3 with its border, not %dx%d", name, r.W, r.H)
	}
	// TODO: the cascade counts floats placed with -X/-Y too (tmux
	// doesn't); and new-pane -x 200 reports a position (negative, once
	// clamped) the user never gave.
	n := len(w.Layers) - 1 // the floating layers
	r.X, r.Y = 3+4*n, 1+2*n
	if r.X+r.W > area.W || r.Y+r.H > area.H {
		r.X, r.Y = min(3, area.W-r.W), min(1, area.H-r.H)
	}
	if v, ok := a.Get('X'); ok {
		r.X = cellsOf(v, area.W)
	}
	if v, ok := a.Get('Y'); ok {
		r.Y = cellsOf(v, area.H)
	}
	return r, c.fits(name, r, area)
}

// fits refuses a box that isn't inside the window's area, of area's size.
func (c *Client) fits(name string, r layout.Rect, area layout.Rect) error {
	if r.X < 0 || r.Y < 0 || r.X+r.W > area.W || r.Y+r.H > area.H {
		return fmt.Errorf("%s: a %dx%d floating pane at %d,%d doesn't fit in the window (%dx%d)", name, r.W, r.H, r.X, r.Y, area.W, area.H)
	}
	return nil
}

// bounds is r, in a window of area's size, as a floating layer's bounds
// (layout.Fractions).
func (c *Client) bounds(r layout.Rect, area layout.Rect) []float64 {
	b := layout.Fractions(r, area)
	return b[:]
}

// cmdNewPane makes a floating pane running a shell, in a new floating
// layer in front of the window of -t's pane (the current one): focused
// unless -d, labelled -T's title.
//
// TODO: -t takes only a window target, though the usage says a pane.
func cmdNewPane(x *Ctx, a *command.Args) error {
	if a.Has('M') {
		return newPaneMouse(x, a) // floatdrag.go
	}
	w, err := x.Window(a)
	if err != nil || w == nil {
		return err
	}
	r, err := x.c.newBox("new-pane", a, w, x.floatArea())
	if err != nil {
		return err
	}
	block := map[string]any{"flavor": "com.superlogical.terminal.shell"}
	if t, ok := a.Get('T'); ok && t != "" {
		block["label"] = t
	}
	var then func(json.RawMessage, error)
	if !a.Has('d') {
		then = x.followWindow(w.WindowID) // focus makes w the session's active window
	}
	x.goViewThen("session.new_layer", map[string]any{
		"session_id": x.c.session, "window_id": w.WindowID, "bounds": x.c.bounds(r, x.floatArea()),
		"layout": map[string]any{"block": block}, "focus": !a.Has('d'),
	}, then)
	return nil
}

// cmdBreakPane -W floats -s's pane (the current one), with new-pane's
// sizes and positions, and focuses it unless -d.
func cmdBreakPane(x *Ctx, a *command.Args) error {
	block, err := x.PaneArg(a, 's')
	if err != nil || block == "" {
		return err
	}
	w := x.c.windowOf(block)
	if w == nil {
		return errors.New("can't find pane")
	}
	if _, floating := layerOf(w, block); floating {
		return errors.New("break-pane: pane is already floating")
	}
	// The window's only tiled pane stays: floated, it would leave the
	// layout empty, with no tiled pane to join it back to (prefix @
	// twice would strand it).
	if t := w.Tiled(); t != nil && len(t.Blocks) == 1 && t.Blocks[0].BlockID == block {
		return errors.New("break-pane: the window's only tiled pane can't float")
	}
	r, err := x.c.newBox("break-pane", a, w, x.floatArea())
	if err != nil {
		return err
	}
	x.goView("session.float_block", map[string]any{"session_id": x.c.session, "block_id": block, "bounds": x.c.bounds(r, x.floatArea())})
	if !a.Has('d') && block != w.FocusedBlockID {
		x.selectBlock(block, false)
	}
	return nil
}

// joinFloating is join-pane from a floating pane (cmdJoinPane's
// floating source): it tiles it again beside -t's pane, or by default
// beside its window's last tiled pane (lastTiled), as joinTiled places
// it (-h, -b, -l, -p). A floating destination is refused.
func joinFloating(x *Ctx, a *command.Args, src string) error {
	dst := ""
	if _, ok := a.Get('t'); ok {
		var err error
		if dst, err = x.Pane(a); err != nil || dst == "" {
			return err
		}
	} else if w := x.c.windowOf(src); w != nil {
		dst = x.c.lastTiled(w)
	}
	switch {
	case dst == "":
		return errors.New("join-pane: no tiled pane to join")
	case dst == src:
		return errJoinSame
	case x.c.isFloating(dst):
		return errors.New("join-pane: a floating pane joins a tiled one, not another floating pane")
	}
	joinTiled(x, a, src, dst)
	return nil
}

// lastTiled is w's most recently focused tiled pane: its focused one if
// that is tiled, else the first tiled one on its stack of last panes,
// else the first of its layout's; "" if the layout is empty.
func (c *Client) lastTiled(w *rex.Window) string {
	t := w.Tiled()
	if t == nil {
		return ""
	}
	tiled := func(b string) bool {
		return slices.ContainsFunc(t.Blocks, func(bl rex.Block) bool { return bl.BlockID == b })
	}
	if tiled(w.FocusedBlockID) {
		return w.FocusedBlockID
	}
	for _, b := range c.track.panes[w.WindowID] {
		if tiled(b) {
			return b
		}
	}
	if order := paneOrder(w); len(order) > 0 && tiled(order[0]) {
		return order[0]
	}
	return ""
}

// cmdMovePane moves -t's floating pane (the current one): to -X and -Y,
// by -U, -D, -L and -R cells (one if no number; it stops at the window's
// edge), to -P's place, and in the stack of floating layers with -P
// front, back, forward or backward, or -z's place (0 is the front).
func cmdMovePane(x *Ctx, a *command.Args) error {
	if a.Has('M') {
		movePaneMouse(x) // floatdrag.go
		return nil
	}
	w, l, _, r, err := x.floatOf(a, 't')
	if err != nil {
		return err
	}
	area := x.floatArea()
	moved := false
	step := func(f byte) int {
		v, ok := a.Get(f)
		if !ok {
			return 0
		}
		moved = true
		if v == "" {
			return 1
		}
		n, _ := strconv.Atoi(v)
		return n
	}
	r.X += step('R') - step('L')
	r.Y += step('D') - step('U')
	r.X, r.Y = min(max(r.X, 0), area.W-r.W), min(max(r.Y, 0), area.H-r.H)
	if v, ok := a.Get('X'); ok {
		r.X, moved = cellsOf(v, area.W), true
	}
	if v, ok := a.Get('Y'); ok {
		r.Y, moved = cellsOf(v, area.H), true
	}
	p, _ := a.Get('P')
	if place := positions[p]; place != nil {
		r.X, r.Y = place(area.W, area.H, r.W, r.H)
		moved = true
	}
	if moved {
		// TODO: -P top-left-centre and the other quadrant centres can
		// put a default-sized float past the edge, and are refused:
		// clamp them into the window instead.
		if err := x.c.fits("move-pane", r, area); err != nil {
			return err
		}
		x.goView("session.resize_layer", map[string]any{"session_id": x.c.session, "layer_id": l.LayerID, "bounds": x.c.bounds(r, x.floatArea())})
	}
	if slices.Contains(zMoves, p) {
		x.restack(w, l, p)
	}
	if z, ok := a.Get('z'); ok {
		n, _ := strconv.Atoi(z)
		x.restackAt(w, l, n)
	}
	return nil
}

// floatsFrontFirst are w's floating layers' IDs, front first.
func floatsFrontFirst(w *rex.Window) []string {
	var ids []string
	tiled := w.Tiled()
	for i := len(w.Layers) - 1; i >= 0; i-- {
		if l := &w.Layers[i]; l != tiled {
			ids = append(ids, l.LayerID)
		}
	}
	return ids
}

// restack moves l in w's stack of floating layers as move-pane -P does.
func (x *Ctx) restack(w *rex.Window, l *rex.Layer, how string) {
	ids := floatsFrontFirst(w)
	i := slices.Index(ids, l.LayerID)
	switch how {
	case "front":
		x.restackAt(w, l, 0)
	case "back":
		x.restackAt(w, l, len(ids)-1)
	case "forward":
		x.restackAt(w, l, max(i-1, 0))
	case "backward":
		x.restackAt(w, l, min(i+1, len(ids)-1))
	case "forward-loop":
		if i == 0 {
			x.restackAt(w, l, len(ids)-1)
		} else {
			x.restackAt(w, l, i-1)
		}
	case "backward-loop":
		if i == len(ids)-1 {
			x.restackAt(w, l, 0)
		} else {
			x.restackAt(w, l, i+1)
		}
	}
}

// restackAt puts l at place n of w's floating layers, front first (past
// the back is the back), with one raise or lower: nothing if it is there.
func (x *Ctx) restackAt(w *rex.Window, l *rex.Layer, n int) {
	ids := floatsFrontFirst(w)
	i := slices.Index(ids, l.LayerID)
	n = min(n, len(ids)-1)
	if i < 0 || i == n {
		return
	}
	p := map[string]any{"session_id": x.c.session, "layer_id": l.LayerID}
	switch {
	case n == 0:
		x.goView("session.raise_layer", p)
	case n == len(ids)-1:
		x.goView("session.lower_layer", p)
	case n < i: // forward: just above the one at n
		p["relative_layer_id"] = ids[n]
		x.goView("session.raise_layer", p)
	default: // backward: just below the one at n
		p["relative_layer_id"] = ids[n]
		x.goView("session.lower_layer", p)
	}
}

// resizeFloat is resize-pane for block, a floating pane of win
// (cmdResizePane's floating branch), with resizeTiled's reading of the
// arguments: -x and -y (cells or a percentage of the window) set its
// box's size, keeping its top-left corner where it fits (else moving it
// in); each of -L, -R, -U and -D given moves that edge of the box out by
// the adjustment (1 without one), as tmux 3.8 does for a floating pane,
// stopping at the window's edges.
//
// TODO: tmux takes a negative adjustment to move an edge in; the
// adjustment here is positive, as for a tiled pane, so a box shrinks
// only by -x or -y.
func resizeFloat(x *Ctx, a *command.Args, win *rex.Window, block string) error {
	l, _ := layerOf(win, block)
	area := x.floatArea()
	r := layout.Cells(l.Bounds, area)
	n, err := resizeAdjustment(a)
	if err != nil {
		return err
	}
	for _, f := range []byte{'x', 'y'} {
		v, err := resizeSize(a, f, map[byte]int{'x': area.W, 'y': area.H}[f])
		switch {
		case err != nil:
			return err
		case v >= 0 && f == 'x':
			r.W = v
		case v >= 0:
			r.H = v
		}
	}
	// TODO: under 3x3 the message says "doesn't fit" where the minimum
	// size is the reason.
	if r.W > area.W || r.H > area.H || r.W < 3 || r.H < 3 {
		return fmt.Errorf("resize-pane: a %dx%d floating pane doesn't fit in the window (%dx%d)", r.W, r.H, area.W, area.H)
	}
	r.X, r.Y = min(r.X, area.W-r.W), min(r.Y, area.H-r.H)
	edge := func(f byte) int {
		if a.Has(f) {
			return n
		}
		return 0
	}
	left, right := max(r.X-edge('L'), 0), min(r.X+r.W+edge('R'), area.W)
	top, bottom := max(r.Y-edge('U'), 0), min(r.Y+r.H+edge('D'), area.H)
	r = layout.Rect{X: left, Y: top, W: right - left, H: bottom - top}
	x.goView("session.resize_layer", map[string]any{"session_id": x.c.session, "layer_id": l.LayerID, "bounds": x.c.bounds(r, x.floatArea())})
	return nil
}

// cmdMinimizePane, trex's own, minimizes -t's floating pane's layer (the
// current pane's), or returns a minimized one to normal, raised and
// focused (session.set_layer_state). Rex refuses to minimize a window's
// last visible panes.
//
// TODO: a minimized float leaves no trace on screen (no indicator, by
// the owner's choice): prefix o and the other + and - targets pass it
// by (walkOrder), so only its number (.N) reaches it.
func cmdMinimizePane(x *Ctx, a *command.Args) error {
	w, l, _, _, err := x.floatOf(a, 't')
	if err != nil {
		return err
	}
	p := map[string]any{"session_id": x.c.session, "layer_id": l.LayerID, "state": "minimized"}
	var then func(json.RawMessage, error)
	if l.State == "minimized" {
		p["state"], p["focus"] = "normal", true
		then = x.followWindow(w.WindowID) // focus makes w the session's active window
	}
	x.goViewThen("session.set_layer_state", p, then)
	return nil
}

// raiseIfFloating raises block's floating layer to the front of its
// window, unless it is there already: a click on a floating pane raises
// it.
func (x *Ctx) raiseIfFloating(block string) {
	w := x.c.windowOf(block)
	if w == nil {
		return
	}
	if l, floating := layerOf(w, block); floating {
		if ids := floatsFrontFirst(w); len(ids) > 0 && ids[0] != l.LayerID {
			x.goView("session.raise_layer", map[string]any{"session_id": x.c.session, "layer_id": l.LayerID})
		}
	}
}

// noteFocus is the end of a focus change trex asked for: the first view
// at the revision its answer names or later decides whether to raise the
// pane focused (raiseCoveredFocus).
//
// TODO: the raise (and the move keys' second command, which waits for
// the view the first made) relies on Rex's answers naming a revision;
// and a mode key's focus change doesn't mark the frame dirty here, so
// the raise waits for the next redraw.
func (c *Client) noteFocus(result json.RawMessage, err error) {
	var r struct {
		Revision uint64 `json:"revision"`
	}
	if err == nil && json.Unmarshal(result, &r) == nil && r.Revision > 0 {
		c.raiseAfter = r.Revision
	}
}

// raiseCoveredFocus raises the focused pane's floating layer when a
// focus change trex asked for (select-pane, prefix o, last-pane, a .N
// target; noteFocus) lands on a pane the user can't see, or whose cursor
// is covered: once, in the first frame of a view at the revision the
// focus call's answer named or later. Focus moved by others (Rex.app, a
// script, the server after a close) never raises: the user didn't ask
// to look there, and two clients can't then raise against each other. A
// tiled pane under a float can't be raised: the status line's warning
// stays.
//
// TODO: a focused float that is mostly buried but whose cursor cell
// shows isn't raised; tmux always brings the active float to the front.
func (c *Client) raiseCoveredFocus() {
	r := c.raiseAfter
	if r == 0 || c.view == nil || c.view.Revision < r {
		return
	}
	c.raiseAfter = 0
	win := c.activeWindow()
	if c.focusWarn == focusShown || win == nil {
		return
	}
	l, floating := layerOf(win, win.FocusedBlockID)
	if !floating || l.State == "minimized" {
		return
	}
	if ids := floatsFrontFirst(win); len(ids) > 0 && ids[0] != l.LayerID {
		c.link.Go("session.raise_layer", map[string]any{"session_id": c.session, "layer_id": l.LayerID})
	}
}

// hasFloats reports whether w has floating layers.
func hasFloats(w *rex.Window) bool { return w != nil && len(w.Layers) > 1 }

// walkOrder is order (w's paneOrder) as + and - targets step through it
// from base: without the panes of minimized floating layers, as the
// server's focus_next_pane skips them (focusing one would bring its
// layer back). base stays, minimized or not, so the step starts from it.
// The panes keep their numbers: .N still reaches them.
//
// TODO: the walk starts at the view's focused pane; two presses of
// prefix o before the first's view arrives land on the same pane: base
// it on the focus call in flight (pendingFocus) instead.
func walkOrder(w *rex.Window, order []string, base string) []string {
	hidden := map[string]bool{}
	for _, l := range w.Layers {
		if l.State == "minimized" {
			for _, b := range l.Blocks {
				hidden[b.BlockID] = true
			}
		}
	}
	if len(hidden) == 0 {
		return order
	}
	return slices.DeleteFunc(slices.Clone(order), func(b string) bool { return hidden[b] && b != base })
}
