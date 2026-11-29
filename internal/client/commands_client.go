package client

import (
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
)

func init() {
	commands.Register(command.Spec{Name: "detach-client", Alias: "detach"}, cmdDetachClient)
	commands.Register(command.Spec{Name: "refresh-client", Alias: "refresh"}, cmdRefreshClient)
	commands.Register(command.Spec{Name: "send-prefix", Flags: "2", Usage: "[-2]"}, cmdSendPrefix)

	bindDefault("prefix", "d", "detach-client", "Detach the current client")
	bindDefault("prefix", "r", "refresh-client", "Redraw the current client")
}

func cmdDetachClient(x *Ctx, _ *command.Args) error {
	x.c.quit = errDetached
	return nil
}

func cmdRefreshClient(x *Ctx, _ *command.Args) error {
	x.c.r.Invalidate()
	x.c.dirty = true
	return nil
}

// cmdSendPrefix sends the prefix key (prefix2 with -2) to the focused
// pane. Bound to that key, it resends the event as received, so the pane
// gets exactly what the terminal sent; otherwise it sends the key parsed
// from the option. With the key None it sends nothing. Run by the user
// here (Source.isUse), it is a key forwarded to the pane, so it takes the
// panes first (use). A prefix key Rex binds to a named Lua action runs
// the action, as the key does when it isn't the prefix.
func cmdSendPrefix(x *Ctx, a *command.Args) error {
	k, name := x.c.prefix, x.c.prefixName
	if a.Has('2') {
		k, name = x.c.prefix2, x.c.prefix2Name
	}
	if name == "" {
		return nil
	}
	if ev, ok := x.Event.(uv.KeyPressEvent); ok && x.c.keyIs(uv.Key(ev), name) {
		k = uv.Key(ev)
	}
	if b, ok := x.c.rexAction(k); ok {
		// TODO: this runs the action whatever x.Src, and in a command list holds the rest until it answers.
		x.runRexAction(b) // as the key would, unprefixed (handleKey)
		return nil
	}
	if x.Src.isUse() {
		x.c.use()
	}
	x.c.sendKey(k)
	return nil
}
