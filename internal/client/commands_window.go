package client

import (
	"errors"
	"strconv"

	"github.com/RESPRiT/trex/internal/command"
)

func init() {
	commands.Register(command.Spec{Name: "new-window", Alias: "neww"}, cmdNewWindow)
	commands.Register(command.Spec{Name: "next-window", Alias: "next"}, cmdNextWindow)
	commands.Register(command.Spec{Name: "previous-window", Alias: "prev"}, cmdPreviousWindow)
	commands.Register(command.Spec{Name: "select-window", Alias: "selectw", Flags: "t:", Usage: "[-t target-window]"}, cmdSelectWindow)

	bindDefault("prefix", "c", "new-window", "Create a new window")
	bindDefault("prefix", "n", "next-window", "Select the next window")
	bindDefault("prefix", "p", "previous-window", "Select the previous window")
	for i := range 10 {
		n := strconv.Itoa(i)
		bindDefault("prefix", n, "select-window -t "+n, "Select window "+n)
	}
}

func cmdNewWindow(x *Ctx, _ *command.Args) error {
	x.c.call.Go("session.new_window", map[string]any{"session_id": x.c.session, "layout": shellLayout()})
	return nil
}

func cmdNextWindow(x *Ctx, _ *command.Args) error {
	x.c.call.Go("session.focus_next_window", map[string]any{"session_id": x.c.session})
	return nil
}

func cmdPreviousWindow(x *Ctx, _ *command.Args) error {
	x.c.call.Go("session.focus_previous_window", map[string]any{"session_id": x.c.session})
	return nil
}

func cmdSelectWindow(x *Ctx, a *command.Args) error {
	if !a.Has('t') {
		return nil // the current window is already selected
	}
	w, err := x.Window(a)
	// tmux reports a missing window; the number keys never have.
	if nf := (*notFoundError)(nil); errors.As(err, &nf) {
		return nil
	}
	if err != nil {
		return err
	}
	x.c.call.Go("session.focus_window", map[string]any{"session_id": x.c.session, "window_id": w.WindowID})
	return nil
}
