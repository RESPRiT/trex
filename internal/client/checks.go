package client

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/copymode"
)

// Argument checks (command.Spec.Check): what makes a command fail
// whenever it runs, found when it is resolved, so a key binding or a
// prompt line holding it is refused before anything runs, and with the
// same error running it would give (Exec checks first too).

// errIfShellNoF is the refusal of if-shell without -F, which would run a
// shell command.
var errIfShellNoF = fmt.Errorf("if-shell without -F runs a shell command: %w", command.ErrUnsupported)

// checkIfShell: -F, a condition condFormat can judge, and commands that
// resolve (and pass their own checks), in both branches.
func checkIfShell(a *command.Args) error {
	if !a.Has('F') {
		return errIfShellNoF
	}
	if len(a.Positional) == 0 {
		return nil // the spec's argument count refuses it first
	}
	if err := checkCondFormat(a.Positional[0]); err != nil {
		return fmt.Errorf("if-shell: %w", err)
	}
	for _, src := range a.Positional[1:] {
		if _, err := commands.Parse(src); errors.Is(err, errIfShellNoF) {
			return err // one wording, however deep
		} else if err != nil {
			return fmt.Errorf("if-shell: %w", err)
		}
	}
	return nil
}

// checkSendKeys: -M, or -X with a copy-mode command trex has and a repeat
// count it can read. (trex can't send keys yet.)
func checkSendKeys(a *command.Args) error {
	if a.Has('M') {
		return nil
	}
	if !a.Has('X') {
		return unsupportedf("send-keys: only -X and -M are supported")
	}
	if s, ok := a.Get('N'); ok {
		if _, err := repeatCount(s); err != nil {
			return err
		}
	}
	if len(a.Positional) == 0 {
		return errors.New("send-keys: no command given")
	}
	if cmd := a.Positional[0]; !isCopyModeCommand(cmd) {
		if command.TmuxCopyModeCommand(cmd) {
			return unsupportedf("send-keys -X %s: not supported in trex", cmd)
		}
		return fmt.Errorf("send-keys: unknown copy-mode command: %s", cmd)
	}
	return nil
}

// repeatCount reads send-keys -N's count, with tmux's wording
// (args_strtonum) for one it can't.
func repeatCount(s string) (int, error) {
	n, err := strconv.Atoi(s)
	switch {
	case errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(s, "-"):
		return 0, errors.New("send-keys: repeat count too large")
	case errors.Is(err, strconv.ErrRange) || err == nil && n < 1:
		return 0, errors.New("send-keys: repeat count too small")
	case err != nil:
		return 0, errors.New("send-keys: repeat count invalid")
	}
	return n, nil
}

// isCopyModeCommand reports whether copy mode runs cmd (copyMode.Command).
func isCopyModeCommand(cmd string) bool {
	return cmd == "refresh-now" || copymode.IsSearchCommand(cmd) || slices.Contains(copymode.Commands(), cmd)
}

// expandTemplate puts a prompt's answers into its template, each reaching
// the command that takes it as one argument, byte for byte, whatever
// quotes and blocks it is nested in, through the commands that parse
// arguments again (command.ExpandTemplateSafe, with Spec.Reparses); a
// template where that can't be held is refused.
func expandTemplate(template string, answers []string) (string, error) {
	return command.ExpandTemplateSafe(template, answers, commands.Nesting)
}

// The commands that parse arguments again (Spec.Reparses).
func reparseIfShell(a *command.Args) command.Reparse {
	r := command.Reparse{Words: -1}
	for i := 1; i < len(a.Positional) && i <= 2; i++ {
		r.Lines = append(r.Lines, i)
	}
	return r
}

func reparseBindKey(a *command.Args) command.Reparse {
	switch {
	case len(a.Positional) == 2:
		return command.Reparse{Lines: []int{1}, Words: -1}
	case len(a.Positional) > 2:
		return command.Reparse{Words: 1}
	}
	return command.Reparse{Words: -1}
}

func reparseCommandPrompt(a *command.Args) command.Reparse {
	r := command.Reparse{Words: -1}
	if len(a.Positional) > 0 {
		r.Templates = []int{0}
	}
	return r
}

// checkNoShellCommand: new-window's and split-window's shell command,
// which tmux runs in the new pane, trex refuses (Rex starts the pane).
func checkNoShellCommand(name string) func(*command.Args) error {
	return func(a *command.Args) error {
		if len(a.Positional) > 0 {
			return unsupportedf("%s: trex runs no command given to it", name)
		}
		return nil
	}
}

// checkCommandPrompt: a prompt type trex has, and a template that can
// run once answered. The template is filled twice with different neutral
// answers. It must split. A command the answer doesn't reach (its argv
// is the same under both fills) must resolve, and pass its own check; of
// a command the answer reaches, only the name is judged, and only if the
// answer isn't in it: the rest (a flag, a target, a nested template)
// depends on what is typed.
func checkCommandPrompt(a *command.Args) error {
	if t, ok := a.Get('T'); ok {
		switch t {
		case "command", "search", "target", "window-target":
		default:
			return fmt.Errorf("unknown type: %s", t)
		}
	}
	if len(a.Positional) == 0 {
		return nil
	}
	fill := func(w string) []string {
		ws := make([]string, 9)
		for i := range ws {
			ws[i] = w
		}
		return ws
	}
	split := func(w string) ([][]string, error) {
		filled, err := expandTemplate(a.Positional[0], fill(w))
		if err != nil {
			return nil, err
		}
		cmds, err := command.ParseConfig(filled, command.ConfOptions{Expand: &command.Expand{Var: lookupVar, Home: homeDir}})
		if err != nil {
			return nil, err
		}
		var argvs [][]string
		for _, cc := range cmds {
			argvs = append(argvs, cc.Argv)
		}
		return argvs, nil
	}
	one, err := split("trexanswerone")
	if err != nil {
		return err
	}
	two, err := split("trexanswertwo")
	if err != nil {
		return err
	}
	if len(one) != len(two) {
		return nil // the answer makes the commands: nothing to judge
	}
	for i, argv := range one {
		switch {
		case slices.Equal(argv, two[i]):
			if _, err := commands.Resolve(argv); err != nil {
				return err
			}
		case argv[0] == two[i][0]:
			if _, err := commands.Lookup(argv[0]); err != nil {
				return err
			}
		}
	}
	return nil
}
