package client

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/rex"
)

// Mouse modes a program may set, as it writes them.
const (
	modeNone   = ""
	modeX10    = "\x1b[?9h"
	modeNormal = "\x1b[?1000h\x1b[?1006h"
	modeButton = "\x1b[?1002h\x1b[?1006h"
	modeAny    = "\x1b[?1003h\x1b[?1006h"
)

// modeSnapshot is a stream's start for a terminal whose program has
// written setup, such as a mouse mode: its snapshot, then a resize.
func modeSnapshot(t *testing.T, setup string) []byte {
	t.Helper()
	return modeSnapshotSized(t, setup, 20, 5)
}

func modeSnapshotSized(t *testing.T, setup string, cols, rows int) []byte {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(uint16(cols), uint16(rows)))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	src.VTWrite([]byte(setup))
	snap, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return append(snap, fmt.Sprintf(resizeMsg, cols, rows)...)
}

// paneSizes are the sizes mouseClient's layout gives its panes.
var paneSizes = map[string][2]int{"b0": {20, 9}, "b1": {40, 9}, "b2": {19, 9}}

// modePane is a mirror whose program has written setup.
func modePane(t *testing.T, block, setup string) *pane.Pane {
	t.Helper()
	p, err := pane.New(block, 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	sz, ok := paneSizes[block]
	if !ok {
		sz = [2]int{20, 5}
	}
	if err := p.Feed(modeSnapshotSized(t, setup, sz[0], sz[1])); err != nil || !p.Ready() {
		t.Fatalf("pane not ready: %v", err)
	}
	return p
}

// mouseClient is testClient with the mouse on, b0, b1 and b2's programs
// in mode 1002 with SGR, and a frame drawn, so the status line's spans
// are known. Its layout (40x10): b0 at columns 0–19, a border at 20, b2
// at 21–39, rows 0–8; the status line on row 9 is "[work] 0:one* 1:zsh ",
// window 0 at columns 7–12 and 1 at 14–18.
func mouseClient(t *testing.T) (*Client, *fakeLink) {
	t.Helper()
	c, rec := testClient(t, "ctrl+b")
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	addDrawer(t, c)
	for _, b := range []string{"b0", "b1", "b2"} {
		c.panes[b] = &paneState{p: modePane(t, b, modeButton)}
	}
	redraw(t, c)
	return c, rec
}

func redraw(t *testing.T, c *Client) {
	t.Helper()
	if _, err := c.frame(); err != nil {
		t.Fatal(err)
	}
}

var (
	left  = uv.MouseLeft
	right = uv.MouseRight
)

func click(c *Client, x, y int, b uv.MouseButton, mod uv.KeyMod) {
	c.handleInput(uv.MouseClickEvent{X: x, Y: y, Button: b, Mod: mod})
	c.handleInput(uv.MouseReleaseEvent{X: x, Y: y, Button: b, Mod: mod})
}

// mouseCall is the block.event call mousePayload makes, written out.
func mouseCall(t *testing.T, block, typ string, payload map[string]any) call {
	t.Helper()
	b, err := json.Marshal(map[string]any{"session_id": "sess", "block_id": block, "event": map[string]any{"type": typ, "payload": payload}})
	if err != nil {
		t.Fatal(err)
	}
	return call{"block.event", string(b)}
}

func mpress(x, y int, button string, held map[string]bool) map[string]any {
	p := map[string]any{"action": "press", "button": button, "x": x, "y": y}
	if held != nil {
		p["buttons"] = held
	}
	return p
}

func mrelease(x, y int, button string) map[string]any {
	return map[string]any{"action": "release", "button": button, "x": x, "y": y}
}

func mmotion(x, y int, held map[string]bool) map[string]any {
	return map[string]any{"action": "motion", "buttons": held, "x": x, "y": y}
}

var leftHeld = map[string]bool{"left": true}

func focusCall(block string) call {
	return call{"session.focus_block", `{"block_id":"` + block + `","session_id":"sess"}`}
}

func TestMouseHit(t *testing.T) {
	c, _ := mouseClient(t)
	for _, tc := range []struct {
		x, y int
		want hit
	}{
		{0, 0, hit{Kind: hitPane, Block: "b0", Window: -1}},
		{19, 8, hit{Kind: hitPane, Block: "b0", Window: -1}},
		{20, 3, hit{Kind: hitBorder, Block: "b0", Window: -1}},
		{21, 0, hit{Kind: hitPane, Block: "b2", Window: -1}},
		{39, 8, hit{Kind: hitPane, Block: "b2", Window: -1}},
		{0, 9, hit{Kind: hitStatus, Window: -1, Place: keys.LocStatusLeft}},
		{6, 9, hit{Kind: hitStatus, Window: -1, Place: keys.LocStatusLeft}},
		{7, 9, hit{Kind: hitStatus, Window: 0, Place: keys.LocStatus}},
		{12, 9, hit{Kind: hitStatus, Window: 0, Place: keys.LocStatus}},
		{13, 9, hit{Kind: hitStatus, Window: -1, Place: keys.LocStatusDefault}}, // the space between
		{14, 9, hit{Kind: hitStatus, Window: 1, Place: keys.LocStatus}},
		{18, 9, hit{Kind: hitStatus, Window: 1, Place: keys.LocStatus}},
		{19, 9, hit{Kind: hitStatus, Window: 1, Place: keys.LocStatus}}, // the Z of w1's zoom
		{20, 9, hit{Kind: hitStatus, Window: -1, Place: keys.LocStatusDefault}},
		{39, 9, hit{Kind: hitStatus, Window: -1, Place: keys.LocStatusDefault}}, // the list's blank end
		// Outside the frame: nothing.
		{40, 9, hit{Window: -1}},
		{-1, 9, hit{Window: -1}},
		{40, 3, hit{Window: -1}},
		{5, 10, hit{Window: -1}},
	} {
		if got := c.hit(tc.x, tc.y); got != tc.want {
			t.Errorf("hit(%d, %d) = %+v, want %+v", tc.x, tc.y, got, tc.want)
		}
	}
	// A message covers the status line: no window is under the pointer.
	c.flash("hello")
	redraw(t, c)
	if got := c.hit(8, 9); got.Window != -1 || got.Place != keys.LocStatusDefault || !c.mouse.msgShown {
		t.Errorf("under a message: %+v, shown %v", got, c.mouse.msgShown)
	}
	if got := c.hit(1, 9); got.Place != keys.LocStatusDefault {
		t.Errorf("on the session under a message: %+v", got)
	}
	// The indicators are StatusRight.
	c.message, c.table = "", "prefix"
	redraw(t, c)
	if got := c.hit(39, 9); got.Place != keys.LocStatusRight {
		t.Errorf("on the prefix indicator: %+v", got)
	}
	if got := c.hit(20, 9); got.Place != keys.LocStatusDefault {
		t.Errorf("before the prefix indicator: %+v", got)
	}
}

// A border's pane is the one on its left or above it, a corner's too.
func TestBorderPane(t *testing.T) {
	l := &layout.Result{Panes: []layout.Pane{
		{BlockID: "tl", Rect: layout.Rect{X: 0, Y: 0, W: 5, H: 3}},
		{BlockID: "bl", Rect: layout.Rect{X: 0, Y: 4, W: 5, H: 3}},
		{BlockID: "r", Rect: layout.Rect{X: 6, Y: 0, W: 5, H: 7}},
	}}
	for _, tc := range []struct {
		x, y int
		want string
	}{{5, 1, "tl"}, {5, 5, "bl"}, {2, 3, "tl"}, {5, 3, "tl"}} {
		if got := borderPane(l, tc.x, tc.y); got != tc.want {
			t.Errorf("borderPane(%d, %d) = %q, want %q", tc.x, tc.y, got, tc.want)
		}
	}
}

// wouldReport answers as the mirror's terminal would: by the mouse mode
// set last, not the mode bits. After ?1000h ?1002h ?1002l the bit of
// 1000 is still set but the terminal reports nothing, and so on.
func TestWouldReport(t *testing.T) {
	c, _ := mouseClient(t)
	evs := []mouseEvent{
		{Kind: keys.MouseDown, Button: left},
		{Kind: keys.MouseUp, Button: left},
		{Kind: keys.MouseDrag, Button: left},
		{Kind: keys.MouseMove},
		{Kind: keys.WheelUp, Button: uv.MouseWheelUp},
		{Kind: keys.MouseDown, Button: uv.MouseBackward},
	}
	for _, tc := range []struct {
		setup string
		want  string // press, release, drag, hover, wheel, button 8: y or n
	}{
		{modeNone, "nnnnnn"},
		{modeX10, "ynnnnn"},
		{modeNormal, "yynnyy"},
		{"\x1b[?1000h", "yynnyy"},
		{modeButton, "yyynyy"},
		{modeAny, "yyyyyy"},
		{"\x1b[?1000h\x1b[?1002h\x1b[?1002l", "nnnnnn"},
		{"\x1b[?1002h\x1b[?1003h\x1b[?1003l", "nnnnnn"},
		{"\x1b[?1000h\x1b[?1006h\x1b[?9l", "nnnnnn"},
		{"\x1b[?1003h\x1b[?1000h", "yynnyy"},
	} {
		c.panes["b0"] = &paneState{p: modePane(t, "b0", tc.setup)}
		got := ""
		for i := range evs {
			if c.wouldReport("b0", &evs[i]) {
				got += "y"
			} else {
				got += "n"
			}
		}
		if got != tc.want {
			t.Errorf("%q: %s, want %s", tc.setup, got, tc.want)
		}
	}
	c.panes["b0"] = &paneState{}
	if c.wouldReport("b0", &evs[0]) {
		t.Error("no mirror: reported")
	}
}

// The names bindings see, and the pane: a gesture's later events carry
// its first press's place, so -t = means its owner.
func TestMouseNames(t *testing.T) {
	c, _ := mouseClient(t)
	c.paneModes["b0"] = &fakePaneMode{table: "zz"}
	for _, k := range []string{"C-MouseDown1Pane", "MouseDrag1Pane", "MouseDown3Pane", "MouseDragEnd3Pane", "MouseDragEnd1Pane"} {
		if err := bindKey(c.tables, "zz", k, "test-record", ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, k := range []string{"MouseDown3Border", "MouseDown1Status", "WheelUpPane", "M-WheelDownStatusDefault", "MouseMovePane"} {
		if err := bindKey(c.tables, "root", k, "test-record", ""); err != nil {
			t.Fatal(err)
		}
	}
	seen = nil
	for _, ev := range []uv.Event{
		uv.MouseClickEvent{X: 5, Y: 3, Button: left, Mod: uv.ModCtrl},
		uv.MouseMotionEvent{X: 6, Y: 3, Button: left},
		uv.MouseMotionEvent{X: 30, Y: 9, Button: left}, // over the status line: still the owner's
		uv.MouseClickEvent{X: 25, Y: 2, Button: right}, // over b2: still the owner's
		uv.MouseReleaseEvent{X: 25, Y: 2, Button: right},
		uv.MouseReleaseEvent{X: 30, Y: 9, Button: left},
		uv.MouseClickEvent{X: 20, Y: 2, Button: right},
		uv.MouseReleaseEvent{X: 20, Y: 2, Button: right},
		uv.MouseClickEvent{X: 8, Y: 9, Button: left},
		uv.MouseReleaseEvent{X: 8, Y: 9, Button: left},
		uv.MouseWheelEvent{X: 25, Y: 1, Button: uv.MouseWheelUp},
		uv.MouseWheelEvent{X: 25, Y: 9, Button: uv.MouseWheelDown, Mod: uv.ModAlt},
		uv.MouseMotionEvent{X: 25, Y: 1},
	} {
		c.handleInput(ev)
	}
	var got []string
	for _, x := range seen {
		got = append(got, x.Key+">"+x.Mouse.Target+"@"+x.Mouse.Hit.Block)
	}
	// The later press (button 3) runs no binding.
	want := []string{"C-MouseDown1Pane>b0@b0", "MouseDrag1Pane>b0@b0", "MouseDrag1Pane>b0@b0",
		"MouseDragEnd3Pane>b0@b0", "MouseDragEnd1Pane>b0@b0",
		"MouseDown3Border>@b0", "MouseDown1Status>@", "WheelUpPane>b2@b2", "M-WheelDownStatusDefault>@", "MouseMovePane>b2@b2"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("bindings ran\n got %v\nwant %v", got, want)
	}
}

// A click on a pane not focused focuses it and passes the click on, in
// the pane's cells; on the focused pane it is only passed on.
func TestClickFocusesAndForwards(t *testing.T) {
	c, rec := mouseClient(t)
	click(c, 25, 3, left, 0)
	checkCalls(t, "click on b2", rec.calls,
		focusCall("b2"),
		mouseCall(t, "b2", "mouse", mpress(4, 3, "left", leftHeld)),
		mouseCall(t, "b2", "mouse", mrelease(4, 3, "left")))
	rec.calls = nil
	pump(c) // b2's focus call is answered (while it is in flight, a click on b0 focuses it again)
	click(c, 5, 3, right, 0)
	checkCalls(t, "right click on the focused b0", rec.calls,
		mouseCall(t, "b0", "mouse", mpress(5, 3, "right", map[string]bool{"right": true})),
		mouseCall(t, "b0", "mouse", mrelease(5, 3, "right")))
	// Buttons tmux binds to nothing are passed on by root.
	rec.calls = nil
	click(c, 5, 3, uv.MouseBackward, 0)
	checkCalls(t, "button 8", rec.calls,
		mouseCall(t, "b0", "mouse", mpress(5, 3, "eight", map[string]bool{"eight": true})),
		mouseCall(t, "b0", "mouse", mrelease(5, 3, "eight")))
}

// A program that hasn't asked for the mouse gets nothing at all: not a
// press, a release, a drag nor the wheel (the server would start its own
// selection on a left press, and swallow the left button from then on).
// The click still focuses. Mode 9 gets presses only.
func TestForwardOnlyWanted(t *testing.T) {
	for _, tc := range []struct {
		setup string
		pane  *paneState
		want  []string
	}{
		{modeNone, nil, nil},
		{"", &paneState{}, nil}, // no mirror yet
		{modeX10, nil, []string{"press", "release", "press", "release"}}, // a press sent is owed its release
		{modeNormal, nil, []string{"press", "release", "wheel", "press", "release"}},
		{modeButton, nil, []string{"press", "release", "wheel", "press", "motion", "release"}},
		{modeAny, nil, []string{"motion", "press", "release", "wheel", "press", "motion", "release"}},
	} {
		c, rec := mouseClient(t)
		ps := tc.pane
		if ps == nil {
			ps = &paneState{p: modePane(t, "b2", tc.setup)}
		}
		c.panes["b2"] = ps
		c.handleInput(uv.MouseMotionEvent{X: 24, Y: 2})
		click(c, 25, 3, left, 0)
		c.handleInput(uv.MouseWheelEvent{X: 25, Y: 3, Button: uv.MouseWheelUp})
		c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: left})
		c.handleInput(uv.MouseMotionEvent{X: 27, Y: 3, Button: left})
		c.handleInput(uv.MouseReleaseEvent{X: 27, Y: 3, Button: left})
		if !slices.Contains(rec.calls, focusCall("b2")) {
			t.Errorf("%q: the click didn't focus b2: %v", tc.setup, rec.calls)
			continue
		}
		var got []string
		for _, cl := range blockEvents(rec.calls) {
			got = append(got, eventAction(t, cl))
		}
		if strings.Join(got, " ") != strings.Join(tc.want, " ") {
			t.Errorf("%q: sent %v, want %v", tc.setup, got, tc.want)
		}
	}
}

// blockEvents is the block.event calls among calls.
func blockEvents(calls []call) []call {
	var out []call
	for _, cl := range calls {
		if cl.Method == "block.event" {
			out = append(out, cl)
		}
	}
	return out
}

// eventAction is a block.event call's action, or "wheel".
func eventAction(t *testing.T, cl call) string {
	t.Helper()
	var r struct {
		Event struct {
			Type    string
			Payload struct{ Action string }
		}
	}
	if err := json.Unmarshal([]byte(cl.Payload), &r); err != nil || cl.Method != "block.event" {
		t.Fatalf("not a block.event: %v", cl)
	}
	if r.Event.Type == "wheel" {
		return "wheel"
	}
	return r.Event.Payload.Action
}

// A drag goes to the pane it began on wherever the pointer goes, clamped
// to its edges, and so does the release.
func TestDragClamped(t *testing.T) {
	c, rec := mouseClient(t)
	for _, ev := range []uv.Event{
		uv.MouseClickEvent{X: 5, Y: 3, Button: left},
		uv.MouseMotionEvent{X: 6, Y: 3, Button: left},
		uv.MouseMotionEvent{X: 6, Y: 3, Button: left}, // the same cell: dropped
		uv.MouseMotionEvent{X: 30, Y: 4, Button: left},
		uv.MouseMotionEvent{X: 30, Y: 9, Button: left}, // over the status line
		uv.MouseReleaseEvent{X: 35, Y: 9, Button: left},
	} {
		c.handleInput(ev)
	}
	checkCalls(t, "drag", rec.calls,
		mouseCall(t, "b0", "mouse", mpress(5, 3, "left", leftHeld)),
		mouseCall(t, "b0", "mouse", mmotion(6, 3, leftHeld)),
		mouseCall(t, "b0", "mouse", mmotion(19, 4, leftHeld)),
		mouseCall(t, "b0", "mouse", mmotion(19, 8, leftHeld)),
		mouseCall(t, "b0", "mouse", mrelease(19, 8, "left")))
	if c.mouse.owner != "" || c.mouse.held != 0 {
		t.Errorf("after the release: %+v", c.mouse)
	}
}

// Every event of a gesture goes to its owner and runs no focus binding:
// a second button pressed over another pane, a border or the status line
// is the owner's.
func TestGestureStaysWithOwner(t *testing.T) {
	c, rec := mouseClient(t)
	c.handleInput(uv.MouseClickEvent{X: 5, Y: 3, Button: left})
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: right})
	c.handleInput(uv.MouseReleaseEvent{X: 25, Y: 3, Button: right})
	c.handleInput(uv.MouseClickEvent{X: 15, Y: 9, Button: uv.MouseMiddle})
	c.handleInput(uv.MouseReleaseEvent{X: 15, Y: 9, Button: uv.MouseMiddle})
	c.handleInput(uv.MouseReleaseEvent{X: 20, Y: 2, Button: left})
	both := map[string]bool{"left": true, "right": true}
	lm := map[string]bool{"left": true, "middle": true}
	r := mrelease(19, 3, "right")
	r["buttons"] = leftHeld
	m := mrelease(15, 8, "middle")
	m["buttons"] = leftHeld
	checkCalls(t, "gesture", rec.calls,
		mouseCall(t, "b0", "mouse", mpress(5, 3, "left", leftHeld)),
		mouseCall(t, "b0", "mouse", mpress(19, 3, "right", both)),
		mouseCall(t, "b0", "mouse", r),
		mouseCall(t, "b0", "mouse", mpress(15, 8, "middle", lm)),
		mouseCall(t, "b0", "mouse", m),
		mouseCall(t, "b0", "mouse", mrelease(19, 2, "left")))
}

// A press of a button already held (its release was lost), or focus out,
// abandons the gesture: the owner gets the releases it is owed, and the
// press begins anew.
func TestGestureAbandoned(t *testing.T) {
	c, rec := mouseClient(t)
	c.handleInput(uv.MouseClickEvent{X: 5, Y: 3, Button: left})
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: left}) // the release was lost
	c.handleInput(uv.MouseReleaseEvent{X: 25, Y: 3, Button: left})
	checkCalls(t, "lost release", rec.calls,
		mouseCall(t, "b0", "mouse", mpress(5, 3, "left", leftHeld)),
		mouseCall(t, "b0", "mouse", mrelease(5, 3, "left")),
		focusCall("b2"),
		mouseCall(t, "b2", "mouse", mpress(4, 3, "left", leftHeld)),
		mouseCall(t, "b2", "mouse", mrelease(4, 3, "left")))
	rec.calls = nil
	c.view.Windows[0].FocusedBlockID = "b2" // as the server would have it
	c.handleInput(uv.MouseClickEvent{X: 26, Y: 4, Button: left})
	c.handleInput(uv.MouseClickEvent{X: 26, Y: 4, Button: right})
	c.handleInput(uv.BlurEvent{})
	c.handleInput(uv.MouseReleaseEvent{X: 26, Y: 4, Button: left}) // after focus out: its press is forgotten
	r := mrelease(5, 4, "left")
	r["buttons"] = map[string]bool{"right": true}
	checkCalls(t, "focus out", rec.calls,
		mouseCall(t, "b2", "mouse", mpress(5, 4, "left", leftHeld)),
		mouseCall(t, "b2", "mouse", mpress(5, 4, "right", map[string]bool{"left": true, "right": true})),
		mouseCall(t, "b2", "mouse", r),
		mouseCall(t, "b2", "mouse", mrelease(5, 4, "right")))
	if c.mouse.held != 0 || c.mouse.owner != "" {
		t.Errorf("after focus out: %+v", c.mouse)
	}
}

// A release reaches its owner even once it isn't shown, or has entered
// a mode; once its block is gone, nothing is sent and the state clears.
func TestReleaseOwed(t *testing.T) {
	c, rec := mouseClient(t)
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: right})
	setWin(c, "w1")
	c.applyView()
	redraw(t, c)
	c.handleInput(uv.MouseMotionEvent{X: 2, Y: 2, Button: right}) // over b1 now, still b2's
	c.handleInput(uv.MouseReleaseEvent{X: 2, Y: 2, Button: right})
	rh := map[string]bool{"right": true}
	checkCalls(t, "hidden owner", blockEvents(rec.calls),
		mouseCall(t, "b2", "mouse", mpress(4, 3, "right", rh)),
		mouseCall(t, "b2", "mouse", mmotion(0, 2, rh)),
		mouseCall(t, "b2", "mouse", mrelease(0, 2, "right")))

	c, rec = mouseClient(t)
	c.handleInput(uv.MouseClickEvent{X: 5, Y: 3, Button: right})
	c.paneModes["b0"] = &fakePaneMode{table: "copy-mode-vi"}
	c.handleInput(uv.MouseMotionEvent{X: 6, Y: 3, Button: right}) // the mode's: dropped
	c.handleInput(uv.MouseReleaseEvent{X: 6, Y: 3, Button: right})
	checkCalls(t, "owner in a mode", rec.calls,
		mouseCall(t, "b0", "mouse", mpress(5, 3, "right", rh)),
		mouseCall(t, "b0", "mouse", mrelease(6, 3, "right")))

	c, rec = mouseClient(t)
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: right})
	c.view.Windows[0].Layers[0].Layout = &rex.Node{BlockID: "b0"}
	c.view.Windows[0].Layers[0].Blocks = c.view.Windows[0].Layers[0].Blocks[:1]
	c.applyView()
	c.handleInput(uv.MouseReleaseEvent{X: 25, Y: 3, Button: right})
	if evs := blockEvents(rec.calls); len(evs) != 1 || c.mouse.held != 0 || c.mouse.owner != "" {
		t.Errorf("owner gone: sent %v, state %+v", evs, c.mouse)
	}
}

// A drag or release whose press trex never saw isn't forwarded; a
// release naming no button releases all of them.
func TestUnseenAndX10Release(t *testing.T) {
	c, rec := mouseClient(t)
	c.handleInput(uv.MouseMotionEvent{X: 6, Y: 3, Button: left})
	c.handleInput(uv.MouseReleaseEvent{X: 6, Y: 3, Button: left})
	checkCalls(t, "unseen press", rec.calls)
	c.handleInput(uv.MouseClickEvent{X: 5, Y: 3, Button: left})
	c.handleInput(uv.MouseClickEvent{X: 5, Y: 3, Button: right})
	c.handleInput(uv.MouseReleaseEvent{X: 5, Y: 3, Button: uv.MouseNone})
	if n := len(rec.calls); n != 4 || eventAction(t, rec.calls[2]) != "release" || eventAction(t, rec.calls[3]) != "release" {
		t.Errorf("an X10 release: %v", rec.calls)
	}
	if c.mouse.held != 0 {
		t.Errorf("held %b after an X10 release", c.mouse.held)
	}
}

// Motion read in one go is one event.
func TestMotionCoalesced(t *testing.T) {
	c, rec := mouseClient(t)
	c.handleInput(uv.MouseClickEvent{X: 5, Y: 3, Button: left})
	rec.calls = nil
	c.handleEvents([]uv.Event{
		uv.MouseMotionEvent{X: 6, Y: 3, Button: left},
		uv.MouseMotionEvent{X: 7, Y: 3, Button: left},
		uv.MouseMotionEvent{X: 8, Y: 3, Button: left},
		uv.MouseReleaseEvent{X: 8, Y: 3, Button: left},
	})
	checkCalls(t, "burst", rec.calls,
		mouseCall(t, "b0", "mouse", mmotion(8, 3, leftHeld)),
		mouseCall(t, "b0", "mouse", mrelease(8, 3, "left")))
	evs := coalesceMotion([]uv.Event{
		uv.MouseMotionEvent{X: 1, Button: left}, uv.MouseMotionEvent{X: 2, Button: left, Mod: uv.ModCtrl},
		uv.MouseMotionEvent{X: 3, Button: left, Mod: uv.ModCtrl}, uv.KeyPressEvent{Code: 'a'}, uv.MouseMotionEvent{X: 4},
	})
	if len(evs) != 4 || evs[0].(uv.MouseMotionEvent).X != 1 || evs[1].(uv.MouseMotionEvent).X != 3 {
		t.Errorf("coalesced %v", evs)
	}
}

// Button 1 goes without shift: the Rex server takes a shift+left press
// for its own selection and then swallows every left event to that
// terminal. Other buttons, and other modifiers, keep theirs.
func TestShiftLeftStripped(t *testing.T) {
	c, rec := mouseClient(t)
	c.handleInput(uv.MouseClickEvent{X: 5, Y: 3, Button: left, Mod: uv.ModShift})
	c.handleInput(uv.MouseMotionEvent{X: 6, Y: 3, Button: left, Mod: uv.ModShift})
	c.handleInput(uv.MouseReleaseEvent{X: 6, Y: 3, Button: left, Mod: uv.ModShift | uv.ModCtrl})
	click(c, 5, 3, right, uv.ModShift)
	click(c, 5, 3, uv.MouseMiddle, uv.ModShift|uv.ModAlt|uv.ModCtrl)
	r := mrelease(6, 3, "left")
	r["mods"] = "ctrl"
	rp, rr := mpress(5, 3, "right", map[string]bool{"right": true}), mrelease(5, 3, "right")
	rp["mods"], rr["mods"] = "shift", "shift"
	mp, mr := mpress(5, 3, "middle", map[string]bool{"middle": true}), mrelease(5, 3, "middle")
	mp["mods"], mr["mods"] = "shift+ctrl+alt", "shift+ctrl+alt"
	checkCalls(t, "shift", rec.calls,
		mouseCall(t, "b0", "mouse", mpress(5, 3, "left", leftHeld)),
		mouseCall(t, "b0", "mouse", mmotion(6, 3, leftHeld)),
		mouseCall(t, "b0", "mouse", r),
		mouseCall(t, "b0", "mouse", rp), mouseCall(t, "b0", "mouse", rr),
		mouseCall(t, "b0", "mouse", mp), mouseCall(t, "b0", "mouse", mr))
	// Still a binding's name has the shift.
	me := &mouseEvent{Kind: keys.MouseDown, Button: left, Mod: uv.ModShift, Hit: hit{Kind: hitPane}}
	if me.name() != "S-MouseDown1Pane" {
		t.Errorf("name %q", me.name())
	}
}

// The wheel over a pane goes to its program, a notch an event, with its
// modifiers; over the status line it selects the previous or next window.
func TestWheel(t *testing.T) {
	c, rec := mouseClient(t)
	c.handleInput(uv.MouseWheelEvent{X: 25, Y: 2, Button: uv.MouseWheelUp})
	c.handleInput(uv.MouseWheelEvent{X: 25, Y: 2, Button: uv.MouseWheelDown, Mod: uv.ModCtrl})
	c.handleInput(uv.MouseWheelEvent{X: 25, Y: 2, Button: uv.MouseWheelLeft})
	c.handleInput(uv.MouseWheelEvent{X: 25, Y: 2, Button: uv.MouseWheelRight})
	c.handleInput(uv.MouseWheelEvent{X: 20, Y: 2, Button: uv.MouseWheelUp})
	w := func(k string, v int, mods string) map[string]any {
		p := map[string]any{"x": 4, "y": 2, k: v, "delta_mode": "line"}
		if mods != "" {
			p["mods"] = mods
		}
		return p
	}
	checkCalls(t, "wheel", rec.calls,
		mouseCall(t, "b2", "wheel", w("delta_y", -1, "")),
		mouseCall(t, "b2", "wheel", w("delta_y", 1, "ctrl")),
		mouseCall(t, "b2", "wheel", w("delta_x", -1, "")),
		mouseCall(t, "b2", "wheel", w("delta_x", 1, "")))
	if c.view.Windows[0].FocusedBlockID != "b0" {
		t.Errorf("the wheel moved focus to %s", c.view.Windows[0].FocusedBlockID)
	}
	rec.calls = nil
	c.handleInput(uv.MouseWheelEvent{X: 3, Y: 9, Button: uv.MouseWheelUp}) // on the session: nothing, as in tmux
	c.handleInput(uv.MouseWheelEvent{X: 15, Y: 9, Button: uv.MouseWheelUp})
	c.handleInput(uv.MouseWheelEvent{X: 8, Y: 9, Button: uv.MouseWheelDown})
	// On the list's columns but no window's name: still steps, where
	// tmux does nothing.
	c.handleInput(uv.MouseWheelEvent{X: 30, Y: 9, Button: uv.MouseWheelUp})
	// Window changes are trex's alone: w1 (sized the first time it
	// shows), w0, w1.
	checkCalls(t, "wheel on the status line", rec.calls, resizeB1)
	if c.win != "w1" {
		t.Errorf("after the wheel on the status line: %s shown, want w1", c.win)
	}
}

// A click on a window's name selects it; elsewhere on the status line it
// does nothing. A click on a border focuses the pane beside it.
func TestClickStatusAndBorder(t *testing.T) {
	c, rec := mouseClient(t)
	click(c, 15, 9, left, 0)
	checkCalls(t, "window 1", rec.calls, resizeB1) // the switch is trex's alone
	if c.win != "w1" {
		t.Errorf("window 1: %s shown", c.win)
	}
	setWin(c, "w0")
	c.applyView()
	rec.calls = nil
	click(c, 30, 9, left, 0)
	click(c, 3, 9, left, 0)
	checkCalls(t, "status elsewhere", rec.calls)
	click(c, 20, 3, left, 0)
	checkCalls(t, "border beside the focused b0", rec.calls)
	c.view.Windows[0].FocusedBlockID = "b2"
	click(c, 20, 3, left, 0)
	checkCalls(t, "border", rec.calls, focusCall("b0"))
}

// statusRow draws a frame, as redraw does, and returns its status line.
func statusRow(t *testing.T, c *Client) string {
	t.Helper()
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	return rowText(f, c.h-1)
}

// When the window list is cut, a click on a window's cells still selects
// it, and on a cut mark or a space does nothing; the wheel steps on
// either.
func TestClickCutStatusList(t *testing.T) {
	c, rec := mouseClient(t)
	c.w = 18
	if got := statusRow(t, c); got != "[work] 0:one* 1:z>" {
		t.Fatalf("status line %q", got)
	}
	click(c, 17, 9, left, 0) // '>'
	checkCalls(t, "'>'", rec.calls)
	c.handleInput(uv.MouseWheelEvent{X: 17, Y: 9, Button: uv.MouseWheelDown})
	checkCalls(t, "wheel on '>'", rec.calls, call{"com.superlogical.terminal.resize", `{"args":{"columns":18,"rows":9},"block_id":"b1","session_id":"sess"}`})
	if c.win != "w1" {
		t.Errorf("wheel on '>': %s shown", c.win)
	}
	setWin(c, "w0")
	rec.calls = nil
	click(c, 16, 9, left, 0) // the z of zsh
	checkCalls(t, "window 1, cut", rec.calls)
	if c.win != "w1" {
		t.Errorf("window 1, cut: %s shown", c.win)
	}
	rec.calls = nil
	setWin(c, "w1")
	if got := statusRow(t, c); got != "[work] <e- 1:zsh*Z" { // w0 the last window, from the click; w1 zoomed

		t.Fatalf("status line %q", got)
	}
	click(c, 7, 9, left, 0)  // '<'
	click(c, 10, 9, left, 0) // the space between
	checkCalls(t, "'<'", rec.calls)
	c.handleInput(uv.MouseWheelEvent{X: 7, Y: 9, Button: uv.MouseWheelUp})
	if c.win != "w0" {
		t.Errorf("wheel on '<': %s shown", c.win)
	}
	setWin(c, "w1")
	click(c, 8, 9, left, 0) // the 'e' of one, its index cut off
	if c.win != "w0" {
		t.Errorf("window 0, cut: %s shown", c.win)
	}
	setWin(c, "w1")
	c.handleInput(uv.MouseWheelEvent{X: 17, Y: 9, Button: uv.MouseWheelUp}) // the active window's flags
	if c.win != "w0" {
		t.Errorf("wheel on window 1: %s shown", c.win)
	}
	if fw := focusWindows(rec.calls); len(fw) != 0 {
		t.Errorf("focus calls %v (window changes are trex's alone)", fw)
	}
}

// A click on a message dismisses it and does nothing else; elsewhere it
// dismisses it and does its job. Motion and releases leave it.
func TestClickDismissesMessage(t *testing.T) {
	c, rec := mouseClient(t)
	c.flash("hello")
	redraw(t, c)
	c.handleInput(uv.MouseMotionEvent{X: 1, Y: 1})
	c.handleInput(uv.MouseReleaseEvent{X: 1, Y: 1, Button: left})
	if c.message == "" {
		t.Fatal("motion or a release dismissed the message")
	}
	click(c, 15, 9, left, 0) // on window 1's name, under the message
	if c.message != "" || len(rec.calls) != 0 {
		t.Errorf("click on the message: message %q, calls %v", c.message, rec.calls)
	}
	redraw(t, c)
	c.flash("again")
	click(c, 25, 3, left, 0)
	if c.message != "" || len(rec.calls) != 3 {
		t.Errorf("click on a pane: message %q, calls %v", c.message, rec.calls)
	}
	// A second press that dismisses a message swallows only itself: the
	// first button's release still reaches its pane.
	rec.calls = nil
	c.view.Windows[0].FocusedBlockID = "b2"
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: left})
	c.flash("third")
	redraw(t, c)
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 9, Button: right})
	c.handleInput(uv.MouseReleaseEvent{X: 25, Y: 9, Button: right})
	c.handleInput(uv.MouseReleaseEvent{X: 25, Y: 3, Button: left})
	checkCalls(t, "second press on a message", rec.calls,
		mouseCall(t, "b2", "mouse", mpress(4, 3, "left", leftHeld)),
		mouseCall(t, "b2", "mouse", mrelease(4, 3, "left")))
}

// In copy mode a click selects the pane and nothing else: the program
// gets nothing, the mode stays. The wheel there scrolls, and its
// select-pane sends nothing while the click's focus call is in flight.
func TestClickInCopyMode(t *testing.T) {
	c, rec := copyClient(t)
	c.opts.Mouse, c.mouseReporting = true, true
	if err := run(t, c, "copy-mode"); err != nil {
		t.Fatal(err)
	}
	redraw(t, c)
	c.view.Windows[0].FocusedBlockID = "b2"
	rec.calls = nil
	click(c, 5, 3, left, 0)
	c.handleInput(uv.MouseWheelEvent{X: 5, Y: 3, Button: uv.MouseWheelUp})
	checkCalls(t, "copy mode", rec.calls, focusCall("b0"))
	if c.paneModes["b0"] == nil {
		t.Fatal("the click left copy mode")
	}
	if oy, _ := copyModeOf(t, c, "b0").v.Position(); oy != 5 {
		t.Errorf("the wheel scrolled to %d", oy)
	}
	c.view.Windows[0].FocusedBlockID = "b0"
	rec.calls = nil
	click(c, 5, 3, left, 0)
	checkCalls(t, "copy mode, focused", rec.calls)
}

// While a prompt is open the mouse does nothing, as in tmux.
func TestPromptSwallowsMouse(t *testing.T) {
	c, rec := mouseClient(t)
	c.OpenPrompt(PromptOptions{})
	click(c, 15, 9, left, 0)
	click(c, 25, 3, left, 0)
	c.handleInput(uv.MouseWheelEvent{X: 25, Y: 2, Button: uv.MouseWheelUp})
	c.handleInput(uv.MouseWheelEvent{X: 8, Y: 9, Button: uv.MouseWheelUp})
	if c.overlay == nil || len(rec.calls) != 0 {
		t.Errorf("under a prompt: overlay %v, calls %v", c.overlay, rec.calls)
	}
}

// Only a press cancels a pending prefix: motion, releases and the wheel
// leave it pending.
func TestClickAfterPrefix(t *testing.T) {
	c, rec := mouseClient(t)
	c.handleInput(uv.KeyPressEvent(key("C-b")))
	c.handleInput(uv.MouseMotionEvent{X: 1, Y: 1})
	c.handleInput(uv.MouseReleaseEvent{X: 1, Y: 1, Button: left})
	c.handleInput(uv.MouseWheelEvent{X: 1, Y: 1, Button: uv.MouseWheelUp})
	c.handleInput(uv.MouseWheelEvent{X: 1, Y: 1, Button: uv.MouseWheelLeft})
	if c.table != "prefix" {
		t.Fatalf("motion, a release or the wheel cancelled the prefix")
	}
	rec.calls = nil
	click(c, 25, 3, left, 0)
	if c.table != "root" || len(rec.calls) != 3 || rec.calls[0] != focusCall("b2") {
		t.Errorf("table %q, calls %v", c.table, rec.calls)
	}
}

// Without Options.Mouse the mouse does nothing.
func TestMouseOff(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	c.panes["b2"] = &paneState{p: modePane(t, "b2", modeButton)}
	click(c, 25, 3, left, 0)
	c.handleInput(uv.MouseWheelEvent{X: 25, Y: 2, Button: uv.MouseWheelUp})
	checkCalls(t, "mouse off", rec.calls)
}

// The payloads, written out as the server takes them, at the cell
// eventCell gives.
func TestMousePayload(t *testing.T) {
	for _, tc := range []struct {
		me   mouseEvent
		x, y int
		want string
	}{
		{mouseEvent{Kind: keys.MouseDown, Button: left, Held: buttonBit(left)}, 4, 3,
			`{"action":"press","button":"left","buttons":{"left":true},"x":4,"y":3}`},
		{mouseEvent{Kind: keys.MouseDrag, Button: left, Held: buttonBit(left) | buttonBit(right), Mod: uv.ModShift | uv.ModAlt}, 0, 8,
			`{"action":"motion","buttons":{"left":true,"right":true},"mods":"alt","x":0,"y":8}`},
		{mouseEvent{Kind: keys.MouseDragEnd, Button: right, Held: buttonBit(left)}, 18, 3,
			`{"action":"release","button":"right","buttons":{"left":true},"x":18,"y":3}`},
		{mouseEvent{Kind: keys.MouseUp, Button: left, Mod: uv.ModShift}, 4, 3,
			`{"action":"release","button":"left","x":4,"y":3}`},
		{mouseEvent{Kind: keys.MouseMove, Mod: uv.ModShift}, 1, 1,
			`{"action":"motion","mods":"shift","x":1,"y":1}`},
		{mouseEvent{Kind: keys.WheelUp, Button: uv.MouseWheelUp, Mod: uv.ModMeta}, 1, 1,
			`{"delta_mode":"line","delta_y":-1,"mods":"alt","x":1,"y":1}`},
	} {
		p := mousePayload("sess", "b2", tc.x, tc.y, &tc.me)
		b, _ := json.Marshal(p["event"].(map[string]any)["payload"])
		if string(b) != tc.want {
			t.Errorf("%+v:\n got %s\nwant %s", tc.me, b, tc.want)
		}
		if _, ok := p["event"].(map[string]any)["payload"].(map[string]any)["pixel"]; ok {
			t.Errorf("%+v: pixel sent", tc.me)
		}
	}
	if p := mousePayload("sess", "b2", 0, 0, &mouseEvent{Kind: keys.MouseDown, Button: uv.MouseNone}); p != nil {
		t.Errorf("a press of no button: %v", p)
	}
}

// A press is judged where it lands: in X10's encoding a terminal can't
// report a column past 222, so a press there isn't sent, nor owed a
// release; in SGR's it is.
func TestWouldReportPosition(t *testing.T) {
	for _, tc := range []struct {
		setup string
		want  string // presses at columns 222 and 230 forwarded: y or n each
	}{
		{"\x1b[?1000h", "yn"},
		{"\x1b[?1000h\x1b[?1006h", "yy"},
	} {
		c, rec := testClient(t, "ctrl+b")
		c.opts.Mouse, c.mouseReporting = true, true
		addDrawer(t, c)
		c.w, c.h = 250, 10
		c.view.Windows[0].TiledZoomedBlockID = "b0"
		c.applyView()
		paneSizes["wide"] = [2]int{250, 9}
		p := modePane(t, "wide", tc.setup)
		delete(paneSizes, "wide")
		c.panes["b0"] = &paneState{p: p}
		redraw(t, c)
		rec.calls = nil
		got := ""
		for _, x := range []int{222, 230} {
			c.handleInput(uv.MouseClickEvent{X: x, Y: 2, Button: left})
			n := len(blockEvents(rec.calls))
			owed := c.mouse.sent != 0
			c.handleInput(uv.MouseReleaseEvent{X: x, Y: 2, Button: left})
			rec.calls = nil
			switch {
			case n == 1 && owed:
				got += "y"
			case n == 0 && !owed:
				got += "n"
			default:
				got += "?"
			}
		}
		if got != tc.want {
			t.Errorf("%q: %s, want %s", tc.setup, got, tc.want)
		}
	}
}

// A hidden owner's events are placed where it was last shown, even if
// it was last sent an event somewhere else.
func TestHiddenOwnerPlacedWhereLastShown(t *testing.T) {
	c, rec := mouseClient(t)
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: right})
	c.view.Windows[0].TiledZoomedBlockID = "b2" // now at x=0, nothing sent
	c.applyView()
	setWin(c, "w1")
	c.applyView()
	redraw(t, c)
	c.handleInput(uv.MouseReleaseEvent{X: 12, Y: 3, Button: right})
	evs := blockEvents(rec.calls)
	if len(evs) != 2 || evs[1] != mouseCall(t, "b2", "mouse", mrelease(12, 3, "right")) {
		t.Errorf("sent %v", evs)
	}
}

// A stale pane's press is judged after the queued output is applied: the
// output is applied even when the pane is stale.
func TestQueuedOutputBeforeFreshness(t *testing.T) {
	c, _ := mouseClient(t)
	c.mouseReconnected(true)
	c.chunkCh <- chunk{block: "b0", data: []byte("x")}
	c.handleInput(uv.MouseClickEvent{X: 5, Y: 3, Button: left})
	if len(c.chunkCh) != 0 || c.mouse.sent == 0 {
		t.Errorf("queued %d, sent %b: the press wasn't judged after the queued output", len(c.chunkCh), c.mouse.sent)
	}
}

// A click on a pane another client owns takes it, as a typed key does:
// the take first, then the click. Motion and releases never take.
func TestClickTakesPanes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		c.opts.Mouse, c.mouseReporting = true, true
		addDrawer(t, c)
		startLoop(t, c)
		synctest.Wait()
		f.mustStream(t, "b0", 0).data <- modeSnapshot(t, modeNormal)
		synctest.Wait()
		othersTake(f, "b0", 50, 20)
		othersTake(f, "b2", 50, 20)
		settle(time.Second)
		l.sent()
		mouse := func(ev uv.Event) {
			c.inputCh <- ev
			synctest.Wait()
		}
		mouse(uv.MouseMotionEvent{X: 5, Y: 3})
		mouse(uv.MouseReleaseEvent{X: 5, Y: 3, Button: left})
		if owns, _ := countOwn(l.sent()); owns != 0 {
			t.Errorf("motion or a release took %d times", owns)
		}
		mouse(uv.MouseClickEvent{X: 5, Y: 3, Button: left})
		calls := l.sent()
		if len(calls) != 2 || calls[0] != take("b0", "b2") || calls[1].Method != "block.event" {
			t.Errorf("a click on the focused pane sent %v; want a take of b0 and b2, then the click", calls)
		}
		mouse(uv.MouseMotionEvent{X: 6, Y: 3, Button: left})
		mouse(uv.MouseReleaseEvent{X: 6, Y: 3, Button: left})
		if owns, _ := countOwn(l.sent()); owns != 0 {
			t.Errorf("the drag took %d times", owns)
		}
	})
}

// Random gestures, with the view changing (another window shown, a pane
// zoomed, a pane closed), focus out, releases lost, several buttons,
// programs and copy mode turning the mouse on and off (mode 9, and mode
// sequences that leave reporting off with a mode's bit still set),
// output on a pane, a hidden owner resized, and the connection dropping
// and coming back, resumed or not. For every pane, the presses and
// releases forwarded to it pair up exactly, button by button; nothing
// but an owed release is forwarded to a pane whose terminal wouldn't
// report it, nor to a pane in a mode, nor while the connection is down,
// nor to a pane stale after a resumed reconnect; buttons names only
// buttons whose press that pane got; coordinates are inside its
// terminal; and the state is empty whenever no button is physically
// held and no release was lost since.
//
// Drags start drag handlers, in copy mode (a real one, entered by key or
// by the wheel) and entering it (a drag over a pane with no mouse
// mode), with modes closing, windows switching, the connection dropping,
// auto-scroll steps and the client quitting during the drag: a handler
// exists only while a button is held, only for an open copy mode of its
// pane, and a copy mode is dragging, or has its auto-scroll running,
// only while it is the handler.
func TestRandomGestures(t *testing.T) {
	fire := manualDragTimers(t)
	r := rand.New(rand.NewPCG(11, 12))
	setups := []string{modeNone, modeX10, modeNormal, modeButton, modeAny,
		"\x1b[?1000h\x1b[?1002h\x1b[?1002l", "\x1b[?1002h\x1b[?1003h\x1b[?1003l", "\x1b[?1000h\x1b[?1006h\x1b[?9l"}
	buttons := []uv.MouseButton{left, uv.MouseMiddle, right}
	names := map[uv.MouseButton]string{left: "left", uv.MouseMiddle: "middle", right: "right"}
	counts := map[string]int{}
	for iter := range 700 {
		c, rec := mouseClient(t)
		for _, blk := range []string{"b0", "b1", "b2"} {
			if r.IntN(2) == 0 {
				c.panes[blk] = &paneState{p: modePane(t, blk, modeNone)} // a drag enters copy mode
			}
		}
		var held, lost uint16       // physically held; held per trex, released without a report
		pressed := map[string]int{} // block/button: presses minus releases forwarded
		gone := map[string]bool{}
		online, quit := true, false
		var log []string
		check := func(step string) {
			t.Helper()
			for _, cl := range rec.calls {
				if cl.Method != "block.event" {
					continue
				}
				var p struct {
					BlockID string `json:"block_id"`
					Event   struct {
						Type    string
						Payload struct {
							Action, Button string
							Buttons        map[string]bool
							X, Y           int
						}
					}
				}
				if err := json.Unmarshal([]byte(cl.Payload), &p); err != nil {
					t.Fatal(err)
				}
				b, pl := p.BlockID, p.Event.Payload
				act := pl.Action
				if p.Event.Type == "wheel" {
					act = "wheel"
				}
				counts[act]++
				fail := func(what string) {
					t.Helper()
					t.Fatalf("iter %d %s: %s %s to %s: %s; log %v", iter, step, act, pl.Button, b, what, log)
				}
				if !online {
					fail("while down")
				}
				if c.windowOf(b) != nil {
					if _, shown := c.paneRect(b); !shown {
						counts["to a pane not shown"]++
					}
				}
				if pm := c.pane(b); pm != nil && (pl.X < 0 || pl.Y < 0 || pl.X >= pm.Cols || pl.Y >= pm.Rows) {
					fail(fmt.Sprintf("at %d,%d outside its %dx%d terminal", pl.X, pl.Y, pm.Cols, pm.Rows))
				}
				for name := range pl.Buttons {
					if pressed[b+"/"+name] <= 0 && !(act == "press" && name == pl.Button) {
						fail("buttons names " + name + ", whose press it didn't get")
					}
				}
				var want bool
				switch act {
				case "press":
					btn := map[string]uv.MouseButton{"left": left, "middle": uv.MouseMiddle, "right": right}[pl.Button]
					want = c.wouldReport(b, &mouseEvent{Kind: keys.MouseDown, Button: btn})
					pressed[b+"/"+pl.Button]++
				case "release":
					k := b + "/" + pl.Button
					if pressed[k]--; pressed[k] < 0 {
						fail("no press")
					}
					want = true // owed
				case "wheel":
					want = c.wouldReport(b, &mouseEvent{Kind: keys.WheelUp, Button: uv.MouseWheelUp})
				case "motion":
					want = c.wouldReport(b, &mouseEvent{Kind: keys.MouseDrag, Button: left})
				}
				if !want {
					fail("its terminal wouldn't report it")
				}
				if c.paneModes[b] != nil && act != "release" {
					fail("in a mode")
				}
				if act != "release" && !c.mouseFresh(b) {
					fail("stale")
				}
			}
			rec.calls = nil
			if held == 0 && lost == 0 && (c.mouse.held != 0 || c.mouse.owner != "" || c.mouse.sent != 0 || c.mouse.drag != nil) {
				t.Fatalf("iter %d %s: nothing held, state %+v; log %v", iter, step, c.mouse, log)
			}
			if d := c.mouse.drag; d != nil && !d.inert {
				if bd, ok := d.owner.(*borderDrag); ok {
					if c.mouse.held == 0 || c.mouse.owner != "" || !c.borderDragLive(bd) {
						t.Fatalf("iter %d %s: border drag without a held button, with an owner, or ended; log %v", iter, step, log)
					}
				} else if m, ok := c.paneModes[d.block].(*copyMode); c.mouse.held == 0 || !ok || m != d.owner || m.closed || !m.v.Dragging {
					t.Fatalf("iter %d %s: handler for %s without a held button or an open, dragging copy mode; log %v", iter, step, d.block, log)
				}
			}
			for b, pm := range c.paneModes {
				m, ok := pm.(*copyMode)
				if !ok {
					continue
				}
				isHandler := c.mouse.drag != nil && c.mouse.drag.owner == m
				if m.v.Dragging && !isHandler || m.dragTimer != nil && !m.dragTimer.stopped && !isHandler {
					t.Fatalf("iter %d %s: %s dragging %v, timer %v, not the handler; log %v", iter, step, b, m.v.Dragging, m.dragTimer, log)
				}
			}
		}
		for range 50 {
			x, y := r.IntN(42)-1, r.IntN(11)
			b := buttons[r.IntN(len(buttons))]
			bit := buttonBit(b)
			var step string
			k := r.IntN(21)
			if c.mouse.drag != nil && r.IntN(3) == 0 {
				// During a drag, what may end it early: the mode closing,
				// the connection dropping, an auto-scroll step, quitting,
				// the view changing.
				k = []int{12, 15, 17, 18, 98, 99}[r.IntN(6)]
			}
			switch {
			case k < 4:
				if held&bit != 0 {
					continue // can't press a held button
				}
				if r.IntN(6) == 0 && y < 9 {
					x = 20 // the border, so that border drags start
				}
				step = fmt.Sprintf("press %s at %d,%d", names[b], x, y)
				held |= bit
				lost &^= bit
				c.handleInput(uv.MouseClickEvent{X: x, Y: y, Button: b})
			case k < 7:
				if held&bit == 0 {
					continue
				}
				held &^= bit
				if r.IntN(6) == 0 {
					step = "lost release " + names[b]
					lost |= bit
					break
				}
				step = fmt.Sprintf("release %s at %d,%d", names[b], x, y)
				c.handleInput(uv.MouseReleaseEvent{X: x, Y: y, Button: b})
			case k < 9 || k == 19 || k == 20:
				if held == 0 {
					continue
				}
				for _, hb := range buttons {
					if held&buttonBit(hb) != 0 {
						b = hb
						break
					}
				}
				step = fmt.Sprintf("drag %s to %d,%d", names[b], x, y)
				had := c.mouse.drag != nil
				inMode := c.paneModes[c.mouse.owner] != nil
				c.handleInput(uv.MouseMotionEvent{X: x, Y: y, Button: b})
				if !had && c.mouse.drag != nil {
					if _, ok := c.mouse.drag.owner.(*borderDrag); ok {
						counts["border drag"]++
					} else if inMode {
						counts["handler in copy mode"]++
					} else {
						counts["handler entering copy mode"]++
					}
				}
			case k == 9:
				step = fmt.Sprintf("wheel at %d,%d", x, y)
				c.handleInput(uv.MouseWheelEvent{X: x, Y: y, Button: uv.MouseWheelUp + uv.MouseButton(r.IntN(4))})
			case k == 10:
				step = "focus out" // trex forgets what is held: later releases of it are ignored
				lost = 0
				c.handleInput(uv.BlurEvent{})
			case k == 11:
				blk := []string{"b0", "b1", "b2"}[r.IntN(3)]
				st := setups[r.IntN(len(setups))]
				step = fmt.Sprintf("%s's program sets %q", blk, st)
				c.panes[blk] = &paneState{p: modePane(t, blk, st)}
			case k == 12:
				blk := []string{"b0", "b2"}[r.IntN(2)]
				switch {
				case c.paneModes[blk] != nil:
					step = blk + " leaves copy mode"
					if c.mouse.drag != nil && c.mouse.drag.block == blk {
						counts["mode closed while dragging"]++
					}
					c.exitPaneMode(blk)
				case r.IntN(2) == 0 && c.pane(blk) != nil:
					step = blk + " enters copy mode"
					l, _ := commands.Parse("copy-mode")
					c.runList(c.newCtx(SrcKey, withPane(blk)), l)
				default:
					step = blk + " enters a fake mode"
					c.paneModes[blk] = &fakePaneMode{table: "copy-mode-vi"}
				}
			case k == 13:
				blk := []string{"b0", "b1", "b2"}[r.IntN(3)]
				if c.panes[blk] == nil || c.panes[blk].p == nil {
					continue
				}
				cols, rows := 1+r.IntN(30), 1+r.IntN(12)
				step = fmt.Sprintf("%s resized to %dx%d", blk, cols, rows)
				c.panes[blk].p.Feed(fmt.Appendf(nil, resizeMsg, cols, rows))
			case k == 14:
				blk := []string{"b0", "b1", "b2"}[r.IntN(3)]
				step = "output on " + blk
				c.handleChunk(chunk{block: blk, data: []byte("x")})
			case k == 17 && r.IntN(2) == 0:
				step = fmt.Sprintf("%d auto-scroll steps", fire())
			case k == 18 && r.IntN(2) == 0:
				step = "quit"
				if c.mouse.drag != nil {
					counts["quit while dragging"]++
				}
				quit = true
			case k == 15:
				if !online {
					continue
				}
				if c.mouse.drag != nil {
					counts["connection lost while dragging"]++
				}
				step = "connection lost"
				online = false
				lost = 0
				c.mouse.clear() // as connLost does
				c.setLink(nil, "")
			case k == 16:
				if online {
					continue
				}
				resumed := r.IntN(2) == 0
				step = fmt.Sprintf("reconnected, resumed %v", resumed)
				online = true
				c.setLink(rec, "me")
				c.mouseReconnected(resumed)
			default:
				w0 := &c.view.Windows[0]
				v := r.IntN(4)
				if k == 98 {
					v = 0 // switch window, during a drag
				}
				switch {
				case v == 0:
					step = "switch window"
					if c.mouse.drag != nil {
						counts["window switched while dragging"]++
					}
					if c.win == "w0" {
						setWin(c, "w1")
					} else {
						setWin(c, "w0")
					}
				case v == 1 && !gone["b2"]:
					step = "zoom"
					if w0.TiledZoomedBlockID == "" {
						w0.TiledZoomedBlockID = "b0"
					} else {
						w0.TiledZoomedBlockID = ""
					}
				case v == 2 && !gone["b2"] && w0.TiledZoomedBlockID == "":
					step = "close b2"
					gone["b2"] = true
					c.exitPaneMode("b2")
					w0.Layers[0].Layout = &rex.Node{BlockID: "b0"}
					w0.Layers[0].Blocks = w0.Layers[0].Blocks[:1]
					if w0.FocusedBlockID == "b2" {
						w0.FocusedBlockID = "b0"
					}
				default:
					step = "focus b0"
					w0.FocusedBlockID = "b0"
				}
				c.applyView()
			}
			log = append(log, step)
			if quit {
				break
			}
			redraw(t, c)
			check(step)
			if !online {
				// What was forwarded before the drop is owed nothing now.
				for k := range pressed {
					pressed[k] = 0
				}
			}
		}
		// Let go of everything, and end the client: every press forwarded
		// has had its release. A client that quit mid-gesture ends with
		// the buttons held.
		for _, b := range buttons {
			if held&buttonBit(b) != 0 && !quit {
				c.handleInput(uv.MouseReleaseEvent{X: 5, Y: 5, Button: b})
			}
		}
		held, lost = 0, 0
		if !online {
			c.setLink(rec, "me")
			c.mouseReconnected(false)
			online = true
		}
		c.cleanup()
		rec.requests = nil
		c.leave() // which sends what cleanup kept, as Calls
		rec.calls = append(rec.calls, rec.requests...)
		online = true
		check("the end")
		for k, n := range pressed {
			if n != 0 && !gone[strings.Split(k, "/")[0]] {
				t.Fatalf("iter %d: %s has %d presses without a release; log %v", iter, k, n, log)
			}
		}
	}
	t.Logf("forwarded: %v", counts)
	for _, k := range []string{"press", "release", "motion", "wheel", "to a pane not shown",
		"handler in copy mode", "handler entering copy mode", "border drag"} {
		if counts[k] < 20 {
			t.Errorf("only %d %s events in all: the test isn't reaching them", counts[k], k)
		}
	}
	for _, k := range []string{"mode closed while dragging", "window switched while dragging",
		"connection lost while dragging", "quit while dragging"} {
		if counts[k] < 10 {
			t.Errorf("only %d %s events in all: the test isn't reaching them", counts[k], k)
		}
	}
}

// A press read after output that turned the program's reporting off,
// both queued, is judged by that output: nothing is sent.
func TestPressJudgedAfterQueuedOutput(t *testing.T) {
	c, rec := mouseClient(t)
	c.chunkCh <- chunk{block: "b0", data: []byte("\x1b[?1002l")}
	click(c, 5, 3, left, 0)
	checkCalls(t, "press after the output that turned reporting off", rec.calls)
	if len(c.chunkCh) != 0 {
		t.Errorf("%d chunks still queued", len(c.chunkCh))
	}
	// And the other way: output that turned it on.
	c.chunkCh <- chunk{block: "b0", data: []byte("\x1b[?1000h")}
	click(c, 5, 3, left, 0)
	if evs := blockEvents(rec.calls); len(evs) != 2 {
		t.Errorf("press after the output that turned reporting on: %v", rec.calls)
	}
}

// Across a dropped connection: nothing is sent while down, nothing is
// owed after; after a resumed reconnect a pane gets nothing until its
// stream has spoken or mouseSettle has passed; after a new client's
// reconnect, nothing until its new snapshot.
func TestMouseAcrossReconnect(t *testing.T) {
	for _, resumed := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t)
			if !resumed {
				f.setPlan(dialStep{}, dialStep{forget: true})
			}
			c.opts.Mouse, c.mouseReporting = true, true
			addDrawer(t, c)
			startLoop(t, c)
			synctest.Wait()
			f.mustStream(t, "b0", 0).data <- modeSnapshot(t, modeNormal)
			settle(time.Second)
			l.sent()
			mouse := func(ev uv.Event) {
				c.inputCh <- ev
				synctest.Wait()
			}
			mouse(uv.MouseClickEvent{X: 5, Y: 3, Button: left})
			if evs := blockEvents(l.sent()); len(evs) != 1 {
				t.Fatalf("resumed %v: before the drop, sent %v", resumed, evs)
			}
			l.drop()
			synctest.Wait()
			onLoop(t, c, func() {
				if c.mouse.held != 0 || c.mouse.sent != 0 || c.mouse.owner != "" {
					t.Errorf("resumed %v: after the drop, state %+v", resumed, c.mouse)
				}
			})
			mouse(uv.MouseReleaseEvent{X: 5, Y: 3, Button: left})
			mouse(uv.MouseClickEvent{X: 6, Y: 3, Button: left})
			mouse(uv.MouseReleaseEvent{X: 6, Y: 3, Button: left})
			settle(500 * time.Millisecond)
			nl := f.newest()
			if nl == l {
				t.Fatalf("resumed %v: not reconnected", resumed)
			}
			if evs := blockEvents(append(l.sent(), nl.sent()...)); len(evs) != 0 {
				t.Errorf("resumed %v: across the drop, sent %v", resumed, evs)
			}
			click := func() {
				mouse(uv.MouseClickEvent{X: 5, Y: 3, Button: left})
				mouse(uv.MouseReleaseEvent{X: 5, Y: 3, Button: left})
			}
			click()
			if evs := blockEvents(nl.sent()); len(evs) != 0 {
				t.Errorf("resumed %v: right after the reconnect, sent %v", resumed, evs)
			}
			if resumed {
				f.mustStream(t, "b0", 0).data <- []byte("x") // the stream speaks
			} else {
				f.stream("b0", -1).data <- modeSnapshot(t, modeNormal)
			}
			synctest.Wait()
			click()
			if evs := blockEvents(nl.sent()); len(evs) != 2 {
				t.Errorf("resumed %v: once the mirror is fresh, sent %v", resumed, evs)
			}
		})
	}
	// A quiet pane is fresh again after mouseSettle.
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		c.opts.Mouse, c.mouseReporting = true, true
		addDrawer(t, c)
		startLoop(t, c)
		synctest.Wait()
		f.mustStream(t, "b0", 0).data <- modeSnapshot(t, modeNormal)
		settle(time.Second)
		l.drop()
		settle(500 * time.Millisecond)
		nl := f.newest()
		nl.sent()
		settle(mouseSettle)
		c.inputCh <- uv.MouseClickEvent{X: 5, Y: 3, Button: left}
		synctest.Wait()
		if evs := blockEvents(nl.sent()); len(evs) != 1 {
			t.Errorf("after mouseSettle, sent %v", evs)
		}
	})
}

// Ending trex with a button held sends the release first, while the
// connection can carry it.
func TestExitReleasesGesture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		c.opts.Mouse, c.mouseReporting = true, true
		addDrawer(t, c)
		stop, _ := startLoop(t, c)
		synctest.Wait()
		f.mustStream(t, "b0", 0).data <- modeSnapshot(t, modeButton)
		settle(time.Second)
		l.sent()
		c.inputCh <- uv.MouseClickEvent{X: 5, Y: 3, Button: left}
		synctest.Wait()
		stop()
		l.mu.Lock()
		reqs := append([]call(nil), l.requests...)
		l.mu.Unlock()
		var acts []string
		for _, cl := range blockEvents(append(l.sent(), reqs...)) {
			acts = append(acts, eventAction(t, cl))
		}
		if strings.Join(acts, " ") != "press release" {
			t.Errorf("sent %v", acts)
		}
	})
}

// The releases a gesture owes at the end aren't written by cleanup,
// which runs before the terminal is restored (a write to a server that
// stopped reading would block it), but by leave, within its bound.
func TestExitReleasesInLeave(t *testing.T) {
	c, rec := mouseClient(t)
	c.handleInput(uv.MouseClickEvent{X: 5, Y: 3, Button: left})
	rec.calls = nil
	c.cleanup()
	if evs := blockEvents(rec.calls); len(evs) != 0 {
		t.Errorf("cleanup sent %v", evs)
	}
	c.leave()
	if evs := blockEvents(rec.requests); len(evs) != 1 || eventAction(t, evs[0]) != "release" {
		t.Errorf("leave sent %v", rec.requests)
	}
}

// A server that doesn't answer can't hold leave past its bound with an
// owed release.
func TestExitReleaseBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := mouseClient(t)
		c.handleInput(uv.MouseClickEvent{X: 5, Y: 3, Button: left})
		rec.hang = map[string]bool{"block.event": true}
		c.cleanup()
		start := time.Now()
		c.leave()
		if d := time.Since(start); d > leaveTimeout {
			t.Errorf("leave took %v, past its bound %v", d, leaveTimeout)
		}
		synctest.Wait()
	})
}

// The wheel never stalls on a cut window list: with 30 windows at 40
// columns the list re-centres on each notch, so a space or a cut mark
// may come under the pointer, and the wheel still steps there. At each
// column of the list, 60 notches down then 60 up each step one window,
// wrapping, as the server would.
func TestWheelThroughCutList(t *testing.T) {
	c, rec := mouseClient(t)
	labels := []string{"sh", "vim", "logs", "htop", "a"}
	var ws []rex.Window
	for i := range 30 {
		ws = append(ws, rex.Window{WindowID: "w" + strconv.Itoa(i), Label: labels[i%len(labels)]})
	}
	c.view.Windows = ws
	c.w = 40
	for x := 7; x < 40; x++ {
		active := 0
		for n := range 120 {
			setWin(c, "w"+strconv.Itoa(active))
			row := statusRow(t, c)
			rec.calls = nil
			b, step := uv.MouseWheelDown, 1
			if n >= 60 {
				b, step = uv.MouseWheelUp, -1
			}
			c.handleInput(uv.MouseWheelEvent{X: x, Y: 9, Button: b})
			active = (active + step + 30) % 30
			if want := "w" + strconv.Itoa(active); c.win != want || len(rec.calls) != 0 {
				t.Fatalf("column %d, notch %d, row %q: %s shown, calls %v, want %s", x, n, row, c.win, rec.calls, want)
			}
		}
		if active != 0 {
			t.Fatalf("column %d: back at window %d", x, active)
		}
	}
}

// Pressing the prefix, or losing the server, doesn't move a cut window
// list: the window under the pointer stays there, unless the indicator
// would cover the active window.
func TestIndicatorKeepsCutList(t *testing.T) {
	c, _ := mouseClient(t)
	var ws []rex.Window
	for i := range 30 {
		ws = append(ws, rex.Window{WindowID: "w" + strconv.Itoa(i), Label: "w"})
	}
	c.view.Windows, c.win, c.w = ws, "w15", 40
	for _, tc := range []struct {
		name  string
		set   func()
		want  string
		moved bool
	}{
		{"root", func() {}, "[work] < 13:w  14:w  15:w* 16:w  17:w  >", false},
		{"prefix", func() { c.table = "prefix" }, "[work] < 13:w  14:w  15:w* 16:w  1> C-b ", false},
		{"reconnecting", func() { c.table, c.rc.down = "root", true }, "[work] <3:w  14:w  15:w*> reconnecting… ", true},
	} {
		tc.set()
		if got := statusRow(t, c); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
		if h := c.hit(25, 9); (h.Window != 15) != tc.moved {
			t.Errorf("%s: column 25 is on %+v", tc.name, h)
		}
	}
}
