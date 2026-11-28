// This file is derived from tmux 3.8's cmd-command-prompt.c, whose
// copyright and permission notice follow.
//
// Copyright (c) 2008 Nicholas Marriott <nicholas.marriott@gmail.com>
//
// Permission to use, copy, modify, and distribute this software for any
// purpose with or without fee is hereby granted, provided that the above
// copyright notice and this permission notice appear in all copies.
//
// THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
// WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
// MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
// ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
// WHATSOEVER RESULTING FROM LOSS OF MIND, USE, DATA OR PROFITS, WHETHER
// IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING
// OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.

package client

import (
	"fmt"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
)

func init() {
	commands.Register(command.Spec{Name: "command-prompt", Flags: "1NPI:T:p:", MaxArgs: 1, TakesInput: true,
		Usage: "[-1NP] [-I inputs] [-p prompts] [-T prompt-type] [template]", Check: checkCommandPrompt, Reparses: reparseCommandPrompt}, cmdCommandPrompt)
	bindDefault("prefix", ":", "command-prompt", "Prompt for a command")
}

// cmdCommandPrompt opens a prompt and runs template with the answers, as
// tmux's command-prompt: -p gives the prompts (comma-separated, one per
// answer), -I their starting inputs (likewise), -T the history type
// ("command", "search", "target" or "window-target", each its own
// history), -P draws it on the pane's last row instead of
// the status line (the status line if there is no pane), -1 takes one
// key and -N only digits. The default prompt is the template's first word
// in parentheses, or ":" without a template.
//
// The answers go into the template (see expandTemplate), which
// is then parsed and run against the pane the prompt was opened on, even
// if another pane has the focus by then, until a command that may change
// the view has run (withPromptPane); but a prompt opened while lists
// wait for the view runs its template as a binding's list, against the
// view current when its turn comes (waitView). Without a template the answer
// is the command line.
//
// Each -p and -I field, once split at commas (so a window named a,b is
// one input, as in tmux), has its short formats expanded for the
// prompt's pane when the prompt opens (expandFormats: #S, #W, #I, #P and
// ##); any other format, #{...} included, is taken literally. The
// template and the answers never are: an answer goes into the template
// as typed, quoted for where it lands, when it is accepted, so a name
// shown as the input and accepted can't add commands to it (prefix ,
// and prefix $ put -- before it, so it can't be taken for a flag
// either). The prompt opens at once even while lists wait, so its
// fields show the view as it is; a template unpinned for those lists
// then acts on the view current at its turn: prefix , opened while
// new-window ; split-window waits shows the old window's name, and
// accepted unchanged gives it to the new window. A lone new-window
// isn't a list waiting, so prefix c, prefix , and Enter typed before
// its reply rename the old window, pinned, to the name it shows (tmux
// renames the new one). TestRenamePromptWhileListWaits pins both.
//
// The rest of the command list waits for the prompt, and runs after the
// template has run, or after a cancel. When the rest may change the
// view, the template's commands, its last included, wait for the view
// theirs make, and the rest takes its turn behind them (waitView). If
// the template itself waits for the user (a nested command-prompt), the
// rest of the outer list doesn't wait for it: it runs once the template
// has been started. A prompt already open is left alone.
func cmdCommandPrompt(x *Ctx, a *command.Args) error {
	c := x.c
	if _, open := c.overlay.(*Prompt); open {
		return nil
	}
	target, err := x.Pane(a)
	if err != nil {
		return err
	}
	o := PromptOptions{Type: "command", Single: a.Has('1'), Numeric: a.Has('N') && !a.Has('1')}
	if a.Has('P') {
		o.Pane = target
	}
	if t, ok := a.Get('T'); ok {
		switch t {
		case "command", "search", "target", "window-target":
		default:
			return fmt.Errorf("unknown type: %s", t)
		}
		o.Type = t
	}
	template := "%1"
	if len(a.Positional) > 0 {
		template = a.Positional[0]
	}
	switch p, ok := a.Get('p'); {
	case ok:
		for _, l := range strings.Split(p, ",") {
			o.Fields = append(o.Fields, PromptField{Label: c.expandFormats(l, target) + " "})
		}
	case len(a.Positional) > 0:
		word, _, _ := strings.Cut(template, " ")
		word, _, _ = strings.Cut(word, ",")
		o.Fields = []PromptField{{Label: "(" + word + ") "}}
	default:
		o.Fields = []PromptField{{Label: ":"}}
	}
	if in, ok := a.Get('I'); ok {
		for i, s := range strings.Split(in, ",") {
			if i < len(o.Fields) {
				o.Fields[i].Input = c.expandFormats(s, target)
			}
		}
	}
	held := x.run // the list this suspends, if any: its rest runs after the template's
	// The template's pane: the prompt's, unless the prompt opened while
	// a list ahead of its own waits (waitView) and nothing named a pane
	// for it (a mouse event, an outer prompt's pin): the template then
	// resolves its targets when its turn comes, as a binding's list does,
	// against the view the lists ahead made.
	opts := []ctxOption{withPromptPane(target)}
	if len(c.lists) > 0 && c.lists[0] != held && x.pane == "" && x.Mouse == nil {
		opts = nil
	}
	resume := x.Suspend()
	o.Done = func(c *Client, answers []string) {
		defer resume()
		filled, err := expandTemplate(template, answers)
		if err != nil {
			c.flash(err.Error())
			return
		}
		l, err := commands.Parse(filled)
		if err != nil {
			c.flash(err.Error())
			return
		}
		px := c.newCtx(x.Src.template(), opts...)
		followed := held != nil && mayChangeView(held.rest)
		if err := c.runListFollowed(px, l, followed); err != nil {
			px.onErr(err)
		}
	}
	o.Cancel = func(*Client) { resume() }
	c.OpenPrompt(o)
	return nil
}
