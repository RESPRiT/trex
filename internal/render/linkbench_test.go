package render

import (
	"fmt"
	"strings"
	"testing"

	"go.mitchellh.com/libghostty"
)

// Link-lookup benchmarks: a 200x60 pane (two side by side for the
// 2640-URI case), drawn as the client draws it: Update, Draw, and the
// frame's end.

const benchW, benchH = 200, 60

type benchPane struct {
	term *libghostty.Terminal
	rs   *libghostty.RenderState
	f    *Frame
	x0   int
}

func newBenchPane(b *testing.B, s string, f *Frame, x0 int) *benchPane {
	term := paneTerm(b, benchW, benchH, s)
	rs, err := libghostty.NewRenderState()
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(rs.Close)
	return &benchPane{term: term, rs: rs, f: f, x0: x0}
}

func (p *benchPane) draw(b *testing.B, d *PaneDrawer, scope string) {
	if err := p.rs.Update(p.term); err != nil {
		b.Fatal(err)
	}
	if _, err := d.Draw(p.f, p.rs, p.x0, 0, benchW, benchH, false, Links{Term: p.term, Scope: scope}); err != nil {
		b.Fatal(err)
	}
}

// allDirty marks every row of rs dirty, as a scroll does, without
// changing the terminal.
func allDirty(b testing.TB, rs *libghostty.RenderState) {
	ri, err := libghostty.NewRenderStateRowIterator()
	if err != nil {
		b.Fatal(err)
	}
	defer ri.Close()
	if err := rs.RowIterator(ri); err != nil {
		b.Fatal(err)
	}
	for ri.Next() {
		_ = ri.SetDirty(true)
	}
}

func benchLines(n int, line func(y int) string) string {
	var b strings.Builder
	for y := range n {
		if y > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(line(y))
	}
	return b.String()
}

func plainLine(y int) string { return strings.Repeat(string(rune('a'+y%26)), benchW) }

func longURI() string {
	u := "https://example.com/"
	return u + strings.Repeat("p", 2040-len(u))
}

// oneLinkScreen is one 2 KB link over the whole pane.
func oneLinkScreen() string {
	return "\x1b]8;;" + longURI() + "\x1b\\" + benchLines(benchH, func(int) string { return strings.Repeat("x", benchW) }) + "\x1b]8;;\x1b\\"
}

// distinctScreen has n distinct URIs, each over a run of cells.
func distinctScreen(n, salt int) string {
	per := benchW * benchH / n
	return benchLines(benchH, func(y int) string {
		var b strings.Builder
		k := -1
		for x := range benchW {
			if i := (y*benchW + x) / per; i != k {
				k = i
				fmt.Fprintf(&b, "\x1b]8;;https://e.com/%d/%d\x1b\\", salt, i)
			}
			b.WriteByte('y')
		}
		return b.String() + "\x1b]8;;\x1b\\"
	})
}

// lsLine is a line of ls --hyperlink output: eight file links.
func lsLine(n int) string {
	var b strings.Builder
	for i := range 8 {
		name := fmt.Sprintf("file-%06d-%d.txt", n, i)
		fmt.Fprintf(&b, "\x1b]8;;file://lilly/home/harrison/some/dir/%s\x1b\\%-22s\x1b]8;;\x1b\\  ", name, name)
	}
	return b.String()
}

// everyCellLine links each cell of a line to its own URI of about ulen
// bytes.
func everyCellLine(y, ulen, salt int) string {
	var b strings.Builder
	for x := range benchW {
		u := fmt.Sprintf("https://e.com/%d/%d/%d/", salt, y, x)
		if len(u) < ulen {
			u += strings.Repeat("a", ulen-len(u))
		}
		b.WriteString("\x1b]8;;" + u + "\x1b\\x")
	}
	return b.String() + "\x1b]8;;\x1b\\"
}

func runBench(b *testing.B, d *PaneDrawer, frame func(i int)) {
	// Warm the caches: look up every link there is.
	for range 1000 {
		frame(0)
		if !endFrame(d) {
			break
		}
	}
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		frame(i)
		endFrame(d)
	}
}

func BenchmarkLinksPlain(b *testing.B) {
	d := newDrawer(b)
	p := newBenchPane(b, benchLines(benchH, plainLine), NewFrame(benchW, benchH), 0)
	runBench(b, d, func(int) { p.draw(b, d, "p") })
}

func BenchmarkLinksOneLongUnchanged(b *testing.B) {
	d := newDrawer(b)
	p := newBenchPane(b, oneLinkScreen(), NewFrame(benchW, benchH), 0)
	runBench(b, d, func(int) { p.draw(b, d, "p") })
}

func BenchmarkLinksOneLongRowChanges(b *testing.B) {
	d := newDrawer(b)
	p := newBenchPane(b, oneLinkScreen(), NewFrame(benchW, benchH), 0)
	runBench(b, d, func(i int) {
		fmt.Fprintf(p.term, "\x1b[%d;1H\x1b]8;;%s\x1b\\%s\x1b]8;;\x1b\\", i%benchH+1, longURI(), strings.Repeat(string(rune('a'+i%26)), benchW))
		p.draw(b, d, "p")
	})
}

func BenchmarkLinksOneLongAllDirty(b *testing.B) {
	d := newDrawer(b)
	p := newBenchPane(b, oneLinkScreen(), NewFrame(benchW, benchH), 0)
	runBench(b, d, func(int) {
		_ = p.rs.Update(p.term)
		allDirty(b, p.rs)
		p.draw(b, d, "p")
	})
}

// Four panes of one 2 KB link, every row dirty, in one frame.
func BenchmarkLinksOneLongAllDirty4(b *testing.B) {
	d := newDrawer(b)
	f := NewFrame(4*benchW, benchH)
	var ps []*benchPane
	for i := range 4 {
		ps = append(ps, newBenchPane(b, oneLinkScreen(), f, i*benchW))
	}
	runBench(b, d, func(int) {
		for i, p := range ps {
			_ = p.rs.Update(p.term)
			allDirty(b, p.rs)
			p.draw(b, d, fmt.Sprint("p", i))
		}
	})
}

func BenchmarkLinks2640Unchanged(b *testing.B) {
	d := newDrawer(b)
	f := NewFrame(2*benchW, benchH)
	p1 := newBenchPane(b, distinctScreen(1320, 1), f, 0)
	p2 := newBenchPane(b, distinctScreen(1320, 2), f, benchW)
	runBench(b, d, func(int) {
		p1.draw(b, d, "p1")
		p2.draw(b, d, "p2")
	})
}

func BenchmarkLinksLsUnchanged(b *testing.B) {
	setHostname(b, "lilly")
	d := newDrawer(b)
	p := newBenchPane(b, benchLines(benchH, lsLine), NewFrame(benchW, benchH), 0)
	runBench(b, d, func(int) { p.draw(b, d, "p") })
}

func BenchmarkLinksLsScrolling(b *testing.B) {
	setHostname(b, "lilly")
	d := newDrawer(b)
	p := newBenchPane(b, benchLines(benchH, lsLine), NewFrame(benchW, benchH), 0)
	runBench(b, d, func(i int) {
		p.term.VTWrite([]byte("\r\n" + lsLine(benchH+i)))
		p.draw(b, d, "p")
	})
}

func BenchmarkLinksEveryCellUnchanged(b *testing.B) {
	d := newDrawer(b)
	p := newBenchPane(b, benchLines(benchH, func(y int) string { return everyCellLine(y, 64, 0) }), NewFrame(benchW, benchH), 0)
	runBench(b, d, func(int) { p.draw(b, d, "p") })
}

func BenchmarkLinksEveryCellAllDirty(b *testing.B) {
	d := newDrawer(b)
	p := newBenchPane(b, benchLines(benchH, func(y int) string { return everyCellLine(y, 64, 0) }), NewFrame(benchW, benchH), 0)
	runBench(b, d, func(int) {
		_ = p.rs.Update(p.term)
		allDirty(b, p.rs)
		p.draw(b, d, "p")
	})
}
