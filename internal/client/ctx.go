package client

import (
	"errors"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

// Source is what ran a command.
type Source int

const (
	SrcKey     Source = iota // a root or prefix key binding
	SrcPrompt                // a prompt's accepted template
	SrcConfig                // the config
	SrcModeKey               // a pane mode's key table, a prompt one opened, or mouse motion or a release
)

// isUse reports whether a command from s is the user using this client
// (see use): one run from a root or prefix binding, or typed into a
// prompt here. A pane mode's keys act on the mode, not the pane.
func (s Source) isUse() bool { return s == SrcKey || s == SrcPrompt }

// template is the source of a prompt's template, for a prompt opened
// from s: typed into a prompt (SrcPrompt), unless a pane mode's key
// opened it, as copy mode's search does, which stays SrcModeKey.
func (s Source) template() Source {
	if s == SrcModeKey {
		return SrcModeKey
	}
	return SrcPrompt
}

// Ctx is what a command runs with, like tmux's cmdq item: the client, what
// ran the command, and the list it is in.
type Ctx struct {
	c     *Client
	Src   Source
	Key   string   // the canonical name of the binding's key, "" if none
	Event uv.Event // the event that ran it as received, nil if none
	// Mouse is the mouse event that ran it, nil if none: -t = names its
	// pane or window, and send-keys -M sends it on.
	Mouse *mouseEvent

	pane  string      // the block commands without -t act on, "" for the focused one (withPane)
	run   *listRun    // the list running now, nil between lists
	onErr func(error) // reports an error from a resumed list

	// untilView ends pane once a ViewChanging command has run (withPromptPane).
	untilView bool
}

// listRun is one running command list. Each runList has its own, so a
// command can run another list on the same Ctx, or a list can run while an
// earlier one on the Ctx is suspended, without mixing up their remainders.
type listRun struct {
	rest   command.List
	resume func() // set once the list's current command suspends
	// inserted are commands the current command added to run next,
	// before the rest of the list (insertAfter).
	inserted command.List
}

// newCtx returns a Ctx for src that reports errors from resumed lists in
// the status line.
func (c *Client) newCtx(src Source, opts ...ctxOption) *Ctx {
	x := &Ctx{c: c, Src: src, onErr: c.flashErr}
	for _, o := range opts {
		o(x)
	}
	return x
}

// ctxOption is an option for newCtx.
type ctxOption func(*Ctx)

// withPane makes block the pane the Ctx's commands act on when they have
// no -t, instead of the focused one, as tmux runs command-prompt's
// template against the pane the prompt was opened on. Once block has
// left the view, Pane and Window fail (errCtxPaneClosed).
func withPane(block string) ctxOption { return func(x *Ctx) { x.pane = block } }

// withPromptPane is withPane until a command that may change the view
// (Spec.ViewChanging) has run: the commands after it act as a key
// binding's do, as if the Ctx never had a pane, so split-window ;
// split-window doesn't split the prompt's pane twice and kill-pane ;
// kill-pane doesn't kill it twice.
func withPromptPane(block string) ctxOption {
	return func(x *Ctx) { x.pane, x.untilView = block, true }
}

// errCtxPaneClosed is the error once the Ctx's pane (withPane) has left
// the view: the command fails rather than act on another pane.
var errCtxPaneClosed = errors.New("the pane this was for has closed")

// Pane returns the block -t names (see Targets in target.go), or without
// -t the Ctx's pane (withPane), or the focused block ("" if none).
func (x *Ctx) Pane(a *command.Args) (string, error) { return x.PaneArg(a, 't') }

// PaneArg is Pane for another flag (-s for a source pane, say): the block
// the flag's target names, or without the flag the Ctx's pane or the
// focused block ("" if none). Pane(a) is PaneArg(a, 't').
func (x *Ctx) PaneArg(a *command.Args, flag byte) (string, error) {
	if t, ok := a.Get(flag); ok {
		if isMouseTarget(t) {
			return x.mousePane()
		}
		_, b, err := findPane(x.targetEnv(), t)
		return b, err
	}
	if x.pane != "" {
		if x.c.windowOf(x.pane) == nil {
			return "", errCtxPaneClosed
		}
		return x.pane, nil
	}
	return x.c.focused(), nil
}

// Window returns the window -t names (see Targets in target.go), or
// without -t the window of the Ctx's pane (withPane), failing once that
// pane has left the view, or else the active window (nil if none).
func (x *Ctx) Window(a *command.Args) (*rex.Window, error) { return x.WindowArg(a, 't') }

// WindowArg is Window for another flag: the window the flag's target
// names, or without it the Ctx's window. Window(a) is WindowArg(a, 't').
func (x *Ctx) WindowArg(a *command.Args, flag byte) (*rex.Window, error) {
	if t, ok := a.Get(flag); ok {
		if isMouseTarget(t) {
			return x.mouseWindow()
		}
		return findWindow(x.targetEnv(), t)
	}
	if x.pane != "" {
		w := x.c.windowOf(x.pane)
		if w == nil {
			return nil, errCtxPaneClosed
		}
		return w, nil
	}
	return x.c.activeWindow(), nil
}

// targetEnv is what the Ctx's targets resolve against: the current window
// is the Ctx's pane's, or the active window, and the current pane the
// Ctx's pane, or that window's focused one. A Ctx pane that has left the
// view leaves neither, and relative targets fail (errCtxPaneClosed).
// Nothing tracks the last window or pane yet.
func (x *Ctx) targetEnv() *targetEnv {
	e := &targetEnv{
		view:       x.c.view,
		session:    x.c.session,
		label:      x.c.windowLabel,
		lastWindow: func() *rex.Window { return nil },
		lastPane:   func(*rex.Window) string { return "" },
	}
	if x.pane != "" {
		if e.cur = x.c.windowOf(x.pane); e.cur != nil {
			e.pane = x.pane
		} else {
			e.curGone = true
		}
	} else if e.cur = x.c.activeWindow(); e.cur != nil {
		e.pane = e.cur.FocusedBlockID
	}
	return e
}

// Suspend makes the rest of the running list wait, for a command that
// needs a reply or the user first. resume runs the rest on the loop; it
// may be called from any goroutine, and only its first call counts. The
// rest is dropped if the client is quitting or the session state was
// replaced. Calling Suspend again in the same command returns the same
// resume; outside a list it returns a resume that does nothing.
func (x *Ctx) Suspend() (resume func()) {
	r := x.run
	if r == nil {
		return func() {}
	}
	if r.resume != nil {
		return r.resume
	}
	c, sess := x.c, x.c.sessionState
	done := false // loop only
	r.resume = func() {
		c.post(func() {
			if done {
				return
			}
			done = true
			if c.quit != nil || c.sessionState != sess {
				return
			}
			if err := c.runList(x, r.rest); err != nil && x.onErr != nil {
				x.onErr(err)
			}
		})
	}
	return r.resume
}

// insertAfter makes l run right after the running command, before the
// rest of its list, as tmux's cmdq_insert_after: so a command l holds
// that suspends holds up the rest too. Outside a list it does nothing.
func (x *Ctx) insertAfter(l command.List) {
	if x.run != nil {
		x.run.inserted = append(x.run.inserted, l...)
	}
}

// runList runs l in order, with the commands each one inserts
// (insertAfter) right after it. It stops at the first error, which it
// returns for the caller to report, when the client is quitting, or when
// a command suspends, keeping the rest for resume.
func (c *Client) runList(x *Ctx, l command.List) error {
	r := &listRun{}
	outer := x.run
	x.run = r
	defer func() { x.run = outer }()
	for len(l) > 0 {
		if c.quit != nil {
			return nil
		}
		cmd := l[0]
		l = l[1:]
		err := commands.Exec(x, cmd)
		if x.untilView && cmd.Spec != nil && cmd.Spec.ViewChanging {
			x.pane, x.untilView = "", false
		}
		if ins := r.inserted; len(ins) > 0 {
			r.inserted = nil
			l = append(ins[:len(ins):len(ins)], l...)
		}
		if err != nil {
			return err
		}
		if r.resume != nil {
			r.rest = l
			return nil
		}
	}
	return nil
}
