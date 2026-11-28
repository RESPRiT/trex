package client

import (
	"fmt"
	"slices"
	"testing"

	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
)

// fedPane builds a ready 20x5 pane whose terminal was fed s.
func fedPane(t *testing.T, block, s string) *pane.Pane {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(20, 5), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	src.VTWrite([]byte(s))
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

// Copy mode over cells erased with a background colour (background-only
// cells, which hold no text): the text shown, searched, selected and
// copied is that of the same screen erased without one. The cells keep
// their background in the pane's and copy mode's drawing, but where
// selected: the highlight replaces it.
func TestCopyModeBackgroundOnly(t *testing.T) {
	const screen = "ab%[1]s\x1b[K\r\n%[1]s\x1b[2K\r\n\x1b[0mcd  ef%[1]s\x1b[K\r\n\x1b[0m$ "
	type result struct {
		rows         []string
		sent         []string
		found        int
		normal, copy *render.Frame
		x0, y0       int // b0's top left in the frames
	}
	run := func(sgr string) result {
		c, _ := testClient(t, "ctrl+b")
		addDrawer(t, c)
		c.panes["b0"] = &paneState{p: fedPane(t, "b0", fmt.Sprintf(screen, sgr))}
		var res result
		res.x0, res.y0 = c.lay.Panes[0].Rect.X, c.lay.Panes[0].Rect.Y
		var err error
		if res.normal, err = c.frame(); err != nil {
			t.Fatal(err)
		}
		press(c, "ctrl+b", "[")
		m := copyModeOf(t, c, "b0")
		if err := m.Command(c.newCtx(SrcPrompt), "search-backward", []string{"d  e"}, 1); err != nil {
			t.Fatal(err)
		}
		res.found = m.v.Cursor().X
		press(c, "Escape", "g", "0", "v", "j", "j", "$")
		res.rows, _ = paneRows(t, c)
		if res.copy, err = c.frame(); err != nil {
			t.Fatal(err)
		}
		press(c, "y")
		res.sent = sent(c)
		return res
	}
	coloured, plain := run("\x1b[44m"), run("\x1b[0m")
	if want := []string{osc52("ab\n\ncd  ef")}; !slices.Equal(coloured.sent, want) || !slices.Equal(plain.sent, want) {
		t.Errorf("copied %q (coloured), %q (plain), want %q", coloured.sent, plain.sent, want)
	}
	if !slices.Equal(coloured.rows, plain.rows) {
		t.Errorf("rows %q, plain %q", coloured.rows, plain.rows)
	}
	if coloured.found != plain.found || coloured.found != 1 {
		t.Errorf("search found column %d, plain %d", coloured.found, plain.found)
	}

	blue := render.Style{Bg: render.Color{Kind: render.ColorPalette, V: 4}}
	for _, tc := range []struct {
		name string
		res  result
		f    *render.Frame
		x, y int
		want render.Style
	}{
		{"pane", coloured, coloured.normal, 10, 0, blue},
		{"pane", coloured, coloured.normal, 5, 1, blue},
		{"pane", plain, plain.normal, 5, 1, render.Style{}},
		{"selected", coloured, coloured.copy, 10, 0, styleSelection},
		{"selected", coloured, coloured.copy, 10, 1, styleSelection},
		{"selected", coloured, coloured.copy, 3, 2, styleSelection},
		{"past the selection", coloured, coloured.copy, 10, 2, blue},
		{"past the selection, plain", plain, plain.copy, 10, 2, render.Style{}},
	} {
		if c := tc.f.At(tc.res.x0+tc.x, tc.res.y0+tc.y); c.Style != tc.want || c.Text != " " {
			t.Errorf("%s: cell %d,%d: %+v, want style %+v", tc.name, tc.x, tc.y, c, tc.want)
		}
	}
}
