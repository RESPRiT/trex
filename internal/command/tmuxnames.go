package command

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// tmuxNames maps each of tmux's command names and aliases to the
// command's name.
var tmuxNames = func() map[string]string {
	m := map[string]string{}
	for _, c := range tmuxCommands {
		m[c[0]] = c[0]
		if c[1] != "" {
			m[c[1]] = c[0]
		}
	}
	return m
}()

// TmuxHasFlag reports whether tmux's command cmd takes the flag, as its
// usage line from list-commands shows (-x or [-abc]).
func TmuxHasFlag(cmd string, flag rune) bool {
	full, ok := tmuxNames[cmd]
	if !ok {
		return false
	}
	for _, c := range tmuxCommands {
		if c[0] != full {
			continue
		}
		for _, tok := range strings.FieldsFunc(c[2], func(r rune) bool { return r == ' ' || r == '[' || r == ']' || r == '|' }) {
			if len(tok) > 1 && tok[0] == '-' && tok[1] != '-' && strings.ContainsRune(tok[1:], flag) {
				return true
			}
		}
	}
	return false
}

// TmuxCopyModeCommand reports whether tmux's manual lists name as a
// copy-mode command (send-keys -X).
func TmuxCopyModeCommand(name string) bool { return tmuxCopyModeCommands[name] }

// ErrUnsupported is what a command tmux has and trex doesn't fails with
// ("not supported in trex: NAME"), and what other refusals of things
// only trex can't do match (errors.Is): a config counts them as skipped,
// not as errors.
var ErrUnsupported = errors.New("not supported in trex")

// IsTmuxCommand reports whether name is one of tmux's command names or
// aliases, and returns the command's name.
func IsTmuxCommand(name string) (string, bool) {
	full, ok := tmuxNames[name]
	return full, ok
}

// UseTmuxNames makes Lookup judge names against tmux's commands as well
// as the registry's, so a tmux command trex lacks is never taken for
// another: its name or alias is "not supported in trex: NAME" (tmux's
// alias new is new-session, not trex's new-window), and a prefix is
// unique, or ambiguous, among tmux's names and the registry's together.
// The registry's own names and aliases still come first, and a command
// tmux doesn't have still resolves.
func (r *Registry[C]) UseTmuxNames() { r.tmux = true }

// lookupTmux is lookup once a name is neither a registered name nor an
// alias.
func (r *Registry[C]) lookupTmux(name string) (*entry[C], error) {
	if full, ok := tmuxNames[name]; ok {
		if e := r.byName[full]; e != nil {
			return e, nil
		}
		return nil, fmt.Errorf("%w: %s", ErrUnsupported, full)
	}
	var found []string
	if name != "" {
		for _, c := range tmuxCommands {
			if strings.HasPrefix(c[0], name) {
				found = append(found, c[0])
			}
		}
		for n := range r.byName {
			if _, tmux := tmuxNames[n]; !tmux && strings.HasPrefix(n, name) {
				found = append(found, n)
			}
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("unknown command: %s", name)
	case 1:
		if e := r.byName[found[0]]; e != nil {
			return e, nil
		}
		return nil, fmt.Errorf("%w: %s", ErrUnsupported, found[0])
	}
	slices.Sort(found)
	return nil, fmt.Errorf("ambiguous command: %s, could be: %s", name, strings.Join(found, ", "))
}

// ParseWords makes a command list of words already split, as tmux 3.8's
// bind-key takes the words after its key (measured, in a file and at its
// prompt alike):
//
//   - A single word is a command line, parsed (Parse), so a quoted list or
//     a { } block's text works; one whose first non-blank byte is ; is a
//     syntax error (bind x '; display a', bind x ';'), and one that is
//     empty, only blanks or a comment ('# a ; b') makes an empty list.
//   - Otherwise a word that is exactly ";" separates commands, and so does
//     one ; at the end of a word, which it leaves (display a\; display b,
//     display "a;"; a\;\; leaves a;).
//
// No words make an empty list.
func (r *Registry[C]) ParseWords(words []string) (List, error) {
	if len(words) == 1 {
		if strings.HasPrefix(strings.TrimLeft(words[0], " \t\r\n"), ";") {
			return nil, errors.New("syntax error")
		}
		return r.Parse(words[0])
	}
	var (
		l    List
		argv []string
	)
	end := func() error {
		if len(argv) > 0 {
			c, err := r.Resolve(argv)
			if err != nil {
				return err
			}
			l = append(l, c)
			argv = nil
		}
		return nil
	}
	for _, w := range words {
		switch {
		case w == ";":
			if err := end(); err != nil {
				return nil, err
			}
		case strings.HasSuffix(w, ";"):
			argv = append(argv, w[:len(w)-1])
			if err := end(); err != nil {
				return nil, err
			}
		default:
			argv = append(argv, w)
		}
	}
	if err := end(); err != nil {
		return nil, err
	}
	return l, nil
}
