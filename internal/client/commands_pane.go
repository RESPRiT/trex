package client

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/rex"
)

func init() {
	commands.Register(command.Spec{Name: "split-window", Alias: "splitw", Flags: "c:hvt:", MaxArgs: -1,
		Usage: "[-hv] [-c start-directory] [-t target-pane]", ViewChanging: true, Check: checkNoShellCommand("split-window")}, cmdSplitWindow)
	commands.Register(command.Spec{Name: "select-pane", Alias: "selectp", Flags: "DLlRUZt:", Usage: "[-DLlRUZ] [-t target-pane]", ViewChanging: true, Check: checkSelectPane}, cmdSelectPane)
	commands.Register(command.Spec{Name: "last-pane", Alias: "lastp", Flags: "Zt:", Usage: "[-Z] [-t target-window]", ViewChanging: true}, cmdLastPane)
	commands.Register(command.Spec{Name: "resize-pane", Alias: "resizep", Flags: "DLMRUZt:x:y:", MaxArgs: 1,
		Usage: "[-DLMRUZ] [-x width] [-y height] [-t target-pane] [adjustment]", ViewChanging: true, Check: checkResizePane}, cmdResizePane)
	commands.Register(command.Spec{Name: "swap-pane", Alias: "swapp", Flags: "dDs:t:UZ", Usage: "[-dDUZ] [-s src-pane] [-t dst-pane]", ViewChanging: true}, cmdSwapPane)
	commands.Register(command.Spec{Name: "kill-pane", Alias: "killp", Flags: "t:", Usage: "[-t target-pane]", ViewChanging: true}, cmdKillPane)
	commands.Register(command.Spec{Name: "join-pane", Alias: "joinp", Flags: "bhvl:p:s:t:",
		Usage: "[-bhv] [-l size%] [-p percentage] [-s src-pane] [-t dst-pane]", ViewChanging: true, Check: checkJoinPane}, cmdJoinPane)
	commands.Register(command.Spec{Name: "send-keys", Alias: "send", Flags: "MXN:t:", MaxArgs: -1,
		Usage: "-M | -X [-N repeat-count] [-t target-pane] command [argument ...]", Check: checkSendKeys}, cmdSendKeys)

	bindDefault("prefix", "%", "split-window -h", "Split window horizontally")
	bindDefault("prefix", `"`, "split-window -v", "Split window vertically")
	bindDefault("prefix", "o", "select-pane -t :.+", "Select the next pane")
	bindDefault("prefix", ";", "last-pane", "Move to the previously active pane")
	bindDefaultRepeat("prefix", "Up", "select-pane -U", "Select the pane above the active pane")
	bindDefaultRepeat("prefix", "Down", "select-pane -D", "Select the pane below the active pane")
	bindDefaultRepeat("prefix", "Left", "select-pane -L", "Select the pane to the left of the active pane")
	bindDefaultRepeat("prefix", "Right", "select-pane -R", "Select the pane to the right of the active pane")
	bindDefault("prefix", "z", "resize-pane -Z", "Zoom the active pane")
	bindDefaultRepeat("prefix", "C-Up", "resize-pane -U", "Resize the pane up")
	bindDefaultRepeat("prefix", "C-Down", "resize-pane -D", "Resize the pane down")
	bindDefaultRepeat("prefix", "C-Left", "resize-pane -L", "Resize the pane left")
	bindDefaultRepeat("prefix", "C-Right", "resize-pane -R", "Resize the pane right")
	bindDefaultRepeat("prefix", "M-Up", "resize-pane -U 5", "Resize the pane up by 5")
	bindDefaultRepeat("prefix", "M-Down", "resize-pane -D 5", "Resize the pane down by 5")
	bindDefaultRepeat("prefix", "M-Left", "resize-pane -L 5", "Resize the pane left by 5")
	bindDefaultRepeat("prefix", "M-Right", "resize-pane -R 5", "Resize the pane right by 5")
	bindDefault("prefix", "{", "swap-pane -U", "Swap the active pane with the pane above")
	bindDefault("prefix", "}", "swap-pane -D", "Swap the active pane with the pane below")
	bindDefault("prefix", "x", `confirm-before -p "kill-pane #P? (y/n)" kill-pane`, "Kill the active pane")

	// tmux's, but for its menus and paste buffers, which trex lacks:
	// buttons 2 and 3 select and pass the click on, as button 1 does.
	for _, b := range []string{"1", "2", "3"} {
		bindDefault("root", "MouseDown"+b+"Pane", "select-pane -t = ; send-keys -M", "Select the pane clicked and pass the click on")
	}
	bindDefault("root", "MouseDown1Border", "select-pane -t =", "Select the pane beside the border clicked")
}

// cmdSplitWindow splits the focused pane, or -t's. As in tmux, -h puts
// the new pane to the right (Rex's "horizontal") and the default is below.
// -c is accepted, so tmux configurations' bindings work, and ignored.
func cmdSplitWindow(x *Ctx, a *command.Args) error {
	ignoreStartDir("split-window", a)
	block, err := x.Pane(a)
	if err != nil || block == "" {
		return err
	}
	dir := "vertical"
	if a.Has('h') {
		dir = "horizontal"
	}
	followed := x.follow(block) // focus makes its window the session's
	x.goViewThen("session.new_split", map[string]any{
		"session_id": x.c.session, "anchor_id": block, "direction": dir, "side": "after", "layout": shellLayout(), "focus": true,
	}, followed)
	return nil
}

var paneDirections = []struct {
	flag byte
	dir  string
}{{'U', "up"}, {'D', "down"}, {'L', "left"}, {'R', "right"}}

// cmdSelectPane moves focus in a direction, or to the next pane with
// -t :.+ (when the Ctx has no pane), a relative move Rex does itself, or
// else focuses a pane: -t's,
// or without flags the Ctx's (a mouse binding's pane), if it isn't
// focused already. -l is last-pane, in the window of the pane -t names
// (the current one without it), with -Z to keep the zoom; as in tmux,
// -l wins over -U, -D, -L and -R.
func cmdSelectPane(x *Ctx, a *command.Args) error {
	dir := ""
	n := 0
	for _, d := range paneDirections {
		if a.Has(d.flag) {
			dir = d.dir
			n++
		}
	}
	t, hasT := a.Get('t')
	if a.Has('l') {
		block, err := x.Pane(a)
		if errors.Is(err, errNoMouseTarget) {
			return errors.New("select-pane: " + err.Error())
		}
		if err != nil || block == "" {
			return err
		}
		return goLastPane(x, x.c.windowOf(block), a.Has('Z'))
	}
	if hasT {
		n++
	}
	switch {
	case n > 1:
		return errors.New("select-pane: only one of -U, -D, -L, -R, or -t")
	case dir != "":
		x.goViewAsserted("session.focus_direction", map[string]any{"session_id": x.c.session, "direction": dir, "wrap": true}, x.c.noteFocus)
	case t == ":.+" && x.pane == "" && !hasFloats(x.c.activeWindow()):
		// From the active window's focused pane, as the resolver would
		// count; a Ctx pane (a prompt's, a mouse binding's) is resolved.
		// With floating panes the next one is paneOrder's (the
		// default branch): the server's order follows the layers' stack,
		// which a raise changes.
		x.goViewAsserted("session.focus_next_pane", map[string]any{"session_id": x.c.session, "wrap": true}, x.c.noteFocus)
	default:
		block, err := x.Pane(a)
		if errors.Is(err, errNoMouseTarget) {
			return errors.New("select-pane: " + err.Error())
		}
		if err != nil || block == "" {
			return err
		}
		// A click (a mouse binding's select-pane) on a floating pane
		// raises it; a focus by keys raises it only if it lands covered
		// (raiseCoveredFocus).
		if x.Mouse != nil && x.Src.isUse() {
			if x.c.isFloating(block) {
				// A click on a floating pane takes the window, even one
				// already focused and in front, which sends nothing.
				x.c.use()
			}
		}
		x.selectBlock(block, x.Mouse == nil)
		if x.Mouse != nil {
			x.raiseIfFloating(block)
		}
	}
	return nil
}

// checkSelectPane: -Z only with -l (last-pane -Z). Without -l it is
// refused as a config words a flag tmux takes and trex doesn't.
func checkSelectPane(a *command.Args) error {
	if a.Has('Z') && !a.Has('l') {
		return unsupportedf("select-pane -Z: %v", command.ErrUnsupported)
	}
	return nil
}

// selectBlock focuses block, unless it is focused already in trex's
// window and that is the session's active window, and shows its window
// (follow); with raiseCovered, its layer is raised if it lands covered
// (raiseCoveredFocus). So a click on the focused pane makes trex's
// window the session's.
//
// TODO: select-pane -t on a float already focused but covered does
// nothing (no focus call, so no raise).
func (x *Ctx) selectBlock(block string, raiseCovered bool) {
	// Already focused, unless a focus call for another block is in
	// flight: the view doesn't show it yet.
	f := x.c.focusing
	other := f.block != "" && f.gen == x.c.gen && f.block != block
	if win := x.c.activeWindow(); win != nil && win.FocusedBlockID == block && !other && x.c.sessWin == x.c.win {
		return
	}
	x.focusBlock(block, raiseCovered, x.follow(block))
}

// cmdLastPane focuses the last pane (see focusTrack) of the window -t
// names, the current one without it. Unlike tmux, which changes that
// window's active pane where it is, a window other than the active one
// becomes active, as Rex focuses the pane there. -Z keeps the zoom, as
// in tmux (see goLastPane); without -Z, Rex ends the zoom of the
// window's layout when focus moves to another of its panes, and a
// floating pane's when focus moves anywhere, as tmux unzooms.
func cmdLastPane(x *Ctx, a *command.Args) error {
	w, err := x.Window(a)
	if errors.Is(err, errNoMouseTarget) {
		return errors.New("last-pane: " + err.Error())
	}
	if err != nil || w == nil {
		return err
	}
	return goLastPane(x, w, a.Has('Z'))
}

// goLastPane focuses w's last pane, or fails with tmux's error if it has
// none. With keepZoom, if the zoom of the last pane's layer is on (the
// layout's for a tiled pane, the floating layers' for a floating one,
// as cmdResizePane reads them), it is focused zoomed in one call
// (session.zoom_block), so the window stays zoomed.
//
// As in tmux's cmd-select-pane.c, a window with no last pane and exactly
// two panes goes to the other one (a pane never visited, such as one
// split with -d, or both at attach). The panes counted are all those
// paneOrder lists, floating ones included: tmux has no floating panes,
// and a floating pane is one Rex focuses and prefix o reaches like any
// other. The ! and {last} targets have no such fallback, as in tmux.
//
// The last pane is the view's: pressed again before the server's view
// of the first focus is in (on a slow link, say), it names the same pane
// again, which changes nothing, where tmux goes back.
func goLastPane(x *Ctx, w *rex.Window, keepZoom bool) error {
	if w == nil {
		return errNoLastPane
	}
	b := x.c.lastPane(w)
	if order := paneOrder(w); b == "" && len(order) == 2 && slices.Contains(order, w.FocusedBlockID) {
		b = order[0]
		if b == w.FocusedBlockID {
			b = order[1]
		}
	}
	if b == "" {
		return errNoLastPane
	}
	zoomed := w.ZoomedBlockID != "" && w.ZoomedBlockID != w.TiledZoomedBlockID // the floating layers'
	if t := w.Tiled(); t != nil && slices.ContainsFunc(t.Blocks, func(bl rex.Block) bool { return bl.BlockID == b }) {
		zoomed = w.TiledZoomedBlockID != ""
	}
	if keepZoom && zoomed {
		x.goViewThen("session.zoom_block", map[string]any{"session_id": x.c.session, "block_id": b, "zoom": true}, x.follow(b))
		return nil
	}
	x.selectBlock(b, true)
	return nil
}

// pendingFocus is select-pane's session.focus_block in flight: its
// block, the connection it went on (Client.gen) and its number. A
// select-pane of the same block meanwhile sends nothing, so a burst of
// wheel notches over an unfocused pane in copy mode (each runs
// select-pane) focuses it once; a select-pane of the block the view
// shows focused does send, since the call in flight will move focus. It
// is cleared by the call's answer (however it is answered: a lost call
// is answered too), by a view that shows the block focused (focusShown),
// by any other view-changing call (goViewThen), which may move focus,
// and it counts for nothing on a later connection.
//
// It can still drop a focus that was needed within one reply's round
// trip: when a view-changing call trex didn't make (another client's,
// a Lua binding's), or a view that arrives late, moves focus away after
// the call was sent and before its answer, a
// select-pane of the same block meanwhile sends nothing. The next click
// or notch after the answer sends it; main (no dedupe) is no better off,
// since its focus calls race the same way.
type pendingFocus struct {
	block string
	gen   uint64
	seq   uint64
}

// focusBlock focuses block, unless a focus call for it is in flight.
// Only a call goView counts (one the user ran here, online) is tracked;
// its then, told however the call ends, clears the state, and runs after
// (follow's), if not nil.
func (x *Ctx) focusBlock(block string, raiseCovered bool, after func(json.RawMessage, error)) {
	c := x.c
	if f := c.focusing; f.block == block && f.gen == c.gen {
		return
	}
	seq := c.focusing.seq + 1
	payload := map[string]any{"session_id": c.session, "block_id": block}
	sess := c.sessionState
	tracked := x.goViewThen("session.focus_block", payload, func(result json.RawMessage, err error) {
		if c.sessionState == sess && c.focusing.seq == seq {
			c.focusing.block = ""
		}
		if raiseCovered && c.sessionState == sess {
			c.noteFocus(result, err)
		}
		if after != nil {
			after(result, err)
		}
	})
	c.focusing = pendingFocus{seq: seq}
	if tracked {
		c.focusing.block, c.focusing.gen = block, c.gen
	}
}

// focusShown clears the focus call in flight once the view shows its
// block focused in its window.
func (c *Client) focusShown() {
	if b := c.focusing.block; b != "" {
		if w := c.windowOf(b); w == nil || w.FocusedBlockID == b {
			c.focusing.block = ""
		}
	}
}

// cmdResizePane zooms with -Z, drags a border with -M
// (resizePaneMouse), or moves a tiled pane's border: as in
// tmux, the zoom of the pane's window ends first, then -x and -y size the
// pane, then -L, -R, -U or -D (the first of them, in that order, as
// tmux takes it) moves its border by the adjustment, 1 cell by default.
func cmdResizePane(x *Ctx, a *command.Args) error {
	if a.Has('Z') {
		return zoomPane(x, a)
	}
	// TODO: resize-pane -M -Z toggles the zoom (-Z is handled first),
	// where tmux lets -M win; and -M -t nosuch is silent.
	if a.Has('M') {
		return resizePaneMouse(x, a) // -M wins over the other flags, as in tmux
	}
	block, err := x.Pane(a)
	win := x.c.windowOf(block)
	if err != nil || block == "" || win == nil {
		return err
	}
	if !tiledBlock(win, block) {
		return resizeFloat(x, a, win, block) // commands_float.go
	}
	return resizeTiled(x, a, win, block)
}

// resizeDirs are resize-pane's directions, in the order tmux takes the
// first of them given.
var resizeDirs = []struct {
	flag byte
	dir  layout.Dir
}{{'L', layout.Left}, {'R', layout.Right}, {'U', layout.Up}, {'D', layout.Down}}

// resizeTiled is resize-pane for block, a pane of win's layout. A zoomed
// window is unzoomed (zoom_block, as -Z sends it for the focused pane),
// as tmux unzooms it, and the borders are the layout's without the
// zoom. Each size or direction moves one of the pane's own borders
// (Result.PaneBorder): -x and -y put it where the pane gets that many
// cells (setSplitRatio), a direction shifts it (shiftSplit), so
// presses quicker than the view add up and a list waits for the resize
// it asked. A pane with no border that way changes nothing, as in tmux.
func resizeTiled(x *Ctx, a *command.Args, win *rex.Window, block string) error {
	c := x.c
	n, err := resizeAdjustment(a)
	if err != nil {
		return err
	}
	area := x.commandArea(win)
	cols, err := resizeSize(a, 'x', area.W)
	if err != nil {
		return err
	}
	rows, err := resizeSize(a, 'y', area.H)
	if err != nil {
		return err
	}
	if win.TiledZoomedBlockID != "" {
		// TODO: with the window's focus on a floating pane, this names
		// the floating layers' zoom, not the layout's: repro: zoom a
		// tiled pane, focus a float, resize-pane -t :.0 -R.
		x.goView("session.zoom_block", map[string]any{"session_id": c.session, "window_id": win.WindowID, "zoom": false})
	}
	unzoomed := *win
	unzoomed.TiledZoomedBlockID = ""
	lay := layout.Compute(&unzoomed, area)
	pane := slices.IndexFunc(lay.Panes, func(p layout.Pane) bool { return p.BlockID == block })
	if pane < 0 {
		return nil // too small to show
	}
	r := lay.Panes[pane].Rect
	for _, s := range []struct {
		dir    layout.Dir
		size   int
		start  int
		extent int
	}{{layout.Right, cols, r.X, r.W}, {layout.Down, rows, r.Y, r.H}} {
		b, _, ok := lay.PaneBorder(block, s.dir)
		if s.size < 0 || !ok {
			continue
		}
		// The line after the pane, or before it when the pane is the
		// last of its row (column), as tmux's layout_resize_pane_to.
		pos := s.start + s.size
		if b.Pos() < s.start {
			pos = s.start + s.extent - 1 - s.size
		}
		x.setSplitRatio(b, b.RatioAt(pos))
	}
	for _, d := range resizeDirs {
		if !a.Has(d.flag) {
			continue
		}
		if b, sign, ok := lay.PaneBorder(block, d.dir); ok {
			x.shiftSplit(b, sign*n)
		}
		break
	}
	return nil
}

// tiledBlock reports whether block is in win's layout, not a floating
// layer.
func tiledBlock(win *rex.Window, block string) bool {
	t := win.Tiled()
	return t != nil && slices.ContainsFunc(t.Blocks, func(b rex.Block) bool { return b.BlockID == block })
}

// zoomPane is resize-pane -Z. It
// toggles the zoom of the block's layer, the layout's or the floating
// layers', in the block's window. For the window's focused block it names
// the window, which leaves the focus and the active window alone, and
// lets the server toggle, so presses quicker than the view still toggle
// each time. Any other block the server focuses first, switching to its
// window; that focus can end a zoom, so the zoom wanted is sent as the
// view shows it: off if the block's layer is zoomed, as tmux unzooms a
// zoomed window whichever pane -t names.
func zoomPane(x *Ctx, a *command.Args) error {
	block, err := x.Pane(a)
	win := x.c.windowOf(block)
	if err != nil || block == "" || win == nil {
		return err
	}
	if block == win.FocusedBlockID {
		x.goView("session.zoom_block", map[string]any{"session_id": x.c.session, "window_id": win.WindowID})
		return nil
	}
	zoomed := win.TiledZoomedBlockID != ""
	if t := win.Tiled(); t == nil || !slices.ContainsFunc(t.Blocks, func(b rex.Block) bool { return b.BlockID == block }) {
		// A floating layer's zoom: the focused block, zoomed, not the layout's.
		zoomed = win.ZoomedBlockID != "" && win.ZoomedBlockID != win.TiledZoomedBlockID
	}
	x.goViewThen("session.zoom_block", map[string]any{"session_id": x.c.session, "block_id": block, "zoom": !zoomed}, x.follow(block))
	return nil
}

// cmdSwapPane swaps two panes' places (session.swap_blocks, one call):
// -t's pane (the current one without it) with -s's (the current one), or
// with -D the pane after it in pane order (paneOrder, wrapping around,
// as {next} counts), with -U the one before it; -D wins, and -s is
// ignored with either, as in tmux. The two may be in different windows.
// The same pane twice changes nothing, as in tmux.
//
// Focus ends where tmux 3.4 puts the active pane. The server moves
// focus with the focused block (and its window becomes active). In one
// window tmux makes the -t pane active, wherever it went; with -d the
// focused pane keeps focus if it is -s's, and if it is -t's the pane
// that arrived in its place takes it. Across windows the focused place
// stays focused, with the pane that arrived there, and the current
// window stays current. Where these differ, one session.focus_block
// after the swap focuses tmux's pane.
//
// As in tmux, the zoom of each window ends first, unless -Z: then the
// server keeps the zoom on its block, which stays zoomed.
func cmdSwapPane(x *Ctx, a *command.Args) error {
	c := x.c
	dst, err := x.Pane(a)
	dw := c.windowOf(dst)
	if err != nil || dst == "" || dw == nil {
		return err
	}
	src := ""
	if a.Has('D') || a.Has('U') {
		// A tiled pane swaps with the next tiled one (paneOrder's tiled
		// panes), never a floating one.
		order := paneOrder(dw)
		if tiledBlock(dw, dst) {
			order = slices.DeleteFunc(order, func(b string) bool { return !tiledBlock(dw, b) })
		}
		i := slices.Index(order, dst)
		if i < 0 {
			return nil
		}
		step := -1
		if a.Has('D') {
			step = 1
		}
		src = order[wrap(i, step, len(order))]
	} else if src, err = x.PaneArg(a, 's'); err != nil || src == "" {
		return err
	}
	sw := c.windowOf(src)
	if sw == nil || src == dst {
		return nil
	}
	if !tiledBlock(sw, src) || !tiledBlock(dw, dst) {
		return errors.New("swap-pane: floating panes are not supported yet")
	}
	if !a.Has('Z') {
		ws := []*rex.Window{dw}
		if sw != dw {
			ws = append(ws, sw)
		}
		for _, w := range ws {
			if w.TiledZoomedBlockID != "" {
				x.goView("session.zoom_block", map[string]any{"session_id": c.session, "window_id": w.WindowID, "zoom": false})
			}
		}
	}
	focused := ""
	aw := c.activeWindow()
	if aw != nil {
		focused = aw.FocusedBlockID
	}
	// The server's focus rule is the session's active window's: trex's
	// first. The focus calls after it leave trex's window where it is.
	x.goViewAsserted("session.swap_blocks", map[string]any{"session_id": c.session, "block_id": src, "other_block_id": dst}, nil)
	// TODO: across windows with neither pane focused, tmux makes the
	// pane that arrived in the current window active; trex leaves focus
	// to the server: repro: focus pane 1 of window 0, swap-pane -s :0.0
	// -t :1.0.
	switch {
	case focused == src && (!a.Has('d') || sw != dw):
		x.focusBlock(dst, false, nil) // the -t pane, or across windows the one now in the focused place
	case focused == dst && (a.Has('d') || sw != dw):
		x.focusBlock(src, false, nil)
	case focused != dst && !a.Has('d') && sw == dw && dw == aw:
		x.focusBlock(dst, false, nil)
	}
	return nil
}

func cmdKillPane(x *Ctx, a *command.Args) error {
	block, err := x.Pane(a)
	if err != nil || block == "" {
		return err
	}
	x.goView("block.close", map[string]any{"session_id": x.c.session, "block_id": block, "undoable": true})
	return nil
}

// cmdJoinPane moves the pane -s names (the current pane without it: tmux
// takes the marked pane, which trex never has, and with none marked the
// current one) next to the pane -t names (the current pane without it),
// in the same window or another, as tmux's join-pane, with one call,
// session.move_block. As in tmux the two must differ, -h puts them side
// by side, -v (the default) one above the other, and -b puts the moved
// pane first (left or above); -h with -v is -h, as in tmux. A window the
// move empties closes (the server does it). What follows is the
// server's: the focus moves with the pane only if it was its window's
// focused one, its new window then becoming active (tmux focuses the
// moved pane, and its window, either way), and a zoom in the
// destination window stays unless the focus moves into it (tmux
// unzooms).
//
// A floating source is tiled again by joinFloating; a floating
// destination for a tiled source is refused.
func cmdJoinPane(x *Ctx, a *command.Args) error {
	src, err := x.PaneArg(a, 's')
	if err == nil {
		var dst string
		dst, err = x.Pane(a)
		if err == nil && src != "" && dst != "" {
			if x.c.isFloating(src) {
				return joinFloating(x, a, src) // commands_float.go
			}
			switch {
			case src == dst:
				return errJoinSame
			case x.c.isFloating(src) || x.c.isFloating(dst):
				return errJoinFloating
			}
			joinTiled(x, a, src, dst)
			return nil
		}
	}
	if errors.Is(err, errNoMouseTarget) {
		return errors.New("join-pane: " + err.Error())
	}
	return err
}

var (
	errJoinSame     = errors.New("source and target panes must be different") // tmux's
	errJoinFloating = errors.New("join-pane: floating panes are not supported yet")
)

// joinTiled moves src next to dst, both in their windows' layouts.
// -l N% or -p N gives the moved pane N percent of dst's space (-l wins,
// as in tmux), the before part's fraction being the ratio the server
// takes; without either the server halves it.
func joinTiled(x *Ctx, a *command.Args, src, dst string) {
	p := map[string]any{"session_id": x.c.session, "block_id": src, "anchor_block_id": dst,
		"direction": "vertical", "side": "after"}
	if a.Has('h') {
		p["direction"] = "horizontal"
	}
	if a.Has('b') {
		p["side"] = "before"
	}
	if pct, ok, _ := joinPercent(a); ok {
		if !a.Has('b') {
			pct = 100 - pct // the moved pane is the after part
		}
		p["ratio"] = float64(pct) / 100
	}
	var then func(json.RawMessage, error)
	if w := x.c.windowOf(src); w != nil && w.FocusedBlockID == src {
		then = x.follow(dst) // the focus moves with it, making dst's window active
	}
	x.goViewThen("session.move_block", p, then)
}

// joinPercent is the moved pane's share, in percent, that -l N% or -p N
// asks for (ok false for neither), or why it can't be had: tmux's errors
// for a size that isn't a number or is out of its range, and for one
// only trex can't do, -l in cells (a ratio of the destination's space
// gives a number of cells only by rounding) or 0% or 100% (the server
// takes a ratio strictly between 0 and 1, where tmux shrinks a pane to
// its least).
func joinPercent(a *command.Args) (int, bool, error) {
	s, ok := a.Get('l')
	if ok {
		var pct bool
		if s, pct = strings.CutSuffix(s, "%"); !pct {
			return 0, false, unsupportedf("join-pane -l: a size in cells: not supported in trex (give a percentage, -l 30%%)")
		}
	} else if s, ok = a.Get('p'); !ok {
		return 0, false, nil
	}
	n, err := strconv.Atoi(s)
	switch {
	case err != nil && !errors.Is(err, strconv.ErrRange):
		return 0, false, errors.New("size invalid")
	case n < 0:
		return 0, false, errors.New("size too small")
	case err != nil || n > 100:
		return 0, false, errors.New("size too large")
	case n == 0 || n == 100:
		return 0, false, unsupportedf("join-pane: a size of %d%%: not supported in trex (1%% to 99%%)", n)
	}
	return n, true, nil
}

// checkJoinPane: a size joinPercent takes.
func checkJoinPane(a *command.Args) error {
	_, _, err := joinPercent(a)
	return err
}

// isFloating reports whether block is in one of its window's floating
// layers, not in its layout.
func (c *Client) isFloating(block string) bool {
	w := c.windowOf(block)
	if w == nil {
		return false
	}
	t := w.Tiled()
	return t == nil || !slices.ContainsFunc(t.Blocks, func(b rex.Block) bool { return b.BlockID == block })
}

// cmdSendKeys runs a command in a pane's mode, as tmux's send-keys -X,
// through the mode's ModeCommander, or with -M sends the mouse event
// that ran it on to the pane it was on (forwardMouse). Sending keys to
// the program isn't supported yet.
func cmdSendKeys(x *Ctx, a *command.Args) error {
	if a.Has('M') {
		if x.Mouse == nil {
			return errors.New("send-keys: " + errNoMouseTarget.Error())
		}
		x.c.forwardMouse(x.Mouse)
		return nil
	}
	// checkSendKeys has passed: -X, a copy-mode command, a readable count.
	n := 1
	if s, ok := a.Get('N'); ok {
		n, _ = repeatCount(s)
	}
	block, err := x.Pane(a)
	if err != nil {
		return err
	}
	mc, ok := x.c.paneModes[block].(ModeCommander)
	if !ok {
		return errors.New("send-keys: not in a mode")
	}
	return mc.Command(x, a.Positional[0], a.Positional[1:], n)
}
