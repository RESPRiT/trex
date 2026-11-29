package client

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

// moveJSON is session.move_block's payload for src beside dst, with
// ratio if not "".
func moveJSON(src, dst, direction, side, ratio string) string {
	r := ""
	if ratio != "" {
		r = `,"ratio":` + ratio
	}
	return `{"anchor_block_id":"` + dst + `","block_id":"` + src + `","direction":"` + direction + `"` + r + `,"session_id":"sess","side":"` + side + `"}`
}

// join-pane's one call, from its flags and targets, on testView (w0: b0
// focused, b2; w1: b1), and its errors, which send nothing.
func TestJoinPaneCalls(t *testing.T) {
	move := func(src, dst, direction, side, ratio string) []call {
		return []call{{"session.move_block", moveJSON(src, dst, direction, side, ratio)}}
	}
	for _, tt := range []struct {
		cmd  string
		want []call
		err  string
	}{
		// Defaults: -t the current pane, below it (-v).
		{"join-pane -s :1", move("b1", "b0", "vertical", "after", ""), ""},
		{"joinp -s :1.0", move("b1", "b0", "vertical", "after", ""), ""},
		{"join-pane -v -s :1", move("b1", "b0", "vertical", "after", ""), ""},
		{"join-pane -h -s :1", move("b1", "b0", "horizontal", "after", ""), ""},
		{"join-pane -b -s :1", move("b1", "b0", "vertical", "before", ""), ""},
		{"join-pane -hb -s :1", move("b1", "b0", "horizontal", "before", ""), ""},
		{"join-pane -h -v -s :1", move("b1", "b0", "horizontal", "after", ""), ""}, // -h wins, as in tmux
		// The size is the moved pane's: after, the ratio is the rest.
		{"join-pane -l 30% -s :1", move("b1", "b0", "vertical", "after", "0.7"), ""},
		{"join-pane -p 30 -s :1", move("b1", "b0", "vertical", "after", "0.7"), ""},
		{"join-pane -b -p 30 -s :1", move("b1", "b0", "vertical", "before", "0.3"), ""},
		{"join-pane -h -b -l 25% -s :1", move("b1", "b0", "horizontal", "before", "0.25"), ""},
		{"join-pane -l 1% -p 50 -s :1", move("b1", "b0", "vertical", "after", "0.99"), ""}, // -l wins
		{"join-pane -l 99% -s :1", move("b1", "b0", "vertical", "after", "0.01"), ""},
		// No -s: the current pane; -t another window or pane.
		{"join-pane -t :1", move("b0", "b1", "vertical", "after", ""), ""},
		{"join-pane -h -t .1", move("b0", "b2", "horizontal", "after", ""), ""},
		{"join-pane -s .1", move("b2", "b0", "vertical", "after", ""), ""},
		{"join-pane -s :1 -t .1", move("b1", "b2", "vertical", "after", ""), ""},
		// Errors.
		{"join-pane", nil, "source and target panes must be different"},
		{"join-pane -s .0 -t :0.0", nil, "source and target panes must be different"},
		{"join-pane -s :5", nil, "can't find window: 5"},
		{"join-pane -s :1 -t .7", nil, "can't find pane: 7"},
		{"join-pane -s '~'", nil, "no marked target"},
		{"join-pane -s =", nil, "join-pane: no mouse target"},
		{"join-pane -t = -s :1", nil, "join-pane: no mouse target"},
		{"join-pane -l abc% -s :1", nil, "size invalid"},
		{"join-pane -p abc -s :1", nil, "size invalid"},
		{"join-pane -l -5% -s :1", nil, "size too small"},
		{"join-pane -l 150% -s :1", nil, "size too large"},
		{"join-pane -p 99999999999999999999 -s :1", nil, "size too large"},
		{"join-pane -l 30 -s :1", nil, "join-pane -l: a size in cells: not supported in trex (give a percentage, -l 30%)"},
		{"join-pane -l 0% -s :1", nil, "join-pane: a size of 0%: not supported in trex (1% to 99%)"},
		{"join-pane -p 100 -s :1", nil, "join-pane: a size of 100%: not supported in trex (1% to 99%)"},
		{"join-pane -f -s :1", nil, "command join-pane: unknown flag -f (usage: join-pane [-bhv] [-l size%] [-p percentage] [-s src-pane] [-t dst-pane])"},
		{"join-pane -d -s :1", nil, "command join-pane: unknown flag -d (usage: join-pane [-bhv] [-l size%] [-p percentage] [-s src-pane] [-t dst-pane])"},
	} {
		c, rec := testClient(t, "ctrl+b")
		err := runCmd(c, SrcPrompt, tt.cmd)
		checkCalls(t, tt.cmd, withoutResizes(rec.calls), tt.want...) // a pane joined with its focus shows its new window
		if msg := fmt.Sprint(err); err != nil && msg != tt.err || err == nil && tt.err != "" {
			t.Errorf("%s: error %v, want %q", tt.cmd, err, tt.err)
		}
	}
}

// What only trex can't do is refused as unsupported (a config file skips
// it), as are the flags tmux has and trex doesn't (-d, -f); a bad size is
// an error, as in tmux.
func TestJoinPaneRefusals(t *testing.T) {
	for line, unsup := range map[string]bool{
		"join-pane -l 30":   true,
		"join-pane -p 0":    true,
		"join-pane -l 100%": true,
		"join-pane -d":      true,
		"join-pane -f":      true,
		"move-pane -s :1":   true, // a later step
		"break-pane":        true,
		"join-pane -l 101%": false,
		"join-pane -l x%":   false,
		"join-pane -x":      false,
		"join-pane -s :1 a": false,
	} {
		if _, err := commands.Parse(line); err == nil || onlyTrex(err) != unsup {
			t.Errorf("%s: %v: only trex's %v, want %v", line, err, onlyTrex(err), unsup)
		}
	}
	for _, line := range []string{"join-pane -l 50%", "join-pane -p 50 -h", "joinp -bhv -s :1 -t :0.1"} {
		if _, err := commands.Parse(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
}

// A floating destination for a tiled source is refused before anything
// is sent. (A floating source is tiled again: TestJoinPane in
// float_commands_test.go.)
func TestJoinPaneFloating(t *testing.T) {
	for _, line := range []string{"join-pane -s :1 -t .2", "join-pane -t .2"} {
		c, rec := testClient(t, "ctrl+b")
		w := &c.view.Windows[0]
		w.Layers = append(w.Layers, rex.Layer{Kind: "floating", Blocks: []rex.Block{{BlockID: "b3"}}})
		err := runCmd(c, SrcPrompt, line)
		if !errors.Is(err, errJoinFloating) || err.Error() != "join-pane: floating panes are not supported yet" {
			t.Errorf("%s: %v", line, err)
		}
		checkCalls(t, line, rec.calls)
	}
}

// windowsOf is the server's windows, each as its window ID, its focused
// block and its layout tree, with the active window first marked "*".
func windowsOf(f *fakeRex) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var tree func(n *rex.Node) string
	tree = func(n *rex.Node) string {
		if n.Split == nil {
			return n.BlockID
		}
		return fmt.Sprintf("%c%g(%s,%s)", n.Split.Direction[0], n.Split.Ratio, tree(&n.Split.Before), tree(&n.Split.After))
	}
	var out []string
	for _, w := range f.layout.Windows {
		mark := ""
		if w.WindowID == f.layout.ActiveWindowID {
			mark = "*"
		}
		zoom := ""
		if w.TiledZoomedBlockID != "" {
			zoom = " zoom " + w.TiledZoomedBlockID
		}
		out = append(out, mark+w.WindowID+" "+w.FocusedBlockID+zoom+" "+tree(w.Tiled().Layout))
	}
	return out
}

// Through the loop, on the fake server's move_block (as a Rex server
// does it): within the window and across windows, the emptied window
// closing, the focus moving only with a pane that had it, and trex's
// view following.
func TestJoinPaneServer(t *testing.T) {
	twoInW1 := func(f *fakeRex) {
		w := &f.layout.Windows[1]
		w.TiledZoomedBlockID, w.ZoomedBlockID = "", ""
		w.Layers[0].Layout = &rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
			Before: rex.Node{BlockID: "b1"}, After: rex.Node{BlockID: "b3"}}}
		w.Layers[0].Blocks = append(w.Layers[0].Blocks, rex.Block{BlockID: "b3", Owner: "me"})
	}
	for _, tc := range []struct {
		line  string
		setup func(*fakeRex)
		want  []string
	}{
		// The source the only pane of its window: it closes, and the
		// focus comes with the pane.
		{"join-pane -s :1", nil, []string{"*w0 b1 h0.5(v0.5(b0,b1),b2)"}},
		{"join-pane -h -b -p 30 -s :1", nil, []string{"*w0 b1 h0.5(h0.3(b1,b0),b2)"}},
		// Within the window: the focused pane keeps the focus.
		{"join-pane -s .1 -v -b", nil, []string{"*w0 b0 v0.5(b2,b0)", "w1 b1 zoom b1 b1"}},
		{"join-pane -h -t .1", nil, []string{"*w0 b0 h0.5(b2,b0)", "w1 b1 zoom b1 b1"}},
		// The current pane to another window: it goes with the focus,
		// which ends the zoom there.
		{"join-pane -t :1", nil, []string{"w0 b2 b2", "*w1 b0 v0.5(b1,b0)"}},
		// A pane that wasn't its window's focused one: the focus stays.
		{"join-pane -s :1.1 -l 25%", twoInW1, []string{"*w0 b0 h0.5(v0.75(b0,b3),b2)", "w1 b1 b1"}},
	} {
		t.Run(tc.line, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				setup := []func(*fakeRex){paneCalls}
				if tc.setup != nil {
					setup = append(setup, tc.setup)
				}
				c, f, l := loopClient(t, setup...)
				startLoop(t, c)
				synctest.Wait()
				l.sent()
				if err := runOnLoop(t, c, SrcPrompt, tc.line); err != nil {
					t.Fatal(err)
				}
				settle(time.Second)
				if got := windowsOf(f); !slices.Equal(got, tc.want) {
					t.Errorf("server: %q, want %q", got, tc.want)
				}
				rev := f.revision()
				onLoop(t, c, func() {
					if c.view.Revision != rev {
						t.Errorf("view at %d, server at %d", c.view.Revision, rev)
					}
				})
			})
		})
	}
}

// In a list, the command after join-pane sees the view it made: .2 is a
// pane only once b1 has joined window 0.
func TestJoinPaneList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		if err := runOnLoop(t, c, SrcPrompt, "join-pane -s :1 ; select-pane -t .2"); err != nil {
			t.Fatal(err)
		}
		settle(time.Second)
		if got, want := viewCallsOf(l.sent()), []string{"session.move_block b1", "session.focus_block b2"}; !slices.Equal(got, want) {
			t.Errorf("sent %v, want %v", got, want)
		}
		if n := listsWaiting(t, c); n != 0 {
			t.Errorf("%d lists still waiting", n)
		}
	})
}

// break-pane stays out until Rex moves a pane to a new window in one
// call: tmux's name and alias say not supported, and prefix !, which
// tmux binds to it, is unbound.
func TestBreakPaneUnsupported(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	for _, line := range []string{"break-pane", "breakp -d", "break-pane -s :1"} {
		err := runCmd(c, SrcPrompt, line)
		if !errors.Is(err, command.ErrUnsupported) || err.Error() != "not supported in trex: break-pane" {
			t.Errorf("%s: %v", line, err)
		}
	}
	tables, err := defaultTables("ctrl+b")
	if err != nil {
		t.Fatal(err)
	}
	if b := tables.Find("prefix").Lookup("!"); b != nil {
		t.Errorf("prefix ! bound to %s", b.Cmds)
	}
	press(c, "ctrl+b", "!")
	checkCalls(t, "prefix !", rec.calls)
}
