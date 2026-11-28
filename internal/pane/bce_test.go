package pane

import (
	"testing"

	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/render"
)

// A pane whose mirror is built from the server's snapshot, as at attach,
// holds the background-only cells the server's terminal holds (erased
// with a background colour set: palette and RGB), and they are drawn
// with their backgrounds; so is copy mode's clone of it.
func TestSnapshotBackgroundOnly(t *testing.T) {
	src, err := libghostty.NewTerminal(libghostty.WithSize(20, 5))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	src.VTWrite([]byte("\x1b[44m\x1b[2J\x1b[H\x1b[0mtext\x1b[3;1H\x1b[48;2;10;20;30m\x1b[K\x1b[5;1H\x1b[48;5;200m\x1b[K\x1b[0m"))
	p := feedReady(t, src, "")

	blue := render.Color{Kind: render.ColorPalette, V: 4}
	want := func(x, y int) render.Color {
		switch {
		case y == 0 && x < 4:
			return render.Color{} // text, written after the reset
		case y == 2:
			return render.Color{Kind: render.ColorRGB, V: 0x0a141e}
		case y == 4:
			return render.Color{Kind: render.ColorPalette, V: 200}
		}
		return blue
	}
	d, err := render.NewPaneDrawer()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	check := func(name string, term *libghostty.Terminal, rs *libghostty.RenderState) {
		t.Helper()
		if err := rs.Update(term); err != nil {
			t.Fatal(err)
		}
		f := render.NewFrame(20, 5)
		if _, err := d.Draw(f, rs, 0, 0, 20, 5, false, render.Links{}); err != nil {
			t.Fatal(err)
		}
		for y := range 5 {
			for x := range 20 {
				c := f.At(x, y)
				if c.Style.Bg != want(x, y) || (y > 0 || x >= 4) && c.Text != " " {
					t.Errorf("%s: cell %d,%d: %+v, want background %+v", name, x, y, c, want(x, y))
				}
			}
		}
	}
	check("snapshot", p.Term, p.Render)

	clone, err := p.Clone()
	if err != nil {
		t.Fatal(err)
	}
	defer clone.Close()
	rs, err := libghostty.NewRenderState()
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	check("clone", clone, rs)
}
