package client

import (
	"errors"
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
)

func init() {
	commands.Register(command.Spec{Name: "split-window", Alias: "splitw", Flags: "hv", Usage: "[-hv]", ViewChanging: true}, cmdSplitWindow)
	commands.Register(command.Spec{Name: "select-pane", Alias: "selectp", Flags: "DLRUt:", Usage: "[-DLRU] [-t target-pane]", ViewChanging: true}, cmdSelectPane)
	commands.Register(command.Spec{Name: "resize-pane", Alias: "resizep", Flags: "Z", Usage: "[-Z]", ViewChanging: true}, cmdResizePane)
	commands.Register(command.Spec{Name: "kill-pane", Alias: "killp", ViewChanging: true}, cmdKillPane)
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

// cmdSplitWindow splits the focused pane. As in tmux, -h puts the new pane
// to the right (Rex's "horizontal") and the default is below.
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
// -t :.+, a relative move Rex does itself, or else focuses a pane: -t's,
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
	case t == ":.+":
		x.goView("session.focus_next_pane", map[string]any{"session_id": x.c.session, "wrap": true})
	default:
		block, err := x.Pane(a)
		if errors.Is(err, errNoMouseTarget) {
			return errors.New("select-pane: " + err.Error())
		}
		if err != nil || block == "" {
			return err
		}
		if win := x.c.activeWindow(); win != nil && win.FocusedBlockID == block {
			return nil
		}
		x.goView("session.focus_block", map[string]any{"session_id": x.c.session, "block_id": block})
	}
	return nil
}

// cmdResizePane only zooms so far; without -Z it does nothing.
func cmdResizePane(x *Ctx, a *command.Args) error {
	if !a.Has('Z') {
		return nil
	}
	block, err := x.Pane(a)
	win := x.c.windowOf(block) // the zoom of the window the block is in
	if err != nil || block == "" || win == nil {
		return err
	}
	x.goView("session.zoom_block", map[string]any{"session_id": x.c.session, "block_id": block, "zoom": win.TiledZoomedBlockID == ""})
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
