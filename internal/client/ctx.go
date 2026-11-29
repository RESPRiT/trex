package client

import (
	"encoding/json"
	"errors"
	"log"
	"slices"
	"time"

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
	// SrcFile is a config file's command (config.go), run at startup or
	// by source-file: only commands marked Spec.Config run, the rest are
	// skipped (runRest), and none waits its turn (mustQueue).
	SrcFile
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
	// conf is the config file running, for commands from one (SrcConfig).
	conf *confRun
}

// listRun is one running command list. Each runList has its own, so a
// command can run another list on the same Ctx, or a list can run while an
// earlier one on the Ctx is suspended, without mixing up their remainders.
type listRun struct {
	x      *Ctx
	rest   command.List
	resume func() // set once the list's current command suspends
	// inserted are commands the current command added to run next,
	// before the rest of the list (insertAfter).
	inserted command.List
	// followed is set for a list that another runs after, once it ends:
	// a prompt's template, before the rest of the list that opened the
	// prompt (runListFollowed).
	followed bool

	// The wait for the view (see waitView). more is set while something
	// runs after the current command; cmd numbers the commands,
	// so that a late answer to an earlier one counts for nothing. calls
	// counts the current command's view-changing calls unanswered, rev
	// is the highest revision their replies named, and err the first
	// failure. waiting is set once the list waits for them, in
	// Client.lists (queued); fetchSeq is the fetch the wait sent, if any.
	// dropped is set once the list was dropped: its late answers count
	// for nothing.
	dropped  bool
	more     bool
	cmd      uint64
	calls    int
	rev      uint64
	err      error
	waiting  bool
	queued   bool
	fetchSeq uint64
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
// The last window and panes are the client's (last.go).
func (x *Ctx) targetEnv() *targetEnv {
	e := &targetEnv{
		view:       x.c.view,
		session:    x.c.session,
		label:      x.c.windowLabel,
		lastWindow: x.c.lastWindow,
		lastPane:   x.c.lastPane,
		windowNums: x.c.windowNumbers(),
		paneNums:   x.c.paneNumbers(),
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
			r.resume = nil
			// Now, or its turn behind them (waitView).
			if err := c.startList(r, r.rest); err != nil && x.onErr != nil {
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
// a command suspends (Suspend, or waitView), keeping the rest for later;
// an error in the rest is reported with the Ctx's onErr, and stops it.
// The caller needn't tell whether the list suspended: anything that
// must run after it waits its turn (waitView), as a prompt's rest does
// behind its template's list (runListFollowed), or is inserted into it
// (if-shell). A new list that may change the view waits its turn behind
// lists waiting for the view (waitView), or is refused with
// errListsFull past maxLists of them.
func (c *Client) runList(x *Ctx, l command.List) error { return c.runListFollowed(x, l, false) }

// runListFollowed is runList for a list that another runs after once it
// ends, if followed: its last command waits for its view as any other
// does (waitView), so that the one after sees it. A prompt runs its
// template so, before the rest of the list that opened it.
func (c *Client) runListFollowed(x *Ctx, l command.List, followed bool) error {
	r := &listRun{x: x, followed: followed}
	if x.run != nil {
		return c.runRest(r, l)
	}
	return c.startList(r, l)
}

// startList starts l as r's remainder, a list starting or one resuming
// (Suspend): at once, or queued behind the lists waiting if it must
// wait its turn (mustQueue), or refused with errListsFull past maxLists
// of them. The commands first in l that take input (Spec.TakesInput)
// run at once all the same, on the view as it is: the keys typed next
// are for them. The rest of l then takes its turn once a prompt they
// opened ends (Suspend), or at once.
func (c *Client) startList(r *listRun, l command.List) error {
	for c.mustQueue(r.x, l) {
		if !l[0].Spec.TakesInput {
			if len(c.lists) >= maxLists {
				return errListsFull
			}
			r.rest, r.queued = l, true
			c.lists = append(c.lists, r)
			return nil
		}
		if err := c.runRest(r, l[:1]); err != nil || r.resume != nil || c.quit != nil {
			r.rest = l[1:]
			return err
		}
		l = l[1:]
	}
	return c.runRest(r, l)
}

// mustQueue reports whether l, to run on x, must wait its turn behind
// the lists waiting (waitView): some wait, no mouse event ran it, it
// isn't a config file's (which changes no view: see runRest), and it may
// change the view (mayChangeView).
func (c *Client) mustQueue(x *Ctx, l command.List) bool {
	return len(c.lists) > 0 && x.Mouse == nil && x.Src != SrcFile && mayChangeView(l)
}

// mayChangeView reports whether a command of l may change the view: its
// Spec is ViewChanging, or it runs other command lists (runsLists). A
// list that may not changes nothing the lists waiting depend on, so it
// runs at once (detach-client, copy-mode, refresh-client, send-keys),
// and input isn't held up by a slow server.
func mayChangeView(l command.List) bool {
	return slices.ContainsFunc(l, func(cmd command.Command) bool {
		return cmd.Spec.ViewChanging || runsLists[cmd.Spec.Name]
	})
}

// runsLists are the commands that run other command lists, whose
// commands may change the view though their own Spec isn't marked
// ViewChanging: the list they run is parsed only when they run.
// command-prompt isn't one: its template is a list of its own, which
// takes its turn when accepted (runListFollowed), and the prompt opens
// at once (Spec.TakesInput). confirm-before, and any later command that
// opens an overlay or enters a mode, must be marked TakesInput likewise.
// TODO(#26): a known limit: a binding that reaches a prompt or a mode
// through if-shell, such as bind [ if -F … copy-mode, takes its turn
// like any list that may change the view, so the keys typed meanwhile
// go to the pane. With user bindings, decide whether if-shell should
// look at its branches' first commands.
var runsLists = map[string]bool{
	"if-shell": true,
}

// runRest runs l as r's remainder: the loop of runList.
func (c *Client) runRest(r *listRun, l command.List) error {
	x := r.x
	outer := x.run
	x.run = r
	defer func() { x.run = outer }()
	r.waiting = false
	for len(l) > 0 {
		if c.quit != nil {
			return nil
		}
		cmd := l[0]
		l = l[1:]
		if x.Src == SrcFile && x.conf != nil {
			// Every command a load runs counts, at any depth.
			if err := x.conf.r.load.count(); err != nil {
				return err
			}
		}
		if x.Src == SrcFile && cmd.Spec != nil && !cmd.Spec.Config {
			// A config file runs only the commands marked for it
			// (Spec.Config): any other is skipped, and the list goes on
			// (if-shell's commands included).
			x.reportSkip(cmd.Spec.Name + ": not run from a config file")
			if ins := r.inserted; len(ins) > 0 {
				r.inserted = nil
				l = append(ins[:len(ins):len(ins)], l...)
			}
			continue
		}
		// Something runs after it: the rest, or lists waiting their turn
		// behind this one (waitView).
		r.more = len(l) > 0 || r.followed || r.queued && len(c.lists) > 1
		r.cmd, r.calls, r.rev, r.err, r.fetchSeq = r.cmd+1, 0, 0, nil, 0
		err := commands.Exec(x, cmd)
		if cmd.Spec != nil && cmd.Spec.ViewChanging {
			c.viewCommandRan() // display-panes closes
		}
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
		if cmd.Spec.ViewChanging && r.calls > 0 && r.more {
			r.rest = l
			c.waitView(r)
			return nil
		}
	}
	return nil
}

// maxLists is the most lists that may wait for the view or their turn
// (Client.lists): a key held down on a binding can't queue lists
// without limit.
const maxLists = 8

// errListsFull refuses a list past maxLists: running it at once could
// act on a view the lists before it are about to change.
var errListsFull = errors.New("command not run (too many waiting for the server)")

// listWait is how long the list at the head of Client.lists may wait
// for its command's calls and their view (waitView), the same order as
// a request's timeout: the server holds an ordered call behind earlier
// ones, for minutes if one waits on a prompt, and command input must
// not be held up meanwhile. A variable so tests can name it.
var listWait = 10 * time.Second

// waitView makes the rest of r's list wait for the view its current
// command's calls make, so that each command sees the result of the one
// before it, as in tmux. A ViewChanging command that sent view-changing
// calls (goViewThen, a chain of them through its then included) while
// something runs after it (the rest of its list, the rest of the list
// whose prompt ran it, or a list waiting its turn behind this one)
// suspends its list until every such call is answered and the view at
// the highest revision the replies named is installed (fetchView); then
// the rest runs, resolving its targets afresh against that view (a
// prompt's pane is no longer pinned by then: the command waited for
// ended the pin, withPromptPane). A reply that names no revision
// resumes it at once. Nothing else waits: a
// command with nothing after it, one that sent no call (a no-op, a
// deduplicated focus), and a list a mouse event ran (Ctx.Mouse),
// inserted commands and lists run inside it included, whose commands
// act on the event's pane and must stay in order with the rest of the
// gesture, which input keeps delivering; so a mouse binding such as
// select-window -t = ; split-window acts on the view as it was at the
// click.
//
// Lists wait in order (Client.lists): no list that may change the view
// (mayChangeView) starts while an earlier one is in Client.lists, unless
// a mouse event ran it; it waits its turn, and past maxLists it is
// refused (errListsFull). Any other list runs at once. A list's last
// command holds nothing started after it, as a single command holds
// nothing: prefix c then prefix % before the reply splits the old
// window, and two bindings pressed in a row don't wait for each other.
// A list that opens a prompt leaves Client.lists while the prompt is
// open, so lists queued behind it run before its rest, which takes its
// turn again when the prompt ends.
//
// A command that takes input (Spec.TakesInput: command-prompt,
// list-keys' help, copy-mode) runs at once when first in its list, lists
// waiting or not, on the view as it is. The prompt and help take the
// whole client, so the keys typed next go to them, never to a pane. Copy
// mode belongs to one pane: prefix [ enters it on the pane focused now,
// though a new-window still waits, and holds the keys only while that
// pane stays focused; once a waiting list's view moves the focus, typed
// keys go to the new pane (tmux, synchronous, would enter copy mode
// there), as they do to the pane if copy mode can't be entered. The
// commands after it take their turn as any list's would (startList):
// only the leading commands that take input run early, and no command
// that may change the view overtakes a waiting list. One later in a list
// runs in its place, by design: in new-window ; command-prompt the
// prompt is for after the window. What a prompt starts takes its turn
// like any list, behind the lists waiting then, refused past maxLists
// and dropped with them: the accepted template if it may change the
// view, and the rest of the list after the prompt. A template whose
// prompt opened while a list ahead of the prompt's own waited resolves
// its targets when its turn comes, unpinned, since the prompt's pane is
// from a view those lists are replacing (cmdCommandPrompt). The other
// way round, keys a list sends (send-prefix, send-keys) after a command
// that changes the view wait their turn in it, by design: only keys the
// user types are never held.
//
// The list at the head of Client.lists waits at most listWait for each
// command; a waiting list's rest is dropped, never run:
//
//   - if a call is refused (the refusal shows as usual) or made with no
//     connection; the lists behind it then run, each resolving its own
//     targets;
//   - with every list waiting, if a call is lost with the connection,
//     or the connection or the session state is replaced, or the client
//     quits; reattach says a command may not have run, as for any lost
//     call;
//   - with every list waiting, with one message (msgNoAnswer), if the
//     head's wait passes listWait, or its view doesn't come: the fetch
//     the wait sends once the replies are in fails and its retries give
//     up, or answers older than they said. A late answer then counts
//     for nothing.
//
// Suspension changes nothing that is claimed (see use): the rest runs
// before the view that resumes it is claimed, so a list, like a chain,
// claims at its last reply.
func (c *Client) waitView(r *listRun) {
	r.waiting = true
	if !r.queued {
		r.queued = true
		c.lists = append(c.lists, r)
	}
	c.armListWait()
}

// holdFor returns the list x's call holds, for goViewThen: the running
// list, or while a then of one of its command's calls runs, that list
// (Client.holding), if something runs after its current command and no
// mouse event ran it (waitView), else nil. It counts the call.
func (x *Ctx) holdFor() *listRun {
	r := x.run
	if h := x.c.holding; r == nil && h.r != nil && h.r.x == x && h.r.cmd == h.cmd && !h.r.dropped {
		r = h.r
	}
	if r == nil || x.Mouse != nil || !r.more {
		return nil
	}
	r.calls++
	return r
}

// viewOutcome takes how a call that holds r's command cmd ended.
func (c *Client) viewOutcome(r *listRun, cmd uint64, result json.RawMessage, err error) {
	if r.cmd != cmd || r.dropped {
		return
	}
	r.calls--
	if err != nil {
		if r.err == nil {
			r.err = err
		}
	} else {
		var v struct {
			Revision uint64 `json:"revision"`
		}
		if json.Unmarshal(result, &v) == nil {
			r.rev = max(r.rev, v.Revision)
		}
	}
	if r.waiting && r.calls == 0 {
		c.settleLists()
	}
}

// settleLists runs the lists waiting in order (waitView) as far as it
// can: each whose calls are answered and whose view is in, and each
// queued behind them that hasn't started.
func (c *Client) settleLists() {
	defer c.armListWait()
	for len(c.lists) > 0 && c.quit == nil {
		r := c.lists[0]
		if r.waiting {
			switch {
			case r.calls > 0:
				return
			case errors.Is(r.err, rex.ErrConnLost) || errors.Is(r.err, errViewReplaced):
				c.dropLists("")
				return
			case r.err != nil:
				log.Printf("commands: %v: the rest of the list dropped", r.err)
				r.dropped = true
				c.lists = c.lists[1:]
				continue
			case c.view.Revision < r.rev && r.fetchSeq == 0:
				r.fetchSeq = c.fetchSeq + 1
				c.fetchView()
				return
			case c.view.Revision < r.rev && c.viewSeq < r.fetchSeq:
				return
			case c.view.Revision < r.rev:
				c.dropLists(msgNoAnswer)
				return
			}
		}
		sess := c.sessionState
		if err := c.runRest(r, r.rest); err != nil && r.x.onErr != nil {
			r.x.onErr(err)
		}
		if c.sessionState != sess || r.waiting {
			return
		}
		c.lists = slices.DeleteFunc(c.lists, func(o *listRun) bool { return o == r })
		r.queued = false
	}
}

// armListWait keeps the deadline (listWait) on the head of Client.lists
// while it waits: one timer, armed afresh whenever the head, or the
// command it waits for, changes, and stopped when nothing waits.
func (c *Client) armListWait() {
	var head *listRun
	if len(c.lists) > 0 && c.lists[0].waiting {
		head = c.lists[0]
	}
	if w := &c.listTimer; head != nil && w.t != nil && w.r == head && w.cmd == head.cmd {
		return
	}
	c.listTimer.t.Stop()
	c.listTimer = listTimer{}
	if head == nil {
		return
	}
	cmd, sess := head.cmd, c.sessionState
	c.listTimer = listTimer{r: head, cmd: cmd}
	c.listTimer.t = c.after(listWait, func() {
		if c.sessionState != sess {
			return
		}
		c.listTimer = listTimer{}
		if len(c.lists) > 0 && c.lists[0] == head && head.waiting && head.cmd == cmd {
			log.Printf("commands: no answer within %v", listWait)
			c.dropLists(msgNoAnswer)
		}
	})
}

// listTimer is the deadline armListWait keeps: the timer, for the
// list r waiting on its command cmd.
type listTimer struct {
	t   *timer
	r   *listRun
	cmd uint64
}

// viewGivenUp is fetchView giving up on fetch seq: the lists are
// dropped if the head waits on the view, its replies in, and seq is its
// own fetch or a later one (waitView). One still waiting on its calls,
// or whose own fetch is still out (an older fetch gave up), is left to
// its deadline, or to its own fetch giving up.
func (c *Client) viewGivenUp(seq uint64) {
	if len(c.lists) == 0 {
		return
	}
	if h := c.lists[0]; h.waiting && h.calls == 0 && h.err == nil && c.view.Revision < h.rev && h.fetchSeq != 0 && seq >= h.fetchSeq {
		c.dropLists(msgNoAnswer)
	}
}

// msgNoAnswer is why waiting lists were dropped when the server didn't
// answer in time, or its view didn't come (waitView).
const msgNoAnswer = "commands not run (the server didn't answer)"

// dropLists drops every list waiting (waitView), saying msg if not "",
// and stops the deadline.
func (c *Client) dropLists(msg string) {
	if len(c.lists) == 0 {
		return
	}
	log.Printf("commands: %d lists waiting dropped", len(c.lists))
	for _, r := range c.lists {
		r.dropped = true
	}
	c.lists = nil
	c.armListWait()
	if msg != "" {
		c.flash(msg)
	}
}
