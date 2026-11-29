package client

import (
	"errors"
	"slices"

	"github.com/RESPRiT/trex/internal/rex"
)

// The last window and the last pane (features.md #18) are tracked here,
// from the views trex installs, as tmux keeps them: a stack of the
// windows that were current before the current one, most recent first
// (tmux's session lastw), and for each window a stack of the panes that
// were active in it before its active one (tmux's window last_panes).
// The last window is the top of the first, a window's last pane the top
// of its own. They are updated as each view is installed (installView),
// before anything can run against it, so a command after another in a
// list sees the stacks of the view the first one made, and whenever
// trex's own window changes (showWin). The window stack follows trex's
// own window (ownwin.go), which only trex changes, so the last window is
// this client's, as in tmux it is the session's; the pane stacks follow
// each window's focused block as the views show it, whoever changed it:
// this client's commands, another client, a click, a Lua binding, or the
// server picking a pane after a close. Only changes between two views
// trex installed are seen: a pane focused in between, which no view of
// trex's showed, isn't pushed.
//
// When a window becomes current it leaves the stack, and the window it
// replaced, if it is still there, goes on top. A window that closes
// leaves the stack, so the next one down becomes the last, as in tmux;
// when the current window closes, trex makes the last window current,
// as tmux pops its stack (settleWin), which then leaves the stack, and
// the next one down is the last. Panes go the same way within their
// window, and a pane moved to another window leaves the old window's
// stack. The stacks are by ID, so reordering or renumbering windows
// changes nothing; they live in the session state, so they survive a
// reconnect to the same session, and a switch to another session keeps
// them aside for a switch back (switchState.tracks). The
// first view after attaching has no last window or pane.
type focusTrack struct {
	active  string              // trex's window when last tracked, "" before the first
	windows []string            // the windows current before it, most recent first
	focused map[string]string   // each window's focused block, as the last view showed it
	panes   map[string][]string // each window's blocks focused before that one, most recent first
}

// trackFocus updates the stacks from the view installed (installView)
// and trex's window (Client.win). A view that changes no window and no
// focused block changes
// nothing; entries for windows and blocks gone are dropped. Between
// views the stacks hold only live IDs, without duplicates, and never a
// window's current window or block.
func (c *Client) trackFocus() {
	t := &c.track
	v := c.view
	if v == nil {
		return
	}
	blocks := map[string][]string{} // window -> its blocks
	for i := range v.Windows {
		w := &v.Windows[i]
		var ids []string
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				ids = append(ids, b.BlockID)
			}
		}
		blocks[w.WindowID] = ids
	}
	exists := func(id string) bool { _, ok := blocks[id]; return ok }
	t.windows = slices.DeleteFunc(t.windows, func(id string) bool { return !exists(id) })
	if a := c.win; a != t.active {
		if t.active != "" && exists(t.active) {
			t.windows = push(t.windows, t.active)
		}
		t.windows = slices.DeleteFunc(t.windows, func(id string) bool { return id == a })
		t.active = a
	}
	if t.focused == nil {
		t.focused, t.panes = map[string]string{}, map[string][]string{}
	}
	for id := range t.focused {
		if !exists(id) {
			delete(t.focused, id)
			delete(t.panes, id)
		}
	}
	for i := range v.Windows {
		w := &v.Windows[i]
		in := func(b string) bool { return slices.Contains(blocks[w.WindowID], b) }
		ps := slices.DeleteFunc(t.panes[w.WindowID], func(b string) bool { return !in(b) })
		if f, prev := w.FocusedBlockID, t.focused[w.WindowID]; f != prev {
			if prev != "" && in(prev) {
				ps = push(ps, prev)
			}
			ps = slices.DeleteFunc(ps, func(b string) bool { return b == f })
			t.focused[w.WindowID] = f
		}
		if len(ps) == 0 {
			delete(t.panes, w.WindowID)
		} else {
			t.panes[w.WindowID] = ps
		}
	}
}

// push puts id on top of stack, taking it out from further down.
func push(stack []string, id string) []string {
	stack = slices.DeleteFunc(stack, func(s string) bool { return s == id })
	return slices.Insert(stack, 0, id)
}

// lastWindow is the last window: the one current before the current one,
// the top of the stack (see focusTrack), or nil if there is none. The
// lookup can't miss while the view shown is the one installed last.
func (c *Client) lastWindow() *rex.Window {
	if ws := c.track.windows; len(ws) > 0 {
		return c.view.Window(ws[0])
	}
	return nil
}

// lastPane is w's last pane: the block focused in it before its focused
// one, the top of its stack (see focusTrack), or "" if there is none.
func (c *Client) lastPane(w *rex.Window) string {
	if ps := c.track.panes[w.WindowID]; len(ps) > 0 {
		return ps[0] // in w: trackFocus keeps only w's live blocks
	}
	return ""
}

// tmux's errors for a last window or pane there isn't.
var (
	errNoLastWindow = errors.New("no last window")
	errNoLastPane   = errors.New("no last pane")
)
