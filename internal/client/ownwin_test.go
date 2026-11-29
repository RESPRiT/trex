package client

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

// next-window and previous-window are local now (ownwin.go). Tests of the
// machinery of view-changing calls (claims at the view a call made,
// lists waiting for it) used them as their example of a call; they use
// these instead:
//
//   - test-next-window and test-previous-window send what next-window
//     and previous-window used to (session.focus_next_window and
//     session.focus_previous_window, wrapping), and nothing else;
//   - test-switch-next and test-switch-prev send the same, and show the
//     window the server will make active, as a command that switches
//     windows through the server does (a focus or split on another
//     window's pane, which trex follows when it sends it).
//
// switchKeys binds prefix n and p to the second pair, for tests that
// press them.
func init() {
	for _, d := range []struct {
		name, method string
		step         int
		follow       bool
	}{
		{"test-next-window", "session.focus_next_window", 1, false},
		{"test-previous-window", "session.focus_previous_window", -1, false},
		{"test-switch-next", "session.focus_next_window", 1, true},
		{"test-switch-prev", "session.focus_previous_window", -1, true},
	} {
		commands.Register(command.Spec{Name: d.name, ViewChanging: true}, func(x *Ctx, _ *command.Args) error {
			p := map[string]any{"session_id": x.c.session, "wrap": true}
			if !d.follow {
				x.goView(d.method, p)
				return nil
			}
			followStep(x, d.step)
			x.goView(d.method, p)
			return nil
		})
	}
}

// followStep shows the window step places after trex's (followWindow),
// as a command switching windows through the server does; followNext is
// one place on.
func followStep(x *Ctx, step int) {
	if ws := x.c.view.Windows; len(ws) > 0 {
		if i := windowIndex(ws, x.c.win); i >= 0 {
			x.followWindow(ws[wrap(i, step, len(ws))].WindowID)
		}
	}
}

func followNext(x *Ctx) { followStep(x, 1) }

// switchKeys is a loopClient setup binding prefix n and p to
// test-switch-next and test-switch-prev.
func switchKeys(f *fakeRex) {
	mustBind(f.t, f.c, "prefix", "n", "test-switch-next")
	mustBind(f.t, f.c, "prefix", "p", "test-switch-prev")
}

// Tests of trex's own current window (ownwin.go): another client's
// window change doesn't move it; a window change in trex is local; the
// session's active window becomes trex's (an assert, session.focus_window)
// before each call the server applies to the session's active window or
// its focused block, and before typed and clicked input, and never before
// a call that names its window or block; a window closed by another
// client is replaced by the one tmux picks.

// ownClient is lastClient (three windows w0 b0 b2, w1 b1, w2 b3; pane
// calls modelled; the mouse on) with the calls so far cleared.
func ownClient(t *testing.T) (*Client, *fakeRex, *fakeLink) {
	t.Helper()
	c, f, l := lastClient(t)
	l.sent()
	return c, f, l
}

// winState is trex's window, its idea of the session's, and the
// session's active window on the fake server.
type winState struct{ own, sess, server string }

func winOf(t *testing.T, c *Client, f *fakeRex) winState {
	t.Helper()
	var s winState
	onLoop(t, c, func() { s.own, s.sess = c.win, c.sessWin })
	f.mu.Lock()
	s.server = f.layout.ActiveWindowID
	f.mu.Unlock()
	return s
}

// focusWindows is the window IDs of the session.focus_window calls
// among calls, in order.
func focusWindows(calls []call) []string {
	var out []string
	for _, cl := range calls {
		if cl.Method == "session.focus_window" {
			_, v, _ := strings.Cut(cl.Payload, `"window_id":"`)
			id, _, _ := strings.Cut(v, `"`)
			out = append(out, id)
		}
	}
	return out
}

// methodsBut is the methods of calls but the claims and resizes.
func methodsBut(calls []call) []string {
	var out []string
	for _, cl := range calls {
		switch cl.Method {
		case "session.own_block", "com.superlogical.terminal.resize", "session.view":
			continue
		}
		out = append(out, cl.Method)
	}
	return out
}

// Another client's switch changes what the session shows, not what trex
// shows: the layout, the status line's current window, the targets.
// Views that come after (a touch, a reconnect's) keep it too.
func TestOwnWindowIgnoresOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := ownClient(t)
		f.setActive("w2") // another client
		settle(time.Second)
		if s := winOf(t, c, f); s != (winState{"w0", "w2", "w2"}) {
			t.Errorf("after another client's switch: %+v", s)
		}
		onLoop(t, c, func() {
			if c.layWin != "w0" || c.focused() != "b0" {
				t.Errorf("shown: layout of %s, focused %s", c.layWin, c.focused())
			}
			m := c.statusModel()
			if !m.Windows[0].Active || m.Windows[2].Active {
				t.Errorf("status line: %+v", m.Windows)
			}
			if lastID(c) != "" {
				t.Errorf("another client's switch pushed %q as the last window", lastID(c))
			}
		})
		f.touch()
		settle(time.Second)
		f.setActive("w1")
		settle(time.Second)
		if s := winOf(t, c, f); s.own != "w0" {
			t.Errorf("after more views: %+v", s)
		}
		// A reconnect's view keeps it as well.
		l.drop()
		settle(10 * time.Second)
		if s := winOf(t, c, f); s.own != "w0" {
			t.Errorf("after a reconnect: %+v", s)
		}
	})
}

// Selecting a window in trex makes no call: the session stays where it
// was, and nothing asserts until the user types. Under window-size
// latest it takes the window's panes, as use does.
func TestOwnWindowSelectIsLocal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := ownClient(t)
		f.setOwner("b3", "other")
		settle(time.Second)
		l.sent()
		for _, keys := range [][]string{{"ctrl+b", "2"}, {"ctrl+b", "n"}, {"ctrl+b", "p"}, {"ctrl+b", "l"}, {"ctrl+b", "l"}} {
			send(t, c, keys...)
			settle(time.Second)
		}
		calls := l.sent()
		if fw := focusWindows(calls); len(fw) != 0 {
			t.Errorf("window changes sent focus calls: %v", fw)
		}
		if s := winOf(t, c, f); s != (winState{"w2", "w0", "w0"}) {
			t.Errorf("after 2 n p l l: %+v, want w2 shown, the session on w0", s)
		}
		if !slices.ContainsFunc(calls, func(cl call) bool {
			return cl.Method == "session.own_block" && strings.Contains(cl.Payload, `"b3"`) && strings.Contains(cl.Payload, `"take"`)
		}) {
			t.Errorf("selecting w2 didn't take its pane: %v", calls)
		}
		// The status line's flags: w2 current, w0 (before 2: l went
		// w0 <- w2 -> w0 -> w2) the last one.
		onLoop(t, c, func() {
			if lastID(c) != "w0" {
				t.Errorf("last window %q, want w0", lastID(c))
			}
		})
	})
}

// A key typed while the session shows another window first makes trex's
// window the session's, on the same connection, then sends the key; the
// next key sends no second assert.
func TestOwnWindowAssertBeforeKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := ownClient(t)
		f.setActive("w2")
		settle(time.Second)
		l.sent()
		send(t, c, "x")
		settle(time.Second)
		send(t, c, "y")
		settle(time.Second)
		got := methodsBut(l.sent())
		want := []string{"session.focus_window", "client.key", "client.key"}
		if !slices.Equal(got, want) {
			t.Errorf("calls %v, want %v", got, want)
		}
		if s := winOf(t, c, f); s != (winState{"w0", "w0", "w0"}) {
			t.Errorf("after typing: %+v", s)
		}
		// With the session on trex's window already, no assert.
		send(t, c, "z")
		settle(time.Second)
		if got := methodsBut(l.sent()); !slices.Equal(got, []string{"client.key"}) {
			t.Errorf("on its own window: %v", got)
		}
	})
}

// Each call the server applies to the session's active window or its
// focused block asserts first; a call that names its window or block
// doesn't.
func TestOwnWindowAssertClasses(t *testing.T) {
	asserted := []struct{ name, line, method string }{
		{"select-pane -R", "select-pane -R", "session.focus_direction"},
		{"select-pane -t :.+", "select-pane -t :.+", "session.focus_next_pane"},
		{"swap-pane -D", "swap-pane -D", "session.swap_blocks"},
		{"send-prefix", "send-prefix", "client.key"},
	}
	for _, tc := range asserted {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := ownClient(t)
				f.setActive("w2")
				settle(time.Second)
				l.sent()
				if err := runOnLoop(t, c, SrcKey, tc.line); err != nil {
					t.Fatal(err)
				}
				settle(time.Second)
				got := methodsBut(l.sent())
				if len(got) < 2 || got[0] != "session.focus_window" || got[1] != tc.method {
					t.Errorf("calls %v, want session.focus_window then %s", got, tc.method)
				}
			})
		})
	}
	explicit := []struct{ name, line, method string }{
		{"split-window", "split-window", "session.new_split"},
		{"kill-pane", "kill-pane -t :.1", "block.close"},
		{"resize-pane -Z", "resize-pane -Z", "session.zoom_block"},
		{"kill-window", "kill-window -t :1", "session.close_window"},
		{"rename-window", "rename-window x", "session.set_window_label"},
		{"new-window", "new-window", "session.new_window"},
		{"move-window", "move-window -d -t :2", "session.move_window"},
	}
	for _, tc := range explicit {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := ownClient(t)
				f.setActive("w2")
				settle(time.Second)
				l.sent()
				if err := runOnLoop(t, c, SrcKey, tc.line); err != nil {
					t.Fatal(err)
				}
				settle(time.Second)
				calls := l.sent()
				if fw := focusWindows(calls); len(fw) != 0 {
					t.Errorf("focus calls %v before %s", fw, tc.method)
				}
				if !slices.Contains(methodsBut(calls), tc.method) {
					t.Errorf("no %s: %v", tc.method, calls)
				}
			})
		})
	}
}

// A paste asserts, as typing does; a click on the focused pane focuses
// it again, which makes its window the session's.
func TestOwnWindowAssertPasteAndClick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := ownClient(t)
		f.setActive("w2")
		settle(time.Second)
		l.sent()
		c.inputCh <- uv.PasteEvent{Content: "hi"}
		settle(time.Second)
		if got := methodsBut(l.sent()); !slices.Equal(got, []string{"session.focus_window", "block.event"}) {
			t.Errorf("paste: %v", got)
		}
		f.setActive("w2")
		settle(time.Second)
		l.sent()
		// A click on b0, the focused pane (left half): the default binding's
		// select-pane -t = focuses it, though it is focused, as the
		// session shows another window.
		c.inputCh <- uv.MouseClickEvent{X: 2, Y: 2, Button: uv.MouseLeft}
		c.inputCh <- uv.MouseReleaseEvent{X: 2, Y: 2, Button: uv.MouseLeft}
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.focus_block b0"}) {
			t.Errorf("click on the focused pane: %v, want session.focus_block b0", got)
		}
		if s := winOf(t, c, f); s.server != "w0" {
			t.Errorf("after the click: %+v", s)
		}
	})
}

// A command right after a window change in one list acts in trex's new
// window, though the session shows another: the split, the kill and the
// key all land in window 2.
func TestOwnWindowListAfterSelect(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []string
	}{
		{"select-window -t :2 ; split-window", []string{"session.new_split b3"}},
		{"select-window -t :2 ; kill-pane", []string{"block.close b3"}},
		{"select-window -t :2 ; send-prefix", []string{"session.focus_window w2"}},
	} {
		t.Run(tc.line, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := ownClient(t)
				f.setActive("w1")
				settle(time.Second)
				l.sent()
				if err := runOnLoop(t, c, SrcKey, tc.line); err != nil {
					t.Fatal(err)
				}
				settle(time.Second)
				calls := l.sent()
				if got := viewCallsOf(calls); !slices.Equal(got, tc.want) {
					t.Errorf("calls %v, want %v", got, tc.want)
				}
				if strings.Contains(tc.line, "send-prefix") {
					if got := methodsBut(calls); !slices.Equal(got, []string{"session.focus_window", "client.key"}) {
						t.Errorf("send-prefix: %v", got)
					}
				}
				if s := winOf(t, c, f); strings.Contains(tc.line, "send-prefix") && s.server != "w2" {
					t.Errorf("the session after: %+v, want w2", s)
				}
			})
		})
	}
}

// A window closed by another client: trex shows the last window if it
// has one, else the window before it, wrapping to the last one, as
// tmux (measured).
func TestOwnWindowClosedByOther(t *testing.T) {
	t.Run("last window", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, f, _ := ownClient(t)
			send(t, c, "ctrl+b", "2")
			settle(time.Second)
			send(t, c, "ctrl+b", "1")
			settle(time.Second) // w1 shown, stack w2 w0
			f.closeWindow("w1")
			settle(time.Second)
			if s := winOf(t, c, f); s.own != "w2" {
				t.Errorf("shown %+v, want w2 (the last window)", s)
			}
			onLoop(t, c, func() {
				if lastID(c) != "w0" {
					t.Errorf("last %q, want w0", lastID(c))
				}
			})
		})
	})
	for _, tc := range []struct{ name, shown, want string }{
		{"no last, middle", "w1", "w0"},
		{"no last, first", "w0", "w2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, _ := ownClient(t)
				onLoop(t, c, func() {
					c.showWin(tc.shown)
					c.track.windows = nil
					c.applyView()
				})
				f.setActive("w2")
				f.closeWindow(tc.shown)
				settle(time.Second)
				if s := winOf(t, c, f); s.own != tc.want {
					t.Errorf("shown %+v, want %s", s, tc.want)
				}
			})
		})
	}
}

// new-window shows the window the server's answer names.
func TestOwnWindowNewWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := ownClient(t)
		f.setActive("w2")
		settle(time.Second)
		send(t, c, "ctrl+b", "c")
		settle(time.Second)
		s := winOf(t, c, f)
		if !strings.HasPrefix(s.own, "nw") || s.server != s.own {
			t.Errorf("after prefix c: %+v", s)
		}
		onLoop(t, c, func() {
			if lastID(c) != "w0" {
				t.Errorf("last %q, want w0", lastID(c))
			}
		})
	})
}

// A new window not yet in a view becomes trex's once a view holds it,
// unless the user has moved on; one a view at its revision lacks is
// forgotten.
func TestOwnWindowNewWindowPending(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	x := c.newCtx(SrcKey)
	x.newWindowMade([]byte(`{"window_id":"w9","revision":5}`), nil)
	if c.win != "w0" || c.newWin.id != "w9" {
		t.Fatalf("win %s, newWin %+v", c.win, c.newWin)
	}
	v := testView()
	v.Revision = 5
	v.Windows = append(v.Windows, rex.Window{WindowID: "w9", FocusedBlockID: "b9", Layers: []rex.Layer{{
		Kind: "tiled", Layout: &rex.Node{BlockID: "b9"}, Blocks: []rex.Block{{BlockID: "b9"}}}}})
	c.installView(v)
	if c.win != "w9" || c.newWin.id != "" {
		t.Errorf("after its view: win %s, newWin %+v", c.win, c.newWin)
	}

	c, _ = testClient(t, "ctrl+b")
	x = c.newCtx(SrcKey)
	x.newWindowMade([]byte(`{"window_id":"w9","revision":5}`), nil)
	x.selectWindow("w1") // moved on before the view
	v = testView()
	v.Revision = 6
	v.Windows = append(v.Windows, rex.Window{WindowID: "w9"})
	c.installView(v)
	if c.win != "w1" {
		t.Errorf("moved on: win %s, want w1", c.win)
	}

	c, _ = testClient(t, "ctrl+b")
	c.newCtx(SrcKey).newWindowMade([]byte(`{"window_id":"w9","revision":5}`), nil)
	v = testView()
	v.Revision = 5
	c.installView(v)
	if c.win != "w0" || c.newWin.id != "" {
		t.Errorf("gone at once: win %s, newWin %+v", c.win, c.newWin)
	}
}

// A switch to another session shows that session's active window;
// leaving made trex's window (w2) the session's, so a switch back starts
// from it; a -t window in the session is selected locally.
func TestOwnWindowSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, paneCalls, threeWindows, func(f *fakeRex) {
			other := rex.View{Revision: 3, Label: "other", ActiveWindowID: "x1", Windows: []rex.Window{
				{WindowID: "x0", FocusedBlockID: "y0", Layers: []rex.Layer{{Kind: "tiled", Layout: &rex.Node{BlockID: "y0"}, Blocks: []rex.Block{{BlockID: "y0"}}}}},
				{WindowID: "x1", FocusedBlockID: "y1", Layers: []rex.Layer{{Kind: "tiled", Layout: &rex.Node{BlockID: "y1"}, Blocks: []rex.Block{{BlockID: "y1"}}}}},
			}}
			f.otherSessions = map[string]rex.View{"sess2": other}
			f.sessions = []rex.SessionInfo{{SessionID: "sess", Label: "work"}, {SessionID: "sess2", Label: "other"}}
		})
		startLoop(t, c)
		settle(time.Second)
		send(t, c, "ctrl+b", "2")
		settle(time.Second)
		l.sent()
		if err := runOnLoop(t, c, SrcKey, "switch-client -t other"); err != nil {
			t.Fatal(err)
		}
		settle(time.Second)
		onLoop(t, c, func() {
			if c.session != "sess2" || c.win != "x1" || c.layWin != "x1" {
				t.Errorf("after the switch: session %s, win %s, layout %s", c.session, c.win, c.layWin)
			}
		})
		if err := runOnLoop(t, c, SrcKey, "switch-client -t work:1"); err != nil {
			t.Fatal(err)
		}
		settle(time.Second)
		if s := winOf(t, c, f); s.own != "w1" || s.server != "w2" {
			t.Errorf("switch back to work:1: %+v, want w1 shown, the session on w2", s)
		}
		if fw := focusWindows(l.sent()); !slices.Equal(fw, []string{"w2"}) {
			t.Errorf("focus calls: %v, want w2's as trex left work", fw)
		}
	})
}

// Another client emptying the session still ends trex, whichever window
// trex showed (sessionEmptied).
func TestOwnWindowEmptied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := loopClient(t, paneCalls, threeWindows)
		_, finished := startLoop(t, c)
		settle(time.Second)
		send(t, c, "ctrl+b", "1")
		settle(time.Second)
		f.closeWindows()
		settle(time.Second)
		if err, ended := finished(); !ended || err != ErrExited {
			t.Errorf("ended %v with %v, want ErrExited", ended, err)
		}
	})
}

// A Rex Lua action asserts first; a window it switches the session to
// becomes trex's (followAction), and one it doesn't leaves trex's alone.
func TestOwnWindowLuaAction(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	c.sessWin = "w1" // another client's switch
	x := c.newCtx(SrcKey)
	x.runRexAction(rexBinding{Action: "flip"})
	pump(c) // the answer, then its then
	got := methodsBut(rec.sent())
	if len(got) < 2 || got[0] != "session.focus_window" || got[1] != "client.action" {
		t.Errorf("calls %v, want session.focus_window then client.action", got)
	}
	// testClient's link answers {} at once, and the fetch it sent has no
	// server: stand in for its answer, showing w1 active.
	if c.actionFollow.seq == 0 || c.actionFollow.from != "w0" {
		t.Fatalf("actionFollow %+v", c.actionFollow)
	}
	v := testView()
	v.Revision = 2
	v.ActiveWindowID = "w1"
	c.installView(v)
	c.viewSeq = c.actionFollow.seq
	if !c.actionFollowed() || c.win != "w1" {
		t.Errorf("after the action's view: win %s", c.win)
	}
}

// A followed call the server refuses changes nothing on the server: the
// next key asserts, and trex goes back to the window it showed. A split
// in trex's window (no window change) refused with the session on
// another window; a focus on another window's pane refused.
func TestOwnWindowFollowRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := ownClient(t)
		f.setActive("w2")
		settle(time.Second)
		l.mu.Lock()
		l.refuse["session.new_split"] = &rex.APIError{Code: "conflict", Message: "full", Status: 409}
		l.mu.Unlock()
		runOnLoop(t, c, SrcKey, "split-window")
		settle(time.Second)
		if s := winOf(t, c, f); s.own != "w0" || s.sess == "w0" || s.server != "w2" {
			t.Errorf("after the refused split: %+v, want w0 shown and the session's window unknown", s)
		}
		l.sent()
		send(t, c, "x")
		settle(time.Second)
		if got := methodsBut(l.sent()); !slices.Equal(got, []string{"session.focus_window", "client.key"}) {
			t.Errorf("the key after: %v, want w0 asserted first", got)
		}
		if s := winOf(t, c, f); s.server != "w0" {
			t.Errorf("the session after the key: %+v", s)
		}

		l.mu.Lock()
		l.refuse["session.focus_block"] = &rex.APIError{Code: "not_found", Message: "gone", Status: 404}
		l.mu.Unlock()
		send(t, c, "ctrl+b", "1")
		settle(time.Second)
		send(t, c, "ctrl+b", "0")
		settle(time.Second) // w0 shown, w1 the last window
		runOnLoop(t, c, SrcKey, "select-pane -t :2.0")
		settle(time.Second)
		if s := winOf(t, c, f); s.own != "w0" || s.sess == "w0" {
			t.Errorf("after the refused focus: %+v, want w0 shown and the session's window unknown", s)
		}
		onLoop(t, c, func() {
			if lastID(c) != "w1" {
				t.Errorf("last window %q, want w1 as before", lastID(c))
			}
		})
	})
}

// A refused followed call doesn't pull trex back once the user has
// changed window since.
func TestOwnWindowFollowRefusedMovedOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := ownClient(t)
		hold(l, "session.focus_block")
		runOnLoop(t, c, SrcKey, "select-pane -t :2.0")
		settle(time.Second)
		send(t, c, "ctrl+b", "1")
		settle(time.Second)
		l.refuseHeld(&rex.APIError{Code: "not_found", Message: "gone", Status: 404})
		settle(time.Second)
		if s := winOf(t, c, f); s.own != "w1" {
			t.Errorf("after the late refusal: %+v, want w1 kept", s)
		}
	})
}

// new-window's answer changes trex's window only: a key typed between
// the view that holds the new window and the answer asserted trex's old
// window, so the next key asserts the new one before it lands there.
func TestOwnWindowNewWindowAnswerLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := ownClient(t)
		hold(l, "session.new_window")
		send(t, c, "ctrl+b", "c")
		l.applyHeld() // the view with the new window, before the answer
		settle(time.Second)
		send(t, c, "x") // still on w0: asserts w0
		settle(time.Second)
		if s := winOf(t, c, f); s.own != "w0" || s.server != "w0" {
			t.Fatalf("before the answer: %+v", s)
		}
		l.answerHeld()
		settle(time.Second)
		s := winOf(t, c, f)
		if !strings.HasPrefix(s.own, "nw") || s.sess == s.own {
			t.Errorf("after the answer: %+v, want the new window shown, the session's still w0", s)
		}
		l.sent()
		f.keysSeen()
		send(t, c, "y")
		settle(time.Second)
		if got := methodsBut(l.sent()); !slices.Equal(got, []string{"session.focus_window", "client.key"}) {
			t.Errorf("the next key: %v, want the new window asserted first", got)
		}
		var focused string
		onLoop(t, c, func() { focused = c.focused() })
		if keys := f.keysSeen(); len(keys) != 1 || keys[0].block != focused {
			t.Errorf("keys %v, want one for %s", keys, focused)
		}
	})
}

// join-pane of the focused pane into another window shows that window;
// of a pane that isn't focused, it stays.
func TestOwnWindowJoinFollows(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	if err := runCmd(c, SrcPrompt, "join-pane -t :1"); err != nil {
		t.Fatal(err)
	}
	if c.win != "w1" || c.sessWin != "w1" {
		t.Errorf("focused pane joined: win %s, sessWin %s, want w1", c.win, c.sessWin)
	}
	c, _ = testClient(t, "ctrl+b")
	if err := runCmd(c, SrcPrompt, "join-pane -s :0.1 -t :1"); err != nil {
		t.Fatal(err)
	}
	if c.win != "w0" {
		t.Errorf("unfocused pane joined: win %s, want w0", c.win)
	}
}

// new-pane in another window shows it (its focus makes it the session's);
// with -d it doesn't.
func TestOwnWindowNewPaneFollows(t *testing.T) {
	for _, tc := range []struct{ line, want string }{{"new-pane -t 1", "w1"}, {"new-pane -d -t 1", "w0"}} {
		c, rec := testClient(t, "ctrl+b")
		c.w, c.h = 80, 24
		if err := runCmd(c, SrcPrompt, tc.line); err != nil {
			t.Fatal(err)
		}
		if c.win != tc.want || !slices.Contains(methodsOf(rec.calls), "session.new_layer") {
			t.Errorf("%s: win %s, calls %v, want %s", tc.line, c.win, rec.calls, tc.want)
		}
	}
}

// A mouse press passed straight to a program (no root binding takes it)
// makes trex's window the session's first.
func TestOwnWindowForwardedPressAsserts(t *testing.T) {
	c, rec := mouseClient(t)
	mustRun(t, c, "unbind -n MouseDown1Pane")
	c.sessWin = "w1" // another client's switch
	rec.calls = nil
	click(c, 2, 2, left, 0)
	got := methodsOf(rec.calls)
	if len(got) < 2 || got[0] != "session.focus_window" || got[1] != "block.event" {
		t.Errorf("calls %v, want session.focus_window then the press", rec.calls)
	}
}

// switch-client -t's window part counts from trex's window in the
// attached session.
func TestOwnWindowFindIn(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.win = "w1" // the session shows w0
	w, _, err := c.findIn(c.view, c.session, "+")
	if err != nil || w == nil || w.WindowID != "w0" {
		t.Errorf("+ from w1: %v, %v, want w0", w, err)
	}
}

// Bells are marked and rung by trex's window, not the session's.
func TestOwnWindowBells(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.win = "w1" // the session shows w0
	c.bell("b0")
	if !c.bells["w0"] {
		t.Errorf("a bell in w0, trex on w1: marks %v", c.bells)
	}
	mustRun(t, c, "set -g bell-action current")
	if c.bellRings(c.view.Window("w0"), "b0") || !c.bellRings(c.view.Window("w1"), "b1") {
		t.Error("bell-action current: not by trex's window")
	}
	mustRun(t, c, "set -g bell-action other")
	if !c.bellRings(c.view.Window("w0"), "b0") || c.bellRings(c.view.Window("w1"), "b1") {
		t.Error("bell-action other: not by trex's window")
	}
}

// A Lua action's view doesn't pull trex off a window it moved to since
// the action was sent, by a selection or otherwise.
func TestOwnWindowLuaActionMovedOn(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.newCtx(SrcKey).runRexAction(rexBinding{Action: "flip"})
	pump(c)
	c.newCtx(SrcKey).selectWindow("w1")
	v := testView()
	v.Revision = 2
	v.ActiveWindowID = "w0"
	c.installView(v)
	c.viewSeq = c.fetchSeq
	if c.actionFollowed() || c.win != "w1" {
		t.Errorf("after a selection: win %s, want w1", c.win)
	}
	// The guard alone: trex's window changed without a selection.
	c.actionFollow.seq, c.actionFollow.from = c.fetchSeq, "w0"
	c.win = "w1"
	v = testView()
	v.Revision = 3
	v.Windows = append(v.Windows, rex.Window{WindowID: "w2", FocusedBlockID: "b9", Layers: []rex.Layer{{
		Kind: "tiled", Layout: &rex.Node{BlockID: "b9"}, Blocks: []rex.Block{{BlockID: "b9"}}}}})
	v.ActiveWindowID = "w2" // the action switched the session
	c.installView(v)
	if c.actionFollowed() || c.win != "w1" {
		t.Errorf("trex moved meanwhile: win %s, want w1", c.win)
	}
}

// Targets relative to the current window (:., :+, :-) count from trex's
// window after another client's switch.
func TestOwnWindowTargetsAfterOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := ownClient(t)
		f.setActive("w2")
		settle(time.Second)
		onLoop(t, c, func() {
			e := c.newCtx(SrcKey).targetEnv()
			if _, b, err := findPane(e, ":."); err != nil || b != "b0" {
				t.Errorf(":.: %q, %v, want b0", b, err)
			}
			for target, want := range map[string]string{":": "w0", ":+": "w1", ":-": "w2"} {
				w, err := findWindow(e, target)
				if err != nil || w == nil || w.WindowID != want {
					t.Errorf("%s: %v, %v, want %s", target, w, err, want)
				}
			}
		})
	})
}

// focusRequests is the window IDs of the session.focus_window Calls made
// (leave's), in order.
func focusRequests(l *fakeLink) []string {
	var out []string
	for _, p := range l.requestsOf("session.focus_window") {
		_, v, _ := strings.Cut(p, `"window_id":"`)
		id, _, _ := strings.Cut(v, `"`)
		out = append(out, id)
	}
	return out
}

// Leaving by a detach makes trex's window the session's first, so the
// next attach shows it (prefix 2, prefix d, attach again: window 2); not
// when the session shows it already.
func TestOwnWindowLeaveDetach(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, paneCalls, threeWindows)
		_, finished := startLoop(t, c)
		settle(time.Second)
		send(t, c, "ctrl+b", "2")
		settle(time.Second)
		send(t, c, "ctrl+b", "d")
		settle(time.Second)
		if err, ended := finished(); !ended || err != errDetached {
			t.Fatalf("ended %v with %v", ended, err)
		}
		if got := focusRequests(l); !slices.Equal(got, []string{"w2"}) {
			t.Errorf("focus at exit %v, want w2", got)
		}
		f.mu.Lock()
		v := f.view()
		f.mu.Unlock()
		c2, _ := testClient(t, "ctrl+b")
		c2.setSession(newSessionState("sess", &v))
		if c2.win != "w2" {
			t.Errorf("attached again: %s shown, want w2", c2.win)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, paneCalls, threeWindows)
		_, finished := startLoop(t, c)
		settle(time.Second)
		send(t, c, "ctrl+b", "d")
		settle(time.Second)
		if _, ended := finished(); !ended {
			t.Fatal("not ended")
		}
		if got := focusRequests(l); len(got) != 0 {
			t.Errorf("focus at exit %v, want none (the session shows trex's window)", got)
		}
	})
}

// The focus at exit never holds leaving up past leave's bound: with no
// answer, trex closes the connection all the same.
func TestOwnWindowLeaveFocusUnanswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, paneCalls, threeWindows)
		_, finished := startLoop(t, c)
		settle(time.Second)
		l.mu.Lock()
		l.hang["session.focus_window"] = true
		l.mu.Unlock()
		send(t, c, "ctrl+b", "2")
		settle(time.Second)
		send(t, c, "ctrl+b", "d")
		settle(2 * leaveTimeout)
		if _, ended := finished(); !ended {
			t.Fatal("not ended")
		}
		if got := focusRequests(l); !slices.Equal(got, []string{"w2"}) {
			t.Errorf("focus at exit %v, want w2", got)
		}
		if closes, _ := l.closed(); closes != 1 {
			t.Errorf("connection closed %d times, want 1", closes)
		}
	})
}

// An emptied session, or a window gone from the view, gets no focus.
func TestOwnWindowLeaveFocusNone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, paneCalls, threeWindows)
		_, finished := startLoop(t, c)
		settle(time.Second)
		send(t, c, "ctrl+b", "2")
		settle(time.Second)
		f.closeWindows()
		settle(time.Second)
		if err, ended := finished(); !ended || err != ErrExited {
			t.Fatalf("ended %v with %v", ended, err)
		}
		if got := focusRequests(l); len(got) != 0 {
			t.Errorf("focus at exit %v, want none", got)
		}
	})
	c, _ := testClient(t, "ctrl+b")
	c.win = "w1"
	if p := c.leaveFocus(); p == nil {
		t.Error("w1 shown, w0 the session's: no focus")
	}
	c.win = "gone"
	if p := c.leaveFocus(); p != nil {
		t.Errorf("a window not in the view: focus %v", p)
	}
	c.win, c.emptied = "w1", true
	if p := c.leaveFocus(); p != nil {
		t.Errorf("emptied: focus %v", p)
	}
}

// A switch away makes trex's window the session's before the detach, so
// switching back shows it; with the focus unanswered, the detach goes
// after leaveTimeout all the same.
func TestOwnWindowLeaveSwitch(t *testing.T) {
	for _, held := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t, paneCalls, threeWindows, func(f *fakeRex) {
				other := rex.View{Revision: 3, Label: "other", ActiveWindowID: "x0", Windows: []rex.Window{
					{WindowID: "x0", FocusedBlockID: "y0", Layers: []rex.Layer{{Kind: "tiled", Layout: &rex.Node{BlockID: "y0"}, Blocks: []rex.Block{{BlockID: "y0"}}}}},
				}}
				f.otherSessions = map[string]rex.View{"sess2": other}
				f.sessions = []rex.SessionInfo{{SessionID: "sess", Label: "work"}, {SessionID: "sess2", Label: "other"}}
			})
			startLoop(t, c)
			settle(time.Second)
			send(t, c, "ctrl+b", "2")
			settle(time.Second)
			l.sent()
			if held {
				hold(l, "session.focus_window")
			}
			if err := runOnLoop(t, c, SrcKey, "switch-client -t other"); err != nil {
				t.Fatal(err)
			}
			settle(leaveTimeout / 2)
			var ms []string
			for _, cl := range l.sent() {
				if cl.Method == "session.focus_window" || cl.Method == "session.detach" {
					ms = append(ms, cl.Method)
				}
			}
			want := []string{"session.focus_window", "session.detach"}
			if held {
				if !slices.Equal(ms, want[:1]) {
					t.Errorf("held, before leaveTimeout: %v, want only the focus", ms)
				}
				settle(leaveTimeout)
				for _, cl := range l.sent() {
					if cl.Method == "session.detach" {
						ms = append(ms, cl.Method)
					}
				}
				l.mu.Lock()
				l.held, l.holdView = nil, map[string]bool{}
				l.mu.Unlock()
				f.setActive("w2") // what the held focus would have done
			}
			if !slices.Equal(ms, want) {
				t.Errorf("leaving: %v, want %v", ms, want)
			}
			if err := runOnLoop(t, c, SrcKey, "switch-client -t work"); err != nil {
				t.Fatal(err)
			}
			settle(time.Second)
			onLoop(t, c, func() {
				if c.session != "sess" || c.win != "w2" {
					t.Errorf("back in %s: %s shown, want w2", c.session, c.win)
				}
			})
		})
	}
}
