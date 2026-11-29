package client

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

func init() {
	commands.Register(command.Spec{Name: "new-window", Alias: "neww", Flags: "c:", MaxArgs: -1, Usage: "[-c start-directory]",
		ViewChanging: true, Check: checkNoShellCommand("new-window")}, cmdNewWindow)
	commands.Register(command.Spec{Name: "next-window", Alias: "next", ViewChanging: true}, cmdNextWindow)
	commands.Register(command.Spec{Name: "previous-window", Alias: "prev", ViewChanging: true}, cmdPreviousWindow)
	commands.Register(command.Spec{Name: "select-window", Alias: "selectw", Flags: "lTt:", Usage: "[-lT] [-t target-window]", ViewChanging: true}, cmdSelectWindow)
	commands.Register(command.Spec{Name: "last-window", Alias: "last", Flags: "t:", Usage: "[-t target-session]", ViewChanging: true}, cmdLastWindow)
	commands.Register(command.Spec{Name: "rename-window", Alias: "renamew", Flags: "t:", MinArgs: 1, MaxArgs: 1,
		Usage: "[-t target-window] new-name", ViewChanging: true}, cmdRenameWindow)
	commands.Register(command.Spec{Name: "move-window", Alias: "movew", Flags: "abdkrs:t:",
		Usage: "[-abdr] [-s src-window] [-t dst-window]", ViewChanging: true, Check: checkMoveWindow}, cmdMoveWindow)
	commands.Register(command.Spec{Name: "swap-window", Alias: "swapw", Flags: "ds:t:",
		Usage: "[-d] [-s src-window] [-t dst-window]", ViewChanging: true}, cmdSwapWindow)
	commands.Register(command.Spec{Name: "kill-window", Alias: "killw", Flags: "t:", Usage: "[-t target-window]", ViewChanging: true}, cmdKillWindow)

	bindDefault("prefix", "c", "new-window", "Create a new window")
	bindDefault("prefix", "n", "next-window", "Select the next window")
	bindDefault("prefix", "p", "previous-window", "Select the previous window")
	bindDefault("prefix", "l", "last-window", "Select the previously current window")
	for i := range 10 {
		n := strconv.Itoa(i)
		bindDefault("prefix", n, "select-window -t :="+n, "Select window "+n)
	}
	bindDefault("prefix", ",", `command-prompt -I "#W" "rename-window -- '%%'"`, "Rename current window")
	bindDefault("prefix", ".", `command-prompt -T target "move-window -t '%%'"`, "Move the current window")
	bindDefault("prefix", "&", `confirm-before -p "kill-window #W? (y/n)" kill-window`, "Kill current window")
	bindDefault("root", "MouseDown1Status", "select-window -t =", "Select the window clicked")
	bindDefault("root", "WheelUpStatus", "previous-window", "Select the previous window")
	bindDefault("root", "WheelDownStatus", "next-window", "Select the next window")
	// Not tmux's: a cut window list re-centres on each notch, which can
	// leave a space or a cut mark under the pointer; there the wheel
	// still steps, where tmux's stops.
	bindDefault("root", "WheelUpStatusDefault", "previous-window", "Select the previous window (elsewhere on the list)")
	bindDefault("root", "WheelDownStatusDefault", "next-window", "Select the next window (elsewhere on the list)")
}

// cmdNewWindow makes a window. -c is accepted, so tmux configurations'
// bindings work, and ignored.
func cmdNewWindow(x *Ctx, a *command.Args) error {
	ignoreStartDir("new-window", a)
	x.goView("session.new_window", map[string]any{"session_id": x.c.session, "layout": shellLayout()})
	return nil
}

// cmdNextWindow and cmdPreviousWindow wrap around, as tmux does (the
// server doesn't unless asked).
func cmdNextWindow(x *Ctx, _ *command.Args) error {
	x.goView("session.focus_next_window", map[string]any{"session_id": x.c.session, "wrap": true})
	return nil
}

func cmdPreviousWindow(x *Ctx, _ *command.Args) error {
	x.goView("session.focus_previous_window", map[string]any{"session_id": x.c.session, "wrap": true})
	return nil
}

// cmdSelectWindow switches to the window -t names. As in tmux, -l
// switches to the last window instead (-t, if given, must still name a
// window), and -T to the last window when -t names the current one, so
// that select-window -T -t 1 goes back and forth; without -t, -T is
// last-window.
func cmdSelectWindow(x *Ctx, a *command.Args) error {
	if !a.Has('t') && !a.Has('l') && !a.Has('T') {
		return nil // the current window is already selected
	}
	w, err := x.Window(a)
	if errors.Is(err, errNoMouseTarget) {
		return errors.New("select-window: " + err.Error())
	}
	if err != nil || w == nil {
		return err
	}
	if a.Has('l') || a.Has('T') && w.WindowID == x.c.view.ActiveWindowID {
		return goLastWindow(x)
	}
	x.goView("session.focus_window", map[string]any{"session_id": x.c.session, "window_id": w.WindowID})
	return nil
}

// cmdLastWindow switches to the last window (see focusTrack). -t, if
// given, must name the attached session, as rename-session's.
func cmdLastWindow(x *Ctx, a *command.Args) error {
	if t, ok := a.Get('t'); ok {
		if err := x.sessionTarget(t); err != nil {
			return err
		}
	}
	return goLastWindow(x)
}

// goLastWindow switches to the last window, or fails with tmux's error
// if there is none. The last window is the view's: pressed again before
// the server's view of the first switch is in (on a slow link, say), it
// names the same window again, which changes nothing, where tmux goes
// back. (Within one list the second waits for the first's view.)
func goLastWindow(x *Ctx) error {
	w := x.c.lastWindow()
	if w == nil {
		return errNoLastWindow
	}
	x.goView("session.focus_window", map[string]any{"session_id": x.c.session, "window_id": w.WindowID})
	return nil
}

// cmdRenameWindow sets the label of the window -t names (the current
// one without it) with session.set_window_label. A window with a label
// of its own gets no automatic name (windowLabel), as tmux's
// rename-window turns automatic-rename off, even for the name the
// window already shows. The server trims spaces from both ends, and an
// empty name gives the window back the default label Rex made for it,
// which turns its automatic name back on (tmux would name it ""). A
// name past 128 characters or holding a control character is refused
// (labelRefusalText). With no window it does nothing.
func cmdRenameWindow(x *Ctx, a *command.Args) error {
	w, err := x.Window(a)
	if err != nil || w == nil {
		return err
	}
	x.goView("session.set_window_label", map[string]any{"session_id": x.c.session, "window_id": w.WindowID, "label": a.Positional[0]})
	return nil
}

// cmdMoveWindow moves the window -s names (the current one without it)
// to another place in the session's window order, as tmux's
// move-window, with one call, session.move_window. Rex's windows have
// positions, not tmux's numbers, so the windows are always numbered
// without gaps (index.go): -t N puts the window at position N, as
// numbered, and the windows from there on shift up one, where tmux
// refuses an index in use unless -k kills its window (-k is refused:
// checkMoveWindow). A -t naming a window another way (a name, +, $)
// puts it at that window's position likewise; -b puts it just before
// the window -t names (the current one without -t), and -a just after
// it, -b winning, as in tmux. A number past the last window puts it at
// the end and one below base-index at the start, where tmux gives it
// that number; with neither -t, -a nor -b, or a -t naming only the
// session (-t work:), it goes to the end, as tmux's next free index
// does. Another session is not found (trex shows one).
//
// The server keeps the active window, by ID, so the window shown and
// the last window (focusTrack) stay put; as tmux selects the moved
// window unless -d, a second call, session.focus_window, selects it
// when it isn't the active one. -r renumbers in tmux; here windows are
// always numbered without gaps, so it succeeds doing nothing (its -t
// must name the attached session). A window already in place sends no
// move.
// TODO: a window already at the target is selected with no move, where
// tmux refuses: repro: move-window -s 2 -t 2 from window 0 (tmux: same index: 2).
func cmdMoveWindow(x *Ctx, a *command.Args) error {
	if a.Has('r') {
		if t, ok := a.Get('t'); ok {
			return x.sessionTarget(t)
		}
		return nil
	}
	src, err := x.WindowArg(a, 's')
	if err != nil || src == nil {
		return moveErr("move-window", err)
	}
	ws := x.c.view.Windows
	from := windowIndex(ws, src.WindowID)
	to, err := moveDest(x, a, from)
	if err != nil {
		return moveErr("move-window", err)
	}
	if before, ok := moveBefore(ws, from, to); ok {
		x.goView("session.move_window", moveWindowPayload(x, src.WindowID, before))
	}
	if !a.Has('d') {
		focusWindow(x, src.WindowID)
	}
	return nil
}

// checkMoveWindow: no -k. A window moved onto a number takes that
// position and the others shift, so there is no window there to kill.
func checkMoveWindow(a *command.Args) error {
	if a.Has('k') {
		return unsupportedf("move-window -k: not supported in trex (the window takes the position and the others shift)")
	}
	return nil
}

// moveErr is err, with name before a missing mouse target, as
// select-window's.
func moveErr(name string, err error) error {
	if errors.Is(err, errNoMouseTarget) {
		return errors.New(name + ": " + err.Error())
	}
	return err
}

// moveDest is the position (from 0) move-window's flags put the window
// at position from at (see cmdMoveWindow).
func moveDest(x *Ctx, a *command.Args, from int) (int, error) {
	n := len(x.c.view.Windows)
	t, hasT := a.Get('t')
	rel := a.Has('a') || a.Has('b')
	if !hasT && !rel {
		return n - 1, nil
	}
	w, err := x.Window(a)
	if err != nil {
		var nf *notFoundError
		if !rel && errors.As(err, &nf) && nf.kind == "window" {
			if p, ok := numberDest(x, t, n); ok {
				return p, nil
			}
		}
		return 0, err
	}
	if w == nil {
		return 0, &notFoundError{"window", t}
	}
	if _, wpart, cut := strings.Cut(t, ":"); hasT && cut && wpart == "" && !rel {
		return n - 1, nil // a session: its next free index, the end
	}
	p := windowIndex(x.c.view.Windows, w.WindowID)
	switch {
	case !rel || p == from:
		return p, nil
	case p > from:
		p-- // the place it is left in once the moved window has gone
	}
	if !a.Has('b') {
		p++
	}
	return p, nil
}

// numberDest is the position a window target t that named no window
// puts a moved window at, if it is a number: past the last window, the
// end; below base-index, the start (in range it would have named one).
func numberDest(x *Ctx, t string, n int) (int, bool) {
	if _, wpart, cut := strings.Cut(t, ":"); cut {
		t = wpart
	}
	t = strings.TrimPrefix(t, "=")
	if !isDigits(t) {
		return 0, false
	}
	shown, err := strconv.Atoi(t)
	if err == nil && shown < x.c.windowNumbers().shown(0) {
		return 0, true
	}
	return n - 1, true
}

// moveBefore is the window session.move_window places the window at
// position from just before, so that it ends up at position to, with
// "" for the end; ok is false if it is already there. Once the window
// has left its place, the window at to is the one at to now if to is
// before from, else the one after it.
func moveBefore(ws []rex.Window, from, to int) (before string, ok bool) {
	switch {
	case to == from:
		return "", false
	case to >= len(ws)-1:
		return "", true
	case to < from:
		return ws[to].WindowID, true
	}
	return ws[to+1].WindowID, true
}

// moveWindowPayload is session.move_window's arguments: window just
// before before, or at the end for "".
func moveWindowPayload(x *Ctx, window, before string) map[string]any {
	p := map[string]any{"session_id": x.c.session, "window_id": window}
	if before != "" {
		p["before_window_id"] = before
	}
	return p
}

// focusWindow selects window with session.focus_window, unless it is
// already the active one.
func focusWindow(x *Ctx, window string) {
	if window != x.c.view.ActiveWindowID {
		x.goView("session.focus_window", map[string]any{"session_id": x.c.session, "window_id": window})
	}
}

// cmdSwapWindow swaps the windows -s and -t name (each the current one
// without it) in the window order, as tmux's swap-window. Rex has no
// swap: two windows side by side take one session.move_window, the
// later before the earlier; two further apart take two, the later
// before the earlier, then, once that is answered, the earlier before
// the window that followed the later (to the end if none did). The
// second goes out from the first's answer, so the rest of a list waits
// for both (goViewThen); if the second is refused, the first has
// happened, and the later window stands before the earlier one only
// (the focus, sent with the second, stands too).
//
// The active window is then as tmux leaves it: the current place stays
// current, so if one of the two was the active window, the other one
// becomes it; with -d, the -s window does. A session.focus_window after
// the last move selects it, when it isn't the active one. The same
// window twice does nothing, as in tmux.
// TODO: the focus call reads as a window switch to focusTrack, so the
// window swapped away becomes the last one, where tmux keeps the last
// window: repro: current b, last a, swap-window -s 1 -t 2 (- on b, tmux: a).
func cmdSwapWindow(x *Ctx, a *command.Args) error {
	src, err := x.WindowArg(a, 's')
	if err != nil || src == nil {
		return moveErr("swap-window", err)
	}
	dst, err := x.Window(a)
	if err != nil || dst == nil {
		return moveErr("swap-window", err)
	}
	if src.WindowID == dst.WindowID {
		return nil
	}
	active := x.c.view.ActiveWindowID
	switch {
	case a.Has('d'):
		active = src.WindowID
	case active == src.WindowID:
		active = dst.WindowID
	case active == dst.WindowID:
		active = src.WindowID
	}
	ws := x.c.view.Windows
	lo, hi := windowIndex(ws, src.WindowID), windowIndex(ws, dst.WindowID)
	if lo > hi {
		lo, hi = hi, lo
	}
	first, later := ws[lo].WindowID, ws[hi].WindowID
	after := "" // the window after the later one: the end if none
	if hi+1 < len(ws) {
		after = ws[hi+1].WindowID
	}
	if hi == lo+1 {
		x.goView("session.move_window", moveWindowPayload(x, later, first))
		focusWindow(x, active)
		return nil
	}
	x.goViewThen("session.move_window", moveWindowPayload(x, later, first), func(_ json.RawMessage, err error) {
		if err != nil {
			return // refused (shown), lost or replaced: nothing more
		}
		x.goView("session.move_window", moveWindowPayload(x, first, after))
		focusWindow(x, active)
	})
	return nil
}

// cmdKillWindow closes the window -t names (the current one without it)
// and every pane in it, with one session.close_window, undoable as
// kill-pane's block.close is. The server makes the window after it
// active, or the one before if it was last, as tmux does. With no window
// it does nothing. Closing the session's last window empties it, and
// trex then exits (sessionEmptied).
func cmdKillWindow(x *Ctx, a *command.Args) error {
	w, err := x.Window(a)
	if err != nil || w == nil {
		return err
	}
	x.goView("session.close_window", map[string]any{"session_id": x.c.session, "window_id": w.WindowID, "undoable": true})
	return nil
}
