package render

import (
	"bytes"
	"strings"
	"testing"
)

// fillScene fills f as the client draws a window another client sized:
// a 80x20 window of text at the top-left, middle dots (U+00B7, the fill
// outside it) everywhere else, and a status row.
func fillScene(f *Frame) {
	dot := Cell{Text: "·", Width: 1, Style: Style{Fg: Color{Kind: ColorPalette, V: 8}}, Fill: true}
	f.Fill(0, 0, f.W, f.H-1, dot)
	f.Fill(0, 0, 80, 20, Cell{Text: "a", Width: 1})
	f.Fill(0, f.H-1, f.W, 1, Cell{Text: " ", Width: 1, Style: Style{Bg: Color{Kind: ColorPalette, V: 2}}})
}

// A full redraw of a screen mostly of fill dots costs little more than
// their UTF-8 bytes: U+00B7 is East Asian Ambiguous, but a fill cell's
// width is trusted as box drawing's is (Renderer.uncertain), so no dot
// is followed by a cursor move. And the same frame again writes nothing.
func TestMiddleDotFillBytes(t *testing.T) {
	const w, h = 200, 60
	var out bytes.Buffer
	r := New(&out)
	f := NewFrame(w, h)
	fillScene(f)
	if err := r.Draw(f); err != nil {
		t.Fatal(err)
	}
	dots := w*(h-1) - 80*20
	text := 80*20 + w // the window's letters and the status row's spaces
	n := out.Len()
	t.Logf("full redraw: %d bytes for %d dots (%.2f bytes a dot over the text)", n, dots, float64(n-text)/float64(dots))
	if n > 2*dots+text+4*h*16 { // each dot's two bytes, the text, and a few sequences a row
		t.Errorf("full redraw wrote %d bytes for %d dots: a cursor move a dot?", n, dots)
	}
	if moves := strings.Count(out.String(), "H"); moves > 2*h {
		t.Errorf("full redraw placed the cursor %d times on %d rows", moves, h)
	}
	out.Reset()
	g := r.Spare(w, h)
	fillScene(g)
	if err := r.Draw(g); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("an unchanged frame wrote %q", out.String())
	}
}

// A middle dot in a pane's text (no Fill) is placed as any East Asian
// Ambiguous character: the cell after it is placed explicitly, as is the
// cell after a fill dot whose width isn't its Unicode width.
func TestMiddleDotInTextPlaced(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cells []Cell
		want  string
	}{
		{"pane text", []Cell{{Text: "a", Width: 1}, {Text: "·", Width: 1}, {Text: "b", Width: 1}}, "a·\x1b[1;3Hb"},
		{"fill", []Cell{{Text: "a", Width: 1}, {Text: "·", Width: 1, Fill: true}, {Text: "b", Width: 1}}, "a·b"},
		{"fill given two columns", []Cell{{Text: "·", Width: 2, Fill: true}, {Text: "b", Width: 1}}, "·\x1b[1;3Hb"},
	} {
		got := drawCells(t, nil, tc.cells...)
		if want := "\x1b[1;1H" + tc.want; !strings.Contains(got, want) {
			t.Errorf("%s: wrote %q, want %q in it", tc.name, got, want)
		}
	}
}
