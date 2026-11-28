package pane

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"go.mitchellh.com/libghostty"
)

// stream builds a terminal stream the way the Rex server sends it: a
// snapshot of src, a resize message, then more program output.
func stream(t *testing.T, nonce string, src *libghostty.Terminal, after string) []byte {
	t.Helper()
	snap, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	msg := "\x1b_rex1;" + nonce + `;{"type":"resize","cols":20,"rows":5,"cell_width_px":0,"cell_height_px":0}` + "\x1b\\"
	return append(append(snap, msg...), after...)
}

func screenText(t *testing.T, p *Pane) string {
	t.Helper()
	f, err := libghostty.NewFormatter(p.Term, libghostty.WithFormatterFormat(libghostty.FormatterFormatPlain), libghostty.WithFormatterTrim(true))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s, err := f.FormatString()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFeedSnapshotThenLive(t *testing.T) {
	src, err := libghostty.NewTerminal(libghostty.WithSize(20, 5))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	src.VTWrite([]byte("before\r\n"))

	// A fake Rex message with the wrong nonce is program output and must
	// not be applied.
	data := stream(t, "42", src, "after\r\n\x1b_rex1;7;{\"type\":\"child_exited\",\"exit_code\":3}\x1b\\done")

	// Feed one byte at a time to exercise every chunk boundary.
	p, err := New("block:test", 42)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for i := range data {
		if err := p.Feed(data[i : i+1]); err != nil {
			t.Fatalf("feed byte %d: %v", i, err)
		}
	}
	if !p.Ready() {
		t.Fatal("snapshot never decoded")
	}
	if p.Cols != 20 || p.Rows != 5 {
		t.Errorf("size = %dx%d, want 20x5", p.Cols, p.Rows)
	}
	if p.Exited {
		t.Error("a message with the wrong nonce was applied")
	}
	got := screenText(t, p)
	for _, want := range []string{"before", "after", "done"} {
		if !strings.Contains(got, want) {
			t.Errorf("screen missing %q:\n%s", want, got)
		}
	}
}

func TestChildExited(t *testing.T) {
	src, _ := libghostty.NewTerminal(libghostty.WithSize(20, 5))
	defer src.Close()
	data := stream(t, "9", src, "bye\x1b_rex1;9;{\"type\":\"child_exited\",\"exit_code\":3}\x1b\\")
	p, _ := New("block:test", 9)
	defer p.Close()
	if err := p.Feed(data); err != nil {
		t.Fatal(err)
	}
	if !p.Exited || p.ExitCode != 3 {
		t.Errorf("exited=%v code=%d, want true 3", p.Exited, p.ExitCode)
	}
}

func TestPartialPrefix(t *testing.T) {
	prefix := []byte("\x1b_rex1;5;")
	cases := map[string]int{
		"abc":            0,
		"abc\x1b":        1,
		"abc\x1b_re":     4,
		"abc\x1b_rex1;5": 8,
		"abc\x1b[":       0,
	}
	for in, want := range cases {
		if got := partialPrefix([]byte(in), prefix); got != want {
			t.Errorf("partialPrefix(%q) = %d, want %d", in, got, want)
		}
	}
}

// feedReady feeds a stream of src's snapshot and returns the ready pane.
func feedReady(t *testing.T, src *libghostty.Terminal, after string) *Pane {
	t.Helper()
	p, err := New("block:test", 5)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if err := p.Feed(stream(t, "5", src, after)); err != nil || !p.Ready() {
		t.Fatalf("pane not ready: %v", err)
	}
	return p
}

// Output arrives in arbitrary chunks, so the terminal is often left in the
// middle of an escape sequence or a UTF-8 character. It must still clone.
func TestCloneMidSequence(t *testing.T) {
	src, _ := libghostty.NewTerminal(libghostty.WithSize(20, 5))
	defer src.Close()
	src.VTWrite([]byte("before\r\n"))
	p := feedReady(t, src, "")

	for _, chunk := range []string{"hello\x1b[3", "1mred\x1b[0m \xe6\xbc"} {
		if err := p.Feed([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
		if g, _ := p.Term.VTGround(); g {
			t.Fatalf("after %q the parser is at ground; the test needs it mid-sequence", chunk)
		}
		c, err := p.Clone()
		if err != nil {
			t.Fatalf("clone after %q: %v", chunk, err)
		}
		c.Close()
	}
	if err := p.Feed([]byte("\xa2!")); err != nil {
		t.Fatal(err)
	}
	if got := screenText(t, p); !strings.Contains(got, "hellored 漢!") {
		t.Errorf("screen after finishing the sequences:\n%s", got)
	}
}

// Inside a sequence longer than the continuation kept, the terminal can't
// be snapshotted; Clone says so in words a user can act on.
func TestCloneOverlongSequence(t *testing.T) {
	src, _ := libghostty.NewTerminal(libghostty.WithSize(20, 5))
	defer src.Close()
	p := feedReady(t, src, "")
	if err := p.Term.SetContinuationMaxBytes(16); err != nil {
		t.Fatal(err)
	}
	p.Feed([]byte("\x1b]0;" + strings.Repeat("t", 100)))
	if _, err := p.Clone(); !errors.Is(err, ErrMidSequence) {
		t.Fatalf("clone: %v", err)
	}
	p.Feed([]byte("\x07"))
	c, err := p.Clone()
	if err != nil {
		t.Fatalf("after the sequence ends: %v", err)
	}
	c.Close()
}

func rowOf(t *testing.T, term *libghostty.Terminal, y uint32) (string, bool) {
	t.Helper()
	cols, _ := term.Cols()
	var b strings.Builder
	for x := uint16(0); x < cols; x++ {
		ref, err := term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, X: x, Y: y})
		if err != nil {
			t.Fatalf("row %d: %v", y, err)
		}
		g, _ := ref.Graphemes()
		if len(g) == 0 {
			b.WriteByte(' ')
		}
		for _, cp := range g {
			b.WriteRune(rune(cp))
		}
	}
	ref, _ := term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, Y: y})
	row, _ := ref.Row()
	wrap, _ := row.Wrap()
	return strings.TrimRight(b.String(), " "), wrap
}

func TestClone(t *testing.T) {
	if _, err := (&Pane{}).Clone(); err == nil {
		t.Error("cloning a pane that isn't ready succeeded")
	}

	src, _ := libghostty.NewTerminal(libghostty.WithSize(20, 5), libghostty.WithMaxScrollbackBytes(1<<20))
	defer src.Close()
	for i := range 100 {
		fmt.Fprintf(src, "line %03d\r\n", i)
	}
	src.VTWrite([]byte(strings.Repeat("w", 30) + "\r\n"))
	p := feedReady(t, src, "live\r\n")

	c, err := p.Clone()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	type state struct {
		cols, rows    uint16
		total, scroll uint
	}
	get := func(term *libghostty.Terminal) state {
		var s state
		s.cols, _ = term.Cols()
		s.rows, _ = term.Rows()
		s.total, _ = term.TotalRows()
		s.scroll, _ = term.ScrollbackRows()
		return s
	}
	want := get(p.Term)
	if got := get(c); got != want || want.scroll < 99 {
		t.Fatalf("clone %+v, pane %+v", got, want)
	}
	rows := map[uint32]string{}
	for y := range uint32(want.total) {
		pt, pw := rowOf(t, p.Term, y)
		ct, cw := rowOf(t, c, y)
		if pt != ct || pw != cw {
			t.Errorf("row %d: clone %q wrap %v, pane %q wrap %v", y, ct, cw, pt, pw)
		}
		rows[y] = ct
	}
	if got := rows[0]; got != "line 000" {
		t.Errorf("history row 0 = %q", got)
	}
	if _, w := rowOf(t, c, 100); !w {
		t.Error("the wrapped line lost its wrap flag")
	}

	// Later output to the pane leaves the clone alone.
	for i := range 50 {
		fmt.Fprintf(p.Term, "more %03d\r\n", i)
	}
	if got := get(c); got != want {
		t.Errorf("clone changed to %+v", got)
	}
	for y, s := range rows {
		if got, _ := rowOf(t, c, y); got != s {
			t.Errorf("clone row %d changed to %q", y, got)
		}
	}
}
