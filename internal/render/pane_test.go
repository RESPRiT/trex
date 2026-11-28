package render

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"go.mitchellh.com/libghostty"
)

// paneTerm returns a cols×rows terminal with scrollback, fed s.
func paneTerm(t testing.TB, cols, rows int, s string) *libghostty.Terminal {
	t.Helper()
	term, err := libghostty.NewTerminal(libghostty.WithSize(uint16(cols), uint16(rows)), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(term.Close)
	term.VTWrite([]byte(s))
	return term
}

// drawPane updates a render state from term and draws it into a new
// w×h frame with d.
func drawPane(t testing.TB, d *PaneDrawer, term *libghostty.Terminal, w, h int, scope string) *Frame {
	t.Helper()
	rs, err := libghostty.NewRenderState()
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	if err := rs.Update(term); err != nil {
		t.Fatal(err)
	}
	f := NewFrame(w, h)
	if _, err := d.Draw(f, rs, 0, 0, w, h, false, Links{Term: term, Scope: scope}); err != nil {
		t.Fatal(err)
	}
	return f
}

func newDrawer(t testing.TB) *PaneDrawer {
	t.Helper()
	d, err := NewPaneDrawer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func osc8(uri, text string) string { return "\x1b]8;;" + uri + "\x1b\\" + text + "\x1b]8;;\x1b\\" }

// rowLinks describes row y of f: its text, and under it each cell's link
// as a letter, in order of first appearance ('.' for none), so tests can
// say which cells share a link.
func rowLinks(f *Frame, y int, names map[*Link]byte) (text, links string) {
	var tb, lb strings.Builder
	for x := range f.W {
		c := f.At(x, y)
		if c.Width != 0 {
			tb.WriteString(c.Text)
		} else {
			tb.WriteByte('|')
		}
		if c.Link == nil {
			lb.WriteByte('.')
			continue
		}
		if _, ok := names[c.Link]; !ok {
			names[c.Link] = byte('A' + len(names))
		}
		lb.WriteByte(names[c.Link])
	}
	return tb.String(), lb.String()
}

func TestPaneLinks(t *testing.T) {
	d := newDrawer(t)
	term := paneTerm(t, 12, 4, osc8("https://example.com", "link")+" plain\r\n"+
		osc8("javascript:alert(1)", "js")+" "+osc8("", "none")+"\r\n"+
		"\x1b]8;id=x;https://example.com\x1b\\same\x1b]8;;\x1b\\ "+osc8("https://example.com/b", "b")+"\r\n"+
		osc8("http://w", "日e\u0301x"))
	f := drawPane(t, d, term, 12, 4, "p1")
	names := map[*Link]byte{}
	want := []struct{ text, links string }{
		{"link plain  ", "AAAA........"},
		{"js none     ", "............"},
		{"same b      ", "AAAA.B......"},
		{"日|e\u0301x        ", "CCCC........"},
	}
	for y, w := range want {
		if text, links := rowLinks(f, y, names); text != w.text || links != w.links {
			t.Errorf("row %d: %q %q, want %q %q", y, text, links, w.text, w.links)
		}
	}
	l := f.At(0, 0).Link
	if l == nil || l.uri != "https://example.com" || !strings.HasPrefix(l.id, "trex") {
		t.Fatalf("link %+v", l)
	}
	if f.At(5, 2).Link.uri != "https://example.com/b" || f.At(0, 3).Link.uri != "http://w" {
		t.Errorf("uris %q %q", f.At(5, 2).Link.uri, f.At(0, 3).Link.uri)
	}

	// The next frame has the same links; another scope doesn't.
	g := drawPane(t, d, term, 12, 4, "p1")
	if g.At(0, 0).Link != l {
		t.Error("a link changed between frames")
	}
	other := paneTerm(t, 12, 1, osc8("https://example.com", "link"))
	o := drawPane(t, d, other, 12, 1, "p2")
	if ol := o.At(0, 0).Link; ol == nil || ol == l || ol.id == l.id || ol.uri != l.uri {
		t.Errorf("another scope: %+v, first %+v", ol, l)
	}

	// Without a terminal, no links.
	rs, _ := libghostty.NewRenderState()
	defer rs.Close()
	_ = rs.Update(term)
	n := NewFrame(12, 4)
	if _, err := d.Draw(n, rs, 0, 0, 12, 4, false, Links{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range n.Cells {
		if c.Link != nil {
			t.Fatal("a link without Links")
		}
	}
}

// A wide character in a link that is cut at the rect's edge becomes a
// space in the link.
func TestPaneLinkClipped(t *testing.T) {
	d := newDrawer(t)
	term := paneTerm(t, 6, 1, osc8("https://x", "a日b"))
	f := drawPane(t, d, term, 2, 1, "p")
	if text, links := rowLinks(f, 0, map[*Link]byte{}); text != "a " || links != "AA" {
		t.Errorf("%q %q", text, links)
	}
}

// URIs trex doesn't pass on are drawn as plain text, whole.
func TestPaneLinkRejected(t *testing.T) {
	d := newDrawer(t)
	long := "https://example.com/" + strings.Repeat("a", MaxLinkURI)
	enc := "https://example.com/" + strings.Repeat(" ", MaxLinkURI/3)
	term := paneTerm(t, 10, 4, osc8("javascript:x", "js")+"\r\n"+osc8(long, "long")+"\r\n"+osc8(enc, "enc")+"\r\n"+osc8("HTTPS://X/\x7f", "ok"))
	f := drawPane(t, d, term, 10, 4, "p")
	for y, w := range []string{"js", "long", "enc"} {
		if text, links := rowLinks(f, y, map[*Link]byte{}); !strings.HasPrefix(text, w) || links != ".........." {
			t.Errorf("row %d: %q %q", y, text, links)
		}
	}
	if l := f.At(0, 3).Link; l == nil || l.uri != "HTTPS://X/%7F" {
		t.Errorf("upper-case scheme: %+v", l)
	}
}

// Links come from the rows drawn, with scrollback and with the viewport
// scrolled into it, as copy mode scrolls its clone.
func TestPaneLinksScrolled(t *testing.T) {
	d := newDrawer(t)
	var b strings.Builder
	for i := range 40 {
		fmt.Fprintf(&b, "%s plain\r\n", osc8(fmt.Sprintf("https://e.com/%d", i), fmt.Sprintf("L%02d", i)))
	}
	term := paneTerm(t, 12, 5, b.String())
	check := func(name string) {
		t.Helper()
		f := drawPane(t, d, term, 12, 5, "p")
		for y := range 5 {
			text := f.At(0, y).Text + f.At(1, y).Text + f.At(2, y).Text
			n, err := strconv.Atoi(strings.TrimPrefix(text, "L"))
			if err != nil {
				if text != "   " || f.At(0, y).Link != nil {
					t.Errorf("%s row %d: %q, link %+v", name, y, text, f.At(0, y).Link)
				}
				continue
			}
			want := fmt.Sprintf("https://e.com/%d", n)
			for x := range 3 {
				if l := f.At(x, y).Link; l == nil || l.uri != want {
					t.Errorf("%s row %d (%q) cell %d: %+v, want %s", name, y, text, x, l, want)
				}
			}
			if l := f.At(4, y).Link; l != nil {
				t.Errorf("%s row %d: plain text linked to %s", name, y, l.uri)
			}
		}
	}
	check("bottom")
	if err := term.ScrollViewportRow(7); err != nil {
		t.Fatal(err)
	}
	f := drawPane(t, d, term, 12, 5, "p")
	if got := f.At(1, 0).Text + f.At(2, 0).Text; got != "07" {
		t.Fatalf("scrolled to row 7, top row is L%s", got)
	}
	check("scrolled")
	if err := term.ScrollViewportTop(); err != nil {
		t.Fatal(err)
	}
	check("top")
}
