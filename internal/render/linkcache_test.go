package render

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"go.mitchellh.com/libghostty"
)

// endFrame ends a frame as the client does, and reports whether it was
// pending.
func endFrame(d *PaneDrawer) bool { return d.Pending() }

// rowFlags returns rs's row ids and dirty flags, and clears the flags if
// clean, as PaneDrawer does for the rows it looks up.
func rowFlags(t *testing.T, rs *libghostty.RenderState, clean bool) (ids []libghostty.RenderStateRowID, dirty string) {
	t.Helper()
	ri, err := libghostty.NewRenderStateRowIterator()
	if err != nil {
		t.Fatal(err)
	}
	defer ri.Close()
	if err := rs.RowIterator(ri); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for ri.Next() {
		id, _ := ri.ID()
		d, _ := ri.Dirty()
		ids = append(ids, id)
		if d {
			b.WriteByte('D')
		} else {
			b.WriteByte('.')
		}
		if clean {
			if err := ri.SetDirty(false); err != nil {
				t.Fatal(err)
			}
		}
	}
	return ids, b.String()
}

// flagsMatch reports whether dirty matches want: 'D' dirty, '.' clean,
// '?' either.
func flagsMatch(dirty, want string) bool {
	if len(dirty) != len(want) {
		return false
	}
	for i := range want {
		if want[i] != '?' && want[i] != dirty[i] {
			return false
		}
	}
	return true
}

// TestDirtyContract checks what PaneDrawer's row cache relies on in
// libghostty: a row keeps its id and stays clean, once its flag is
// cleared, until its contents change, its link alone included (rows the
// cursor left may be marked too, which costs only a lookup); a flag
// stays set until cleared, through Updates; and scrolling, moving the
// viewport, resizing and switching screens mark every row dirty. If a
// binding upgrade changes any of this, the cache can draw stale links.
func TestDirtyContract(t *testing.T) {
	term := paneTerm(t, 10, 4, "a\r\nb\r\nc")
	rs, err := libghostty.NewRenderState()
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var ids []libghostty.RenderStateRowID
	step := func(name, want string, sameIDs bool) {
		t.Helper()
		if err := rs.Update(term); err != nil {
			t.Fatal(err)
		}
		got, dirty := rowFlags(t, rs, false)
		if !flagsMatch(dirty, want) {
			t.Errorf("%s: dirty rows %s, want %s", name, dirty, want)
		}
		if sameIDs && fmt.Sprint(got) != fmt.Sprint(ids) {
			t.Errorf("%s: row ids changed: %v, were %v", name, got, ids)
		}
		ids, _ = rowFlags(t, rs, true)
		_ = rs.SetDirty(libghostty.RenderStateDirtyFalse)
	}
	step("first", "DDDD", false)
	step("no change", "....", true)
	term.VTWrite([]byte("\x1b[2;1Hx"))
	step("text on row 1", ".D?.", true) // the cursor's old row may be dirty too
	term.VTWrite([]byte("\x1b[1;1H" + osc8("https://a", "a")))
	step("a link added over the same text", "D?..", true)
	term.VTWrite([]byte("\x1b[1;1H" + osc8("https://b", "a")))
	step("the link alone changed", "D...", true)
	step("no change again", "....", true)

	// A flag stays set through an Update that changes nothing.
	term.VTWrite([]byte("\x1b[3;1Hy"))
	if err := rs.Update(term); err != nil {
		t.Fatal(err)
	}
	step("set flag kept through an Update", "?.D.", true)

	term.VTWrite([]byte("\x1b[4;1H\r\n"))
	step("scrolled by output", "DDDD", false)
	if err := term.ScrollViewportRow(0); err != nil {
		t.Fatal(err)
	}
	step("viewport moved", "DDDD", false)
	if err := term.ScrollViewportBottom(); err != nil {
		t.Fatal(err)
	}
	step("viewport back", "DDDD", false)
	term.VTWrite([]byte("\x1b[1;1H\x1b[L"))
	step("line inserted", "DDDD", false)
	if err := term.Resize(12, 4, 0, 0); err != nil {
		t.Fatal(err)
	}
	step("resized", "DDDD", false)
	term.VTWrite([]byte("\x1b[?1049h"))
	step("alternate screen", "DDDD", false)
	term.VTWrite([]byte("\x1b[?1049l"))
	step("primary screen", "DDDD", false)
	term.VTWrite([]byte("\x1b[2J"))
	step("cleared", "DDDD", false)
}

// wantURI is the link trex should draw at column x, row y of term's
// viewport, straight from the terminal: its encoded URI, "" for none,
// or "-" for the right half of a wide character.
func wantURI(t *testing.T, term *libghostty.Terminal, x, y int) string {
	t.Helper()
	ref, err := term.GridRef(libghostty.Point{Tag: libghostty.PointTagViewport, X: uint16(x), Y: uint32(y)})
	if err != nil {
		return ""
	}
	c, err := ref.Cell()
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := c.Wide(); w == libghostty.CellWideSpacerTail {
		return "-"
	}
	uri, _ := ref.HyperlinkURI()
	if enc, ok := linkURI(uri); ok {
		return enc
	}
	return ""
}

// checkFrame fails unless each cell of f's w×h corner has the link term
// has there; a cell may lack its link if the frame was pending. It
// returns the frame's Links by URI, failing if a URI has two.
func checkFrame(t *testing.T, ctx string, term *libghostty.Terminal, f *Frame, w, h int, pending bool) map[string]*Link {
	t.Helper()
	byURI := map[string]*Link{}
	for y := range h {
		for x := range w {
			want := wantURI(t, term, x, y)
			if want == "-" {
				continue
			}
			c := f.At(x, y)
			got := ""
			if c.Link != nil {
				got = c.Link.uri
				if o := byURI[got]; o != nil && o != c.Link {
					t.Fatalf("%s: two Links for %q", ctx, got)
				}
				byURI[got] = c.Link
			}
			if got != want && !(pending && got == "") {
				t.Fatalf("%s: cell (%d,%d) %q: link %q, want %q", ctx, x, y, c.Text, got, want)
			}
		}
	}
	return byURI
}

// cachePane is a pane for the cache tests: its terminal, and render state.
type cachePane struct {
	term  *libghostty.Terminal
	rs    *libghostty.RenderState
	scope string
}

func newCachePane(t *testing.T, w, h int, scope, s string) *cachePane {
	t.Helper()
	rs, err := libghostty.NewRenderState()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rs.Close)
	return &cachePane{term: paneTerm(t, w, h, s), rs: rs, scope: scope}
}

func (p *cachePane) draw(t *testing.T, d *PaneDrawer) *Frame {
	t.Helper()
	cols, _ := p.term.Cols()
	rows, _ := p.term.Rows()
	if err := p.rs.Update(p.term); err != nil {
		t.Fatal(err)
	}
	f := NewFrame(int(cols), int(rows))
	if _, err := d.Draw(f, p.rs, 0, 0, f.W, f.H, false, Links{Term: p.term, Scope: p.scope}); err != nil {
		t.Fatal(err)
	}
	return f
}

func setBudget(t *testing.T, b int) {
	old := linkBudget
	linkBudget = b
	t.Cleanup(func() { linkBudget = old })
}

// A static screen that needs K frames to look up reports Pending K-1
// times and then never again, each frame looking up more, and an
// unchanged frame looks nothing up.
func TestPendingSettles(t *testing.T) {
	const rows = 6
	var s []string
	for y := range rows {
		s = append(s, osc8(fmt.Sprintf("https://e.com/%d", y), "0123456789"))
	}
	row := 10 * (lookupCost + len("https://e.com/0"))
	setBudget(t, 2*row) // two rows a frame: three frames
	d := newDrawer(t)
	d.Pending()
	p := newCachePane(t, 10, rows, "p", strings.Join(s, "\r\n"))
	var pendings []bool
	for frame := range 8 {
		f := p.draw(t, d)
		spent := linkBudget - d.budget
		pending := d.Pending()
		pendings = append(pendings, pending)
		checkFrame(t, fmt.Sprint("frame ", frame), p.term, f, 10, rows, pending)
		if frame >= 3 && spent != 0 {
			t.Errorf("frame %d spent %d on an unchanged screen", frame, spent)
		}
	}
	if got := fmt.Sprint(pendings); got != "[true true false false false false false false]" {
		t.Errorf("pending %s", got)
	}
}

// A row that costs more than a frame's budget is looked up in full,
// once, and the screen settles.
func TestPendingOverBudgetRow(t *testing.T) {
	setBudget(t, 100)
	d := newDrawer(t)
	d.Pending()
	u := "https://e.com/" + strings.Repeat("u", 300)
	p := newCachePane(t, 10, 3, "p", osc8(u, "0123456789")+"\r\n"+osc8(u+"2", "0123456789"))
	var pendings []bool
	for frame := range 5 {
		f := p.draw(t, d)
		spent := linkBudget - d.budget
		pending := d.Pending()
		pendings = append(pendings, pending)
		checkFrame(t, fmt.Sprint("frame ", frame), p.term, f, 10, 3, pending)
		if frame >= 2 && spent != 0 {
			t.Errorf("frame %d spent %d", frame, spent)
		}
	}
	if got := fmt.Sprint(pendings); got != "[true false false false false]" {
		t.Errorf("pending %s", got)
	}
}

// A render state drawn twice in one frame, as copy mode might, has its
// links both times, and the second Draw looks nothing up.
func TestDrawTwiceInFrame(t *testing.T) {
	d := newDrawer(t)
	p := newCachePane(t, 10, 2, "p", osc8("https://a", "aaaa")+"\r\n"+osc8("https://b", "bb"))
	f := p.draw(t, d)
	spent := linkBudget - d.budget
	g := NewFrame(10, 2)
	if _, err := d.Draw(g, p.rs, 0, 0, 10, 2, false, Links{Term: p.term, Scope: p.scope}); err != nil {
		t.Fatal(err)
	}
	if linkBudget-d.budget != spent {
		t.Errorf("the second Draw looked links up")
	}
	for i := range f.Cells {
		if f.Cells[i].Link != g.Cells[i].Link {
			t.Fatalf("cell %d: %+v then %+v", i, f.Cells[i].Link, g.Cells[i].Link)
		}
	}
	if d.Pending() {
		t.Error("pending")
	}
	checkFrame(t, "second", p.term, g, 10, 2, false)
}

// A Draw without links, or for another scope or terminal, in between
// doesn't leave rows behind that the cache can no longer vouch for.
func TestLinkCacheOtherDraws(t *testing.T) {
	for _, between := range []string{"no links", "other scope", "other terminal"} {
		d := newDrawer(t)
		p := newCachePane(t, 6, 2, "p", osc8("https://a", "aaaa"))
		other := paneTerm(t, 6, 2, osc8("https://c", "cccc"))
		draw := func(l Links) *Frame {
			t.Helper()
			if l.Term != nil {
				if err := p.rs.Update(l.Term); err != nil {
					t.Fatal(err)
				}
			}
			f := NewFrame(6, 2)
			if _, err := d.Draw(f, p.rs, 0, 0, 6, 2, false, l); err != nil {
				t.Fatal(err)
			}
			return f
		}
		draw(Links{Term: p.term, Scope: "p"})
		p.term.VTWrite([]byte("\x1b[1;1H" + osc8("https://b", "aaaa")))
		switch between {
		case "no links":
			_ = p.rs.Update(p.term)
			draw(Links{Scope: "p"})
		case "other scope":
			draw(Links{Term: p.term, Scope: "q"})
		case "other terminal":
			draw(Links{Term: other, Scope: "p"})
		}
		f := draw(Links{Term: p.term, Scope: "p"})
		if l := f.At(0, 0).Link; l == nil || l.uri != "https://b" || l != d.scopes["p"].links["https://b"] {
			t.Errorf("%s between: %+v, want p's https://b", between, l)
		}
	}
}

// A scope drawn from another render state for a while (copy mode's)
// forgets the links that one doesn't show; coming back to its first
// render state, unchanged, it doesn't take those links from cached rows
// while looking the same URI up afresh elsewhere.
func TestLinkCacheScopeSwitch(t *testing.T) {
	d := newDrawer(t)
	live := newCachePane(t, 6, 2, "p", osc8("https://a", "aaaa")+"\r\n")
	copy := newCachePane(t, 6, 2, "p", osc8("https://b", "bbbb"))
	live.draw(t, d)
	copy.draw(t, d)
	if _, ok := d.scopes["p"].links["https://a"]; ok {
		t.Fatal("a is still remembered")
	}
	live.term.VTWrite([]byte("\x1b[2;1H" + osc8("https://a", "aa")))
	if err := live.rs.Update(live.term); err != nil {
		t.Fatal(err)
	}
	if _, dirty := rowFlags(t, live.rs, false); dirty != ".D" {
		t.Fatalf("rows %s, want the first clean", dirty)
	}
	f := NewFrame(6, 2)
	if _, err := d.Draw(f, live.rs, 0, 0, 6, 2, false, Links{Term: live.term, Scope: "p"}); err != nil {
		t.Fatal(err)
	}
	checkFrame(t, "back", live.term, f, 6, 2, false)
}

// The drawer forgets a render state and a scope not drawn for keepFrames
// frames, so a pane that closes leaves nothing behind; and a scope's
// links once they are no longer drawn.
func TestLinkCacheForgets(t *testing.T) {
	d := newDrawer(t)
	p := newCachePane(t, 20, 2, "p", osc8("https://a", "aaa")+osc8("https://b", "bbb"))
	q := newCachePane(t, 20, 2, "q", osc8("https://c", "ccc"))
	p.draw(t, d)
	q.draw(t, d)
	d.Pending()
	if n := len(d.scopes["p"].links); n != 2 {
		t.Fatalf("%d links", n)
	}
	p.term.VTWrite([]byte("\x1b[2J" + osc8("https://a", "aaa")))
	p.draw(t, d)
	if n := len(d.scopes["p"].links); n != 1 {
		t.Errorf("%d links once b is gone", n)
	}
	for range keepFrames + 1 {
		q.draw(t, d)
		d.Pending()
	}
	if _, ok := d.states[p.rs]; ok || d.scopes["p"] != nil || len(d.states) != 1 || len(d.scopes) != 1 {
		t.Errorf("after p closed: %d states, %d scopes", len(d.states), len(d.scopes))
	}
	// p comes back: its links are looked up afresh.
	f := p.draw(t, d)
	checkFrame(t, "p again", p.term, f, 20, 2, false)
}

// The cache's size for a 200x60 pane full of distinct links.
func TestLinkCacheSize(t *testing.T) {
	d := newDrawer(t)
	setBudget(t, 1<<30)
	p := newCachePane(t, benchW, benchH, "p", benchLines(benchH, func(y int) string { return everyCellLine(y, 64, 0) }))
	f := p.draw(t, d)
	if d.Pending() {
		t.Fatal("pending")
	}
	checkFrame(t, "full", p.term, f, benchW, benchH, false)
	st, sl := d.states[p.rs], d.scopes["p"]
	cells := 0
	for _, r := range st.rows {
		cells += len(r.links)
	}
	bytes := cells * 8
	for k, l := range sl.links {
		bytes += len(k) + len(l.uri) + len(l.id) + 48
	}
	for k := range sl.raw {
		bytes += len(k) + 32
	}
	t.Logf("%d rows (%d cells), %d links, %d raw URIs: about %d KiB", len(st.rows), cells, len(sl.links), len(sl.raw), bytes>>10)
	if len(sl.links) > benchW*benchH || len(st.rows) > benchH {
		t.Errorf("cache larger than the screen")
	}
}

// cloneTerm clones term as copy mode does, from a snapshot.
func cloneTerm(t *testing.T, term *libghostty.Terminal) *libghostty.Terminal {
	t.Helper()
	snap, err := term.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	dec, err := libghostty.NewSnapshotDecoderBytes(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	dec.SetCompressHistory(true)
	c, err := dec.Decode()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestLinkCacheModel draws two panes through one drawer while programs
// write random output to them: links, wide and combining characters,
// erasing, inserted and deleted lines and characters, scroll regions,
// the alternate screen, resizes, the viewport scrolled into scrollback,
// and copy mode's clones, made, swapped for fresh ones, compressed,
// scrolled and dropped. Every frame, each cell has the link the terminal
// holds (or none, in a frame Pending reports), a URI has one *Link in a
// scope and keeps it from one frame to the next, and scopes never share
// one. Half the runs have a budget so small most frames are pending.
func TestLinkCacheModel(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 9))
	uris := []string{"https://a", "https://b", "http://c/" + strings.Repeat("c", 300), "ftp://d", "javascript:x", "https://e f", "mailto:x@y", ""}
	words := []string{"x", "yy", "日本", "e\u0301", " ", "zzzz"}
	pendingFrames := 0
	for seq := range 60 {
		budget := 1 << 20
		if seq%2 == 1 {
			budget = 700 // about one lookup of a 300-byte URI a frame
		}
		setBudget(t, budget)
		d := newDrawer(t)
		d.Pending()
		type pane struct {
			scope       string
			live, clone *libghostty.Terminal
			rs, crs     *libghostty.RenderState
			w, h        int
			prev        map[string]*Link
		}
		newRS := func() *libghostty.RenderState {
			rs, err := libghostty.NewRenderState()
			if err != nil {
				t.Fatal(err)
			}
			return rs
		}
		var panes []*pane
		for i := range 2 {
			w, h := 4+rng.IntN(12), 2+rng.IntN(6)
			panes = append(panes, &pane{scope: fmt.Sprint("s", i), live: paneTerm(t, w, h, ""), rs: newRS(), crs: newRS(), w: w, h: h})
		}
		for frame := range 60 {
			type drawn struct {
				p       *pane
				term    *libghostty.Terminal
				f       *Frame
				w, h    int
				noLinks bool
			}
			var ds []drawn
			for _, p := range panes {
				for range rng.IntN(4) {
					var b strings.Builder
					switch rng.IntN(12) {
					case 0:
						fmt.Fprintf(&b, "\x1b[%d;%dH", 1+rng.IntN(p.h), 1+rng.IntN(p.w))
					case 1:
						b.WriteString("\r\n")
					case 2:
						b.WriteString([]string{"\x1b[K", "\x1b[2J", "\x1b[L", "\x1b[M", "\x1b[P", "\x1b[@", "\x1b[S", "\x1b[T", "\x1b[X"}[rng.IntN(9)])
					case 3:
						fmt.Fprintf(&b, "\x1b[%d;%dr", 1+rng.IntN(p.h), 1+rng.IntN(p.h))
					case 4:
						b.WriteString([]string{"\x1b[?1049h", "\x1b[?1049l", "\x1b[r", "\x1bM", "\x1bD"}[rng.IntN(5)])
					default:
						fmt.Fprintf(&b, "\x1b]8;;%s\x1b\\", uris[rng.IntN(len(uris))])
						for range 1 + rng.IntN(4) {
							b.WriteString(words[rng.IntN(len(words))])
						}
						if rng.IntN(2) == 0 {
							b.WriteString("\x1b]8;;\x1b\\")
						}
					}
					p.live.VTWrite([]byte(b.String()))
				}
				switch rng.IntN(20) {
				case 0:
					p.w, p.h = 4+rng.IntN(12), 2+rng.IntN(6)
					_ = p.live.Resize(uint16(p.w), uint16(p.h), 0, 0)
				case 1: // enter copy mode, or refresh it: the new clone before the old goes
					old := p.clone
					p.clone = cloneTerm(t, p.live)
					if old != nil {
						old.Close()
					}
				case 2: // leave copy mode, which frees its render state
					if p.clone != nil {
						p.clone.Close()
						p.clone = nil
						p.crs.Close()
						p.crs = newRS()
					}
				}
				term, rs := p.live, p.rs
				if p.clone != nil {
					term, rs = p.clone, p.crs
					switch rng.IntN(5) {
					case 0:
						_ = term.ScrollViewportRow(uint(rng.IntN(30)))
					case 1:
						_, _ = term.Compress(libghostty.TerminalCompressionFull)
					case 2:
						_ = term.Resize(uint16(4+rng.IntN(12)), uint16(2+rng.IntN(6)), 0, 0)
					}
				} else {
					switch rng.IntN(6) {
					case 0:
						_ = term.ScrollViewportDelta(rng.IntN(7) - 3)
					case 1:
						_ = term.ScrollViewportBottom()
					}
				}
				cols, _ := term.Cols()
				rows, _ := term.Rows()
				w, h := int(cols), int(rows)
				if rng.IntN(5) == 0 {
					w, h = 1+rng.IntN(w), 1+rng.IntN(h)
				}
				if err := rs.Update(term); err != nil {
					t.Fatal(err)
				}
				links := Links{Term: term, Scope: p.scope}
				noLinks := rng.IntN(15) == 0
				if noLinks {
					links = Links{}
				}
				f := NewFrame(w, h)
				if _, err := d.Draw(f, rs, 0, 0, w, h, false, links); err != nil {
					t.Fatal(err)
				}
				ds = append(ds, drawn{p, term, f, w, h, noLinks})
			}
			pending := d.Pending()
			if pending {
				pendingFrames++
			}
			for _, dr := range ds {
				ctx := fmt.Sprintf("seq %d frame %d %s", seq, frame, dr.p.scope)
				if dr.noLinks {
					for _, c := range dr.f.Cells {
						if c.Link != nil {
							t.Fatalf("%s: a link without Links", ctx)
						}
					}
					dr.p.prev = nil
					continue
				}
				cur := checkFrame(t, ctx, dr.term, dr.f, dr.w, dr.h, pending)
				for u, l := range cur {
					if o := dr.p.prev[u]; o != nil && o != l {
						t.Fatalf("%s: %q changed Link between frames", ctx, u)
					}
					for _, o := range panes {
						if o != dr.p {
							for _, ol := range o.prev {
								if ol == l {
									t.Fatalf("%s: scopes share a Link", ctx)
								}
							}
						}
					}
				}
				dr.p.prev = cur
			}
		}
		for _, p := range panes {
			if p.clone != nil {
				p.clone.Close()
			}
			p.rs.Close()
			p.crs.Close()
		}
	}
	t.Logf("%d pending frames", pendingFrames)
	if pendingFrames == 0 {
		t.Error("the small budget never ran out")
	}
}

// A pane whose every row changes every frame, drawn first, spends the
// frame's budget; another pane drawn after it still looks up a row each
// frame, so its links appear while the first floods, and so do those of
// rows it changes later.
func TestLinkBudgetShared(t *testing.T) {
	const rows = 5
	var s []string
	for y := range rows {
		s = append(s, osc8(fmt.Sprintf("https://e.com/%d", y), "0123456789"))
	}
	setBudget(t, 10*(lookupCost+len("https://e.com/0"))) // one row
	d := newDrawer(t)
	d.Pending()
	flood := newCachePane(t, 10, rows, "flood", strings.Join(s, "\r\n"))
	quiet := newCachePane(t, 10, rows, "quiet", strings.Join(s, "\r\n"))
	frame := func() *Frame {
		t.Helper()
		if err := flood.rs.Update(flood.term); err != nil {
			t.Fatal(err)
		}
		allDirty(t, flood.rs)
		f := NewFrame(10, rows)
		if _, err := d.Draw(f, flood.rs, 0, 0, 10, rows, false, Links{Term: flood.term, Scope: flood.scope}); err != nil {
			t.Fatal(err)
		}
		g := quiet.draw(t, d)
		if !d.Pending() {
			t.Fatal("the flooding pane didn't run the budget out")
		}
		return g
	}
	linked := func(g *Frame) int {
		n := 0
		for y := range rows {
			if g.At(0, y).Link != nil {
				n++
			}
		}
		return n
	}
	for i := range rows {
		g := frame()
		checkFrame(t, fmt.Sprint("frame ", i), quiet.term, g, 10, rows, true)
		if n := linked(g); n < i+1 {
			t.Fatalf("frame %d: %d rows of the quiet pane linked", i, n)
		}
	}
	quiet.term.VTWrite([]byte("\x1b[2;1H" + osc8("https://e.com/new1", "0123456789") + "\x1b[4;1H" + osc8("https://e.com/new3", "0123456789")))
	var g *Frame
	for range 3 { // the two rows, and the row the cursor left
		g = frame()
	}
	checkFrame(t, "changed rows", quiet.term, g, 10, rows, false)
}
