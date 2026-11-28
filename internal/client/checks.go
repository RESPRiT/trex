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
var errIfShellNoF = errors.New("if-shell without -F runs a shell command: not supported in trex")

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
		return errors.New("send-keys: only -X and -M are supported")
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
	one, err := command.Split(command.ExpandTemplate(a.Positional[0], fill("trexanswerone")))
	if err != nil {
		return err
	}
	two, err := command.Split(command.ExpandTemplate(a.Positional[0], fill("trexanswertwo")))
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
