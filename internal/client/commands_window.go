package client

import (
	"errors"
	"strconv"

	"github.com/RESPRiT/trex/internal/command"
)

func init() {
	commands.Register(command.Spec{Name: "new-window", Alias: "neww", Flags: "c:", MaxArgs: -1, Usage: "[-c start-directory]",
		ViewChanging: true, Check: checkNoShellCommand("new-window")}, cmdNewWindow)
	commands.Register(command.Spec{Name: "next-window", Alias: "next", ViewChanging: true}, cmdNextWindow)
	commands.Register(command.Spec{Name: "previous-window", Alias: "prev", ViewChanging: true}, cmdPreviousWindow)
	commands.Register(command.Spec{Name: "select-window", Alias: "selectw", Flags: "t:", Usage: "[-t target-window]", ViewChanging: true}, cmdSelectWindow)
	commands.Register(command.Spec{Name: "rename-window", Alias: "renamew", Flags: "t:", MinArgs: 1, MaxArgs: 1,
		Usage: "[-t target-window] new-name", ViewChanging: true}, cmdRenameWindow)

	bindDefault("prefix", "c", "new-window", "Create a new window")
	bindDefault("prefix", "n", "next-window", "Select the next window")
	bindDefault("prefix", "p", "previous-window", "Select the previous window")
	for i := range 10 {
		n := strconv.Itoa(i)
		bindDefault("prefix", n, "select-window -t :="+n, "Select window "+n)
	}
	bindDefault("prefix", ",", `command-prompt -I "#W" "rename-window -- '%%'"`, "Rename current window")
	bindDefault("root", "MouseDown1Status", "select-window -t =", "Select the window clicked")
	bindDefault("root", "WheelUpStatus", "previous-window", "Select the previous window")
	bindDefault("root", "WheelDownStatus", "next-window", "Select the next window")
	// Not tmux's: a cut window list re-centres on each notch, which can
	// leave a space or a cut mark under the pointer; there the wheel
	// still steps, where tmux's stops.
	bindDefault("root", "WheelUpStatusDefault", "previous-window", "Select the previous window (elsewhere on the list)")
	bindDefault("root", "WheelDownStatusDefault", "next-window", "Select the next window (elsewhere on the list)")
}

// cmdNewWindow makes a window. -c is accepted, so tmux configurations'
// bindings work, and ignored.
func cmdNewWindow(x *Ctx, a *command.Args) error {
	ignoreStartDir("new-window", a)
	x.goView("session.new_window", map[string]any{"session_id": x.c.session, "layout": shellLayout()})
	return nil
}

// cmdNextWindow and cmdPreviousWindow wrap around, as tmux does (the
// server doesn't unless asked).
func cmdNextWindow(x *Ctx, _ *command.Args) error {
	x.goView("session.focus_next_window", map[string]any{"session_id": x.c.session, "wrap": true})
	return nil
}

func cmdPreviousWindow(x *Ctx, _ *command.Args) error {
	x.goView("session.focus_previous_window", map[string]any{"session_id": x.c.session, "wrap": true})
	return nil
}

func cmdSelectWindow(x *Ctx, a *command.Args) error {
	if !a.Has('t') {
		return nil // the current window is already selected
	}
	w, err := x.Window(a)
	if errors.Is(err, errNoMouseTarget) {
		return errors.New("select-window: " + err.Error())
	}
	if err != nil {
		return err
	}
	x.goView("session.focus_window", map[string]any{"session_id": x.c.session, "window_id": w.WindowID})
	return nil
}

// cmdRenameWindow sets the label of the window -t names (the current
// one without it) with session.set_window_label. A window with a label
// of its own gets no automatic name (windowLabel), as tmux's
// rename-window turns automatic-rename off, even for the name the
// window already shows. The server trims spaces from both ends, and an
// empty name gives the window back the default label Rex made for it,
// which turns its automatic name back on (tmux would name it ""). A
// name past 128 characters or holding a control character is refused
// (labelRefusalText). With no window it does nothing.
func cmdRenameWindow(x *Ctx, a *command.Args) error {
	w, err := x.Window(a)
	if err != nil || w == nil {
		return err
	}
	x.goView("session.set_window_label", map[string]any{"session_id": x.c.session, "window_id": w.WindowID, "label": a.Positional[0]})
	return nil
}
