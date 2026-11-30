package client

import (
	"encoding/json"
	"fmt"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"strings"
	"testing"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/rex"
)

// The captured view's layers and window (see float_test.go). Its area at
// 40x14 is 40x13: A's box is 20x7 at 4,1; B's 24x8 at 12,4.
const (
	layA  = "layer:01a22445-31aa-76d2-b891-8ccec6f0a9c5"
	layB  = "layer:01a22445-31fc-707d-8c8e-c9006faab1dc"
	winFl = "window:01a22445-182d-75dc-866c-3b21c17ab5d9"
)

// jcall is the call method with payload, as the fake records it.
func jcall(t *testing.T, method string, payload map[string]any) call {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return call{method, string(b)}
}

// boundsOf is r's bounds in the 40x13 area, as trex sends them.
func boundsOf(r layout.Rect) []float64 {
	b := layout.Fractions(r, layout.Rect{W: 40, H: 13})
	return b[:]
}

var shellBlock = map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell"}}

// floatCmd runs line in a fresh float client and checks the calls and
// the error.
func floatCmd(t *testing.T, edit func(v *rex.View), line string, wantErr string, want ...call) *Client {
	t.Helper()
	c, rec := floatClient(t, 40, 14, edit, "")
	err := runCmd(c, SrcPrompt, line)
	pump(c)
	if got := ""; err != nil {
		got = err.Error()
		if got != wantErr {
			t.Errorf("%s: error %q, want %q", line, got, wantErr)
		}
	} else if wantErr != "" {
		t.Errorf("%s: no error, want %q", line, wantErr)
	}
	checkCalls(t, line, rec.calls, want...)
	return c
}

// new-pane: tmux 3.8's default size (a pane half the window wide and a
// quarter high, in its box), cascaded by the floating layers there are;
// -x -y -X -Y in cells or percent of the window, the box's; -d leaves
// the focus; -T labels it. A box that doesn't fit is refused, and so is
// a command.
func TestNewPane(t *testing.T) {
	floatCmd(t, nil, "new-pane", "", jcall(t, "session.new_layer", map[string]any{
		"session_id": "sess", "window_id": winFl, "bounds": boundsOf(layout.Rect{X: 11, Y: 5, W: 22, H: 5}),
		"layout": shellBlock, "focus": true}))
	floatCmd(t, nil, "new-pane -d -T hi -x 20 -y 6 -X 5 -Y 2", "", jcall(t, "session.new_layer", map[string]any{
		"session_id": "sess", "window_id": winFl, "bounds": boundsOf(layout.Rect{X: 5, Y: 2, W: 20, H: 6}),
		"layout": map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "label": "hi"}}, "focus": false}))
	floatCmd(t, nil, "new-pane -x 50% -y 100% -X 50% -Y 0", "", jcall(t, "session.new_layer", map[string]any{
		"session_id": "sess", "window_id": winFl, "bounds": boundsOf(layout.Rect{X: 20, Y: 0, W: 20, H: 13}),
		"layout": shellBlock, "focus": true}))
	floatCmd(t, nil, "new-pane -x 30 -X 20", "new-pane: a 30x5 floating pane at 20,1 doesn't fit in the window (40x13)")
	floatCmd(t, nil, "new-pane -x 2", "new-pane: a floating pane is at least 3x3 with its border, not 2x5")
	floatCmd(t, nil, "new-pane -x 5x", "new-pane: -x invalid size: 5x")
	floatCmd(t, nil, "new-pane top", "new-pane: trex runs no command given to it")
}

// break-pane -W floats a tiled pane and focuses it; plain break-pane
// isn't supported.
func TestBreakPane(t *testing.T) {
	floatCmd(t, nil, "break-pane -W -s .0", "",
		jcall(t, "session.float_block", map[string]any{"session_id": "sess", "block_id": blkL, "bounds": boundsOf(layout.Rect{X: 11, Y: 5, W: 22, H: 5})}),
		focusCall(blkL))
	floatCmd(t, nil, "break-pane -d -W -s .0 -x 10 -y 4 -X 0 -Y 0", "",
		jcall(t, "session.float_block", map[string]any{"session_id": "sess", "block_id": blkL, "bounds": boundsOf(layout.Rect{W: 10, H: 4})}))
	floatCmd(t, nil, "break-pane", "not supported in trex: break-pane")
	floatCmd(t, nil, "break-pane -W", "break-pane: pane is already floating")
}

// join-pane tiles a floating pane: beside -t's pane, or the window's
// last tiled pane, below it by default; a tiled source isn't supported.
func TestJoinPane(t *testing.T) {
	floatCmd(t, nil, "join-pane", "", jcall(t, "session.move_block", map[string]any{
		"session_id": "sess", "block_id": blkA, "anchor_block_id": blkL, "direction": "vertical", "side": "after"}))
	floatCmd(t, nil, "join-pane -hb -t .1", "", jcall(t, "session.move_block", map[string]any{
		"session_id": "sess", "block_id": blkA, "anchor_block_id": blkR, "direction": "horizontal", "side": "before"}))
	// A tiled source to the focused floating pane: the other team's
	// join-pane refuses it; a floating source to a floating pane too.
	floatCmd(t, nil, "join-pane -s .0", "join-pane: floating panes are not supported yet")
	floatCmd(t, nil, "join-pane -t .3", "join-pane: a floating pane joins a tiled one, not another floating pane")
	// -p is the split's share, as for tiled panes.
	floatCmd(t, nil, "join-pane -p 30", "", jcall(t, "session.move_block", map[string]any{
		"session_id": "sess", "block_id": blkA, "anchor_block_id": blkL, "direction": "vertical", "side": "after", "ratio": 0.7}))
	// The last tiled pane focused is the anchor.
	c, rec := floatClient(t, 40, 14, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkR }, "")
	c.view.Windows[0].FocusedBlockID = blkA
	c.view.Revision++
	c.trackFocus()
	c.applyView()
	rec.calls = nil
	if err := runCmd(c, SrcPrompt, "join-pane"); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "join-pane after R", rec.calls, jcall(t, "session.move_block", map[string]any{
		"session_id": "sess", "block_id": blkA, "anchor_block_id": blkR, "direction": "vertical", "side": "after"}))
}

// move-pane moves a floating pane's box (to -X -Y, by -U -D -L -R, which
// stop at the window's edge, to a -P place) and restacks it (-P front,
// back..., -z).
func TestMovePane(t *testing.T) {
	resize := func(r layout.Rect, layer string) call {
		return jcall(t, "session.resize_layer", map[string]any{"session_id": "sess", "layer_id": layer, "bounds": boundsOf(r)})
	}
	floatCmd(t, nil, "move-pane -X 2 -Y 3", "", resize(layout.Rect{X: 2, Y: 3, W: 20, H: 7}, layA))
	floatCmd(t, nil, "move-pane -U 5", "", resize(layout.Rect{X: 4, Y: 0, W: 20, H: 7}, layA))
	floatCmd(t, nil, "move-pane -R -D", "", resize(layout.Rect{X: 5, Y: 2, W: 20, H: 7}, layA))
	floatCmd(t, nil, "move-pane -L -2", "", resize(layout.Rect{X: 6, Y: 1, W: 20, H: 7}, layA))
	floatCmd(t, nil, "move-pane -P bottom-right", "", resize(layout.Rect{X: 20, Y: 6, W: 20, H: 7}, layA))
	floatCmd(t, nil, "move-pane -P centre", "", resize(layout.Rect{X: 10, Y: 3, W: 20, H: 7}, layA))
	floatCmd(t, nil, "move-pane -P top-left-centre", "", resize(layout.Rect{X: 0, Y: 0, W: 20, H: 7}, layA))
	floatCmd(t, nil, "move-pane -X 30", "move-pane: a 20x7 floating pane at 30,1 doesn't fit in the window (40x13)")
	floatCmd(t, nil, "move-pane -P front", "", jcall(t, "session.raise_layer", map[string]any{"session_id": "sess", "layer_id": layA}))
	floatCmd(t, nil, "move-pane -P back", "")
	floatCmd(t, nil, "move-pane -t .3 -P back", "", jcall(t, "session.lower_layer", map[string]any{"session_id": "sess", "layer_id": layB}))
	floatCmd(t, nil, "move-pane -t .3 -z 1", "", jcall(t, "session.lower_layer", map[string]any{"session_id": "sess", "layer_id": layB}))
	floatCmd(t, nil, "move-pane -z 0", "", jcall(t, "session.raise_layer", map[string]any{"session_id": "sess", "layer_id": layA}))
	floatCmd(t, nil, "move-pane -P backward-loop", "", jcall(t, "session.raise_layer", map[string]any{"session_id": "sess", "layer_id": layA}))
	floatCmd(t, nil, "move-pane -t .0 -X 1", "pane is not floating")
	floatCmd(t, nil, "move-pane", "move-pane without -X, -Y, -U, -D, -L, -R, -P or -z: not supported in trex")
	floatCmd(t, nil, "move-pane -P middle", "invalid position: middle")
	floatCmd(t, nil, "move-pane -z front", "z-index invalid")
	// Between three: forward puts it just above the one in front of it.
	three := func(v *rex.View) {
		w := &v.Windows[0]
		c := w.Layers[1]
		c.LayerID, c.Blocks, c.Layout = "layer:c", []rex.Block{{BlockID: "block:c"}}, &rex.Node{BlockID: "block:c"}
		w.Layers = append(w.Layers, c) // order: A, B, C (front)
	}
	floatCmd(t, three, "move-pane -P forward", "", jcall(t, "session.raise_layer", map[string]any{"session_id": "sess", "layer_id": layA, "relative_layer_id": layB}))
	floatCmd(t, three, "move-pane -z 1", "", jcall(t, "session.raise_layer", map[string]any{"session_id": "sess", "layer_id": layA, "relative_layer_id": layB}))
}

// resize-pane on a floating pane sizes its box: -x -y keep the top-left
// corner where they can; -U -D -L -R move that edge out (or in, if
// negative). On a tiled pane they aren't supported yet.
func TestResizeFloat(t *testing.T) {
	resize := func(r layout.Rect) call {
		return jcall(t, "session.resize_layer", map[string]any{"session_id": "sess", "layer_id": layA, "bounds": boundsOf(r)})
	}
	floatCmd(t, nil, "resize-pane -x 30", "", resize(layout.Rect{X: 4, Y: 1, W: 30, H: 7}))
	floatCmd(t, nil, "resize-pane -x 100% -y 100%", "", resize(layout.Rect{W: 40, H: 13}))
	floatCmd(t, nil, "resize-pane -U -D 2", "", resize(layout.Rect{X: 4, Y: 0, W: 20, H: 10}))
	floatCmd(t, nil, "resize-pane -L -R", "", resize(layout.Rect{X: 3, Y: 1, W: 22, H: 7}))
	floatCmd(t, nil, "resize-pane -x 41", "resize-pane: a 41x7 floating pane doesn't fit in the window (40x13)")
	floatCmd(t, nil, "resize-pane -U x", "resize-pane: adjustment invalid")
}

// minimize-pane minimizes a floating pane's layer, or brings a minimized
// one back, raised and focused; a tiled pane has none.
func TestMinimizePane(t *testing.T) {
	floatCmd(t, nil, "minimize-pane", "", jcall(t, "session.set_layer_state", map[string]any{"session_id": "sess", "layer_id": layA, "state": "minimized"}))
	floatCmd(t, func(v *rex.View) { viewLayerOf(v, blkA).State = "minimized" }, "minimize-pane -t .2", "",
		jcall(t, "session.set_layer_state", map[string]any{"session_id": "sess", "layer_id": layA, "state": "normal", "focus": true}))
	floatCmd(t, nil, "minimize-pane -t .0", "pane is not floating")
}

// prefix g switches to the move table, where 1 moves the focused float
// to the top-left corner and M-1 also makes it a quarter of the window.
func TestMoveTable(t *testing.T) {
	c, rec := floatClient(t, 40, 14, nil, "")
	press(c, "ctrl+b", "g")
	if c.table != "move" {
		t.Fatalf("table %q after prefix g", c.table)
	}
	press(c, "1")
	pump(c)
	checkCalls(t, "prefix g 1", rec.calls, jcall(t, "session.resize_layer", map[string]any{"session_id": "sess", "layer_id": layA, "bounds": boundsOf(layout.Rect{W: 20, H: 7})}))
	if c.table != "root" {
		t.Errorf("table %q after the move", c.table)
	}
	if err := runCmd(c, SrcPrompt, "switch-client -T nosuch"); err == nil || err.Error() != "table nosuch doesn't exist" {
		t.Errorf("switch-client -T nosuch: %v", err)
	}
	if err := runCmd(c, SrcPrompt, "switch-client -E"); err == nil || !onlyTrex(err) {
		t.Errorf("switch-client -E: %v", err)
	}
}

// Help lists prefix * and the move table, with tmux's notes.
func TestFloatBindingsInHelp(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	for _, tc := range []struct{ table, key, note string }{
		{"prefix", "*", "New floating pane"},
		{"prefix", "g", "Move a floating pane"},
		{"move", "0", "Move pane to fill the window"},
		{"move", "Up", "Move pane to top"},
		{"move", "M-4", "Move pane to bottom-right corner and resize"},
	} {
		if b := c.binding(tc.table, tc.key); b == nil || b.Note != tc.note {
			t.Errorf("%s %s: %+v", tc.table, tc.key, b)
		}
	}
	if err := runCmd(c, SrcPrompt, "list-keys -N"); err != nil {
		t.Fatal(err)
	}
	h, ok := c.overlay.(*Help)
	if !ok {
		t.Fatalf("overlay %T", c.overlay)
	}
	var text []string
	for _, l := range h.lines {
		text = append(text, l.key+" "+l.text)
	}
	all := strings.Join(text, "\n")
	for _, want := range []string{"C-b * New floating pane", "move", "M-1 Move pane to top-left corner and resize"} {
		if !strings.Contains(all, want) {
			t.Errorf("help has no %q:\n%s", want, all)
		}
	}
}

// focusAnswered runs line with the fake holding its replies, shows the
// view edit makes at revision rev, answers the focus call with rev, and
// draws: what raiseCoveredFocus sends is in the calls after.
func focusAnswered(t *testing.T, c *Client, rec *fakeLink, line string, rev uint64, edit func(v *rex.View)) []call {
	t.Helper()
	rec.holdReplies = true
	if err := runCmd(c, SrcPrompt, line); err != nil {
		t.Fatal(err)
	}
	rec.holdReplies = false
	if len(rec.waiting) != 1 {
		t.Fatalf("%s: waiting %d calls", line, len(rec.waiting))
	}
	tc := rec.waiting[0]
	rec.waiting = nil
	edit(c.view)
	c.view.Revision = rev
	c.applyView()
	rec.calls = nil
	tc.then(json.RawMessage(`{"revision":`+jsonInt(rev)+`}`), nil)
	pump(c)
	if err := c.draw(); err != nil {
		t.Fatal(err)
	}
	return rec.calls
}

func jsonInt(n uint64) string { b, _ := json.Marshal(n); return string(b) }

// Focus moved by trex onto a floating pane that lands covered raises its
// layer, once; one that lands in view doesn't; focus moved by others
// never raises; a tiled pane under a float keeps the warning.
func TestRaiseCoveredFocus(t *testing.T) {
	under := func(v *rex.View) { viewLayerOf(v, blkA).Bounds = [4]float64{0.4, 0.4, 0.3, 0.3} } // A under B
	raiseA := jcall(t, "session.raise_layer", map[string]any{"session_id": "sess", "layer_id": layA})

	// select-pane -t .2 (A) from L: A lands wholly under B.
	c, rec := floatClient(t, 40, 14, func(v *rex.View) { under(v); v.Windows[0].FocusedBlockID = blkL }, "")
	got := focusAnswered(t, c, rec, "select-pane -t .2", 20, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkA })
	checkCalls(t, "select-pane onto a covered float", got, raiseA)
	// No loop: the next view, still covered (the raise not shown yet),
	// raises nothing more.
	rec.calls = nil
	c.view.Revision = 21
	c.applyView()
	if err := c.draw(); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "a later view", rec.calls)

	// prefix o (focus_next_pane) from R lands on A: covered, raised.
	c, rec = floatClient(t, 40, 14, func(v *rex.View) { under(v); v.Windows[0].FocusedBlockID = blkR }, "")
	got = focusAnswered(t, c, rec, "select-pane -t :.+", 20, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkA })
	checkCalls(t, "prefix o onto a covered float", got, raiseA)

	// last-pane back to A, covered: raised.
	c, rec = floatClient(t, 40, 14, func(v *rex.View) { under(v) }, "") // focus on A
	c.trackFocus()
	c.view.Windows[0].FocusedBlockID = blkL
	c.view.Revision++
	c.trackFocus()
	c.applyView()
	got = focusAnswered(t, c, rec, "last-pane", 20, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkA })
	checkCalls(t, "last-pane onto a covered float", got, raiseA)

	// Its cursor covered (A partly under B, raised over A's cursor cell)
	// raises too.
	c, rec = floatClient(t, 40, 14, func(v *rex.View) {
		ls := v.Windows[0].Layers
		ls[1], ls[2] = ls[2], ls[1] // A behind B... B moved behind A, then focus B1
		v.Windows[0].FocusedBlockID = blkL
	}, "")
	got = focusAnswered(t, c, rec, "select-pane -t .3", 20, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkB1 })
	checkCalls(t, "select-pane onto B1, its cursor under A", got,
		jcall(t, "session.raise_layer", map[string]any{"session_id": "sess", "layer_id": layB}))

	// A in view: nothing raised.
	c, rec = floatClient(t, 40, 14, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkL }, "")
	got = focusAnswered(t, c, rec, "select-pane -t .2", 20, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkA })
	checkCalls(t, "select-pane onto a float in view", got)

	// Focus moved by someone else onto the covered A: nothing raised,
	// the warning shows.
	c, rec = floatClient(t, 40, 14, func(v *rex.View) { under(v); v.Windows[0].FocusedBlockID = blkL }, "")
	c.view.Windows[0].FocusedBlockID = blkA
	c.view.Revision = 30
	c.applyView()
	rec.calls = nil
	if err := c.draw(); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "focus from elsewhere", rec.calls)
	if c.focusWarn != focusPaneHidden {
		t.Errorf("warning %d", c.focusWarn)
	}

	// A tiled pane under a float can't be raised: the warning stays.
	cover := func(v *rex.View) {
		viewLayerOf(v, blkA).Bounds = [4]float64{0, 0, 1, 1}
		v.Windows[0].FocusedBlockID = blkA
	}
	c, rec = floatClient(t, 40, 14, cover, "")
	got = focusAnswered(t, c, rec, "select-pane -t .0", 20, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkL })
	checkCalls(t, "select-pane onto a tiled pane under a float", got)
	if c.focusWarn != focusPaneHidden {
		t.Errorf("warning %d", c.focusWarn)
	}
}

// resize-pane on a tiled pane is the layout's (session.resize_pane);
// on a floating one it resizes the box (session.resize_layer).
func TestResizePaneTiledOrFloating(t *testing.T) {
	c, rec := floatClient(t, 40, 14, nil, "")
	if err := runCmd(c, SrcPrompt, "resize-pane -t .0 -L 5"); err != nil || len(rec.calls) != 1 || rec.calls[0].Method != "session.resize_pane" {
		t.Errorf("tiled: %v %v", err, rec.calls)
	}
	floatCmd(t, nil, "resize-pane -x 30", "", jcall(t, "session.resize_layer", map[string]any{"session_id": "sess", "layer_id": layA, "bounds": boundsOf(layout.Rect{X: 4, Y: 1, W: 30, H: 7})}))
}

// threeFloats is window w0 of testView with b0 alone in its layout and
// floats F1, F2, F3 made in that order (their layer IDs), stacked as
// order gives them, back to front.
func threeFloats(c *Client, order ...int) {
	w := &c.view.Windows[0]
	w.Layers = w.Layers[:1]
	w.Layers[0].Layout, w.Layers[0].Blocks = &rex.Node{BlockID: "b0"}, []rex.Block{{BlockID: "b0", Owner: "me"}}
	for _, i := range order {
		id := []string{"F1", "F2", "F3"}[i-1]
		w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:0" + id, Kind: "floating", Bounds: [4]float64{0.1, 0.1, 0.3, 0.3},
			Layout: &rex.Node{BlockID: id}, Blocks: []rex.Block{{BlockID: id, Owner: "me"}}})
		c.panes[id] = &paneState{}
	}
	c.view.Revision++
	c.applyView()
	pump(c) // the resizes' answers (sendSize)
}

// Floating panes are numbered, and prefix o walks them, in the order
// their layers were made, whatever raises have done to the stack: the
// repro was tiled, F1, tiled, F2... once a raise reordered the layers.
func TestStableFloatOrder(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	threeFloats(c, 3, 1, 2) // F3 at the back, F2 in front
	if got := paneOrder(c.activeWindow()); strings.Join(got, " ") != "b0 F1 F2 F3" {
		t.Fatalf("paneOrder %q", got)
	}
	for _, step := range []struct{ from, to string }{{"b0", "F1"}, {"F1", "F2"}, {"F2", "F3"}, {"F3", "b0"}} {
		c.view.Windows[0].FocusedBlockID = step.from
		c.applyView()
		rec.calls = nil
		press(c, "ctrl+b", "o")
		pump(c)
		checkCalls(t, "prefix o from "+step.from, rec.calls, focusCall(step.to))
	}
	// .N names the same pane before and after a raise, and #P shows
	// the same number.
	for _, stack := range [][]int{{3, 1, 2}, {1, 2, 3}, {2, 3, 1}} {
		threeFloats(c, stack...)
		c.view.Windows[0].FocusedBlockID = "b0"
		c.applyView()
		rec.calls = nil
		if err := runCmd(c, SrcPrompt, "select-pane -t .2"); err != nil {
			t.Fatal(err)
		}
		checkCalls(t, fmt.Sprintf(".2 with the stack %v", stack), rec.calls, focusCall("F2"))
		c.view.Windows[0].FocusedBlockID = "F2"
		c.applyView()
		if got := c.expandFormats("#P", "F2"); got != "2" {
			t.Errorf("#P of F2 with the stack %v: %q", stack, got)
		}
	}
}

// A window without floating panes still asks the server for the next
// pane.
func TestNextPaneTiledUnchanged(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	press(c, "ctrl+b", "o")
	pump(c)
	checkCalls(t, "prefix o", rec.calls, call{"session.focus_next_pane", `{"session_id":"sess","wrap":true}`})
}

// A two-command move key (M-4: resize-pane, then move-pane -P against
// the size the first made) through a server that answers with revisions:
// the second command waits for the view the first made, so the float
// ends as the bottom-right quarter.
func TestMoveTableTwoCommands(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := loopClient(t, func(f *fakeRex) {
			w := &f.layout.Windows[0]
			w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:f", Kind: "floating", Bounds: [4]float64{0.1, 0.1, 0.25, 0.3},
				Layout: &rex.Node{BlockID: "b9"}, Blocks: []rex.Block{{BlockID: "b9", Owner: "me"}}})
			w.FocusedBlockID = "b9"
		})
		startLoop(t, c)
		synctest.Wait()
		for _, k := range []string{"ctrl+b", "g", "alt+4"} {
			c.inputCh <- uv.KeyPressEvent(key(k))
			synctest.Wait()
		}
		settle(time.Second)
		f.mu.Lock()
		got := layout.Cells(f.layout.Windows[0].Layers[1].Bounds, layout.Rect{W: 40, H: 9})
		f.mu.Unlock()
		if want := (layout.Rect{X: 20, Y: 5, W: 20, H: 4}); got != want {
			t.Errorf("after prefix g M-4: %+v, want %+v", got, want)
		}
	})
}

// prefix @ toggles a pane between floating and tiled, as tmux 3.8 binds
// it, through #{pane_floating_flag}.
func TestPrefixAt(t *testing.T) {
	c, rec := floatClient(t, 40, 14, nil, "") // focus on A, floating
	if v, err := c.condFormat("#{pane_floating_flag}", blkA); err != nil || v != "1" {
		t.Errorf("pane_floating_flag of A: %q %v", v, err)
	}
	press(c, "ctrl+b", "@")
	pump(c)
	checkCalls(t, "prefix @ on A", rec.calls, jcall(t, "session.move_block", map[string]any{
		"session_id": "sess", "block_id": blkA, "anchor_block_id": blkL, "direction": "vertical", "side": "after"}))
	c, rec = floatClient(t, 40, 14, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkL }, "")
	if v, _ := c.condFormat("#{pane_floating_flag}", blkL); v != "0" {
		t.Errorf("pane_floating_flag of L: %q", v)
	}
	press(c, "ctrl+b", "@")
	pump(c)
	checkCalls(t, "prefix @ on L", rec.calls,
		jcall(t, "session.float_block", map[string]any{"session_id": "sess", "block_id": blkL, "bounds": boundsOf(layout.Rect{X: 11, Y: 5, W: 22, H: 5})}))
	if b := c.binding("prefix", "@"); b == nil || b.Note != "Toggle pane between floating and tiled" {
		t.Errorf("prefix @: %+v", b)
	}
}

// Boxes are measured in the pane area: with the status line off it is
// the whole terminal, with it on top the rows below it.
func TestFloatBoxesInPaneArea(t *testing.T) {
	c, rec := floatClient(t, 40, 14, nil, "")
	if err := runCmd(c, SrcPrompt, "set -g status off"); err != nil {
		t.Fatal(err)
	}
	c.applyView()
	rec.calls = nil
	if err := runCmd(c, SrcPrompt, "new-pane -x 40 -y 14 -X 0 -Y 0"); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "a float filling the terminal, status off", rec.calls, jcall(t, "session.new_layer", map[string]any{
		"session_id": "sess", "window_id": winFl, "bounds": []float64{0, 0, 1, 1}, "layout": shellBlock, "focus": true}))
	if err := runCmd(c, SrcPrompt, "set -g status on ; set -g status-position top"); err != nil {
		t.Fatal(err)
	}
	pump(c)
	c.applyView()
	if err := runCmd(c, SrcPrompt, "new-pane -x 40 -y 14"); err == nil || !strings.Contains(err.Error(), "(40x13)") {
		t.Errorf("status on top: %v", err)
	}
	rec.calls = nil
	if err := runCmd(c, SrcPrompt, "move-pane -P bottom-right"); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "bottom-right with the status line on top", rec.calls, jcall(t, "session.resize_layer", map[string]any{
		"session_id": "sess", "layer_id": layA, "bounds": boundsOf(layout.Rect{X: 20, Y: 6, W: 20, H: 7})}))
}

// The window's only tiled pane doesn't float: break-pane -W refuses it,
// so prefix @ there changes nothing.
func TestBreakPaneOnlyTiled(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	threeFloats(c, 1, 2, 3) // b0 alone in the layout
	c.view.Windows[0].FocusedBlockID = "b0"
	c.applyView()
	rec.calls = nil
	if err := runCmd(c, SrcPrompt, "break-pane -W"); err == nil || err.Error() != "break-pane: the window's only tiled pane can't float" {
		t.Errorf("break-pane -W: %v", err)
	}
	press(c, "ctrl+b", "@")
	pump(c)
	checkCalls(t, "prefix @ on the only tiled pane", rec.calls)
	if c.message != "break-pane: the window's only tiled pane can't float" {
		t.Errorf("message %q", c.message)
	}
}

// prefix o passes a minimized float by, as the server's focus_next_pane
// does; .2 still reaches it, and from it the walk goes on.
func TestNextPaneSkipsMinimized(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	threeFloats(c, 1, 2, 3)
	c.view.Windows[0].Layers[2].State = "minimized" // F2
	for _, step := range []struct{ from, to string }{{"b0", "F1"}, {"F1", "F3"}, {"F3", "b0"}, {"F2", "F3"}} {
		c.view.Windows[0].FocusedBlockID = step.from
		c.applyView()
		rec.calls = nil
		press(c, "ctrl+b", "o")
		pump(c)
		checkCalls(t, "prefix o from "+step.from, rec.calls, focusCall(step.to))
	}
	c.view.Windows[0].FocusedBlockID = "b0"
	c.applyView()
	rec.calls = nil
	if err := runCmd(c, SrcPrompt, "select-pane -t .2"); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, ".2, minimized", rec.calls, focusCall("F2"))
}
