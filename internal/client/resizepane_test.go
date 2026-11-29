package client

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/rex"
)

// Layouts of w0 for resize-pane and swap-pane, in the fake server's
// 40x9 window, with split IDs so a test can follow each line.

// row2 is testView's b0 | b2 (s0).
func row2(f *fakeRex) { splitIDs(f) }

// col2 is b0 above b2 (s0).
func col2(f *fakeRex) {
	splitIDs(f)
	f.layout.Windows[0].Layers[0].Layout.Split.Direction = "vertical"
}

// row3 is b0 | b2 | b3, as Rex splits right twice: s0 holds b0 and s1,
// which holds b2 | b3.
func row3(f *fakeRex) {
	l := &f.layout.Windows[0].Layers[0]
	l.Layout = &rex.Node{Split: &rex.Split{SplitID: "s0", Direction: "horizontal", Ratio: 0.5,
		Before: rex.Node{BlockID: "b0"},
		After: rex.Node{Split: &rex.Split{SplitID: "s1", Direction: "horizontal", Ratio: 0.5,
			Before: rex.Node{BlockID: "b2"}, After: rex.Node{BlockID: "b3"}}}}}
	l.Blocks = append(l.Blocks, rex.Block{BlockID: "b3", Owner: "me"})
}

// grid4 is b0 | b2 above b3 | b4: s0 (vertical) holds s1 (b0 | b2) and
// s2 (b3 | b4).
func grid4(f *fakeRex) {
	l := &f.layout.Windows[0].Layers[0]
	l.Layout = &rex.Node{Split: &rex.Split{SplitID: "s0", Direction: "vertical", Ratio: 0.5,
		Before: rex.Node{Split: &rex.Split{SplitID: "s1", Direction: "horizontal", Ratio: 0.5,
			Before: rex.Node{BlockID: "b0"}, After: rex.Node{BlockID: "b2"}}},
		After: rex.Node{Split: &rex.Split{SplitID: "s2", Direction: "horizontal", Ratio: 0.5,
			Before: rex.Node{BlockID: "b3"}, After: rex.Node{BlockID: "b4"}}}}}
	l.Blocks = append(l.Blocks, rex.Block{BlockID: "b3", Owner: "me"}, rex.Block{BlockID: "b4", Owner: "me"})
}

// zoomed zooms w0's layout on b0.
func zoomed(f *fakeRex) {
	f.layout.Windows[0].TiledZoomedBlockID, f.layout.Windows[0].ZoomedBlockID = "b0", "b0"
}

// lines is where c's layout draws each split's line, by ID.
func lines(c *Client) map[string]int {
	out := map[string]int{}
	for _, id := range []string{"s0", "s1", "s2"} {
		if p := linePos(c, id); p >= 0 {
			out[id] = p
		}
	}
	return out
}

// runResize runs line on a loop client of layout, after setup, and
// returns the lines before and after, the calls and the error.
func runResize(t *testing.T, line string, setup ...func(*fakeRex)) (before, after map[string]int, calls []call, err error) {
	c, _, l := loopClient(t, append([]func(*fakeRex){paneCalls}, setup...)...)
	startLoop(t, c)
	synctest.Wait()
	onLoop(t, c, func() { before = lines(c) })
	l.calls = nil
	err = runOnLoop(t, c, SrcKey, line)
	settle(time.Second)
	onLoop(t, c, func() { after = lines(c) })
	return before, after, l.recorded(), err
}

// moved is the lines of after that aren't where before has them, as
// "id+n" or "id-n".
func moved(before, after map[string]int) []string {
	var out []string
	for _, id := range []string{"s0", "s1", "s2"} {
		if d := after[id] - before[id]; d != 0 {
			out = append(out, fmt.Sprintf("%s%+d", id, d))
		}
	}
	return out
}

// Each direction moves the border tmux moves, by the adjustment (1 by
// default): the pane's right (bottom) border, or its left (top) one for
// the last pane of its row (column), in 2-, 3- and 4-pane layouts. A
// pane with no border that way, or alone, changes nothing, silently, as
// in tmux 3.4; of two directions, tmux's first (-L, -R, -U, -D) counts.
func TestResizePaneDirections(t *testing.T) {
	type layoutFn = func(*fakeRex)
	single := func(f *fakeRex) {
		l := &f.layout.Windows[0].Layers[0]
		l.Layout, l.Blocks = &rex.Node{BlockID: "b0"}, l.Blocks[:1]
	}
	for _, tt := range []struct {
		layout string
		setup  layoutFn
		cmd    string
		want   []string
	}{
		{"row2", row2, "resize-pane -R", []string{"s0+1"}},
		{"row2", row2, "resize-pane -L", []string{"s0-1"}},
		{"row2", row2, "resize-pane -t :.1 -L 3", []string{"s0-3"}},
		{"row2", row2, "resize-pane -t :.1 -R 3", []string{"s0+3"}},
		{"row2", row2, "resize-pane -U", nil},
		{"row2", row2, "resize-pane -D 4", nil},
		{"row2", row2, "resize-pane -L -R 2", []string{"s0-2"}},
		{"row2", row2, "resize-pane -D -R 2", []string{"s0+2"}},
		{"col2", col2, "resize-pane -D", []string{"s0+1"}},
		{"col2", col2, "resize-pane -U 2", []string{"s0-2"}},
		{"col2", col2, "resize-pane -t :.1 -U", []string{"s0-1"}},
		{"col2", col2, "resize-pane -t :.1 -D 2", []string{"s0+2"}},
		{"col2", col2, "resize-pane -R", nil},
		{"row3", row3, "resize-pane -R", []string{"s0+1"}},
		{"row3", row3, "resize-pane -L 2", []string{"s0-2"}},
		{"row3", row3, "resize-pane -t :.1 -R", []string{"s1+1"}},
		{"row3", row3, "resize-pane -t :.1 -L 2", []string{"s1-2"}},
		{"row3", row3, "resize-pane -t :.2 -R", []string{"s1+1"}},
		{"row3", row3, "resize-pane -t :.2 -L 3", []string{"s1-3"}},
		{"row3", row3, "resize-pane -t :.2 -U", nil},
		{"grid4", grid4, "resize-pane -D", []string{"s0+1"}},
		{"grid4", grid4, "resize-pane -U 2", []string{"s0-2"}},
		{"grid4", grid4, "resize-pane -t :.1 -D", []string{"s0+1"}},
		{"grid4", grid4, "resize-pane -t :.2 -D", []string{"s0+1"}},
		{"grid4", grid4, "resize-pane -t :.3 -U", []string{"s0-1"}},
		{"grid4", grid4, "resize-pane -R", []string{"s1+1"}},
		{"grid4", grid4, "resize-pane -t :.1 -R 2", []string{"s1+2"}},
		{"grid4", grid4, "resize-pane -t :.2 -R", []string{"s2+1"}},
		{"grid4", grid4, "resize-pane -t :.3 -L 3", []string{"s2-3"}},
		{"single", single, "resize-pane -R", nil},
		{"single", single, "resize-pane -U 3", nil},
	} {
		synctest.Test(t, func(t *testing.T) {
			before, after, calls, err := runResize(t, tt.cmd, tt.setup)
			got := moved(before, after)
			if tt.layout == "row3" && len(tt.want) == 1 && tt.want[0][:2] == "s0" {
				// s1 is inside s0's after side, and keeps its ratio there:
				// its line may move a cell as the side's width changes.
				got = slices.DeleteFunc(got, func(m string) bool { return m[:2] == "s1" })
			}
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("%s: %s moved %v (err %v), want %v", tt.layout, tt.cmd, got, err, tt.want)
			}
			if n := len(resizes(t, calls)); n != len(tt.want) {
				t.Errorf("%s: %s sent %d resizes", tt.layout, tt.cmd, n)
			}
		})
	}
}

// -x and -y size the pane by its own border, as tmux's
// layout_resize_pane_to: the line after the pane, or before it for the
// last pane of its row; a percentage is of the window's width (40) or
// height (9); the line stops at the sides' minimums.
func TestResizePaneSize(t *testing.T) {
	for _, tt := range []struct {
		setup func(*fakeRex)
		cmd   string
		want  map[string]int
	}{
		{row2, "resize-pane -x 30", map[string]int{"s0": 30}},
		{row2, "resize-pane -t :.1 -x 30", map[string]int{"s0": 9}},
		{row2, "resize-pane -x 25%", map[string]int{"s0": 10}},
		{row2, "resize-pane -x 0", map[string]int{"s0": 1}},
		{row2, "resize-pane -x 100", map[string]int{"s0": 38}},
		{row2, "resize-pane -y 3", map[string]int{"s0": 20}},
		{col2, "resize-pane -y 3", map[string]int{"s0": 3}},
		{col2, "resize-pane -t :.1 -y 2", map[string]int{"s0": 6}},
		{grid4, "resize-pane -t :.3 -x 10 -y 3", map[string]int{"s0": 5, "s1": 20, "s2": 29}},
		{row2, "resize-pane -x 30 -L 2", map[string]int{"s0": 28}},
	} {
		synctest.Test(t, func(t *testing.T) {
			_, after, _, err := runResize(t, tt.cmd, tt.setup)
			for id, p := range tt.want {
				if after[id] != p || err != nil {
					t.Errorf("%s: %s at %d (err %v), want %d", tt.cmd, id, after[id], err, p)
				}
			}
		})
	}
}

// Three quick presses add up to three cells, sent as the server keeps
// up (one call out at a time); far past a side's minimum, the line
// stops there.
func TestResizePaneRepeats(t *testing.T) {
	for _, tt := range []struct {
		cmds []string
		want int
	}{
		{[]string{"resize-pane -R", "resize-pane -R", "resize-pane -R"}, 23},
		{[]string{"resize-pane -R 5", "resize-pane -L 2"}, 23},
		{[]string{"resize-pane -R 100"}, 38},
		{[]string{"resize-pane -L 100", "resize-pane -L"}, 1},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, _, l := loopClient(t, paneCalls, row2)
			startLoop(t, c)
			synctest.Wait()
			hold(l, "session.resize_pane")
			for _, cmd := range tt.cmds {
				if err := runOnLoop(t, c, SrcKey, cmd); err != nil {
					t.Fatal(err)
				}
			}
			for range len(tt.cmds) + 1 {
				if l.heldCount() > 0 {
					l.releaseOne()
				}
				settle(time.Second)
			}
			onLoop(t, c, func() {
				if p := linePos(c, "s0"); p != tt.want {
					t.Errorf("%v: line at %d, want %d", tt.cmds, p, tt.want)
				}
			})
		})
	}
}

// A zoomed window is unzoomed, as tmux unzooms it, with the call -Z
// sends for the focused pane, and the border moves as in the layout.
// -Z still toggles, alone.
func TestResizePaneZoomed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		before, after, calls, err := runResize(t, "resize-pane -R 2", row2, zoomed)
		if err != nil || len(before) != 0 || after["s0"] != 22 {
			t.Errorf("lines %v then %v, err %v", before, after, err)
		}
		want := []string{"session.zoom_block w0", "session.resize_pane"}
		if got := viewCallsOf(calls); len(got) != 2 || got[0] != want[0] || !strings.HasPrefix(got[1], want[1]) {
			t.Errorf("calls %v, want %v", got, want)
		}
		if i := slices.IndexFunc(calls, func(cl call) bool { return cl.Method == "session.zoom_block" }); i < 0 || !strings.Contains(calls[i].Payload, `"zoom":false`) {
			t.Errorf("zoom_block in %v", calls)
		}
	})
	// No border that way: unzoomed all the same, as in tmux.
	synctest.Test(t, func(t *testing.T) {
		_, _, calls, _ := runResize(t, "resize-pane -U", row2, zoomed)
		if got := viewCallsOf(calls); !slices.Equal(got, []string{"session.zoom_block w0"}) {
			t.Errorf("calls %v", got)
		}
	})
}

// A floating pane's box is resized (resizeFloat, float_commands_test.go
// has the details).
func TestResizePaneFloating(t *testing.T) {
	c, rec := floatClient(t, 80, 24, nil, "")
	for _, line := range []string{"resize-pane -R", "resize-pane -t :.2 -U 3", "resize-pane -x 10"} {
		rec.calls = nil
		if err := runCmd(c, SrcPrompt, line); err != nil || len(rec.calls) != 1 || rec.calls[0].Method != "session.resize_layer" {
			t.Errorf("%s: %v %v", line, err, rec.calls)
		}
	}
	rec.calls = nil
	// a tiled pane in the same window resizes
	if err := runCmd(c, SrcPrompt, "resize-pane -t :.0 -R"); err != nil || len(resizes(t, rec.calls)) != 1 {
		t.Errorf("tiled: %v, %v", err, rec.calls)
	}
}

// What can't parse is refused before anything runs, in tmux's words.
func TestResizePaneCheck(t *testing.T) {
	for line, want := range map[string]string{
		"resize-pane -R x":        "resize-pane: adjustment invalid",
		"resize-pane -R 0":        "resize-pane: adjustment too small",
		"resize-pane 99999999999": "resize-pane: adjustment too large",
		"resize-pane -x abc":      "resize-pane: width invalid",
		"resize-pane -x -3":       "resize-pane: width too small",
		"resize-pane -x 101%":     "resize-pane: width too large",
		"resize-pane -y 1x":       "resize-pane: height invalid",
		"resize-pane -R 1 2":      "resize-pane: too many arguments",
	} {
		_, err := commands.Parse(line)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
	}
	for _, line := range []string{"resizep -U 5", "resize-pane -x 50%", "resize-pane -y 0", "resize-pane 3"} {
		if _, err := commands.Parse(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
}

// In a list, the command after a resize sees it: the split waits for
// the resize's answer and its view.
func TestResizePaneInList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, paneCalls, row2)
		startLoop(t, c)
		synctest.Wait()
		hold(l, "session.resize_pane")
		l.calls = nil
		runOnLoop(t, c, SrcKey, "resize-pane -R 5 ; split-window")
		settle(time.Second)
		if m := methods(l.recorded()); slices.Contains(m, "session.new_split") {
			t.Fatalf("split before the resize was answered: %v", m)
		}
		l.releaseOne()
		settle(time.Second)
		m := methods(l.recorded())
		if i, j := slices.Index(m, "session.resize_pane"), slices.Index(m, "session.new_split"); i < 0 || j < i {
			t.Errorf("calls %v", m)
		}
		onLoop(t, c, func() {
			if p := linePos(c, "s0"); p != 25 {
				t.Errorf("line at %d", p)
			}
		})
	})
}

// The bindings arrive from a terminal's bytes: ctrl+arrow and alt+arrow
// as xterm's legacy sequences and the kitty protocol's, after the
// prefix; and repeat: arrows after one prefix, within repeat-time, each
// resize again.
func TestResizePaneKeys(t *testing.T) {
	for _, tt := range []struct {
		name  string
		bytes []string
		want  int
	}{
		{"C-Right legacy", []string{"\x02", "\x1b[1;5C"}, 21},
		{"C-Left legacy", []string{"\x02", "\x1b[1;5D"}, 19},
		{"M-Right legacy", []string{"\x02", "\x1b[1;3C"}, 25},
		{"M-Left legacy", []string{"\x02", "\x1b[1;3D"}, 15},
		{"C-Right kitty", []string{"\x1b[98;5u", "\x1b[1;5:1C"}, 21},
		{"M-Left kitty", []string{"\x1b[98;5u", "\x1b[1;3:1D"}, 15},
		{"C-Right repeated", []string{"\x02", "\x1b[1;5C", "\x1b[1;5C", "\x1b[1;5C"}, 23},
		{"M-Right then C-Left", []string{"\x02", "\x1b[1;3C", "\x1b[1;5D"}, 24},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, _, _ := loopClient(t, paneCalls, row2)
			startLoop(t, c)
			synctest.Wait()
			for _, b := range tt.bytes {
				onLoop(t, c, func() { feed(c, b) })
				settle(10 * time.Millisecond)
			}
			settle(time.Second)
			onLoop(t, c, func() {
				if p := linePos(c, "s0"); p != tt.want {
					t.Errorf("%s: line at %d, want %d", tt.name, p, tt.want)
				}
			})
		})
	}
	// col2: C-Up and M-Down
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := loopClient(t, paneCalls, col2)
		startLoop(t, c)
		synctest.Wait()
		var start int
		onLoop(t, c, func() { start = linePos(c, "s0") })
		for _, b := range []string{"\x02", "\x1b[1;3B", "\x02", "\x1b[1;5A"} {
			onLoop(t, c, func() { feed(c, b) })
			settle(10 * time.Millisecond)
		}
		settle(time.Second)
		onLoop(t, c, func() {
			// row 4, down 5 stops at 7 (b2 keeps a row), up 1
			if p := linePos(c, "s0"); start != 4 || p != 6 {
				t.Errorf("rows: line at %d from %d, want 6 from 4", p, start)
			}
		})
	})
}

// swapView is w0's blocks in pane order, w0's focus and the active
// window, as "b0 b2 b3 / b0 / w0".
func swapView(c *Client) string {
	w := c.view.Window("w0")
	return fmt.Sprintf("%s / %s / %s", strings.Join(paneOrder(w), " "), w.FocusedBlockID, c.view.ActiveWindowID)
}

// runSwap runs lines in turn on a loop client of row3 (focus on b0),
// after setup, and returns the view after each.
func runSwap(t *testing.T, lines []string, setup ...func(*fakeRex)) (views []string, calls []call) {
	c, _, l := loopClient(t, append([]func(*fakeRex){paneCalls, row3}, setup...)...)
	startLoop(t, c)
	synctest.Wait()
	l.calls = nil
	for _, line := range lines {
		if err := runOnLoop(t, c, SrcKey, line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
		settle(time.Second)
		onLoop(t, c, func() { views = append(views, swapView(c)) })
	}
	return views, l.recorded()
}

// swap-pane as tmux 3.4 does it in the same layout (b0 b2 b3, focus on
// b0): -U and -D swap with the pane before or after in pane order,
// wrapping around, and the active pane moves with its pane; -s and -t
// name both, and the -t pane ends active; -d keeps the active place.
func TestSwapPane(t *testing.T) {
	for _, tt := range []struct {
		lines []string
		want  []string
	}{
		{[]string{"swap-pane -D", "swap-pane -D", "swap-pane -D"},
			[]string{"b2 b0 b3 / b0 / w0", "b2 b3 b0 / b0 / w0", "b0 b3 b2 / b0 / w0"}},
		{[]string{"swap-pane -U", "swap-pane -U"},
			[]string{"b3 b2 b0 / b0 / w0", "b3 b0 b2 / b0 / w0"}},
		{[]string{"swap-pane -U -D"}, []string{"b2 b0 b3 / b0 / w0"}},
		{[]string{"swap-pane -d -D"}, []string{"b2 b0 b3 / b2 / w0"}},
		{[]string{"swap-pane -d -U"}, []string{"b3 b2 b0 / b3 / w0"}},
		{[]string{"swap-pane -s :.0 -t :.2"}, []string{"b3 b2 b0 / b3 / w0"}},
		{[]string{"swap-pane -t :.2"}, []string{"b3 b2 b0 / b3 / w0"}},
		{[]string{"swap-pane -d -t :.2"}, []string{"b3 b2 b0 / b0 / w0"}},
		{[]string{"swap-pane -d -s :.0 -t :.2"}, []string{"b3 b2 b0 / b0 / w0"}},
		{[]string{"swap-pane -s :.1 -t :.2"}, []string{"b0 b3 b2 / b3 / w0"}},
		{[]string{"swap-pane -d -s :.1 -t :.2"}, []string{"b0 b3 b2 / b0 / w0"}},
		{[]string{"swap-pane -s :.2 -t :.0"}, []string{"b3 b2 b0 / b0 / w0"}},
		{[]string{"swap-pane -d -s :.2 -t :.0"}, []string{"b3 b2 b0 / b3 / w0"}},
		{[]string{"swap-pane -t :.0", "swapp -s :.1 -t :.1"}, []string{"b0 b2 b3 / b0 / w0", "b0 b2 b3 / b0 / w0"}},
		{[]string{"swapp -D"}, []string{"b2 b0 b3 / b0 / w0"}},
	} {
		synctest.Test(t, func(t *testing.T) {
			got, calls := runSwap(t, tt.lines)
			if !slices.Equal(got, tt.want) {
				t.Errorf("%v: %q, want %q", tt.lines, got, tt.want)
			}
			if n := strings.Count(fmt.Sprint(methods(calls)), "focus_block"); n > len(tt.lines) {
				t.Errorf("%v: %d focus calls", tt.lines, n)
			}
		})
	}
}

// tmux 3.4 with focus on the middle pane (b2), in one window: without
// -d the -t pane ends focused; with -d the focused pane keeps focus if
// it is -s's (where it went), and if it is -t's the pane that arrived
// in its place takes it; -U and -D take the focused pane as -t.
func TestSwapPaneFocusMiddle(t *testing.T) {
	focusB := func(f *fakeRex) { f.layout.Windows[0].FocusedBlockID = "b2" }
	for _, tt := range []struct{ line, want string }{
		{"swap-pane -s :.1 -t :.2", "b0 b3 b2 / b3 / w0"},
		{"swap-pane -d -s :.1 -t :.2", "b0 b3 b2 / b2 / w0"},
		{"swap-pane -t :.0", "b2 b0 b3 / b0 / w0"},
		{"swap-pane -d -t :.0", "b2 b0 b3 / b2 / w0"},
		{"swap-pane -s :.2 -t :.1", "b0 b3 b2 / b2 / w0"},
		{"swap-pane -d -s :.2 -t :.1", "b0 b3 b2 / b3 / w0"},
		{"swap-pane -s :.0 -t :.2", "b3 b2 b0 / b3 / w0"},
		{"swap-pane -d -s :.0 -t :.2", "b3 b2 b0 / b2 / w0"},
		{"swap-pane -D", "b0 b3 b2 / b2 / w0"},
		{"swap-pane -d -D", "b0 b3 b2 / b3 / w0"},
		{"swap-pane -U", "b2 b0 b3 / b2 / w0"},
		{"swap-pane -d -U", "b2 b0 b3 / b0 / w0"},
	} {
		synctest.Test(t, func(t *testing.T) {
			got, calls := runSwap(t, []string{tt.line}, focusB)
			if len(got) != 1 || got[0] != tt.want {
				t.Errorf("%s: %q, want %q", tt.line, got, tt.want)
			}
			if n := strings.Count(fmt.Sprint(methods(calls)), "focus_block"); n > 1 {
				t.Errorf("%s: %d focus calls", tt.line, n)
			}
		})
	}
}

// Across windows, in one call: the pane that arrives in the current
// window takes the active place, and the current window stays, as in
// tmux; the server alone would follow the focused pane to its window.
func TestSwapPaneWindows(t *testing.T) {
	for _, tt := range []struct {
		line string
		want string
		w1   string
	}{
		{"swap-pane -t :1.0", "b1 b2 b3 / b1 / w0", "b0"},
		{"swap-pane -d -t :1.0", "b1 b2 b3 / b1 / w0", "b0"},
		{"swap-pane -s :1.0", "b1 b2 b3 / b1 / w0", "b0"},
		{"swap-pane -s :1.0 -t :.1", "b0 b1 b3 / b0 / w0", "b2"},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, _, l := loopClient(t, paneCalls, row3, func(f *fakeRex) { f.layout.Windows[1].TiledZoomedBlockID = "" })
			startLoop(t, c)
			synctest.Wait()
			l.calls = nil
			if err := runOnLoop(t, c, SrcKey, tt.line); err != nil {
				t.Fatal(err)
			}
			settle(time.Second)
			onLoop(t, c, func() {
				if got := swapView(c); got != tt.want || strings.Join(paneOrder(c.view.Window("w1")), " ") != tt.w1 {
					t.Errorf("%s: %q, w1 %v; want %q, w1 %s", tt.line, got, paneOrder(c.view.Window("w1")), tt.want, tt.w1)
				}
			})
			if n := strings.Count(fmt.Sprint(methods(l.recorded())), "swap_blocks"); n != 1 {
				t.Errorf("%s: %d swap calls", tt.line, n)
			}
		})
	}
}

// A zoomed window is unzoomed first, as tmux does without -Z; with -Z
// the zoom stays on its pane, which the server keeps.
func TestSwapPaneZoom(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		got, calls := runSwap(t, []string{"swap-pane -D"}, zoomed)
		if want := []string{"b2 b0 b3 / b0 / w0"}; !slices.Equal(got, want) {
			t.Errorf("%q", got)
		}
		if v := viewCallsOf(calls); len(v) != 2 || v[0] != "session.zoom_block w0" {
			t.Errorf("calls %v", v)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, paneCalls, row3, zoomed)
		startLoop(t, c)
		synctest.Wait()
		l.calls = nil
		runOnLoop(t, c, SrcKey, "swap-pane -Z -D")
		settle(time.Second)
		onLoop(t, c, func() {
			if w := c.view.Window("w0"); w.TiledZoomedBlockID != "b0" || swapView(c) != "b2 b0 b3 / b0 / w0" {
				t.Errorf("zoom %q, %s", w.TiledZoomedBlockID, swapView(c))
			}
		})
		if m := methods(l.recorded()); slices.Contains(m, "session.zoom_block") {
			t.Errorf("calls %v", m)
		}
	})
}

// In a list, the command after the swap acts on the view it made: the
// split splits the focused pane where it went, after the swap's answer.
func TestSwapPaneInList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, paneCalls, row3)
		startLoop(t, c)
		synctest.Wait()
		hold(l, "session.swap_blocks")
		l.calls = nil
		runOnLoop(t, c, SrcKey, "swap-pane -d -D ; split-window")
		settle(time.Second)
		if m := methods(l.recorded()); slices.Contains(m, "session.new_split") {
			t.Fatalf("split before the swap was answered: %v", m)
		}
		for range 3 {
			if l.heldCount() > 0 {
				l.releaseOne()
			}
			settle(time.Second)
		}
		// -d: focus stays in the first place, now b2's, so b2 splits.
		got := viewCallsOf(l.recorded())
		if len(got) != 3 || got[0] != "session.swap_blocks b2" || got[1] != "session.focus_block b2" || got[2] != "session.new_split b2" {
			t.Errorf("calls %v", got)
		}
	})
}

// A floating pane on either side is refused, before anything is sent.
func TestSwapPaneFloating(t *testing.T) {
	c, rec := floatClient(t, 80, 24, nil, "")
	// Focus is on A (:.2); L and R (:.0, :.1) are tiled.
	for _, line := range []string{"swap-pane -D", "swap-pane -U", "swap-pane -t :.0", "swap-pane -s :.0 -t :.3"} {
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != "swap-pane: floating panes are not supported yet" {
			t.Errorf("%s: %v", line, err)
		}
	}
	if len(rec.calls) != 0 {
		t.Errorf("sent %v", rec.calls)
	}
	if err := runCmd(c, SrcPrompt, "swap-pane -s :.0 -t :.1"); err != nil || !slices.Contains(methods(rec.calls), "session.swap_blocks") {
		t.Errorf("tiled: %v %v", err, rec.calls)
	}
	// -U and -D from a tiled pane walk the tiled panes only: from L, the
	// previous one wraps to R, not onto a float.
	rec.calls = nil
	if err := runCmd(c, SrcPrompt, "swap-pane -t :.0 -U"); err != nil || len(rec.calls) == 0 ||
		rec.calls[0] != (call{"session.swap_blocks", `{"block_id":"` + blkR + `","other_block_id":"` + blkL + `","session_id":"sess"}`}) {
		t.Errorf("swap-pane -t :.0 -U: %v %v", err, rec.calls)
	}
}

// prefix { and } swap with the previous and next pane.
func TestSwapPaneKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := loopClient(t, paneCalls, row3)
		startLoop(t, c)
		synctest.Wait()
		var got []string
		for _, b := range []string{"\x02}", "\x02}", "\x02{"} {
			onLoop(t, c, func() { feed(c, b) })
			settle(time.Second)
			onLoop(t, c, func() { got = append(got, swapView(c)) })
		}
		if want := []string{"b2 b0 b3 / b0 / w0", "b2 b3 b0 / b0 / w0", "b2 b0 b3 / b0 / w0"}; !slices.Equal(got, want) {
			t.Errorf("%q", got)
		}
	})
}

// prefix ? lists the new bindings with tmux's notes, and list-keys
// their commands with -r.
func TestResizeSwapHelp(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	mustRun(t, c, "list-keys -N")
	h := openedHelp(t, c)
	for key, note := range map[string]string{
		"C-b C-Up": "Resize the pane up", "C-b C-Down": "Resize the pane down",
		"C-b C-Left": "Resize the pane left", "C-b C-Right": "Resize the pane right",
		"C-b M-Up": "Resize the pane up by 5", "C-b M-Down": "Resize the pane down by 5",
		"C-b M-Left": "Resize the pane left by 5", "C-b M-Right": "Resize the pane right by 5",
		"C-b {": "Swap the active pane with the pane above", "C-b }": "Swap the active pane with the pane below",
	} {
		if !hasLine(h, key, note) {
			t.Errorf("no row %s %q", key, note)
		}
	}
	c, _ = testClient(t, "ctrl+b")
	mustRun(t, c, "list-keys")
	h = openedHelp(t, c)
	if !slices.ContainsFunc(h.lines, func(l helpLine) bool {
		return strings.Contains(l.key+" "+l.text, "-r") && strings.Contains(l.key+" "+l.text, "M-Right") && strings.Contains(l.text, "resize-pane -R 5")
	}) {
		t.Errorf("no -r row for M-Right: %+v", h.lines)
	}
}

// With status off the panes have every row, and resize-pane works in
// that area: -y 30% is 3 of 10 rows, and a zoomed window's border moves
// from where the full-height layout has it (row 5, up 2).
func TestResizePaneStatusOff(t *testing.T) {
	for _, tt := range []struct {
		line  string
		setup []func(*fakeRex)
		want  func(start int) int
	}{
		{"resize-pane -y 30%", []func(*fakeRex){col2}, func(int) int { return 3 }},
		{"resize-pane -U 2", []func(*fakeRex){col2, zoomed}, func(start int) int { return start - 2 }},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, _, _ := loopClient(t, append([]func(*fakeRex){paneCalls}, tt.setup...)...)
			startLoop(t, c)
			synctest.Wait()
			if err := runOnLoop(t, c, SrcKey, "set -g status off"); err != nil {
				t.Fatal(err)
			}
			settle(time.Second)
			start := 0
			onLoop(t, c, func() {
				w := *c.view.Window("w0")
				w.TiledZoomedBlockID = ""
				b, _ := layout.Compute(&w, c.paneArea()).Border("s0")
				start = b.Pos()
				if c.paneArea().H != 10 {
					t.Errorf("pane area %+v", c.paneArea())
				}
			})
			if err := runOnLoop(t, c, SrcKey, tt.line); err != nil {
				t.Fatal(err)
			}
			settle(time.Second)
			onLoop(t, c, func() {
				if p := linePos(c, "s0"); p != tt.want(start) {
					t.Errorf("%s: line at %d from %d, want %d", tt.line, p, start, tt.want(start))
				}
			})
		})
	}
}
