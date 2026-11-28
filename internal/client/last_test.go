package client

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/rex"
)

// Tests of the last window and the last pane (features.md #18): the
// tracking (last.go), last-window and last-pane, the -l and -T flags,
// the ! and {last} targets, the bindings and the status line's flag.

// show installs c's view, changed in place, as a view from the server
// is (installView), and applies it.
func show(c *Client) {
	c.installView(c.view)
	c.applyView()
}

// withLast makes w1 testClient's last window and b2 w0's last pane: the
// views of a visit to w1 and to b2, then back to w0 and b0.
func withLast(c *Client) {
	v := c.view
	v.ActiveWindowID = "w1"
	show(c)
	v.ActiveWindowID = "w0"
	v.Windows[0].FocusedBlockID = "b2"
	show(c)
	v.Windows[0].FocusedBlockID = "b0"
	show(c)
}

// trackView is a view of windows w0, w1…, window i holding the blocks
// blocks[i] side by side, the first focused; w0 is active.
func trackView(blocks ...[]string) *rex.View {
	v := &rex.View{Revision: 1, Label: "work", ActiveWindowID: "w0"}
	for i, bs := range blocks {
		w := rex.Window{WindowID: "w" + string(rune('0'+i)), FocusedBlockID: bs[0]}
		l := rex.Layer{Kind: "tiled"}
		for _, b := range bs {
			l.Blocks = append(l.Blocks, rex.Block{BlockID: b, Owner: "me"})
			n := rex.Node{BlockID: b}
			if l.Layout == nil {
				l.Layout = &n
			} else {
				l.Layout = &rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5, Before: *l.Layout, After: n}}
			}
		}
		w.Layers = []rex.Layer{l}
		v.Windows = append(v.Windows, w)
	}
	return v
}

// trackClient is a testClient on trackView(blocks...).
func trackClient(t *testing.T, blocks ...[]string) *Client {
	t.Helper()
	c, _ := testClient(t, "ctrl+b")
	v := trackView(blocks...)
	for _, w := range v.Windows {
		for _, b := range w.Layers[0].Blocks {
			c.panes[b.BlockID] = &paneState{}
		}
	}
	c.track = focusTrack{}
	c.view = v
	show(c)
	return c
}

// lastID is c's last window's ID, "" if none.
func lastID(c *Client) string {
	if w := c.lastWindow(); w != nil {
		return w.WindowID
	}
	return ""
}

// lastIn is the last pane of c's window id.
func lastIn(c *Client, id string) string { return c.lastPane(c.view.Window(id)) }

// activate shows window id active, in a view.
func activate(c *Client, id string) {
	c.view.ActiveWindowID = id
	show(c)
}

// focusIn shows block focused in window id, in a view.
func focusIn(c *Client, id, block string) {
	c.view.Window(id).FocusedBlockID = block
	show(c)
}

// dropWindow takes window id out of the view, making next active if it
// was, as the server does when it closes.
func dropWindow(c *Client, id, next string) {
	c.view.Windows = slices.DeleteFunc(c.view.Windows, func(w rex.Window) bool { return w.WindowID == id })
	if c.view.ActiveWindowID == id {
		c.view.ActiveWindowID = next
	}
	show(c)
}

// dropBlock takes block out of window id, focusing next if it was.
func dropBlock(c *Client, id, block, next string) {
	w := c.view.Window(id)
	l := &w.Layers[0]
	l.Blocks = slices.DeleteFunc(l.Blocks, func(b rex.Block) bool { return b.BlockID == block })
	l.Layout = &rex.Node{BlockID: l.Blocks[0].BlockID} // the layout's shape doesn't matter here
	if w.FocusedBlockID == block {
		w.FocusedBlockID = next
	}
	show(c)
}

// The window stack: the window replaced goes on top, the new current
// one leaves it; a window gone leaves it, and the next one down is the
// last; when the current one closes, the window the server makes active
// leaves the stack. Reordering changes nothing, and a view that changes
// nothing changes nothing.
func TestTrackWindows(t *testing.T) {
	c := trackClient(t, []string{"a"}, []string{"b"}, []string{"c"}, []string{"d"})
	if got := lastID(c); got != "" {
		t.Errorf("at attach: last %q, want none", got)
	}
	activate(c, "w1")
	if got := lastID(c); got != "w0" {
		t.Errorf("after w1: last %q, want w0", got)
	}
	activate(c, "w0")
	if got := lastID(c); got != "w1" {
		t.Errorf("back to w0: last %q, want w1", got)
	}
	// 0 -> 1 -> 2, then last, last, last: 1, 2, 1, as tmux.
	activate(c, "w1")
	activate(c, "w2")
	for _, want := range []string{"w1", "w2", "w1", "w2"} {
		if got := lastID(c); got != want {
			t.Errorf("before a toggle to %s: last %q", want, got)
		}
		activate(c, want)
	}
	// A view that changes nothing (a resize's applyView) changes nothing.
	before := slices.Clone(c.track.windows)
	show(c)
	show(c)
	if !slices.Equal(c.track.windows, before) {
		t.Errorf("a view that changes nothing: stack %v, was %v", c.track.windows, before)
	}
	// Reordered: by ID, so the same.
	slices.Reverse(c.view.Windows)
	show(c)
	if got := lastID(c); got != "w1" || !slices.Equal(c.track.windows, before) {
		t.Errorf("reordered: last %q, stack %v, want w1 and %v", got, c.track.windows, before)
	}
	// Now w2, stack w1 w0. The last window closes: w0 is next.
	dropWindow(c, "w1", "")
	if got := lastID(c); got != "w0" {
		t.Errorf("last window closed: last %q, want w0", got)
	}
	// Visit w3 then w0: current w0, stack w3 w2. The current window
	// closes and the server picks w2 (not the stack's top): w2 leaves the
	// stack, and w3 is the last.
	activate(c, "w3")
	activate(c, "w0")
	dropWindow(c, "w0", "w2")
	if got := lastID(c); got != "w3" || c.view.ActiveWindowID != "w2" {
		t.Errorf("current closed: active %s, last %q, want w2 and w3", c.view.ActiveWindowID, got)
	}
	// Down to one window: none.
	dropWindow(c, "w3", "")
	if got := lastID(c); got != "" {
		t.Errorf("one window: last %q, want none", got)
	}
	// A session with no windows, then one again: nothing to push.
	dropWindow(c, "w2", "")
	c.view.Windows = trackView([]string{"x"}).Windows
	c.view.ActiveWindowID = "w0"
	show(c)
	if got := lastID(c); got != "" || len(c.track.windows) != 0 {
		t.Errorf("after an empty session: last %q, stack %v", got, c.track.windows)
	}
}

// The pane stacks, one per window: kept apart, so a window's last pane
// survives a trip to another window; a pane closed leaves its stack; a
// pane moved to another window leaves the old one's.
func TestTrackPanes(t *testing.T) {
	c := trackClient(t, []string{"a", "b", "c"}, []string{"d", "e"})
	if got := lastIn(c, "w0"); got != "" {
		t.Errorf("at attach: %q", got)
	}
	focusIn(c, "w0", "b")
	focusIn(c, "w0", "c")
	if got := lastIn(c, "w0"); got != "b" {
		t.Errorf("a b c: last %q, want b", got)
	}
	// Another window, and its own panes.
	activate(c, "w1")
	focusIn(c, "w1", "e")
	if got, other := lastIn(c, "w1"), lastIn(c, "w0"); got != "d" || other != "b" {
		t.Errorf("in w1: last %q, w0's %q; want d, b", got, other)
	}
	activate(c, "w0")
	if got := lastIn(c, "w0"); got != "b" {
		t.Errorf("back in w0: last %q, want b", got)
	}
	// One focus change in a view that also switches window counts too.
	c.view.ActiveWindowID = "w1"
	c.view.Window("w1").FocusedBlockID = "d"
	show(c)
	if got := lastIn(c, "w1"); got != "e" || lastID(c) != "w0" {
		t.Errorf("both at once: last pane %q, last window %q", got, lastID(c))
	}
	activate(c, "w0")
	// The last pane closes: the next one down (a) is the last.
	dropBlock(c, "w0", "b", "")
	if got := lastIn(c, "w0"); got != "a" {
		t.Errorf("last pane closed: last %q, want a", got)
	}
	// The focused one closes, the server focuses a: none left.
	dropBlock(c, "w0", "c", "a")
	if got := lastIn(c, "w0"); got != "" {
		t.Errorf("focused closed: last %q, want none", got)
	}
	// e moves to w0: gone from w1's stack.
	focusIn(c, "w0", "a")
	w1 := c.view.Window("w1")
	w1.Layers[0].Blocks = w1.Layers[0].Blocks[:1] // d
	w1.Layers[0].Layout = &rex.Node{BlockID: "d"}
	c.view.Windows[0].Layers[0].Blocks = append(c.view.Windows[0].Layers[0].Blocks, rex.Block{BlockID: "e"})
	show(c)
	if got := lastIn(c, "w1"); got != "" {
		t.Errorf("e moved away: w1's last %q", got)
	}
	if _, ok := c.track.panes["w1"]; ok {
		t.Errorf("w1's empty stack kept: %v", c.track.panes)
	}
	dropWindow(c, "w1", "")
	if _, ok := c.track.focused["w1"]; ok {
		t.Errorf("w1 closed, still tracked: %v", c.track.focused)
	}
}

// last-window and last-pane through the commands: the calls, and tmux's
// errors when there is nothing to go to.
func TestLastCommands(t *testing.T) {
	for _, tc := range []struct {
		line  string
		last  bool // withLast first
		calls []string
		err   string
	}{
		{"last-window", false, nil, "no last window"},
		{"last-pane", false, []string{"session.focus_block b2"}, ""}, // two panes: the other
		{"last-pane -t 1", false, nil, "no last pane"},               // one pane
		{"select-window -l", false, nil, "no last window"},
		{"select-pane -l", false, []string{"session.focus_block b2"}, ""},
		{"select-pane -t {last}", false, nil, "can't find pane: !"}, // no fallback for targets, as tmux
		{"select-window -t ! ", false, nil, "can't find window: !"},
		{"select-pane -t !", false, nil, "can't find pane: !"},
		{"select-window -T -t 1", false, []string{"session.focus_window w1"}, ""}, // not current: no last needed
		{"select-window -T", false, nil, "no last window"},
		{"last-window", true, []string{"session.focus_window w1"}, ""},
		{"last", true, []string{"session.focus_window w1"}, ""},
		{"last-window -t work", true, []string{"session.focus_window w1"}, ""},
		{"last-window -t work:1", true, []string{"session.focus_window w1"}, ""},
		{"last-window -t sess", true, []string{"session.focus_window w1"}, ""},
		{"last-window -t nope", true, nil, "can't find session: nope"},
		{"select-window -l", true, []string{"session.focus_window w1"}, ""},
		{"select-window -l -t 0", true, []string{"session.focus_window w1"}, ""},
		{"select-window -l -t 7", true, nil, "can't find window: 7"},
		{"select-window -T", true, []string{"session.focus_window w1"}, ""},
		{"select-window -T -t 0", true, []string{"session.focus_window w1"}, ""},
		{"select-window -T -t 1", true, []string{"session.focus_window w1"}, ""},
		{"select-window -t !", true, []string{"session.focus_window w1"}, ""},
		{"select-window -t :!", true, []string{"session.focus_window w1"}, ""},
		{"select-window -t {last}", true, []string{"session.focus_window w1"}, ""},
		{"select-window -t work:{last}", true, []string{"session.focus_window w1"}, ""},
		{"last-pane", true, []string{"session.focus_block b2"}, ""},
		{"lastp", true, []string{"session.focus_block b2"}, ""},
		{"last-pane -t 0", true, []string{"session.focus_block b2"}, ""},
		{"last-pane -t 1", true, nil, "no last pane"},
		{"last-pane -t 5", true, nil, "can't find window: 5"},
		{"last-pane -Z", true, []string{"session.focus_block b2"}, ""}, // not zoomed
		{"last-pane -d", true, nil, "command last-pane: unknown flag -d (usage: last-pane [-Z] [-t target-window])"},
		{"select-pane -l", true, []string{"session.focus_block b2"}, ""},
		{"select-pane -l -t :0.1", true, []string{"session.focus_block b2"}, ""},
		{"select-pane -l -t :1", true, nil, "no last pane"},
		{"select-pane -l -D", true, []string{"session.focus_block b2"}, ""}, // -l wins, as in tmux
		{"select-pane -l -Z", true, []string{"session.focus_block b2"}, ""}, // not zoomed
		{"select-pane -Z", true, nil, "select-pane -Z: not supported in trex"},
		{"select-pane -Z -t .1", true, nil, "select-pane -Z: not supported in trex"},
		{"select-pane -t !", true, []string{"session.focus_block b2"}, ""},
		{"select-pane -t :.!", true, []string{"session.focus_block b2"}, ""},
		{"select-pane -t {last}", true, []string{"session.focus_block b2"}, ""},
		{"select-pane -t :!.!", true, nil, "can't find pane: !"},
		{"select-pane -t :!", true, []string{"session.focus_block b1"}, ""},
	} {
		c, rec := testClient(t, "ctrl+b")
		if tc.last {
			withLast(c)
		}
		rec.calls = nil
		err := runCmd(c, SrcKey, tc.line)
		if msg := errText(err); msg != tc.err {
			t.Errorf("%s: error %q, want %q", tc.line, msg, tc.err)
		}
		if got := viewCallsOf(rec.calls); !slices.Equal(got, tc.calls) {
			t.Errorf("%s: sent %v, want %v", tc.line, got, tc.calls)
		}
	}
}

// errText is err's text, "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// last-pane -Z keeps the zoom of the last pane's layer: the layout's for
// a tiled pane, the floating layers' for a floating one, sending one
// zoom_block; when that layer's zoom is off, or without -Z, it focuses
// the pane (the server then ends a zoom, as tmux unzooms). w0 here is
// b0 | b2 with a floating layer holding f1 and f2.
func TestLastPaneZoom(t *testing.T) {
	for _, tc := range []struct {
		name              string
		line              string
		last, focus       string
		tiledZoom, zoomed string // the view's TiledZoomedBlockID and ZoomedBlockID
		want              string // "zoom" or "focus" of last
	}{
		{"layout zoomed and focused, tiled last", "last-pane -Z", "b2", "b0", "b0", "b0", "zoom"},
		{"as select-pane -l -Z", "select-pane -l -Z", "b2", "b0", "b0", "b0", "zoom"},
		{"without -Z", "last-pane", "b2", "b0", "b0", "b0", "focus"},
		{"layout zoomed, focus floating, tiled last", "last-pane -Z", "b2", "f1", "b0", "", "zoom"},
		{"floating zoomed, no layout zoom, tiled last", "last-pane -Z", "b2", "f1", "", "f1", "focus"},
		{"floating zoomed, floating last", "last-pane -Z", "f2", "f1", "", "f1", "zoom"},
		{"layout zoomed, floating last", "last-pane -Z", "f1", "b0", "b0", "b0", "focus"},
		{"nothing zoomed", "last-pane -Z", "b2", "b0", "", "", "focus"},
	} {
		c, rec := testClient(t, "ctrl+b")
		w := &c.view.Windows[0]
		w.Layers = append(w.Layers, rex.Layer{Kind: "floating", Blocks: []rex.Block{{BlockID: "f1"}, {BlockID: "f2"}}})
		c.panes["f1"], c.panes["f2"] = &paneState{}, &paneState{}
		focusIn(c, "w0", tc.last)
		focusIn(c, "w0", tc.focus)
		w = &c.view.Windows[0]
		w.TiledZoomedBlockID, w.ZoomedBlockID = tc.tiledZoom, tc.zoomed
		show(c)
		rec.calls = nil
		if err := runCmd(c, SrcKey, tc.line); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		want := focusCall(tc.last)
		if tc.want == "zoom" {
			want = call{"session.zoom_block", `{"block_id":"` + tc.last + `","session_id":"sess","zoom":true}`}
		}
		checkCalls(t, tc.name, rec.calls, want)
	}
}

// threeWindows adds w2, holding b3, to the fake server's layout.
func threeWindows(f *fakeRex) {
	f.layout.Windows = append(f.layout.Windows, rex.Window{WindowID: "w2", FocusedBlockID: "b3", Layers: []rex.Layer{{
		Kind: "tiled", Layout: &rex.Node{BlockID: "b3"}, Blocks: []rex.Block{{BlockID: "b3", Owner: "me"}},
	}}})
}

// lastClient is a loop client on the fake server with three windows,
// pane calls modelled and the mouse on, its loop started.
func lastClient(t *testing.T) (*Client, *fakeRex, *fakeLink) {
	t.Helper()
	c, f, l := loopClient(t, paneCalls, threeWindows)
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	startLoop(t, c)
	settle(time.Second)
	l.sent()
	return c, f, l
}

// state is the active window, the last window, and the focused and last
// panes of the active window, read on the loop.
type state struct{ active, last, focused, lastPane string }

func stateOf(t *testing.T, c *Client) state {
	t.Helper()
	var s state
	onLoop(t, c, func() {
		s.active, s.last = c.view.ActiveWindowID, lastID(c)
		if w := c.activeWindow(); w != nil {
			s.focused, s.lastPane = w.FocusedBlockID, c.lastPane(w)
		}
	})
	return s
}

// On the fake server: prefix l toggles; 0 -> 1 -> 2 then prefix l three
// times goes 1, 2, 1; last-window typed at prefix : too; with the last
// window closed, the next one down; with one window left, tmux's error.
func TestLastWindowOnServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := lastClient(t)
		send(t, c, "ctrl+b", "l")
		settle(time.Second)
		if s := stateOf(t, c); s.active != "w0" || s.last != "" {
			t.Errorf("prefix l at attach: %+v", s)
		}
		onLoop(t, c, func() {
			if c.message != "no last window" {
				t.Errorf("message %q", c.message)
			}
		})
		send(t, c, "ctrl+b", "1")
		settle(time.Second)
		send(t, c, "ctrl+b", "2")
		settle(time.Second)
		for _, want := range []string{"w1", "w2", "w1"} {
			send(t, c, "ctrl+b", "l")
			settle(time.Second)
			if s := stateOf(t, c); s.active != want {
				t.Errorf("prefix l: %+v, want %s active", s, want)
			}
		}
		// Typed at prefix :.
		send(t, c, "ctrl+b", ":")
		onLoop(t, c, func() { typeText(c, "last-window") })
		send(t, c, "Enter")
		settle(time.Second)
		if s := stateOf(t, c); s.active != "w2" || s.last != "w1" {
			t.Errorf("typed: %+v", s)
		}
		// w1 (the last) closes: w0 is next down.
		runOnLoop(t, c, SrcKey, "kill-pane -t :1")
		settle(time.Second)
		if s := stateOf(t, c); s.active != "w2" || s.last != "w0" {
			t.Errorf("last closed: %+v", s)
		}
		// The current one closes (the fake picks the one before it, w0):
		// no last window, and prefix l says so.
		runOnLoop(t, c, SrcKey, "kill-pane")
		settle(time.Second)
		if s := stateOf(t, c); s.active != "w0" || s.last != "" {
			t.Errorf("current closed: %+v", s)
		}
		send(t, c, "ctrl+b", "l")
		onLoop(t, c, func() {
			if c.message != "no last window" {
				t.Errorf("one window: message %q", c.message)
			}
		})
	})
}

// The current window closes and the server makes another active: that
// one leaves the stack, and the last is the next one down. Here 0 -> 2
// -> 0 -> 1, stack 0 2; w1 closes, the fake picks w2 (after it), so the
// last is w0 (tmux would pick w0, leaving w2 the last).
func TestLastWindowCurrentClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := lastClient(t)
		for _, k := range []string{"2", "0", "1"} {
			send(t, c, "ctrl+b", k)
			settle(time.Second)
		}
		if s := stateOf(t, c); s.active != "w1" || s.last != "w0" {
			t.Fatalf("visits: %+v", s)
		}
		runOnLoop(t, c, SrcKey, "kill-pane")
		settle(time.Second)
		if s := stateOf(t, c); s.active != "w2" || s.last != "w0" {
			t.Errorf("current closed: %+v, want w2 active, w0 last", s)
		}
	})
}

// Changes this client didn't make are tracked: another client's switch,
// and a click on the status line.
func TestLastWindowOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := lastClient(t)
		f.setActive("w2") // another client
		settle(time.Second)
		if s := stateOf(t, c); s.active != "w2" || s.last != "w0" {
			t.Errorf("another client's switch: %+v", s)
		}
		var x int
		onLoop(t, c, func() {
			if len(c.mouse.spans) < 2 {
				t.Errorf("spans %v", c.mouse.spans)
				return
			}
			x = c.mouse.spans[1].Start
		})
		c.inputCh <- uv.MouseClickEvent{X: x, Y: c.h - 1, Button: uv.MouseLeft}
		c.inputCh <- uv.MouseReleaseEvent{X: x, Y: c.h - 1, Button: uv.MouseLeft}
		settle(time.Second)
		if s := stateOf(t, c); s.active != "w1" || s.last != "w2" {
			t.Errorf("after a click on window 1: %+v", s)
		}
		send(t, c, "ctrl+b", "l")
		settle(time.Second)
		if s := stateOf(t, c); s.active != "w2" || s.last != "w1" {
			t.Errorf("prefix l: %+v", s)
		}
	})
}

// prefix ; toggles between panes; a split's new pane makes the old one
// the last; a closed pane leaves the stack; each window keeps its own.
func TestLastPaneOnServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := lastClient(t)
		// At attach, two panes and no last: the other one, then back.
		send(t, c, "ctrl+b", ";")
		settle(time.Second)
		if s := stateOf(t, c); s.focused != "b2" || s.lastPane != "b0" {
			t.Errorf("prefix ; at attach: %+v", s)
		}
		send(t, c, "ctrl+b", ";")
		settle(time.Second)
		if s := stateOf(t, c); s.focused != "b0" || s.lastPane != "b2" {
			t.Errorf("prefix ; again: %+v", s)
		}
		runOnLoop(t, c, SrcKey, "select-pane -t .1")
		settle(time.Second)
		if s := stateOf(t, c); s.focused != "b2" || s.lastPane != "b0" {
			t.Errorf("select-pane: %+v", s)
		}
		send(t, c, "ctrl+b", ";")
		settle(time.Second)
		if s := stateOf(t, c); s.focused != "b0" || s.lastPane != "b2" {
			t.Errorf("prefix ;: %+v", s)
		}
		send(t, c, "ctrl+b", "%")
		settle(time.Second)
		if s := stateOf(t, c); s.focused != "n1" || s.lastPane != "b0" {
			t.Errorf("after a split: %+v", s)
		}
		// A trip to w1 and back keeps w0's.
		send(t, c, "ctrl+b", "1")
		settle(time.Second)
		send(t, c, "ctrl+b", "0")
		settle(time.Second)
		send(t, c, "ctrl+b", ";")
		settle(time.Second)
		if s := stateOf(t, c); s.active != "w0" || s.focused != "b0" || s.lastPane != "n1" {
			t.Errorf("after a trip to w1, prefix ;: %+v", s)
		}
		// The last pane (n1, after b0) closes: b2, next down, is the
		// last.
		runOnLoop(t, c, SrcKey, "kill-pane -t :.1")
		settle(time.Second)
		if s := stateOf(t, c); s.focused != "b0" || s.lastPane != "b2" {
			t.Errorf("last pane closed: %+v", s)
		}
	})
}

// last-window ; split-window splits in the window switched to: the list
// waits for the view, as after select-window. The same for last-pane.
func TestLastInList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := lastClient(t)
		send(t, c, "ctrl+b", "1")
		settle(time.Second)
		send(t, c, "ctrl+b", "0")
		settle(time.Second)
		l.sent()
		hold(l, "session.focus_window")
		runOnLoop(t, c, SrcKey, "last-window ; split-window")
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.focus_window w1"}) {
			t.Errorf("before the view: sent %v", got)
		}
		l.releaseHeld()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_split b1"}) {
			t.Errorf("after the view: sent %v", got)
		}
		// w1: b1 | n1, n1 focused; last-pane ; kill-pane closes b1.
		hold(l, "session.focus_block")
		runOnLoop(t, c, SrcKey, "last-pane ; kill-pane")
		l.releaseHeld()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.focus_block b1", "block.close b1"}) {
			t.Errorf("last-pane ; kill-pane: sent %v", got)
		}
	})
}

// The tracking survives a reconnect to the same session: the IDs are the
// server's, and the session state stays.
func TestLastAcrossReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := lastClient(t)
		send(t, c, "ctrl+b", "2")
		settle(time.Second)
		send(t, c, "ctrl+b", "0")
		settle(time.Second)
		runOnLoop(t, c, SrcKey, "select-pane -t .1")
		settle(time.Second)
		before := stateOf(t, c)
		if before.active != "w0" || before.last != "w2" || before.lastPane != "b0" {
			t.Fatalf("before: %+v", before)
		}
		l.drop()
		settle(time.Minute)
		onLoop(t, c, func() {
			if c.rc.down || !c.online() {
				t.Errorf("not back: down %v", c.rc.down)
			}
		})
		if s := stateOf(t, c); s != before {
			t.Errorf("after the reconnect: %+v, want %+v", s, before)
		}
		send(t, c, "ctrl+b", "l")
		settle(time.Second)
		if s := stateOf(t, c); s.active != "w2" || s.last != "w0" {
			t.Errorf("prefix l after the reconnect: %+v", s)
		}
	})
}

// The status line marks the last window with -, where tmux does: after
// the name, as *; with a bell, after the !.
func TestLastWindowFlag(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.w = 60
	withLast(c)
	row := func() string {
		t.Helper()
		f, err := c.frame()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimRight(rowText(f, f.H-1), " ")
	}
	if got, want := row(), "[work] 0:one* 1:zsh-"; got != want {
		t.Errorf("status %q, want %q", got, want)
	}
	c.bells["w1"] = true
	if got, want := row(), "[work] 0:one* 1:zsh!-"; got != want {
		t.Errorf("with a bell: status %q, want %q", got, want)
	}
	m := c.statusModel()
	if m.Windows[0].Last || !m.Windows[1].Last {
		t.Errorf("model %+v", m.Windows)
	}
}

// Help lists both bindings with tmux's notes.
func TestLastBindingsInHelp(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.w, c.h = 80, 24
	press(c, "C-b", "?")
	h := openedHelp(t, c)
	if !hasLine(h, "C-b l", "Select the previously current window") || !hasLine(h, "C-b ;", "Move to the previously active pane") {
		t.Errorf("lines %+v", h.lines)
	}
}

// A new session state (switching sessions) starts with nothing tracked.
func TestTrackDroppedWithSession(t *testing.T) {
	c := trackClient(t, []string{"a", "b"}, []string{"c"})
	focusIn(c, "w0", "b")
	activate(c, "w1")
	if lastID(c) != "w0" || lastIn(c, "w0") != "a" {
		t.Fatalf("before: %q %q", lastID(c), lastIn(c, "w0"))
	}
	v := trackView([]string{"a", "b"}, []string{"c"})
	v.ActiveWindowID = "w1"
	c.setSession(newSessionState("other", v))
	show(c)
	if lastID(c) != "" || lastIn(c, "w0") != "" {
		t.Errorf("after: %q %q", lastID(c), lastIn(c, "w0"))
	}
}

// prefix ; through bind and list-keys: list-keys shows the key as ;, and
// bind \; typed at the prompt binds ; (here unbound
// first, then bound again).
func TestLastPaneSemicolonKey(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.w, c.h = 80, 24
	if err := run(t, c, "list-keys -T prefix"); err != nil {
		t.Fatal(err)
	}
	h := openedHelp(t, c)
	var lines []string
	for _, l := range h.lines {
		if strings.Contains(l.text, "last-") {
			lines = append(lines, l.key+" | "+l.text)
		}
	}
	// As trex lists every binding (C-b , and the like), and as tmux's
	// list-keys -N shows it; tmux's list-keys writes bind-key -T prefix \;.
	if want := []string{"C-b ; | last-pane", "C-b l | last-window"}; !slices.Equal(lines, want) {
		t.Errorf("list-keys: %q, want %q", lines, want)
	}
	press(c, "q")
	mustRun(t, c, `unbind \;`)
	if b := c.tables.Find("prefix").Lookup(";"); b != nil {
		t.Errorf("unbind: still %+v", b)
	}
	mustRun(t, c, `bind \; last-pane`)
	if b := c.tables.Find("prefix").Lookup(";"); b == nil || b.Cmds.String() != "last-pane" {
		t.Errorf("bind: %+v", b)
	}
	withLast(c)
	rec := c.link.(*fakeLink)
	rec.calls = nil
	press(c, "C-b", ";")
	if got := viewCallsOf(rec.calls); !slices.Equal(got, []string{"session.focus_block b2"}) {
		t.Errorf("prefix ; after bind: sent %v", got)
	}
}

// A command after another in a list sees the stacks of the view the
// first one made: the tracking is updated as the view is installed,
// before the rest of the list runs (installView). At w0 with w1 the
// last window, and b0 focused in w0.
func TestLastAfterViewInList(t *testing.T) {
	for _, tc := range []struct {
		line          string
		active, focus string
	}{
		{"select-window -t 2 ; last-window", "w0", "b0"},
		{"select-window -t 2 ; select-window -t !", "w0", "b0"},
		{"last-window ; last-window", "w0", "b0"},
		{"select-pane -t .1 ; last-pane", "w0", "b0"},
		{"select-pane -t .1 ; select-pane -t !", "w0", "b0"},
		{"select-pane -t .1 ; last-pane ; last-pane", "w0", "b2"},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, _, _ := lastClient(t)
			send(t, c, "ctrl+b", "1")
			settle(time.Second)
			send(t, c, "ctrl+b", "0")
			settle(time.Second)
			if err := runOnLoop(t, c, SrcKey, tc.line); err != nil {
				t.Errorf("%s: %v", tc.line, err)
			}
			settle(time.Second)
			onLoop(t, c, func() {
				if c.message != "" {
					t.Errorf("%s: message %q", tc.line, c.message)
				}
			})
			if s := stateOf(t, c); s.active != tc.active || s.focused != tc.focus {
				t.Errorf("%s: %+v, want %s and %s", tc.line, s, tc.active, tc.focus)
			}
		})
	}
}

// A click on another pane is tracked, and so is another client's focus
// change in a window that isn't active.
func TestLastPaneOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := lastClient(t)
		c.inputCh <- uv.MouseClickEvent{X: 30, Y: 3, Button: uv.MouseLeft}
		c.inputCh <- uv.MouseReleaseEvent{X: 30, Y: 3, Button: uv.MouseLeft}
		settle(time.Second)
		if s := stateOf(t, c); s.focused != "b2" || s.lastPane != "b0" {
			t.Errorf("after a click on b2: %+v", s)
		}
		send(t, c, "ctrl+b", "1")
		settle(time.Second)
		f.mu.Lock()
		f.layout.Windows[0].FocusedBlockID = "b0" // another client, in w0, not active here
		f.changed()
		f.mu.Unlock()
		settle(time.Second)
		var last string
		onLoop(t, c, func() { last = lastIn(c, "w0") })
		if last != "b2" {
			t.Errorf("w0's last pane after another client focused b0 there: %q, want b2", last)
		}
		send(t, c, "ctrl+b", "0")
		settle(time.Second)
		send(t, c, "ctrl+b", ";")
		settle(time.Second)
		if s := stateOf(t, c); s.active != "w0" || s.focused != "b2" || s.lastPane != "b0" {
			t.Errorf("prefix ; in w0: %+v", s)
		}
	})
}

// Random view sequences (fixed seeds): windows opening and closing,
// current or not, switches, splits, focus changes in any window, panes
// closing and moving between windows, a window with no focused block,
// reordering, and no windows then windows again. After each view: the
// stacks hold only live IDs, once each, never the current window or a
// window's focused block, no more than there are; and the last window
// (pane) is the one current (focused) before, when it changed and that
// one is still there.
func TestTrackProperty(t *testing.T) {
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 18))
		c, _ := testClient(t, "ctrl+b")
		c.track = focusTrack{}
		v := &rex.View{}
		c.installView(v)
		nw, nb := 0, 0
		newBlock := func() string { nb++; return fmt.Sprintf("b%d", nb) }
		newWindow := func() {
			nw++
			b := newBlock()
			v.Windows = append(v.Windows, rex.Window{WindowID: fmt.Sprintf("w%d", nw), FocusedBlockID: b,
				Layers: []rex.Layer{{Kind: "tiled", Blocks: []rex.Block{{BlockID: b}}}}})
		}
		blocksOf := func(w *rex.Window) *[]rex.Block { return &w.Layers[0].Blocks }
		pick := func() *rex.Window {
			if len(v.Windows) == 0 {
				return nil
			}
			return &v.Windows[r.IntN(len(v.Windows))]
		}
		closeWindow := func(i int) {
			id := v.Windows[i].WindowID
			v.Windows = slices.Delete(v.Windows, i, i+1)
			if v.ActiveWindowID == id {
				v.ActiveWindowID = ""
				if len(v.Windows) > 0 {
					v.ActiveWindowID = v.Windows[r.IntN(len(v.Windows))].WindowID
				}
			}
		}
		for step := range 40 {
			prevActive := v.ActiveWindowID
			prevFocus := map[string]string{}
			for _, w := range v.Windows {
				prevFocus[w.WindowID] = w.FocusedBlockID
			}
			switch op := r.IntN(11); {
			case op == 0 || len(v.Windows) == 0:
				newWindow()
				if r.IntN(2) == 0 || v.ActiveWindowID == "" {
					v.ActiveWindowID = v.Windows[len(v.Windows)-1].WindowID
				}
			case op == 1:
				closeWindow(r.IntN(len(v.Windows)))
			case op == 2:
				v.ActiveWindowID = pick().WindowID
			case op == 3: // a split, focused or not
				w := pick()
				b := newBlock()
				*blocksOf(w) = append(*blocksOf(w), rex.Block{BlockID: b})
				if r.IntN(2) == 0 {
					w.FocusedBlockID = b
				}
			case op == 4 || op == 5: // a focus change, in any window
				w := pick()
				bs := *blocksOf(w)
				w.FocusedBlockID = bs[r.IntN(len(bs))].BlockID
			case op == 6: // a pane closes
				i := r.IntN(len(v.Windows))
				w := &v.Windows[i]
				bs := blocksOf(w)
				if len(*bs) == 1 {
					closeWindow(i)
					break
				}
				j := r.IntN(len(*bs))
				gone := (*bs)[j].BlockID
				*bs = slices.Delete(*bs, j, j+1)
				if w.FocusedBlockID == gone {
					w.FocusedBlockID = (*bs)[r.IntN(len(*bs))].BlockID
				}
			case op == 7: // a pane moves to another window
				from, to := pick(), pick()
				bs := blocksOf(from)
				if from == to || len(*bs) == 1 {
					break
				}
				j := r.IntN(len(*bs))
				b := (*bs)[j]
				*bs = slices.Delete(*bs, j, j+1)
				if from.FocusedBlockID == b.BlockID {
					from.FocusedBlockID = (*bs)[0].BlockID
				}
				*blocksOf(to) = append(*blocksOf(to), b)
				if r.IntN(2) == 0 {
					to.FocusedBlockID = b.BlockID
				}
			case op == 8:
				pick().FocusedBlockID = ""
			case op == 9:
				r.Shuffle(len(v.Windows), func(i, j int) { v.Windows[i], v.Windows[j] = v.Windows[j], v.Windows[i] })
			case op == 10:
				if r.IntN(4) == 0 {
					v.Windows, v.ActiveWindowID = nil, ""
				}
			}
			c.installView(v)
			fail := func(format string, args ...any) {
				t.Helper()
				t.Fatalf("seed %d step %d: "+format+"\nstack %v panes %v active %s", append(append([]any{seed, step}, args...), c.track.windows, c.track.panes, v.ActiveWindowID)...)
			}
			live := map[string]*rex.Window{}
			for i := range v.Windows {
				live[v.Windows[i].WindowID] = &v.Windows[i]
			}
			seen := map[string]bool{}
			for _, id := range c.track.windows {
				if live[id] == nil || seen[id] || id == v.ActiveWindowID {
					fail("window stack entry %s: dead, repeated or current", id)
				}
				seen[id] = true
			}
			if len(c.track.windows) > max(len(v.Windows)-1, 0) {
				fail("window stack longer than the windows")
			}
			for id, ps := range c.track.panes {
				w := live[id]
				if w == nil || len(ps) == 0 {
					fail("pane stack of %s: dead window or empty", id)
				}
				seen := map[string]bool{}
				for _, b := range ps {
					if !slices.ContainsFunc(*blocksOf(w), func(x rex.Block) bool { return x.BlockID == b }) || seen[b] || b == w.FocusedBlockID {
						fail("pane stack of %s: %s dead, elsewhere, repeated or focused", id, b)
					}
					seen[b] = true
				}
				if len(ps) > len(*blocksOf(w)) {
					fail("pane stack of %s longer than its blocks", id)
				}
			}
			if a := v.ActiveWindowID; a != prevActive && prevActive != "" && live[prevActive] != nil {
				if got := lastID(c); got != prevActive {
					fail("last window %q, want %s, the one current before", got, prevActive)
				}
			}
			for id, w := range live {
				p, ok := prevFocus[id]
				if ok && p != "" && p != w.FocusedBlockID && slices.ContainsFunc(*blocksOf(w), func(x rex.Block) bool { return x.BlockID == p }) {
					if got := c.lastPane(w); got != p {
						fail("last pane of %s %q, want %s, the one focused before", id, got, p)
					}
				}
			}
		}
	}
}

// A switch made while the connection is down (another client's) is
// tracked from the view the reconnect brings, before anything else.
func TestLastSwitchWhileDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := lastClient(t)
		l.drop()
		f.setActive("w2")
		settle(time.Minute)
		if s := stateOf(t, c); s.active != "w2" || s.last != "w0" {
			t.Errorf("after the reconnect: %+v, want w2 active, w0 last", s)
		}
	})
}

// tmux's fallback for last-pane with no last pane: in a window of exactly
// two panes (floating ones counted), the other; with three, or one, the
// error. -Z keeps the zoom on it; in a list the second goes back.
func TestLastPaneTwoPanes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		blocks []string
		line   string
		zoom   bool
		want   []call
		err    string
	}{
		{"two", []string{"a", "b"}, "last-pane", false, []call{focusCall("b")}, ""},
		{"two, -Z zoomed", []string{"a", "b"}, "last-pane -Z", true, []call{{"session.zoom_block", `{"block_id":"b","session_id":"sess","zoom":true}`}}, ""},
		{"two, select-pane -l -t", []string{"a", "b"}, "select-pane -l -t :0.1", false, []call{focusCall("b")}, ""},
		{"three", []string{"a", "b", "c"}, "last-pane", false, nil, "no last pane"},
		{"one", []string{"a"}, "last-pane", false, nil, "no last pane"},
		{"two, ! target", []string{"a", "b"}, "select-pane -t !", false, nil, "can't find pane: !"},
		{"two, none focused", []string{"a", "b"}, "last-pane", false, nil, "no last pane"},
	} {
		c := trackClient(t, tc.blocks)
		if tc.name == "two, none focused" { // as at attach: nothing tracked yet
			c.view.Windows[0].FocusedBlockID = ""
			c.track = focusTrack{}
			show(c)
		}
		if tc.zoom {
			c.view.Windows[0].TiledZoomedBlockID, c.view.Windows[0].ZoomedBlockID = "a", "a"
			show(c)
		}
		rec := c.link.(*fakeLink)
		rec.calls = nil
		err := runCmd(c, SrcKey, tc.line)
		if msg := errText(err); msg != tc.err {
			t.Errorf("%s: error %q, want %q", tc.name, msg, tc.err)
		}
		checkCalls(t, tc.name, rec.calls, tc.want...)
	}
	// One tiled pane and one floating: two panes.
	c := trackClient(t, []string{"a"})
	w := &c.view.Windows[0]
	w.Layers = append(w.Layers, rex.Layer{Kind: "floating", Blocks: []rex.Block{{BlockID: "f"}}})
	c.panes["f"] = &paneState{}
	show(c)
	rec := c.link.(*fakeLink)
	rec.calls = nil
	if err := runCmd(c, SrcKey, "last-pane"); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "tiled and floating", rec.calls, focusCall("f"))
}

// In a list at attach: last-pane ; last-pane goes to the other pane and
// back, the second seeing the first's view.
func TestLastPaneTwoPanesInList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := lastClient(t)
		if err := runOnLoop(t, c, SrcKey, "last-pane ; last-pane"); err != nil {
			t.Fatal(err)
		}
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.focus_block b2", "session.focus_block b0"}) {
			t.Errorf("sent %v", got)
		}
		if s := stateOf(t, c); s.focused != "b0" || s.lastPane != "b2" {
			t.Errorf("%+v", s)
		}
	})
}

// With base-index 1 the window numbers move, but the last window and its
// ! target are by ID: unaffected. The status line numbers from 1 and
// marks the last window.
func TestLastWithBaseIndex(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	c.w = 60
	mustRun(t, c, "set -g base-index 1")
	withLast(c)
	for _, tc := range []struct{ line, want string }{
		{"last-window", "session.focus_window w1"},
		{"select-window -t !", "session.focus_window w1"},
		{"select-window -t {last}", "session.focus_window w1"},
		{"select-window -t 2", "session.focus_window w1"},
		{"select-window -l", "session.focus_window w1"},
	} {
		rec.calls = nil
		if err := runCmd(c, SrcKey, tc.line); err != nil {
			t.Errorf("%s: %v", tc.line, err)
		}
		if got := viewCallsOf(rec.calls); !slices.Equal(got, []string{tc.want}) {
			t.Errorf("%s: sent %v, want %s", tc.line, got, tc.want)
		}
	}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimRight(rowText(f, f.H-1), " "), "[work] 1:one* 2:zsh-"; got != want {
		t.Errorf("status %q, want %q", got, want)
	}
}
