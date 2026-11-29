package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

// fourWindowClient is testClient with four windows, w0 to w3, named a to
// d (w2 holds b3, w3 b4).
func fourWindowClient(t *testing.T) (*Client, *fakeLink) {
	t.Helper()
	c, rec := testClient(t, "ctrl+b")
	v := c.view
	v.Windows[0].Label, v.Windows[1].Label = "a", "b"
	v.Windows = append(v.Windows, oneBlockWindow("w2", "b3", "c"), oneBlockWindow("w3", "b4", "d"))
	return c, rec
}

func oneBlockWindow(window, block, label string) rex.Window {
	return rex.Window{WindowID: window, Label: label, FocusedBlockID: block, Layers: []rex.Layer{{
		Kind: "tiled", Layout: &rex.Node{BlockID: block}, Blocks: []rex.Block{{BlockID: block, Owner: "me"}},
	}}}
}

// moveWinJSON is session.move_window's payload: window before before, or
// to the end for "".
func moveWinJSON(window, before string) string {
	b := ""
	if before != "" {
		b = `"before_window_id":"` + before + `",`
	}
	return `{` + b + `"session_id":"sess","window_id":"` + window + `"}`
}

func moveWin(window, before string) call {
	return call{"session.move_window", moveWinJSON(window, before)}
}

// shownAsFocus is calls but resizes, with trex's window change from
// before, if any, as the focusWin call that stood for it when a window
// change was a session.focus_window (it is trex's alone now: ownwin.go).
func shownAsFocus(c *Client, before string, calls []call) []call {
	out := withoutResizes(calls)
	if c.win != before {
		out = append(out, focusWin(c.win))
	}
	return out
}

func focusWin(window string) call {
	return call{"session.focus_window", `{"session_id":"sess","window_id":"` + window + `"}`}
}

// applyMoves is order after calls, each session.move_window applied as
// the reference says: the window just before before_window_id, or at
// the end without it.
func applyMoves(t *testing.T, order []string, calls []call) []string {
	t.Helper()
	order = slices.Clone(order)
	for _, cl := range calls {
		if cl.Method != "session.move_window" {
			continue
		}
		var p struct {
			Window string `json:"window_id"`
			Before string `json:"before_window_id"`
		}
		if err := json.Unmarshal([]byte(cl.Payload), &p); err != nil {
			t.Fatal(err)
		}
		if p.Window == p.Before {
			t.Fatalf("%v: before itself", cl)
		}
		order = slices.DeleteFunc(order, func(id string) bool { return id == p.Window })
		i := len(order)
		if p.Before != "" {
			i = slices.Index(order, p.Before)
		}
		order = slices.Insert(order, i, p.Window)
	}
	return order
}

// move-window -t N, from every position to every other of four windows,
// with base-index 0 and 1: the window ends up at position N as shown,
// the others in their order, with one call (none if it is there).
func TestMoveWindowEveryPair(t *testing.T) {
	ids := []string{"w0", "w1", "w2", "w3"}
	for _, base := range []int{0, 1} {
		for from := range 4 {
			for to := range 4 {
				c, rec := fourWindowClient(t)
				mustRun(t, c, "set -g base-index "+strconv.Itoa(base))
				setWin(c, ids[from])
				rec.calls = nil
				line := "move-window -t " + strconv.Itoa(to+base)
				if err := runCmd(c, SrcPrompt, line); err != nil {
					t.Fatalf("%s: %v", line, err)
				}
				want := slices.Delete(slices.Clone(ids), from, from+1)
				want = slices.Insert(want, to, ids[from])
				what := fmt.Sprintf("base %d, %s from %d", base, line, from+base)
				if got := applyMoves(t, ids, rec.calls); !slices.Equal(got, want) {
					t.Errorf("%s: %v gives %v, want %v", what, rec.calls, got, want)
				}
				if n := len(rec.calls); from == to && n != 0 || from != to && n != 1 {
					t.Errorf("%s: %d calls %v", what, n, rec.calls)
				}
			}
		}
	}
	// The rule itself, as literal calls: back, the window at N; forward,
	// the one after it; the last place, the end.
	for _, tc := range []struct {
		from int
		line string
		want []call
	}{
		{3, "move-window -t 0", []call{moveWin("w3", "w0")}},
		{2, "move-window -t 1", []call{moveWin("w2", "w1")}},
		{0, "move-window -t 1", []call{moveWin("w0", "w2")}},
		{0, "move-window -t 2", []call{moveWin("w0", "w3")}},
		{0, "move-window -t 3", []call{moveWin("w0", "")}},
		{1, "move-window -t 1", nil},
	} {
		c, rec := fourWindowClient(t)
		setWin(c, ids[tc.from])
		rec.calls = nil
		runCmd(c, SrcPrompt, tc.line)
		checkCalls(t, fmt.Sprintf("%s from %d", tc.line, tc.from), rec.calls, tc.want...)
	}
}

// move-window's flags and targets, from w1 of four, and its errors,
// which send nothing.
func TestMoveWindowCalls(t *testing.T) {
	for _, tc := range []struct {
		base int
		line string
		want []call
		err  string
	}{
		// No -t: the end, as tmux's next free index.
		{0, "move-window", []call{moveWin("w1", "")}, ""},
		{0, "movew", []call{moveWin("w1", "")}, ""},
		{0, "move-window -t work:", []call{moveWin("w1", "")}, ""},
		{0, "move-window -t :", []call{moveWin("w1", "")}, ""},
		// A window by name or another form: its place.
		{0, "move-window -t c", []call{moveWin("w1", "w3")}, ""},
		{0, "move-window -t =a", []call{moveWin("w1", "w0")}, ""},
		{0, "move-window -t '{end}'", []call{moveWin("w1", "")}, ""},
		{0, "move-window -t ^", []call{moveWin("w1", "w0")}, ""},
		{0, "move-window -t +", []call{moveWin("w1", "w3")}, ""},
		{0, "move-window -t work:0", []call{moveWin("w1", "w0")}, ""},
		// Out of range: past the last, the end; below base-index, the
		// start.
		{0, "move-window -t 9", []call{moveWin("w1", "")}, ""},
		{0, "move-window -t 99999999999999999999", []call{moveWin("w1", "")}, ""},
		{0, "move-window -t :=4", []call{moveWin("w1", "")}, ""},
		{1, "move-window -t 0", []call{moveWin("w1", "w0")}, ""},
		{1, "move-window -t 5", []call{moveWin("w1", "")}, ""},
		{1, "move-window -t 1", []call{moveWin("w1", "w0")}, ""},
		// -s: another window is moved, then selected, unless -d.
		{0, "move-window -s 3 -t 0", []call{moveWin("w3", "w0"), focusWin("w3")}, ""},
		{0, "move-window -d -s 3 -t 0", []call{moveWin("w3", "w0")}, ""},
		{0, "move-window -s d", []call{focusWin("w3")}, ""}, // the last already: no move
		{0, "move-window -s 0", []call{moveWin("w0", ""), focusWin("w0")}, ""},
		{0, "move-window -s 2 -t 2", []call{focusWin("w2")}, ""},
		{0, "move-window -d -s 2 -t 2", nil, ""},
		{0, "move-window -d", []call{moveWin("w1", "")}, ""},
		// -a after, -b before the target (the current window without -t);
		// -b wins.
		{0, "move-window -a -t 2", []call{moveWin("w1", "w3")}, ""},
		{0, "move-window -a -t 3", []call{moveWin("w1", "")}, ""},
		{0, "move-window -b -t 3", []call{moveWin("w1", "w3")}, ""},
		{0, "move-window -b -t 0", []call{moveWin("w1", "w0")}, ""},
		{0, "move-window -a -t 0", nil, ""},
		{0, "move-window -b -t 2", nil, ""},
		{0, "move-window -ab -t 0", []call{moveWin("w1", "w0")}, ""},
		{0, "move-window -a", nil, ""},
		{0, "move-window -a -s 3", []call{moveWin("w3", "w2"), focusWin("w3")}, ""},
		{0, "move-window -b -s 3", []call{moveWin("w3", "w1"), focusWin("w3")}, ""},
		{0, "move-window -a -s 0 -t c", []call{moveWin("w0", "w3"), focusWin("w0")}, ""},
		// -r: always numbered without gaps.
		{0, "move-window -r", nil, ""},
		{0, "move-window -r -t work", nil, ""},
		{0, "move-window -r -t other", nil, "can't find session: other"},
		// Errors.
		{0, "move-window -a -t 9", nil, "can't find window: 9"},
		{0, "move-window -t x", nil, "can't find window: x"},
		{0, "move-window -s 7", nil, "can't find window: 7"},
		{0, "move-window -t other:0", nil, "can't find session: other"},
		{0, "move-window -s other:0", nil, "can't find session: other"},
		{0, "move-window -t @1", nil, "can't find window: @1"},
		{0, "move-window -t =", nil, "move-window: no mouse target"},
		{0, "move-window -s =", nil, "move-window: no mouse target"},
		{0, "move-window -k -t 0", nil, "move-window -k: not supported in trex (the window takes the position and the others shift)"},
	} {
		c, rec := fourWindowClient(t)
		mustRun(t, c, "set -g base-index "+strconv.Itoa(tc.base))
		setWin(c, "w1")
		rec.calls = nil
		err := runCmd(c, SrcPrompt, tc.line)
		what := fmt.Sprintf("base %d: %s", tc.base, tc.line)
		checkCalls(t, what, shownAsFocus(c, "w1", rec.calls), tc.want...)
		if msg := fmt.Sprint(err); err != nil && msg != tc.err || err == nil && tc.err != "" {
			t.Errorf("%s: error %v, want %q", what, err, tc.err)
		}
	}
}

// -k is refused as only trex's (a config file skips it); a flag neither
// has is an error.
func TestMoveWindowRefusals(t *testing.T) {
	for line, unsup := range map[string]bool{
		"move-window -k -t 0": true,
		"movew -dk":           true,
		"move-window -x":      false,
		"swap-window -a":      false,
		"move-window a":       false,
	} {
		if _, err := commands.Parse(line); err == nil || onlyTrex(err) != unsup {
			t.Errorf("%s: %v: only trex's %v, want %v", line, err, onlyTrex(err), unsup)
		}
	}
	_, err := commands.Parse("move-window -k")
	if !errors.Is(err, command.ErrUnsupported) {
		t.Errorf("-k: %v", err)
	}
	for _, line := range []string{"move-window -abdr -s 0 -t 1", "swapw -d -s 0 -t 1"} {
		if _, err := commands.Parse(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
}

// swap-window's calls, from w1 of four: side by side, one move; further
// apart, two, the second once the first is answered; the active window
// as tmux leaves it.
func TestSwapWindowCalls(t *testing.T) {
	ids := []string{"w0", "w1", "w2", "w3"}
	for _, tc := range []struct {
		line  string
		want  []call
		order []string
	}{
		// Side by side: one call. w1 active and swapped: the other one
		// takes its place as the active window, unless -d.
		{"swap-window -t 2", []call{moveWin("w2", "w1"), focusWin("w2")}, []string{"w0", "w2", "w1", "w3"}},
		{"swapw -s 2 -t 1", []call{moveWin("w2", "w1"), focusWin("w2")}, []string{"w0", "w2", "w1", "w3"}},
		{"swap-window -d -t 2", []call{moveWin("w2", "w1")}, []string{"w0", "w2", "w1", "w3"}},
		{"swap-window -t 0", []call{moveWin("w1", "w0"), focusWin("w0")}, []string{"w1", "w0", "w2", "w3"}},
		{"swap-window -s 2 -t 3", []call{moveWin("w3", "w2")}, []string{"w0", "w1", "w3", "w2"}},
		// -d: the -s window becomes the active one.
		{"swap-window -d -s 2 -t 3", []call{moveWin("w3", "w2"), focusWin("w2")}, []string{"w0", "w1", "w3", "w2"}},
		// Further apart: two calls, the later window first.
		{"swap-window -s 0 -t 3", []call{moveWin("w3", "w0"), moveWin("w0", "")}, []string{"w3", "w1", "w2", "w0"}},
		{"swap-window -s 3 -t 0", []call{moveWin("w3", "w0"), moveWin("w0", "")}, []string{"w3", "w1", "w2", "w0"}},
		{"swap-window -s 0 -t 2", []call{moveWin("w2", "w0"), moveWin("w0", "w3")}, []string{"w2", "w1", "w0", "w3"}},
		{"swap-window -t 3", []call{moveWin("w3", "w1"), moveWin("w1", ""), focusWin("w3")}, []string{"w0", "w3", "w2", "w1"}},
		{"swap-window -d -s 3 -t 0", []call{moveWin("w3", "w0"), moveWin("w0", ""), focusWin("w3")}, []string{"w3", "w1", "w2", "w0"}},
		// The same window: nothing.
		{"swap-window", nil, ids},
		{"swap-window -t 1", nil, ids},
		{"swap-window -d -s b -t 1", nil, ids},
	} {
		c, rec := fourWindowClient(t)
		setWin(c, "w1")
		rec.calls = nil
		if err := runCmd(c, SrcPrompt, tc.line); err != nil {
			t.Errorf("%s: %v", tc.line, err)
		}
		pump(c) // the second call goes out from the first's answer
		checkCalls(t, tc.line, shownAsFocus(c, "w1", rec.calls), tc.want...)
		if got := applyMoves(t, ids, rec.calls); !slices.Equal(got, tc.order) {
			t.Errorf("%s: order %v, want %v", tc.line, got, tc.order)
		}
	}
	for line, want := range map[string]string{
		"swap-window -t 9":       "can't find window: 9",
		"swap-window -s x":       "can't find window: x",
		"swap-window -t other:0": "can't find session: other",
		"swap-window -t =":       "swap-window: no mouse target",
		"swap-window -s =":       "swap-window: no mouse target",
	} {
		c, rec := fourWindowClient(t)
		rec.calls = nil
		if err := runCmd(c, SrcPrompt, line); fmt.Sprint(err) != want {
			t.Errorf("%s: %v, want %s", line, err, want)
		}
		checkCalls(t, line, rec.calls)
	}
}

// fourWindows adds w2 (b3) and w3 (b4) to the fake server's two windows.
func fourWindows(f *fakeRex) {
	f.layout.Windows = append(f.layout.Windows, oneBlockWindow("w2", "b3", ""), oneBlockWindow("w3", "b4", ""))
}

// orderOf is the fake server's window order. (Which window is the
// session's active one doesn't follow trex's window changes: ownwin.go.)
func orderOf(f *fakeRex) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, w := range f.layout.Windows {
		out = append(out, w.WindowID)
	}
	return out
}

// unstarred is order without the * marking trex's window.
func unstarred(order []string) []string {
	var out []string
	for _, s := range order {
		out = append(out, strings.TrimSuffix(s, "*"))
	}
	return out
}

// moveClient is a loop client on the fake server with four windows,
// w0 active and w1 the last window, its loop started.
func moveClient(t *testing.T) (*Client, *fakeRex, *fakeLink) {
	t.Helper()
	c, f, l := loopClient(t, paneCalls, fourWindows)
	startLoop(t, c)
	synctest.Wait()
	for _, line := range []string{"select-window -t 1", "select-window -t 0"} {
		if err := runOnLoop(t, c, SrcKey, line); err != nil {
			t.Fatal(err)
		}
		settle(time.Second)
	}
	l.sent()
	return c, f, l
}

// checkSynced fails unless c's view is the server's revision, in the
// server's window order.
func checkSynced(t *testing.T, c *Client, f *fakeRex) {
	t.Helper()
	rev, want := f.revision(), orderOf(f)
	onLoop(t, c, func() {
		var got []string
		for _, w := range c.view.Windows {
			got = append(got, w.WindowID)
		}
		if c.view.Revision != rev || !slices.Equal(got, want) {
			t.Errorf("view %d %v, server %d %v", c.view.Revision, got, rev, want)
		}
	})
}

// On the fake server: trex's window (* in the orders) and the last
// window are by ID, so they follow the windows moved; a window moved by
// -s is selected, and the one it replaces becomes the last.
func TestMoveWindowOnServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := moveClient(t)
		steps := []struct {
			line         string
			order        []string
			active, last string
		}{
			{"move-window -t 3", []string{"w1", "w2", "w3", "w0*"}, "w0", "w1"},
			{"move-window -s 2 -t 0", []string{"w3*", "w1", "w2", "w0"}, "w3", "w0"},
			{"move-window -d -s 3 -t 1", []string{"w3*", "w0", "w1", "w2"}, "w3", "w0"},
			{"swap-window -s 0 -t 3", []string{"w2*", "w0", "w1", "w3"}, "w2", "w3"},
			{"swap-window -d -s 1 -t 2", []string{"w2", "w1", "w0*", "w3"}, "w0", "w2"},
		}
		for _, s := range steps {
			if err := runOnLoop(t, c, SrcPrompt, s.line); err != nil {
				t.Fatal(err)
			}
			settle(time.Second)
			if got := orderOf(f); !slices.Equal(got, unstarred(s.order)) {
				t.Errorf("%s: server %v, want %v", s.line, got, s.order)
			}
			checkSynced(t, c, f)
			if st := stateOf(t, c); st.active != s.active || st.last != s.last {
				t.Errorf("%s: active %s, last %s, want %s, %s", s.line, st.active, st.last, s.active, s.last)
			}
		}
	})
}

// In a list, the command after move-window or swap-window sees the view
// it made, after both of swap-window's calls: :0 is the moved window.
// Each move is held until the test answers it, and the rename waits for
// the last.
func TestMoveWindowList(t *testing.T) {
	for _, tc := range []struct {
		line  string
		moves int
		calls []string
	}{
		{"move-window -t 0 -s 2 -d ; rename-window -t 0 x", 1,
			[]string{"session.move_window w2", "session.set_window_label w2"}},
		{"swap-window -s 0 -t 3 ; rename-window -t 0 x", 2,
			[]string{"session.move_window w3", "session.move_window w0", "session.set_window_label w3"}},
		{"swap-window -s 0 -t 1 ; rename-window -t 0 x", 1,
			[]string{"session.move_window w1", "session.set_window_label w1"}},
	} {
		t.Run(tc.line, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, _, l := moveClient(t)
				hold(l, "session.move_window")
				if err := runOnLoop(t, c, SrcPrompt, tc.line); err != nil {
					t.Fatal(err)
				}
				settle(time.Second)
				var got []string
				for i := range tc.moves {
					got = append(got, viewCallsOf(l.sent())...)
					if slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, "session.set_window_label") }) {
						t.Fatalf("move %d: renamed before it was answered: %v", i, got)
					}
					l.releaseOne()
					settle(time.Second)
				}
				got = append(got, viewCallsOf(l.sent())...)
				if !slices.Equal(got, tc.calls) {
					t.Errorf("sent %v, want %v", got, tc.calls)
				}
				if n := listsWaiting(t, c); n != 0 {
					t.Errorf("%d lists still waiting", n)
				}
			})
		})
	}
}

// swap-window's second call refused: the first has happened, and the
// rest of the list is dropped, as after any refusal.
func TestSwapWindowSecondRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := moveClient(t)
		hold(l, "session.move_window")
		if err := runOnLoop(t, c, SrcPrompt, "swap-window -s 0 -t 3 ; rename-window x"); err != nil {
			t.Fatal(err)
		}
		settle(time.Second)
		l.releaseOne() // the first; the second goes out, held too
		settle(time.Second)
		l.refuseHeld(&rex.APIError{Code: "not_found", Message: "window w0 not found", Status: 404})
		settle(time.Second)
		// The selection goes with the second move (trex's alone), and stands.
		if got, want := viewCallsOf(l.sent()), []string{"session.move_window w3", "session.move_window w0"}; !slices.Equal(got, want) {
			t.Errorf("sent %v, want %v", got, want)
		}
		if st := stateOf(t, c); st.active != "w3" {
			t.Errorf("shown %s, want w3", st.active)
		}
		if got, want := orderOf(f), []string{"w3", "w0", "w1", "w2"}; !slices.Equal(got, want) {
			t.Errorf("server %v, want %v", got, want)
		}
		checkSynced(t, c, f)
		if n := listsWaiting(t, c); n != 0 {
			t.Errorf("%d lists still waiting", n)
		}
	})
}

// prefix . prompts for a target, as tmux's command-prompt -T target, and
// moves the current window there; help shows tmux's note.
func TestMoveWindowPrefixDot(t *testing.T) {
	c, rec := fourWindowClient(t)
	setWin(c, "w2")
	press(c, "ctrl+b", ".")
	p, ok := c.overlay.(*Prompt)
	if !ok {
		t.Fatalf("overlay %T", c.overlay)
	}
	if p.opts.Type != "target" || len(p.opts.Fields) != 1 || p.opts.Fields[0].Label != "(move-window) " {
		t.Errorf("prompt %+v", p.opts)
	}
	typeText(c, "0")
	press(c, "Enter")
	checkCalls(t, "prefix . 0", rec.calls, moveWin("w2", "w0"))
	c.w, c.h = 80, 24
	press(c, "ctrl+b", "?")
	if h := openedHelp(t, c); !hasLine(h, "C-b .", "Move the current window") {
		t.Errorf("lines %+v", h.lines)
	}
}
