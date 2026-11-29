package render

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"go.mitchellh.com/libghostty"
)

// uriOfLink is l's URI, "" for none.
func uriOfLink(l *Link) string {
	if l == nil {
		return ""
	}
	return l.uri
}

// sameFrame fails unless f and g hold the same cells, links compared by
// URI (two drawers make their own Links), unless ignoreLinks, and the
// same cursor.
func sameFrame(t *testing.T, ctx string, f, g *Frame, ignoreLinks bool) {
	t.Helper()
	for i := range f.Cells {
		a, b := f.Cells[i], g.Cells[i]
		ua, ub := uriOfLink(a.Link), uriOfLink(b.Link)
		a.Link, b.Link = nil, nil
		if a != b || !ignoreLinks && ua != ub {
			t.Fatalf("%s: cell %d,%d: kept rows %+v %q, read afresh %+v %q", ctx, i%f.W, i/f.W, a, ua, b, ub)
		}
	}
	if f.Cursor != g.Cursor {
		t.Fatalf("%s: cursor %+v, read afresh %+v", ctx, f.Cursor, g.Cursor)
	}
}

// randomVT is a burst of program output for a w×h terminal: text of
// every width with styles and links, cursor moves, erases, inserts and
// deletes, scrolling and scroll regions, screen switches, resets.
func randomVT(rng *rand.Rand, w, h int) string {
	words := []string{"x", "yy", "日本", "é", " ", "zzzz", "👍🏽", "🇩🇪", "a‍b", "ﾊ", "\t", "wrap-me-around-the-edge"}
	uris := []string{"https://a", "https://b", "ftp://no", "mailto:x@y", ""}
	var b strings.Builder
	for range 1 + rng.IntN(6) {
		switch rng.IntN(16) {
		case 0:
			fmt.Fprintf(&b, "\x1b[%d;%dH", 1+rng.IntN(h), 1+rng.IntN(w))
		case 1:
			b.WriteString("\r\n")
		case 2:
			b.WriteString([]string{"\x1b[K", "\x1b[1K", "\x1b[2K", "\x1b[J", "\x1b[2J", "\x1b[L", "\x1b[M", "\x1b[P", "\x1b[@", "\x1b[S", "\x1b[T", "\x1b[X", "\x1b[3@", "\x1b[2M"}[rng.IntN(14)])
		case 3:
			fmt.Fprintf(&b, "\x1b[%d;%dr", 1+rng.IntN(h), 1+rng.IntN(h))
		case 4:
			b.WriteString([]string{"\x1b[?1049h", "\x1b[?1049l", "\x1b[?47h", "\x1b[?47l", "\x1b[r", "\x1bM", "\x1bD", "\x1bE"}[rng.IntN(8)])
		case 5:
			b.WriteString([]string{"\x1bc", "\x1b[!p", "\x1b[?7l", "\x1b[?7h", "\x1b[?25l", "\x1b[?25h", "\x1b[5 q", "\x1b[0 q", "\x1b]4;1;rgb:ff/00/00\x1b\\"}[rng.IntN(9)])
		case 6:
			fmt.Fprintf(&b, "\x1b[%dm", []int{0, 1, 2, 3, 4, 7, 9, 31, 42, 91, 104, 39, 49}[rng.IntN(13)])
		case 7:
			fmt.Fprintf(&b, "\x1b[48;5;%dm\x1b[K\x1b[0m", rng.IntN(256)) // background colour erase
		case 8:
			fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%dm", rng.IntN(256), rng.IntN(256), rng.IntN(256))
		case 9:
			for range 1 + rng.IntN(3*w) {
				b.WriteByte(byte('a' + rng.IntN(26)))
			}
		default:
			if rng.IntN(3) == 0 {
				fmt.Fprintf(&b, "\x1b]8;;%s\x1b\\", uris[rng.IntN(len(uris))])
			}
			for range 1 + rng.IntN(4) {
				b.WriteString(words[rng.IntN(len(words))])
			}
			if rng.IntN(2) == 0 {
				b.WriteString("\x1b]8;;\x1b\\")
			}
		}
	}
	return b.String()
}

// TestRowCacheDifferential draws random sequences of program output,
// scrolling, resizes, viewport moves, screen switches, held updates and
// copy-mode-like second render states, each frame twice: by a drawer
// that keeps rows (the one trex uses) and by one that reads every row
// afresh (reread, the drawer before rows were kept). The frames must be
// identical, cell for cell, in frames already holding other content,
// with the pane's rectangle anywhere, cut by the frame's edges or not.
// It is the guard against a kept row that is stale.
func TestRowCacheDifferential(t *testing.T) {
	setBudget(t, 1<<30) // no frame left pending: the two drawers then look up alike
	for seq := range 40 {
		rng := rand.New(rand.NewPCG(uint64(seq), 11))
		kept, fresh := newDrawer(t), newDrawer(t)
		fresh.reread = true
		cols, rows := 3+rng.IntN(30), 2+rng.IntN(12)
		term := paneTerm(t, cols, rows, "")
		rs, err := libghostty.NewRenderState()
		if err != nil {
			t.Fatal(err)
		}
		// A copy mode: a clone of the terminal, with its own render
		// state, drawn for the same scope for a while.
		var clone *libghostty.Terminal
		var crs *libghostty.RenderState
		fw, fh := 10+rng.IntN(40), 4+rng.IntN(16)
		for frame := range 150 {
			ctx := fmt.Sprintf("seq %d frame %d", seq, frame)
			for range rng.IntN(4) {
				term.VTWrite([]byte(randomVT(rng, cols, rows)))
			}
			switch rng.IntN(25) {
			case 0:
				cols, rows = 3+rng.IntN(30), 2+rng.IntN(12)
				_ = term.Resize(uint16(cols), uint16(rows), 0, 0)
			case 1:
				_ = term.ScrollViewportDelta(rng.IntN(9) - 4)
			case 2:
				_ = term.ScrollViewportBottom()
			case 3:
				kept.Invalidate()
			case 4:
				fw, fh = 10+rng.IntN(40), 4+rng.IntN(16)
			case 5: // enter copy mode, or refresh it
				if clone != nil {
					clone.Close()
				} else if crs, err = libghostty.NewRenderState(); err != nil {
					t.Fatal(err)
				}
				clone = cloneTerm(t, term)
			case 6: // leave it
				if clone != nil {
					clone.Close()
					crs.Close()
					clone, crs = nil, nil
				}
			}
			dterm, drs := term, rs
			if clone != nil {
				dterm, drs = clone, crs
				if rng.IntN(4) == 0 {
					_ = clone.ScrollViewportRow(uint(rng.IntN(40)))
				}
			}
			// Held: the program holds its output, so the render state
			// keeps what it had and the terminal moves on.
			held := clone == nil && rng.IntN(6) == 0
			if !held {
				if err := drs.Update(dterm); err != nil {
					t.Fatal(err)
				}
			}
			w, h := 1+rng.IntN(cols+3), 1+rng.IntN(rows+3)
			x0, y0 := rng.IntN(fw)-2, rng.IntN(fh)-2
			links := Links{Term: dterm, Scope: "p", Held: held}
			switch rng.IntN(20) {
			case 0:
				links = Links{}
			case 1:
				links.Scope = "q"
			}
			focused := rng.IntN(2) == 0
			base := NewFrame(fw, fh)
			for i := range base.Cells {
				base.Cells[i] = Cell{Text: string(rune('A' + rng.IntN(26))), Width: 1}
			}
			if fw > 3 {
				base.Set(rng.IntN(fw-1), rng.IntN(fh), Cell{Text: "語", Width: 2})
			}
			f, g := NewFrame(fw, fh), NewFrame(fw, fh)
			copy(f.Cells, base.Cells)
			copy(g.Cells, base.Cells)
			cf, err := kept.Draw(f, drs, x0, y0, w, h, focused, links)
			if err != nil {
				t.Fatal(err)
			}
			cg, err := fresh.Draw(g, drs, x0, y0, w, h, focused, links)
			if err != nil {
				t.Fatal(err)
			}
			f.Cursor, g.Cursor = cf, cg
			sameFrame(t, ctx, f, g, held)
			// The same render state drawn twice in a frame, unchanged.
			if rng.IntN(5) == 0 {
				f2 := NewFrame(fw, fh)
				copy(f2.Cells, base.Cells)
				if _, err := kept.Draw(f2, drs, x0, y0, w, h, focused, links); err != nil {
					t.Fatal(err)
				}
				f2.Cursor = cf
				sameFrame(t, ctx+" again", f2, g, held)
			}
			kept.Pending()
			fresh.Pending()
		}
		if clone != nil {
			clone.Close()
			crs.Close()
		}
		rs.Close()
	}
}

// Rows are read only when they changed: a frame after one row changed
// reads that row (and the rows the cursor left and entered), not the
// others, and an unchanged frame reads none.
func TestRowCacheReadsDirtyRowsOnly(t *testing.T) {
	d := newDrawer(t)
	var lines []string
	for y := range 10 {
		lines = append(lines, fmt.Sprintf("row %d", y))
	}
	term := paneTerm(t, 20, 10, strings.Join(lines, "\r\n"))
	rs, err := libghostty.NewRenderState()
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	draw := func() *Frame {
		t.Helper()
		if err := rs.Update(term); err != nil {
			t.Fatal(err)
		}
		f := NewFrame(20, 10)
		if _, err := d.Draw(f, rs, 0, 0, 20, 10, true, Links{Term: term, Scope: "p"}); err != nil {
			t.Fatal(err)
		}
		return f
	}
	draw()
	st := d.states[rs]
	drawnBy := func() (n int) {
		for _, r := range st.rows {
			if r.draw == d.draw {
				n++
			}
		}
		return n
	}
	kept := map[*knownRow]bool{}
	for _, r := range st.rows {
		kept[r] = true
	}
	draw()
	if drawnBy() != 10 {
		t.Fatalf("%d rows drawn", drawnBy())
	}
	for _, r := range st.rows {
		if !kept[r] {
			t.Errorf("an unchanged frame read a row again")
		}
	}
	term.VTWrite([]byte("\x1b[4;1HROW"))
	draw()
	reread := 0
	for _, r := range st.rows {
		if !kept[r] {
			reread++
		}
	}
	if reread < 1 || reread > 3 { // row 3, and the cursor's old row
		t.Errorf("%d rows read after one changed", reread)
	}
}
