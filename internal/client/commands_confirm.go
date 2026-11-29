package client

import (
	"errors"
	"fmt"

	"github.com/RESPRiT/trex/internal/command"
)

func init() {
	commands.Register(command.Spec{Name: "confirm-before", Alias: "confirm", Flags: "bc:p:y", MinArgs: 1, MaxArgs: 1, TakesInput: true,
		Usage: "[-by] [-c confirm-key] [-p prompt] command", Check: checkConfirmBefore, Reparses: reparseConfirmBefore}, cmdConfirmBefore)
}

// errConfirmKey refuses a -c that isn't one printable ASCII character
// (a space included), with tmux 3.4's words.
var errConfirmKey = errors.New("invalid confirm key")

// confirmKey is confirm-before's confirm key: -c's, y without it.
func confirmKey(a *command.Args) (byte, error) {
	k, ok := a.Get('c')
	if !ok {
		return 'y', nil
	}
	if len(k) != 1 || k[0] < ' ' || k[0] > '~' {
		return 0, errConfirmKey
	}
	return k[0], nil
}

// checkConfirmBefore: a confirm key tmux takes, and a command that
// resolves (and passes its own checks), so a binding holding one that
// can't run is refused when it is bound (tmux finds out when the key is
// answered).
func checkConfirmBefore(a *command.Args) error {
	if _, err := confirmKey(a); err != nil {
		return err
	}
	if len(a.Positional) == 0 {
		return nil // the spec's argument count refuses it first
	}
	_, err := parseConfirmed(a.Positional[0])
	return err
}

// parseConfirmed parses confirm-before's command: at least one command.
func parseConfirmed(src string) (command.List, error) {
	l, err := commands.Parse(src)
	if errors.Is(err, errIfShellNoF) {
		return nil, err // one wording, however deep
	}
	if err != nil {
		return nil, fmt.Errorf("confirm-before: %w", err)
	}
	if len(l) == 0 {
		return nil, errors.New("confirm-before: no command")
	}
	return l, nil
}

// reparseConfirmBefore: the command is a command line, parsed again when
// confirmed (Spec.Reparses).
func reparseConfirmBefore(a *command.Args) command.Reparse {
	r := command.Reparse{Words: -1}
	if len(a.Positional) > 0 {
		r.Lines = []int{0}
	}
	return r
}

// cmdConfirmBefore is tmux's confirm-before: it asks on the status line
// (a single-key prompt, Single) and runs the command if the key typed
// is the confirm key, y or -c's (exactly: Y doesn't confirm, as in tmux
// 3.4), or, with -y, Enter. Any other key cancels, silently. The prompt
// is -p's, its short formats expanded for the pane as command-prompt's
// fields are (expandFormats), or "Confirm 'NAME'? (y/n)", NAME the
// first command's full name (the confirm key in place of y).
//
// The command runs as a command-prompt's template does (promptRun):
// against the pane the prompt was opened on, even if another client
// has changed the window meanwhile, until a command that may change the
// view has run (withPromptPane). The rest of the list waits for the
// answer and runs after the command, or after a cancel, as in tmux;
// with -b it runs at once, the prompt staying open. A prompt already
// open is left alone, as command-prompt leaves it.
//
// TODO: prefix c then prefix & y in one burst kills the old window,
// pinned before new-window's view arrives, where tmux kills the new one
// (repro: send-keys C-b c C-b '&' y in one call).
func cmdConfirmBefore(x *Ctx, a *command.Args) error {
	c := x.c
	if _, open := c.overlay.(*Prompt); open {
		return nil
	}
	key, err := confirmKey(a)
	if err != nil {
		return err
	}
	l, err := parseConfirmed(a.Positional[0])
	if err != nil {
		return err
	}
	target, err := x.Pane(a)
	if err != nil {
		return err
	}
	label := fmt.Sprintf("Confirm '%s'? (%c/n) ", l[0].Spec.Name, key)
	if p, ok := a.Get('p'); ok {
		label = c.expandFormats(p, target) + " "
	}
	yes := a.Has('y')
	pr := x.promptRun(target, a.Has('b'))
	c.OpenPrompt(PromptOptions{
		Fields: []PromptField{{Label: label}},
		Single: true,
		Done: func(c *Client, answers []string) {
			defer pr.resume()
			if s := answers[0]; s == string(key) || yes && s == "\r" {
				pr.run(l)
			}
		},
		Cancel: func(*Client) { pr.resume() },
	})
	return nil
}
