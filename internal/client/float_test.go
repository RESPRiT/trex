package client

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

var updateFloats = flag.Bool("update-floats", false, "rewrite testdata/floats/*.golden")

// The blocks of testdata/floats/view.json, a view captured from a Rex
// server (trimmed): a window with tiled panes L | R, floating layer A (one
// block) and, in front of it and overlapping it, floating layer B (B1
// above B2). Focus is on A.
const (
	blkL  = "block:01a22445-181b-7b2f-a48f-13023ea638cc"
	blkR  = "block:01a22445-184d-76d6-9b5d-6fb2808039a5"
	blkA  = "block:01a22445-319d-7445-97a6-e115d73e9068"
	blkB1 = "block:01a22445-31e1-7df2-9183-33ca29bdba13"
	blkB2 = "block:01a22445-31ee-7785-b6b5-fb1d99b69fb7"
)

// fill is the letter each block's mirror is filled with.
var fill = map[string]string{blkL: "l", blkR: "r", blkA: "A", blkB1: "1", blkB2: "2"}

func floatView(t *testing.T) *rex.View {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "floats", "view.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v rex.View
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return &v
}

// floatClient is a client of w x h cells attached to the captured view,
// changed by edit, with each shown block's mirror sized to its pane and
// filled with its letter (setup first, for a mode), and the pane drawer.
// The initial applyView's calls are cleared.
func floatClient(t *testing.T, w, h int, edit func(v *rex.View), setup string) (*Client, *fakeLink) {
	t.Helper()
	c, err := newClient(Options{Prefix: "ctrl+b"})
	if err != nil {
		t.Fatal(err)
	}
	rec := newFakeLink()
	c.setLink(rec, "me")
	v := floatView(t)
	if edit != nil {
		edit(v)
	}
	c.setSession(newSessionState("sess", v))
	for b := range fill {
		c.panes[b] = &paneState{}
	}
	c.r = &fakeScreen{}
	c.w, c.h = w, h
	c.applyView()
	addDrawer(t, c)
	for _, lp := range c.lay.Panes {
		c.panes[lp.BlockID] = &paneState{p: filledPane(t, lp.BlockID, setup, lp.Rect.W, lp.Rect.H)}
	}
	rec.calls = nil
	return c, rec
}

// filledPane is a cols x rows mirror whose program wrote setup, then
// filled every row with the block's letter, leaving the cursor at the
// start of the second row.
func filledPane(t *testing.T, block, setup string, cols, rows int) *pane.Pane {
	t.Helper()
	p, err := pane.New(block, 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	line := strings.Repeat(fill[block], cols)
	s := setup + strings.Repeat(line+"\r\n", rows-1) + line + fmt.Sprintf("\x1b[%d;1H", min(2, rows))
	if err := p.Feed(modeSnapshotSized(t, s, cols, rows)); err != nil || !p.Ready() {
		t.Fatalf("pane not ready: %v", err)
	}
	return p
}

// frameText is f's rows, then its cursor.
func frameText(f *render.Frame) string {
	var b strings.Builder
	for y := 0; y < f.H; y++ {
		b.WriteString(rowText(f, y))
		b.WriteString("|\n")
	}
	fmt.Fprintf(&b, "cursor %d,%d visible %v\n", f.Cursor.X, f.Cursor.Y, f.Cursor.Visible)
	return b.String()
}

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	file := filepath.Join("testdata", "floats", name+".golden")
	if *updateFloats {
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s: got\n%swant\n%s", name, got, want)
	}
}

func viewLayerOf(v *rex.View, block string) *rex.Layer {
	for li := range v.Windows[0].Layers {
		l := &v.Windows[0].Layers[li]
		for _, b := range l.Blocks {
			if b.BlockID == block {
				return l
			}
		}
	}
	return nil
}

// Frames: floats drawn in front of the tiled layout in z-order, each over
// an opaque fill with a box and its label; zooms; a minimized layer; a
// focused pane wholly covered (the status line warns, no cursor); a 3x3
// window.
func TestFloatFrames(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
		edit func(v *rex.View)
	}{
		{"overlap", 40, 14, nil},
		{"overlap-tiled-focus", 40, 14, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkR }},
		{"float-zoom", 40, 14, func(v *rex.View) { v.Windows[0].ZoomedBlockID = blkA }},
		{"tiled-zoom", 40, 14, func(v *rex.View) { v.Windows[0].TiledZoomedBlockID = blkL }},
		{"minimized", 40, 14, func(v *rex.View) { viewLayerOf(v, blkB1).State = "minimized" }},
		{"covered", 40, 14, func(v *rex.View) { viewLayerOf(v, blkA).Bounds = [4]float64{0.4, 0.4, 0.3, 0.3} }},
		{"unknown-kind", 40, 14, func(v *rex.View) { viewLayerOf(v, blkB1).Kind = "sideways" }},
		{"tiny", 3, 4, nil},
		{"narrow", 12, 8, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := floatClient(t, tc.w, tc.h, tc.edit, "")
			f, err := c.frame()
			if err != nil {
				t.Fatal(err)
			}
			checkGolden(t, tc.name, frameText(f))
		})
	}
}

// The focused layer's box is in the active style, others' in the plain
// one; the label is the focused block's, or the layer's first.
func TestFloatBoxStyle(t *testing.T) {
	c, _ := floatClient(t, 40, 14, nil, "")
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	a, b := c.lay.Floats[0].Outer, c.lay.Floats[1].Outer
	if got := f.At(a.X, a.Y); got.Text != "┌" || got.Style != styleBorderActive {
		t.Errorf("A's corner %+v, want ┌ in the active style", got)
	}
	if got := f.At(b.X, b.Y); got.Text != "┌" || got.Style != styleBorder {
		t.Errorf("B's corner %+v, want ┌ in the plain style", got)
	}
	if got := string([]rune(rowText(f, a.Y))[a.X : a.X+10]); got != "┌─ floatA " {
		t.Errorf("A's top edge %q", got)
	}
	if c.focusWarn != focusShown {
		t.Errorf("focus on A, partly covered, its cursor in front: warning %d", c.focusWarn)
	}
}

// Floating panes get mirrors, claims and sizes as tiled panes do: the
// size of the pane inside the box.
func TestFloatMirrorsClaimsSizes(t *testing.T) {
	c, err := newClient(Options{Prefix: "ctrl+b"})
	if err != nil {
		t.Fatal(err)
	}
	rec := newFakeLink()
	c.setLink(rec, "me")
	c.setSession(newSessionState("sess", floatView(t)))
	c.r = &fakeScreen{}
	c.w, c.h = 40, 14
	c.claimWhy = claimAttach
	c.applyView()
	for b := range fill {
		if !c.opening[b] {
			t.Errorf("%s: no mirror opened", b)
		}
	}
	var took []string
	sizes := map[string]string{}
	for _, cl := range rec.calls {
		var p struct {
			BlockID  string   `json:"block_id"`
			BlockIDs []string `json:"block_ids"`
			Args     struct {
				Columns, Rows int
			} `json:"args"`
		}
		if err := json.Unmarshal([]byte(cl.Payload), &p); err != nil {
			t.Fatal(err)
		}
		switch cl.Method {
		case "session.own_block":
			took = append(took, p.BlockIDs...)
		case "com.superlogical.terminal.resize":
			sizes[p.BlockID] = fmt.Sprintf("%dx%d", p.Args.Columns, p.Args.Rows)
		}
	}
	for b := range fill {
		if !slices.Contains(took, b) {
			t.Errorf("%s not claimed: %v", b, took)
		}
	}
	for _, lp := range c.lay.Panes {
		if want := fmt.Sprintf("%dx%d", lp.Rect.W, lp.Rect.H); sizes[lp.BlockID] != want {
			t.Errorf("%s sized %q, want %s", lp.BlockID, sizes[lp.BlockID], want)
		}
	}
	if sizes[blkA] != "18x5" {
		t.Errorf("A sized %s, want 18x5 (bounds 20x6 at 40x13, less the box)", sizes[blkA])
	}

	// The outer terminal grows: the floats are sized again, by their
	// fractions.
	pump(c) // the first resizes' answers (sendSize)
	rec.calls = nil
	c.w, c.h = 80, 27
	c.applyView()
	got := map[string]bool{}
	for _, cl := range rec.calls {
		if cl.Method == "com.superlogical.terminal.resize" {
			got[blockOf(t, cl)] = true
			if blockOf(t, cl) == blkA && !strings.Contains(cl.Payload, `"columns":38,"rows":11`) {
				t.Errorf("A resized %s, want 38x11", cl.Payload)
			}
		}
	}
	if len(got) != 5 {
		t.Errorf("resized %v, want all five", got)
	}
}

func blockOf(t *testing.T, cl call) string {
	t.Helper()
	var p struct {
		BlockID string `json:"block_id"`
	}
	if err := json.Unmarshal([]byte(cl.Payload), &p); err != nil {
		t.Fatal(err)
	}
	return p.BlockID
}

// A floating layer gone from the view takes its panes with it: no size or
// claim is sent for them, and a mode on one closes.
func TestFloatLayerGone(t *testing.T) {
	c, rec := floatClient(t, 40, 14, nil, "")
	m := &fakePaneMode{}
	c.setPaneMode(blkB2, m)
	v := floatView(t)
	w := &v.Windows[0]
	w.Layers = w.Layers[:2] // B closed
	v.Revision++
	c.view = v
	setWin(c, c.view.ActiveWindowID)
	c.claimWhy = claimUse
	c.applyView()
	if c.lay.Shown(blkB1) || c.lay.Shown(blkB2) || len(c.lay.Floats) != 1 {
		t.Errorf("B still laid out: %+v", c.lay.Floats)
	}
	for _, cl := range rec.calls {
		if strings.Contains(cl.Payload, blkB1) || strings.Contains(cl.Payload, blkB2) {
			t.Errorf("call for a gone block: %v", cl)
		}
	}
	if c.paneModes[blkB2] != nil {
		t.Error("the gone block's mode is still open")
	}
	if _, err := c.frame(); err != nil {
		t.Fatal(err)
	}
}

// What the pointer is on goes by z-order: a float's pane in front of
// what is under it, a float's box or split border is a border (Float set)
// whose pane is one of the float's, and a tiled border under a float is
// the float.
func TestFloatHit(t *testing.T) {
	c, _ := floatClient(t, 40, 14, nil, "")
	redraw(t, c)
	a, b := c.lay.Floats[0], c.lay.Floats[1]
	split := b.Lay.Panes[0].Rect.Y + b.Lay.Panes[0].Rect.H
	for _, tc := range []struct {
		name string
		x, y int
		want hit
	}{
		{"tiled L", 0, 0, hit{Kind: hitPane, Block: blkL, Window: -1}},
		{"tiled border", 20, 0, hit{Kind: hitBorder, Block: blkL, Window: -1}},
		{"A", a.Inner.X, a.Inner.Y, hit{Kind: hitPane, Block: blkA, Window: -1}},
		{"A's box", a.Outer.X, a.Outer.Y + 1, hit{Kind: hitBorder, Block: blkA, Window: -1, Float: true}},
		{"tiled border under A", 20, a.Inner.Y, hit{Kind: hitPane, Block: blkA, Window: -1}},
		{"B1 over A", b.Inner.X, b.Inner.Y, hit{Kind: hitPane, Block: blkB1, Window: -1}},
		{"B's box over A", b.Outer.X, b.Outer.Y + 1, hit{Kind: hitBorder, Block: blkB1, Window: -1, Float: true}},
		{"B's split", b.Inner.X + 2, split, hit{Kind: hitBorder, Block: blkB1, Window: -1, Float: true}},
		{"B2", b.Inner.X, split + 1, hit{Kind: hitPane, Block: blkB2, Window: -1}},
		{"tiled R beside B", 39, b.Inner.Y, hit{Kind: hitPane, Block: blkR, Window: -1}},
	} {
		if got := c.hit(tc.x, tc.y); got != tc.want {
			t.Errorf("%s: hit(%d, %d) = %+v, want %+v", tc.name, tc.x, tc.y, got, tc.want)
		}
	}
}

// A click focuses the float's pane it is on (select-pane -t =), and is
// passed to its program at the pane's own cell, if it asked for the
// mouse; a click on a float's box focuses its pane too. A click raises
// a floating pane's layer if it isn't in front.
func TestFloatClick(t *testing.T) {
	c, rec := floatClient(t, 40, 14, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkL }, modeButton)
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	redraw(t, c)
	b := c.lay.Floats[1]
	x, y := b.Inner.X+3, b.Inner.Y+1
	if !c.wouldReport(blkB1, &mouseEvent{Kind: keys.MouseDown, Button: left}) {
		t.Fatal("B1's program asked for the mouse; wouldReport says no")
	}
	click(c, x, y, left, 0)
	checkCalls(t, "click on B1", rec.calls,
		focusCall(blkB1),
		mouseCall(t, blkB1, "mouse", mpress(3, 1, "left", leftHeld)),
		mouseCall(t, blkB1, "mouse", mrelease(3, 1, "left")))
	rec.calls = nil
	a := c.lay.Floats[0]
	click(c, a.Outer.X, a.Outer.Y+2, left, 0)
	// A is behind B: the click focuses A and raises it, and nothing
	// else. (The click on B1 raised nothing: B is in front.)
	checkCalls(t, "click on A's box", rec.calls, focusCall(blkA),
		call{"session.raise_layer", `{"layer_id":"layer:01a22445-31aa-76d2-b891-8ccec6f0a9c5","session_id":"sess"}`})
	// The wheel goes to the pane on top: B1's program asked for the
	// mouse, so it gets the wheel, at B1's own cell.
	rec.calls = nil
	c.handleInput(uv.MouseWheelEvent{X: x, Y: y, Button: uv.MouseWheelUp})
	checkCalls(t, "wheel on B1", rec.calls, mouseCall(t, blkB1, "wheel", map[string]any{"x": 3, "y": 1, "delta_y": -1, "delta_mode": "line"}))
}

// Copy mode on a floating pane draws in its rectangle, the cursor in
// it; zoom and kill name the float's block.
func TestFloatCopyModeZoomKill(t *testing.T) {
	c, rec := floatClient(t, 40, 14, nil, "")
	if err := runCmd(c, SrcKey, "copy-mode"); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.paneModes[blkA].(*copyMode); !ok {
		t.Fatal("no copy mode on the focused float")
	}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	r := c.lay.Panes[slices.IndexFunc(c.lay.Panes, func(p layout.Pane) bool { return p.BlockID == blkA })].Rect
	if !r.Contains(f.Cursor.X, f.Cursor.Y) || !f.Cursor.Visible {
		t.Errorf("copy mode's cursor %+v outside A at %+v", f.Cursor, r)
	}
	// Its position indicator is in A's top row, inside the box.
	if row := string([]rune(rowText(f, r.Y))[r.X : r.X+r.W]); !strings.Contains(row, "[0/") {
		t.Errorf("A's top row %q has no position", row)
	}
	rec.calls = nil
	if err := runCmd(c, SrcKey, "resize-pane -Z"); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, "zoom", rec.calls, call{"session.zoom_block", `{"session_id":"sess","window_id":"window:01a22445-182d-75dc-866c-3b21c17ab5d9"}`})
	rec.calls = nil
	if err := runCmd(c, SrcKey, "kill-pane"); err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 1 || rec.calls[0].Method != "block.close" || blockOf(t, rec.calls[0]) != blkA {
		t.Errorf("kill-pane sent %v", rec.calls)
	}
}

// raiseA puts layer A in front of layer B, as session.raise_layer does.
func raiseA(v *rex.View) {
	ls := v.Windows[0].Layers
	ls[1], ls[2] = ls[2], ls[1]
}

// Whenever the focused block, which gets the keys, can't be seen, the
// status line says so and there is no cursor: "focus: hidden pane" when
// no cell of it is in front (in a minimized layer, one too small to draw,
// none, behind a zoom, or wholly covered); "focus: cursor hidden" when
// some is but not the cell at its cursor's position, whether or not its
// program shows its cursor. Neither when that cell is in front.
func TestFocusHidden(t *testing.T) {
	for _, tc := range []struct {
		name  string
		w, h  int
		edit  func(v *rex.View)
		setup string
		want  int
	}{
		{"visible float", 40, 14, nil, "", focusShown},
		{"visible tiled", 40, 14, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkL }, "", focusShown},
		{"cursor hidden by its program, cell in front", 40, 14, nil, "\x1b[?25l", focusShown},
		{"tiled under a float that covers the window", 40, 14, func(v *rex.View) {
			v.Windows[0].FocusedBlockID = blkL
			viewLayerOf(v, blkA).Bounds = [4]float64{0, 0, 1, 1}
		}, "", focusPaneHidden},
		{"minimized", 40, 14, func(v *rex.View) { viewLayerOf(v, blkA).State = "minimized" }, "", focusPaneHidden},
		{"too small", 40, 14, func(v *rex.View) { viewLayerOf(v, blkA).Bounds = [4]float64{0.5, 0.5, 0.001, 0.001} }, "", focusPaneHidden},
		{"covered", 40, 14, func(v *rex.View) { viewLayerOf(v, blkA).Bounds = [4]float64{0.4, 0.4, 0.3, 0.3} }, "", focusPaneHidden},
		{"in no layer", 40, 14, func(v *rex.View) { v.Windows[0].FocusedBlockID = "block:nowhere" }, "", focusPaneHidden},
		{"behind a tiled zoom", 40, 14, func(v *rex.View) {
			v.Windows[0].FocusedBlockID, v.Windows[0].TiledZoomedBlockID = blkR, blkL
		}, "", focusPaneHidden},
		// B1 under A raised: its right part shows, its cursor (at B1's
		// second row, first column) is under A.
		{"B1 partly under A, cursor covered", 40, 14, func(v *rex.View) {
			raiseA(v)
			v.Windows[0].FocusedBlockID = blkB1
		}, "", focusCursorHidden},
		{"B1 partly under A, cursor hidden by its program", 40, 14, func(v *rex.View) {
			raiseA(v)
			v.Windows[0].FocusedBlockID = blkB1
		}, "\x1b[?25l", focusCursorHidden},
		// A tiled pane that shows one column, its cursor in another.
		{"tiled pane showing one column", 12, 6, func(v *rex.View) {
			v.Windows[0].FocusedBlockID = blkR
			viewLayerOf(v, blkA).Bounds = [4]float64{0.5, 0, 5.0 / 12, 1}
			viewLayerOf(v, blkB1).State = "minimized"
		}, "", focusCursorHidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := floatClient(t, tc.w, tc.h, tc.edit, tc.setup)
			f, err := c.frame()
			if err != nil {
				t.Fatal(err)
			}
			if c.focusWarn != tc.want {
				t.Errorf("warning %d, want %d", c.focusWarn, tc.want)
			}
			status := rowText(f, c.h-1)
			for kind, forms := range focusAlerts {
				// The long form, or on a narrow row the short one.
				got := strings.Contains(status, forms[0]) || strings.Contains(status, forms[1])
				if got != (kind == tc.want) {
					t.Errorf("%q shown %v: %q", forms[0], got, status)
				}
			}
			if tc.want != focusShown && f.Cursor.Visible {
				t.Errorf("cursor shown at %+v for a pane the user can't see type", f.Cursor)
			}
			if tc.want == focusShown && f.Cursor.Visible == (tc.setup != "") {
				t.Errorf("cursor visible %v", f.Cursor.Visible)
			}
		})
	}
}

// The alert is on the status row whatever else is: with the prefix
// pending, with a message, and in a one-row terminal (the status row is
// the only row, so no pane shows: the focused one is hidden).
func TestFocusAlertOnStatusRow(t *testing.T) {
	cover := func(v *rex.View) { viewLayerOf(v, blkA).Bounds = [4]float64{0.4, 0.4, 0.3, 0.3} }
	c, _ := floatClient(t, 40, 14, cover, "")
	c.table = "prefix"
	f, _ := c.frame()
	if got := rowText(f, 13); !strings.Contains(got, "focus: hidden pane C-b") {
		t.Errorf("with the prefix: %q", got)
	}
	c.table = "root"
	c.flash("no such pane")
	f, _ = c.frame()
	if got := rowText(f, 13); !strings.HasPrefix(got, "focus: hidden pane no such pane") {
		t.Errorf("with a message: %q", got)
	}
	c, _ = floatClient(t, 20, 1, nil, "")
	f, _ = c.frame()
	if got := rowText(f, 0); got != " focus: hidden pane " || f.Cursor.Visible {
		t.Errorf("one row: %q, cursor %+v", got, f.Cursor)
	}
	c, _ = floatClient(t, 12, 1, nil, "")
	if f, _ = c.frame(); rowText(f, 0) != "[fl hidden! " {
		t.Errorf("one row of 12: %q", rowText(f, 0))
	}
}

// A pane's prompt (command-prompt -P, copy mode's search) on a pane whose
// last row is partly under a float goes on the status row, its cursor
// there; on a pane whose last row is in front, it stays on that row.
func TestPanePromptUnderFloat(t *testing.T) {
	c, _ := floatClient(t, 40, 14, func(v *rex.View) {
		v.Windows[0].FocusedBlockID = blkL
		viewLayerOf(v, blkA).Bounds = [4]float64{0, 0.5, 0.3, 0.5} // over L's last row
	}, "")
	if err := runCmd(c, SrcKey, "command-prompt -P -p go"); err != nil {
		t.Fatal(err)
	}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	if f.Cursor.Y != 13 || !strings.HasPrefix(rowText(f, 13), "go") {
		t.Errorf("prompt at row %d, status row %q", f.Cursor.Y, rowText(f, 13))
	}
	if !strings.Contains(rowText(f, 11), "AAAA") {
		t.Errorf("A's last row painted over: %q", rowText(f, 11))
	}
	// R's last row is in front: the prompt is on it.
	c, _ = floatClient(t, 40, 14, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkR }, "")
	if err := runCmd(c, SrcKey, "command-prompt -P -p go"); err != nil {
		t.Fatal(err)
	}
	f, _ = c.frame()
	if r := c.lay.Panes[1].Rect; f.Cursor.Y != r.Y+r.H-1 || !strings.HasPrefix(string([]rune(rowText(f, f.Cursor.Y))[r.X:]), "go") {
		t.Errorf("R's prompt: cursor %+v, row %q", f.Cursor, rowText(f, f.Cursor.Y))
	}
	// Copy mode's search prompt is a pane's prompt too.
	c, _ = floatClient(t, 40, 14, func(v *rex.View) {
		v.Windows[0].FocusedBlockID = blkL
		viewLayerOf(v, blkA).Bounds = [4]float64{0, 0.5, 0.3, 0.5}
	}, "")
	press(c, "ctrl+b", "[", "/")
	if p, ok := c.overlay.(*Prompt); !ok || p.opts.Pane != blkL {
		t.Fatalf("overlay %#v", c.overlay)
	}
	if f, _ = c.frame(); f.Cursor.Y != 13 {
		t.Errorf("search prompt cursor %+v, want on the status row", f.Cursor)
	}
}

// A block the view places twice is laid out once: one size, one mirror,
// logged once per view.
func TestDuplicateBlockInView(t *testing.T) {
	c, rec := floatClient(t, 40, 14, func(v *rex.View) {
		l := viewLayerOf(v, blkA)
		l.Layout = &rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
			Before: rex.Node{BlockID: blkR}, After: rex.Node{BlockID: blkA}}}
		l.Blocks = append(l.Blocks, rex.Block{BlockID: blkR})
	}, "")
	if !slices.Equal(c.lay.Dups, []string{blkR}) || c.dupsLogged != c.view.Revision {
		t.Fatalf("dups %v, logged %d", c.lay.Dups, c.dupsLogged)
	}
	n := 0
	for _, p := range c.lay.Panes {
		if p.BlockID == blkR {
			n++
		}
	}
	if n != 1 {
		t.Errorf("R has %d panes", n)
	}
	pump(c) // the first resizes' answers (sendSize)
	c.w = 60
	c.applyView()
	resized := 0
	for _, cl := range rec.calls {
		if cl.Method == "com.superlogical.terminal.resize" && blockOf(t, cl) == blkR {
			resized++
		}
	}
	if resized != 1 {
		t.Errorf("R resized %d times in one update", resized)
	}
}

// A float's label is filtered as other server text on screen is: no
// bidirectional control reaches the top edge.
func TestFloatLabelFiltered(t *testing.T) {
	c, _ := floatClient(t, 40, 14, func(v *rex.View) {
		viewLayerOf(v, blkA).Blocks[0].Label = "ev\u202eil\u2066x"
	}, "")
	f, _ := c.frame()
	a := c.lay.Floats[0].Outer
	if got := string([]rune(rowText(f, a.Y))[a.X : a.X+10]); got != "┌─ evilx ─" {
		t.Errorf("A's top edge %q", got)
	}
}

// cutText cuts to n runes, not bytes, and leaves a short string alone.
func TestCutText(t *testing.T) {
	for _, tc := range []struct {
		s    string
		n    int
		want string
	}{
		{"connecting…", 20, "connecting…"},
		{"connecting…", 11, "connecting…"},
		{"connecting…", 10, "connecting"},
		{"connecting…", 0, ""},
		{"éé…", 2, "éé"},
	} {
		if got := cutText(tc.s, tc.n); got != tc.want {
			t.Errorf("cutText(%q, %d) = %q, want %q", tc.s, tc.n, got, tc.want)
		}
	}
}

// Comparing layouts per wheel notch is cheap at 500x200 with six floats.
func BenchmarkLayoutEqual(b *testing.B) {
	v := floatViewB(b)
	w := &v.Windows[0]
	for i := 0; i < 4; i++ {
		l := w.Layers[1]
		l.LayerID += fmt.Sprint(i)
		l.Bounds[0] += 0.05 * float64(i)
		w.Layers = append(w.Layers, l)
	}
	area := layout.Rect{W: 500, H: 199}
	x, y := layout.ComputeWindow(w, area), layout.ComputeWindow(w, area)
	if len(x.Floats) != 6 || !x.Equal(y) {
		b.Fatalf("%d floats", len(x.Floats))
	}
	b.Run("Equal", func(b *testing.B) {
		for b.Loop() {
			x.Equal(y)
		}
	})
	b.Run("DeepEqual", func(b *testing.B) {
		for b.Loop() {
			reflect.DeepEqual(x, y)
		}
	})
}

func floatViewB(b *testing.B) *rex.View {
	data, err := os.ReadFile(filepath.Join("testdata", "floats", "view.json"))
	if err != nil {
		b.Fatal(err)
	}
	var v rex.View
	if err := json.Unmarshal(data, &v); err != nil {
		b.Fatal(err)
	}
	return &v
}

// The focused pane's cursor shows only where that pane is in front.
func TestFloatCursorCovered(t *testing.T) {
	// Focus on A; B covers A's second row from B's left edge on: put
	// A's cursor there.
	c, _ := floatClient(t, 40, 14, nil, "")
	b := c.lay.Floats[1]
	ar := c.lay.Floats[0].Inner
	p := c.pane(blkA)
	col, row := b.Outer.X-ar.X+1, b.Outer.Y-ar.Y+1
	if err := p.Feed(fmt.Appendf(nil, "\x1b[%d;%dH", row+1, col+1)); err != nil {
		t.Fatal(err)
	}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	if f.Cursor.Visible {
		t.Errorf("cursor under B shown at %+v", f.Cursor)
	}
	if err := p.Feed([]byte("\x1b[1;1H")); err != nil {
		t.Fatal(err)
	}
	if f, _ = c.frame(); !f.Cursor.Visible || f.Cursor.X != ar.X || f.Cursor.Y != ar.Y {
		t.Errorf("cursor in A's uncovered corner = %+v, want at %d,%d", f.Cursor, ar.X, ar.Y)
	}
}
