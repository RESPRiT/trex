package command

import (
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
		return nil, fmt.Errorf("not supported in trex: %s", full)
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
		return nil, fmt.Errorf("not supported in trex: %s", found[0])
	}
	slices.Sort(found)
	return nil, fmt.Errorf("ambiguous command: %s, could be: %s", name, strings.Join(found, ", "))
}

// ParseWords makes a command list of words already split, as bind-key
// takes the words after its key: a single word is a command line, parsed
// (Parse), so a quoted list or a {} block's text works; otherwise a word
// that is exactly ";" separates commands, as tmux's bind-key takes \;.
// No words make an empty list.
func (r *Registry[C]) ParseWords(words []string) (List, error) {
	if len(words) == 1 {
		return r.Parse(words[0])
	}
	var l List
	start := 0
	for i := 0; i <= len(words); i++ {
		if i < len(words) && words[i] != ";" {
			continue
		}
		if i > start {
			c, err := r.Resolve(words[start:i])
			if err != nil {
				return nil, err
			}
			l = append(l, c)
		}
		start = i + 1
	}
	return l, nil
}
