package client

import (
	"fmt"

	"github.com/RESPRiT/trex/internal/command"
)

func init() {
	commands.Register(command.Spec{Name: "list-keys", Alias: "lsk", Flags: "NT:", TakesInput: true,
		Usage: "[-N] [-T key-table]"}, cmdListKeys)
	bindDefault("prefix", "?", "list-keys -N", "List key bindings")
}

// cmdListKeys opens help (help.go) on the key bindings: with -N each
// binding's note (bindings without one are left out), otherwise its
// commands; with -T only that table, or Rex's bindings for the table
// "rex". It replaces any overlay, help included. tmux's list-keys prints
// to a view mode instead, and takes a key to list.
func cmdListKeys(x *Ctx, a *command.Args) error {
	c := x.c
	table, _ := a.Get('T')
	if table != "" && table != rexTable && c.tables.Find(table) == nil {
		return fmt.Errorf("table %s doesn't exist", table)
	}
	if !c.keymap.fetched || c.keymap.failed {
		c.fetchKeymap() // the last fetch failed: try again; help shows it when it lands
	}
	c.openHelp(table, a.Has('N'))
	return nil
}
