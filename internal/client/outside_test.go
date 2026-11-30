package client

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/options"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

var updateOutside = flag.Bool("update-outside", false, "rewrite testdata/outside/*.golden")

// A window another client sized smaller than trex's pane area is drawn
// as tmux 3.8 draws a window smaller than its client: at the top-left,
// with a border down its right edge and along its bottom edge where it
// falls short, joined to the borders inside it, and middle dots outside
// it. These scenes are tmux's, measured with two clients of different
// sizes on one session.

// letters are what each block's mirror is filled with.
var letters = map[string]string{"b0": "a", "b1": "d", "b2": "b", "b3": "c", "b9": "f"}

// letterPane is a cols x rows mirror filled with block's letter, its
// program having written setup first, the cursor at the second row's
// start.
func letterPane(t *testing.T, block, setup string, cols, rows int) *pane.Pane {
	t.Helper()
	p, err := pane.New(block, 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	line := strings.Repeat(letters[block], cols)
	s := setup + strings.Repeat(line+"\r\n", rows-1) + line + fmt.Sprintf("\x1b[%d;1H", min(2, rows))
	if err := p.Feed(modeSnapshotSized(t, s, cols, rows)); err != nil || !p.Ready() {
		t.Fatalf("pane not ready: %v", err)
	}
	return p
}

// soleView has window w0 with one pane, b0, owned by owner.
func soleView(owner string) rex.View {
	return rex.View{Revision: 10, Label: "work", ActiveWindowID: "w0", Windows: []rex.Window{{
		WindowID: "w0", Label: "one", FocusedBlockID: "b0", Layers: []rex.Layer{{
			Kind: "tiled", Layout: &rex.Node{BlockID: "b0"}, Blocks: []rex.Block{{BlockID: "b0", Owner: owner}},
		}},
	}}}
}

// otherSized is the sizes another client's 20x6 pane area gives
// ownersView's panes: b0 10x6 | (b2 9x3 / b3 9x2), a 20x6 window.
var otherSized = map[string][2]int{"b0": {10, 6}, "b2": {9, 3}, "b3": {9, 2}}

// outsideClient is a w x h client showing v, each block's mirror filled
// with its letter at the size given (after setup), with the pane drawer;
// the initial applyView's calls are cleared.
func outsideClient(t *testing.T, w, h int, v rex.View, sizes map[string][2]int, setup string) (*Client, *fakeLink) {
	t.Helper()
	c, err := newClient(Options{Prefix: "ctrl+b"})
	if err != nil {
		t.Fatal(err)
	}
	rec := newFakeLink()
	c.setLink(rec, "me")
	c.setSession(newSessionState("sess", &v))
	for b, sz := range sizes {
		c.panes[b] = &paneState{p: letterPane(t, b, setup, sz[0], sz[1])}
	}
	c.r = &fakeScreen{}
	c.w, c.h = w, h
	addDrawer(t, c)
	// trex attached before the other client was used, which took the
	// panes: nothing of trex's is pending.
	c.claimWhy = claimNone
	c.applyView()
	rec.calls = nil
	return c, rec
}

func checkOutsideGolden(t *testing.T, name, got string) {
	t.Helper()
	file := filepath.Join("testdata", "outside", name+".golden")
	if *updateOutside {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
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

func TestOutsideScenes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		v     rex.View
		sizes map[string][2]int
	}{
		// Narrower only: a border down the right edge, the window's full
		// height, no corner; dots right of it.
		{"narrower", soleView("other"), map[string][2]int{"b0": {20, 11}}},
		// Shorter only: a border along the bottom, the full width; dots
		// below it.
		{"shorter", soleView("other"), map[string][2]int{"b0": {40, 6}}},
		// Both, one pane: ┘ where the borders meet, and dots right of the
		// border's row and below the column.
		{"both", soleView("other"), map[string][2]int{"b0": {20, 6}}},
		// Both, with panes: the borders between them join the outer one,
		// ┤ on the right and ┴ along the bottom.
		{"joins", ownersView("other", "other", "other"), otherSized},
		// Narrower by one column: the border is the last column, no dots.
		{"narrower-by-one", soleView("other"), map[string][2]int{"b0": {39, 11}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := outsideClient(t, 40, 12, tc.v, tc.sizes, "")
			if !c.lay.Outside() {
				t.Fatalf("no outside: area %+v screen %+v", c.lay.Area, c.lay.Screen)
			}
			f, err := c.frame()
			if err != nil {
				t.Fatal(err)
			}
			checkOutsideGolden(t, tc.name, frameText(f))
		})
	}
}

// The outer border is coloured as the borders between panes are: active
// where it touches the focused pane, diagonally too, even when that is
// the only pane (as tmux colours it); the dots take the inactive
// border's colour.
func TestOutsideStyles(t *testing.T) {
	c, _ := outsideClient(t, 40, 12, ownersView("other", "other", "other"), otherSized, "")
	c.view.Windows[0].FocusedBlockID = "b3"
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		x, y int
		text string
		st   render.Style
	}{
		{20, 0, "│", styleBorder},       // beside b2
		{20, 3, "┤", styleBorderActive}, // the line above b3 meets it
		{20, 5, "│", styleBorderActive}, // beside b3
		{20, 6, "┘", styleBorderActive}, // b3's corner
		{5, 6, "─", styleBorder},        // under b0
		{10, 6, "┴", styleBorderActive}, // b3's corner too
		{15, 6, "─", styleBorderActive}, // under b3
		{21, 0, "·", styleBorder},
		{30, 6, "·", styleBorder},
		{0, 7, "·", styleBorder},
		{39, 10, "·", styleBorder},
	} {
		got := f.At(tc.x, tc.y)
		if got.Text != tc.text || got.Style != tc.st {
			t.Errorf("(%d,%d) = %q %+v, want %q %+v", tc.x, tc.y, got.Text, got.Style, tc.text, tc.st)
		}
		// Only the dots are fill, whose width the renderer trusts.
		if got.Fill != (tc.text == "·") {
			t.Errorf("(%d,%d) %q: Fill %v", tc.x, tc.y, got.Text, got.Fill)
		}
	}
	solo, _ := outsideClient(t, 40, 12, soleView("other"), map[string][2]int{"b0": {20, 6}}, "")
	f, err = solo.frame()
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range [][2]int{{20, 0}, {20, 6}, {0, 6}} {
		if st := f.At(at[0], at[1]).Style; st != styleBorderActive {
			t.Errorf("one pane: (%d,%d) style %+v, want the active border's", at[0], at[1], st)
		}
	}
}

// When trex's pane area is exactly the other client's, or smaller, there
// is no outside: the frame is the one drawn with trex owning the panes.
func TestOutsideNoneAtFitOrLarger(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sizes map[string][2]int
	}{
		{"fit", map[string][2]int{"b0": {20, 9}, "b2": {19, 4}, "b3": {19, 4}}},
		{"larger", map[string][2]int{"b0": {30, 20}, "b2": {29, 10}, "b3": {29, 9}}},
		{"wider only", map[string][2]int{"b0": {30, 9}, "b2": {29, 4}, "b3": {29, 4}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other, _ := outsideClient(t, 40, 10, ownersView("other", "other", "other"), tc.sizes, "")
			mine, _ := outsideClient(t, 40, 10, ownersView("me", "me", "me"), tc.sizes, "")
			if other.lay.Outside() || other.lay.Area != mine.lay.Area {
				t.Fatalf("area %+v screen %+v, want %+v alone", other.lay.Area, other.lay.Screen, mine.lay.Area)
			}
			fo, err := other.frame()
			if err != nil {
				t.Fatal(err)
			}
			fm, err := mine.frame()
			if err != nil {
				t.Fatal(err)
			}
			if a, b := frameText(fo), frameText(fm); a != b {
				t.Errorf("other's frame\n%swant\n%s", a, b)
			}
		})
	}
}

// Shorter only in one direction and larger in the other: the window
// takes the pane area's width (laid out by its ratios there, each pane
// cut, as before) and the other client's height.
func TestOutsideWiderButShorter(t *testing.T) {
	c, _ := outsideClient(t, 40, 12, ownersView("other", "other", "other"),
		map[string][2]int{"b0": {30, 6}, "b2": {29, 3}, "b3": {29, 2}}, "")
	if want := (layout.Rect{W: 40, H: 6}); c.lay.Area != want || c.lay.Screen != (layout.Rect{W: 40, H: 11}) {
		t.Errorf("area %+v screen %+v, want %+v in 40x11", c.lay.Area, c.lay.Screen, want)
	}
}

// A window with a pane trex owns, or nobody does, is trex's size. One
// whose panes trex is taking is still the other client's until the view
// says they are trex's: they still show at its size.
func TestOutsideOnlyWhenOthersOwnAll(t *testing.T) {
	for _, tc := range []struct {
		name    string
		v       rex.View
		taking  bool
		outside bool
	}{
		{"one mine", ownersView("other", "me", "other"), false, false},
		{"one nobody's", ownersView("other", "", "other"), false, false},
		{"taking", ownersView("other", "other", "other"), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := outsideClient(t, 40, 12, tc.v, otherSized, "")
			if tc.taking {
				for b := range otherSized {
					c.pending[b] = pendingTake{owner: "other", at: time.Now()}
				}
				c.relayout()
			}
			if c.lay.Outside() != tc.outside {
				t.Errorf("outside %v (%+v in %+v), want %v", c.lay.Outside(), c.lay.Area, c.lay.Screen, tc.outside)
			}
		})
	}
	c, _ := outsideClient(t, 40, 12, ownersView("other", "other", "other"), map[string][2]int{"b0": {10, 6}, "b2": {9, 3}}, "")
	c.panes["b3"] = &paneState{}
	c.relayout()
	if c.lay.Outside() {
		t.Errorf("with b3's mirror not ready: outside %+v", c.lay.Area)
	}
}

// A take of the panes (a key under window-size latest) sizes them for
// trex's own layout, not for the other client's, which stays drawn until
// the view says the panes are trex's.
func TestOutsideTakeSizesForTrex(t *testing.T) {
	c, rec := outsideClient(t, 40, 12, ownersView("other", "other", "other"), otherSized, "")
	if !c.lay.Outside() {
		t.Fatal("no outside to start with")
	}
	c.claimWhy = claimUse
	c.applyView()
	if !c.lay.Outside() {
		t.Errorf("the take sent: no outside, though the panes still show at the other client's size")
	}
	var got []string
	for _, cl := range rec.sent() {
		if cl.Method == "com.superlogical.terminal.resize" {
			got = append(got, cl.Payload)
		}
	}
	want := `"args":{"columns":20,"rows":11}`
	if len(got) != 3 || !strings.Contains(strings.Join(got, " "), want) {
		t.Errorf("resizes %v, want each pane at trex's size, b0 with %s", got, want)
	}
	// The server refuses the take: nothing changes, the panes are still
	// the other client's.
	c.handleAsyncErr(&rex.CallError{Method: "session.own_block", Err: errors.New("refused")})
	if !c.lay.Outside() {
		t.Errorf("after a refused take: no outside")
	}
	// The view says the panes are trex's: the window is trex's size.
	v := ownersView("me", "me", "me")
	v.Revision = 11
	c.installView(&v)
	c.applyView()
	if c.lay.Outside() {
		t.Errorf("panes trex's: outside %+v", c.lay.Area)
	}
}

// A press or the wheel forwarded to a program in a pane right of
// another (b2, drawn at x=11 in the other client's 20x6 window) reaches
// it at the cell clicked, though forwarding it is use, which takes the
// panes (window-size latest).
func TestOutsideMouseCellAfterTake(t *testing.T) {
	setup := func(t *testing.T) (*Client, *fakeLink) {
		c, rec := outsideClient(t, 40, 12, ownersView("other", "other", "other"), otherSized, modeButton)
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		redraw(t, c)
		rec.calls = nil
		if r, _ := c.paneRect("b2"); r.X != 11 {
			t.Fatalf("b2 at %+v", r)
		}
		return c, rec
	}
	events := func(calls []call) []string {
		var out []string
		for _, cl := range calls {
			if cl.Method == "block.event" {
				out = append(out, cl.Payload)
			}
		}
		return out
	}
	took := func(calls []call) bool {
		for _, cl := range calls {
			if cl.Method == "session.own_block" {
				return true
			}
		}
		return false
	}
	t.Run("press, drag, release", func(t *testing.T) {
		c, rec := setup(t)
		mpressAt(c, 15, 1)
		mdrag(c, 16, 1)
		mreleaseAt(c, 16, 1)
		pump(c)
		calls := rec.sent()
		evs := events(calls)
		if !took(calls) {
			t.Errorf("no take: %v", calls)
		}
		if len(evs) != 3 || !strings.Contains(evs[0], `"x":4,"y":1`) || !strings.Contains(evs[1], `"x":5,"y":1`) || !strings.Contains(evs[2], `"x":5,"y":1`) {
			t.Errorf("events %v, want b2 at (4,1), (5,1), (5,1)", evs)
		}
	})
	t.Run("wheel", func(t *testing.T) {
		c, rec := setup(t)
		wheel(c, 15, 1, true)
		pump(c)
		calls := rec.sent()
		if evs := events(calls); !took(calls) || len(evs) == 0 || !strings.Contains(evs[0], `"x":4,"y":1`) {
			t.Errorf("wheel sent %v, want a take and b2 at (4,1)", calls)
		}
	})
}

// A mirror taking another size (the other client resized, or trex's
// take landed) lays the window out again.
func TestOutsideFollowsMirrorSize(t *testing.T) {
	c, _ := outsideClient(t, 40, 12, soleView("other"), map[string][2]int{"b0": {20, 6}}, "")
	if c.lay.Area != (layout.Rect{W: 20, H: 6}) {
		t.Fatalf("area %+v", c.lay.Area)
	}
	c.dirty = false
	c.handleChunk(chunk{block: "b0", data: fmt.Appendf(nil, resizeMsg, 30, 8)})
	if c.lay.Area != (layout.Rect{W: 30, H: 8}) || !c.dirty {
		t.Errorf("after 30x8: area %+v, dirty %v", c.lay.Area, c.dirty)
	}
	c.handleChunk(chunk{block: "b0", data: fmt.Appendf(nil, resizeMsg, 40, 11)})
	if c.lay.Outside() {
		t.Errorf("after 40x11: outside %+v", c.lay.Area)
	}
}

// A floating pane is laid out in the window, as fractions of it, so it
// stays inside it: a layer reaching past the window's edge is cut at it,
// and the outer border and the dots are drawn over nothing of it.
func TestOutsideFloatClipped(t *testing.T) {
	v := soleView("other")
	w := &v.Windows[0]
	w.Layers = append(w.Layers, rex.Layer{LayerID: "l9", Kind: "floating", Bounds: [4]float64{0.5, 0.5, 0.7, 0.8},
		Layout: &rex.Node{BlockID: "b9"}, Blocks: []rex.Block{{BlockID: "b9", Label: "fl", Owner: "other"}}})
	c, _ := outsideClient(t, 40, 12, v, map[string][2]int{"b0": {20, 6}, "b9": {8, 1}}, "")
	if len(c.lay.Floats) != 1 {
		t.Fatalf("floats %+v", c.lay.Floats)
	}
	if o := c.lay.Floats[0].Outer; o.X+o.W > 20 || o.Y+o.H > 6 {
		t.Errorf("float at %+v, past the 20x6 window", o)
	}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	checkOutsideGolden(t, "float", frameText(f))
}

// The mouse in the dots does nothing: no key fires there in tmux, so no
// pane is focused, no program gets the event and the wheel scrolls
// nothing. On the outer border it is a border, as in tmux: a click
// focuses the pane beside it (MouseDown1Border), a drag along it moves
// nothing, and a drag from where a line between panes meets it (┤) moves
// that line. window-size manual, so a click takes no pane and the
// window stays the other client's size.
func TestOutsideMouse(t *testing.T) {
	setup := func(t *testing.T) (*Client, *fakeLink) {
		c, rec := outsideClient(t, 40, 12, ownersView("other", "other", "other"), otherSized, modeButton)
		if _, err := c.opt.Set("window-size", "manual", true, options.Flags{}); err != nil {
			t.Fatal(err)
		}
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		redraw(t, c)
		rec.calls = nil
		return c, rec
	}
	t.Run("dots", func(t *testing.T) {
		c, rec := setup(t)
		for _, at := range [][2]int{{30, 2}, {30, 6}, {5, 9}, {39, 10}} {
			click(c, at[0], at[1], left, 0)
			mpressAt(c, at[0], at[1])
			mdrag(c, at[0]-3, at[1])
			mreleaseAt(c, at[0]-3, at[1])
			wheel(c, at[0], at[1], true)
			wheel(c, at[0], at[1], false)
			pump(c)
			if calls := rec.sent(); len(calls) != 0 {
				t.Errorf("at %v: sent %v", at, calls)
			}
			if c.paneModes["b0"] != nil || c.view.Windows[0].FocusedBlockID != "b0" {
				t.Errorf("at %v: a mode or a focus change", at)
			}
		}
	})
	t.Run("border click", func(t *testing.T) {
		for _, tc := range []struct {
			at    [2]int
			block string
		}{
			{[2]int{20, 1}, "b2"}, // right of b2
			{[2]int{20, 5}, "b3"}, // right of b3
			{[2]int{20, 6}, "b3"}, // the corner, below b3
			{[2]int{4, 6}, "b0"},  // below b0
			{[2]int{10, 6}, "b0"}, // ┴, below b0's right edge
		} {
			c, rec := setup(t)
			c.view.Windows[0].FocusedBlockID = "b2" // another pane than the one clicked
			if tc.block == "b2" {
				c.view.Windows[0].FocusedBlockID = "b0"
			}
			click(c, tc.at[0], tc.at[1], left, 0)
			pump(c)
			checkCalls(t, fmt.Sprint(tc.at), rec.sent(), focusCall(tc.block))
		}
	})
	t.Run("border drag", func(t *testing.T) {
		c, rec := setup(t)
		mpressAt(c, 20, 1)
		mdrag(c, 25, 1)
		mreleaseAt(c, 25, 2)
		pump(c)
		if got := resizes(t, rec.sent()); len(got) != 0 {
			t.Errorf("a drag along the outer border sent %+v", got)
		}
		c, rec = setup(t)
		mpressAt(c, 15, 6)
		mdrag(c, 15, 8)
		mreleaseAt(c, 15, 8)
		pump(c)
		if got := resizes(t, rec.sent()); len(got) != 0 {
			t.Errorf("a drag along the bottom border sent %+v", got)
		}
	})
	t.Run("junction drag", func(t *testing.T) {
		c, rec := setup(t)
		lines := c.lay.FindBorders(20, 3, nil)
		if len(lines) != 1 || lines[0].Before != "b2" || lines[0].After != "b3" {
			t.Fatalf("┤ picks up %+v, want b2/b3's line", lines)
		}
		want := wantResizes(c.lay.DragRatios(lines, 0, 1, nil))
		mpressAt(c, 20, 3)
		mdrag(c, 20, 4)
		pump(c)
		if got := resizes(t, rec.sent()); !sameResizes(got, want) || len(want) != 1 {
			t.Errorf("a drag from ┤ sent %+v, want %+v", got, want)
		}
		mreleaseAt(c, 20, 4)
	})
}

// Copy mode draws in its pane as ever, the zoomed pane fills the window
// at the other client's size of it, and an overlay (the pane numbers)
// draws over the window and leaves the dots.
func TestOutsideWithModes(t *testing.T) {
	t.Run("copy-mode", func(t *testing.T) {
		c, _ := outsideClient(t, 40, 12, ownersView("other", "other", "other"), otherSized, "")
		if err := runCmd(c, SrcKey, "copy-mode"); err != nil {
			t.Fatal(err)
		}
		f, err := c.frame()
		if err != nil {
			t.Fatal(err)
		}
		checkOutsideGolden(t, "copy-mode", frameText(f))
	})
	t.Run("zoomed", func(t *testing.T) {
		v := ownersView("other", "other", "other")
		v.Windows[0].TiledZoomedBlockID, v.Windows[0].ZoomedBlockID, v.Windows[0].FocusedBlockID = "b2", "b2", "b2"
		c, _ := outsideClient(t, 40, 12, v, map[string][2]int{"b0": {10, 6}, "b2": {20, 6}, "b3": {9, 2}}, "")
		f, err := c.frame()
		if err != nil {
			t.Fatal(err)
		}
		checkOutsideGolden(t, "zoomed", frameText(f))
	})
	t.Run("display-panes", func(t *testing.T) {
		c, _ := outsideClient(t, 40, 12, ownersView("other", "other", "other"), otherSized, "")
		if err := runCmd(c, SrcKey, "display-panes"); err != nil {
			t.Fatal(err)
		}
		f, err := c.frame()
		if err != nil {
			t.Fatal(err)
		}
		checkOutsideGolden(t, "display-panes", frameText(f))
	})
}

// twoWindows is ownersView's w0 (owned by other) and w1 holding b1 alone
// (owned by other), with the session's active window active.
func twoWindows(active string) rex.View {
	v := ownersView("other", "other", "other")
	v.ActiveWindowID = active
	v.Windows = append(v.Windows, rex.Window{WindowID: "w1", Label: "two", FocusedBlockID: "b1", Layers: []rex.Layer{{
		Kind: "tiled", Layout: &rex.Node{BlockID: "b1"}, Blocks: []rex.Block{{BlockID: "b1", Owner: "other"}},
	}}})
	return v
}

// The outside area is trex's own window's (c.win), not the session's
// active window's: each window's size comes from its own panes, and
// another client switching the session's window changes neither what
// trex lays out nor its size.
func TestOutsideOwnWindow(t *testing.T) {
	sizes := map[string][2]int{"b0": {10, 6}, "b2": {9, 3}, "b3": {9, 2}, "b1": {30, 8}}
	c, _ := outsideClient(t, 40, 12, twoWindows("w0"), sizes, "")
	if c.win != "w0" || c.layWin != "w0" || c.lay.Area != (layout.Rect{W: 20, H: 6}) {
		t.Fatalf("start: win %s, laid out %s at %+v, want w0 at 20x6", c.win, c.layWin, c.lay.Area)
	}
	// Another client switches the session to w1.
	v := twoWindows("w1")
	v.Revision = 11
	c.installView(&v)
	c.applyView()
	if c.win != "w0" || c.layWin != "w0" || c.lay.Area != (layout.Rect{W: 20, H: 6}) || !c.lay.Outside() {
		t.Errorf("session on w1: win %s, laid out %s at %+v, want w0 at 20x6 still", c.win, c.layWin, c.lay.Area)
	}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	checkOutsideGolden(t, "own-window", frameText(f))

	// trex on w1 while the session shows w0: w1's own size, from b1.
	c, rec := outsideClient(t, 40, 12, twoWindows("w0"), sizes, "")
	c.win = "w1"
	c.applyView()
	if c.layWin != "w1" || c.lay.Area != (layout.Rect{W: 30, H: 8}) {
		t.Errorf("trex on w1: laid out %s at %+v, want w1 at 30x8", c.layWin, c.lay.Area)
	}
	// b1's mirror resized by the other client: trex's window follows;
	// a resize of a pane of the session's window (b0) changes nothing.
	c.handleChunk(chunk{block: "b0", data: fmt.Appendf(nil, resizeMsg, 12, 6)})
	if c.lay.Area != (layout.Rect{W: 30, H: 8}) {
		t.Errorf("after b0 resized: %+v, want 30x8", c.lay.Area)
	}
	c.handleChunk(chunk{block: "b1", data: fmt.Appendf(nil, resizeMsg, 25, 7)})
	if c.lay.Area != (layout.Rect{W: 25, H: 7}) {
		t.Errorf("after b1 resized: %+v, want 25x7", c.lay.Area)
	}
	// A use of trex on w1 takes b1 alone, sized for trex.
	c.claimWhy = claimUse
	rec.calls = nil
	c.applyView()
	calls := rec.sent()
	if len(calls) != 2 || calls[0] != take("b1") || !isResize(calls[1], "b1") || !strings.Contains(calls[1].Payload, `"columns":40,"rows":11`) {
		t.Errorf("take sent %v, want b1 taken and sized 40x11", calls)
	}
}

// manualOutside is outsideClient under window-size manual, so commands
// and clicks take no pane and the window stays the other client's size.
func manualOutside(t *testing.T, v rex.View, sizes map[string][2]int) (*Client, *fakeLink) {
	t.Helper()
	c, rec := outsideClient(t, 40, 12, v, sizes, "")
	if _, err := c.opt.Set("window-size", "manual", true, options.Flags{}); err != nil {
		t.Fatal(err)
	}
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	redraw(t, c)
	rec.calls = nil
	return c, rec
}

// floatOutside is soleView with a floating layer l9 (b9) at bounds.
func floatOutside(bounds [4]float64) rex.View {
	v := soleView("other")
	w := &v.Windows[0]
	w.Layers = append(w.Layers, rex.Layer{LayerID: "l9", Kind: "floating", Bounds: bounds,
		Layout: &rex.Node{BlockID: "b9"}, Blocks: []rex.Block{{BlockID: "b9", Label: "fl", Owner: "other"}}})
	return v
}

// sentBounds is the bounds of the first call of method in calls.
func sentBounds(t *testing.T, calls []call, method string) ([4]float64, bool) {
	t.Helper()
	for _, cl := range calls {
		if cl.Method != method {
			continue
		}
		var p struct {
			Bounds [4]float64 `json:"bounds"`
		}
		if err := json.Unmarshal([]byte(cl.Payload), &p); err != nil {
			t.Fatal(err)
		}
		return p.Bounds, true
	}
	return [4]float64{}, false
}

// Floating panes' geometry is the window's as laid out, the other
// client's 20x6, not trex's pane area: a drag of a box's edge moves it a
// cell of that window (and stops at its edge, out of the dots), and
// new-pane's sizes and its fit are measured in it.
func TestOutsideFloatGeometry(t *testing.T) {
	small := layout.Rect{W: 20, H: 6}
	t.Run("drag edge", func(t *testing.T) {
		c, rec := manualOutside(t, floatOutside([4]float64{0.25, 0, 0.5, 0.5}), map[string][2]int{"b0": {20, 6}, "b9": {8, 1}})
		o := c.lay.Floats[0].Outer
		if o != (layout.Rect{X: 5, Y: 0, W: 10, H: 3}) {
			t.Fatalf("float at %+v", o)
		}
		gesture(c, 0, o.X+o.W-1, 1, [2]int{o.X + o.W, 1})
		b, ok := sentBounds(t, rec.calls, "session.resize_layer")
		if got := layout.Cells(b, small); !ok || got != (layout.Rect{X: 5, Y: 0, W: 11, H: 3}) {
			t.Errorf("one column right: %v (%v) is %+v in the window, want 11x3 at 5,0", b, ok, got)
		}
	})
	t.Run("drag into the dots", func(t *testing.T) {
		c, rec := manualOutside(t, floatOutside([4]float64{0.25, 0, 0.5, 0.5}), map[string][2]int{"b0": {20, 6}, "b9": {8, 1}})
		o := c.lay.Floats[0].Outer
		gesture(c, 0, o.X+o.W-1, 1, [2]int{35, 9})
		b, ok := sentBounds(t, rec.calls, "session.resize_layer")
		// The right edge, grabbed, stops at the window's, flush with it.
		if math.Abs(b[0]+b[2]-1) > 1e-9 || !ok {
			t.Errorf("dragged into the dots: %v (%v), want the right edge flush with the window's", b, ok)
		}
	})
	t.Run("new-pane sizes", func(t *testing.T) {
		c, rec := manualOutside(t, soleView("other"), map[string][2]int{"b0": {20, 6}})
		if err := runCmd(c, SrcKey, "new-pane -x 50% -y 50%"); err != nil {
			t.Fatal(err)
		}
		pump(c)
		b, ok := sentBounds(t, rec.sent(), "session.new_layer")
		if got := layout.Cells(b, small); !ok || got.W != 10 || got.H != 3 {
			t.Errorf("new-pane -x 50%% -y 50%%: %v is %+v, want 10x3 in the 20x6 window", b, got)
		}
	})
	t.Run("fits", func(t *testing.T) {
		c, _ := manualOutside(t, soleView("other"), map[string][2]int{"b0": {20, 6}})
		err := runCmd(c, SrcKey, "new-pane -x 15 -y 3 -X 10 -Y 0")
		if err == nil || !strings.Contains(err.Error(), "(20x6)") {
			t.Errorf("a 15-wide box at x=10 in the 20-wide window: %v, want refused", err)
		}
		if err := runCmd(c, SrcKey, "new-pane -x 10 -y 3 -X 10 -Y 0"); err != nil {
			t.Errorf("a box flush with the window's right edge: %v", err)
		}
	})
}

// resize-pane -x counts cells of the window as laid out.
func TestOutsideResizePane(t *testing.T) {
	c, rec := manualOutside(t, ownersView("other", "other", "other"), otherSized)
	b, ok := c.lay.FindBorder(10, 0)
	if !ok {
		t.Fatal("no b0 | b2 border")
	}
	if err := runCmd(c, SrcKey, "resize-pane -t :.0 -x 5"); err != nil {
		t.Fatal(err)
	}
	pump(c)
	got := resizes(t, rec.sent())
	if len(got) != 1 || b.Cells(got[0].Ratio) != 5 {
		t.Errorf("resize-pane -x 5: %+v, want a ratio giving b0 5 columns of the 20-wide window", got)
	}
}

// sentSizes maps each block resized in calls to its size.
func sentSizes(t *testing.T, calls []call) map[string][2]int {
	t.Helper()
	out := map[string][2]int{}
	for _, cl := range calls {
		if cl.Method != "com.superlogical.terminal.resize" {
			continue
		}
		var p struct {
			Block string `json:"block_id"`
			Args  struct {
				C int `json:"columns"`
				R int `json:"rows"`
			} `json:"args"`
		}
		if err := json.Unmarshal([]byte(cl.Payload), &p); err != nil {
			t.Fatal(err)
		}
		out[p.Block] = [2]int{p.Args.C, p.Args.R}
	}
	return out
}

// While a take is pending, the window is drawn at the size it had when
// the take was sent, though the server resizes a pane's mirror before
// its view comes: no layout mixing new and old sizes. The view saying the
// panes are trex's ends it; so does a refusal, after which the size is
// found again from the mirrors as they are.
func TestOutsideTakeHoldsLayout(t *testing.T) {
	start := func(t *testing.T) (*Client, map[string][2]int, *layout.Result) {
		c, rec := outsideClient(t, 40, 12, ownersView("other", "other", "other"), otherSized, "")
		before := *c.lay
		c.claimWhy = claimUse
		c.applyView()
		sz := sentSizes(t, rec.sent())
		if sz["b0"] != [2]int{20, 11} {
			t.Fatalf("take sized b0 %v, want 20x11", sz["b0"])
		}
		c.handleChunk(chunk{block: "b0", data: fmt.Appendf(nil, resizeMsg, sz["b0"][0], sz["b0"][1])})
		if !c.lay.Equal(&before) {
			t.Fatalf("b0 resized before the view: area %+v, want the 20x6 window still", c.lay.Area)
		}
		if _, err := c.frame(); err != nil { // b0's 20x11 mirror cut to its 10x6 place
			t.Fatal(err)
		}
		return c, sz, &before
	}
	t.Run("view", func(t *testing.T) {
		c, _, _ := start(t)
		v := ownersView("me", "me", "me")
		v.Revision = 11
		c.installView(&v)
		c.applyView()
		if c.lay.Outside() || c.lay.Area != (layout.Rect{W: 40, H: 11}) {
			t.Errorf("panes trex's: area %+v screen %+v, want 40x11 alone", c.lay.Area, c.lay.Screen)
		}
	})
	t.Run("refused", func(t *testing.T) {
		c, _, _ := start(t)
		c.handleAsyncErr(&rex.CallError{Method: "session.own_block", Err: errors.New("refused")})
		// b0 20x11 now, b2 9x3, b3 9x2: 30x11, wider than the pane area
		// is tall: laid out at 30x11 with dots right of it.
		if c.lay.Area != (layout.Rect{W: 30, H: 11}) {
			t.Errorf("after the refusal: area %+v, want the mirrors' 30x11", c.lay.Area)
		}
		if _, err := c.frame(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("timed out", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, _, before := start(t)
			time.Sleep(claimTimeout + time.Millisecond)
			synctest.Wait()
			pump(c)
			if c.lay.Equal(before) || c.lay.Area != (layout.Rect{W: 30, H: 11}) {
				t.Errorf("after the take timed out: area %+v, want the mirrors' 30x11", c.lay.Area)
			}
		})
	})
}

// Under window-size latest a command run from a key takes the panes, so
// the window takes trex's size: its counts are cells of that, as tmux
// has resized the window when the command runs. (Under manual they are
// the window's as drawn: TestOutsideResizePane, TestOutsideFloatGeometry.)
func TestOutsideCommandCountsLatest(t *testing.T) {
	t.Run("resize-pane", func(t *testing.T) {
		c, rec := outsideClient(t, 40, 12, ownersView("other", "other", "other"), otherSized, "")
		if err := runCmd(c, SrcKey, "resize-pane -t :.0 -x 5"); err != nil {
			t.Fatal(err)
		}
		pump(c)
		got := resizes(t, rec.sent())
		full := layout.ComputeWindow(c.activeWindow(), c.paneArea())
		b, ok := full.FindBorder(full.Panes[0].Rect.W, 0)
		if !ok || len(got) != 1 || b.Cells(got[0].Ratio) != 5 {
			t.Errorf("resize-pane -x 5: %+v, want b0 5 columns of trex's 40-wide window", got)
		}
	})
	t.Run("new-pane fits", func(t *testing.T) {
		c, rec := outsideClient(t, 40, 12, soleView("other"), map[string][2]int{"b0": {20, 6}}, "")
		if err := runCmd(c, SrcKey, "new-pane -x 15 -y 3 -X 10 -Y 0"); err != nil {
			t.Fatalf("a 15x3 box at 10,0, the window taking trex's 40x11: %v", err)
		}
		pump(c)
		b, ok := sentBounds(t, rec.sent(), "session.new_layer")
		if got := layout.Cells(b, layout.Rect{W: 40, H: 11}); !ok || got != (layout.Rect{X: 10, Y: 0, W: 15, H: 3}) {
			t.Errorf("new-pane: %v is %+v in trex's window, want 15x3 at 10,0", b, got)
		}
	})
}
