package pane

import (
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
