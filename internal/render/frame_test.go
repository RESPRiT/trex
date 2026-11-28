package render

import (
	"bytes"
	"strings"
	"testing"
)

// Text writes each control character as a space, one cell per rune, so
// the text around it stays where it was.
func TestTextControls(t *testing.T) {
	s := "a\x1b\a\x00\t\r\n\x7f\u009b\u0085\u0080\u009f\x1fb\xffc"
	want := []string{"a", " ", " ", " ", " ", " ", " ", " ", " ", " ", " ", " ", " ", "b", "\uFFFD", "c", " ", " "}
	f := NewFrame(len(want), 2)
	st := Style{Attrs: AttrBold}
	if got := f.Text(0, 1, s, st); got != 16 {
		t.Errorf("Text returned %d, want 16", got)
	}
	for x, w := range want {
		c := f.At(x, 1)
		if c.Text != w || c.Width != 1 {
			t.Errorf("cell %d = %q (width %d), want %q", x, c.Text, c.Width, w)
		}
		if x < 16 && c.Style != st {
			t.Errorf("cell %d style %+v, want %+v", x, c.Style, st)
		}
		if f.At(x, 0) != blank {
			t.Errorf("row 0 cell %d = %+v, want blank", x, f.At(x, 0))
		}
	}
	// U+00A0, just past C1, is not a control character.
	f.Text(0, 0, "\u00a0", st)
	if c := f.At(0, 0); c.Text != "\u00a0" {
		t.Errorf("U+00A0 written as %q", c.Text)
	}
}

// Text from elsewhere (an error from the server) can't send the outer
// terminal an escape sequence.
func TestTextDrawsNoEscape(t *testing.T) {
	f := NewFrame(40, 2)
	f.Text(0, 0, "error: x\x1b]0;pwn\a\u009b2Jy", Style{})
	var out bytes.Buffer
	if err := New(&out).Draw(f); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, bad := range []string{"\x1b]0;", "\a", "\u009b", "\x9b"} {
		if strings.Contains(got, bad) {
			t.Errorf("output contains %q: %q", bad, got)
		}
	}
	// A full redraw skips blank cells, so the spaces become cursor moves.
	for _, want := range []string{"error:", "x", "\x1b[1;10H]0;pwn", "\x1b[1;18H2Jy"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q: %q", want, got)
		}
	}
}
