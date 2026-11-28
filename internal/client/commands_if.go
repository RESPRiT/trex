package client

import (
	"errors"
	"fmt"

	"github.com/RESPRiT/trex/internal/command"
)

func init() {
	commands.Register(command.Spec{Name: "if-shell", Alias: "if", Flags: "Ft:", MinArgs: 2, MaxArgs: 3,
		Usage: "-F [-t target-pane] condition command [command]"}, cmdIfShell)
}

// cmdIfShell is tmux's if-shell -F: the first command if condition, a
// format (condFormat), is true for the pane (-t's, or without it the
// pane the binding ran on, else the focused one), else the second, if
// any. The command is parsed when it runs and runs next, before the rest
// of the list (insertAfter), so one that suspends holds up the rest.
// Without -F, if-shell would run a shell command, which trex doesn't.
func cmdIfShell(x *Ctx, a *command.Args) error {
	if !a.Has('F') {
		return errors.New("if-shell: only -F is supported")
	}
	block, err := x.Pane(a)
	if err != nil {
		return fmt.Errorf("if-shell: %w", err)
	}
	if x.Mouse != nil {
		// A mouse event's condition is judged against the newest mirror
		// trex has, as a press is (applyQueuedOutput).
		x.c.applyQueuedOutput()
	}
	ok, err := x.c.condTrue(a.Positional[0], block)
	if err != nil {
		return fmt.Errorf("if-shell: %w", err)
	}
	src := ""
	switch {
	case ok:
		src = a.Positional[1]
	case len(a.Positional) > 2:
		src = a.Positional[2]
	}
	if src == "" {
		return nil
	}
	l, err := commands.Parse(src)
	if err != nil {
		return fmt.Errorf("if-shell: %w", err)
	}
	x.insertAfter(l)
	return nil
}
