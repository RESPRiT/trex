package client

import (
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
)

func init() {
	commands.Register(command.Spec{Name: "detach-client", Alias: "detach"}, cmdDetachClient)
	commands.Register(command.Spec{Name: "refresh-client", Alias: "refresh"}, cmdRefreshClient)
	commands.Register(command.Spec{Name: "send-prefix"}, cmdSendPrefix)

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

// cmdSendPrefix sends the prefix key to the focused pane. Bound to the
// prefix, it resends the event as received, so the pane gets exactly what
// the terminal sent; otherwise it sends the key parsed from -prefix. Run
// by the user here (Source.isUse), it is a key forwarded to the pane, so
// it takes the panes first (use).
func cmdSendPrefix(x *Ctx, _ *command.Args) error {
	k := x.c.prefix
	if ev, ok := x.Event.(uv.KeyPressEvent); ok && keys.Name(uv.Key(ev)) == x.c.prefixName {
		k = uv.Key(ev)
	}
	if x.Src.isUse() {
		x.c.use()
	}
	x.c.sendKey(k)
	return nil
}
