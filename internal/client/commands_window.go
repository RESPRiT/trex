package client

import (
	"errors"
	"strconv"

	"github.com/RESPRiT/trex/internal/command"
)

func init() {
	commands.Register(command.Spec{Name: "new-window", Alias: "neww", ViewChanging: true}, cmdNewWindow)
	commands.Register(command.Spec{Name: "next-window", Alias: "next", ViewChanging: true}, cmdNextWindow)
	commands.Register(command.Spec{Name: "previous-window", Alias: "prev", ViewChanging: true}, cmdPreviousWindow)
	commands.Register(command.Spec{Name: "select-window", Alias: "selectw", Flags: "t:", Usage: "[-t target-window]", ViewChanging: true}, cmdSelectWindow)

	bindDefault("prefix", "c", "new-window", "Create a new window")
	bindDefault("prefix", "n", "next-window", "Select the next window")
	bindDefault("prefix", "p", "previous-window", "Select the previous window")
	for i := range 10 {
		n := strconv.Itoa(i)
		bindDefault("prefix", n, "select-window -t :="+n, "Select window "+n)
	}
	bindDefault("root", "MouseDown1Status", "select-window -t =", "Select the window clicked")
	bindDefault("root", "WheelUpStatus", "previous-window", "Select the previous window")
	bindDefault("root", "WheelDownStatus", "next-window", "Select the next window")
	// Not tmux's: a cut window list re-centres on each notch, which can
	// leave a space or a cut mark under the pointer; there the wheel
	// still steps, where tmux's stops.
	bindDefault("root", "WheelUpStatusDefault", "previous-window", "Select the previous window (elsewhere on the list)")
	bindDefault("root", "WheelDownStatusDefault", "next-window", "Select the next window (elsewhere on the list)")
}

func cmdNewWindow(x *Ctx, _ *command.Args) error {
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
