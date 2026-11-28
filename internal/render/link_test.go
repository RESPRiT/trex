package render

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// emu is a small terminal for checking what a Renderer writes: it knows
// the sequences the Renderer uses (CUP, SGR, ED 2, EL, OSC 8 and the
// modes it ignores) and fails on anything else. A cell written while a
// hyperlink is open gets the link; so does each cell ED or EL clears, as
// the worst a terminal might do, so a link left open across a clear
// shows.
type emu struct {
	w, h  int
	cells []emuCell
	x, y  int
	style Style
	link  string // "id=…;uri" of the open link, or ""
}

type emuCell struct {
	text  string
	width int // 0 for a wide character's spacer
	style Style
	link  string
}

func newEmu(w, h int) *emu {
	e := &emu{w: w, h: h, cells: make([]emuCell, w*h)}
	e.erase()
	return e
}

func (e *emu) erase() {
	for i := range e.cells {
		e.cells[i] = emuCell{text: " ", width: 1, style: e.style, link: e.link}
	}
}

func (e *emu) feed(b []byte) error {
	for len(b) > 0 {
		switch {
		case b[0] == 0x1b && len(b) > 1 && b[1] == '[':
			i := 2
			for i < len(b) && b[i] >= 0x20 && b[i] <= 0x3f {
				i++
			}
			if i >= len(b) {
				return fmt.Errorf("unterminated CSI %q", b)
			}
			if err := e.csi(string(b[2:i]), b[i]); err != nil {
				return err
			}
			b = b[i+1:]
		case b[0] == 0x1b && len(b) > 1 && b[1] == ']':
			end := bytes.Index(b, []byte("\x1b\\"))
			if end < 0 {
				return fmt.Errorf("unterminated OSC %q", b)
			}
			body := string(b[2:end])
			for _, c := range []byte(body) {
				if c < 0x20 || c > 0x7e {
					return fmt.Errorf("byte %#x in OSC %q", c, body)
				}
			}
			rest, ok := strings.CutPrefix(body, "8;")
			if !ok {
				return fmt.Errorf("OSC %q", body)
			}
			params, uri, ok := strings.Cut(rest, ";")
			switch {
			case !ok:
				return fmt.Errorf("OSC 8 without a URI field: %q", body)
			case uri == "" && params != "":
				return fmt.Errorf("OSC 8 close with parameters: %q", body)
			case uri != "" && !strings.HasPrefix(params, "id=trex"):
				return fmt.Errorf("OSC 8 without a trex id: %q", body)
			case uri == "":
				e.link = ""
			default:
				e.link = params + ";" + uri
			}
			b = b[end+2:]
		case b[0] < 0x20 || b[0] == 0x7f:
			return fmt.Errorf("control %#x before %q", b[0], b)
		default:
			r, n := utf8.DecodeRune(b)
			if r == utf8.RuneError && n == 1 {
				return fmt.Errorf("invalid UTF-8 %q", b)
			}
			if err := e.put(r); err != nil {
				return err
			}
			b = b[n:]
		}
	}
	return nil
}

func (e *emu) csi(params string, final byte) error {
	switch final {
	case 'H':
		if params == "" {
			params = "1;1"
		}
		row, col, _ := strings.Cut(params, ";")
		y, err1 := strconv.Atoi(row)
		x, err2 := strconv.Atoi(col)
		if err1 != nil || err2 != nil || x < 1 || y < 1 || x > e.w || y > e.h {
			return fmt.Errorf("CUP %q", params)
		}
		e.x, e.y = x-1, y-1
	case 'J':
		if params != "2" {
			return fmt.Errorf("ED %q", params)
		}
		e.erase()
	case 'K':
		if params != "" {
			return fmt.Errorf("EL %q", params)
		}
		row := e.cells[e.y*e.w : (e.y+1)*e.w]
		if e.x > 0 && e.x < e.w && row[e.x].width == 0 {
			row[e.x-1] = emuCell{text: " ", width: 1} // erasing a spacer erases its character
		}
		for x := e.x; x < e.w; x++ {
			row[x] = emuCell{text: " ", width: 1, style: e.style, link: e.link}
		}
	case 'm':
		return e.sgr(params)
	case 'h', 'l', 'q':
		// modes, synchronized output, cursor shape
	default:
		return fmt.Errorf("CSI %q %c", params, final)
	}
	return nil
}

func (e *emu) sgr(params string) error {
	ps := strings.Split(params, ";")
	n := func(i int) int { v, _ := strconv.Atoi(ps[i]); return v }
	for i := 0; i < len(ps); i++ {
		switch v := n(i); {
		case v == 0:
			e.style = Style{}
		case v >= 1 && v <= 9 || v == 53:
			e.style.Attrs |= map[int]Attr{1: AttrBold, 2: AttrFaint, 3: AttrItalic, 4: AttrUnderline, 5: AttrBlink, 7: AttrInverse, 8: AttrInvisible, 9: AttrStrike, 53: AttrOverline}[v]
		case v >= 30 && v <= 37:
			e.style.Fg = Color{Kind: ColorPalette, V: uint32(v - 30)}
		case v >= 90 && v <= 97:
			e.style.Fg = Color{Kind: ColorPalette, V: uint32(v - 90 + 8)}
		case v >= 40 && v <= 47:
			e.style.Bg = Color{Kind: ColorPalette, V: uint32(v - 40)}
		case v >= 100 && v <= 107:
			e.style.Bg = Color{Kind: ColorPalette, V: uint32(v - 100 + 8)}
		case v == 38 || v == 48:
			var c Color
			switch n(i + 1) {
			case 5:
				c, i = Color{Kind: ColorPalette, V: uint32(n(i + 2))}, i+2
			case 2:
				c, i = Color{Kind: ColorRGB, V: uint32(n(i+2)<<16 | n(i+3)<<8 | n(i+4))}, i+4
			default:
				return fmt.Errorf("SGR %q", params)
			}
			if v == 38 {
				e.style.Fg = c
			} else {
				e.style.Bg = c
			}
		default:
			return fmt.Errorf("SGR %q", params)
		}
	}
	return nil
}

// put writes r at the cursor. 日 is the one wide character. A character
// of no width (a mark, a format character, a selector) joins the
// character left of the cursor, as terminals do, whatever wrote it: so
// one written just after a cursor move joins the cell before, which
// match then catches. One with nothing to its left is an error.
func (e *emu) put(r rune) error {
	if zeroWidth(r) {
		x := e.x - 1
		if x > 0 && e.cells[e.y*e.w+x].width == 0 {
			x-- // the spacer's wide character
		}
		if x < 0 {
			return fmt.Errorf("%U with nothing left of the cursor", r)
		}
		e.cells[e.y*e.w+x].text += string(r)
		return nil
	}
	w := 1
	if r == '日' {
		w = 2
	}
	if e.x+w > e.w {
		return fmt.Errorf("%q at column %d runs past the edge", r, e.x)
	}
	row := e.cells[e.y*e.w : (e.y+1)*e.w]
	blank := emuCell{text: " ", width: 1}
	for x := e.x; x < e.x+w; x++ {
		switch {
		case row[x].width == 0 && x > 0:
			row[x-1] = blank // overwriting a spacer erases its character
		case row[x].width == 2 && x+1 < e.w:
			row[x+1] = blank // and the other way round
		}
	}
	row[e.x] = emuCell{text: string(r), width: w, style: e.style, link: e.link}
	if w == 2 {
		row[e.x+1] = emuCell{width: 0, style: e.style, link: e.link}
	}
	e.x += w
	return nil
}

// zeroWidth reports whether a terminal gives r no width, joining it to
// the character before.
func zeroWidth(r rune) bool {
	return unicode.In(r, unicode.M, unicode.Cf, unicode.Variation_Selector) && r != 0xad
}

// shown is what a terminal shows of c in its first column, by the
// filter's rule: c's text as appendCellText leaves it, or a blank if
// that is empty or starts with a code point of no width (to the emulator
// or to joinsLeft: a kept soft hyphen is width 1 here, but the renderer
// blanks it); and that text's width.
func shown(c Cell) (string, int) {
	s := cellText(c.Text)
	if p, _ := utf8.DecodeRuneInString(s); s != "" && (zeroWidth(p) || joinsLeft(p)) {
		s = ""
	}
	switch {
	case s == "":
		return " ", 1
	case strings.HasPrefix(s, "日"):
		return s, 2
	}
	return s, 1
}

// match fails unless the emulator shows f: each cell as shown says, and
// the second column of a wide cell shown narrow as a blank.
func (e *emu) match(f *Frame) error {
	for i, c := range f.Cells {
		got := e.cells[i]
		want := emuCell{style: c.Style}
		if c.Width == 0 {
			if _, w := shown(f.Cells[i-1]); w == 1 {
				want.text, want.width = " ", 1 // a wide cell shown narrow
			}
		} else {
			want.text, want.width = shown(c)
		}
		if c.Link != nil {
			want.link = "id=" + c.Link.id + ";" + c.Link.uri
		}
		if want.width == 0 {
			if got.width != 0 {
				return fmt.Errorf("cell %d,%d: %+v, want a spacer", i%f.W, i/f.W, got)
			}
			continue
		}
		if got != want {
			return fmt.Errorf("cell %d,%d: %+v, want %+v", i%f.W, i/f.W, got, want)
		}
	}
	return nil
}

func testLink(n int) *Link {
	return &Link{id: "trex" + strconv.Itoa(n), uri: "https://example.com/" + strconv.Itoa(n)}
}

// TestDrawLinksModel draws random sequences of frames, with random links
// and invalidations, and replays what the Renderer wrote: each frame ends
// with no link open, and the screen shows each frame, every cell's text,
// style and link.
func TestDrawLinksModel(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	links := []*Link{nil, nil, testLink(1), testLink(2), testLink(3)}
	styles := []Style{{}, {Attrs: AttrBold}, {Fg: Color{Kind: ColorPalette, V: 3}}, {Bg: Color{Kind: ColorRGB, V: 0x102030}, Attrs: AttrUnderline}}
	// The last texts are what the cell filter changes: the screen shows
	// them as shown says, so a mark left alone must show as a blank, not
	// join the cell before.
	texts := []string{"a", "b", " ", " ", "日", "e\u0301", "a\u202e", "\x7f", "\u202e", "b\u2066\u2069", "e\u0301\u200b", "\x1b", "日\u202e", "\u2067",
		"\u00ad\u0301", "\x01\u0301", "a\u2066"}
	wide := func(s string) bool { return s == "日" || s == "日\u202e" || s == "\u2067" || s == "a\u2066" }
	cell := func() Cell {
		return Cell{Text: texts[rng.IntN(len(texts))], Width: 1, Style: styles[rng.IntN(len(styles))], Link: links[rng.IntN(len(links))]}
	}
	// fillRow draws a random row, keeping the frame consistent: a wide
	// character only where it fits, followed by its spacer.
	fillRow := func(f *Frame, y int) {
		for x := 0; x < f.W; {
			c := cell()
			if wide(c.Text) {
				if x+1 >= f.W {
					c.Text = "a"
				} else {
					c.Width = 2
				}
			}
			f.Set(x, y, c)
			x += int(c.Width)
		}
	}
	for seq := range 300 {
		var out bytes.Buffer
		r := New(&out)
		r.Truecolor = true
		w, h := 1+rng.IntN(8), 1+rng.IntN(4)
		e := newEmu(w, h)
		e.link = "id=junk;https://junk" // whatever the terminal had
		var prev *Frame
		for frame := range 12 {
			if prev == nil || rng.IntN(10) == 0 {
				if prev != nil && rng.IntN(2) == 0 {
					w, h = 1+rng.IntN(8), 1+rng.IntN(4)
				}
				f := NewFrame(w, h)
				for y := range h {
					fillRow(f, y)
				}
				prev = f
			} else {
				f := &Frame{W: prev.W, H: prev.H, Cells: append([]Cell(nil), prev.Cells...)}
				for y := range f.H {
					switch rng.IntN(4) {
					case 0:
						fillRow(f, y)
					case 1: // links and styles only
						for x := range f.W {
							i := y*f.W + x
							if rng.IntN(2) == 0 {
								f.Cells[i].Link = links[rng.IntN(len(links))]
							}
							if rng.IntN(4) == 0 {
								f.Cells[i].Style = styles[rng.IntN(len(styles))]
							}
						}
						// a spacer has its character's link
						for x := 1; x < f.W; x++ {
							if i := y*f.W + x; f.Cells[i].Width == 0 {
								f.Cells[i].Link, f.Cells[i].Style = f.Cells[i-1].Link, f.Cells[i-1].Style
							}
						}
					}
				}
				prev = f
			}
			if e.w != prev.W || e.h != prev.H {
				e = newEmu(prev.W, prev.H)
				e.link, e.style = "id=junk;https://junk", Style{Attrs: AttrBold}
			}
			if rng.IntN(6) == 0 {
				r.Invalidate()
				e.link, e.style = "id=junk;https://junk", Style{Attrs: AttrBold}
			}
			out.Reset()
			if err := r.Draw(prev); err != nil {
				t.Fatal(err)
			}
			if err := e.feed(out.Bytes()); err != nil {
				t.Fatalf("seq %d frame %d: %v\n%q", seq, frame, err, out.Bytes())
			}
			if e.link != "" {
				t.Fatalf("seq %d frame %d: link %q open at the end of the frame\n%q", seq, frame, e.link, out.Bytes())
			}
			if err := e.match(prev); err != nil {
				t.Fatalf("seq %d frame %d: %v\n%q", seq, frame, err, out.Bytes())
			}
		}
	}
}

// draw draws each frame in turn on a fresh renderer and returns what the
// last Draw wrote.
func draw(t *testing.T, frames ...*Frame) string {
	t.Helper()
	var out bytes.Buffer
	r := New(&out)
	for _, f := range frames {
		out.Reset()
		if err := r.Draw(f); err != nil {
			t.Fatal(err)
		}
	}
	return out.String()
}

func open(l *Link) string { return "\x1b]8;id=" + l.id + ";" + l.uri + "\x1b\\" }

func linked(f *Frame, x, y int, s string, l *Link) {
	for _, r := range s {
		f.Set(x, y, Cell{Text: string(r), Width: 1, Link: l})
		x++
	}
}

func TestDrawLinks(t *testing.T) {
	l1, l2 := testLink(1), testLink(2)

	// A run is opened before its first cell and closed before the next
	// cell without a link; the last link is closed before the frame
	// ends, and before the status row.
	f := NewFrame(8, 2)
	f.Text(0, 0, "ab", Style{})
	linked(f, 2, 0, "cd", l1)
	f.Text(4, 0, "e", Style{})
	linked(f, 6, 0, "gh", l2)
	f.Text(0, 1, "status", Style{Attrs: AttrInverse})
	got := draw(t, f)
	if want := "ab" + open(l1) + "cd" + linkClose + "e\x1b[1;7H" + open(l2) + "gh\x1b[2;1H\x1b[0;7m" + linkClose + "status"; !strings.Contains(got, want) {
		t.Errorf("runs:\n%q\nwant within it\n%q", got, want)
	}
	f2 := NewFrame(8, 1)
	linked(f2, 0, 0, "linked!!", l1)
	if got := draw(t, f2); !strings.HasSuffix(got, open(l1)+"linked!!"+linkClose+"\x1b[0m\x1b[?2026l") {
		t.Errorf("end of frame: %q", got)
	}

	// Unchanged linked cells aren't written again; a cell whose link
	// alone changed is, and so is one whose link went or came.
	a := NewFrame(8, 1)
	linked(a, 0, 0, "abcd", l1)
	a.Text(4, 0, "efgh", Style{})
	b := NewFrame(8, 1)
	linked(b, 0, 0, "abcd", l1)
	b.Text(4, 0, "efgh", Style{})
	if got := draw(t, a, b); strings.Contains(got, "]8;") || strings.Contains(got, "abcd") {
		t.Errorf("unchanged: %q", got)
	}
	c := NewFrame(8, 1)
	linked(c, 0, 0, "ab", l1)
	linked(c, 2, 0, "c", l2)
	c.Text(3, 0, "d", Style{})
	linked(c, 4, 0, "e", l1)
	c.Text(5, 0, "fgh", Style{})
	if got, want := draw(t, a, c), "\x1b[1;3H\x1b[0m"+open(l2)+"c"+linkClose+"d"+open(l1)+"e"+linkClose+"\x1b[0m"; !strings.Contains(got, want) {
		t.Errorf("links changed:\n%q\nwant within it\n%q", got, want)
	}

	// A run partly drawn again reopens with the same id.
	d := NewFrame(8, 1)
	linked(d, 0, 0, "abXd", l1)
	d.Text(4, 0, "efgh", Style{})
	if got, want := draw(t, a, d), "\x1b[1;3H\x1b[0m"+open(l1)+"X"+linkClose+"\x1b[0m"; !strings.Contains(got, want) {
		t.Errorf("partial run:\n%q\nwant within it\n%q", got, want)
	}

	// A full redraw closes any link before it clears.
	var out bytes.Buffer
	r := New(&out)
	if err := r.Draw(a); err != nil {
		t.Fatal(err)
	}
	r.Invalidate()
	out.Reset()
	if err := r.Draw(a); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasPrefix(got, "\x1b[?2026h\x1b[?25l"+linkClose+"\x1b[0m\x1b[H\x1b[2J\x1b[1;1H"+open(l1)+"abcd"+linkClose) {
		t.Errorf("after Invalidate: %q", got)
	}

	// A wide character in a link is written once, inside it.
	w := NewFrame(6, 1)
	w.Set(0, 0, Cell{Text: "日", Width: 2, Link: l1})
	linked(w, 2, 0, "x", l1)
	if got := draw(t, w); !strings.Contains(got, open(l1)+"日x"+linkClose) {
		t.Errorf("wide: %q", got)
	}
}

// Frame.Set keeps a wide character's link when it cuts it to a space at
// the frame's edge, and gives the spacer the link.
func TestSetKeepsLink(t *testing.T) {
	l := testLink(1)
	f := NewFrame(3, 1)
	f.Set(2, 0, Cell{Text: "日", Width: 2, Link: l})
	if c := f.At(2, 0); c.Text != " " || c.Width != 1 || c.Link != l {
		t.Errorf("cut: %+v", c)
	}
	f.Set(0, 0, Cell{Text: "日", Width: 2, Link: l})
	if c := f.At(1, 0); c.Width != 0 || c.Link != l {
		t.Errorf("spacer: %+v", c)
	}
}

// Leave closes any link first, and a Send between frames never falls
// inside one.
func TestLeaveClosesLink(t *testing.T) {
	var out bytes.Buffer
	r := New(&out)
	if err := r.Leave(); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), linkClose) {
		t.Errorf("Leave wrote %q", out.String())
	}
}

// setHostname makes the local host's name h for the test.
func setHostname(t testing.TB, h string) {
	old := hostname
	hostname = func() string { return h }
	t.Cleanup(func() { hostname = old })
}

func TestLinkURI(t *testing.T) {
	setHostname(t, "lilly.example.com")
	long := "https://example.com/" + strings.Repeat("a", MaxLinkURI-len("https://example.com/"))
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"https://example.com/a?b=c;d#e", "https://example.com/a?b=c;d#e", true},
		{"http://x", "http://x", true},
		{"HTTPS://X", "HTTPS://X", true},
		{"mailto:a@b.c", "mailto:a@b.c", true},
		{"MailTo:a@b.c", "MailTo:a@b.c", true},
		{"mailto:a@b?x", "", false},
		{"mailto:a@b.c?subject=hi&body=x", "", false},
		{"mailto:a@b.c%0Abcc:c@d", "", false},
		{"mailto:a@b.c%0dbcc:c@d", "", false},
		{"mailto:a@b.c\nbcc:c@d", "", false}, // encoded to %0A
		{"mailto:a%40b.c", "mailto:a%40b.c", true},
		{"https://x/\x1b]8;;\x07\x1b\\\u009c\x7f\xff", "https://x/%1B]8;;%07%1B\\%C2%9C%7F%FF", true},
		{"https://x/%41", "https://x/%41", true},
		{long, long, true},
		{long + "b", "", false},
		{long[:MaxLinkURI-1] + " ", "", false}, // too long once encoded
		{"", "", false},
		{"ftp://host/f", "", false},
		{"javascript:alert(1)", "", false},
		{"data:text/html,x", "", false},
		{"vbscript:x", "", false},
		{"ssh://host", "", false},
		{"https", "", false},
		{"https//x", "", false},
		{":https://x", "", false},
		{"ht tp://x", "", false},
		{" https://x", "", false},
		{"\x00https://x", "", false},
		{"httpx://x", "", false},
		{"http\u017f://x", "", false}, // long s, which Unicode folds to s
		{"\u212aile:///x", "", false}, // Kelvin sign, which folds to k
		{"HTTP\u0130://x", "", false},

		// file: only this host's files
		{"file:///etc/hosts", "file:///etc/hosts", true},
		{"file:/etc/hosts", "file:/etc/hosts", true},
		{"FILE:///a b", "FILE:///a%20b", true},
		{"file://localhost/etc", "file://localhost/etc", true},
		{"file://LOCALHOST/etc", "file://LOCALHOST/etc", true},
		{"file://lilly.example.com/x", "file://lilly.example.com/x", true},
		{"file://LILLY.Example.COM/x", "file://LILLY.Example.COM/x", true},
		{"file://lilly/x", "file://lilly/x", true},
		{"file://lilly.other.org/x", "", false},
		{"file://otherhost/x", "", false},
		{"file://lilly.example.com.evil/x", "", false},
		{"file://lillyx/x", "", false},
		{"file://lilly:80/x", "", false},
		{"file://user@lilly/x", "", false},
		{"file://lil%6Cy/x", "", false},
		{"file://lil ly/x", "", false},
		{"file://[::1]/x", "", false},
		{"file://lilly./x", "", false},
		{"file://.lilly/x", "", false},
		{"file://lilly", "", false},
		{"file://", "", false},
		{"file:", "", false},
		{"file:x", "", false},
		{"file:\u00e9/x", "", false},
		{"file://lilly/home/harrison/My%20Files/a%23b.txt", "file://lilly/home/harrison/My%20Files/a%23b.txt", true}, // ls --hyperlink
		{"file:///a?q=//x#//y", "file:///a?q=//x#//y", true},
		{"file:///a%2e%2E/b", "file:///a%2e%2E/b", true},
	} {
		got, ok := linkURI(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("linkURI(%q) = %q, %v, want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// File URIs that a file handler could read as another machine's file
// are plain text.
func TestLinkURIOtherHostPaths(t *testing.T) {
	setHostname(t, "lilly")
	for name, uri := range otherHostFiles {
		if got, ok := linkURI(uri); ok {
			t.Errorf("%s: %q passed as %q", name, uri, got)
		}
	}
}

// otherHostFiles are file URIs naming another machine's file by way of
// slashes, backslashes, or their percent-encodings, or by a host whose
// first label is the local name, lilly.
var otherHostFiles = map[string]string{
	"four slashes":                  `file:////host/share`,
	"five slashes":                  `file://///host/share`,
	"UNC backslashes":               `file:///\\host\share`,
	"backslash after one slash":     `file:/\evil.example/x`,
	"backslash after a dot":         `file:/./\evil/x`,
	"encoded slashes":               `file:///%2F%2Fhost/share`,
	"encoded backslashes":           `file:/%5C%5Cevil/x`,
	"encoded slashes, lower case":   `file:///%2f%2fhost/share`,
	"encoded backslash, lower case": `file://lilly/%5cx`,
	"double slash later in a path":  `file://lilly/a//b`,
	"backslash in the query":        `file:///a?\x`,
	"local short name, then more":   `file://lilly.evil.example/x`,
}

// localFile matches the local name, or its first label, but not a longer
// name whose first label is the local name; with no local name only an
// empty host and localhost.
func TestLocalFile(t *testing.T) {
	for _, tc := range []struct {
		local, rest string
		ok          bool
	}{
		{"lilly", "//lilly/x", true},
		{"lilly", "//LILLY/x", true},
		{"lilly", "//lilly.example.com/x", false},
		{"lilly", "//lilly.evil.example/x", false},
		{"lilly", "//lillyx/x", false},
		{"lilly.example.com", "//lilly/x", true},
		{"lilly.example.com", "//example/x", false},
		{"", "//localhost/x", true},
		{"", "///x", true},
		{"", "//lilly/x", false},
		{"", "///", true},
	} {
		if got := localFile(tc.rest, tc.local); got != tc.ok {
			t.Errorf("localFile(%q, local %q) = %v", tc.rest, tc.local, got)
		}
	}
}

func FuzzLinkURI(f *testing.F) {
	for _, s := range []string{"https://example.com", "javascript:x", "file:///a b", "file://lilly/x", "file://other/x", "mailto:\x1b\\", "", strings.Repeat("%", 3000), "http\u017f://x", "ftp://x"} {
		f.Add(s)
	}
	for _, s := range otherHostFiles {
		f.Add(s)
	}
	f.Add("mailto:a@b?x")
	f.Add("mailto:a@b%0Dx")
	setHostname(f, "lilly.example.com")
	f.Fuzz(func(t *testing.T, s string) {
		got, ok := linkURI(s)
		if !ok {
			if got != "" {
				t.Fatalf("rejected %q but returned %q", s, got)
			}
			return
		}
		if got == "" || len(got) > MaxLinkURI {
			t.Fatalf("%q: %d bytes", s, len(got))
		}
		for i := 0; i < len(got); i++ {
			if got[i] < 0x21 || got[i] > 0x7e {
				t.Fatalf("%q: byte %#x in %q", s, got[i], got)
			}
		}
		scheme, rest, _ := strings.Cut(got, ":")
		switch strings.ToLower(scheme) {
		case "http", "https":
		case "mailto":
			if low := strings.ToLower(rest); strings.Contains(rest, "?") || strings.Contains(low, "%0a") || strings.Contains(low, "%0d") {
				t.Fatalf("%q: mailto URI %q", s, got)
			}
		case "file":
			if auth, ok := strings.CutPrefix(rest, "//"); ok {
				host, _, _ := strings.Cut(auth, "/")
				switch strings.ToLower(host) {
				case "", "localhost", "lilly", "lilly.example.com":
				default:
					t.Fatalf("%q: file host %q", s, host)
				}
			} else if !strings.HasPrefix(rest, "/") {
				t.Fatalf("%q: file URI %q", s, got)
			}
			path, _, _ := strings.Cut(rest, "?")
			path, _, _ = strings.Cut(path, "#")
			path = strings.TrimPrefix(path, "//")
			low := strings.ToLower(path)
			if strings.Contains(got, `\`) || strings.Contains(path, "//") || strings.Contains(low, "%2f") || strings.Contains(low, "%5c") {
				t.Fatalf("%q: file URI %q may name another host", s, got)
			}
		default:
			t.Fatalf("%q: scheme %q", s, scheme)
		}
	})
}
