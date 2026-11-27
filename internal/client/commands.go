package client

import (
	"github.com/RESPRiT/trex/internal/command"
)

// commands holds every trex command. Each commands_*.go file registers its
// own in init, so new commands don't touch existing files.
var commands = command.NewRegistry[*Ctx]()

// binding returns key's binding in the named table, or nil.
func (c *Client) binding(table, key string) *command.Binding {
	t := c.tables.Find(table)
	if t == nil {
		return nil
	}
	return t.Lookup(key)
}

// focused returns the active window's focused block, or "".
func (c *Client) focused() string {
	if win := c.activeWindow(); win != nil {
		return win.FocusedBlockID
	}
	return ""
}

func shellLayout() map[string]any {
	return map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell"}}
}
