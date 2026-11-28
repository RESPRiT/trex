package client

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
)

// linkPane builds a ready 20x5 pane whose terminal has printed n lines,
// line i "L<i>" linked to https://e.com/<i> and then " plain", and then a
// "$ " prompt.
func linkPane(t *testing.T, block string, n int) *pane.Pane {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(20, 5), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	for i := range n {
		fmt.Fprintf(src, "\x1b]8;;https://e.com/%d\x1b\\L%03d\x1b]8;;\x1b\\ plain\r\n", i, i)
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

// frameURIs draws f with a fresh Renderer and reads each cell's link
// back from the OSC 8 sequences it wrote: the URI open when the cell was
// written, by cell index, "" for none. The frame says how the text
// written splits into cells.
func frameURIs(t *testing.T, f *render.Frame) []string {
	t.Helper()
	var out bytes.Buffer
	if err := render.New(&out).Draw(f); err != nil {
		t.Fatal(err)
	}
	b := out.String()
	uris := make([]string, len(f.Cells))
	csi := regexp.MustCompile(`^\x1b\[([0-9;?<>= ]*)([A-Za-z])`)
	x, y, open := 0, 0, ""
	for len(b) > 0 {
		if m := csi.FindStringSubmatch(b); m != nil {
			if m[2] == "H" {
				row, col, _ := strings.Cut(m[1], ";")
				y, x = 0, 0
				if row != "" {
					y, _ = strconv.Atoi(row)
					x, _ = strconv.Atoi(col)
					y, x = y-1, x-1
				}
			}
			b = b[len(m[0]):]
			continue
		}
		if rest, ok := strings.CutPrefix(b, "\x1b]8;"); ok {
			body, after, ok := strings.Cut(rest, "\x1b\\")
			if !ok {
				t.Fatalf("unterminated OSC 8 in %q", b)
			}
			_, open, _ = strings.Cut(body, ";")
			b = after
			continue
		}
		c := f.At(x, y)
		if c.Width == 0 || !strings.HasPrefix(b, c.Text) {
			t.Fatalf("at (%d,%d) wrote %.20q, the frame has %q", x, y, b, c.Text)
		}
		uris[y*f.W+x] = open
		if c.Width == 2 {
			uris[y*f.W+x+1] = open
		}
		b = b[len(c.Text):]
		x += int(c.Width)
	}
	if open != "" {
		t.Fatalf("frame ended inside link %q", open)
	}
	return uris
}

// checkLinks fails unless each row of b0 in f that starts "L<i>" has those
// four cells linked to https://e.com/<i>, as the renderer writes them, and
// nothing after them linked, and returns the line numbers seen and the
// links of the first row.
func checkLinks(t *testing.T, c *Client, f *render.Frame) (lines []int, first []*render.Link) {
	t.Helper()
	uris := frameURIs(t, f)
	r := c.lay.Panes[0].Rect
	for y := r.Y; y < r.Y+r.H; y++ {
		var b strings.Builder
		for x := r.X; x < r.X+4; x++ {
			b.WriteString(f.At(x, y).Text)
		}
		n, err := strconv.Atoi(strings.TrimPrefix(b.String(), "L"))
		if err != nil {
			for x := r.X; x < r.X+r.W; x++ {
				if f.At(x, y).Link != nil {
					t.Errorf("row %d (%q): cell %d linked", y, b.String(), x)
				}
			}
			continue
		}
		lines = append(lines, n)
		l := f.At(r.X, y).Link
		if l == nil {
			t.Errorf("row %d (L%03d): no link", y, n)
			continue
		}
		var row []*render.Link
		for x := r.X; x < r.X+r.W; x++ {
			row = append(row, f.At(x, y).Link)
		}
		for x, cl := range row {
			if want := x < 4; (cl == l) != want || (!want && cl != nil) {
				t.Errorf("row %d (L%03d): cell %d has link %p, first %p", y, n, x, cl, l)
			}
			want := ""
			if x < 4 {
				want = fmt.Sprintf("https://e.com/%d", n)
			}
			if got := uris[y*f.W+r.X+x]; got != want {
				t.Errorf("row %d (L%03d): cell %d linked to %q, want %q", y, n, x, got, want)
			}
		}
		if first == nil {
			first = row
		}
	}
	return lines, first
}

// Links reach the frame from the pane, and in copy mode from its clone,
// on the right rows once scrolled back; the selection's restyling keeps
// them. Links are told apart by pointer, and the drawer gives one URI in
// one scope the same pointer, so the copy's links match the pane's.
func TestFrameLinks(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	c.panes["b0"] = &paneState{p: linkPane(t, "b0", 30)}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	lines, live := checkLinks(t, c, f)
	if fmt.Sprint(lines) != "[26 27 28 29]" {
		t.Fatalf("live rows %v", lines)
	}

	if err := run(t, c, "copy-mode -u"); err != nil {
		t.Fatal(err)
	}
	f, err = c.frame()
	if err != nil {
		t.Fatal(err)
	}
	lines, _ = checkLinks(t, c, f)
	if fmt.Sprint(lines) != "[23 24 25 26 27]" {
		t.Fatalf("copy-mode rows %v", lines)
	}
	if err := run(t, c, "send -X -N 3 page-down"); err != nil {
		t.Fatal(err)
	}
	if err := run(t, c, "copy-mode"); err != nil {
		t.Fatal(err)
	}
	if err := run(t, c, "send -X top-line"); err != nil {
		t.Fatal(err)
	}
	if err := run(t, c, "send -X begin-selection"); err != nil {
		t.Fatal(err)
	}
	if err := run(t, c, "send -X end-of-line"); err != nil {
		t.Fatal(err)
	}
	f, err = c.frame()
	if err != nil {
		t.Fatal(err)
	}
	r := c.lay.Panes[0].Rect
	if f.At(r.X+1, r.Y).Style == (render.Style{}) {
		t.Fatalf("top row not selected: %+v", f.At(r.X+1, r.Y))
	}
	lines, sel := checkLinks(t, c, f)
	if fmt.Sprint(lines) != "[26 27 28 29]" {
		t.Fatalf("copy-mode rows at the bottom %v", lines)
	}
	if sel[0] != live[0] {
		t.Errorf("the copy's link %p isn't the pane's %p", sel[0], live[0])
	}
}

// drawSettled draws frames as the loop does until none is pending, and
// returns the last.
func drawSettled(t *testing.T, c *Client) *render.Frame {
	t.Helper()
	for range 100 {
		c.dirty = false
		if err := c.draw(); err != nil {
			t.Fatal(err)
		}
		if !c.dirty {
			f, err := c.frame()
			if err != nil {
				t.Fatal(err)
			}
			if c.pd.Pending() {
				t.Fatal("a frame after a settled one was pending")
			}
			return f
		}
	}
	t.Fatal("frames stayed pending")
	return nil
}

// sameAsTerm fails unless each cell of b0's rect in f is written with
// the URI term's viewport has under it, looked up directly.
func sameAsTerm(t *testing.T, ctx string, c *Client, f *render.Frame, term *libghostty.Terminal) {
	t.Helper()
	uris := frameURIs(t, f)
	r := c.lay.Panes[0].Rect
	cols, _ := term.Cols()
	rows, _ := term.Rows()
	for y := 0; y < r.H && y < int(rows); y++ {
		for x := 0; x < r.W && x < int(cols); x++ {
			want := ""
			if ref, err := term.GridRef(libghostty.Point{Tag: libghostty.PointTagViewport, X: uint16(x), Y: uint32(y)}); err == nil {
				want, _ = ref.HyperlinkURI()
			}
			if f.At(r.X+x, r.Y+y).Width == 0 {
				continue
			}
			if got := uris[(r.Y+y)*f.W+r.X+x]; got != want {
				t.Errorf("%s: cell (%d,%d) %q: link %q, terminal %q", ctx, x, y, f.At(r.X+x, r.Y+y).Text, got, want)
			}
		}
	}
}

// Copy mode's links stay right through the row cache: entering, scrolling,
// a resize that leaves the rect smaller than the copy (drawn through the
// scratch frame), refresh-now's fresh clone, and leaving. A settled frame
// leaves nothing pending, so the loop doesn't spin.
func TestCopyModeLinksCached(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	p := linkPane(t, "b0", 40)
	c.panes["b0"] = &paneState{p: p}
	f := drawSettled(t, c)
	sameAsTerm(t, "live", c, f, p.Term)
	checkLinks(t, c, f)

	if err := run(t, c, "copy-mode -u"); err != nil {
		t.Fatal(err)
	}
	m := copyModeOf(t, c, "b0")
	f = drawSettled(t, c)
	sameAsTerm(t, "copy mode", c, f, m.term)
	if lines, _ := checkLinks(t, c, f); fmt.Sprint(lines) != "[33 34 35 36 37]" {
		t.Errorf("copy mode rows %v", lines)
	}
	for _, cmd := range []string{"send -X -N 4 scroll-up", "send -X history-top", "send -X -N 2 page-down"} {
		if err := run(t, c, cmd); err != nil {
			t.Fatal(err)
		}
		f = drawSettled(t, c)
		sameAsTerm(t, cmd, c, f, m.term)
		checkLinks(t, c, f)
	}

	// The pane grows past its rect: the copy follows, drawn through the
	// scratch frame.
	if err := p.Feed([]byte(fmt.Sprintf(resizeMsg, 30, 8))); err != nil {
		t.Fatal(err)
	}
	f = drawSettled(t, c)
	if m.grid.sx != 30 || m.scratch == nil {
		t.Fatalf("copy not resized: %d columns", m.grid.sx)
	}
	if lines, _ := checkLinks(t, c, f); len(lines) == 0 {
		t.Error("no linked rows after the resize")
	}
	if err := p.Feed([]byte(fmt.Sprintf(resizeMsg, 20, 5))); err != nil {
		t.Fatal(err)
	}
	f = drawSettled(t, c)
	sameAsTerm(t, "resized back", c, f, m.term)
	checkLinks(t, c, f)

	// refresh-now swaps in a fresh clone of the pane, which has moved on.
	old := m.term
	p.Feed([]byte("\r\n\x1b]8;;https://e.com/999\x1b\\L999\x1b]8;;\x1b\\ plain\r\n"))
	if err := run(t, c, "send -X refresh-now"); err != nil {
		t.Fatal(err)
	}
	if m.term == old {
		t.Fatal("refresh-now kept the clone")
	}
	if err := run(t, c, "send -X history-bottom"); err != nil {
		t.Fatal(err)
	}
	f = drawSettled(t, c)
	sameAsTerm(t, "refreshed", c, f, m.term)
	checkLinks(t, c, f)

	press(c, "q")
	if c.paneModes["b0"] != nil {
		t.Fatal("still in copy mode")
	}
	f = drawSettled(t, c)
	sameAsTerm(t, "left", c, f, p.Term)
	checkLinks(t, c, f)
}

// wideLinkPane builds a ready pane cols×5 whose 12 lines are each pre
// a's, then wide characters linked to https://w to the end of the line.
func wideLinkPane(t *testing.T, cols, pre int) *pane.Pane {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(uint16(cols), 5), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	line := strings.Repeat("a", pre) + "\x1b]8;;https://w\x1b\\" + strings.Repeat("日", (cols-pre)/2) + "\x1b]8;;\x1b\\"
	for i := range 12 {
		if i > 0 {
			src.VTWrite([]byte("\r\n"))
		}
		src.VTWrite([]byte(line))
	}
	snap, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	p, err := pane.New("b0", 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if err := p.Feed(append(snap, fmt.Sprintf(resizeMsg, cols, 5)...)); err != nil || !p.Ready() {
		t.Fatalf("pane not ready: %v", err)
	}
	return p
}

// Where copy mode turns a linked wide character into a space, at the
// rect's edge when the copy is wider than the rect and left of the
// position indicator, the space keeps the link.
func TestCopyModeClippedWideKeepsLink(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	r := c.lay.Panes[0].Rect

	// Wider than the rect: a wide character on its last column.
	c.panes["b0"] = &paneState{p: wideLinkPane(t, r.W+6, r.W-1)}
	if err := run(t, c, "copy-mode"); err != nil {
		t.Fatal(err)
	}
	f := drawSettled(t, c)
	if m := copyModeOf(t, c, "b0"); m.scratch == nil {
		t.Fatal("not drawn through the scratch frame")
	}
	cell := f.At(r.X+r.W-1, r.Y+1)
	if cell.Text != " " || cell.Link == nil {
		t.Errorf("clipped at the edge: %+v", cell)
	}
	press(c, "q")

	// Left of the position indicator, for both alignments of the wide
	// characters: one of them puts a character's left half next to it.
	cut := 0
	for pre := range 2 {
		c.panes["b0"] = &paneState{p: wideLinkPane(t, r.W, pre)}
		if err := run(t, c, "copy-mode"); err != nil {
			t.Fatal(err)
		}
		m := copyModeOf(t, c, "b0")
		oy, hsize := m.v.Position()
		x0 := r.X + r.W - len(fmt.Sprintf("[%d/%d]", oy, hsize))
		f := drawSettled(t, c)
		if cell := f.At(x0-1, r.Y); cell.Width == 1 && cell.Text == " " {
			cut++
			if cell.Link == nil {
				t.Errorf("pre %d: the space left of the position has no link", pre)
			}
		}
		press(c, "q")
	}
	if cut != 1 {
		t.Errorf("%d cuts left of the position", cut)
	}
}

// screenPane builds a ready cols×rows pane whose every cell is an x
// linked to uri.
func screenPane(t *testing.T, cols, rows int, uri string) *pane.Pane {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(uint16(cols), uint16(rows)))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	src.VTWrite([]byte("\x1b]8;;" + uri + "\x1b\\"))
	for y := range rows {
		if y > 0 {
			src.VTWrite([]byte("\r\n"))
		}
		src.VTWrite([]byte(strings.Repeat("x", cols)))
	}
	src.VTWrite([]byte("\x1b]8;;\x1b\\"))
	snap, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	p, err := pane.New("b0", 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if err := p.Feed(append(snap, fmt.Sprintf(resizeMsg, cols, rows)...)); err != nil || !p.Ready() {
		t.Fatalf("pane not ready: %v", err)
	}
	return p
}

// A screen whose links take more than a frame's lookup budget is drawn
// again, frame after frame through the loop's dirty flag, until every
// cell has its link, and then no more while nothing changes.
func TestPendingRedraws(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	c.w, c.h = 200, 61
	c.applyView()
	r := c.lay.Panes[0].Rect
	uri := "https://example.com/" + strings.Repeat("p", 1980)
	c.panes["b0"] = &paneState{p: screenPane(t, r.W, r.H, uri)}
	scr := c.r.(*fakeScreen)
	scr.frames = nil
	for len(scr.frames) < 100 {
		c.dirty = false
		if err := c.draw(); err != nil {
			t.Fatal(err)
		}
		if !c.dirty {
			break
		}
	}
	n := len(scr.frames)
	if n < 2 || n >= 100 {
		t.Fatalf("%d frames", n)
	}
	linked := func(f *render.Frame) int {
		uris, k := frameURIs(t, f), 0
		for y := r.Y; y < r.Y+r.H; y++ {
			for x := r.X; x < r.X+r.W; x++ {
				if got := uris[y*f.W+x]; got == uri {
					k++
				} else if got != "" {
					t.Fatalf("cell (%d,%d) linked to %.30q", x, y, got)
				}
			}
		}
		return k
	}
	if k := linked(scr.frames[0]); k == r.W*r.H {
		t.Fatalf("the first frame of %d had every link", n)
	}
	if k := linked(scr.frames[n-1]); k != r.W*r.H {
		t.Fatalf("after %d frames %d of %d cells linked", n, k, r.W*r.H)
	}
	// Settled: drawing again asks for no further frame.
	if err := c.draw(); err != nil || c.dirty {
		t.Fatalf("settled screen asked for another frame (%v)", err)
	}
	t.Logf("%d frames to link %d cells", n, r.W*r.H)
}
