package client

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RESPRiT/trex/internal/rex"
)

// shiftedGolden is a float golden as drawn with the status line at the
// top: its status row first, its other rows one lower, the cursor too.
func shiftedGolden(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "floats", name+".golden"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	rows, cur := lines[:len(lines)-1], lines[len(lines)-1]
	var x, y int
	var vis bool
	if _, err := fmt.Sscanf(cur, "cursor %d,%d visible %v", &x, &y, &vis); err != nil {
		t.Fatal(err)
	}
	out := append([]string{rows[len(rows)-1]}, rows[:len(rows)-1]...)
	return strings.Join(out, "\n") + "\n" + fmt.Sprintf("cursor %d,%d visible %v\n", x, y+1, vis)
}

// With status-position top, floats are laid out in the pane area: each
// frame is the bottom one's, shifted down a row under the status line,
// floats' boxes and labels included.
func TestFloatFramesTop(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(v *rex.View)
	}{
		{"overlap", nil},
		{"overlap-tiled-focus", func(v *rex.View) { v.Windows[0].FocusedBlockID = blkR }},
		{"float-zoom", func(v *rex.View) { v.Windows[0].ZoomedBlockID = blkA }},
		{"covered", func(v *rex.View) { viewLayerOf(v, blkA).Bounds = [4]float64{0.4, 0.4, 0.3, 0.3} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := floatClient(t, 40, 14, tc.edit, "")
			mustRun(t, c, "set -g status-position top")
			f, err := c.frame()
			if err != nil {
				t.Fatal(err)
			}
			if got, want := frameText(f), shiftedGolden(t, tc.name); got != want {
				t.Errorf("got\n%swant\n%s", got, want)
			}
		})
	}
}

// Hit testing through floats and borders with the row at the top: every
// cell hits what the cell a row above it hits with the row at the bottom.
func TestFloatHitTop(t *testing.T) {
	bottom, _ := floatClient(t, 40, 14, nil, "")
	redraw(t, bottom)
	top, _ := floatClient(t, 40, 14, nil, "")
	mustRun(t, top, "set -g status-position top")
	redraw(t, top)
	for y := range 13 {
		for x := range 40 {
			if got, want := top.hit(x, y+1), bottom.hit(x, y); got != want {
				t.Fatalf("hit(%d, %d) = %+v at the top, %+v at (%d, %d) at the bottom", x, y+1, got, want, x, y)
			}
		}
	}
	if h := top.hit(5, 0); h.Kind != hitStatus {
		t.Errorf("row 0: %+v", h)
	}
}

// The focus alert follows the row: at the top with status-position top;
// with status off it takes the row the status line would have, over the
// panes, for as long as it holds, and goes when the focus shows again.
func TestFocusAlertRow(t *testing.T) {
	cover := func(v *rex.View) { viewLayerOf(v, blkA).Bounds = [4]float64{0.4, 0.4, 0.3, 0.3} }
	c, _ := floatClient(t, 40, 14, cover, "")
	mustRun(t, c, "set -g status-position top")
	f, _ := c.frame()
	if got := rowText(f, 0); !strings.Contains(got, "focus: hidden pane") {
		t.Errorf("top: %q", got)
	}
	mustRun(t, c, "set -g status off")
	f, _ = c.frame()
	if got := rowText(f, 0); !strings.Contains(got, "focus: hidden pane") || strings.Contains(got, "[fl]") {
		t.Errorf("off, top: row 0 %q", got)
	}
	mustRun(t, c, "set -g status-position bottom")
	f, _ = c.frame()
	if got := rowText(f, 13); !strings.Contains(got, "focus: hidden pane") || c.lay.Area.H != 14 {
		t.Errorf("off, bottom: row 13 %q, area %+v", got, c.lay.Area)
	}
	if got := rowText(f, 0); strings.Contains(got, "focus") {
		t.Errorf("off, bottom: row 0 %q", got)
	}
	// The focus shows again: the panes have the row back.
	c.view.Windows[0].FocusedBlockID = blkL
	c.applyView()
	f, _ = c.frame()
	if got := rowText(f, 13); strings.Contains(got, "focus") {
		t.Errorf("off, focus shown: row 13 %q", got)
	}
}

// With status off, a message over the panes' row hides a cursor on that
// row (the alert and reconnecting… take the row the same way).
func TestStatusOffCursorUnderMessage(t *testing.T) {
	c, _ := floatClient(t, 40, 2, func(v *rex.View) {
		v.Windows[0].FocusedBlockID = blkL
		viewLayerOf(v, blkA).State = "minimized"
		viewLayerOf(v, blkB1).State = "minimized"
	}, "")
	mustRun(t, c, "set -g status off")
	for b := range fill {
		for _, lp := range c.lay.Panes {
			if lp.BlockID == b {
				c.panes[b] = &paneState{p: filledPane(t, b, "", lp.Rect.W, lp.Rect.H)}
			}
		}
	}
	f, _ := c.frame()
	if !f.Cursor.Visible || f.Cursor.Y != 1 {
		t.Fatalf("cursor %+v, want on row 1", f.Cursor)
	}
	c.flash("hi")
	f, _ = c.frame()
	if f.Cursor.Visible || !strings.HasPrefix(rowText(f, 1), "hi") {
		t.Errorf("under a message: cursor %+v, row 1 %q", f.Cursor, rowText(f, 1))
	}
}

// A pane's prompt whose pane's last row is under a float goes on the
// status row at the top too.
func TestPanePromptUnderFloatTop(t *testing.T) {
	c, _ := floatClient(t, 40, 14, func(v *rex.View) {
		v.Windows[0].FocusedBlockID = blkL
		viewLayerOf(v, blkA).Bounds = [4]float64{0, 0.5, 0.3, 0.5}
	}, "")
	mustRun(t, c, "set -g status-position top")
	if err := runCmd(c, SrcKey, "command-prompt -P -p go"); err != nil {
		t.Fatal(err)
	}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	if f.Cursor.Y != 0 || !strings.HasPrefix(rowText(f, 0), "go") {
		t.Errorf("prompt at row %d, row 0 %q", f.Cursor.Y, rowText(f, 0))
	}
}

// With status off, a dropped connection shows "reconnecting…" on the row
// the status line would have, over the panes, until it is back.
func TestStatusOffReconnecting(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	mustRun(t, c, "set -g status off")
	c.rc.down = true
	if rows := frameRows(t, c); !strings.HasPrefix(rows[9], "reconnecting…") {
		t.Errorf("down: row 9 %q", rows[9])
	}
	c.rc.down = false
	if rows := frameRows(t, c); strings.Contains(rows[9], "reconnecting") {
		t.Errorf("back: row 9 %q", rows[9])
	}
}
