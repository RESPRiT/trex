package client

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

func init() {
	commands.Register(command.Spec{Name: "split-window", Alias: "splitw", Flags: "hvt:", Usage: "[-hv] [-t target-pane]", ViewChanging: true}, cmdSplitWindow)
	commands.Register(command.Spec{Name: "select-pane", Alias: "selectp", Flags: "DLRUt:", Usage: "[-DLRU] [-t target-pane]", ViewChanging: true}, cmdSelectPane)
	commands.Register(command.Spec{Name: "resize-pane", Alias: "resizep", Flags: "Zt:", Usage: "[-Z] [-t target-pane]", ViewChanging: true}, cmdResizePane)
	commands.Register(command.Spec{Name: "kill-pane", Alias: "killp", Flags: "t:", Usage: "[-t target-pane]", ViewChanging: true}, cmdKillPane)
	commands.Register(command.Spec{Name: "send-keys", Alias: "send", Flags: "MXN:t:", MaxArgs: -1,
		Usage: "-M | -X [-N repeat-count] [-t target-pane] command [argument ...]"}, cmdSendKeys)

	bindDefault("prefix", "%", "split-window -h", "Split window horizontally")
	bindDefault("prefix", `"`, "split-window -v", "Split window vertically")
	bindDefault("prefix", "o", "select-pane -t :.+", "Select the next pane")
	bindDefault("prefix", "Up", "select-pane -U", "Select the pane above the active pane")
	bindDefault("prefix", "Down", "select-pane -D", "Select the pane below the active pane")
	bindDefault("prefix", "Left", "select-pane -L", "Select the pane to the left of the active pane")
	bindDefault("prefix", "Right", "select-pane -R", "Select the pane to the right of the active pane")
	bindDefault("prefix", "z", "resize-pane -Z", "Zoom the active pane")
	bindDefault("prefix", "x", "kill-pane", "Kill the active pane")

	// tmux's, but for its menus and paste buffers, which trex lacks:
	// buttons 2 and 3 select and pass the click on, as button 1 does.
	for _, b := range []string{"1", "2", "3"} {
		bindDefault("root", "MouseDown"+b+"Pane", "select-pane -t = ; send-keys -M", "Select the pane clicked and pass the click on")
	}
	bindDefault("root", "MouseDown1Border", "select-pane -t =", "Select the pane beside the border clicked")
}

// cmdSplitWindow splits the focused pane, or -t's. As in tmux, -h puts
// the new pane to the right (Rex's "horizontal") and the default is below.
func cmdSplitWindow(x *Ctx, a *command.Args) error {
	block, err := x.Pane(a)
	if err != nil || block == "" {
		return err
	}
	dir := "vertical"
	if a.Has('h') {
		dir = "horizontal"
	}
	x.goView("session.new_split", map[string]any{
		"session_id": x.c.session, "anchor_id": block, "direction": dir, "side": "after", "layout": shellLayout(), "focus": true,
	})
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
// focused already.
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
	if hasT {
		n++
	}
	switch {
	case n > 1:
		return errors.New("select-pane: only one of -U, -D, -L, -R, or -t")
	case dir != "":
		x.goView("session.focus_direction", map[string]any{"session_id": x.c.session, "direction": dir, "wrap": true})
	case t == ":.+" && x.pane == "":
		// From the active window's focused pane, as the resolver would
		// count; a Ctx pane (a prompt's, a mouse binding's) is resolved.
		x.goView("session.focus_next_pane", map[string]any{"session_id": x.c.session, "wrap": true})
	default:
		block, err := x.Pane(a)
		if errors.Is(err, errNoMouseTarget) {
			return errors.New("select-pane: " + err.Error())
		}
		if err != nil || block == "" {
			return err
		}
		// Already focused, unless a focus call for another block is in
		// flight: the view doesn't show it yet.
		f := x.c.focusing
		other := f.block != "" && f.gen == x.c.gen && f.block != block
		if win := x.c.activeWindow(); win != nil && win.FocusedBlockID == block && !other {
			return nil
		}
		x.focusBlock(block)
	}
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
// its then, told however the call ends, clears the state.
func (x *Ctx) focusBlock(block string) {
	c := x.c
	if f := c.focusing; f.block == block && f.gen == c.gen {
		return
	}
	seq := c.focusing.seq + 1
	payload := map[string]any{"session_id": c.session, "block_id": block}
	sess := c.sessionState
	tracked := x.goViewThen("session.focus_block", payload, func(json.RawMessage, error) {
		if c.sessionState == sess && c.focusing.seq == seq {
			c.focusing.block = ""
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

// cmdResizePane only zooms so far; without -Z it does nothing. It
// toggles the zoom of the block's layer, the layout's or the floating
// layers', in the block's window. For the window's focused block it names
// the window, which leaves the focus and the active window alone, and
// lets the server toggle, so presses quicker than the view still toggle
// each time. Any other block the server focuses first, switching to its
// window; that focus can end a zoom, so the zoom wanted is sent as the
// view shows it: off if the block's layer is zoomed, as tmux unzooms a
// zoomed window whichever pane -t names.
func cmdResizePane(x *Ctx, a *command.Args) error {
	if !a.Has('Z') {
		return nil
	}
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
	x.goView("session.zoom_block", map[string]any{"session_id": x.c.session, "block_id": block, "zoom": !zoomed})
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
	if !a.Has('X') {
		return errors.New("send-keys: only -X and -M are supported")
	}
	n := 1
	if s, ok := a.Get('N'); ok {
		var err error
		n, err = strconv.Atoi(s)
		// tmux's wording (args_strtonum).
		switch {
		case errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(s, "-"):
			return errors.New("send-keys: repeat count too large")
		case errors.Is(err, strconv.ErrRange) || err == nil && n < 1:
			return errors.New("send-keys: repeat count too small")
		case err != nil:
			return errors.New("send-keys: repeat count invalid")
		}
	}
	if len(a.Positional) == 0 {
		return errors.New("send-keys: no command given")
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
