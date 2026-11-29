package client

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/copymode"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

const resizeMsg = "\x1b_rex1;7;" + `{"type":"resize","cols":%d,"rows":%d,"cell_width_px":0,"cell_height_px":0}` + "\x1b\\"

// historyPane builds a ready 20x5 pane whose terminal has printed lines
// "<prefix> 000" up to n-1 and then a "$ " prompt.
func historyPane(t *testing.T, block, prefix string, n int) *pane.Pane {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(20, 5), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	for i := range n {
		fmt.Fprintf(src, "%s %03d\r\n", prefix, i)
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
	if err := p.Feed(append(snap, fmt.Sprintf(resizeMsg, 20, 5)...)); err != nil || !p.Ready() {
		t.Fatalf("pane not ready: %v", err)
	}
	return p
}

// copyClient is a test client with b0 (focused) showing a pane with 30
// lines of history.
func copyClient(t *testing.T) (*Client, *fakeLink) {
	t.Helper()
	c, rec := testClient(t, "ctrl+b")
	addDrawer(t, c)
	c.panes["b0"] = &paneState{p: historyPane(t, "b0", "line", 30)}
	return c, rec
}

// addDrawer gives a test client the pane drawer that testClient leaves out.
func addDrawer(t *testing.T, c *Client) {
	t.Helper()
	pd, err := render.NewPaneDrawer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pd.Close)
	c.pd = pd
}

func copyModeOf(t *testing.T, c *Client, block string) *copyMode {
	t.Helper()
	m, ok := c.paneModes[block].(*copyMode)
	if !ok {
		t.Fatalf("%s is in mode %#v, not copy mode", block, c.paneModes[block])
	}
	return m
}

func run(t *testing.T, c *Client, line string) error {
	t.Helper()
	l, err := commands.Parse(line)
	if err != nil {
		t.Fatal(err)
	}
	return c.runList(c.newCtx(SrcPrompt), l)
}

// paneRows returns the text of b0's rows in the frame, trailing blanks
// trimmed.
func paneRows(t *testing.T, c *Client) ([]string, *copyMode) {
	t.Helper()
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	r := c.lay.Panes[0].Rect
	var rows []string
	for y := r.Y; y < r.Y+r.H; y++ {
		var b strings.Builder
		for x := r.X; x < r.X+r.W; x++ {
			b.WriteString(f.At(x, y).Text) // a wide character's right half is ""
		}
		rows = append(rows, strings.TrimRight(b.String(), " "))
	}
	m, _ := c.paneModes["b0"].(*copyMode)
	return rows, m
}

// frees counts native frees per handle, through the seams.
type frees struct {
	terms  map[*libghostty.Terminal]int
	states map[*libghostty.RenderState]int
	// usedAfter counts calls on a terminal already freed.
	usedAfter int
}

// countFrees counts frees through the seams. The native handles are only
// really freed at the end of the test, so a use after a free is counted
// rather than undefined.
func countFrees(t *testing.T) *frees {
	t.Helper()
	f := &frees{terms: map[*libghostty.Terminal]int{}, states: map[*libghostty.RenderState]int{}}
	oldT, oldR, oldC := freeTerminal, freeRenderState, compressTerminal
	freeTerminal = func(x *libghostty.Terminal) { f.terms[x]++ }
	freeRenderState = func(x *libghostty.RenderState) { f.states[x]++ }
	compressTerminal = func(x *libghostty.Terminal, mode libghostty.TerminalCompressionMode) (libghostty.TerminalCompressionResult, error) {
		if f.terms[x] > 0 {
			f.usedAfter++
		}
		return oldC(x, mode)
	}
	t.Cleanup(func() {
		freeTerminal, freeRenderState, compressTerminal = oldT, oldR, oldC
		for x := range f.terms {
			oldT(x)
		}
		for x := range f.states {
			oldR(x)
		}
	})
	return f
}

// freed returns how many times m's terminal and render state were freed.
func (f *frees) freed(m *copyMode) (int, int) { return f.terms[m.term], f.states[m.rs] }

func TestCopyModeEnterScrollCancel(t *testing.T) {
	fr := countFrees(t)
	c, rec := copyClient(t)
	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b0")
	if m.Table() != "copy-mode-vi" {
		t.Errorf("table %q", m.Table())
	}
	r := c.lay.Panes[0].Rect
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	// The history is 30 lines and the prompt, less the 5 rows on screen.
	if row := strings.TrimRight(rowText(f, r.Y), " "); !strings.HasPrefix(row, "line 026      [0/26]│") {
		t.Errorf("top row %q", row)
	}
	// The cursor starts at the program's: after "$ " on the last row.
	if want := (struct{ X, Y int }{r.X + 2, r.Y + 4}); f.Cursor.X != want.X || f.Cursor.Y != want.Y || !f.Cursor.Visible {
		t.Errorf("cursor %+v, want %+v", f.Cursor, want)
	}

	press(c, "g")
	rows, _ := paneRows(t, c)
	if rows[0] != "line 000     [26/26]" || rows[4] != "line 004" {
		t.Errorf("at the top: %q", rows)
	}
	press(c, "C-d")
	if oy, _ := m.v.Position(); oy != 24 {
		t.Errorf("half page down: oy %d", oy)
	}
	press(c, "P")
	if rows, _ := paneRows(t, c); rows[0] != "line 002" {
		t.Errorf("position hidden: %q", rows[0])
	}

	// Unbound keys and pastes are dropped.
	press(c, "x", "F5")
	c.handleInput(uv.PasteEvent{Content: "x"})
	if len(rec.calls) != 0 || c.paneModes["b0"] != m {
		t.Errorf("calls %v, mode %v", rec.calls, c.paneModes["b0"])
	}

	press(c, "q")
	if tf, rf := fr.freed(m); c.paneModes["b0"] != nil || tf != 1 || rf != 1 {
		t.Errorf("after q: mode %v, freed %d and %d times", c.paneModes["b0"], tf, rf)
	}
	c.exitPaneMode("b0")
	m.Close()
	if tf, rf := fr.freed(m); tf != 1 || rf != 1 {
		t.Errorf("freed %d and %d times", tf, rf)
	}
	// Keys reach the program again.
	press(c, "x")
	checkCalls(t, "after q", rec.calls, call{"client.key", keyJSON(t, "x")})
}

func TestCopyModeFlags(t *testing.T) {
	fr := countFrees(t)
	c, _ := copyClient(t)
	if err := run(t, c, "copy-mode -u"); err != nil {
		t.Fatal(err)
	}
	m := copyModeOf(t, c, "b0")
	if oy, hsize := m.v.Position(); oy != 3 || hsize != 26 {
		t.Errorf("-u: position [%d/%d]", oy, hsize)
	}
	// Again in copy mode, -u pages up the same mode.
	if err := run(t, c, "copy-mode -u"); err != nil || copyModeOf(t, c, "b0") != m {
		t.Fatal(err)
	}
	if oy, _ := m.v.Position(); oy != 6 {
		t.Errorf("-u again: oy %d", oy)
	}
	if err := run(t, c, "send-keys -X -N 2 page-down"); err != nil || m.v.ExitAtBottom {
		t.Fatal(err)
	}
	if oy, _ := m.v.Position(); oy != 0 || c.paneModes["b0"] != m {
		t.Errorf("page down twice without -e: oy %d, mode %v", oy, c.paneModes["b0"])
	}
	press(c, "q")

	// -e exits when scrolling reaches the bottom; -H hides the position.
	if err := run(t, c, "copy-mode -eH"); err != nil {
		t.Fatal(err)
	}
	m = copyModeOf(t, c, "b0")
	if rows, _ := paneRows(t, c); rows[0] != "line 026" {
		t.Errorf("-H: top row %q", rows[0])
	}
	press(c, "K", "K", "J")
	if c.paneModes["b0"] != m {
		t.Fatal("exited before the bottom")
	}
	press(c, "J")
	if tf, rf := fr.freed(m); c.paneModes["b0"] != nil || tf != 1 || rf != 1 {
		t.Errorf("-e at the bottom: mode %v, freed %d and %d", c.paneModes["b0"], tf, rf)
	}
}

func TestSendKeys(t *testing.T) {
	c, _ := copyClient(t)
	for line, want := range map[string]string{
		"send-keys a":                               "send-keys: only -X and -M are supported",
		"send-keys -M":                              "send-keys: no mouse target",
		"select-pane -t =":                          "select-pane: no mouse target",
		"select-window -t {mouse}":                  "select-window: no mouse target",
		"send-keys -X cursor-up":                    "send-keys: not in a mode",
		"send-keys -X":                              "send-keys: no command given",
		"send-keys -X -N 0 cursor-up":               "send-keys: repeat count too small",
		"send-keys -X select-word":                  "send-keys -X select-word: not supported in trex", // tmux's manual lists it
		"send-keys -X no-such-motion":               "send-keys: unknown copy-mode command: no-such-motion",
		"send -X -N x cursor-up":                    "send-keys: repeat count invalid",
		"send -X -N -3 cursor-up":                   "send-keys: repeat count too small",
		"send -X -N 99999999999999999999 cursor-up": "send-keys: repeat count too large",
		"copy-mode -t 7":                            "can't find pane: 7",
		"send-keys -t 7 -X cursor-left":             "can't find pane: 7",
	} {
		if line == "send-keys -X select-word" {
			if err := run(t, c, "copy-mode"); err != nil {
				t.Fatal(err)
			}
		}
		l, err := commands.Parse(line)
		if err == nil {
			err = c.runList(c.newCtx(SrcPrompt), l)
		}
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %s", line, err, want)
		}
		c.exitPaneMode("b0")
	}

	if err := run(t, c, "copy-mode"); err != nil {
		t.Fatal(err)
	}
	m := copyModeOf(t, c, "b0")
	if err := run(t, c, "send -X -N 3 cursor-up"); err != nil {
		t.Fatal(err)
	}
	// The cursor was past the end of "$ ", so it keeps to line ends.
	if got := m.v.Cursor(); got != (copymode.Pos{Y: 27, X: 7}) {
		t.Errorf("cursor-up x3: %+v", got)
	}
	if err := run(t, c, "send-keys -X cancel"); err != nil || c.paneModes["b0"] != nil {
		t.Errorf("cancel: %v, mode %v", err, c.paneModes["b0"])
	}
}

func TestCopyModeNotReady(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	press(c, "ctrl+b", "[")
	if c.paneModes["b0"] != nil || c.message != "copy-mode: pane not ready" {
		t.Errorf("mode %v, message %q", c.paneModes["b0"], c.message)
	}
}

// With the default prefix, C-b in copy mode is the prefix, not tmux's
// copy-mode-vi page-up: the prefix is checked before the mode's table, as
// in tmux.
func TestCopyModePrefixKey(t *testing.T) {
	c, _ := copyClient(t)
	press(c, "ctrl+b", "[", "g")
	m := copyModeOf(t, c, "b0")
	press(c, "C-f")
	press(c, "C-b")
	if c.table != "prefix" {
		t.Errorf("C-b in copy mode: table %q", c.table)
	}
	if oy, _ := m.v.Position(); oy != 23 {
		t.Errorf("C-b paged: oy %d", oy)
	}
	// With another prefix, C-b pages up.
	c2, _ := testClient(t, "C-a")
	addDrawer(t, c2)
	c2.panes["b0"] = &paneState{p: historyPane(t, "b0", "line", 30)}
	press(c2, "C-a", "[", "C-b")
	if oy, _ := copyModeOf(t, c2, "b0").v.Position(); oy != 3 || c2.table != "root" {
		t.Errorf("C-b with prefix C-a: oy %d, table %q", oy, c2.table)
	}
}

// The copy is frozen: it keeps drawing while the pane reconnects or is
// rebuilt, and r (refresh-now) clones the current pane.
func TestCopyModeFrozen(t *testing.T) {
	fr := countFrees(t)
	c, _ := copyClient(t)
	press(c, "ctrl+b", "[", "k")
	p := c.panes["b0"].p
	p.Feed([]byte("\r\nnew output\r\n"))
	rows, m := paneRows(t, c)
	if rows[3] != "line 029" || slices.Contains(rows, "new output") {
		t.Errorf("after output: %q", rows)
	}

	c.panes["b0"] = &paneState{err: fmt.Errorf("reconnecting")}
	if got, _ := paneRows(t, c); !slices.Equal(got, rows) || len(fr.terms) != 0 {
		t.Errorf("reconnecting: %q", got)
	}

	c.panes["b0"] = &paneState{p: historyPane(t, "b0", "next", 40)}
	if got, _ := paneRows(t, c); !slices.Equal(got, rows) {
		t.Errorf("rebuilt: %q", got)
	}
	old := m.term
	press(c, "r")
	if fr.terms[old] != 1 || fr.terms[m.term] != 0 {
		t.Errorf("refresh freed the old clone %d times, the new one %d", fr.terms[old], fr.terms[m.term])
	}
	got, m2 := paneRows(t, c)
	// The row at the top stays there.
	if m2 != m || got[0] != "next 026     [10/36]" {
		t.Errorf("refreshed: %q", got)
	}
	// On the bottom row of an unscrolled view, it follows the bottom.
	press(c, "G", "r")
	if got, _ := paneRows(t, c); got[0] != "next 036      [0/36]" || got[3] != "next 039" {
		t.Errorf("refreshed at the bottom: %q", got)
	}
}

// When the pane resizes, the copy reflows with it: the cursor stays on its
// character and the view on its top row, moved only to keep the cursor in
// view. Growing back works the same way.
func TestCopyModeResize(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	src, _ := libghostty.NewTerminal(libghostty.WithSize(20, 5), libghostty.WithMaxScrollbackBytes(1<<20))
	defer src.Close()
	for i := range 20 {
		fmt.Fprintf(src, "row %02d abcdefghij\r\n", i)
	}
	snap, _ := src.Snapshot()
	p, _ := pane.New("b0", 7)
	defer p.Close()
	p.Feed(append(snap, fmt.Sprintf(resizeMsg, 20, 5)...))
	c.panes["b0"] = &paneState{p: p}

	press(c, "ctrl+b", "[", "k", "k", "$")
	m := copyModeOf(t, c, "b0")
	at := func() string {
		cur := m.v.Cursor()
		return m.grid.Line(cur.Y).Cells[cur.X].Text
	}
	if got := at(); got != "j" || m.v.Cursor() != (copymode.Pos{Y: 18, X: 16}) || m.v.Top() != 16 {
		t.Fatalf("before: %q at %+v, top %d", got, m.v.Cursor(), m.v.Top())
	}
	resize := func(cols, rows int) {
		t.Helper()
		p.Feed(fmt.Appendf(nil, resizeMsg, cols, rows))
		if _, err := c.frame(); err != nil {
			t.Fatal(err)
		}
		if m.grid.sx != cols || m.grid.sy != rows {
			t.Fatalf("copy is %dx%d", m.grid.sx, m.grid.sy)
		}
	}
	resize(10, 4)
	// Each line now takes two rows: "row 18 abcdefghij" is rows 36 and 37,
	// with j at column 6. The top row, "row 16", went to row 32, but the
	// cursor's row must show in 4 rows, so the top is 34.
	if got := at(); got != "j" || m.v.Cursor() != (copymode.Pos{Y: 37, X: 6}) || m.v.Top() != 34 {
		t.Errorf("narrower: %q at %+v, top %d", got, m.v.Cursor(), m.v.Top())
	}
	if l := m.grid.Line(36); !l.Wrapped || l.Cells[0].Text != "r" {
		t.Errorf("row 36 %+v", l)
	}
	// Growing back: row 34 is "row 17" again, but 21 rows in 5 put the top
	// at 16 at most.
	resize(20, 5)
	if got := at(); got != "j" || m.v.Cursor() != (copymode.Pos{Y: 18, X: 16}) || m.v.Top() != 16 {
		t.Errorf("grown: %q at %+v, top %d", got, m.v.Cursor(), m.v.Top())
	}
	// Larger than it ever was: still kept.
	resize(40, 8)
	if got := at(); got != "j" || m.v.Cursor().Y != 18 || m.v.Top() != 13 {
		t.Errorf("grown more: %q at %+v, top %d", got, m.v.Cursor(), m.v.Top())
	}
}

// A stream restart, through handleChunk, rebuilds the pane under the mode:
// the mode keeps drawing its copy, and refresh-now picks up the new pane
// once its snapshot is in.
func TestCopyModeStreamRestart(t *testing.T) {
	fr := countFrees(t)
	c, _ := copyClient(t)
	press(c, "ctrl+b", "[", "k")
	rows, m := paneRows(t, c)

	c.handleChunk(chunk{block: "b0", err: &rex.RestartError{Nonce: 7, Cause: fmt.Errorf("gone")}})
	if c.pane("b0") != nil {
		t.Fatal("the rebuilt pane is ready before its snapshot")
	}
	if got, _ := paneRows(t, c); !slices.Equal(got, rows) || len(fr.terms) != 0 {
		t.Errorf("after the restart: %q", got)
	}
	if err := run(t, c, "send-keys -X refresh-now"); err == nil || err.Error() != "refresh-now: pane not ready" {
		t.Errorf("refresh before the snapshot: %v", err)
	}

	src, _ := libghostty.NewTerminal(libghostty.WithSize(20, 5), libghostty.WithMaxScrollbackBytes(1<<20))
	defer src.Close()
	for i := range 12 {
		fmt.Fprintf(src, "again %03d\r\n", i)
	}
	snap, _ := src.Snapshot()
	c.handleChunk(chunk{block: "b0", data: append(snap, fmt.Sprintf(resizeMsg, 20, 5)...)})
	if c.pane("b0") == nil {
		t.Fatal("the rebuilt pane isn't ready")
	}
	if got, _ := paneRows(t, c); !slices.Equal(got, rows) {
		t.Errorf("before refreshing: %q", got)
	}
	press(c, "G", "r")
	if got, m2 := paneRows(t, c); m2 != m || got[0] != "again 008      [0/8]" {
		t.Errorf("refreshed: %q", got)
	}
}

// Leaving the session, or the client cleaning up, frees each copy's
// terminal and render state exactly once.
func TestCopyModeSessionFrees(t *testing.T) {
	fr := countFrees(t)
	c, _ := copyClient(t)
	c.panes["b1"] = &paneState{p: historyPane(t, "b1", "line", 3)}
	press(c, "ctrl+b", "[")
	m0 := copyModeOf(t, c, "b0")
	m1, err := newCopyMode("b1", c.panes["b1"].p)
	if err != nil {
		t.Fatal(err)
	}
	c.setPaneMode("b1", m1)
	c.setSession(newSessionState("other", testView()))
	for _, m := range []*copyMode{m0, m1} {
		if tf, rf := fr.freed(m); tf != 1 || rf != 1 {
			t.Errorf("%s after setSession: freed %d and %d", m.block, tf, rf)
		}
	}

	c, _ = copyClient(t)
	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b0")
	c.cleanup()
	c.cleanup()
	m.Close()
	if tf, rf := fr.freed(m); tf != 1 || rf != 1 {
		t.Errorf("after cleanup: freed %d and %d", tf, rf)
	}
	if len(fr.terms) != 3 || len(fr.states) != 3 {
		t.Errorf("freed %d terminals and %d render states, want 3 of each", len(fr.terms), len(fr.states))
	}
}

// Commands redraw by themselves when they change something, whoever runs
// them, and not when they change nothing.
func TestCopyModeCommandRedraws(t *testing.T) {
	c, _ := copyClient(t)
	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b0")
	x := c.newCtx(SrcPrompt)
	for _, tc := range []struct {
		cmd   string
		dirty bool
	}{{"cursor-up", true}, {"history-top", true}, {"cursor-up", false}, {"page-up", false}, {"toggle-position", true}, {"clear-selection", false}} {
		c.dirty = false
		if err := m.Command(x, tc.cmd, nil, 1); err != nil {
			t.Fatal(err)
		}
		if c.dirty != tc.dirty {
			t.Errorf("%s: dirty %v", tc.cmd, c.dirty)
		}
	}
	c.dirty = false
	if err := m.Command(x, "refresh-now", nil, 1); err != nil || !c.dirty {
		t.Errorf("refresh-now: %v, dirty %v", err, c.dirty)
	}
	c.dirty = false
	if err := m.Command(x, "cancel", nil, 1); err != nil || !c.dirty || c.paneModes["b0"] != nil {
		t.Errorf("cancel: %v, dirty %v", err, c.dirty)
	}
}

// The alternate screen has no history: copy mode shows just the screen.
func TestCopyModeAltScreen(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	src, _ := libghostty.NewTerminal(libghostty.WithSize(20, 5), libghostty.WithMaxScrollbackBytes(1<<20))
	defer src.Close()
	for i := range 30 {
		fmt.Fprintf(src, "line %03d\r\n", i)
	}
	src.VTWrite([]byte("\x1b[?1049h\x1b[Heditor\r\n~"))
	snap, _ := src.Snapshot()
	p, _ := pane.New("b0", 7)
	defer p.Close()
	p.Feed(append(snap, fmt.Sprintf(resizeMsg, 20, 5)...))
	c.panes["b0"] = &paneState{p: p}
	press(c, "ctrl+b", "[", "g", "C-u", "k")
	rows, m := paneRows(t, c)
	if oy, hsize := m.v.Position(); oy != 0 || hsize != 0 || rows[0] != "editor         [0/0]" || rows[1] != "~" {
		t.Errorf("position [%d/%d], rows %q", oy, hsize, rows)
	}
}

// A rect smaller than the copy (another client sized the pane) shows the
// rows holding the cursor; a cursor beyond the rect's width is hidden, and
// an indicator wider than the rect isn't drawn.
func TestCopyModeSmallRect(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	src, _ := libghostty.NewTerminal(libghostty.WithSize(30, 12), libghostty.WithMaxScrollbackBytes(1<<20))
	defer src.Close()
	for i := range 40 {
		fmt.Fprintf(src, "line %03d %s\r\n", i, strings.Repeat("漢", 8))
	}
	src.VTWrite([]byte("$ " + strings.Repeat("y", 23)))
	snap, _ := src.Snapshot()
	p, _ := pane.New("b0", 7)
	defer p.Close()
	p.Feed(append(snap, fmt.Sprintf(resizeMsg, 30, 12)...))
	c.panes["b0"] = &paneState{p: p}

	press(c, "ctrl+b", "[")
	r := c.lay.Panes[0].Rect // 20x9, smaller than the 30x12 copy
	if r.W != 20 || r.H != 9 {
		t.Fatalf("rect %+v", r)
	}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	// The cursor is after the prompt's y's, at column 25, past the rect.
	if f.Cursor.Visible {
		t.Errorf("cursor %+v drawn outside the rect", f.Cursor)
	}
	rows, _ := paneRows(t, c)
	// Rows 3 to 11 of the view show, from history row 29 + 3. A wide
	// character cut by the edge, or by the indicator, is a space.
	if rows[8] != "$ yyyyyyyyyyyyyyyyyy" || rows[0] != "line 032 漢漢 [0/29]" || rows[1] != "line 033 漢漢漢漢漢" {
		t.Errorf("rows %q", rows)
	}
	m := copyModeOf(t, c, "b0")
	scratch := m.scratch
	press(c, "0")
	if f, _ := c.frame(); m.scratch != scratch || scratch == nil {
		t.Errorf("scratch frame %p, then %p", scratch, m.scratch)
	} else if !f.Cursor.Visible || f.Cursor.X != r.X || f.Cursor.Y != r.Y+8 {
		t.Errorf("cursor %+v, want at (%d, %d)", f.Cursor, r.X, r.Y+8)
	}
	press(c, "g")
	if rows, _ := paneRows(t, c); rows[0] != "line 000 漢漢[29/29]" {
		t.Errorf("at the top: %q", rows[0])
	}

	// Too narrow for the indicator.
	c.w = 9
	c.applyView()
	rows, _ = paneRows(t, c)
	if r := c.lay.Panes[0].Rect; r.W >= len("[29/29]") || strings.Contains(rows[0], "[") {
		t.Errorf("rect %+v, row %q", r, rows[0])
	}
}

func TestCopyModeLeavesView(t *testing.T) {
	fr := countFrees(t)
	c, _ := copyClient(t)
	c.panes["b2"] = &paneState{p: historyPane(t, "b2", "line", 3)}
	c.view.Windows[0].FocusedBlockID = "b2"
	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b2")

	v := testView()
	v.Revision = 2
	w0 := &v.Windows[0]
	w0.Layers[0].Layout = &rex.Node{BlockID: "b0"}
	w0.Layers[0].Blocks = w0.Layers[0].Blocks[:1]
	w0.FocusedBlockID = "b0"
	c.view = v
	setWin(c, c.view.ActiveWindowID)
	c.applyView()
	if tf, rf := fr.freed(m); c.paneModes["b2"] != nil || tf != 1 || rf != 1 {
		t.Errorf("mode %v, freed %d and %d", c.paneModes["b2"], tf, rf)
	}
}

func TestCopyModeBindings(t *testing.T) {
	tables, err := defaultTables("ctrl+b")
	if err != nil {
		t.Fatal(err)
	}
	vi := tables.Find("copy-mode-vi")
	if vi == nil {
		t.Fatal("no copy-mode-vi table")
	}
	known := map[string]bool{"refresh-now": true}
	for _, n := range copymode.Commands() {
		known[n] = true
	}
	keysSeen := map[string]bool{}
	for _, b := range copyModeViKeys {
		k := key(b.key)
		keysSeen[keys.Name(k)] = true
		got := vi.Lookup(keys.Name(k))
		if got == nil || got.Cmds.String() != "send-keys -X "+b.cmd {
			t.Errorf("%s: bound to %+v", b.key, got)
		}
		if !known[b.cmd] && !copymode.IsSearchCommand(b.cmd) {
			t.Errorf("%s: %s isn't a copy-mode command", b.key, b.cmd)
		}
	}
	// / and ? prompt for a search, as tmux binds them.
	for k, cmd := range map[string]string{
		"/": `command-prompt -P -T search '-p(search down)' "send -X search-forward -- '%%'"`,
		"?": `command-prompt -P -T search '-p(search up)' "send -X search-backward -- '%%'"`,
	} {
		keysSeen[k] = true
		if got := vi.Lookup(k); got == nil || got.Cmds.String() != cmd {
			t.Errorf("%s: bound to %+v", k, got)
		}
	}
	// The mouse, as tmux binds it: a click selects the pane, and nothing
	// else; a drag selects, its release copies; the wheel scrolls.
	for k, cmd := range map[string]string{
		"MouseDown1Pane":    "select-pane",
		"MouseDrag1Pane":    "select-pane ; send-keys -X begin-selection",
		"MouseDragEnd1Pane": "send-keys -X copy-pipe-and-cancel",
		"WheelUpPane":       "select-pane ; send-keys -X -N 5 scroll-up",
		"WheelDownPane":     "select-pane ; send-keys -X -N 5 scroll-down",
	} {
		keysSeen[k] = true
		if got := vi.Lookup(k); got == nil || got.Cmds.String() != cmd {
			t.Errorf("%s: bound to %+v", k, got)
		}
	}
	if n := len(vi.List()); n != len(keysSeen) {
		t.Errorf("%d bindings, %d distinct keys", n, len(keysSeen))
	}
}

// Rows from the text pass agree with reading their cells: blankness, the
// wrap flag, and every cell, through wrapped rows, wide characters,
// spaces, tabs, cursor jumps, and styled blanks.
func TestTermGridText(t *testing.T) {
	term, err := libghostty.NewTerminal(libghostty.WithSize(10, 4), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.VTWrite([]byte("abc\r\n\r\nwrapwrapwrapwrap\r\n漢字漢字漢字\r\n   \r\n\tz\r\n\x1b[41m  \x1b[0m\r\nx\x1b[6Gy\r\n\x1b[4Cq\r\n\r\n\r\n漢漢漢漢漢\r\n0123456789\r\n \u0301\r\nu   \u0301\r\n   \u0301   x\r\nlo \u200d\u200d\r\nend"))
	cells := newTermGrid(term)
	g := newTermGrid(term)
	blank(g, 0)
	if g.starts == nil || cells.rows < 20 {
		t.Fatalf("no scan, or only %d rows", cells.rows)
	}
	norm := func(l copymode.Line) string {
		var b strings.Builder
		for _, c := range l.Cells {
			switch {
			case c.Width == 0:
				b.WriteString("_")
			case c.Text == "":
				b.WriteString(" ")
			default:
				b.WriteString(c.Text)
			}
		}
		return fmt.Sprintf("%q wrapped %v", strings.TrimRight(b.String(), " "), l.Wrapped)
	}
	simple := 0
	for y := range cells.rows + 2 {
		want := cells.Line(y)
		empty := true
		for _, c := range want.Cells {
			if c.Width == 0 || (c.Text != "" && c.Text != " ") {
				empty = false
			}
		}
		if blank(g, y) != empty {
			t.Errorf("row %d: Blank %v, cells say %v", y, blank(g, y), empty)
		}
		if _, ok := g.simpleText(y); ok {
			simple++
		}
		if got := g.Line(y); norm(got) != norm(want) {
			t.Errorf("row %d: %s, cells say %s", y, norm(got), norm(want))
		}
	}
	if simple < 10 {
		t.Errorf("only %d rows came from the text", simple)
	}
}

// Paragraph motion over 100,000 rows without a blank line is quick, and
// leaves the clone compressed again.
func TestCopyModeParagraphLargeHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 100,000-row terminal")
	}
	c, p := bigClient(t)
	resident := func(term *libghostty.Terminal) uint64 {
		mu, err := term.MemoryUsage()
		if err != nil {
			t.Fatal(err)
		}
		return mu.Total().ResidentBytes
	}
	t.Logf("pane before entry: %d bytes resident", resident(p.Term))

	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b0")
	if sb, _ := m.term.ScrollbackRows(); sb < 90000 {
		t.Fatalf("only %d rows of history", sb)
	}
	entry := resident(m.term)
	t.Logf("clone after entry: %d", entry)

	t0 := time.Now()
	press(c, "{")
	took := time.Since(t0)
	t.Logf("{ over the history: %v; clone after: %d", took, resident(m.term))
	if oy, hsize := m.v.Position(); oy != hsize {
		t.Errorf("{ stopped at [%d/%d]", oy, hsize)
	}
	if m.grid.scans != 1 || m.grid.read > scanAfter {
		t.Errorf("{ made %d text passes and read %d rows cell by cell", m.grid.scans, m.grid.read)
	}
	if after := resident(m.term); after > 2*entry+1<<20 {
		t.Errorf("clone resident %d after {, %d after entry", after, entry)
	}

	p.Feed(fmt.Appendf(nil, resizeMsg, 60, 20))
	c.frame()
	t.Logf("clone after resize to 60x20: %d", resident(m.term))
	if after := resident(m.term); after > 2*entry+1<<20 {
		t.Errorf("clone resident %d after resize, %d after entry", after, entry)
	}
	press(c, "q")
	t.Logf("pane after cancel: %d", resident(p.Term))
}

// bigClient is a test client whose b0 shows an 80x24 pane that has printed
// 100,000 styled lines with no blank line (Rex's 64 MiB keeps about
// 96,000 of them).
func bigClient(t *testing.T) (*Client, *pane.Pane) {
	return historyClient(t, 100000)
}

// historyClient is bigClient with n lines.
func historyClient(t *testing.T, n int) (*Client, *pane.Pane) {
	t.Helper()
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	src, _ := libghostty.NewTerminal(libghostty.WithSize(80, 24), libghostty.WithMaxScrollbackBytes(64<<20))
	defer src.Close()
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "\x1b[3%dmline %06d\x1b[0m some text here\r\n", i%8, i)
	}
	src.VTWrite([]byte(b.String()))
	snap, _ := src.Snapshot()
	p, _ := pane.New("b0", 7)
	t.Cleanup(p.Close)
	p.Feed(append(snap, fmt.Sprintf(resizeMsg, 80, 24)...))
	c.panes["b0"] = &paneState{p: p}
	return c, p
}

// Every command with the largest count, from the top and the bottom of a
// copy, with and without -e, does a bounded amount of work: at most one
// text pass and a handful of rows read cell by cell (the rows are all
// ASCII). One that exits frees the copy once, and nothing touches it
// afterwards. The work is counted, so a history of 2,000 rows (well past
// the 64 rows that make a text pass) shows it; the large history is
// TestCopyModeHugeCountsLarge.
func TestCopyModeHugeCounts(t *testing.T) {
	// Repeated searches end where their cycle comes round, not when time
	// runs out, so no search may time out here.
	old := copymode.SearchBudget
	copymode.SearchBudget = time.Hour
	defer func() { copymode.SearchBudget = old }()
	fr := countFrees(t)
	c, _ := historyClient(t, 2000)
	x := c.newCtx(SrcPrompt)
	type cmd struct {
		name string
		args []string
	}
	var cmds []cmd
	names := copymode.Commands()
	slices.Sort(names)
	for _, n := range names {
		cmds = append(cmds, cmd{n, nil})
	}
	// The search commands too: their repeats share one budget and stop
	// when the cursor stops moving.
	for _, argv := range [][]string{{"search-forward", "line 05"}, {"search-backward", "zzz"}, {"search-forward-text", "line 001999"},
		{"search-backward-text", "here"}, {"search-again"}, {"search-reverse"}} {
		cmds = append(cmds, cmd{argv[0], argv[1:]})
	}
	for _, cm := range cmds {
		for _, enter := range []string{"copy-mode", "copy-mode -e"} {
			for _, from := range []string{"history-top", "history-bottom"} {
				if err := run(t, c, enter); err != nil {
					t.Fatal(err)
				}
				m := copyModeOf(t, c, "b0")
				// A search for search-again to repeat.
				if err := m.Command(x, "search-backward", []string{"some text"}, 1); err != nil || !m.search.Marking {
					t.Fatalf("priming search: %v, marking %v", err, m.search.Marking)
				}
				if err := m.Command(x, from, nil, 1); err != nil {
					t.Fatal(err)
				}
				if err := m.Command(x, cm.name, cm.args, math.MaxInt); err != nil {
					t.Fatalf("%s %q -N max: %v", cm.name, cm.args, err)
				}
				what := fmt.Sprintf("%s, %s %q -N max", enter, cm.name, cm.args)
				if m.grid.scans > 1 || m.grid.read > scanAfter+m.grid.sy {
					t.Errorf("%s from %s: %d text passes, %d rows read cell by cell", what, from, m.grid.scans, m.grid.read)
				}
				if c.paneModes["b0"] == m {
					c.exitPaneMode("b0")
				}
				if tf, rf := fr.freed(m); tf != 1 || rf != 1 {
					t.Errorf("%s from %s: freed %d and %d", what, from, tf, rf)
				}
			}
		}
	}
	if fr.usedAfter != 0 {
		t.Errorf("%d calls on a freed terminal", fr.usedAfter)
	}
}

// On a real 100,000-row copy, entered once, the commands that go far and
// the search commands, with the largest count, still make one text pass
// and read a handful of rows by cells; the copy stays compressed.
func TestCopyModeHugeCountsLarge(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 100,000-row terminal")
	}
	old := copymode.SearchBudget
	copymode.SearchBudget = 50 * time.Millisecond // repeats run to the budget
	defer func() { copymode.SearchBudget = old }()
	c, _ := bigClient(t)
	x := c.newCtx(SrcPrompt)
	if err := run(t, c, "copy-mode"); err != nil {
		t.Fatal(err)
	}
	m := copyModeOf(t, c, "b0")
	resident := func() uint64 {
		mu, err := m.term.MemoryUsage()
		if err != nil {
			t.Fatal(err)
		}
		return mu.Total().ResidentBytes
	}
	entry := resident()
	for _, argv := range [][]string{{"history-top"}, {"next-paragraph"}, {"page-down"}, {"history-bottom"}, {"previous-paragraph"},
		{"halfpage-up"}, {"scroll-up"}, {"cursor-down"}, {"next-word"}, {"previous-space"},
		{"search-forward", "line 05"}, {"search-backward", "zzz"}, {"search-forward-text", "line 099999"},
		{"search-backward-text", "here"}, {"search-again"}, {"search-reverse"}} {
		if err := m.Command(x, argv[0], argv[1:], math.MaxInt); err != nil && !errors.Is(err, copymode.ErrSearchTimeout) {
			t.Errorf("%v -N max: %v", argv, err)
		}
		if m.grid.scans > 1 || m.grid.read > scanAfter+m.grid.sy {
			t.Errorf("%v -N max: %d text passes, %d rows read cell by cell", argv, m.grid.scans, m.grid.read)
		}
	}
	if after := resident(); after > 2*entry+1<<20 {
		t.Errorf("copy resident %d after, %d on entry", after, entry)
	}
}

// Exiting from a command that read a lot of the history (so the clone
// would be compressed again) touches nothing after the free.
func TestCopyModeExitAfterHeavyCommand(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 100,000-row terminal")
	}
	fr := countFrees(t)
	c, _ := bigClient(t)
	for _, line := range []string{"copy-mode -e", "send-keys -X history-top", "send-keys -X -N 100000 page-down"} {
		if err := run(t, c, line); err != nil {
			t.Fatal(err)
		}
	}
	if c.paneModes["b0"] != nil || fr.usedAfter != 0 || len(fr.terms) != 1 {
		t.Errorf("mode %v, %d uses after free, %d terminals freed", c.paneModes["b0"], fr.usedAfter, len(fr.terms))
	}
}

// The text pass failing falls back to reading cells, for blankness too, and
// isn't tried again.
func TestTermGridScanFails(t *testing.T) {
	calls := 0
	old := formatScreen
	formatScreen = func(*libghostty.Terminal) ([]byte, error) {
		calls++
		return nil, fmt.Errorf("injected")
	}
	defer func() { formatScreen = old }()
	term, err := libghostty.NewTerminal(libghostty.WithSize(10, 4), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	for i := range 100 {
		if i%3 == 0 {
			term.VTWrite([]byte("\r\n"))
		} else {
			fmt.Fprintf(term, "row %d\r\n", i)
		}
	}
	g := newTermGrid(term)
	for y := range g.rows {
		if blank(g, y) != (y%3 == 0 && y < 100 || y >= 100) {
			t.Errorf("row %d: Blank %v", y, blank(g, y))
		}
	}
	if calls != 1 {
		t.Errorf("formatter tried %d times", calls)
	}
}

// Entering at a pending wrap (the program printed to the last column)
// puts the cursor one past the last column, as tmux does.
func TestCopyModeEnterPendingWrap(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	src, _ := libghostty.NewTerminal(libghostty.WithSize(20, 5), libghostty.WithMaxScrollbackBytes(1<<20))
	defer src.Close()
	src.VTWrite([]byte("$ " + strings.Repeat("y", 18)))
	snap, _ := src.Snapshot()
	p, _ := pane.New("b0", 7)
	defer p.Close()
	p.Feed(append(snap, fmt.Sprintf(resizeMsg, 20, 5)...))
	c.panes["b0"] = &paneState{p: p}
	press(c, "ctrl+b", "[")
	if got := copyModeOf(t, c, "b0").v.Cursor(); got != (copymode.Pos{Y: 0, X: 20}) {
		t.Errorf("cursor %+v", got)
	}
}

// Enter and C-j leave copy mode (tmux's copy-pipe-and-cancel, with no
// selection to copy).
func TestCopyModeEnterKey(t *testing.T) {
	for _, k := range []string{"Enter", "C-j"} {
		c, _ := copyClient(t)
		press(c, "ctrl+b", "[", "k", k)
		if c.paneModes["b0"] != nil {
			t.Errorf("%s didn't exit", k)
		}
	}
}
