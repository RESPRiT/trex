package client

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/pane"
)

// mouseCopyClient is copyClient with the mouse on and a frame drawn: b0
// (columns 0–19, rows 0–8) shows a 20x5 terminal whose rows are "line
// 026" to "line 029" and "$ ", with 26 rows of history; b2 is beside it,
// with no mirror.
func mouseCopyClient(t *testing.T) (*Client, *fakeLink) {
	t.Helper()
	c, rec := copyClient(t)
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	redraw(t, c)
	rec.calls = nil
	return c, rec
}

// manualDragTimers makes the drag's auto-scroll steps wait for fire,
// rather than the clock.
func manualDragTimers(t *testing.T) (fire func() int) {
	t.Helper()
	var pending []func()
	ran := 0
	old := dragAfter
	dragAfter = func(_ *Client, _ time.Duration, fn func()) *timer {
		tm := &timer{t: time.AfterFunc(time.Hour, func() {})}
		pending = append(pending, func() {
			if !tm.stopped {
				tm.stopped = true
				fn()
				ran++
			}
		})
		return tm
	}
	t.Cleanup(func() { dragAfter = old })
	return func() int {
		fns := pending
		pending, ran = nil, 0
		for _, fn := range fns {
			fn()
		}
		return ran
	}
}

func wheel(c *Client, x, y int, up bool) {
	b := uv.MouseWheelDown
	if up {
		b = uv.MouseWheelUp
	}
	c.handleInput(uv.MouseWheelEvent{X: x, Y: y, Button: b})
}

func mdrag(c *Client, x, y int) { c.handleInput(uv.MouseMotionEvent{X: x, Y: y, Button: left}) }

func position(t *testing.T, c *Client, block string) int {
	t.Helper()
	oy, _ := copyModeOf(t, c, block).v.Position()
	return oy
}

// The wheel up over a shell's pane enters copy mode there, without
// focusing it or scrolling; later notches run the mode's bindings: they
// focus the pane (once while the call is in flight) and scroll five rows
// each; scrolling down to the bottom leaves. Nothing reaches the program.
func TestWheelEntersCopyMode(t *testing.T) {
	c, rec := mouseCopyClient(t)
	c.view.Windows[0].FocusedBlockID = "b2"
	wheel(c, 5, 2, true)
	m := copyModeOf(t, c, "b0")
	if !m.v.ExitAtBottom || position(t, c, "b0") != 0 || len(rec.calls) != 0 {
		t.Fatalf("first notch: exit at bottom %v, position %d, calls %v", m.v.ExitAtBottom, position(t, c, "b0"), rec.calls)
	}
	wheel(c, 5, 2, true)
	wheel(c, 5, 2, true)
	checkCalls(t, "later notches", rec.calls, focusCall("b0"))
	if p := position(t, c, "b0"); p != 10 {
		t.Errorf("after two more notches: position %d", p)
	}
	if m.v.Cursor().Y != 26-10+4 { // on the bottom row, as on entry
		t.Errorf("cursor %+v: want it on its row of text", m.v.Cursor())
	}
	c.view.Windows[0].FocusedBlockID = "b0"
	wheel(c, 5, 2, false)
	if p := position(t, c, "b0"); p != 5 {
		t.Errorf("down a notch: position %d", p)
	}
	wheel(c, 5, 2, false)
	if c.paneModes["b0"] != nil {
		t.Error("the notch that reached the bottom didn't leave")
	}
	if c.mouse.drag != nil || c.message != "" {
		t.Errorf("drag %v, message %q", c.mouse.drag, c.message)
	}
}

// A notch over a pane is use, whatever it does there: enters or scrolls
// copy mode, goes to the program, or does nothing. It takes the panes
// shown once, before anything is sent. A notch off the panes, one a
// prompt takes, and any under window-size manual take nothing.
func TestWheelTakes(t *testing.T) {
	own := func(calls []call) bool { return len(calls) > 0 && calls[0] == take("b0") }
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, c *Client)
		x, y  int
		event int // the block.events sent
		takes bool
	}{
		{"enters copy mode", nil, 5, 2, 0, true},
		{"scrolls copy mode", func(t *testing.T, c *Client) { mustRun(t, c, "copy-mode -t 0.0") }, 5, 2, 0, true},
		{"reaches the program", func(t *testing.T, c *Client) { setMode(t, c, "b0", modeNormal) }, 5, 2, 1, true},
		{"does nothing", func(t *testing.T, c *Client) { setMode(t, c, "b0", "\x1b[?1049h") }, 5, 2, 0, true},
		{"on a border", nil, 20, 2, 0, false},
		{"in a prompt", func(t *testing.T, c *Client) { mustRun(t, c, "command-prompt") }, 5, 2, 0, false},
		{"manual", func(t *testing.T, c *Client) { mustRun(t, c, "set -g window-size manual") }, 5, 2, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := mouseCopyClient(t)
			c.view.Windows[0].Layers[0].Blocks[0].Owner = "rex-app"
			c.applyView()
			if tc.setup != nil {
				tc.setup(t, c)
			}
			rec.calls = nil
			wheel(c, tc.x, tc.y, true)
			wheel(c, tc.x, tc.y, true)
			owns, _ := countOwn(rec.calls)
			if own(rec.calls) != tc.takes || owns > 1 || len(blockEvents(rec.calls)) != 2*tc.event {
				t.Errorf("two notches sent %v", rec.calls)
			}
		})
	}
}

// Entered with prefix [, the wheel scrolls but never leaves; entered by
// the wheel, the keys work, and a selection keeps it from leaving.
func TestWheelInKeyboardCopyMode(t *testing.T) {
	c, _ := mouseCopyClient(t)
	press(c, "ctrl+b", "[")
	wheel(c, 5, 2, true)
	wheel(c, 5, 2, true)
	for range 3 {
		wheel(c, 5, 2, false)
	}
	if c.paneModes["b0"] == nil || position(t, c, "b0") != 0 {
		t.Fatal("left the keyboard's copy mode at the bottom")
	}
	press(c, "q")

	wheel(c, 5, 2, true)
	wheel(c, 5, 2, true)
	press(c, "k", "C-y", "v")
	for range 3 {
		wheel(c, 5, 2, false)
	}
	if c.paneModes["b0"] == nil || position(t, c, "b0") != 0 {
		t.Fatal("left at the bottom with a selection")
	}
	press(c, "Escape")
	wheel(c, 5, 2, false)
	if c.paneModes["b0"] != nil {
		t.Error("didn't leave at the bottom once the selection was cleared")
	}
}

// Over a program with mouse reporting the wheel goes to it; over a
// full-screen program without, it does nothing; over X10, which reports
// presses but not the wheel, nothing is sent and copy mode isn't entered.
func TestWheelOverPrograms(t *testing.T) {
	for _, tc := range []struct {
		setup     string
		forwarded bool
		copyMode  bool
	}{
		{modeNone, false, true},
		{modeNormal, true, false},
		{modeAny, true, false},
		{"\x1b[?1049h", false, false},
		{"\x1b[?1049h" + modeNormal, true, false},
		{modeX10, false, false},
		{"\x1b[?1000h\x1b[?1002h\x1b[?1002l", false, true}, // reporting off, a bit left set
	} {
		c, rec := mouseClient(t)
		c.panes["b2"] = &paneState{p: modePane(t, "b2", tc.setup)}
		wheel(c, 25, 2, true)
		if got := len(blockEvents(rec.calls)) == 1; got != tc.forwarded {
			t.Errorf("%q: forwarded %v (calls %v)", tc.setup, got, rec.calls)
		}
		if got := c.paneModes["b2"] != nil; got != tc.copyMode {
			t.Errorf("%q: copy mode %v", tc.setup, got)
		}
		if c.view.Windows[0].FocusedBlockID != "b0" {
			t.Errorf("%q: focus moved", tc.setup)
		}
	}
}

// A drag over a shell enters copy mode at the press and selects to the
// pointer, which the cursor follows; the release copies it and leaves.
// The MouseDrag binding runs once: later drags go to the drag handler.
func TestDragSelectsAndCopies(t *testing.T) {
	for _, inMode := range []bool{false, true} {
		c, rec := mouseCopyClient(t)
		if inMode {
			press(c, "ctrl+b", "[")
		}
		c.handleInput(uv.MouseClickEvent{X: 1, Y: 1, Button: left})
		mdrag(c, 3, 1)
		m := copyModeOf(t, c, "b0")
		if c.mouse.drag == nil || !m.v.Dragging {
			t.Fatalf("in mode %v: no drag handler after the first drag", inMode)
		}
		d := c.mouse.drag
		mdrag(c, 3, 2)
		mdrag(c, 2, 3)
		mdrag(c, 3, 2)
		if c.mouse.drag != d {
			t.Errorf("in mode %v: the handler was started again", inMode)
		}
		if cur := m.v.Cursor(); cur.X != 3 || cur.Y != 26+2 {
			t.Errorf("in mode %v: cursor %+v, want at the pointer", inMode, cur)
		}
		c.handleInput(uv.MouseReleaseEvent{X: 3, Y: 2, Button: left})
		if got := sent(c); len(got) != 1 || got[0] != osc52("ine 027\nline") {
			t.Errorf("in mode %v: copied %q", inMode, got)
		}
		if c.paneModes["b0"] != nil || c.mouse.drag != nil {
			t.Errorf("in mode %v: mode %v, drag %v after the release", inMode, c.paneModes["b0"], c.mouse.drag)
		}
		if evs := blockEvents(rec.calls); len(evs) != 0 {
			t.Errorf("in mode %v: sent the program %v", inMode, evs)
		}
	}
}

// A release outside the pane, on another pane or the status line, still
// ends the drag in the owner: it copies and leaves (tmux would name the
// release by where it happens).
func TestDragReleaseOutside(t *testing.T) {
	for _, at := range [][2]int{{25, 3}, {30, 9}, {20, 3}} {
		c, _ := mouseCopyClient(t)
		c.handleInput(uv.MouseClickEvent{X: 0, Y: 2, Button: left})
		mdrag(c, 4, 2)
		mdrag(c, at[0], at[1])
		c.handleInput(uv.MouseReleaseEvent{X: at[0], Y: at[1], Button: left})
		if got := sent(c); len(got) != 1 || c.paneModes["b0"] != nil {
			t.Errorf("release at %v: copied %q, mode %v", at, got, c.paneModes["b0"])
		}
	}
}

// On the pane's top or bottom row the drag does as tmux: dragging along
// the row selects just what it passes over, and no timer runs. With the
// pointer beyond the pane (here below the copy's rows, inside the rect),
// the view keeps scrolling, a row a step, the selection following; back
// inside, or released, it stops.
func TestDragAutoScroll(t *testing.T) {
	fire := manualDragTimers(t)
	// The bottom row of a pane scrolled back: rows "line 021" to "line 025".
	c, _ := mouseCopyClient(t)
	wheel(c, 5, 2, true)
	wheel(c, 5, 2, true)
	c.handleInput(uv.MouseClickEvent{X: 0, Y: 4, Button: left})
	mdrag(c, 1, 4)
	mdrag(c, 2, 4)
	if fire() != 0 || position(t, c, "b0") != 5 {
		t.Errorf("bottom row: position %d", position(t, c, "b0"))
	}
	c.handleInput(uv.MouseReleaseEvent{X: 2, Y: 4, Button: left})
	if got := sent(c); len(got) != 1 || got[0] != osc52("lin") {
		t.Errorf("bottom row: copied %q", got)
	}

	// The top row, with history above.
	c, _ = mouseCopyClient(t)
	press(c, "ctrl+b", "[")
	c.handleInput(uv.MouseClickEvent{X: 0, Y: 0, Button: left})
	mdrag(c, 1, 0)
	mdrag(c, 2, 0)
	if fire() != 0 || position(t, c, "b0") != 0 {
		t.Errorf("top row: position %d", position(t, c, "b0"))
	}
	c.handleInput(uv.MouseReleaseEvent{X: 2, Y: 0, Button: left})
	if got := sent(c); len(got) != 1 || got[0] != osc52("lin") {
		t.Errorf("top row: copied %q", got)
	}

	// Beyond the bottom: steps until the bottom, then none.
	c, _ = mouseCopyClient(t)
	wheel(c, 5, 2, true)
	wheel(c, 5, 2, true)
	c.handleInput(uv.MouseClickEvent{X: 1, Y: 2, Button: left})
	mdrag(c, 1, 6)
	m := copyModeOf(t, c, "b0")
	if p := position(t, c, "b0"); p != 4 {
		t.Fatalf("beyond the bottom: position %d", p)
	}
	for range 2 {
		if fire() != 1 {
			t.Fatal("no step scheduled")
		}
	}
	if p := position(t, c, "b0"); p != 2 || m.v.Cursor().Y != 26-2+4 {
		t.Errorf("after two steps: position %d, cursor %+v", position(t, c, "b0"), m.v.Cursor())
	}
	mdrag(c, 1, 2) // back inside
	if fire() != 0 || m.dragTimer != nil {
		t.Error("a step after the pointer came back inside")
	}
	mdrag(c, 1, 8)
	for fire() > 0 {
	}
	if p := position(t, c, "b0"); p != 0 {
		t.Errorf("beyond the bottom: position %d", p)
	}
	// At the end of the history the view can't move, but a step still
	// puts the cursor (moved by keys) back under the pointer, and redraws.
	mdrag(c, 1, 7)
	press(c, "k", "k")
	c.dirty = false
	fire()
	if m.v.Cursor().Y != 30 || !c.dirty {
		t.Errorf("step at the end of the history: cursor %+v, dirty %v", m.v.Cursor(), c.dirty)
	}
	c.handleInput(uv.MouseReleaseEvent{X: 1, Y: 7, Button: left})
	if fire() != 0 {
		t.Error("a step after the release")
	}
	if got := sent(c); len(got) != 1 || !strings.HasPrefix(got[0], osc52("ine 023")[:4]) {
		t.Errorf("copied %q", got)
	}
}

// Whatever ends a drag early ends its handler, so the mode is never left
// dragging, and stops the auto-scroll: focus out, the connection
// dropping, the mode closing, the loop ending.
func TestDragEndedEarly(t *testing.T) {
	fire := manualDragTimers(t)
	for _, how := range []string{"focus out", "connection lost", "mode closed", "mode copied", "window switched", "quit"} {
		c, _ := mouseCopyClient(t)
		press(c, "ctrl+b", "[")
		m := copyModeOf(t, c, "b0")
		c.handleInput(uv.MouseClickEvent{X: 1, Y: 3, Button: left})
		mdrag(c, 1, 0)
		switch how {
		case "focus out":
			c.handleInput(uv.BlurEvent{})
		case "connection lost":
			c.mouse.clear() // as connLost does
			c.setLink(nil, "")
		case "mode closed":
			press(c, "q")
		case "mode copied":
			press(c, "Enter")
		case "window switched":
			setWin(c, "w1")
			c.view.Windows[0].Layers[0].Blocks = c.view.Windows[0].Layers[0].Blocks[1:]
			c.applyView()
		case "quit":
			c.cleanup()
		}
		if d := c.mouse.drag; d != nil && !d.inert || !m.closed && m.v.Dragging || m.dragTimer != nil && !m.dragTimer.stopped {
			t.Errorf("%s: drag %v, dragging %v, timer %v", how, c.mouse.drag, m.v.Dragging, m.dragTimer)
		}
		if fire() != 0 {
			t.Errorf("%s: a step ran", how)
		}
		copies := len(sent(c))
		mdrag(c, 2, 2)
		mdrag(c, 3, 3)
		c.handleInput(uv.MouseReleaseEvent{X: 3, Y: 3, Button: left})
		if !m.closed && m.v.Dragging {
			t.Errorf("%s: dragging again", how)
		}
		// A mode closed during the gesture stays closed for the rest of
		// it: its drags and release do nothing more, as in tmux.
		if strings.HasPrefix(how, "mode ") {
			if c.paneModes["b0"] != nil || len(sent(c)) != copies {
				t.Errorf("%s: the rest of the gesture entered copy mode %v or copied %q", how, c.paneModes["b0"] != nil, sent(c)[copies:])
			}
		}
		// The next gesture starts afresh.
		c.handleInput(uv.MouseClickEvent{X: 1, Y: 3, Button: left})
		mdrag(c, 2, 3)
		if how != "quit" && how != "window switched" && (c.paneModes["b0"] == nil || c.mouse.drag == nil) {
			t.Errorf("%s: the next gesture's drag didn't select", how)
		}
		c.handleInput(uv.MouseReleaseEvent{X: 2, Y: 3, Button: left})
	}
}

// A program with mouse reporting gets every drag, as before: the root
// binding passes each on, and starts no handler.
func TestDragToProgram(t *testing.T) {
	c, rec := mouseClient(t)
	c.view.Windows[0].FocusedBlockID = "b2"
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: left})
	mdrag(c, 26, 3)
	mdrag(c, 27, 4)
	c.handleInput(uv.MouseReleaseEvent{X: 27, Y: 4, Button: left})
	checkCalls(t, "drag", blockEvents(rec.calls),
		mouseCall(t, "b2", "mouse", mpress(4, 3, "left", leftHeld)),
		mouseCall(t, "b2", "mouse", mmotion(5, 3, leftHeld)),
		mouseCall(t, "b2", "mouse", mmotion(6, 4, leftHeld)),
		mouseCall(t, "b2", "mouse", mrelease(6, 4, "left")))
	if c.paneModes["b2"] != nil || c.mouse.drag != nil {
		t.Error("copy mode or a drag handler over a program with the mouse")
	}
}

// A mouse binding's copy-mode command first moves the cursor to the
// pointer when it is on the pane; the wheel's doesn't.
func TestCommandMovesToPointer(t *testing.T) {
	c, _ := mouseCopyClient(t)
	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b0")
	mustBind(t, c, "copy-mode-vi", "MouseDown3Pane", "send-keys -X cursor-right")
	click(c, 2, 1, right, 0)
	if cur := m.v.Cursor(); cur.X != 3 || cur.Y != 27 {
		t.Errorf("after a right click: cursor %+v", cur)
	}
	before := m.v.Cursor()
	mustBind(t, c, "copy-mode-vi", "WheelDownPane", "send-keys -X cursor-right")
	wheel(c, 6, 3, false)
	if cur := m.v.Cursor(); cur.Y != before.Y || cur.X != before.X+1 {
		t.Errorf("after the wheel: cursor %+v, from %+v", cur, before)
	}
}

// Only the drag's own button ends its handler: a click of another button
// during the drag leaves the selection's anchor where it was.
func TestDragOtherButton(t *testing.T) {
	c, _ := mouseCopyClient(t)
	c.handleInput(uv.MouseClickEvent{X: 1, Y: 1, Button: left})
	mdrag(c, 5, 1)
	c.handleInput(uv.MouseClickEvent{X: 5, Y: 1, Button: right})
	c.handleInput(uv.MouseReleaseEvent{X: 5, Y: 1, Button: right})
	mdrag(c, 7, 2)
	c.handleInput(uv.MouseReleaseEvent{X: 7, Y: 2, Button: left})
	if got := sent(c); len(got) != 1 || got[0] != osc52("ine 027\nline 028") {
		t.Errorf("copied %q", got)
	}
}

// tallHistoryPane is a pane of cols x rows that has printed lines "line
// 000" to "line <n-1>" and a "$ " prompt.
func tallHistoryPane(t *testing.T, block string, n, cols, rows int) *pane.Pane {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(uint16(cols), uint16(rows)), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	for i := range n {
		fmt.Fprintf(src, "line %03d\r\n", i)
	}
	src.VTWrite([]byte("$ "))
	snap, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	p, err := pane.New(block, 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if err := p.Feed(append(snap, fmt.Sprintf(resizeMsg, cols, rows)...)); err != nil || !p.Ready() {
		t.Fatalf("pane not ready: %v", err)
	}
	return p
}

// A mouse binding over a pane that isn't ready does nothing, silently;
// a key's copy-mode still says so.
func TestMouseOnPaneNotReady(t *testing.T) {
	c, _ := mouseClient(t)
	c.panes["b2"] = &paneState{}
	wheel(c, 25, 2, true)
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: left})
	mdrag(c, 27, 3)
	c.handleInput(uv.MouseReleaseEvent{X: 27, Y: 3, Button: left})
	if c.message != "" || c.paneModes["b2"] != nil {
		t.Errorf("message %q, mode %v", c.message, c.paneModes["b2"])
	}
	c.view.Windows[0].FocusedBlockID = "b2"
	press(c, "ctrl+b", "[")
	if !strings.Contains(c.message, "not ready") {
		t.Errorf("prefix [: message %q", c.message)
	}
}

// The condition sees the output already queued: a program that has just
// turned mouse reporting on gets the wheel, rather than copy mode.
func TestMouseConditionFreshMirror(t *testing.T) {
	c, rec := mouseClient(t)
	c.panes["b2"] = &paneState{p: modePane(t, "b2", modeNone)}
	c.chunkCh <- chunk{block: "b2", data: []byte(modeNormal)}
	wheel(c, 25, 2, true)
	if c.paneModes["b2"] != nil || len(blockEvents(rec.calls)) != 1 {
		t.Errorf("mode %v, calls %v", c.paneModes["b2"], rec.calls)
	}
}

// A wheel notch or a drag that only goes to the program doesn't redraw.
func TestForwardedMouseNoRedraw(t *testing.T) {
	c, rec := mouseClient(t)
	c.view.Windows[0].FocusedBlockID = "b2"
	c.dirty = false
	wheel(c, 25, 2, true)
	if c.dirty {
		t.Error("a forwarded wheel notch redraws")
	}
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: left})
	c.dirty = false
	mdrag(c, 26, 3)
	mdrag(c, 27, 4)
	if c.dirty {
		t.Error("a forwarded drag redraws")
	}
	c.handleInput(uv.MouseReleaseEvent{X: 27, Y: 4, Button: left})
	if n := len(blockEvents(rec.calls)); n != 5 {
		t.Errorf("forwarded %d events", n)
	}
}

// A pane held at a larger size than its rect (by another client) shows
// the rows around the cursor; a drag entering copy mode, before any
// frame has drawn it, maps the press to the row shown there.
func TestDragEnteringTallPane(t *testing.T) {
	c, _ := mouseCopyClient(t)
	c.panes["b0"] = &paneState{p: tallHistoryPane(t, "b0", 40, 20, 15)}
	c.handleInput(uv.MouseClickEvent{X: 1, Y: 3, Button: left})
	mdrag(c, 2, 3)
	m := copyModeOf(t, c, "b0")
	// The rect is 9 rows; the cursor, on the prompt, is on the copy's
	// last row (14), so the rows shown are 6 to 14: rect row 3 is row 9.
	r, ok := m.v.Selection()
	if !ok || r.SY != 9 || r.SX != 1 {
		t.Errorf("selection %+v, want it from row 9, column 1", r)
	}
}

// A mode closed mid-drag stays closed until every button is up, even
// when the drag's own button is let go and pressed again meanwhile.
func TestDragModeClosedTwoButtons(t *testing.T) {
	c, _ := mouseCopyClient(t)
	press(c, "ctrl+b", "[")
	c.handleInput(uv.MouseClickEvent{X: 1, Y: 3, Button: left})
	mdrag(c, 2, 3)
	c.handleInput(uv.MouseClickEvent{X: 2, Y: 3, Button: right})
	press(c, "q")
	c.handleInput(uv.MouseReleaseEvent{X: 2, Y: 3, Button: left})
	c.handleInput(uv.MouseClickEvent{X: 1, Y: 2, Button: left})
	mdrag(c, 3, 2)
	c.handleInput(uv.MouseReleaseEvent{X: 3, Y: 2, Button: left})
	if c.paneModes["b0"] != nil || len(sent(c)) != 0 {
		t.Errorf("re-entered %v, copied %q", c.paneModes["b0"] != nil, sent(c))
	}
	c.handleInput(uv.MouseReleaseEvent{X: 3, Y: 2, Button: right})
	c.handleInput(uv.MouseClickEvent{X: 1, Y: 2, Button: left})
	mdrag(c, 3, 2)
	if c.paneModes["b0"] == nil {
		t.Error("the next gesture didn't select")
	}
}

// The anchor is where the drag's own button went down, not the
// gesture's first press.
func TestDragAnchorOwnButton(t *testing.T) {
	c, _ := mouseCopyClient(t)
	press(c, "ctrl+b", "[")
	c.handleInput(uv.MouseClickEvent{X: 10, Y: 3, Button: right})
	c.handleInput(uv.MouseClickEvent{X: 1, Y: 1, Button: left})
	mdrag(c, 3, 2)
	c.handleInput(uv.MouseReleaseEvent{X: 3, Y: 2, Button: left})
	if got := sent(c); len(got) != 1 || got[0] != osc52("ine 027\nline") {
		t.Errorf("copied %q", got)
	}
}

// Motion reporting a button trex doesn't count as held (its press was
// never seen) starts no drag.
func TestDragUnseenButton(t *testing.T) {
	c, _ := mouseCopyClient(t)
	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b0")
	c.handleInput(uv.MouseClickEvent{X: 10, Y: 3, Button: right})
	mdrag(c, 3, 2) // left, never pressed
	mdrag(c, 4, 2)
	if c.mouse.drag != nil || m.v.HasSelection() {
		t.Errorf("drag %v, selection %v", c.mouse.drag, m.v.HasSelection())
	}
}

// A forwarded notch's use still redraws when it changed what is shown:
// here it gives a failed pane's stream another try.
func TestForwardedWheelRedrawsChange(t *testing.T) {
	c, rec := mouseClient(t)
	c.panes["b2"] = &paneState{err: errors.New("failed")}
	c.dirty = false
	wheel(c, 5, 2, true)
	if len(blockEvents(rec.calls)) != 1 || !c.dirty {
		t.Errorf("calls %v, dirty %v", rec.calls, c.dirty)
	}
}

// On a pane whose rect is smaller than the copy, the rows shown stay put
// during a drag: four rows of pointer travel select five rows, though
// each frame would otherwise re-window around the cursor.
func TestDragTallPaneFixedWindow(t *testing.T) {
	c, _ := mouseCopyClient(t)
	c.panes["b0"] = &paneState{p: tallHistoryPane(t, "b0", 40, 20, 15)}
	press(c, "ctrl+b", "[") // the cursor on the copy's last row: rows 6 to 14 shown
	redraw(t, c)
	m := copyModeOf(t, c, "b0")
	c.handleInput(uv.MouseClickEvent{X: 1, Y: 3, Button: left})
	for y := 4; y <= 7; y++ {
		mdrag(c, 1, y)
		redraw(t, c)
	}
	r, ok := m.v.Selection()
	if !ok || r.EY-r.SY != 4 {
		t.Errorf("selection %+v: want 5 rows", r)
	}
	// The rows shown are those the drag started with: the cursor is on
	// the rect's row 7.
	cur := m.v.Cursor()
	if got := cur.Y - m.v.Top() - m.drawOff; got != 7 {
		t.Errorf("cursor drawn on rect row %d, want 7", got)
	}
	c.handleInput(uv.MouseReleaseEvent{X: 1, Y: 7, Button: left})
}
