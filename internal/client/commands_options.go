package client

import (
	"log"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/options"
)

func init() {
	commands.Register(command.Spec{Name: "set-option", Alias: "set", Flags: "aFgopqst:uUw", MinArgs: 1, MaxArgs: 2,
		Usage: "[-aFgopqsuUw] [-t target-pane] option [value]", Check: checkSetOption, Config: true}, cmdSetOption)
	commands.Register(command.Spec{Name: "set-window-option", Alias: "setw", Flags: "aFgoqt:u", MinArgs: 1, MaxArgs: 2,
		Usage: "[-aFgoqu] [-t target-window] option [value]", Check: checkSetOption, Config: true}, cmdSetOption)
}

// cmdSetOption is set-option and set-window-option: it sets an option
// (internal/options has the rules and tmux's error messages), and applies
// a supported option's new value (optionChanged). trex keeps one value
// per option, so the scope flags and -t don't matter. A value trex
// refuses (mode-keys emacs, say), and an option that has no effect in
// trex, are logged. -F is taken only for a value without a #: trex
// doesn't expand formats.
//
// The command line's flags win over config files, at startup and on a
// reload: from a file (SrcFile), an option a flag gave (flagGiven) is
// skipped; from the prompt or a key it is set as usual.
//
// TODO: with one value per option, set -p or setw (without -g) on
// pane-border-style, pane-active-border-style, pane-border-indicators or
// pane-border-status changes every border (every floating pane's status
// line), where tmux changes only that pane's or window's.
func cmdSetOption(x *Ctx, a *command.Args) error {
	name, value, hasValue, f := setArgs(a)
	if x.Src == SrcFile {
		if d, err := options.Lookup(name); err == nil {
			if why := x.c.flagGiven(d.Name); why != "" {
				log.Printf("set-option: %q from a file: %s", d.Name, why)
				x.reportSkip(d.Name + ": " + why)
				return nil
			}
		}
	}
	r, err := x.c.opt.Set(name, value, hasValue, f)
	switch {
	case err != nil:
		return err
	case r.Ignored:
		log.Printf("set-option: %q: no such option (-q)", name)
	case r.Refused != "":
		log.Printf("set-option: %q %q not taken: %s", r.Def.Name, value, r.Refused)
		if x.Src != SrcConfig && x.Src != SrcFile {
			x.c.flash(r.Def.Name + ": " + r.Refused)
		} else {
			x.reportSkip(r.Def.Name + ": " + r.Refused)
		}
	case r.Def.Class == options.Accepted:
		log.Printf("set-option: %q has no effect in trex", r.Def.Name)
		if x.Src == SrcFile {
			x.reportSkip(r.Def.Name + ": no effect in trex")
		}
	case r.Changed && r.Def.Class == options.Supported:
		x.c.optionChanged(x, r.Def.Name)
	case r.Changed && r.Def.Class == options.User:
		x.c.dirty = true // a style's format may read it (liveStatusStyle)
	}
	return nil
}

// setArgs reads set-option's arguments.
func setArgs(a *command.Args) (name, value string, hasValue bool, f options.Flags) {
	if len(a.Positional) > 0 {
		name = a.Positional[0]
	}
	if hasValue = len(a.Positional) > 1; hasValue {
		value = a.Positional[1]
	}
	f = options.Flags{
		Append:      a.Has('a'),
		Unset:       a.Has('u') || a.Has('U'),
		OnlyIfUnset: a.Has('o'),
		Quiet:       a.Has('q'),
	}
	return
}

// checkSetOption is what set-option can be judged on with no state: -F
// only for a value without a # (trex doesn't expand formats), an option
// that exists (unless -q), and a value its type takes (options.CheckSet).
// So bind x set -g nosuchoption 1 is refused at the bind.
func checkSetOption(a *command.Args) error {
	name, value, hasValue, f := setArgs(a)
	if a.Has('F') && strings.Contains(value, "#") {
		return unsupportedf("set-option -F: trex doesn't expand formats: %s", value)
	}
	if len(a.Positional) == 0 {
		return nil // the spec's argument count refuses it first
	}
	return options.CheckSet(name, value, hasValue, f)
}

// ignoreStartDir logs that cmd's -c (a start directory, which tmux
// configurations pass) is ignored: Rex starts panes where it does.
func ignoreStartDir(cmd string, a *command.Args) {
	if dir, ok := a.Get('c'); ok {
		log.Printf("%s: -c %q ignored", cmd, dir)
	}
}
