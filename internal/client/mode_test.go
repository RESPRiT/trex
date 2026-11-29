package client

import (
	"errors"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

type fakeOverlay struct {
	consume   bool
	pass      map[string]bool // key names let through even when consuming
	clearOn   string          // a key name that clears the overlay
	clearDraw bool            // clear itself while drawing
	events    []uv.Event
	draws     int
	closes    int
	cursor    *render.Cursor
	drawErr   error
}

func (o *fakeOverlay) Event(c *Client, ev uv.Event) bool {
	o.events = append(o.events, ev)
	if k, ok := ev.(uv.KeyPressEvent); ok {
		name := uv.Key(k).String()
		if name == o.clearOn {
			c.clearOverlay(o)
			return true
		}
		if o.pass[name] {
			return false
		}
	}
	return o.consume
}

func (o *fakeOverlay) Draw(c *Client, f *render.Frame) error {
	o.draws++
	f.Text(0, f.H-1, "OVL", render.Style{})
	if o.cursor != nil {
		f.Cursor = *o.cursor
	}
	if o.clearDraw {
		c.clearOverlay(o)
	}
	return o.drawErr
}

func (o *fakeOverlay) Close(*Client) { o.closes++ }

type fakePaneMode struct {
	table  string
	draws  []PaneDraw
	closes int
	cursor render.Cursor
}

func (m *fakePaneMode) Table() string { return m.table }

func (m *fakePaneMode) Draw(d PaneDraw) (render.Cursor, error) {
	m.draws = append(m.draws, d)
	d.F.Text(d.Rect.X, d.Rect.Y, "MODE", render.Style{})
	return m.cursor, nil
}

func (m *fakePaneMode) Close() { m.closes++ }

func TestOverlayInput(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	o := &fakeOverlay{consume: true}
	c.setOverlay(o)

	c.dirty = false
	press(c, "a")
	c.handleInput(uv.PasteEvent{Content: "x"})
	if len(o.events) != 2 || len(rec.calls) != 0 || !c.dirty {
		t.Errorf("overlay saw %v, calls %v, dirty %v", o.events, rec.calls, c.dirty)
	}

	// A consuming overlay blocks the prefix too.
	press(c, "ctrl+b", "c")
	if c.table != "root" || len(rec.calls) != 0 {
		t.Errorf("prefix got through: table %q, calls %v", c.table, rec.calls)
	}

	// Falling through reaches the pane.
	o.consume = false
	press(c, "a")
	checkCalls(t, "fall through", rec.calls, call{"client.key", keyJSON(t, "a")})

	// EOF on stdin detaches without asking the overlay.
	n := len(o.events)
	c.handleInput(uv.KeyPressEvent{Code: -1})
	if c.quit != errDetached || len(o.events) != n {
		t.Errorf("EOF: quit %v, overlay saw %d more", c.quit, len(o.events)-n)
	}
}

// The prefix works over an overlay that lets the prefix key through: the
// pending prefix table takes the next key, which the overlay never sees.
func TestPrefixOverOverlay(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	o := &fakeOverlay{consume: true, pass: map[string]bool{"ctrl+b": true}}
	c.setOverlay(o)
	press(c, "ctrl+b")
	if c.table != "prefix" || len(o.events) != 1 {
		t.Fatalf("table %q, overlay saw %d", c.table, len(o.events))
	}
	press(c, "1")
	checkCalls(t, "prefix 1", rec.calls, resizeB1) // the switch is trex's alone
	if c.win != "w1" {
		t.Errorf("prefix 1 shows %s", c.win)
	}
	if c.table != "root" || len(o.events) != 1 {
		t.Errorf("table %q, overlay saw %v", c.table, o.events)
	}

	// Back in the root table, the overlay has keys again.
	press(c, "1")
	if len(o.events) != 2 || len(rec.calls) != 1 {
		t.Errorf("overlay saw %d, calls %v", len(o.events), rec.calls)
	}

	// A paste while the prefix is pending still goes to the overlay.
	press(c, "ctrl+b")
	c.handleInput(uv.PasteEvent{Content: "x"})
	if len(o.events) != 4 {
		t.Errorf("overlay saw %d", len(o.events))
	}
}

func TestOverlayLifecycle(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	a, b := &fakeOverlay{}, &fakeOverlay{}

	press(c, "ctrl+b")
	c.setOverlay(a)
	if c.table != "root" || c.overlay != a {
		t.Errorf("setOverlay: table %q", c.table)
	}
	c.setOverlay(a) // already current: not closed
	c.setOverlay(b)
	if a.closes != 1 || b.closes != 0 || c.overlay != b {
		t.Errorf("replace: a closed %d, b closed %d", a.closes, b.closes)
	}
	c.clearOverlay(a) // not current: no-op
	if a.closes != 1 || c.overlay != b {
		t.Error("clearOverlay of a non-current overlay did something")
	}
	c.setOverlay(nil)
	if b.closes != 1 || c.overlay != nil {
		t.Errorf("setOverlay(nil): b closed %d", b.closes)
	}
	c.clearOverlay(nil)

	// Cleared from its own Event.
	o := &fakeOverlay{clearOn: "q"}
	c.setOverlay(o)
	press(c, "q")
	if c.overlay != nil || o.closes != 1 {
		t.Errorf("clear in Event: overlay %v, closed %d", c.overlay, o.closes)
	}

	// Cleared from its own Draw: drawn this frame, gone the next.
	o = &fakeOverlay{clearDraw: true}
	c.setOverlay(o)
	if _, err := c.frame(); err != nil {
		t.Fatal(err)
	}
	if c.overlay != nil || o.closes != 1 || o.draws != 1 {
		t.Errorf("clear in Draw: overlay %v, closed %d, drawn %d", c.overlay, o.closes, o.draws)
	}
	c.frame()
	if o.draws != 1 {
		t.Error("drawn after clearing itself")
	}
}

func TestOverlayDraw(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	want := render.Cursor{X: 3, Y: 4, Visible: true}
	c.setOverlay(&fakeOverlay{cursor: &want})
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for x := range 5 {
		got += f.At(x, f.H-1).Text
	}
	if got != "OVLrk" { // over the status line's "[work]"
		t.Errorf("status row starts %q", got)
	}
	if f.Cursor != want {
		t.Errorf("cursor %+v, want %+v", f.Cursor, want)
	}

	// A pending prefix hides the cursor even over an overlay.
	c.overlay.(*fakeOverlay).pass = map[string]bool{"ctrl+b": true}
	press(c, "ctrl+b")
	if f, _ = c.frame(); f.Cursor.Visible {
		t.Error("cursor visible while the prefix is pending")
	}

	c.setOverlay(&fakeOverlay{drawErr: errors.New("boom")})
	if _, err := c.frame(); err == nil {
		t.Error("frame ignored the overlay's draw error")
	}
}

func TestPaneModeKeys(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	mustBind(t, c, "test-mode", "j", "test-next-window")
	m := &fakePaneMode{table: "test-mode"}
	c.setPaneMode("b2", m)

	// b0 is focused: b2's mode doesn't see keys.
	press(c, "j")
	checkCalls(t, "unfocused mode", rec.calls, call{"client.key", keyJSON(t, "j")})

	rec.calls = nil
	c.view.Windows[0].FocusedBlockID = "b2"
	press(c, "j")
	checkCalls(t, "bound mode key", rec.calls, call{"session.focus_next_window", `{"session_id":"sess","wrap":true}`})

	// Unbound keys and pastes are dropped, not sent to the program.
	rec.calls = nil
	press(c, "k", "Up")
	c.handleInput(uv.PasteEvent{Content: "x"})
	checkCalls(t, "unbound mode key and paste", rec.calls)

	// The prefix still works.
	press(c, "ctrl+b", "c")
	checkCalls(t, "prefix in a mode", rec.calls, call{"session.new_window", `{"layout":` + shellJSON + `,"session_id":"sess"}`})

	rec.calls = nil
	c.exitPaneMode("b2")
	press(c, "j")
	checkCalls(t, "after exit", rec.calls, call{"client.key", keyJSON(t, "j")})
	if m.closes != 1 {
		t.Errorf("closed %d times", m.closes)
	}
	c.exitPaneMode("b2")
	if m.closes != 1 {
		t.Error("exit without a mode closed it again")
	}
}

func TestPaneModeDraw(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	m := &fakePaneMode{cursor: render.Cursor{X: 2, Y: 1, Visible: true}}
	other := &fakePaneMode{}
	c.setPaneMode("b0", m)
	c.setPaneMode("b1", other) // in the inactive window
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.draws) != 1 || len(other.draws) != 0 {
		t.Fatalf("drawn %d and %d times", len(m.draws), len(other.draws))
	}
	d := m.draws[0]
	if d.F != f || d.Rect != c.lay.Panes[0].Rect || d.Pane != nil || !d.Focused || d.PD != c.pd {
		t.Errorf("PaneDraw %+v", d)
	}
	// The mode replaces the pane's own drawing; b2 still draws itself.
	if row := []rune(rowText(f, 0)); string(row[:12]) != "MODE        " || string(row[21:32]) != "connecting…" {
		t.Errorf("row 0 = %q", string(row))
	}
	if f.Cursor != m.cursor {
		t.Errorf("cursor %+v, want the mode's", f.Cursor)
	}

	// Unfocused, its cursor isn't used.
	c.view.Windows[0].FocusedBlockID = "b2"
	if f, _ = c.frame(); f.Cursor == m.cursor || m.draws[1].Focused {
		t.Errorf("unfocused: cursor %+v, focused %v", f.Cursor, m.draws[1].Focused)
	}

	// The mode outlives its block's stream being replaced.
	c.panes["b0"] = &paneState{err: errors.New("reconnecting")}
	c.frame()
	if len(m.draws) != 3 || m.draws[2].Pane != nil || m.closes != 0 {
		t.Errorf("after replacing the pane: %d draws, %d closes", len(m.draws), m.closes)
	}

	// Replacing a mode closes the old one once.
	n := &fakePaneMode{}
	c.setPaneMode("b0", n)
	c.setPaneMode("b0", n)
	if m.closes != 1 || n.closes != 0 {
		t.Errorf("replace: closed %d and %d", m.closes, n.closes)
	}
}

func TestPaneModeLeavesView(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	gone, stays, inactive := &fakePaneMode{}, &fakePaneMode{}, &fakePaneMode{}
	c.setPaneMode("b2", gone)
	c.setPaneMode("b0", stays)
	c.setPaneMode("b1", inactive)

	v := testView()
	v.Revision = 2
	w0 := &v.Windows[0]
	w0.Layers[0].Layout = &rex.Node{BlockID: "b0"}
	w0.Layers[0].Blocks = w0.Layers[0].Blocks[:1]
	c.view = v
	setWin(c, c.view.ActiveWindowID)
	c.applyView()
	if gone.closes != 1 || stays.closes != 0 || inactive.closes != 0 {
		t.Errorf("closes: gone %d, stays %d, inactive %d", gone.closes, stays.closes, inactive.closes)
	}
	if c.paneModes["b2"] != nil || c.paneModes["b1"] != inactive {
		t.Errorf("paneModes %v", c.paneModes)
	}
	c.applyView()
	if gone.closes != 1 {
		t.Error("closed twice")
	}
}

func rowText(f *render.Frame, y int) string {
	s := ""
	for x := range f.W {
		s += f.At(x, y).Text
	}
	return s
}

func TestSetPaneModeNil(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	m := &fakePaneMode{}
	c.setPaneMode("b0", m)
	c.setPaneMode("b0", nil)
	if _, ok := c.paneModes["b0"]; ok || m.closes != 1 {
		t.Errorf("paneModes %v, closed %d", c.paneModes, m.closes)
	}
	c.setPaneMode("b2", nil) // no mode: nothing to do
	if len(c.paneModes) != 0 {
		t.Errorf("paneModes %v", c.paneModes)
	}
}

func TestSetSession(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	old := c.sessionState
	m1, m2 := &fakePaneMode{}, &fakePaneMode{}
	c.setPaneMode("b0", m1)
	c.setPaneMode("b1", m2)

	c.setSession(old) // the same state: nothing closes
	if m1.closes != 0 {
		t.Fatal("reinstalling the same state closed its modes")
	}
	next := newSessionState("other", testView())
	c.dirty = false
	c.setSession(next)
	if c.sessionState != next || !c.dirty {
		t.Errorf("not installed")
	}
	if m1.closes != 1 || m2.closes != 1 || len(old.paneModes) != 0 || len(old.panes) != 0 {
		t.Errorf("old state: modes closed %d and %d, %d modes and %d panes left", m1.closes, m2.closes, len(old.paneModes), len(old.panes))
	}
	if c.session != "other" || len(c.paneModes) != 0 {
		t.Errorf("new state: session %q, modes %v", c.session, c.paneModes)
	}
}

// cleanup, run on every exit from the loop, closes the overlay and every
// pane mode exactly once.
func TestCleanup(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	o := &fakeOverlay{}
	m1, m2 := &fakePaneMode{}, &fakePaneMode{}
	c.setOverlay(o)
	c.setPaneMode("b0", m1)
	c.setPaneMode("b1", m2)
	c.cleanup()
	c.cleanup()
	if o.closes != 1 || m1.closes != 1 || m2.closes != 1 || c.overlay != nil || len(c.panes) != 0 {
		t.Errorf("closes: overlay %d, modes %d and %d; overlay %v, %d panes", o.closes, m1.closes, m2.closes, c.overlay, len(c.panes))
	}
}

// A pane mode's command, which may change only the mode's own state,
// still redraws.
func TestBindingRedraws(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	mustBind(t, c, "test-mode", "j", "test-record")
	c.setPaneMode("b0", &fakePaneMode{table: "test-mode"})
	c.dirty = false
	press(c, "j")
	if !c.dirty {
		t.Error("a pane mode's binding didn't redraw")
	}
	mustBind(t, c, "root", "F2", "test-record")
	c.exitPaneMode("b0")
	c.dirty = false
	press(c, "F2")
	if !c.dirty {
		t.Error("a root binding didn't redraw")
	}
}

// readyPane builds a pane whose snapshot has decoded, from a snapshot the
// way the Rex server sends one (as internal/pane's tests do).
func readyPane(t *testing.T, block string) *pane.Pane {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(20, 5))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	src.VTWrite([]byte("hello"))
	snap, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	p, err := pane.New(block, 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	msg := "\x1b_rex1;7;" + `{"type":"resize","cols":20,"rows":5,"cell_width_px":0,"cell_height_px":0}` + "\x1b\\"
	if err := p.Feed(append(snap, msg...)); err != nil || !p.Ready() {
		t.Fatalf("pane not ready: %v", err)
	}
	return p
}

func TestPaneAccess(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	m := &fakePaneMode{}
	c.setPaneMode("b0", m)

	rp := readyPane(t, "b0")
	c.panes["b0"] = &paneState{p: rp}
	if c.pane("b0") != rp {
		t.Error("pane() of a ready pane is nil")
	}
	if _, err := c.frame(); err != nil {
		t.Fatal(err)
	}
	if d := m.draws[len(m.draws)-1]; d.Pane != rp || d.Block != "b0" {
		t.Errorf("ready: PaneDraw.Pane %p, Block %q", d.Pane, d.Block)
	}

	// Connecting: a pane whose snapshot hasn't arrived, or none yet.
	np, err := pane.New("b0", 8)
	if err != nil {
		t.Fatal(err)
	}
	defer np.Close()
	for _, ps := range []*paneState{{p: np}, {}, {err: errors.New("failed")}, nil} {
		c.panes["b0"] = ps
		if c.pane("b0") != nil {
			t.Errorf("pane() of %+v isn't nil", ps)
		}
		c.frame()
		if d := m.draws[len(m.draws)-1]; d.Pane != nil || d.Block != "b0" {
			t.Errorf("%+v: PaneDraw.Pane %p, Block %q", ps, d.Pane, d.Block)
		}
	}
	if c.pane("nope") != nil {
		t.Error("pane() of an unknown block isn't nil")
	}
}
