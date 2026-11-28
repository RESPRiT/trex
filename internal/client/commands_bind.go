package client

import (
	"errors"
	"fmt"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/options"
)

func init() {
	commands.Register(command.Spec{Name: "bind-key", Alias: "bind", Flags: "nrN:T:", MinArgs: 1, MaxArgs: -1,
		Usage: "[-nr] [-T key-table] [-N note] key [command [argument ...]]"}, cmdBindKey)
	commands.Register(command.Spec{Name: "unbind-key", Alias: "unbind", Flags: "anqT:", MaxArgs: 1,
		Usage: "[-anq] [-T key-table] key"}, cmdUnbindKey)
}

// bindTable is the table bind-key and unbind-key act on: -T's, else root
// with -n, else prefix, as in tmux (-T wins over -n).
func bindTable(a *command.Args) string {
	if t, ok := a.Get('T'); ok {
		return t
	}
	if a.Has('n') {
		return "root"
	}
	return "prefix"
}

// bindKeyName is the key-table name of the key or mouse event s names:
// tmux's spellings, trex's (keys.Parse), or a code point in hex (0x41).
func bindKeyName(s string) (string, error) {
	if name, ok := keys.ParseMouse(s); ok {
		return name, nil
	}
	if name, ok := options.KeyName(s); ok && name != "None" {
		return name, nil
	}
	return "", fmt.Errorf("unknown key: %s", s)
}

// cmdBindKey is tmux's bind-key: it binds a key in a table (created if
// need be) to a command list, the words after the key (ParseWords: one
// word is a command line, else ; words separate commands), with -N's
// note for help (a binding replaced without -N has none, as in tmux) and
// -r to repeat (repeat.go).
//
// Empty lists, as tmux 3.8 takes them at its prompt and in a file
// (measured): with nothing after the key, the key's binding, if any,
// keeps its commands and takes -N's note and -r (changed in place, so it
// stays whose it was: a default, or the send-prefix -prefix bound); one
// word that holds only ; (bind x \;, bind x ';') is "syntax error" and
// changes nothing; one empty or blank word (”), or several words that
// are all ; (bind x \; \;), bind the key to nothing, which swallows it.
//
// The list must resolve entirely now, or the bind fails and the key
// keeps the binding it had, as tmux does for an unknown command: every
// command trex has, with flags it takes, and passing its Spec's Check
// (if-shell with -F and a condition trex can judge, send-keys with a
// copy-mode command, a command-prompt template that can run...), so a
// key bound to a list that could only fail isn't taken from the pane.
func cmdBindKey(x *Ctx, a *command.Args) error {
	name, err := bindKeyName(a.Positional[0])
	if err != nil {
		return err
	}
	words := a.Positional[1:]
	table := bindTable(a)
	note, hasNote := a.Get('N')
	if len(words) == 0 {
		if t := x.c.tables.Find(table); t != nil {
			if b := t.Lookup(name); b != nil && (hasNote || a.Has('r')) {
				if hasNote {
					b.Note = note
				}
				b.Repeat = b.Repeat || a.Has('r')
				x.c.bindingsChanged(table)
			}
		}
		return nil
	}
	l, err := commands.ParseWords(words)
	if err != nil {
		return err
	}
	if len(l) == 0 && len(words) == 1 && strings.Contains(words[0], ";") {
		return errors.New("syntax error")
	}
	x.c.tables.Table(table).Bind(command.Binding{Key: name, Cmds: l, Note: note, Repeat: a.Has('r')})
	x.c.bindingsChanged(table)
	return nil
}

// cmdUnbindKey is tmux's unbind-key: it removes a key's binding, or with
// -a every binding in the table. -q hides the errors for an unknown key
// or table. Unbinding a key that isn't bound is no error.
func cmdUnbindKey(x *Ctx, a *command.Args) error {
	quiet := a.Has('q')
	fail := func(err error) error {
		if quiet {
			return nil
		}
		return err
	}
	table := bindTable(a)
	if a.Has('a') {
		if len(a.Positional) > 0 {
			return errors.New("key given with -a")
		}
	} else if len(a.Positional) == 0 {
		return errors.New("missing key")
	}
	name := ""
	if !a.Has('a') {
		var err error
		if name, err = bindKeyName(a.Positional[0]); err != nil {
			return fail(err)
		}
	}
	t := x.c.tables.Find(table)
	if t == nil {
		return fail(fmt.Errorf("table %s doesn't exist", table))
	}
	if a.Has('a') {
		for _, b := range t.List() {
			t.Unbind(b.Key)
		}
	} else {
		t.Unbind(name)
	}
	x.c.bindingsChanged(table)
	return nil
}
