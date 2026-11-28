package copymode

import "strings"

// testGrid is a Grid built from text the way a terminal lays it out.
type testGrid struct {
	cols  int
	lines []Line
}

func (g *testGrid) Size() (int, int) { return g.cols, len(g.lines) }

func (g *testGrid) Line(y int) Line {
	if y < 0 || y >= len(g.lines) {
		return Line{}
	}
	return g.lines[y]
}

// runeWidth is enough of wcwidth for the tests: CJK is two cells.
func runeWidth(r rune) int {
	switch {
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff, r >= 0xff00 && r <= 0xff60, r >= 0xffe0 && r <= 0xffe6:
		return 2
	}
	return 1
}

// newGrid lays out text (lines separated by \n) in a grid cols wide,
// wrapping long lines as a terminal does: a wide character that doesn't
// fit at the end of a row leaves a blank cell and moves to the next row.
// The grid has at least minRows rows, padded with blank ones.
func newGrid(cols, minRows int, text string) *testGrid {
	g := &testGrid{cols: cols}
	for _, s := range strings.Split(text, "\n") {
		var row []Cell
		for _, r := range s {
			w := runeWidth(r)
			if len(row)+w > cols {
				if len(row) < cols {
					row = append(row, Cell{Text: " ", Width: 1})
				}
				g.lines = append(g.lines, Line{Cells: row, Wrapped: true})
				row = nil
			}
			row = append(row, Cell{Text: string(r), Width: uint8(w)})
			if w == 2 {
				row = append(row, Cell{Width: 0})
			}
		}
		g.lines = append(g.lines, Line{Cells: row})
	}
	for len(g.lines) < minRows {
		g.lines = append(g.lines, Line{})
	}
	return g
}
