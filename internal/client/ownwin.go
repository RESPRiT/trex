package client

import (
	"encoding/json"
	"errors"
	"log"
	"slices"

	"github.com/RESPRiT/trex/internal/rex"
)

// trex keeps its own current window, as Rex.app keeps a tab per client:
// another client's window change doesn't move it, and it becomes the
// session's active window when the user types or clicks in it. Unlike
// tmux, two trex clients on one session are then independent.
//
// The window is sessionState.win, local state that only trex changes:
//
//   - at the first view of a session (attach, a switch to it), it is the
//     session's active window;
//   - trex's own commands set it: select-window, next-, previous- and
//     last-window and a click on the status line set it at once, with no
//     call (selectWindow); a call that the server answers by making a
//     window active sets it to that window when the call is sent, worked
//     out from the call's own arguments (follow): a focus on a pane of
//     another window, a split or zoom there, a pane joined there with
//     its focus, a floating pane made there with focus; new-window sets
//     it to the window ID its result names, once a view holds it
//     (newWin); a Rex Lua action, whose effect trex can't work out, to
//     the window the session shows in the view fetched after its answer,
//     if that moved (actionFollow);
//   - when a view no longer has it (closed by anyone), it becomes the
//     window tmux would make current (settleWin, measured on tmux 3.4):
//     the last window, else the one before it in the window order, or the
//     last one if it was first.
//
// Everything that meant "the active window" means this one: the layout
// drawn, the status line's current mark and flags, targets, display-panes,
// copy mode, the bells cleared, the title. A view's active_window_id
// changes only sessWin, trex's idea of the session's active window.
//
// The server has one active window per session, and it applies some
// calls to it or to its focused block (keys, Lua actions, pane focus
// moves by direction or order, swap_blocks' focus rule). Before such a
// call trex asserts its window (assertWin): if the session's active
// window isn't trex's, a session.focus_window for it goes first, on the
// same connection, which runs the two in order. Typed and pasted input
// and mouse presses assert too, so the session follows the client the
// user types or clicks in. A window change inside trex doesn't assert
// by itself: as in Rex.app, the session moves only once the user acts.
type ownWindow struct {
	// win is trex's current window, "" before the first view or in a
	// session with no windows.
	win string
	// sessWin is the session's active window as trex knows it: the last
	// view's, or the window trex asserted or a call of its own made
	// active since.
	sessWin string
	// newWin is the window a new-window of trex's made, until a view
	// holds it (it then becomes win) or a view at or past rev doesn't
	// (it closed at once). A window change meanwhile drops it.
	newWin struct {
		id  string
		rev uint64
	}
	// actionFollow is a Rex Lua action trex ran: from is win when it was
	// sent, seq the fetch sent after its answer (see followAction).
	actionFollow struct {
		seq  uint64
		from string
	}
}

// settleWin keeps win in step with view v, which installView has just
// made c.view, replacing old (nil for none): the first view gives the
// session's active window; a new window trex made is shown once v holds
// it; a window v doesn't have is replaced by the one tmux would make
// current.
func (c *Client) settleWin(old *rex.View) {
	v := c.view
	c.sessWin = v.ActiveWindowID
	if n := c.newWin; n.id != "" {
		switch {
		case v.Window(n.id) != nil:
			c.win = n.id
			c.newWin.id = ""
		case v.Revision >= n.rev:
			c.newWin.id = ""
		}
	}
	switch {
	case c.win == "":
		c.win = v.ActiveWindowID
	case v.Window(c.win) == nil:
		c.win = c.afterClose(old)
	}
}

// afterClose is the window to show once win has closed, as tmux picks
// the current window when it is killed (measured): the last window still
// open, else the window before win in old's order, wrapping to the last
// one, else the session's active window ("" for none).
func (c *Client) afterClose(old *rex.View) string {
	v := c.view
	for _, id := range c.track.windows {
		if v.Window(id) != nil {
			return id
		}
	}
	if old != nil {
		ws := old.Windows
		if i := windowIndex(ws, c.win); i >= 0 {
			for n := 1; n < len(ws); n++ {
				if id := ws[wrap(i, -n, len(ws))].WindowID; v.Window(id) != nil {
					return id
				}
			}
		}
	}
	return v.ActiveWindowID
}

// showWin makes id trex's window, for a command of trex's: the last
// window and pane stacks follow (trackFocus), and a new window still to
// come is forgotten (the user has moved on). The caller lays it out
// (applyView).
func (c *Client) showWin(id string) {
	c.newWin.id = ""
	c.actionFollow.seq = 0
	if id == c.win || c.view.Window(id) == nil {
		return
	}
	c.win = id
	c.trackFocus()
	c.dirty = true
}

// selectWindow shows window id, with no call: a window change is trex's
// alone until the user types or clicks in it (assertWin). Run by the user
// here (Source.isUse), it is use, as a key is, so trex takes the panes
// it now shows (see use).
func (x *Ctx) selectWindow(id string) {
	c := x.c
	if id == c.win {
		return
	}
	c.showWin(id)
	if x.Src.isUse() && c.online() {
		c.use()
		return
	}
	c.applyView()
}

// stepWindow selects the window step places after trex's in the window
// order, wrapping, as next-window and previous-window do; in a session
// with no windows it says how to make one, as the server's refusal of a
// window call does (handleAsyncErr).
func (x *Ctx) stepWindow(step int) error {
	ws := x.c.view.Windows
	if len(ws) == 0 {
		return errors.New(x.c.msgNoWindows())
	}
	if i := windowIndex(ws, x.c.win); i >= 0 {
		x.selectWindow(ws[wrap(i, step, len(ws))].WindowID)
	}
	return nil
}

// follow is for a call trex is about to send that makes the window of
// block the session's active window (a focus, a split, a zoom there):
// trex shows it now, and counts it as the session's, so no assert goes
// before the next call. The call's view claims it as any command's
// (see use). Send the call with the then follow returns (goViewThen),
// which undoes this if the call fails (followWindow).
//
// TODO: tmux 3.4 (measured) stays on the current window for a target in
// another window; trex moves to it, as before it kept its own window
// (cmdSplitWindow, selectBlock, zoomPane): repro: split-window -t :1,
// select-pane -t :2.1, resize-pane -Z -t :2.0 from window 0.
func (x *Ctx) follow(block string) func(json.RawMessage, error) {
	if w := x.c.windowOf(block); w != nil {
		return x.followWindow(w.WindowID)
	}
	return func(json.RawMessage, error) {}
}

// followWindow is follow for a window named by ID. The then it returns
// takes the call's outcome: if the call failed, the session's window is
// no longer known (the next input asserts), and if the server refused
// it, which changes nothing, trex goes back to the window it showed
// before, with its last-window stack, unless its window has changed
// since. A call the connection lost may have run: trex stays, and the
// reconnect's view settles it.
func (x *Ctx) followWindow(id string) func(json.RawMessage, error) {
	c := x.c
	sess, prev := c.sessionState, c.win
	stack, active := slices.Clone(c.track.windows), c.track.active
	moved := id != c.win
	c.showWin(id)
	if c.win == id {
		c.sessWin = id
	}
	if moved {
		c.applyView()
	}
	return func(_ json.RawMessage, err error) {
		if err == nil || c.sessionState != sess || errors.Is(err, errViewReplaced) {
			return
		}
		c.sessWin = ""
		// TODO: no test covers a followed call lost with the connection
		// (treating ErrConnLost as a refusal passes the suite): repro:
		// hold focus_block for select-pane -t :1.0, then loseThens.
		var apiErr *rex.APIError
		if !errors.As(err, &apiErr) || !moved || c.win != id || c.view.Window(prev) == nil {
			return
		}
		c.win = prev
		c.track.windows, c.track.active = stack, active
		c.trackFocus()
		c.dirty = true
		c.applyView()
	}
}

// assertWin makes trex's window the session's active one before a call
// the server applies to the session's active window or its focused
// block: a session.focus_window for it goes first on the connection,
// unless the session shows it already as far as trex knows. Ordered
// methods run in order on a connection, so the call then lands in it.
//
// TODO: trex's idea of the session's window lags another client's
// change by one view: a key typed after Rex.app switched the session's
// window, before that view reached trex, goes to the window Rex.app
// shows (repro: a script that calls session.focus_window and then types
// into trex at once). client.key accepts a block_id: sending trex's
// window's focused block would close most of this race, at the cost of
// lagging another client's focus changes inside that window.
func (c *Client) assertWin() {
	if c.win == "" || c.win == c.sessWin || !c.online() {
		return
	}
	c.sessWin = c.win
	win := c.win
	// Its refusal (the window closed meanwhile) is only logged: the user
	// asked for nothing, and the call after it fails or lands as it
	// would have.
	c.link.GoThen("session.focus_window", map[string]any{"session_id": c.session, "window_id": win}, func(_ json.RawMessage, err error) {
		if err != nil {
			log.Printf("session.focus_window %s: %v", win, err)
		}
	})
}

// goViewAsserted is goViewThen for a call the server applies to the
// session's active window or its focused block (see assertWin).
func (x *Ctx) goViewAsserted(method string, payload any, then func(json.RawMessage, error)) {
	x.c.assertWin()
	x.goViewThen(method, payload, then)
}

// newWindowMade takes new-window's answer: the window it names becomes
// trex's, now if the view holds it, else once one does (settleWin).
func (x *Ctx) newWindowMade(result json.RawMessage, err error) {
	var r struct {
		WindowID string `json:"window_id"`
		Revision uint64 `json:"revision"`
	}
	if err != nil || json.Unmarshal(result, &r) != nil || r.WindowID == "" {
		return
	}
	if x.c.view.Window(r.WindowID) != nil {
		// trex's window only: the session's is the views' to say (a key
		// may have asserted another since the view with the window came).
		moved := r.WindowID != x.c.win
		x.c.showWin(r.WindowID)
		if moved {
			x.c.applyView()
		}
		return
	}
	x.c.newWin.id, x.c.newWin.rev = r.WindowID, r.Revision
}

// followAction takes a Rex Lua action's answer (runRexAction), sent
// while trex showed from. The action may have switched the session's
// window, which trex can't work out from the call: it fetches the view,
// and if the session's active window there isn't from and trex still
// shows from, trex shows the session's (actionFollowed).
//
// TODO: a switch by another client between the action's answer and that
// fetch is followed too: repro: a script calling session.focus_window
// right after a Rex Lua action key typed in trex.
func (c *Client) followAction(from string) {
	c.fetchView()
	c.actionFollow.seq, c.actionFollow.from = c.fetchSeq, from
}

// actionFollowed finishes followAction once the view shown is at least
// as new as the fetch it sent, reporting whether trex's window moved.
func (c *Client) actionFollowed() bool {
	f := c.actionFollow
	if f.seq == 0 || c.viewSeq < f.seq {
		return false
	}
	c.actionFollow.seq = 0
	a := c.view.ActiveWindowID
	if a == "" || a == f.from || c.win != f.from || c.view.Window(a) == nil {
		return false
	}
	c.win = a
	c.trackFocus()
	c.dirty = true
	return true
}

// leaveFocus is the session.focus_window that makes trex's window the
// session's as trex leaves the session (a detach, an exit by a signal, a
// switch away), so the session shows it at the next attach, as tmux
// remembers a session's current window; nil when the session shows it
// already as far as trex knows, when it no longer exists, or when the
// session emptied. Not sent when the connection is lost: there is none
// to send it on.
func (s *sessionState) leaveFocus() map[string]any {
	if s.emptied || s.win == "" || s.win == s.sessWin || s.view == nil || s.view.Window(s.win) == nil {
		return nil
	}
	return map[string]any{"session_id": s.session, "window_id": s.win}
}

// leaveSession detaches the connection from old, a session trex is
// switching away from, after its leaveFocus, if any: session.detach
// doesn't run in order with session.focus_window, so it goes once the
// focus is answered, or after leaveTimeout without an answer, whichever
// comes first, so a slow or failed focus never holds the detach up for
// long.
//
// TODO: the delayed detach can detach the session trex has switched back
// to: repro: hold the answer to session.focus_window, switch-client -t
// other, switch-client -t work, release the answer: session.detach for
// sess goes out while trex shows sess (needs a server slower than a whole
// second switch). Fix: keep the pending leave per session and have
// attachSwitch cancel it before it sends session.attach to that session
// (a c.session == old.session check in once isn't enough). Related: a
// connection drop while the focus is out sends the detach on the new
// connection, which the server refuses (harmless; shows in AsyncErrs).
func (c *Client) leaveSession(old *sessionState) {
	detach := func() {
		if c.online() {
			c.link.Go("session.detach", map[string]any{"session_id": old.session})
		}
	}
	p := old.leaveFocus()
	if p == nil || !c.online() {
		detach()
		return
	}
	done := false
	once := func() {
		if !done {
			done = true
			detach()
		}
	}
	t := c.after(leaveTimeout, once)
	c.link.GoThen("session.focus_window", p, func(_ json.RawMessage, err error) {
		if err != nil {
			log.Printf("session.focus_window leaving %s: %v", old.session, err)
		}
		c.post(func() {
			t.Stop()
			once()
		})
	})
}
