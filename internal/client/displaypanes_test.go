package client

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/input"
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// dpRows is the frame as display-panes leaves it: a cell in the active
// colour as a background is @, in the other colour #; text in either
// colour is itself, anything else a space (borders and the status line
// included), trailing spaces trimmed.
func dpRows(t *testing.T, c *Client) []string {
	t.Helper()
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for y := range f.H {
		var b strings.Builder
		for x := range f.W {
			cell := f.At(x, y)
			switch {
			case cell.Style.Bg == displayPanesActive:
				b.WriteByte('@')
			case cell.Style.Bg == displayPanesOther:
				b.WriteByte('#')
			case (cell.Style.Fg == displayPanesActive || cell.Style.Fg == displayPanesOther) && cell.Text != "":
				b.WriteString(cell.Text)
			default:
				b.WriteByte(' ')
			}
		}
		rows = append(rows, strings.TrimRight(b.String(), " "))
	}
	return rows
}

func checkRows(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n%s\nwant\n%s", what, strings.Join(got, "|\n")+"|", strings.Join(want, "|\n")+"|")
	}
}

// openDisplayPanes runs prefix q and returns the overlay.
func openDisplayPanes(t *testing.T, c *Client) *DisplayPanes {
	t.Helper()
	press(c, "C-b", "q")
	o, ok := c.overlay.(*DisplayPanes)
	if !ok {
		t.Fatalf("overlay %#v, want display-panes", c.overlay)
	}
	return o
}

// Two panes side by side, b0 focused: big digits in the active colour on
// b0 and the other on b2, each pane's size at its top right.
func TestDisplayPanesTwo(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	openDisplayPanes(t, c)
	checkRows(t, "two panes", dpRows(t, c), []string{
		"                20x9                19x9",
		"",
		"       @@@@@                    #",
		"       @   @                    #",
		"       @   @                    #",
		"       @   @                    #",
		"       @@@@@                    #",
		"",
		"",
		"",
	})
}

// fourView is window w0 with b0 over b1 on the left and b2 over b3 on the
// right, the top panes taller; b3 is focused.
func fourView() *rex.View {
	v := testView()
	w := &v.Windows[0]
	w.FocusedBlockID = "b3"
	w.Layers[0].Layout = &rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
		Before: rex.Node{Split: &rex.Split{Direction: "vertical", Ratio: 0.7, Before: rex.Node{BlockID: "b0"}, After: rex.Node{BlockID: "b1"}}},
		After:  rex.Node{Split: &rex.Split{Direction: "vertical", Ratio: 0.7, Before: rex.Node{BlockID: "b2"}, After: rex.Node{BlockID: "b3"}}}}}
	w.Layers[0].Blocks = []rex.Block{{BlockID: "b0", Owner: "me"}, {BlockID: "b1", Owner: "me"}, {BlockID: "b2", Owner: "me"}, {BlockID: "b3", Owner: "me"}}
	return v
}

func fourClient(t *testing.T) *Client {
	t.Helper()
	c, _ := testClient(t, "ctrl+b")
	c.panes["b3"] = &paneState{}
	c.w, c.h = 30, 13
	c.setSession(newSessionState("sess", fourView()))
	c.applyView()
	return c
}

// Four panes, numbered in paneOrder (down the left, then the right): the
// top ones big enough for big digits, the bottom ones (3 rows) not, so
// their numbers are plain text, centred; numbers follow pane-base-index.
func TestDisplayPanesFour(t *testing.T) {
	c := fourClient(t)
	openDisplayPanes(t, c)
	checkRows(t, "four panes", dpRows(t, c), []string{
		"           15x8           14x8",
		"     #####          #####",
		"     #   #              #",
		"     #   #          #####",
		"     #   #          #",
		"     #####          #####",
		"",
		"",
		"",
		"           15x3           14x3",
		"       1              3",
		"",
		"",
	})
	mustRun(t, c, "set -g pane-base-index 1")
	checkRows(t, "pane-base-index 1", dpRows(t, c), []string{
		"           15x8           14x8",
		"         #          #####",
		"         #              #",
		"         #          #####",
		"         #              #",
		"         #          #####",
		"",
		"",
		"",
		"           15x3           14x3",
		"       2              4",
		"",
		"",
	})
}

// Ten panes and more: a number from 10 shows the letter that chooses it,
// under big digits or after plain ones.
func TestDisplayPanesLetters(t *testing.T) {
	f := render.NewFrame(20, 16)
	lay := &layout.Result{Area: layout.Rect{W: 20, H: 16}, Panes: []layout.Pane{
		{BlockID: "x", Rect: layout.Rect{X: 0, Y: 0, W: 20, H: 8}},
		{BlockID: "y", Rect: layout.Rect{X: 0, Y: 9, W: 10, H: 7}},
	}}
	drawPaneNumber(f, lay, 0, 10, displayPanesOther)
	drawPaneNumber(f, lay, 1, 35, displayPanesOther)
	var rows []string
	for y := range f.H {
		var b strings.Builder
		for x := range f.W {
			if cell := f.At(x, y); cell.Style.Bg == displayPanesOther {
				b.WriteByte('#')
			} else {
				b.WriteString(cell.Text)
			}
		}
		rows = append(rows, strings.TrimRight(b.String(), " "))
	}
	checkRows(t, "10 and 35", rows, []string{
		"                20x8",
		"        # #####",
		"        # #   #",
		"        # #   #",
		"        # #   #",
		"        # #####",
		"              a",
		"",
		"",
		"      10x7",
		"",
		"",
		"   35 z",
		"",
		"",
		"",
	})
	for name, want := range map[string]int{"0": 0, "9": 9, "a": 10, "z": 35} {
		if n, ok := displayPanesKey(name); !ok || n != want {
			t.Errorf("key %s: %d %v, want %d", name, n, ok, want)
		}
	}
	for _, name := range []string{"A", "M-a", "Enter", "-"} {
		if _, ok := displayPanesKey(name); ok {
			t.Errorf("key %s chooses a pane", name)
		}
	}
}

// A floating pane gets its number where it is in front; the panes it
// covers show only what of theirs isn't covered, and a pane hidden
// entirely shows none.
func TestDisplayPanesFloating(t *testing.T) {
	c, rec := floatClient(t, 60, 20, nil, "")
	openDisplayPanes(t, c)
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	shown := map[int]bool{}
	for y := range f.H {
		for x := range f.W {
			cell := f.At(x, y)
			if cell.Style.Bg != displayPanesActive && cell.Style.Bg != displayPanesOther &&
				cell.Style.Fg != displayPanesActive && cell.Style.Fg != displayPanesOther {
				continue
			}
			top := c.lay.Top(x, y)
			if top.Kind != layout.TopPane {
				t.Fatalf("number drawn at %d,%d on %v", x, y, top)
			}
			shown[top.Pane] = true
		}
	}
	for i, lp := range c.lay.Panes {
		if shown[i] != c.lay.Visible(lp.BlockID) {
			t.Errorf("pane %d (%s): number shown %v, visible %v", i, lp.BlockID, shown[i], c.lay.Visible(lp.BlockID))
		}
	}
	if len(shown) < 4 {
		t.Errorf("numbers on %d panes", len(shown))
	}
	// L (0) shows the top row of its digit, R (1) its size only; A (2,
	// focused) is cut by layer B, whose panes (3, 4) are 4 rows high.
	checkRows(t, "floating", dpRows(t, c), []string{
		"                         30x19                         29x19",
		"",
		"",
		"                               28x7",
		"                  @@@@@",
		"                      @",
		"",
		"                                                 34x4",
		"",
		"                                   3",
		"",
		"            #####",
		"                                                 34x4",
		"",
		"                                   4",
		"",
		"",
		"",
		"",
		"",
	})
	// A float's number chooses it.
	rec.calls = nil
	press(c, "3")
	if got := viewCallsOf(rec.calls); !slices.Equal(got, []string{"session.focus_block " + blkB1}) {
		t.Errorf("3: calls %v", got)
	}
}

// A digit focuses the pane with that number and closes the overlay; a
// number that shows on no pane closes it, focusing none.
func TestDisplayPanesChoose(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	openDisplayPanes(t, c)
	press(c, "1")
	if c.overlay != nil {
		t.Errorf("overlay %#v after 1", c.overlay)
	}
	if got := viewCallsOf(rec.calls); !slices.Equal(got, []string{"session.focus_block b2"}) {
		t.Errorf("1: calls %v", got)
	}
	c, rec = testClient(t, "ctrl+b")
	mustRun(t, c, "set -g pane-base-index 1")
	openDisplayPanes(t, c)
	press(c, "0")
	if c.overlay != nil || len(rec.calls) != 0 {
		t.Errorf("0 with pane-base-index 1: overlay %#v, calls %v", c.overlay, rec.calls)
	}
	openDisplayPanes(t, c)
	press(c, "2")
	if got := viewCallsOf(rec.calls); !slices.Equal(got, []string{"session.focus_block b2"}) {
		t.Errorf("2 with pane-base-index 1: calls %v", got)
	}
}

// Any other key closes the overlay and is swallowed; the prefix goes
// through, leaving it showing, but a command that may change the view
// closes it; a click on a pane focuses it, and is swallowed.
func TestDisplayPanesOtherInput(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	for _, k := range []string{"x", "Enter", "Escape", "M-1", "A"} {
		openDisplayPanes(t, c)
		rec.calls = nil
		press(c, k)
		if c.overlay != nil || len(rec.calls) != 0 {
			t.Errorf("%s: overlay %#v, calls %v", k, c.overlay, rec.calls)
		}
	}
	o := openDisplayPanes(t, c)
	rec.calls = nil
	press(c, "C-b")
	if c.overlay != o {
		t.Errorf("prefix: overlay %#v", c.overlay)
	}
	press(c, "c")
	if c.overlay != nil {
		t.Errorf("prefix c: overlay %#v", c.overlay)
	}
	if got := viewCallsOf(rec.calls); !slices.Equal(got, []string{"session.new_window"}) {
		t.Errorf("prefix c: calls %v", got)
	}
	rec.calls = nil
	press(c, "p")
	if !slices.Equal(rec.calls, []call{{"client.key", keyJSON(t, "p")}}) {
		t.Errorf("p after prefix c: calls %v", rec.calls)
	}

	c, rec = mouseClient(t)
	openDisplayPanes(t, c)
	click(c, 30, 3, left, 0)
	if c.overlay != nil {
		t.Errorf("click: overlay %#v", c.overlay)
	}
	if len(rec.calls) != 1 || rec.calls[0].Method != "session.focus_block" || !strings.Contains(rec.calls[0].Payload, `"b2"`) {
		t.Errorf("click: calls %v", rec.calls)
	}
}

// A paste in several pieces is swallowed whole, closing the overlay at
// its end.
func TestDisplayPanesPaste(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	o := openDisplayPanes(t, c)
	c.handleInput(uv.PasteEvent{Content: "ab"})
	c.handleInput(uv.PasteEvent{Content: "cd"})
	if c.overlay != o {
		t.Errorf("mid-paste: overlay %#v", c.overlay)
	}
	c.handleInput(input.PasteEnd{})
	if c.overlay != nil || len(rec.calls) != 0 {
		t.Errorf("after the paste: overlay %#v, calls %v", c.overlay, rec.calls)
	}
}

// A change of the active window from elsewhere closes the overlay: it
// draws nothing on the new window, and the next key goes where it would.
func TestDisplayPanesWindowChange(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	openDisplayPanes(t, c)
	c.view.ActiveWindowID = "w1"
	c.applyView()
	rec.calls = nil
	press(c, "x")
	if c.overlay != nil || !slices.Equal(rec.calls, []call{{"client.key", keyJSON(t, "x")}}) {
		t.Errorf("x: overlay %#v, calls %v", c.overlay, rec.calls)
	}
	c.view.ActiveWindowID = "w0"
	c.applyView()
	openDisplayPanes(t, c)
	c.view.ActiveWindowID = "w1"
	c.applyView()
	for _, row := range dpRows(t, c) {
		if strings.TrimSpace(row) != "" {
			t.Errorf("drawn on the new window: %q", row)
		}
	}
	if c.overlay != nil {
		t.Errorf("drawn: overlay %#v", c.overlay)
	}
}

// A click on a floating pane another float partly covers focuses and
// raises it, as a click without the overlay does.
func TestDisplayPanesClickRaises(t *testing.T) {
	c, rec := floatClient(t, 60, 20, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkL }, "")
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	openDisplayPanes(t, c)
	x, y := -1, -1
	for i, lp := range c.lay.Panes {
		if lp.BlockID != blkA {
			continue
		}
		r := lp.Rect
		for yy := r.Y; yy < r.Y+r.H && x < 0; yy++ {
			for xx := r.X; xx < r.X+r.W; xx++ {
				if top := c.lay.Top(xx, yy); top.Kind == layout.TopPane && top.Pane == i {
					x, y = xx, yy
					break
				}
			}
		}
	}
	if x < 0 {
		t.Fatal("A not in front anywhere")
	}
	rec.calls = nil
	click(c, x, y, left, 0)
	if got := viewCallsOf(rec.calls); !slices.Equal(got, []string{"session.focus_block " + blkA, "session.raise_layer"}) {
		t.Errorf("click: calls %v", rec.calls)
	}
	for _, cl := range rec.calls {
		if cl.Method == "block.event" || cl.Method == "client.key" {
			t.Errorf("click reached a program: %v", cl)
		}
	}
}

// It closes by itself after display-panes-time, or -d's milliseconds;
// -d 0 keeps it until a key, and -N makes keys do nothing.
func TestDisplayPanesTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		wait := func(d time.Duration) {
			time.Sleep(d)
			synctest.Wait()
			pump(c)
		}
		openDisplayPanes(t, c)
		wait(999 * time.Millisecond)
		if c.overlay == nil {
			t.Error("closed before display-panes-time")
		}
		wait(2 * time.Millisecond)
		if c.overlay != nil {
			t.Error("open after display-panes-time")
		}
		mustRun(t, c, "set -g display-panes-time 3000", "display-panes")
		wait(2999 * time.Millisecond)
		if c.overlay == nil {
			t.Error("closed before display-panes-time 3000")
		}
		wait(2 * time.Millisecond)
		if c.overlay != nil {
			t.Error("open after display-panes-time 3000")
		}
		mustRun(t, c, "display-panes -d 0")
		wait(time.Hour)
		if c.overlay == nil {
			t.Error("-d 0 closed by itself")
		}
		press(c, "x")
		mustRun(t, c, "display-panes -N -d 500")
		press(c, "1", "x")
		if c.overlay == nil || len(rec.calls) != 0 {
			t.Errorf("-N: overlay %#v, calls %v", c.overlay, rec.calls)
		}
		wait(501 * time.Millisecond)
		if c.overlay != nil {
			t.Error("-N -d 500 open after 500 ms")
		}
		// A timer of an overlay replaced doesn't close the next one.
		mustRun(t, c, "display-panes -d 100")
		mustRun(t, c, "display-panes -d 0")
		wait(time.Second)
		if c.overlay == nil {
			t.Error("the replaced overlay's timer closed its successor")
		}
		press(c, "x")
	})
}

// -d's errors are tmux's; what trex doesn't do is refused.
func TestDisplayPanesArgs(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	for line, want := range map[string]string{
		"display-panes -d abc":         "delay invalid",
		"display-panes -d -5":          "delay too small",
		"display-panes -d 99999999999": "delay too large",
		"display-panes -t 1":           "display-panes -t: not supported in trex",
		"display-panes -k":             "display-panes -k: not supported in trex",
		"displayp 'select-pane -t %%'": "display-panes template: not supported in trex",
	} {
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
		if c.overlay != nil {
			t.Errorf("%s opened %#v", line, c.overlay)
		}
	}
	mustRun(t, c, "displayp -Z")
	if _, ok := c.overlay.(*DisplayPanes); !ok {
		t.Errorf("-Z: overlay %#v", c.overlay)
	}
}
