package client

import (
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/keys"
)

// forKitty adjusts a key bound for block to what its program asked for.
// Rex encodes keys for each pane as its program asked: the kitty keyboard
// protocol or the legacy encoding. In the legacy one it writes nothing
// for ctrl+i, ctrl+m and ctrl+[, which a terminal speaking the kitty
// protocol to trex sends distinctly; a legacy terminal sends Tab, Enter
// and Escape for them, so trex does that for a program that hasn't asked
// for the kitty protocol. Whether it has is read from trex's own mirror
// of the pane, which sees the same output Rex does; without a mirror yet,
// the program is taken to be legacy, as most are.
//
// A program that asked for the kitty protocol gets the physical key the
// terminal reported as the base-layout key, if it did (keys.WithBase).
//
// A key Rex binds alone to a Lua function (k's name is the binding's,
// in the kitty protocol's form) goes as it is, so the binding sees it.
func (c *Client) forKitty(block string, k uv.Key, ev keys.Event) keys.Event {
	if c.rexForwards(keys.Name(k)) {
		return ev
	}
	if p := c.pane(block); p != nil {
		if flags, err := p.Term.KittyKeyboardFlags(); err == nil && flags != 0 {
			return keys.WithBase(ev, k)
		}
	}
	return keys.LegacyControl(k, ev)
}
