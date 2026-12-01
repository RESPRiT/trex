package client

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// Hover: motion without a button, which the outer terminal reports
// (1003) while a program in the window shown asks for every motion, and
// which goes to the program under the pointer.

func hover(c *Client, x, y int) { c.handleInput(uv.MouseMotionEvent{X: x, Y: y}) }

// setMode gives block a mirror whose program wrote setup, as if its
// output had just been applied (paneMotion).
func setMode(t *testing.T, c *Client, block, setup string) {
	t.Helper()
	ps := &paneState{p: modePane(t, block, setup)}
	c.panes[block] = ps
	c.motionChanged() // a new mirror, as handleOpened installs one
	c.paneMotion(block, ps)
}

// motionSent is what the draws since the last call sent of 1003: "on"
// or "off" for each MouseMotion sequence, in order, with "mouse on" and
// "mouse off" for MouseReporting's.
func motionSent(c *Client) []string {
	s := c.r.(*fakeScreen)
	var out []string
	for _, seq := range s.sent {
		switch {
		case bytes.Equal(seq, render.MouseMotion(true)):
			out = append(out, "on")
		case bytes.Equal(seq, render.MouseMotion(false)):
			out = append(out, "off")
		case bytes.Equal(seq, render.MouseReporting(true)):
			out = append(out, "mouse on")
		case bytes.Equal(seq, render.MouseReporting(false)):
			out = append(out, "mouse off")
		}
	}
	s.sent = nil
	return out
}

func checkMotion(t *testing.T, c *Client, what string, want ...string) {
	t.Helper()
	mustDraw(t, c)
	if got := motionSent(c); !slices.Equal(got, want) {
		t.Errorf("%s: sent %q, want %q", what, got, want)
	}
}

// 1003 follows the panes of the window shown, as tmux 3.8 does: on while
// any of them (active or not) asks for every motion, by the mode its
// program set last; off when none does, when the one that did is in copy
// mode, when the window shown changes to one where none does, while the
// mouse is off, and while the connection is down. A pane of another
// window counts for nothing.
func TestMotionFollowsPanes(t *testing.T) {
	c, _ := mouseClient(t)
	mustRun(t, c, "set -g mouse on") // the option as the fields say
	checkMotion(t, c, "no program asks")

	setMode(t, c, "b1", modeAny) // w1's
	checkMotion(t, c, "a pane of another window asks")

	setMode(t, c, "b2", modeAny) // not the focused pane
	checkMotion(t, c, "b2 asks", "on")
	checkMotion(t, c, "again, nothing changed")

	// The program's own output, as it is applied.
	c.handleChunk(chunk{block: "b2", data: []byte("\x1b[?1003l")})
	checkMotion(t, c, "b2's output turns 1003 off", "off")
	c.handleChunk(chunk{block: "b2", data: []byte("\x1b[?1003h")})
	checkMotion(t, c, "b2's output turns it on", "on")
	c.handleChunk(chunk{block: "b2", data: []byte("text")})
	checkMotion(t, c, "b2's output, no mode")

	mustRun(t, c, "copy-mode -t 0.1")
	checkMotion(t, c, "b2 in copy mode", "off")
	mustRun(t, c, "send-keys -t 0.1 -X cancel")
	checkMotion(t, c, "b2 out of copy mode", "on")

	// The mode set last, not the bits: 1000 after 1003 is button events.
	setMode(t, c, "b2", "\x1b[?1003h\x1b[?1000h")
	checkMotion(t, c, "b2 asks for 1000 after 1003", "off")
	setMode(t, c, "b2", modeAny)
	checkMotion(t, c, "b2 asks again", "on")

	mustRun(t, c, "select-window -t :1")
	pump(c)
	checkMotion(t, c, "window 1 shown, b1 asks")
	setMode(t, c, "b1", modeButton)
	checkMotion(t, c, "b1 stops", "off")
	mustRun(t, c, "select-window -t :0")
	pump(c)
	checkMotion(t, c, "window 0 again", "on")

	// The mouse off turns 1003 off with the rest; on again, 1003 follows
	// mouse reporting's sequence, which leaves it off.
	mustRun(t, c, "set -g mouse off")
	checkMotion(t, c, "mouse off", "mouse off")
	mustRun(t, c, "set -g mouse on")
	checkMotion(t, c, "mouse on", "mouse on", "on")

	c.setLink(nil, "")
	checkMotion(t, c, "connection down", "off")
}

// 1003 waits for the mouse reporting sequence queued before it: sent
// first, the tracking mode the latter sets would undo it. A failed send
// of either is tried again, in that order.
func TestMotionAfterMouse(t *testing.T) {
	c, _ := mouseClient(t)
	mustRun(t, c, "set -g mouse on") // the option as the fields say
	setMode(t, c, "b2", modeAny)
	checkMotion(t, c, "b2 asks", "on")
	mustRun(t, c, "set -g mouse off", "set -g mouse on")
	s := c.r.(*fakeScreen)
	s.sendErr = errors.New("odd failure")
	mustDraw(t, c) // mouse on fails and waits; motion waits behind it
	s.sendErr = nil
	if c.oob.seq[outMouse] == nil || c.oob.seq[outMotion] == nil {
		t.Fatalf("after a failed send: mouse %q, motion %q queued", c.oob.seq[outMouse], c.oob.seq[outMotion])
	}
	mustDraw(t, c) // the mouse's retry isn't due: nothing goes
	if got := motionSent(c); len(got) != 0 {
		t.Errorf("before the retry: sent %q", got)
	}
	c.oob.notBefore[outMouse] = c.oob.notBefore[outMouse].AddDate(-1, 0, 0)
	checkMotion(t, c, "retry", "mouse on", "on")
}

// Leave turns 1003 off, with the rest of mouse reporting; Enter never
// turns it on.
func TestLeaveTurnsMotionOff(t *testing.T) {
	var b bytes.Buffer
	r := render.New(&b)
	r.Mouse = true
	if err := r.Enter(); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b.Bytes(), []byte("\x1b[?1003h")) {
		t.Errorf("Enter turned 1003 on: %q", b.Bytes())
	}
	if err := r.Send(render.MouseMotion(true)); err != nil {
		t.Fatal(err)
	}
	b.Reset()
	if err := r.Leave(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b.Bytes(), []byte("\x1b[?1003l")) {
		t.Errorf("Leave left 1003 on: %q", b.Bytes())
	}
	// And the client queues nothing once its outbox is closed (finish
	// does that before the terminal is restored).
	c, _ := mouseClient(t)
	setMode(t, c, "b2", modeAny)
	c.closeOutbox()
	c.syncMotion()
	if c.oob.seq[outMotion] != nil {
		t.Errorf("motion queued after the outbox closed")
	}
}

// Hover goes to the program under the pointer, active pane or not, if it
// asks for every motion: not to one that asks for buttons only, not over
// a border or the status line, not to a pane in copy mode, not while a
// prompt or the pane numbers show, and not twice for one cell. It draws nothing,
// owes no echo, and leaves a pending prefix pending.
func TestHoverForwarded(t *testing.T) {
	c, rec := mouseClient(t)
	setMode(t, c, "b2", modeAny)
	mustDraw(t, c)
	rec.calls = nil
	c.dirty = false

	hover(c, 25, 3) // b2, not the focused pane
	pump(c)
	checkCalls(t, "over b2", rec.calls, mouseCall(t, "b2", "mouse", map[string]any{"action": "motion", "x": 4, "y": 3}))
	if c.dirty {
		t.Errorf("a hover marked the frame")
	}
	if c.echo.owed != 0 {
		t.Errorf("a hover owes an echo: %+v", c.echo) // only presses do (echoState)
	}
	rec.calls = nil
	hover(c, 25, 3)
	hover(c, 5, 3)  // b0: buttons only
	hover(c, 20, 3) // the border
	hover(c, 25, 9) // the status line
	pump(c)
	if len(rec.calls) != 0 {
		t.Errorf("same cell, b0, border, status: %v", rec.calls)
	}

	press(c, "C-b")
	hover(c, 26, 3)
	pump(c)
	if c.table != "prefix" || len(blockEvents(rec.calls)) != 1 {
		t.Errorf("with the prefix pending: table %q, calls %v", c.table, rec.calls)
	}
	press(c, "Escape")
	rec.calls = nil

	mustRun(t, c, "copy-mode -t 0.1")
	hover(c, 27, 3)
	pump(c)
	if len(rec.calls) != 0 {
		t.Errorf("b2 in copy mode: %v", rec.calls)
	}
	mustRun(t, c, "send-keys -t 0.1 -X cancel")

	mustRun(t, c, "command-prompt")
	if c.overlay == nil {
		t.Fatal("no prompt")
	}
	rec.calls = nil
	hover(c, 28, 3)
	pump(c)
	if len(rec.calls) != 0 {
		t.Errorf("prompt open: %v", rec.calls)
	}
	c.clearOverlay(c.overlay)

	mustRun(t, c, "display-panes")
	if _, ok := c.overlay.(*DisplayPanes); !ok {
		t.Fatalf("overlay %T, not the pane numbers", c.overlay)
	}
	hover(c, 29, 3)
	pump(c)
	if len(rec.calls) != 0 || c.overlay == nil {
		t.Errorf("pane numbers shown: calls %v, overlay %T", rec.calls, c.overlay)
	}
}

// One hover is out at a time: those that come before its answer leave
// the newest waiting, sent when the answer comes. A press or any other
// event sent to the same pane meanwhile drops the one waiting, which is
// older.
func TestHoverCoalesced(t *testing.T) {
	c, rec := mouseClient(t)
	setMode(t, c, "b2", modeAny)
	rec.calls = nil
	rec.holdView["block.event"] = true
	for x := 22; x < 30; x++ {
		hover(c, x, 3)
	}
	pump(c)
	at := func(x int) call {
		return mouseCall(t, "b2", "mouse", map[string]any{"action": "motion", "x": x, "y": 3})
	}
	checkCalls(t, "a fast pointer", rec.calls, at(1))
	rec.applyHeld()
	rec.answerHeld()
	pump(c)
	checkCalls(t, "after the answer", rec.calls, at(1), at(8))
	pump(c)
	rec.calls = nil

	// The newest waits behind the one out; a click drops it.
	rec.holdView["block.event"] = true
	hover(c, 30, 3)
	hover(c, 31, 3)
	rec.holdView = map[string]bool{}
	click(c, 32, 3, left, 0)
	rec.applyHeld()
	rec.answerHeld()
	pump(c)
	checkCalls(t, "a click behind a hover", blockEvents(rec.calls),
		at(9),
		mouseCall(t, "b2", "mouse", mpress(11, 3, "left", leftHeld)),
		mouseCall(t, "b2", "mouse", mrelease(11, 3, "left")))

	// A connection lost with one out: the next connection starts afresh.
	rec.calls = nil
	rec.holdView["block.event"] = true
	hover(c, 33, 3)
	hover(c, 34, 3)
	c.connLost(errors.New("dropped"))
	if h := c.mouse.hover; h.inFlight || len(h.waiting) != 0 {
		t.Errorf("after the drop: %+v", c.mouse.hover)
	}
}

// Hover goes only to a pane that is trex's, or that it is taking; not to
// another client's, nor to one nobody owns. And it is never use: it takes no panes from another client, under any
// window-size, where tmux counts motion as the client's activity; nor
// does it assert trex's window, as a click does. A click still takes.
func TestHoverTakesNothing(t *testing.T) {
	c, rec := mouseClient(t)
	setMode(t, c, "b2", modeAny)
	c.sessWin = "w1" // the session shows another window: a click asserts w0
	b2 := &c.view.Windows[0].Layers[0].Blocks[1]
	x := 24
	for _, mode := range []string{"manual", "latest"} {
		mustRun(t, c, "set -g window-size "+mode)
		for _, tc := range []struct {
			owner string
			want  []string
		}{{"me", []string{"block.event"}}, {"", nil}, {"rex-app", nil}} {
			b2.Owner = tc.owner
			c.applyView()
			rec.calls = nil
			x++
			hover(c, x, 3)
			pump(c)
			if got := callMethods(rec.calls); !slices.Equal(got, tc.want) {
				t.Errorf("hover over a pane of %q under %s: %v, want %v", tc.owner, mode, got, tc.want)
			}
		}
	}
	if c.sessWin != "w1" {
		t.Errorf("a hover asserted trex's window")
	}
	rec.calls = nil
	click(c, 27, 3, left, 0)
	pump(c)
	if got := callMethods(rec.calls); !slices.Contains(got, "session.own_block") {
		t.Errorf("click under latest: %v", got)
	}
	rec.calls = nil
	hover(c, x+2, 3) // the take is pending: the pane is as good as trex's
	pump(c)
	if got := callMethods(rec.calls); !slices.Equal(got, []string{"block.event"}) {
		t.Errorf("hover while the take is pending: %v", got)
	}
}

// callMethods is the methods of calls, in order, without resizes and
// view fetches.
func callMethods(calls []call) []string {
	var out []string
	for _, cl := range calls {
		if cl.Method != "com.superlogical.terminal.resize" && cl.Method != "session.view" {
			out = append(out, cl.Method)
		}
	}
	return out
}

// Over a floating pane, hover goes to the floating pane in front, not
// the tiled pane behind it; over a floating pane's box, to nobody.
func TestHoverFloat(t *testing.T) {
	c, rec := floatClient(t, 40, 14, nil, modeAny)
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	redraw(t, c)
	var front, box [2]int
	frontBlock := ""
	for y := 0; y < c.h && (frontBlock == "" || box == [2]int{}); y++ {
		for x := 0; x < c.w; x++ {
			h := c.hit(x, y)
			behind := false
			for _, lp := range c.lay.Panes {
				r := lp.Rect
				behind = behind || !lp.Floating && x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
			}
			switch {
			case h.Kind == hitPane && c.isFloating(h.Block) && behind && frontBlock == "":
				front, frontBlock = [2]int{x, y}, h.Block
			case h.Kind == hitBorder && h.Float && behind && box == [2]int{}:
				box = [2]int{x, y}
			}
		}
	}
	if frontBlock == "" || box == [2]int{} {
		t.Fatalf("no floating pane over a tiled one: front %q, box %v", frontBlock, box)
	}
	rec.calls = nil
	hover(c, box[0], box[1])
	pump(c)
	if len(rec.calls) != 0 {
		t.Errorf("over the box at %v: %v", box, rec.calls)
	}
	hover(c, front[0], front[1])
	pump(c)
	if ev := blockEvents(rec.calls); len(ev) != 1 || !strings.Contains(ev[0].Payload, `"block_id":"`+frontBlock+`"`) {
		t.Errorf("over %s at %v: %v", frontBlock, front, rec.calls)
	}
}

// The frame's check costs nothing while nothing changed: syncMotion
// reads a bool, and asks the panes' answers (no mirror) only after
// motionChanged.
func TestMotionCheckAllocs(t *testing.T) {
	c, _ := mouseClient(t)
	mustRun(t, c, "set -g mouse on")
	for _, setup := range []string{modeAny, modeButton} {
		setMode(t, c, "b2", setup)
		mustDraw(t, c)
		if n := testing.AllocsPerRun(100, c.syncMotion); n != 0 {
			t.Errorf("b2 in %q, nothing changed: %v allocations a frame", setup, n)
		}
		if n := testing.AllocsPerRun(100, func() { c.motionChanged(); c.syncMotion() }); n != 0 {
			t.Errorf("b2 in %q, recomputed: %v allocations", setup, n)
		}
	}
}

// Each pane keeps its own waiting hover: a program gets the pointer's
// last place in it even when the pointer moves on to another pane
// before the answer, the pane that waited longest going first; and a
// click on another pane drops only that pane's.
func TestHoverWaitingPerPane(t *testing.T) {
	c, rec := mouseClient(t)
	setMode(t, c, "b0", modeAny)
	setMode(t, c, "b2", modeAny)
	rec.calls = nil
	motion := func(b string, x, y int) call {
		return mouseCall(t, b, "mouse", map[string]any{"action": "motion", "x": x, "y": y})
	}
	rec.holdView["block.event"] = true
	for x := 22; x < 30; x++ {
		hover(c, x, 3) // b2
	}
	hover(c, 5, 3) // then b0
	hover(c, 6, 3)
	pump(c)
	rec.releaseHeld()
	pump(c)
	rec.releaseHeld()
	pump(c)
	checkCalls(t, "b2 then b0", rec.calls, motion("b2", 1, 3), motion("b2", 8, 3), motion("b0", 6, 3))

	// A click on b0 drops b0's waiting hover, not b2's.
	rec.calls = nil
	rec.holdView["block.event"] = true
	hover(c, 30, 4) // b2, out
	hover(c, 31, 4) // b2, waits
	hover(c, 7, 4)  // b0, waits
	rec.holdView = map[string]bool{}
	click(c, 8, 5, left, 0)
	rec.releaseHeld()
	pump(c)
	checkCalls(t, "click on b0", blockEvents(rec.calls),
		motion("b2", 9, 4),
		mouseCall(t, "b0", "mouse", mpress(8, 5, "left", leftHeld)),
		mouseCall(t, "b0", "mouse", mrelease(8, 5, "left")),
		motion("b2", 10, 4))
}

// A waiting hover goes only to a pane that can still have it: shown in
// the layout, and still asking for every motion.
func TestHoverWaitingDropped(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(t *testing.T, c *Client)
	}{
		{"select-window", func(t *testing.T, c *Client) { mustRun(t, c, "select-window -t :1"); pump(c) }},
		{"pane stops asking", func(t *testing.T, c *Client) { setMode(t, c, "b2", modeButton) }},
		{"zoom hides it", func(t *testing.T, c *Client) {
			v := c.view
			v.Windows[0].TiledZoomedBlockID, v.Windows[0].ZoomedBlockID = "b0", "b0"
			c.applyView()
		}},
		{"copy mode", func(t *testing.T, c *Client) { mustRun(t, c, "copy-mode -t 0.1") }},
		{"another client takes it", func(t *testing.T, c *Client) {
			c.view.Windows[0].Layers[0].Blocks[1].Owner = "rex-app"
			c.applyView()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := mouseClient(t)
			setMode(t, c, "b2", modeAny)
			rec.calls = nil
			rec.holdView["block.event"] = true
			hover(c, 25, 3)
			hover(c, 26, 3)
			pump(c)
			tc.do(t, c)
			rec.releaseHeld()
			pump(c)
			if got := blockEvents(rec.calls); len(got) != 1 {
				t.Errorf("the waiting hover went after %s: %v", tc.name, got)
			}
		})
	}
}

// A refused hover is logged, never shown, whichever of its answer and
// its async error reaches the loop first; another block.event's refusal
// that came while a hover was out is still shown.
func TestHoverRefusedQuiet(t *testing.T) {
	drain := func(c *Client) {
		for {
			select {
			case err := <-c.asyncErrs:
				c.handleAsyncErr(err)
			default:
				return
			}
		}
	}
	refusal := &rex.APIError{Code: "not_found", Message: "block not found: b2", Status: 404}
	for _, answerFirst := range []bool{true, false} {
		c, rec := mouseClient(t)
		setMode(t, c, "b2", modeAny)
		rec.refuse["block.event"] = refusal
		for i := range 50 {
			hover(c, 22+i%18, 3)
			if answerFirst {
				pump(c)
				drain(c)
			} else {
				drain(c)
				pump(c)
			}
			if c.message != "" {
				t.Fatalf("answer first %v: hover %d flashed %q", answerFirst, i, c.message)
			}
		}
	}

	// A wheel's refusal comes while a hover is out: shown once the
	// hover's answer says the refusal wasn't its.
	c, rec := mouseClient(t)
	setMode(t, c, "b2", modeAny)
	rec.holdView["block.event"] = true
	hover(c, 25, 3)
	c.handleAsyncErr(&rex.CallError{Method: "block.event", Err: refusal})
	if c.message != "" {
		t.Errorf("shown before the hover's answer: %q", c.message)
	}
	rec.releaseHeld()
	pump(c)
	if c.message == "" {
		t.Errorf("another call's refusal was swallowed")
	}
}
