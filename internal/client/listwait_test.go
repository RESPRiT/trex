package client

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

// Tests of a list waiting for the view (waitView), on the fake server
// with paneCalls on, so that block.close, focus and zoom change its view.

func paneCalls(f *fakeRex) { f.paneCalls = true }

// viewCalls is the view-changing calls among calls, as "method arg":
// the block or window each names, so that a test can say what each
// command acted on.
func viewCallsOf(calls []call) []string {
	var out []string
	for _, cl := range calls {
		switch cl.Method {
		case "session.own_block", "com.superlogical.terminal.resize", "client.key", "block.event":
			continue
		}
		arg := ""
		for _, k := range []string{"anchor_id", "block_id", "window_id"} {
			if _, v, ok := strings.Cut(cl.Payload, `"`+k+`":"`); ok {
				arg, _, _ = strings.Cut(v, `"`)
				break
			}
		}
		out = append(out, strings.TrimSpace(cl.Method+" "+arg))
	}
	return out
}

// refuseHeld answers the calls holdView held, unapplied, with err: to
// AsyncErrs and their thens, as the server's refusal.
func (l *fakeLink) refuseHeld(err error) {
	l.mu.Lock()
	held := l.held
	l.held, l.holdView = nil, map[string]bool{}
	l.mu.Unlock()
	for _, tc := range held {
		l.asyncErrs <- &rex.CallError{Method: tc.method, Err: err}
		tc.then(nil, err)
	}
}

// runOnLoop runs line from src on c's loop, and returns its error.
func runOnLoop(t *testing.T, c *Client, src Source, line string) error {
	t.Helper()
	var err error
	onLoop(t, c, func() { err = runCmd(c, src, line) })
	return err
}

// listsWaiting reports how many lists wait (waitView), from the loop.
func listsWaiting(t *testing.T, c *Client) int {
	t.Helper()
	n := 0
	onLoop(t, c, func() { n = len(c.lists) })
	return n
}

// Each command in a list sees the view the one before it made: the
// split lands in the new window, kill-pane kills the new pane, a second
// kill-pane another pane, and select-pane counts the new pane in. Without
// the wait each would act on the view from before the list.
func TestListSeesPreviousView(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []string
	}{
		{"new-window ; split-window", []string{"session.new_window", "session.new_split n1"}},
		{"split-window ; kill-pane", []string{"session.new_split b0", "block.close n1"}},
		{"kill-pane ; kill-pane", []string{"block.close b0", "block.close b2"}},
		{"select-window -t 1 ; split-window", []string{"session.new_split b1"}}, // the switch is trex's alone
		// The split focuses n1, which is .1 then: select-pane sends
		// nothing, and the zoom is the focused n1's (its window's).
		{"split-window ; select-pane -t .1 ; resize-pane -Z", []string{"session.new_split b0", "session.zoom_block w0"}},
	} {
		t.Run(tc.line, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, _, l := loopClient(t, switchKeys, paneCalls)
				startLoop(t, c)
				synctest.Wait()
				l.sent()
				for _, src := range []Source{SrcKey} {
					if err := runOnLoop(t, c, src, tc.line); err != nil {
						t.Fatal(err)
					}
				}
				settle(time.Second)
				if got := viewCallsOf(l.sent()); !slices.Equal(got, tc.want) {
					t.Errorf("sent %v, want %v", got, tc.want)
				}
				if n := listsWaiting(t, c); n != 0 {
					t.Errorf("%d lists still waiting", n)
				}
			})
		})
	}
}

// kill-pane twice in a one-pane, one-window session: the second finds
// the session empty and fails as the resolver does (no pane: nothing
// sent, nothing shown); the session emptied, the client then leaves
// (sessionEmptied).
func TestKillPaneTwiceLastPane(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, paneCalls, func(f *fakeRex) {
			f.layout.Windows = f.layout.Windows[1:]
			f.layout.ActiveWindowID = "w1"
		})
		_, finished := startLoop(t, c)
		synctest.Wait()
		l.sent()
		if err := runOnLoop(t, c, SrcKey, "kill-pane ; kill-pane"); err != nil {
			t.Fatal(err)
		}
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"block.close b1"}) {
			t.Errorf("sent %v", got)
		}
		if err, ended := finished(); !ended || err != ErrExited || f.destroys() != 1 {
			t.Errorf("ended %v with %v, %d destroys", ended, err, f.destroys())
		}
	})
}

// A command that fails stops the list at once, as before: the error is
// returned and nothing after it is sent.
func TestListFirstCommandFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		err := runOnLoop(t, c, SrcKey, "select-window -t 9 ; split-window")
		settle(time.Second)
		if err == nil || err.Error() != "can't find window: 9" {
			t.Errorf("error %v", err)
		}
		if got := viewCallsOf(l.sent()); len(got) != 0 {
			t.Errorf("sent %v", got)
		}
	})
}

// A call the server refuses shows its refusal and drops the rest of the
// list; a second kill-pane of a block already gone reads as tmux's.
func TestListCallRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "block.close")
		runOnLoop(t, c, SrcKey, "kill-pane ; split-window")
		l.refuseHeld(&rex.APIError{Code: "not_found", Message: "block not found: block:01a2", Status: 404})
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"block.close b0"}) {
			t.Errorf("sent %v", got)
		}
		onLoop(t, c, func() {
			if c.message != "can't find pane" || len(c.lists) != 0 {
				t.Errorf("message %q, %d lists waiting", c.message, len(c.lists))
			}
		})
	})
}

// A call lost with the connection drops the rest of its list, whether
// the client comes back resumed or new: nothing is sent on the new
// connection, reattach says once that a command may not have run, and
// nothing waits. Here in the middle of a three-command list.
func TestListCallLost(t *testing.T) {
	for _, forget := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t, switchKeys, paneCalls)
			f.setPlan(dialStep{}, dialStep{forget: forget})
			startLoop(t, c)
			synctest.Wait()
			l.sent()
			hold(l, "session.new_split")
			runOnLoop(t, c, SrcKey, "new-window ; split-window ; kill-pane")
			settle(time.Second)
			if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_window", "session.new_split n1"}) {
				t.Fatalf("before the drop sent %v", got)
			}
			l.drop()
			settle(time.Second)
			nl := f.newest()
			if nl == l || nl.Resumed() == forget {
				t.Fatalf("no reattach (resumed %v)", nl.Resumed())
			}
			if got := viewCallsOf(nl.sent()); len(got) != 0 {
				t.Errorf("forget %v: the new connection got %v", forget, got)
			}
			onLoop(t, c, func() {
				if c.message != msgLost || len(c.lists) != 0 {
					t.Errorf("forget %v: message %q, %d lists waiting", forget, c.message, len(c.lists))
				}
			})
		})
	}
}

// The connection dropping while a list waits for its view, its call
// answered, drops the rest too.
func TestListDropWhileWaitingForView(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		f.setHoldEvents(true)
		setErr(l, "session.view", errViewTimeout)
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		synctest.Wait()
		if n := listsWaiting(t, c); n != 1 {
			t.Fatalf("%d lists waiting", n)
		}
		l.drop()
		settle(time.Second)
		if got := viewCallsOf(f.newest().sent()); len(got) != 0 {
			t.Errorf("the new connection got %v", got)
		}
		if n := listsWaiting(t, c); n != 0 {
			t.Errorf("%d lists waiting", n)
		}
	})
}

// The next command waits until the view the call made is installed,
// then runs exactly once: the view coming before the reply, or the
// reply before the view (fetched by the wait itself when no event
// brings it).
func TestListWaitsForInstalledView(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		l.applyHeld()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_window"}) {
			t.Errorf("before the reply sent %v", got)
		}
		l.answerHeld()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_split n1"}) {
			t.Errorf("after the reply sent %v", got)
		}
		settle(time.Minute)
		if got := viewCallsOf(l.sent()); len(got) != 0 {
			t.Errorf("later sent %v", got)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		f.setHoldEvents(true)
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_window", "session.new_split n1"}) {
			t.Errorf("with no event sent %v", got)
		}
	})
}

// A view that never comes (every fetch fails, through the retries)
// drops the rest with one message, before the deadline; nothing waits
// after.
func TestListViewGivenUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		f.setHoldEvents(true)
		setErr(l, "session.view", errViewTimeout)
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		settle(listWait - time.Second) // the retries give up first (viewRetryMin, doubling)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_window"}) {
			t.Errorf("sent %v", got)
		}
		onLoop(t, c, func() {
			if c.message != msgNoAnswer || len(c.lists) != 0 {
				t.Errorf("message %q, %d lists waiting", c.message, len(c.lists))
			}
		})
	})
}

// Detaching while a list waits drops it: nothing more is sent, and
// cleanup leaves nothing waiting.
func TestListQuitWhileWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		stop, _ := startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		stop()
		l.releaseHeld()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_window"}) {
			t.Errorf("sent %v", got)
		}
		if len(c.lists) != 0 || c.listTimer.t != nil {
			t.Errorf("%d lists left after cleanup, deadline %v", len(c.lists), c.listTimer.t)
		}
	})
}

// A session state replaced while a list waits drops it.
func TestListSessionReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		onLoop(t, c, func() {
			f.mu.Lock()
			v := f.view()
			f.mu.Unlock()
			c.setSession(newSessionState("sess", &v))
		})
		l.releaseHeld()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); slices.Contains(got, "session.new_split n1") {
			t.Errorf("sent %v", got)
		}
	})
}

// A single command waits for nothing: no list state, and no request
// beyond the one fetch of its view that the change's event brings; a
// command that sends no call doesn't make the rest wait.
func TestSingleCommandNoWait(t *testing.T) {
	for _, keys := range [][]string{{"ctrl+b", "c"}, {"ctrl+b", "%"}, {"ctrl+b", "n"}} {
		synctest.Test(t, func(t *testing.T) {
			c, _, l := loopClient(t, switchKeys, paneCalls)
			startLoop(t, c)
			synctest.Wait()
			l.sent()
			l.mu.Lock()
			l.requests = nil
			l.mu.Unlock()
			send(t, c, keys...)
			onLoop(t, c, func() {
				if len(c.lists) != 0 {
					t.Errorf("%v: a list waits", keys)
				}
			})
			settle(time.Second)
			l.mu.Lock()
			reqs := methods(l.requests)
			l.mu.Unlock()
			if !slices.Equal(reqs, []string{"session.view"}) {
				t.Errorf("%v: requests %v, want one view fetch", keys, reqs)
			}
		})
	}
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		onLoop(t, c, func() {
			if err := runCmd(c, SrcKey, "select-pane -t .0 ; split-window"); err != nil {
				t.Errorf("run: %v", err)
			}
			// In the same turn: select-pane of the focused b0 sent nothing.
			if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_split b0"}) || len(c.lists) != 0 {
				t.Errorf("no-op first: sent %v, %d lists waiting", got, len(c.lists))
			}
		})
	})
}

// A list started while another waits takes its turn behind it, however
// it was started; past maxLists one is refused with a message; the
// lists behind one whose call was refused still run, each resolving its
// own targets.
func TestListsInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		onLoop(t, c, func() { mustBind(t, c, "prefix", "f1", "new-window ; split-window") })
		hold(l, "session.new_window")
		send(t, c, "ctrl+b", "F1", "ctrl+b", "F1")
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_window"}) {
			t.Errorf("the second list didn't wait: %v", got)
		}
		l.releaseHeld()
		settle(time.Second)
		want := []string{"session.new_split n1", "session.new_window", "session.new_split n3"}
		if got := viewCallsOf(l.sent()); !slices.Equal(got, want) {
			t.Errorf("sent %v, want %v", got, want)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		onLoop(t, c, func() { mustBind(t, c, "prefix", "f1", "new-window ; split-window") })
		hold(l, "session.new_window")
		for range maxLists {
			send(t, c, "ctrl+b", "F1")
		}
		onLoop(t, c, func() {
			if len(c.lists) != maxLists || c.message != "" {
				t.Errorf("%d lists waiting, message %q", len(c.lists), c.message)
			}
		})
		send(t, c, "ctrl+b", "F1")
		onLoop(t, c, func() {
			if len(c.lists) != maxLists || c.message != errListsFull.Error() {
				t.Errorf("past the bound: %d lists waiting, message %q", len(c.lists), c.message)
			}
		})
		l.refuseHeld(&rex.APIError{Code: "conflict", Message: "too many windows"})
		settle(time.Second)
		got := viewCallsOf(l.sent())
		if len(got) != 1+2*(maxLists-1) || got[1] != "session.new_window" || got[2] != "session.new_split n1" {
			t.Errorf("after the head was refused sent %v", got)
		}
		if n := listsWaiting(t, c); n != 0 {
			t.Errorf("%d lists waiting", n)
		}
	})
}

// if-shell's branch is part of the list: a view-changing command in it
// makes what follows the if-shell wait. A prompt's template with two
// commands waits between them, and the rest of the list that opened the
// prompt waits its turn behind them.
func TestListInsertedAndPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		runOnLoop(t, c, SrcKey, `if -F 1 new-window ; split-window`)
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_window", "session.new_split n1"}) {
			t.Errorf("if-shell: sent %v", got)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		// kill-pane, the outer list's, runs after both new windows: it
		// kills the second's pane, not the first's, nor b0.
		runOnLoop(t, c, SrcKey, `command-prompt "new-window ; new-window" ; kill-pane`)
		send(t, c, "Enter")
		settle(time.Second)
		want := []string{"session.new_window", "session.new_window", "block.close n2"}
		if got := viewCallsOf(l.sent()); !slices.Equal(got, want) {
			t.Errorf("prompt: sent %v, want %v", got, want)
		}
	})
}

// A waiting list resolves its targets when it runs, against the view
// then: the prompt's pane is pinned only until split-window has run
// (withPromptPane), so kill-pane, after a view in which another client
// closed the prompt's pane b0, kills the pane focused in that view (n1,
// the split, left in b0's place), never b0.
func TestListResolvesAfterWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		runOnLoop(t, c, SrcKey, `command-prompt "split-window ; kill-pane"`)
		hold(l, "session.new_split")
		send(t, c, "Enter")
		l.applyHeld()
		f.removeBlock("b0") // another client closes the prompt's pane
		l.answerHeld()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_split b0", "block.close n1"}) {
			t.Errorf("sent %v", got)
		}
		onLoop(t, c, func() {
			if c.message != "" || len(c.lists) != 0 {
				t.Errorf("message %q, %d lists", c.message, len(c.lists))
			}
		})
	})
}

func init() {
	// Sends two view-changing calls, as a chain would; each new window
	// becomes trex's, as new-window's does.
	commands.Register(command.Spec{Name: "test-two-views", ViewChanging: true}, func(x *Ctx, _ *command.Args) error {
		x.goViewThen("session.new_window", map[string]any{"session_id": "sess"}, x.newWindowMade)
		x.goViewThen("session.new_window", map[string]any{"session_id": "sess"}, x.newWindowMade)
		return nil
	})
}

// A command that sent two calls: the list waits for the last reply's
// view.
func TestListWaitsForLastCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "test-two-views ; split-window")
		l.releaseOne()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_window", "session.new_window"}) {
			t.Errorf("after the first reply sent %v", got)
		}
		l.releaseOne()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_split n2"}) {
			t.Errorf("after the last reply sent %v", got)
		}
	})
}

// The default mouse lists never wait: their second command runs in the
// same loop turn as the event, while the first's focus call is out.
func TestMouseListsDontWait(t *testing.T) {
	for _, b := range []struct {
		button uv.MouseButton
		name   string
	}{{left, "left"}, {uv.MouseMiddle, "middle"}, {uv.MouseRight, "right"}} {
		c, rec := mouseClient(t)
		c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: b.button})
		if len(rec.calls) != 2 || rec.calls[0] != focusCall("b2") || rec.calls[1].Method != "block.event" || len(c.lists) != 0 {
			t.Errorf("MouseDown %s on b2: %v, %d lists waiting", b.name, rec.calls, len(c.lists))
		}
	}

	// copy-mode-vi's wheel bindings, over b0 in copy mode with b2
	// focused: each notch's focus call is answered before the next, so
	// each sends one.
	for _, up := range []bool{true, false} {
		c, rec := mouseCopyClient(t)
		c.view.Windows[0].FocusedBlockID = "b2"
		wheel(c, 5, 2, true) // enters copy mode
		pump(c)
		if !up {
			wheel(c, 5, 2, true)
			wheel(c, 5, 2, true)
			pump(c)
			c.view.Windows[0].FocusedBlockID = "b2"
		}
		before := position(t, c, "b0")
		rec.calls = nil
		wheel(c, 5, 2, up)
		want := before + 5
		if !up {
			want = before - 5
		}
		if p := position(t, c, "b0"); p != want || len(rec.calls) != 1 || rec.calls[0] != focusCall("b0") || len(c.lists) != 0 {
			t.Errorf("wheel up %v: position %d, want %d; calls %v", up, p, want, rec.calls)
		}
	}

	// copy-mode-vi's MouseDrag1Pane: the selection begins at the drag.
	c, rec := mouseCopyClient(t)
	c.view.Windows[0].FocusedBlockID = "b2"
	wheel(c, 5, 2, true)
	c.handleInput(uv.MouseClickEvent{X: 1, Y: 1, Button: left})
	pump(c)
	rec.calls = nil
	mdrag(c, 3, 1)
	m := copyModeOf(t, c, "b0")
	if _, sel := m.v.Selection(); !sel || len(rec.calls) != 1 || rec.calls[0] != focusCall("b0") || len(c.lists) != 0 {
		t.Errorf("drag: selection %v, calls %v", sel, rec.calls)
	}
}

// bindF1 binds prefix F1 to new-window ; split-window, from the loop.
func bindF1(t *testing.T, c *Client) {
	t.Helper()
	onLoop(t, c, func() { mustBind(t, c, "prefix", "f1", "new-window ; split-window") })
}

// A list whose call is never answered waits at most listWait: then
// every waiting list is dropped with one message, the next key works at
// once, and the late reply changes nothing. No deadline is left.
func TestListDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		bindF1(t, c)
		hold(l, "session.new_window")
		send(t, c, "ctrl+b", "F1", "ctrl+b", "F1")
		settle(listWait - time.Second)
		if n := listsWaiting(t, c); n != 2 {
			t.Fatalf("before the deadline: %d lists waiting", n)
		}
		settle(2 * time.Second)
		onLoop(t, c, func() {
			if len(c.lists) != 0 || c.message != msgNoAnswer || c.listTimer.t != nil {
				t.Errorf("after the deadline: %d lists, message %q, timer %v", len(c.lists), c.message, c.listTimer.t)
			}
		})
		l.sent()
		send(t, c, "ctrl+b", "n")
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.focus_next_window"}) {
			t.Errorf("prefix n after the deadline sent %v", got)
		}
		l.releaseHeld() // the late reply
		settle(time.Minute)
		if got := viewCallsOf(l.sent()); len(got) != 0 {
			t.Errorf("the late reply sent %v", got)
		}
		if n := listsWaiting(t, c); n != 0 {
			t.Errorf("%d lists waiting after the late reply", n)
		}
	})
}

// Each command a list waits for gets a full deadline; a wait that ends
// as it should leaves no timer.
func TestListDeadlinePerCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window ; kill-pane")
		settle(listWait - 2*time.Second)
		hold(l, "session.new_split")
		l.releaseOne()
		settle(listWait - 2*time.Second) // past the first command's deadline
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_window", "session.new_split n1"}) {
			t.Errorf("sent %v", got)
		}
		if n := listsWaiting(t, c); n != 1 {
			t.Fatalf("the second wait: %d lists waiting", n)
		}
		settle(3 * time.Second)
		onLoop(t, c, func() {
			if len(c.lists) != 0 || c.message != msgNoAnswer {
				t.Errorf("past the second deadline: %d lists, message %q", len(c.lists), c.message)
			}
		})
	})
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		settle(time.Second)
		onLoop(t, c, func() {
			if len(c.lists) != 0 || c.listTimer != (listTimer{}) {
				t.Errorf("after the wait: %d lists, timer %+v", len(c.lists), c.listTimer)
			}
		})
	})
}

// A list that can't change the view never waits behind one that does,
// nor is refused at the bound: detach, copy mode, refresh and typing go
// through at once.
func TestListsThatDontChangeTheView(t *testing.T) {
	for _, full := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t, switchKeys, paneCalls)
			addDrawer(t, c)
			startLoop(t, c)
			synctest.Wait()
			f.mustStream(t, "b0", 0).data <- historySnapshot(t, 30)
			synctest.Wait()
			bindF1(t, c)
			hold(l, "session.new_window")
			n := 1
			if full {
				n = maxLists
			}
			for range n {
				send(t, c, "ctrl+b", "F1")
			}
			l.sent()
			send(t, c, "a")
			if got := l.sent(); len(got) == 0 || got[len(got)-1] != (call{"client.key", keyJSON(t, "a")}) {
				t.Errorf("full %v: a typed key sent %v", full, got)
			}
			send(t, c, "ctrl+b", "r", "ctrl+b", "[")
			onLoop(t, c, func() {
				if c.paneModes["b0"] == nil || c.message != "" || len(c.lists) != n {
					t.Errorf("full %v: copy mode %v, message %q, %d lists", full, c.paneModes["b0"] != nil, c.message, len(c.lists))
				}
			})
		})
	}
}

// prefix d detaches at once with a list waiting, at the bound too.
func TestDetachWhileListsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		_, finished := startLoop(t, c)
		synctest.Wait()
		bindF1(t, c)
		hold(l, "session.new_window")
		for range maxLists {
			send(t, c, "ctrl+b", "F1")
		}
		send(t, c, "ctrl+b", "d")
		if err, ended := finished(); !ended || err != errDetached {
			t.Errorf("ended %v with %v", ended, err)
		}
	})
}

func init() {
	// Chains as many next-window calls as its argument has letters (one
	// without), each sent from the then of the one before, as one
	// command.
	commands.Register(command.Spec{Name: "test-chain", MaxArgs: 1, ViewChanging: true}, func(x *Ctx, a *command.Args) error {
		n := 1
		if len(a.Positional) > 0 {
			n = len(a.Positional[0])
		}
		p := map[string]any{"session_id": "sess", "wrap": true}
		var next func(json.RawMessage, error)
		next = func(_ json.RawMessage, err error) {
			if n--; err == nil && n > 0 {
				followNext(x)
				x.goViewThen("session.focus_next_window", p, next)
			}
		}
		followNext(x)
		x.goViewThen("session.focus_next_window", p, next)
		return nil
	})
}

// A chain holds its list: the rest waits for the view of the chain's
// last reply, each call held in turn. With windows w0, w1, w2, two
// calls end on w2 (b9) and three back on w0 (b0).
func TestListWaitsForChain(t *testing.T) {
	for _, tc := range []struct {
		n      string // as many letters as calls
		anchor string
	}{{"xx", "b9"}, {"xxx", "b0"}} {
		synctest.Test(t, func(t *testing.T) {
			c, _, l := loopClient(t, switchKeys, paneCalls, withWindow("w2", "b9", "me"))
			startLoop(t, c)
			synctest.Wait()
			l.sent()
			hold(l, "session.focus_next_window")
			runOnLoop(t, c, SrcKey, "test-chain "+tc.n+" ; split-window")
			for i := range len(tc.n) {
				settle(time.Second)
				if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.focus_next_window"}) {
					t.Errorf("%d calls: call %d: sent %v", len(tc.n), i, got)
				}
				l.releaseOne()
			}
			settle(time.Second)
			if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_split " + tc.anchor}) {
				t.Errorf("%d calls: after the last reply sent %v", len(tc.n), got)
			}
		})
	}
}

// The rest of a list a prompt held takes the bound too: past it, it is
// dropped with errListsFull.
func TestPromptRestBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		runOnLoop(t, c, SrcKey, `command-prompt "refresh-client" ; split-window`)
		hold(l, "session.new_window")
		onLoop(t, c, func() {
			for range maxLists {
				x := c.newCtx(SrcKey)
				if err := c.runList(x, mustParse(t, "new-window ; split-window")); err != nil {
					t.Errorf("run: %v", err)
				}
			}
		})
		l.sent()
		send(t, c, "Escape")
		settle(time.Second)
		onLoop(t, c, func() {
			if len(c.lists) != maxLists || c.message != errListsFull.Error() {
				t.Errorf("%d lists, message %q", len(c.lists), c.message)
			}
		})
		if got := viewCallsOf(l.sent()); len(got) != 0 {
			t.Errorf("sent %v", got)
		}
	})
}

// fetchView giving up drops the lists only if the head waits on the
// view: one still waiting on its call is left (its deadline bounds it),
// and runs once the reply comes.
func TestListGiveUpWhileCallOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		setErr(l, "session.view", errViewTimeout)
		f.touch() // another client's change: its fetch fails through the retries
		settle(listWait - 2*time.Second)
		onLoop(t, c, func() {
			if len(c.lists) != 1 || c.message != "" {
				t.Errorf("with the call out: %d lists, message %q", len(c.lists), c.message)
			}
		})
		setErr(l, "session.view", nil)
		l.releaseHeld()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_window", "session.new_split n1"}) {
			t.Errorf("sent %v", got)
		}
	})
}

// The rest of a list after command-prompt runs after the template's
// last command's view, when the rest may change the view; a cancel, or
// a template that fails, runs it at once, as it did before lists
// waited.
func TestPromptRestAfterTemplate(t *testing.T) {
	for _, tc := range []struct {
		line, answer string
		want         []string
		msg          string
	}{
		{`command-prompt "new-window" ; split-window`, "Enter", []string{"session.new_window", "session.new_split n1"}, ""},
		{`command-prompt "kill-pane" ; kill-pane`, "Enter", []string{"block.close b0", "block.close b2"}, ""},
		{`command-prompt "new-window" ; split-window`, "Escape", []string{"session.new_split b0"}, ""},
		{`command-prompt "select-window -t 9" ; split-window`, "Enter", []string{"session.new_split b0"}, "can't find window: 9"},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, _, l := loopClient(t, switchKeys, paneCalls)
			startLoop(t, c)
			synctest.Wait()
			l.sent()
			runOnLoop(t, c, SrcKey, tc.line)
			send(t, c, tc.answer)
			settle(time.Second)
			if got := viewCallsOf(l.sent()); !slices.Equal(got, tc.want) {
				t.Errorf("%s, %s: sent %v, want %v", tc.line, tc.answer, got, tc.want)
			}
			onLoop(t, c, func() {
				if c.message != tc.msg || len(c.lists) != 0 {
					t.Errorf("%s, %s: message %q, %d lists", tc.line, tc.answer, c.message, len(c.lists))
				}
			})
		})
	}
}

// The mouse runs at once while key lists wait, at the bound too: a
// click focuses and passes on, and the wheel enters copy mode.
func TestMouseWhileListsWait(t *testing.T) {
	for _, n := range []int{1, maxLists} {
		c, rec := mouseClient(t)
		hold(rec, "session.new_window")
		for range n {
			if err := runCmd(c, SrcKey, "new-window ; split-window"); err != nil {
				t.Fatal(err)
			}
		}
		rec.calls = nil
		click(c, 25, 3, left, 0)
		if len(rec.calls) != 3 || rec.calls[0] != focusCall("b2") || rec.calls[1].Method != "block.event" || len(c.lists) != n {
			t.Errorf("%d lists: click sent %v, %d lists", n, rec.calls, len(c.lists))
		}
	}
	for _, n := range []int{1, maxLists} {
		c, rec := mouseCopyClient(t)
		hold(rec, "session.new_window")
		for range n {
			runCmd(c, SrcKey, "new-window ; split-window")
		}
		wheel(c, 5, 2, true)
		if c.paneModes["b0"] == nil || len(c.lists) != n {
			t.Errorf("%d lists: the wheel didn't enter copy mode (%d lists)", n, len(c.lists))
		}
	}
}

func mustParse(t *testing.T, line string) command.List {
	t.Helper()
	l, err := commands.Parse(line)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// A list of a command that runs other lists (if-shell) may change the
// view, so it waits its turn too.
func TestListsThatRunListsQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		runOnLoop(t, c, SrcKey, `if -F 1 "split-window"`)
		if n := listsWaiting(t, c); n != 2 {
			t.Errorf("%d lists", n)
		}
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_window"}) {
			t.Errorf("sent %v", got)
		}
	})
}

// typeKeys types s key by key, through input.
func typeKeys(t *testing.T, c *Client, s string) {
	t.Helper()
	for _, r := range s {
		send(t, c, string(r))
	}
}

// promptOpen reports whether the command prompt is open, from the loop.
func promptOpen(t *testing.T, c *Client) bool {
	t.Helper()
	open := false
	onLoop(t, c, func() { _, open = c.overlay.(*Prompt) })
	return open
}

// keysSent reports whether calls hold a key or event sent to a pane.
func keysSent(calls []call) bool {
	return slices.ContainsFunc(calls, func(cl call) bool { return cl.Method == "client.key" || cl.Method == "block.event" })
}

// typeLists types new-window ; split-window at prefix : n times, with
// new_window held: the first list waits, and the others queue behind it.
func typeLists(t *testing.T, c *Client, l *fakeLink, n int) {
	t.Helper()
	hold(l, "session.new_window")
	for range n {
		send(t, c, "ctrl+b", ":")
		typeKeys(t, c, "new-window ; split-window")
		send(t, c, "Enter")
	}
	if got := listsWaiting(t, c); got != n {
		t.Fatalf("%d lists waiting, want %d", got, n)
	}
}

// A command that takes input runs at once while typed lists wait, at
// the bound too, and the keys typed next go to it, never to a pane (the
// leak: they reached the shell). prefix : opens the prompt, which holds
// the text; Enter takes the template's turn behind the lists, or at the
// bound refuses it. prefix ? opens help and q closes it. prefix [
// enters copy mode on the pane focused now, where / opens its search
// and q leaves.
func TestTakesInputWhileListsWait(t *testing.T) {
	for _, n := range []int{1, maxLists} {
		for _, k := range []string{":", "?", "["} {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t, switchKeys, paneCalls)
				addDrawer(t, c)
				startLoop(t, c)
				synctest.Wait()
				f.mustStream(t, "b0", 0).data <- historySnapshot(t, 30)
				synctest.Wait()
				typeLists(t, c, l, n)
				l.sent()
				send(t, c, "ctrl+b", k)
				switch k {
				case ":":
					if !promptOpen(t, c) {
						t.Fatalf("%d lists, prefix %s: no prompt", n, k)
					}
					typeKeys(t, c, "split-window")
					onLoop(t, c, func() {
						if p, _ := c.overlay.(*Prompt); p == nil || p.Text() != "split-window" {
							t.Errorf("%d lists: the prompt holds %v", n, c.overlay)
						}
					})
					send(t, c, "Enter")
				case "?":
					onLoop(t, c, func() {
						if _, ok := c.overlay.(*Help); !ok {
							t.Errorf("%d lists, prefix ?: overlay %T", n, c.overlay)
						}
					})
					send(t, c, "q")
				case "[":
					onLoop(t, c, func() {
						if c.paneModes["b0"] == nil {
							t.Errorf("%d lists, prefix [: no copy mode on b0", n)
						}
					})
					send(t, c, "/")
					if !promptOpen(t, c) {
						t.Errorf("%d lists: no search prompt", n)
					}
					typeKeys(t, c, "foo")
					send(t, c, "Enter", "q")
				}
				onLoop(t, c, func() {
					if c.overlay != nil || len(c.paneModes) != 0 {
						t.Errorf("%d lists, prefix %s: overlay %T, modes %v left", n, k, c.overlay, c.paneModes)
					}
					want, msg := n, ""
					if k == ":" && n == maxLists {
						msg = errListsFull.Error()
					} else if k == ":" {
						want++
					}
					if len(c.lists) != want || c.message != msg {
						t.Errorf("%d lists, prefix %s: %d lists, message %q", n, k, len(c.lists), c.message)
					}
				})
				if got := l.sent(); keysSent(got) || len(viewCallsOf(got)) != 0 {
					t.Errorf("%d lists, prefix %s: sent %v", n, k, got)
				}
			})
		}
	}
}

// The template accepted at a prompt opened while a list waits runs in
// its turn, unpinned: split-window splits the new window's focused pane
// (n2, the list's split), not b0. Escape runs nothing.
func TestPromptOpensWhileListsWait(t *testing.T) {
	for _, tc := range []struct {
		answer string
		want   []string
	}{
		{"Enter", []string{"session.new_split n1", "session.new_split n2"}},
		{"Escape", []string{"session.new_split n1"}},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, _, l := loopClient(t, switchKeys, paneCalls)
			startLoop(t, c)
			synctest.Wait()
			typeLists(t, c, l, 1)
			l.sent()
			send(t, c, "ctrl+b", ":")
			typeKeys(t, c, "split-window")
			send(t, c, tc.answer)
			if got := viewCallsOf(l.sent()); len(got) != 0 {
				t.Errorf("%s: sent %v before the reply", tc.answer, got)
			}
			l.releaseHeld()
			settle(time.Second)
			if got := viewCallsOf(l.sent()); !slices.Equal(got, tc.want) {
				t.Errorf("%s: sent %v, want %v", tc.answer, got, tc.want)
			}
			onLoop(t, c, func() {
				if c.message != "" || len(c.lists) != 0 {
					t.Errorf("%s: message %q, %d lists", tc.answer, c.message, len(c.lists))
				}
			})
		})
	}
}

// Past the deadline the template accepted at a prompt opened while a
// list waits is dropped with it.
func TestPromptWhileListsWaitDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		bindF1(t, c)
		hold(l, "session.new_window")
		send(t, c, "ctrl+b", "F1", "ctrl+b", ":")
		typeKeys(t, c, "split-window")
		send(t, c, "Enter")
		if n := listsWaiting(t, c); n != 2 {
			t.Errorf("the template isn't queued: %d lists", n)
		}
		l.sent()
		settle(listWait + time.Second)
		onLoop(t, c, func() {
			if len(c.lists) != 0 || c.message != msgNoAnswer {
				t.Errorf("after the deadline: %d lists, message %q", len(c.lists), c.message)
			}
		})
		l.releaseHeld()
		settle(time.Minute)
		if got := viewCallsOf(l.sent()); len(got) != 0 {
			t.Errorf("sent %v", got)
		}
	})
}

// A list whose first command is command-prompt opens it at once while a
// list waits; its rest takes its turn after the template's (each
// unpinned, in the view the one before made). A list with
// command-prompt after a view-changing command takes its turn whole.
// copy-mode first enters the mode at once, and the split after it takes
// its turn.
// A prompt whose pane was named for it (an outer prompt's pin) keeps
// its template pinned to that pane though lists wait.
func TestPromptListWhileListsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		l.sent()
		runOnLoop(t, c, SrcKey, `command-prompt "split-window" ; split-window`)
		if !promptOpen(t, c) {
			t.Fatal("no prompt")
		}
		send(t, c, "Enter")
		if got := viewCallsOf(l.sent()); len(got) != 0 {
			t.Errorf("sent %v before the reply", got)
		}
		l.releaseHeld()
		settle(time.Second)
		want := []string{"session.new_split n1", "session.new_split n2", "session.new_split n3"}
		if got := viewCallsOf(l.sent()); !slices.Equal(got, want) {
			t.Errorf("sent %v, want %v", got, want)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		runOnLoop(t, c, SrcKey, `split-window ; command-prompt "split-window"`)
		if promptOpen(t, c) || listsWaiting(t, c) != 2 {
			t.Errorf("the list didn't take its turn whole")
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, paneCalls)
		addDrawer(t, c)
		startLoop(t, c)
		synctest.Wait()
		f.mustStream(t, "b0", 0).data <- historySnapshot(t, 30)
		synctest.Wait()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		l.sent()
		runOnLoop(t, c, SrcKey, "copy-mode ; split-window")
		onLoop(t, c, func() {
			if c.paneModes["b0"] == nil || len(c.lists) != 2 {
				t.Errorf("copy mode %v, %d lists", c.paneModes["b0"] != nil, len(c.lists))
			}
		})
		if got := viewCallsOf(l.sent()); len(got) != 0 {
			t.Errorf("split-window overtook the waiting list: %v", got)
		}
		l.releaseHeld()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_split n1", "session.new_split n2"}) {
			t.Errorf("sent %v", got)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		runOnLoop(t, c, SrcKey, `command-prompt "command-prompt 'split-window'"`)
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		send(t, c, "Enter")
		if !promptOpen(t, c) {
			t.Fatal("no inner prompt")
		}
		send(t, c, "Enter")
		l.releaseHeld()
		settle(time.Second)
		want := []string{"session.new_window", "session.new_split n1", "session.new_split b0"}
		if got := viewCallsOf(l.sent()); !slices.Equal(got, want) {
			t.Errorf("sent %v, want %v", got, want)
		}
	})
}

// The template's last command waits for its view only when the rest of
// the list after the prompt may change the view: send-prefix after it
// goes at once, split-window waits.
func TestPromptFollowedOnlyByViewChange(t *testing.T) {
	for _, tc := range []struct {
		rest string
		wait bool
	}{{"send-prefix", false}, {"split-window", true}} {
		synctest.Test(t, func(t *testing.T) {
			c, _, l := loopClient(t, switchKeys, paneCalls)
			startLoop(t, c)
			synctest.Wait()
			runOnLoop(t, c, SrcKey, `command-prompt "new-window" ; `+tc.rest)
			hold(l, "session.new_window")
			l.sent()
			send(t, c, "Enter")
			got := l.sent()
			ran := keysSent(got) || slices.Contains(viewCallsOf(got), "session.new_split n1")
			if ran == tc.wait || (listsWaiting(t, c) > 0) != tc.wait {
				t.Errorf("%s: before the reply sent %v", tc.rest, got)
			}
		})
	}
}

// A list queued behind another starts its own wait late, and gets a
// full listWait for it: view changes during its wait (another client's,
// every second) don't extend it, and it is dropped at listWait with one
// message.
func TestListDeadlineNotExtended(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := captureLog(t)
		c, f, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		settle(8 * time.Second)
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		settle(time.Second)
		l.releaseOne() // the first list's new_window: it runs on, and the second waits
		settle(100 * time.Millisecond)
		onLoop(t, c, func() {
			if len(c.lists) != 1 || !c.lists[0].waiting {
				t.Errorf("the second list isn't waiting: %d lists", len(c.lists))
			}
		})
		for range 9 {
			f.touch()
			settle(time.Second)
		}
		if n := listsWaiting(t, c); n != 1 {
			t.Errorf("at +9s: %d lists waiting", n)
		}
		f.touch()
		settle(1500 * time.Millisecond)
		onLoop(t, c, func() {
			if len(c.lists) != 0 || c.message != msgNoAnswer {
				t.Errorf("at +10.5s: %d lists, message %q", len(c.lists), c.message)
			}
		})
		if got := logs.matching(msgNoAnswer); len(got) != 1 {
			t.Errorf("message shown %d times", len(got))
		}
	})
}

// An older fetch giving up doesn't drop the lists while the head's own
// fetch is still out; the head's own fetch giving up does.
func TestListOlderFetchGivesUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		// Every fetch fails a second after it is sent.
		l.mu.Lock()
		l.answerFn["session.view"] = func([]byte) (string, error) {
			time.Sleep(time.Second)
			return "", errViewTimeout
		}
		l.mu.Unlock()
		f.touch() // a fetch at 0 s, failing at 1; retries sent at 2, 5 and 10
		synctest.Wait()
		f.setHoldEvents(true)
		settle(9500 * time.Millisecond)
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		settle(700 * time.Millisecond)
		l.releaseHeld() // at 10.2 s: the head's own fetch goes, failing at 11.2
		settle(time.Second - 100*time.Millisecond)
		if n := listsWaiting(t, c); n != 1 {
			t.Errorf("at 11.1 s, the last retry given up: %d lists waiting", n)
		}
		settle(200 * time.Millisecond)
		onLoop(t, c, func() {
			if len(c.lists) != 0 || c.message != msgNoAnswer {
				t.Errorf("at 11.3 s: %d lists, message %q", len(c.lists), c.message)
			}
		})
	})
}

// A list typed at the command prompt (prefix :) runs as a binding's
// does once its first command has changed the view: new-window ;
// split-window splits the new window, and kill-pane ; kill-pane closes
// two different panes.
func TestTypedListSeesPreviousView(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []string
	}{
		{"new-window ; split-window", []string{"session.new_window", "session.new_split n1"}},
		{"kill-pane ; kill-pane", []string{"block.close b0", "block.close b2"}},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, _, l := loopClient(t, switchKeys, paneCalls)
			startLoop(t, c)
			synctest.Wait()
			l.sent()
			send(t, c, "ctrl+b", ":")
			onLoop(t, c, func() { typeText(c, tc.line) })
			send(t, c, "Enter")
			settle(time.Second)
			if got := viewCallsOf(l.sent()); !slices.Equal(got, tc.want) {
				t.Errorf("%s: sent %v, want %v", tc.line, got, tc.want)
			}
		})
	}
}

// Every registered command that, run bare on a test client whose
// focused pane can enter copy mode, opens an overlay (a prompt, help)
// or enters a pane mode is marked TakesInput, and every command marked
// does so. It covers what a bare run reaches: a command that takes
// input only with some arguments, or only in a state this client
// isn't in, needs a line in variants.
func TestTakesInputMarked(t *testing.T) {
	variants := map[string][]string{"confirm-before": {"confirm-before kill-pane"}}
	marked := 0
	for _, spec := range commands.Specs() {
		lines := variants[spec.Name]
		if lines == nil {
			lines = []string{spec.Name}
		}
		took := false
		for _, line := range lines {
			c, _ := copyClient(t)
			runCmd(c, SrcKey, line)
			pump(c)
			if c.overlay != nil || len(c.paneModes) > 0 {
				took = true
				if !spec.TakesInput {
					t.Errorf("%s: opened %T, modes %v, but not marked TakesInput", line, c.overlay, c.paneModes)
				}
			}
		}
		if spec.TakesInput {
			marked++
			if !took {
				t.Errorf("%s: marked TakesInput but no run opened an overlay or a mode: add arguments that reach it to variants", spec.Name)
			}
		}
	}
	if marked < 3 {
		t.Errorf("%d commands marked TakesInput, want at least 3", marked)
	}
}

// A prompt opened by a list in its turn, the lists ahead of it done,
// pins its pane as ever: the list's own place in Client.lists doesn't
// count as a list waiting. The focus moves while the prompt is open;
// kill-pane still closes the split the list made (n3), the prompt's
// pane.
func TestPromptInItsTurnPinned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		runOnLoop(t, c, SrcKey, `split-window ; command-prompt "kill-pane"`)
		l.releaseHeld()
		settle(time.Second)
		if !promptOpen(t, c) {
			t.Fatal("no prompt")
		}
		l.sent()
		onLoop(t, c, func() {
			w := c.activeWindow()
			if w.FocusedBlockID != "n3" {
				t.Errorf("focused %s, want n3", w.FocusedBlockID)
			}
			w.FocusedBlockID = "n1" // as another client's focus would
		})
		send(t, c, "Enter")
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"block.close n3"}) {
			t.Errorf("sent %v", got)
		}
	})
}

// A list resuming after a prompt honours TakesInput too: accepting the
// first prompt opens the second at once, though a list waits, and the
// split after them takes its turn.
func TestResumedPromptOpensAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		l.sent()
		runOnLoop(t, c, SrcKey, `command-prompt -p a "refresh-client" ; command-prompt -p b "refresh-client" ; split-window`)
		send(t, c, "Enter")
		onLoop(t, c, func() {
			if p, _ := c.overlay.(*Prompt); p == nil || len(c.lists) != 1 {
				t.Errorf("after the first prompt: overlay %T, %d lists", c.overlay, len(c.lists))
			}
		})
		send(t, c, "Enter")
		if got := viewCallsOf(l.sent()); len(got) != 0 || listsWaiting(t, c) != 2 {
			t.Errorf("the split didn't take its turn: sent %v", got)
		}
		l.releaseHeld()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_split n1", "session.new_split n2"}) {
			t.Errorf("sent %v", got)
		}
	})
}

// A prompt a mouse event opened keeps its pin though lists wait: the
// mouse acts on the view as it was at the click. Here a click on the
// status line (no pane) opens it, pinned to the pane focused then, b0;
// its kill-pane, in its turn after the list's split, closes b0, not the
// new window's focused pane.
func TestMousePromptPinnedWhileListsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		startLoop(t, c)
		synctest.Wait()
		onLoop(t, c, func() {
			for _, k := range []string{"MouseDown1Status", "MouseDown1StatusLeft", "MouseDown1StatusRight", "MouseDown1StatusDefault"} {
				mustBind(t, c, "root", k, `command-prompt "kill-pane"`)
			}
		})
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		l.sent()
		onLoop(t, c, func() { click(c, 0, c.h-1, left, 0) })
		if !promptOpen(t, c) {
			t.Fatal("the click opened no prompt")
		}
		send(t, c, "Enter")
		l.releaseHeld()
		settle(time.Second)
		if got := viewCallsOf(l.sent()); !slices.Equal(got, []string{"session.new_split n1", "block.close b0"}) {
			t.Errorf("sent %v", got)
		}
	})
}

// A list that can't change the view before its prompt runs at once
// while a list waits: send-prefix sends, and the prompt opens.
func TestListBeforePromptRunsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		l.sent()
		runOnLoop(t, c, SrcKey, `send-prefix ; command-prompt "split-window"`)
		if got := l.sent(); !keysSent(got) || !promptOpen(t, c) || listsWaiting(t, c) != 1 {
			t.Errorf("sent %v, prompt %v", got, promptOpen(t, c))
		}
	})
}
