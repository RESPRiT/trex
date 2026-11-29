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

// row renders frame row y as text: a wide character as itself, its
// spacer as "_", so a test can see a pair cut in half.
func row(f *Frame, y int) string {
	var b strings.Builder
	for x := 0; x < f.W; x++ {
		c := f.At(x, y)
		if c.Width == 0 {
			b.WriteString("_")
			continue
		}
		b.WriteString(c.Text)
	}
	return b.String()
}

// Set never leaves half a wide character: a write over either half
// blanks the other half, keeping its style and link.
func TestSetCutsWidePairs(t *testing.T) {
	st := Style{Attrs: AttrBold}
	lk := &Link{id: "1", uri: "https://example.com"}
	one := Cell{Text: "x", Width: 1}
	two := Cell{Text: "界", Width: 2}
	for _, tc := range []struct {
		name  string
		at    int
		c     Cell
		want  string
		space int // the cell the cut pair leaves as a space, or -1
	}{
		{"over the spacer", 2, one, "a x b", 1},
		{"over the character", 1, one, "ax  b", 2},
		{"wide over the spacer", 2, two, "a 界_b", 1},
		{"wide over the character", 1, two, "a界_ b", -1},
		{"wide over the cell before", 0, two, "界_  b", 2},
		{"next to it", 3, one, "a世_xb", -1},
		{"before it", 0, one, "x世_ b", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := NewFrame(5, 1)
			f.Text(0, 0, "a   b", Style{})
			f.Set(4, 0, Cell{Text: "b", Width: 1})
			f.Set(1, 0, Cell{Text: "世", Width: 2, Style: st, Link: lk})
			if got := row(f, 0); got != "a世_ b" {
				t.Fatalf("setup row = %q", got)
			}
			f.Set(tc.at, 0, tc.c)
			if got := row(f, 0); got != tc.want {
				t.Fatalf("row = %q, want %q", got, tc.want)
			}
			for x := 0; x < f.W; x++ {
				c := f.At(x, 0)
				if c.Width == 2 && (x+1 >= f.W || f.At(x+1, 0).Width != 0) {
					t.Errorf("wide character at %d without its spacer", x)
				}
				if c.Width == 0 && (x == 0 || f.At(x-1, 0).Width != 2) {
					t.Errorf("spacer at %d without its character", x)
				}
			}
			if tc.space >= 0 {
				if c := f.At(tc.space, 0); c.Style != st || c.Link != lk {
					t.Errorf("cell %d: the space a cut pair leaves = %+v, want its style and link", tc.space, c)
				}
			}
		})
	}
}

// Writing a spacer is a raw store: a caller that writes a wide character
// and then its own spacer keeps the character (prompt.go's drawChars).
func TestSetSpacerAfterOwnWide(t *testing.T) {
	f := NewFrame(3, 1)
	f.Set(0, 0, Cell{Text: "世", Width: 2})
	f.Set(1, 0, Cell{Width: 0})
	if got := row(f, 0); got != "世_ " {
		t.Fatalf("row = %q, want %q", got, "世_ ")
	}
}
