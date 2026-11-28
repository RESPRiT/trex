package client

import (
	"fmt"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
)

type defaultBinding struct {
	table, key, cmd, note string
	repeat                bool // bind-key -r
}

// defaults are the default bindings. Each commands_*.go (and later each
// mode's file) adds its own with bindDefault in init, beside the commands
// they run.
var defaults []defaultBinding

// bindDefault adds a default binding: key in any spelling keys.Parse
// takes, cmd a command line, note a description for help.
func bindDefault(table, key, cmd, note string) {
	defaults = append(defaults, defaultBinding{table, key, cmd, note, false})
}

// bindDefaultRepeat is bindDefault for a repeatable binding (bind-key -r).
func bindDefaultRepeat(table, key, cmd, note string) {
	defaults = append(defaults, defaultBinding{table, key, cmd, note, true})
}

// bindKey binds key, in any spelling keys.Parse takes or a mouse event's
// name (keys.ParseMouse), to cmdline in the named table, keyed by the
// key's canonical name. Everything in the client binds through it.
func bindKey(ts *command.Tables, table, key, cmdline, note string) error {
	name, ok := keys.ParseMouse(key)
	if !ok {
		k, err := keys.Parse(key)
		if err != nil {
			return fmt.Errorf("bind %s: %w", key, err)
		}
		name = keys.Name(k)
	}
	l, err := commands.Parse(cmdline)
	if err != nil {
		return fmt.Errorf("bind %s: %w", key, err)
	}
	ts.Table(table).Bind(command.Binding{Key: name, Cmds: l, Note: note})
	return nil
}

// defaultTables returns the key tables with the default bindings. The root
// table holds only the mouse's: the prefix key is checked before it, as
// tmux does, rather than bound in it. prefix may be in tmux's or uv's spelling.
func defaultTables(prefix string) (*command.Tables, error) {
	ts := command.NewTables()
	ts.Table("root")
	ts.Table("prefix")
	for _, d := range defaults {
		if err := bindKey(ts, d.table, d.key, d.cmd, d.note); err != nil {
			return nil, fmt.Errorf("default binding: %w", err)
		}
		if d.repeat {
			name, _ := bindKeyName(d.key)
			ts.Table(d.table).Lookup(name).Repeat = true
		}
	}
	// Last, so the prefix pressed twice is sent through even when the
	// prefix is also a command key.
	if err := bindKey(ts, "prefix", prefix, "send-prefix", "Send the prefix key"); err != nil {
		return nil, err
	}
	return ts, nil
}
