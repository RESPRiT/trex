package client

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// ctlClient is floatClient at 100x14 with float A's box outer cells wide
// at column 2 of the top row, titled title, B moved below it, the mouse
// on and pane-border-status set to status (if not "").
func ctlClient(t *testing.T, outer int, title, status, setup string, edit func(v *rex.View)) (*Client, *fakeLink, layout.Float) {
	t.Helper()
	c, rec := floatClient(t, 100, 14, func(v *rex.View) {
		a := viewLayerOf(v, blkA)
		a.Bounds = [4]float64{0.02, 0, float64(outer) / 100, 0.5}
		for i := range a.Blocks {
			a.Blocks[i].Label = title
		}
		viewLayerOf(v, blkB1).Bounds = [4]float64{0.6, 0.6, 0.3, 0.3}
		if edit != nil {
			edit(v)
		}
	}, setup)
	c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
	if status != "" {
		if err := runCmd(c, SrcPrompt, "set -g pane-border-status "+status); err != nil {
			t.Fatal(err)
		}
	}
	rec.calls = nil
	redraw(t, c)
	var a layout.Float
	for _, f := range c.lay.Floats {
		if f.LayerID == viewLayerOf(c.view, blkA).LayerID {
			a = f
		}
	}
	if a.Outer.X != 2 || a.Outer.Y != 0 || a.Outer.W != outer {
		t.Fatalf("A's box %+v, want %d wide at 2,0", a.Outer, outer)
	}
	return c, rec, a
}

// boxRow is row y of f across box o.
func boxRow(f *render.Frame, o layout.Rect, y int) string {
	return string([]rune(rowText(f, y))[o.X : o.X+o.W])
}

// A floating pane's status line, as tmux 3.8 draws it at each width
// (captured with pane-border-status top-floating, the pane numbered 1
// there, 2 here): number and title first, cut on the right, the controls
// keeping their right end in what is left; nothing past the corners.
func TestBoxStatusWidths(t *testing.T) {
	for _, tc := range []struct {
		outer int
		title string
		want  string
	}{
		{40, "title1", `┌──2 "title1"─────────────────[t][z][x]┐`},
		{30, "title1", `┌──2 "title1"───────[t][z][x]┐`},
		{20, "title1", `┌──2 "title1"[z][x]┐`},
		{16, "title1", `┌──2 "title1"x]┐`},
		{14, "title1", `┌──2 "title1"┐`},
		{13, "title1", `┌──2 "title1┐`},
		{12, "title1", `┌──2 "title┐`},
		{9, "title1", `┌──2 "ti┐`},
		{7, "title1", `┌──2 "┐`},
		{6, "title1", `┌──2 ┐`},
		{5, "title1", `┌──2┐`},
		{4, "title1", `┌──┐`},
		{3, "title1", `┌─┐`},
		{19, "fa", `┌──2 "fa"[t][z][x]┐`},
		{20, "fa", `┌──2 "fa"─[t][z][x]┐`},
		{16, "fab", `┌──2 "fab"z][x]┐`},
		{16, "fa", `┌──2 "fa"[z][x]┐`},
		{12, "", `┌──2 ""][x]┐`},
	} {
		c, _, a := ctlClient(t, tc.outer, tc.title, "top-floating", "", nil)
		f, err := c.frame()
		if err != nil {
			t.Fatal(err)
		}
		if got := boxRow(f, a.Outer, 0); got != tc.want {
			t.Errorf("%d wide, %q: top edge %q, want %q", tc.outer, tc.title, got, tc.want)
		}
		if tc.outer >= 7 {
			// A holds the focus: its number is reversed, the rest in the
			// active border style.
			if got := f.At(5, 0); got.Style != (render.Style{Fg: styleBorderActive.Fg, Attrs: render.AttrInverse}) {
				t.Errorf("%d wide: number %+v, want reversed in the active style", tc.outer, got)
			}
			if got := f.At(a.Outer.X+a.Outer.W-2, 0); got.Style != styleBorderActive {
				t.Errorf("%d wide: last cell %+v, want the active style", tc.outer, got)
			}
		}
	}
}

// The line goes where pane-border-status says: off keeps trex's label;
// top and top-floating the top edge; bottom and bottom-floating the
// bottom edge, the top edge then bare. With the mouse off there are no
// controls. A box not holding the focus has its number plain, in the
// plain style.
func TestBoxStatusPlaces(t *testing.T) {
	const top = `┌──2 "title1"─────────────────[t][z][x]┐`
	const bottom = `└──2 "title1"─────────────────[t][z][x]┘`
	bare := "┌" + strings.Repeat("─", 38) + "┐"
	for _, tc := range []struct {
		status, top, bottom string
	}{
		{"off", "┌─ title1 " + strings.Repeat("─", 29) + "┐", "└" + strings.Repeat("─", 38) + "┘"},
		{"top", top, "└" + strings.Repeat("─", 38) + "┘"},
		{"top-floating", top, "└" + strings.Repeat("─", 38) + "┘"},
		{"bottom", bare, bottom},
		{"bottom-floating", bare, bottom},
	} {
		c, _, a := ctlClient(t, 40, "title1", tc.status, "", nil)
		f, err := c.frame()
		if err != nil {
			t.Fatal(err)
		}
		if got := boxRow(f, a.Outer, 0); got != tc.top {
			t.Errorf("%s: top edge %q, want %q", tc.status, got, tc.top)
		}
		if got := boxRow(f, a.Outer, a.Outer.H-1); got != tc.bottom {
			t.Errorf("%s: bottom edge %q, want %q", tc.status, got, tc.bottom)
		}
		if tc.status == "off" && len(c.mouse.ctls) != 0 {
			t.Errorf("off: controls recorded %+v", c.mouse.ctls)
		}
		// top and bottom would give tiled panes a line too: said once.
		if said := strings.Contains(c.message, "floating panes only"); said != (tc.status == "top" || tc.status == "bottom") {
			t.Errorf("%s: message %q", tc.status, c.message)
		}
	}

	c, _, a := ctlClient(t, 40, "title1", "top", "", nil)
	c.mouseReporting = false
	f, _ := c.frame()
	if got, want := boxRow(f, a.Outer, 0), `┌──2 "title1"──────────────────────────┐`; got != want {
		t.Errorf("mouse off: top edge %q, want %q", got, want)
	}
	if len(c.mouse.ctls) != 0 {
		t.Errorf("mouse off: controls recorded %+v", c.mouse.ctls)
	}

	c, _, a = ctlClient(t, 40, "title1", "top", "", func(v *rex.View) { v.Windows[0].FocusedBlockID = blkL })
	f, _ = c.frame()
	if got := f.At(5, 0); got.Text != "2" || got.Style != styleBorder {
		t.Errorf("A not focused: number %+v, want 2 in the plain style", got)
	}
}

// Each cell of a control drawn, whole or cut, is that control, for the
// box's pane; the cells around them are the box, as before; nothing is
// recorded where nothing is drawn.
func TestBoxControlHit(t *testing.T) {
	c, _, a := ctlClient(t, 40, "title1", "top-floating", "", nil)
	r := a.Outer.X + a.Outer.W - 1 // the right corner
	box := hit{Kind: hitBorder, Block: blkA, Window: -1, Float: true}
	ctl := func(n int) hit { h := box; h.Control = n; return h }
	for _, tc := range []struct {
		x    int
		want hit
	}{
		{r - 10, box}, {r - 9, ctl(7)}, {r - 7, ctl(7)}, {r - 6, ctl(8)}, {r - 4, ctl(8)},
		{r - 3, ctl(9)}, {r - 1, ctl(9)}, {r, box}, {a.Outer.X + 3, box},
	} {
		if got := c.hit(tc.x, 0); got != tc.want {
			t.Errorf("hit(%d, 0) = %+v, want %+v", tc.x, got, tc.want)
		}
	}
	if got := c.hit(r-4, a.Outer.H-1); got != box {
		t.Errorf("bottom edge under the controls: %+v, want the box", got)
	}

	// Cut: "fab" leaves z][x]: z and its ] are the zoom control.
	c, _, a = ctlClient(t, 16, "fab", "top-floating", "", nil)
	r = a.Outer.X + a.Outer.W - 1
	for x, want := range map[int]hit{r - 6: box, r - 5: ctl(8), r - 4: ctl(8), r - 3: ctl(9), r - 1: ctl(9)} {
		if got := c.hit(x, 0); got != want {
			t.Errorf("cut: hit(%d, 0) = %+v, want %+v", x, got, want)
		}
	}

	// A zoomed float covers the window with no box: no controls.
	c, _, _ = ctlClient(t, 40, "title1", "top-floating", "", nil)
	c.view.Windows[0].ZoomedBlockID = blkA
	c.applyView()
	redraw(t, c)
	if len(c.mouse.ctls) != 0 {
		t.Errorf("zoomed: controls recorded %+v", c.mouse.ctls)
	}
	if got := c.hit(r-4, 0); got.Kind != hitPane || got.Control != 0 {
		t.Errorf("zoomed: hit %+v, want the pane", got)
	}
}

// ctlCalls are calls' methods, without the claims and sizes a take sends.
func ctlCalls(calls []call) []string {
	var m []string
	for _, cl := range calls {
		switch cl.Method {
		case "session.own_block", "com.superlogical.terminal.resize":
		default:
			m = append(m, cl.Method+" "+cl.Payload)
		}
	}
	return m
}

// A click on a control runs its command for the box's pane and nothing
// else: no focus or raise (select-pane), no drag of the box, nothing to
// the program (which asked for the mouse), whichever pane is focused.
// Zoom zooms the box's pane, tile joins it to the layout, and kill asks
// first (y kills it, another key doesn't).
func TestBoxControlClick(t *testing.T) {
	type tc struct {
		name, focus string
		ctl         int // offset left of the right corner
		want        []string
	}
	zoomA := `session.zoom_block {"block_id":"` + blkA + `","session_id":"sess","zoom":true}`
	for _, tc := range []tc{
		{"zoom, A focused", blkA, 5, []string{`session.zoom_block {"session_id":"sess","window_id":"window:01a22445-182d-75dc-866c-3b21c17ab5d9"}`}},
		{"zoom, L focused", blkL, 5, []string{zoomA}},
		{"tile, L focused", blkL, 8, []string{`session.move_block {"anchor_block_id":"` + blkL + `","block_id":"` + blkA + `","direction":"vertical","session_id":"sess","side":"after"}`}},
		{"tile, A focused", blkA, 8, []string{`session.move_block {"anchor_block_id":"` + blkL + `","block_id":"` + blkA + `","direction":"vertical","session_id":"sess","side":"after"}`}},
		{"kill asks", blkL, 2, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec, a := ctlClient(t, 40, "title1", "top-floating", modeButton, func(v *rex.View) { v.Windows[0].FocusedBlockID = tc.focus })
			c.track.panes[c.view.Windows[0].WindowID] = []string{blkL}
			x := a.Outer.X + a.Outer.W - 1 - tc.ctl
			// A drag from the control moves nothing.
			mpressAt(c, x, 0)
			mdrag(c, x+3, 2)
			mdrag(c, x+5, 3)
			mreleaseAt(c, x+5, 3)
			got := ctlCalls(rec.calls)
			if !slices.Equal(got, tc.want) {
				t.Errorf("calls %v, want %v", got, tc.want)
			}
			if tc.ctl != 2 {
				return
			}
			p, ok := c.overlay.(*Prompt)
			if !ok {
				t.Fatalf("no prompt: overlay %T", c.overlay)
			}
			if got := p.opts.Fields[0].Label; got != "Kill pane 2? (y/n) " {
				t.Errorf("prompt %q", got)
			}
			press(c, "y")
			if got, want := ctlCalls(rec.calls), []string{`block.close {"block_id":"` + blkA + `","session_id":"sess","undoable":true}`}; !slices.Equal(got, want) {
				t.Errorf("after y: %v, want %v", got, want)
			}
		})
	}

	// n cancels.
	c, rec, a := ctlClient(t, 40, "title1", "top-floating", "", nil)
	click(c, a.Outer.X+a.Outer.W-3, 0, left, 0)
	press(c, "n")
	if got := ctlCalls(rec.calls); len(got) != 0 || c.overlay != nil {
		t.Errorf("n: calls %v, overlay %T", got, c.overlay)
	}
}

// A click beside the controls, or on the box's other edge, does what it
// does with no status line: the controls change only their own cells.
// Other buttons on a control, the wheel and motion without a button over
// one, do nothing.
func TestBoxControlNeighbours(t *testing.T) {
	r := 2 + 40 - 1
	for _, at := range [][2]int{{r - 10, 0}, {r, 0}, {5, 0}, {r - 4, 5}} {
		var calls [2][]string
		for i, status := range []string{"off", "top-floating"} {
			c, rec, _ := ctlClient(t, 40, "title1", status, modeButton, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkL })
			click(c, at[0], at[1], left, 0)
			calls[i] = ctlCalls(rec.calls)
		}
		if !slices.Equal(calls[0], calls[1]) || len(calls[0]) == 0 {
			t.Errorf("at %v: calls with the controls %v, without %v", at, calls[1], calls[0])
		}
	}
	c, rec, _ := ctlClient(t, 40, "title1", "top-floating", modeButton, func(v *rex.View) { v.Windows[0].FocusedBlockID = blkL })
	for _, x := range []int{r - 9, r - 5, r - 2} {
		click(c, x, 0, right, 0)
		click(c, x, 0, uv.MouseMiddle, 0)
		c.handleInput(uv.MouseMotionEvent{X: x, Y: 0})
		c.handleInput(uv.MouseMotionEvent{X: x - 1, Y: 0})
		c.handleInput(uv.MouseWheelEvent{X: x, Y: 0, Button: uv.MouseWheelUp})
	}
	if got := ctlCalls(rec.calls); len(got) != 0 {
		t.Errorf("other buttons, hover, wheel: %v", got)
	}
}

// panePos agrees with paneOrder for every block.
func TestPanePos(t *testing.T) {
	v := floatView(t)
	w := &v.Windows[0]
	// A layer made later but listed first, and one without a layout.
	w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:00", Kind: "floating", Blocks: []rex.Block{{BlockID: "x1"}, {BlockID: "x2"}}})
	order := paneOrder(w)
	for i, b := range order {
		if got := panePos(w, b); got != i {
			t.Errorf("%s: panePos %d, want %d (%v)", b, got, i, order)
		}
	}
	if got := panePos(w, "nosuch"); got != -1 {
		t.Errorf("nosuch: %d", got)
	}
}

// Drawing the status lines allocates nothing once their titles are
// known.
func TestBoxStatusAllocs(t *testing.T) {
	c, _, _ := ctlClient(t, 40, "title1", "top-floating", "", nil)
	bs := c.frameBorders()
	f := render.NewFrame(c.w, c.h)
	win := c.activeWindow()
	n := testing.AllocsPerRun(100, func() {
		c.mouse.ctls = c.mouse.ctls[:0]
		for fi, fl := range c.lay.Floats {
			c.drawBoxStatus(f, fi, fl.Outer, fl.Outer.Y, win, blkA, "title1", bs.active)
		}
	})
	if n != 0 {
		t.Errorf("%v allocations a frame", n)
	}
}

// A box's status line under floats in front of it, as tmux 3.8 draws it
// and takes clicks (measured: A 30x6 at 4,4 in a 100x30 client, the
// covers in front of it in order, A's number 1 there, 2 here): covers
// over the right corner end the line where the covered stretch reaching
// the corner begins; covers over only the left end or the middle leave
// the line where it is. line is tmux's row, of which the cells A's box
// shows are compared; hits, where given, is tmux's answer to a click on
// each column (a: A's box, t z x: A's controls, b: a cover, .: a tiled
// pane).
func TestBoxStatusCovered(t *testing.T) {
	type cover [4]int // x, y, w, h in cells
	for _, tc := range []struct {
		bottom bool
		covers []cover
		line   string
		hits   string
	}{
		{false, []cover{{30, 2, 20, 4}}, `    ┌──1 "AAA"───────[t][z][x]│                  │`, `....aaaaaaaaaaaaaaaaatttzzzxxxbbbbbbbbbbbbbbbbbbbb`},
		{false, []cover{{27, 2, 20, 4}}, `    ┌──1 "AAA"────[t][z][x]│                  │   `, `....aaaaaaaaaaaaaatttzzzxxxbbbbbbbbbbbbbbbbbbbb...`},
		{false, []cover{{24, 2, 20, 4}}, `    ┌──1 "AAA"─[t][z][x]│                  │      `, `....aaaaaaaaaaatttzzzxxxbbbbbbbbbbbbbbbbbbbb......`},
		{false, []cover{{18, 2, 20, 4}}, `    ┌──1 "AAA"][x]│                  │            `, `....aaaaaaaaaazxxxbbbbbbbbbbbbbbbbbbbb............`},
		{false, []cover{{12, 2, 30, 4}}, `    ┌──1 "AA│                            │        `, `....aaaaaaaabbbbbbbbbbbbbbbbbbbbbbbbbbbbbb........`},
		{false, []cover{{0, 2, 8, 4}}, `│$     │ "AAA"──────────[t][z][x]┐                `, `bbbbbbbbaaaaaaaaaaaaaaaatttzzzxxxa................`},
		{false, []cover{{0, 2, 12, 4}}, `│          │A"──────────[t][z][x]┐                `, `bbbbbbbbbbbbaaaaaaaaaaaatttzzzxxxa................`},
		{false, []cover{{20, 2, 6, 4}}, `    ┌──1 "AAA"──────│    │][z][x]┐                `, `....aaaaaaaaaaaaaaaabbbbbbtzzzxxxa................`},
		{false, []cover{{30, 8, 20, 4}}, `    ┌──1 "AAA"──────────[t][z][x]┐                `, `....aaaaaaaaaaaaaaaaaaaatttzzzxxxa................`},
		{true, []cover{{30, 8, 20, 4}}, `    └──1 "AAA"───────[t][z][x]│sh-3.2$           │`, `....aaaaaaaaaaaaaaaaatttzzzxxxbbbbbbbbbbbbbbbbbbbb`},
		{true, []cover{{24, 8, 20, 4}}, `    └──1 "AAA"─[t][z][x]│sh-3.2$           │      `, `....aaaaaaaaaaatttzzzxxxbbbbbbbbbbbbbbbbbbbb......`},
		{true, []cover{{20, 8, 6, 4}}, `    └──1 "AAA"──────│.2$ │][z][x]┘                `, `....aaaaaaaaaaaaaaaabbbbbbtzzzxxxa................`},
		{true, []cover{{30, 2, 20, 4}}, `    └──1 "AAA"──────────[t][z][x]┘                `, `....aaaaaaaaaaaaaaaaaaaatttzzzxxxa................`},
		// Several covers (measured with this repository's own tmux runs).
		{false, []cover{{24, 2, 6, 4}, {30, 2, 20, 4}}, `    ┌──1 "AAA"─[t][z][x]│    ││                  │`, ""},
		{false, []cover{{14, 2, 4, 4}, {28, 2, 20, 4}}, `    ┌──1 "AAA"│  │─[t][z][x]│                  │`, ""},
		{false, []cover{{20, 2, 20, 4}, {28, 2, 20, 4}}, `    ┌──1 "AAA"[z][x]│       │                  │`, ""},
		{false, []cover{{28, 2, 20, 4}, {20, 2, 6, 4}}, `    ┌──1 "AAA"─────[│    │x]│                  │`, ""},
		{false, []cover{{28, 2, 20, 4}, {24, 2, 6, 4}}, `    ┌──1 "AAA"─[t][z][x]│    │                 │`, ""},
		{true, []cover{{24, 8, 6, 4}, {30, 8, 20, 4}}, `    └──1 "AAA"─[t][z][x]│.2$ ││sh-3.2$           │`, ""},
		{true, []cover{{14, 8, 4, 4}, {28, 8, 20, 4}}, `    └──1 "AAA"│$ │─[t][z][x]│sh-3.2$           │`, ""},
		{true, []cover{{20, 8, 20, 4}, {28, 8, 20, 4}}, `    └──1 "AAA"[z][x]│sh-3.2$│sh-3.2$           │`, ""},
	} {
		status := "top-floating"
		if tc.bottom {
			status = "bottom-floating"
		}
		name := fmt.Sprint(status, " ", tc.covers)
		c, _ := floatClient(t, 100, 30, func(v *rex.View) {
			w := &v.Windows[0]
			a := viewLayerOf(v, blkA)
			a.Bounds = [4]float64{0.04, 4.0 / 29, 0.30, 6.0 / 29}
			for i := range a.Blocks {
				a.Blocks[i].Label = "AAA"
			}
			viewLayerOf(v, blkB1).Bounds = [4]float64{0.7, 0.8, 0.2, 0.15} // out of the way
			for i, cv := range tc.covers {
				id := fmt.Sprintf("block:cover%d", i)
				w.Layers = append(w.Layers, rex.Layer{LayerID: fmt.Sprintf("layer:zz%d", i), Kind: "floating",
					Bounds: [4]float64{float64(cv[0]) / 100, float64(cv[1]) / 29, float64(cv[2]) / 100, float64(cv[3]) / 29},
					Layout: &rex.Node{BlockID: id}, Blocks: []rex.Block{{BlockID: id}}})
			}
			w.FocusedBlockID = blkL
		}, "")
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		if err := runCmd(c, SrcPrompt, "set -g pane-border-status "+status); err != nil {
			t.Fatal(err)
		}
		f, err := c.frame()
		if err != nil {
			t.Fatal(err)
		}
		fa := -1
		for i, fl := range c.lay.Floats {
			if fl.LayerID == viewLayerOf(c.view, blkA).LayerID {
				fa = i
			}
		}
		o := c.lay.Floats[fa].Outer
		if o != (layout.Rect{X: 4, Y: 4, W: 30, H: 6}) {
			t.Fatalf("%s: A's box %+v", name, o)
		}
		y := o.Y
		if tc.bottom {
			y = o.Y + o.H - 1
		}
		want := []rune(tc.line)
		var gotLine, wantLine, gotHits strings.Builder
		for x := 0; x < len(want); x++ {
			h := c.hit(x, y)
			if c.boxCell(fa, x, y) {
				w := want[x]
				if w == '1' && x == 7 {
					w = '2'
				}
				gotLine.WriteString(f.At(x, y).Text)
				wantLine.WriteRune(w)
			}
			e := "."
			switch {
			case h.Block == blkA && h.Control > 0:
				e = string("tzx"[h.Control-7])
			case h.Block == blkA:
				e = "a"
			case h.Block != "" && h.Block != blkL && h.Block != blkR:
				e = "b"
			}
			gotHits.WriteString(e)
		}
		if gotLine.String() != wantLine.String() {
			t.Errorf("%s: A's cells %q, want %q", name, gotLine.String(), wantLine.String())
		}
		if tc.hits != "" && gotHits.String() != tc.hits {
			t.Errorf("%s: clicks\n got %s\nwant %s", name, gotHits.String(), tc.hits)
		}
	}
}

// [t] on a float of one pane tiles it again: its layer goes, the window
// stays, and the pane is in the layout (the fake server as Rex does it).
func TestBoxControlTileOnePane(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, func(f *fakeRex) {
			f.paneCalls = true
			w := &f.layout.Windows[0]
			w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:f", Kind: "floating", Bounds: [4]float64{0.1, 0.1, 0.6, 0.6},
				Blocks: []rex.Block{{BlockID: "b9", Owner: "me"}}})
			w.FocusedBlockID = "b0"
		})
		c.w, c.h = 60, 20
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		addDrawer(t, c)
		startLoop(t, c)
		synctest.Wait()
		var x, y int
		onLoop(t, c, func() {
			if err := runCmd(c, SrcPrompt, "set -g pane-border-status top-floating"); err != nil {
				t.Error(err)
			}
			redraw(t, c)
			o := c.lay.Floats[0].Outer
			x, y = o.X+o.W-1-8, o.Y // [t]
			if h := c.hit(x, y); h.Control != 7 || h.Block != "b9" {
				t.Errorf("hit %+v, want b9's tile control", h)
			}
		})
		l.sent()
		onLoop(t, c, func() { click(c, x, y, left, 0) })
		settle(time.Second)
		onLoop(t, c, func() {
			w := &c.view.Windows[0]
			if len(w.Layers) != 1 || !tiledBlock(w, "b9") {
				t.Errorf("b9 not tiled again: layers %+v", w.Layers)
			}
			if c.isFloating("b9") {
				t.Error("b9 still floating")
			}
		})
	})
}

// [x] asks about the pane clicked; focus moving to another pane before
// the answer doesn't change which one y kills.
func TestBoxControlKillAfterFocusMoves(t *testing.T) {
	c, rec, a := ctlClient(t, 40, "title1", "top-floating", "", nil)
	click(c, a.Outer.X+a.Outer.W-3, 0, left, 0)
	if _, ok := c.overlay.(*Prompt); !ok {
		t.Fatalf("no prompt: %T", c.overlay)
	}
	v := floatView(t)
	*v = *c.view
	v.Windows = slices.Clone(c.view.Windows)
	v.Windows[0].FocusedBlockID = blkB1
	v.Revision++
	c.view = v
	c.applyView()
	rec.calls = nil
	press(c, "y")
	if got, want := ctlCalls(rec.calls), []string{`block.close {"block_id":"` + blkA + `","session_id":"sess","undoable":true}`}; !slices.Equal(got, want) {
		t.Errorf("after focus moved to B1, y: %v, want %v", got, want)
	}
}
