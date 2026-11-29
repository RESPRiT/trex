package command

import (
	"fmt"
	"strings"
)

// Spec describes a command, like tmux's cmd_entry.
type Spec struct {
	Name  string // "split-window"
	Alias string // "splitw", or empty
	// Flags is a getopt-style template: each letter is a flag, and a
	// letter followed by ':' takes a value ("hvt:"), one followed by '?'
	// an optional one ("U?"), as tmux 3.8's move-pane -U [lines]: the
	// rest of its word, or else the next word if that is no flag (it
	// doesn't start with '-', or is a negative number).
	Flags   string
	MinArgs int
	MaxArgs int    // -1 for no limit
	Usage   string // "[-hv]", shown after the name
	// ViewChanging marks a command that may send a call changing what
	// the session's view shows (a window, a pane, focus, zoom).
	ViewChanging bool
	// TakesInput marks a command that changes where the keys typed
	// after it go: it opens a prompt or an overlay, or enters a pane
	// mode. Such a command first in a list never waits behind lists
	// waiting for the view: it takes effect before the keys typed after
	// it arrive.
	TakesInput bool
	// Config allows the command in a config file (one run at startup or
	// by source-file): any other is skipped there, at any depth (if-shell's
	// commands included). Only commands that change nothing but trex's own
	// bindings, options and messages are marked.
	Config bool
	// Reparses, if set, says which of the command's positional arguments
	// it parses again when it runs, as command lines, commands' words or
	// command-prompt templates: every command that does must say so, as
	// prompt templates follow placeholders through them (Nesting).
	Reparses func(*Args) Reparse
	// Check, if set, checks parsed arguments for what can only fail
	// whenever the command runs (a mode command that doesn't exist, a
	// template that can't parse), returning the error running it would
	// give. Resolve calls it, so a key binding or a prompt line holding
	// such a command is refused before anything runs, and Exec calls it
	// first, so the answer at run time is the same one.
	Check func(*Args) error
}

// UsageLine returns the command's name and usage, for errors and help.
func (s *Spec) UsageLine() string {
	if s.Usage == "" {
		return s.Name
	}
	return s.Name + " " + s.Usage
}

// flag reports whether ch is in the template, whether it takes a value,
// and whether that value is optional.
func (s *Spec) flag(ch rune) (ok, value, optional bool) {
	if ch == ':' || ch == '?' || ch > 0x7f {
		return false, false, false
	}
	i := strings.IndexRune(s.Flags, ch)
	if i < 0 {
		return false, false, false
	}
	next := byte(0)
	if i+1 < len(s.Flags) {
		next = s.Flags[i+1]
	}
	return true, next == ':' || next == '?', next == '?'
}

// optionalValue reports whether w can be an optional flag value: it
// isn't a flag (a negative number isn't one).
func optionalValue(w string) bool {
	return w != "" && (w[0] != '-' || len(w) > 1 && w[1] >= '0' && w[1] <= '9')
}

func (s *Spec) validate() error {
	if s.Name == "" {
		return fmt.Errorf("command has no name")
	}
	for i, ch := range s.Flags {
		alnum := ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9'
		if !alnum && !((ch == ':' || ch == '?') && i > 0 && s.Flags[i-1] != ':' && s.Flags[i-1] != '?') {
			return fmt.Errorf("%s: bad flag template %q", s.Name, s.Flags)
		}
	}
	if s.MaxArgs >= 0 && s.MaxArgs < s.MinArgs {
		return fmt.Errorf("%s: MaxArgs < MinArgs", s.Name)
	}
	return nil
}

// Args are a command's parsed arguments.
type Args struct {
	flags      map[byte][]string // a flag without a value maps to one ""
	Positional []string
}

// Has reports whether flag was given.
func (a *Args) Has(flag byte) bool {
	if a == nil {
		return false
	}
	_, ok := a.flags[flag]
	return ok
}

// Get returns flag's value; if the flag was repeated, the last one wins,
// as in tmux.
func (a *Args) Get(flag byte) (string, bool) {
	if a == nil {
		return "", false
	}
	v, ok := a.flags[flag]
	if !ok {
		return "", false
	}
	return v[len(v)-1], true
}

// Parse parses args (argv without the command name) against the spec.
// Flags come first, may be grouped (-hv, -t3), and end at "--" or the
// first word that doesn't start with '-'.
func (s *Spec) Parse(args []string) (*Args, error) {
	a := &Args{flags: map[byte][]string{}}
	i := 0
	for ; i < len(args); i++ {
		w := args[i]
		if w == "--" {
			i++
			break
		}
		if len(w) < 2 || w[0] != '-' {
			break
		}
		for j, ch := range w[1:] {
			ok, value, optional := s.flag(ch)
			if !ok {
				return nil, &FlagError{Cmd: s.Name, Flag: ch, err: s.errorf("unknown flag -%c", ch)}
			}
			if !value {
				a.flags[byte(ch)] = append(a.flags[byte(ch)], "")
				continue
			}
			v := w[2+j:]
			if v == "" && optional {
				if i+1 < len(args) && optionalValue(args[i+1]) {
					i++
					v = args[i]
				}
				a.flags[byte(ch)] = append(a.flags[byte(ch)], v)
				break
			}
			if v == "" {
				if i+1 >= len(args) {
					return nil, s.errorf("-%c expects an argument", ch)
				}
				i++
				v = args[i]
			}
			a.flags[byte(ch)] = append(a.flags[byte(ch)], v)
			break
		}
	}
	a.Positional = args[i:]
	if n := len(a.Positional); n < s.MinArgs {
		return nil, s.errorf("too few arguments (need at least %d)", s.MinArgs)
	} else if s.MaxArgs >= 0 && n > s.MaxArgs {
		return nil, s.errorf("too many arguments (need at most %d)", s.MaxArgs)
	}
	return a, nil
}

// FlagError is Parse's error for a flag the command doesn't take.
type FlagError struct {
	Cmd  string
	Flag rune
	err  error
}

func (e *FlagError) Error() string { return e.err.Error() }

// errorf returns an error in tmux's form, followed by the usage.
func (s *Spec) errorf(format string, args ...any) error {
	return fmt.Errorf("command %s: %s (usage: %s)", s.Name, fmt.Sprintf(format, args...), s.UsageLine())
}
