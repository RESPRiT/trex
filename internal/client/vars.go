package client

import (
	"fmt"
	"log"
	"os"
	"os/user"

	"github.com/RESPRiT/trex/internal/command"
)

// trex expands ~ and $VAR as tmux does wherever it parses a command line
// (command.SplitExpand): config files, the prompt, a binding's command
// string, if-shell's commands. tmux 3.8's prompt expands them too
// (measured: :set -g @a $HOME, ~/z, "${HOME}/x", a variable from the
// server's environment).
//
// The variables are trex's own: its process's environment, overlaid by
// a config file's NAME=value and %hidden NAME=value lines (setVar). They
// are never passed to panes, which Rex starts: trex can't, and %hidden
// and plain assignments are therefore the same. Loop only.
//
// The table is the process's, not a Client's: it overlays the process's
// environment, which is the process's too; trex runs one Client; and the
// expansion is set once on the package's command registry (commands),
// whose parses (a binding checked, a default binding, if-shell's
// commands) have no Client to ask.
var vars = map[string]string{}

// maxVars is how many variables may be assigned.
const maxVars = 1000

func init() {
	commands.SetExpand(&command.Expand{Var: lookupVar, Home: homeDir})
	// A command line, a binding's command string or a { } block is parsed
	// as a config file: %if judged with no pane; NAME=value is the command
	// = (AssignCommand), which assigns when it runs, never when a line is
	// only checked or bound.
	var none *Client
	commands.Register(command.Spec{Name: command.AssignCommand, MinArgs: 2, MaxArgs: 2, Config: true,
		Usage: "name value"}, func(_ *Ctx, a *command.Args) error {
		return setVar(a.Positional[0], a.Positional[1])
	})
	// Every parse expands within a budget: the running load's in a config
	// file, else parseLimit per parse (the prompt, a binding).
	commands.SetLimit(func() *int {
		if activeLoad != nil {
			return &activeLoad.exp
		}
		n := parseLimit
		return &n
	})
	commands.SetConfig(command.ConfOptions{
		Cond: func(format string) (bool, error) {
			if err := checkCondFormat(format); err != nil {
				return false, err
			}
			return none.condTrue(format, "")
		},
		Skip: func(line int, msg string) { log.Printf("command line %d: %s", line, msg) },
	})
}

// parseLimit is what one parse at the prompt or of a binding may expand.
const parseLimit = 1 << 20

// setVar sets a variable, as a config's assignment does: a name as
// NAME=value takes it, at most maxVars of them.
func setVar(name, value string) error {
	if !command.IsName(name) {
		return fmt.Errorf("not a variable name: %s", name)
	}
	if _, ok := vars[name]; !ok && len(vars) >= maxVars {
		return fmt.Errorf("more than %d variables: %s not set", maxVars, name)
	}
	vars[name] = value
	return nil
}

// lookupVar is a variable's value: as set, else from the environment.
func lookupVar(name string) (string, bool) {
	if v, ok := vars[name]; ok {
		return v, true
	}
	return os.LookupEnv(name)
}

// homeDir is ~'s directory ($HOME) or ~user's.
func homeDir(name string) (string, bool) {
	if name == "" {
		h, ok := lookupVar("HOME")
		return h, ok && h != ""
	}
	u, err := user.Lookup(name)
	if err != nil {
		return "", false
	}
	return u.HomeDir, true
}
