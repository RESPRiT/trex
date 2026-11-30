package client

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

// switch-client, as tmux 3.8's (measured): -T sets the key table for
// the next key, and nothing else happens; otherwise -n, -p and -l move
// to the next, previous or last session, in that order of precedence
// (-n wins over -p, which wins over -l, which wins over -t), and -t to
// the session it names. -n and -p walk the sessions sorted by name, byte
// by byte, and wrap. A switch to the session already attached changes
// nothing, not even the last session.
//
// trex is attached to one session at a time over its connection: a
// switch attaches the connection to the new session (session.attach,
// as at startup), and only once that has succeeded leaves the old one
// (switchTo). If the attach fails, trex stays where it was, with a
// message.
func init() {
	// ViewChanging, for -t's window or pane, and for the switch itself: a
	// switch waits its turn behind the lists waiting for the old
	// session's view (waitView). -T doesn't (viewChanging): the key after
	// it must meet its table.
	commands.Register(command.Spec{Name: "switch-client", Alias: "switchc", Flags: "lnpt:T:",
		Usage: "[-lnp] [-t target-session] [-T key-table]", ViewChanging: true}, cmdSwitchClient)

	bindDefault("prefix", "(", "switch-client -p", "Switch to previous client")
	bindDefault("prefix", ")", "switch-client -n", "Switch to next client")
	bindDefault("prefix", "L", "switch-client -l", "Switch to the last client")
}

// viewChanging reports whether cmd may change the view: its Spec is
// ViewChanging, except for switch-client -T, which only sets the key
// table, so that it never waits its turn behind lists waiting for the
// view (mayChangeView) and the key typed after it meets the table.
func viewChanging(cmd command.Command) bool {
	if cmd.Spec == nil || !cmd.Spec.ViewChanging {
		return false
	}
	return cmd.Spec.Name != "switch-client" || cmd.Args == nil || !cmd.Args.Has('T')
}

// switchState is the client's switching between sessions.
type switchState struct {
	// last is the session attached before the current one, by ID, ""
	// before the first switch: switch-client -l goes back to it.
	last string
	// tracks keeps the last window and panes (focusTrack) of each session
	// switched away from, by ID, given back when trex switches to it
	// again, as tmux keeps a session's last window.
	tracks map[string]focusTrack
	// busy is set while a switch waits for the server; the switches run
	// meanwhile wait in queue, in order, each deciding where to go once
	// the one before it has ended, so prefix ) pressed twice moves two
	// sessions on.
	busy  bool
	queue []func()
}

// tmux's error for -l with no last session, or one that has gone.
var errNoLastSession = errors.New("can't find last session")

// switchReq is what a switch-client asks for: the next (1) or previous
// (-1) session, the last one, or the session -t names, possibly with a
// window or pane.
type switchReq struct {
	dir    int
	last   bool
	target string
}

// cmdSwitchClient is switch-client. With -T it makes the table the key
// table for the next key, as the prefix makes the prefix table, with
// tmux's error for one that doesn't exist. Otherwise it switches
// sessions (startSwitch); without -n, -p, -l or -t it does nothing, as
// tmux switching to the current session.
func cmdSwitchClient(x *Ctx, a *command.Args) error {
	c := x.c
	if t, ok := a.Get('T'); ok {
		if c.tables.Find(t) == nil {
			return fmt.Errorf("table %s doesn't exist", t)
		}
		c.endRepeat()
		c.table, c.dirty = t, true
		return nil
	}
	var req switchReq
	switch {
	case a.Has('n'):
		req.dir = 1
	case a.Has('p'):
		req.dir = -1
	case a.Has('l'):
		req.last = true
	default:
		t, ok := a.Get('t')
		if !ok {
			return nil
		}
		req.target = t
	}
	if c.sw.busy {
		if len(c.sw.queue) >= maxLists {
			return errListsFull
		}
		resume := x.suspendSwitch()
		c.sw.queue = append(c.sw.queue, func() {
			async, err := c.startSwitch(x, req, resume)
			if err != nil {
				if x.onErr != nil {
					x.onErr(err)
				}
				resume(false)
			} else if !async {
				resume(true)
			}
		})
		return nil
	}
	_, err := c.startSwitch(x, req, nil)
	return err
}

// suspendSwitch makes the rest of x's running list wait for a switch,
// as Suspend does, but its resume runs the rest on the session switched
// to (Suspend drops it once the session state is replaced), with no
// pane pinned (withPromptPane: the prompt's pane was the old
// session's), if ok; otherwise the rest is dropped. Call resume on the
// loop, once. Outside a list resume does nothing.
func (x *Ctx) suspendSwitch() (resume func(ok bool)) {
	r := x.run
	if r == nil {
		return func(bool) {}
	}
	r.resume = func() {} // runRest keeps the rest
	c := x.c
	return func(ok bool) {
		r.resume = nil
		if !ok || c.quit != nil {
			return
		}
		x.pane, x.untilView = "", false
		if err := c.startList(r, r.rest); err != nil && x.onErr != nil {
			x.onErr(err)
		}
	}
}

// startSwitch decides what req needs. What it can settle at once
// (no last session, a target in the attached session, a $ID form) it
// does, reporting false, or fails with tmux's error. Otherwise it asks
// the server for its sessions and goes on there (pickSession), reporting
// true: the rest of x's list waits (resume, or suspendSwitch if nil),
// and an error then shows in the status line.
func (c *Client) startSwitch(x *Ctx, req switchReq, resume func(bool)) (async bool, err error) {
	switch {
	case c.emptied:
		// The session emptied and trex is leaving it (sessionEmptied):
		// no switch overtakes that, and the rest of the list is dropped,
		// as after a failed switch, so only the chain decides the
		// session's fate.
		return false, errSwitchEmptied
	case req.last && c.sw.last == "":
		return false, errNoLastSession
	case req.target != "":
		if strings.HasPrefix(req.target, "$") {
			// TODO: tmux's $N session IDs have no counterpart in Rex's IDs
			// (session:<uuid>); a full Rex ID works instead.
			return false, &notFoundError{"session", req.target}
		}
		e := x.targetEnv()
		if e.checkSession(req.target) == nil {
			return false, nil // the attached session, whole
		}
		if s, rest, ok := strings.Cut(req.target, ":"); ok && e.checkSession(s) == nil {
			return false, c.selectIn(x, c.view, c.session, rest)
		}
	}
	if resume == nil {
		resume = x.suspendSwitch()
	}
	c.sw.busy = true
	request(c, "session.list", nil, func(res struct {
		Sessions []rex.SessionInfo `json:"sessions"`
	}, err error) {
		if err == nil {
			err = c.pickSession(x, req, res.Sessions, resume)
		}
		if err != nil {
			c.endSwitch(x, resume, false, err)
		}
	})
	return true, nil
}

// endSwitch ends the switch in flight: it says err, if any, resumes or
// drops the rest of its list, and starts the next switch waiting.
func (c *Client) endSwitch(x *Ctx, resume func(bool), ok bool, err error) {
	c.sw.busy = false
	if err != nil {
		if errors.Is(err, errConnReplaced) {
			err = errSwitchLost
		}
		if x.onErr != nil {
			x.onErr(err)
		}
	}
	resume(ok)
	for !c.sw.busy && len(c.sw.queue) > 0 && c.quit == nil {
		next := c.sw.queue[0]
		c.sw.queue = c.sw.queue[1:]
		next()
	}
}

// errSwitchEmptied refuses a switch once the session has emptied and
// trex is leaving it (sessionEmptied).
var errSwitchEmptied = errors.New("session not switched (it has no windows left)")

// errSwitchLost is what a switch says when the connection was replaced
// while it waited for the server: trex stays on the session it had.
var errSwitchLost = errors.New("session not switched (the connection was lost)")

// pickSession picks the session req names from the server's sessions,
// and attaches to it (attachSwitch); the attached session, picked
// again, ends the switch with nothing changed. It fails with tmux's
// errors.
func (c *Client) pickSession(x *Ctx, req switchReq, sessions []rex.SessionInfo, resume func(bool)) error {
	if c.emptied {
		return errSwitchEmptied // emptied while the list was out: no attach
	}
	var to *rex.SessionInfo
	rest, hasRest := "", false
	switch {
	case req.dir != 0:
		// By name, byte by byte, as tmux; sessions sharing a label (which
		// Rex allows) in the server's order.
		sorted := slices.Clone(sessions)
		slices.SortStableFunc(sorted, func(a, b rex.SessionInfo) int { return strings.Compare(a.Label, b.Label) })
		i := slices.IndexFunc(sorted, func(s rex.SessionInfo) bool { return s.SessionID == c.session })
		if i < 0 {
			return &notFoundError{"session", c.view.Label}
		}
		to = &sorted[wrap(i, req.dir, len(sorted))]
	case req.last:
		// TODO: prune sw.tracks of sessions no longer in sessions: the
		// last-window memory of destroyed sessions is kept while trex runs.
		i := slices.IndexFunc(sessions, func(s rex.SessionInfo) bool { return s.SessionID == c.sw.last })
		if i < 0 {
			return errNoLastSession
		}
		to = &sessions[i]
	default:
		var err error
		to, rest, hasRest, err = findSession(sessions, req.target)
		if err != nil {
			return err
		}
	}
	if to.SessionID == c.session {
		var err error
		if hasRest {
			err = c.selectIn(x, c.view, c.session, rest)
		}
		c.endSwitch(x, resume, err == nil, err)
		return nil
	}
	c.attachSwitch(x, *to, rest, hasRest, resume)
	return nil
}

// findSession finds the session t names among sessions, and the window
// or pane part after it, if any: t whole, by its label or full ID (a
// label may hold a :, and an ID does); else the part before t's first
// :, by its label, its full ID, or a prefix of one label only, as tmux
// takes a session name; else t by a label prefix. No fnmatch patterns.
func findSession(sessions []rex.SessionInfo, t string) (s *rex.SessionInfo, rest string, hasRest bool, err error) {
	exact := func(name string) *rex.SessionInfo {
		for i := range sessions {
			if sessions[i].Label == name || sessions[i].SessionID == name {
				return &sessions[i]
			}
		}
		return nil
	}
	prefix := func(name string) *rex.SessionInfo {
		var match *rex.SessionInfo
		for i := range sessions {
			if strings.HasPrefix(sessions[i].Label, name) {
				if match != nil {
					return nil
				}
				match = &sessions[i]
			}
		}
		return match
	}
	if s := exact(t); s != nil {
		return s, "", false, nil
	}
	name, rest, hasRest := strings.Cut(t, ":")
	if s := exact(name); s != nil {
		return s, rest, hasRest, nil
	}
	if s := prefix(name); s != nil && name != "" {
		return s, rest, hasRest, nil
	}
	return nil, "", false, &notFoundError{"session", name}
}

// attachSwitch attaches the connection to session to, and once the
// server has answered, switches to it (switchTo) and selects the window
// or pane rest names, if hasRest; a rest that names nothing in the new
// session's view fails as tmux does, without a switch, leaving the
// session again. If the attach fails (the session has gone, say), trex
// stays where it is, with a message.
func (c *Client) attachSwitch(x *Ctx, to rex.SessionInfo, rest string, hasRest bool, resume func(bool)) {
	request(c, "session.attach", map[string]any{"session_id": to.SessionID}, func(att struct {
		ClientID string   `json:"client_id"`
		View     rex.View `json:"view"`
	}, err error) {
		var apiErr *rex.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "session_not_found" {
			log.Printf("switch: %v", err)
			err = &notFoundError{"session", to.Label}
		}
		if err != nil {
			c.endSwitch(x, resume, false, err)
			return
		}
		v := &att.View
		if c.emptied {
			// The old session emptied while the attach was out: trex
			// exits for it (sessionEmptied), and leaves the new one alone.
			c.link.Go("session.detach", map[string]any{"session_id": to.SessionID})
			c.endSwitch(x, resume, false, nil)
			return
		}
		if hasRest {
			if _, _, err := c.findIn(v, to.SessionID, rest); err != nil {
				c.link.Go("session.detach", map[string]any{"session_id": to.SessionID})
				c.endSwitch(x, resume, false, err)
				return
			}
		}
		c.switchTo(to.SessionID, v)
		if hasRest {
			err = c.selectIn(x, c.view, c.session, rest)
		}
		c.endSwitch(x, resume, err == nil, err)
	})
}

// switchTo leaves the attached session for session, whose view the
// connection's session.attach just gave, as an attach at startup does:
// what the client holds of the old session goes (the overlay, a mouse
// gesture, the lists waiting for its view, its pane streams, closed off
// the loop, and with the session state its pane modes, such as copy
// mode, its panes and its pending calls), the connection detaches from
// it (session.detach), so that the blocks trex owned there pass on, and
// the new session state takes its place, claimed and sized as at attach
// (claimAttach). The old session's last window and panes are kept for a
// switch back. The prefix, a repeat and the key table are the client's
// and stay, as in tmux.
//
// TODO: keys for the pane that arrive while a switch is in flight (in
// the same burst as the switch's key: a paste, a macro, scripted keys)
// go to the old session's pane; tmux, synchronous, sends them to the
// new one. Hold pane-bound input while a switch is in flight and replay
// it afterwards.
//
// TODO: the old session destroyed between session.list and the attach's
// answer ends trex ([exited], sessionGone) rather than switching.
func (c *Client) switchTo(session string, v *rex.View) {
	old := c.sessionState
	log.Printf("switch: from %s (%s) to %s (%s)", old.view.Label, old.session, v.Label, session)
	c.abandonGesture(nil) // the releases it owes go to the old session's panes
	c.mouse.stale = nil
	c.mouse.hover.waiting = nil // the old session's pane's
	if lp := c.luaPrompt; lp == nil || lp.ov != c.overlay {
		c.clearOverlay(c.overlay) // a Rex Lua prompt is the connection's: it stays
	}
	c.dropLists("")
	var ss []stream
	for _, ps := range old.panes {
		if ps.stream != nil {
			ss = append(ss, ps.stream)
			ps.stream = nil
		}
	}
	closeStreams(ss)
	if c.sw.tracks == nil {
		c.sw.tracks = map[string]focusTrack{}
	}
	c.sw.tracks[old.session] = old.track
	s := newSessionState(session, v)
	if t, ok := c.sw.tracks[session]; ok {
		s.track = t
		delete(c.sw.tracks, session)
	}
	c.setSession(s)
	c.leaveSession(old)
	c.sw.last = old.session
	if c.keymap.inflight != nil {
		c.fetchKeymap() // the reply to the one out goes with the old state
	}
	c.applyView()
	// A change of the new session's view that came before the attach's
	// answer was dropped (handleEvent took it for another session's).
	c.fetchView()
}

// findIn resolves rest, the window or pane part of a target (after the
// session's :), in view v of session: a window, or with a . a pane, as
// findWindow and findPane do, the current window being trex's own in the
// attached session, else v's active one, which trex shows first there.
func (c *Client) findIn(v *rex.View, session, rest string) (*rex.Window, string, error) {
	e := &targetEnv{view: v, session: session, label: c.windowLabel,
		windowNums: c.windowNumbers(), paneNums: c.paneNumbers()}
	cur := v.ActiveWindowID
	if session == c.session {
		e.lastWindow, e.lastPane = c.lastWindow, c.lastPane
		cur = c.win
	}
	if e.cur = v.Window(cur); e.cur != nil {
		e.pane = e.cur.FocusedBlockID
	}
	if strings.Contains(rest, ".") {
		return findPane(e, ":"+rest)
	}
	w, err := findWindow(e, ":"+rest)
	return w, "", err
}

// selectIn selects the window or pane rest names in the attached
// session (see findIn), as switch-client -t session:window.pane does: a
// window is trex's to show (selectWindow), a pane is focused, its window
// shown (follow). v is c.view, and session c.session.
func (c *Client) selectIn(x *Ctx, v *rex.View, session, rest string) error {
	w, b, err := c.findIn(v, session, rest)
	if err != nil {
		return err
	}
	if b != "" {
		x.goViewThen("session.focus_block", map[string]any{"session_id": session, "block_id": b}, x.follow(b))
		return nil
	}
	if w != nil {
		x.selectWindow(w.WindowID)
	}
	return nil
}
