package input

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// piece is input arriving after a gap.
type piece struct {
	gap time.Duration
	s   string
}

// run feeds pieces as the client's loop does, calling Expire whenever a
// deadline passes between them, then Close.
func run(p *Parser, pieces ...piece) []uv.Event {
	var evs []uv.Event
	now := t0
	for _, pc := range pieces {
		next := now.Add(pc.gap)
		for d := p.Deadline(); !d.IsZero() && !d.After(next); d = p.Deadline() {
			evs = append(evs, p.Expire(d)...)
		}
		now = next
		evs = append(evs, p.Feed([]byte(pc.s), now)...)
	}
	return append(evs, p.Close()...)
}

func show(evs []uv.Event) string {
	var b []string
	for _, e := range evs {
		b = append(b, fmt.Sprintf("%T%+v", e, e))
	}
	return strings.Join(b, " ")
}

func key(code rune, mod uv.KeyMod) uv.Event { return uv.KeyPressEvent{Code: code, Mod: mod} }
func text(s string) uv.Event {
	r := []rune(s)[0]
	return uv.KeyPressEvent{Code: r, Text: s}
}

// corpus is what a terminal sends, each the bytes of one event (paste:
// two markers around its text).
var corpus = []struct {
	name string
	s    string
	want []uv.Event
}{
	{"up", "\x1b[A", []uv.Event{key(uv.KeyUp, 0)}},
	{"shift+up", "\x1b[1;2A", []uv.Event{key(uv.KeyUp, uv.ModShift)}},
	{"ss3 up", "\x1bOA", []uv.Event{key(uv.KeyUp, 0)}},
	{"ss3 F1", "\x1bOP", []uv.Event{key(uv.KeyF1, 0)}},
	{"F5", "\x1b[15~", []uv.Event{key(uv.KeyF5, 0)}},
	{"ctrl+F5", "\x1b[15;5~", []uv.Event{key(uv.KeyF5, uv.ModCtrl)}},
	{"kitty ctrl+b", "\x1b[98;5u", []uv.Event{key('b', uv.ModCtrl)}},
	{"kitty escape", "\x1b[27u", []uv.Event{key(uv.KeyEscape, 0)}},
	{"alt+up legacy", "\x1b\x1b[A", []uv.Event{key(uv.KeyUp, uv.ModAlt)}},
	{"sgr press", "\x1b[<0;12;34M", []uv.Event{uv.MouseClickEvent{X: 11, Y: 33, Button: uv.MouseLeft}}},
	{"sgr release", "\x1b[<0;12;34m", []uv.Event{uv.MouseReleaseEvent{X: 11, Y: 33, Button: uv.MouseLeft}}},
	{"sgr wheel", "\x1b[<64;5;5M", []uv.Event{uv.MouseWheelEvent{X: 4, Y: 4, Button: uv.MouseWheelUp}}},
	{"sgr drag", "\x1b[<32;100;200M", []uv.Event{uv.MouseMotionEvent{X: 99, Y: 199, Button: uv.MouseLeft}}},
	{"x10 press", "\x1b[M !!", []uv.Event{uv.MouseClickEvent{X: 0, Y: 0, Button: uv.MouseLeft}}},
	{"focus in", "\x1b[I", []uv.Event{uv.FocusEvent{}}},
	{"focus out", "\x1b[O", []uv.Event{uv.BlurEvent{}}},
	{"paste", "\x1b[200~a\r\nb\x02\x1b[A\x1b[201~", []uv.Event{uv.PasteEvent{Content: "a\r\nb\x02\x1b[A"}, PasteEnd{}}},
	{"DA1", "\x1b[?62;22c", []uv.Event{uv.PrimaryDeviceAttributesEvent{62, 22}}},
	{"kitty flags", "\x1b[?1u", []uv.Event{uv.KeyboardEnhancementsEvent{Flags: 1}}},
	{"OSC 11 ST", "\x1b]11;rgb:0000/0000/0000\x1b\\", nil},
	{"OSC 11 BEL", "\x1b]11;rgb:ffff/ffff/ffff\a", nil},
	{"XTVERSION", "\x1bP>|kitty(0.40)\x1b\\", []uv.Event{uv.TerminalVersionEvent{Name: "kitty(0.40)"}}},
	{"alt+x", "\x1bx", []uv.Event{key('x', uv.ModAlt)}},
	{"alt+é", "\x1bé", []uv.Event{key('é', uv.ModAlt)}},
	{"é", "é", []uv.Event{text("é")}},
	{"euro", "€", []uv.Event{text("€")}},
	{"emoji", "😀", []uv.Event{text("😀")}},
	{"zwj family", "👨‍👩‍👧", []uv.Event{text("👨"), text("‍"), text("👩"), text("‍"), text("👧")}},
	{"text", "ab", []uv.Event{text("a"), text("b")}},
	{"esc run then up", "\x1b\x1b\x1b[A", []uv.Event{key(uv.KeyEscape, 0), key(uv.KeyEscape, 0), key(uv.KeyUp, 0)}},
	{"urxvt shift+insert", "\x1b[2$", []uv.Event{key(uv.KeyInsert, uv.ModShift)}},
	{"urxvt shift+F5", "\x1b[15$", []uv.Event{key(uv.KeyF5, uv.ModShift)}},
	{"urxvt ctrl+insert", "\x1b[2^", []uv.Event{key(uv.KeyInsert, uv.ModCtrl)}},
	{"urxvt ctrl+shift+insert", "\x1b[2@", []uv.Event{key(uv.KeyInsert, uv.ModCtrl|uv.ModShift)}},
	{"DECRPM", "\x1b[4;2$y", nil},
	{"OSC with C1 bytes in UTF-8", "\x1b]0;\u2713\a", nil},
	{"DCS with C1 bytes in UTF-8", "\x1bP\u2713\x1b\\", nil},
}

func init() {
	// The string replies decode to whatever the decoder makes of them
	// whole: its first event only.
	for i := range corpus {
		if corpus[i].want == nil {
			var dec uv.EventDecoder
			_, ev := dec.Decode([]byte(corpus[i].s))
			corpus[i].want = []uv.Event{ev}
		}
	}
}

// allowed is the longest gap after prefix that keeps a sequence whole:
// under EscTimeout while only ESC bytes and one more wait, under
// SeqTimeout once a body has begun.
func allowed(prefix string, mouse bool) time.Duration {
	p := &Parser{Mouse: mouse}
	p.Feed([]byte(prefix), t0)
	if p.waiting() && !p.pasting && !p.body() {
		return EscTimeout - time.Millisecond
	}
	return SeqTimeout - time.Millisecond
}

func TestCorpusWhole(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		for _, c := range corpus {
			if got := show(run(&Parser{Mouse: mouse}, piece{0, c.s})); got != show(c.want) {
				t.Errorf("mouse %v, %s: got %s, want %s", mouse, c.name, got, show(c.want))
			}
		}
	}
}

// Split anywhere, with no gap or a gap shorter than the deadline in
// force at the split (EscTimeout after ESC bytes and one more,
// SeqTimeout inside a body), every sequence decodes as it does whole; so
// does it split twice. The same with Parser.Mouse, whose deadlines are
// never shorter.
func TestCorpusSplits(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		for _, c := range corpus {
			want := show(c.want)
			for i := 1; i < len(c.s); i++ {
				for _, gap := range []time.Duration{0, allowed(c.s[:i], mouse)} {
					if got := show(run(&Parser{Mouse: mouse}, piece{0, c.s[:i]}, piece{gap, c.s[i:]})); got != want {
						t.Errorf("mouse %v, %s split at %d, gap %v: got %s, want %s", mouse, c.name, i, gap, got, want)
					}
					for j := i + 1; j < len(c.s); j++ {
						g := min(gap, allowed(c.s[:j], mouse)) / 2
						if got := show(run(&Parser{Mouse: mouse}, piece{0, c.s[:i]}, piece{g, c.s[i:j]}, piece{g, c.s[j:]})); got != want {
							t.Errorf("mouse %v, %s split at %d and %d, gaps %v: got %s, want %s", mouse, c.name, i, j, g, got, want)
						}
					}
				}
			}
		}
	}
}

// One byte at a time, with input before and after: still the same.
func TestCorpusBytewiseInContext(t *testing.T) {
	for _, c := range corpus {
		s := "x" + c.s + "y"
		want := show(append(append([]uv.Event{text("x")}, c.want...), text("y")))
		var pieces []piece
		for i := range len(s) {
			pieces = append(pieces, piece{time.Millisecond, s[i : i+1]})
		}
		for _, mouse := range []bool{false, true} {
			if got := show(run(&Parser{Mouse: mouse}, pieces...)); got != want {
				t.Errorf("mouse %v, %s bytewise: got %s, want %s", mouse, c.name, got, want)
			}
		}
	}
}

// An SGR mouse report split anywhere gives one mouse event and no key.
func TestMouseSplitIsOneEvent(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testMouseSplitIsOneEvent(t, mouse) })
	}
}

func testMouseSplitIsOneEvent(t *testing.T, mouse bool) {
	s := "\x1b[<35;120;48M"
	for i := 1; i < len(s); i++ {
		for _, gap := range []time.Duration{0, EscTimeout / 2, allowed(s[:i], mouse)} {
			evs := run(&Parser{Mouse: mouse}, piece{0, s[:i]}, piece{gap, s[i:]})
			if len(evs) != 1 {
				t.Fatalf("split at %d: %s", i, show(evs))
			}
			if _, ok := evs[0].(uv.MouseMotionEvent); !ok {
				t.Errorf("split at %d: %s", i, show(evs))
			}
		}
	}
}

// With a gap past the deadline, waiting input is settled before the rest
// arrives: ESC is Escape, two are alt+Escape, three are three Escapes;
// ESC and one byte is alt+that byte; a string introducer and more is
// alt+introducer and the rest is input; a CSI or SS3 is dropped, and so
// is the rest of it if it comes within SeqTimeout. A UTF-8 character is
// dropped.
func TestGapPastTimeout(t *testing.T) {
	esc := key(uv.KeyEscape, 0)
	for _, c := range []struct {
		a    string
		gap  time.Duration
		b    string
		want []uv.Event
		// With Parser.Mouse, if it differs: ESC [ waits SeqTimeout.
		mouse []uv.Event
	}{
		{"\x1b", EscTimeout, "x", []uv.Event{esc, text("x")}, nil},
		{"\x1b", EscTimeout - time.Millisecond, "x", []uv.Event{key('x', uv.ModAlt)}, nil},
		{"\x1b", SeqTimeout, "[A", []uv.Event{esc, text("["), key('a', uv.ModShift)}, nil},
		{"\x1b[", EscTimeout, "A", []uv.Event{key('[', uv.ModAlt), key('a', uv.ModShift)}, []uv.Event{key(uv.KeyUp, 0)}},
		{"\x1b[", EscTimeout, "1;2A", []uv.Event{key('[', uv.ModAlt), text("1"), text(";"), text("2"), key('a', uv.ModShift)}, []uv.Event{key(uv.KeyUp, uv.ModShift)}},
		{"\x1b[", SeqTimeout, "A", []uv.Event{key('[', uv.ModAlt), key('a', uv.ModShift)}, nil},
		{"\x1bO", EscTimeout, "A", []uv.Event{key('o', uv.ModAlt|uv.ModShift), key('a', uv.ModShift)}, nil},
		{"\x1b]", EscTimeout, "x", []uv.Event{key(']', uv.ModAlt), text("x")}, nil},
		{"\x1b\x1b", EscTimeout, "x", []uv.Event{key(uv.KeyEscape, uv.ModAlt), text("x")}, nil},
		{"\x1b\x1b\x1b", EscTimeout, "x", []uv.Event{esc, esc, esc, text("x")}, nil},
		{"\x1b\x1b[", EscTimeout, "A", []uv.Event{key('[', uv.ModAlt), key('a', uv.ModShift)}, []uv.Event{key(uv.KeyUp, uv.ModAlt)}},
		// A body waits SeqTimeout, from its first byte.
		{"\x1b[1", SeqTimeout - time.Millisecond, ";2A", []uv.Event{key(uv.KeyUp, uv.ModShift)}, nil},
		{"\x1b[1;", SeqTimeout, "2A", nil, nil},
		{"\x1b[<0;1", SeqTimeout, "2;3M", nil, nil},
		{"\x1bO5", SeqTimeout, "A", nil, nil},
		{"\x1b[1;", SeqTimeout, "\rq", []uv.Event{key(uv.KeyEnter, 0), text("q")}, nil},
		{"\x1b[1;", 2 * SeqTimeout, "2A", []uv.Event{text("2"), key('a', uv.ModShift)}, nil},
		{"\xc3", SeqTimeout, "\xa9", nil, nil},
		// Nothing of an unterminated string is typed: its rest is
		// discarded up to its terminator, through pauses, until the
		// input stops for PasteLost.
		{"\x1bP>|kit", SeqTimeout, "ty\x1b\\", nil, nil},
		{"\x1b]2;ab", SeqTimeout, "c", nil, nil},
		{"\x1b]2;ab", SeqTimeout, "c\ad", []uv.Event{text("d")}, nil},
		{"\x1b]2;ab\x1b", SeqTimeout, "\\x", []uv.Event{text("x")}, nil},
		{"\x1b]2;ab\x1b", SeqTimeout, "[A", []uv.Event{key(uv.KeyUp, 0)}, nil},
		{"\x1b]2;ab", 2 * SeqTimeout, "c", nil, nil},
		{"\x1b]2;ab", PasteLost - time.Millisecond, "c\x1b\\d", []uv.Event{text("d")}, nil},
		{"\x1b]2;ab", PasteLost, "c", []uv.Event{text("c")}, nil},
	} {
		for _, mouse := range []bool{false, true} {
			want := c.want
			if mouse && c.mouse != nil {
				want = c.mouse
			}
			got := run(&Parser{Mouse: mouse}, piece{0, c.a}, piece{c.gap, c.b})
			if show(got) != show(fix(want)) {
				t.Errorf("mouse %v, %q | %v | %q: got %s, want %s", mouse, c.a, c.gap, c.b, show(got), show(fix(want)))
			}
		}
	}
}

// A held Escape repeating every 33 ms is an Escape each time.
func TestEscapeRepeat(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testEscapeRepeat(t, mouse) })
	}
}

func testEscapeRepeat(t *testing.T, mouse bool) {
	pieces := []piece{{0, "\x1b"}}
	for range 9 {
		pieces = append(pieces, piece{33 * time.Millisecond, "\x1b"})
	}
	got := run(&Parser{Mouse: mouse}, pieces...)
	if len(got) != 10 {
		t.Fatalf("%d events: %s", len(got), show(got))
	}
	for _, e := range got {
		if show([]uv.Event{e}) != show([]uv.Event{key(uv.KeyEscape, 0)}) {
			t.Errorf("event %s", show([]uv.Event{e}))
		}
	}
}

// Long runs and long strings arriving a byte at a time take linear time.
func TestLinearScan(t *testing.T) {
	for _, c := range []struct {
		s    string
		want int
	}{
		{strings.Repeat("\x1b", 256<<10), 256 << 10},
		{"\x1b]2;" + strings.Repeat("x", MaxSeq-10) + "\a", 1},
		{"\x1b[" + strings.Repeat("1;", MaxSeq/2-4) + "A", 1},
		{strings.Repeat("\x1b\x1b[1;", 1000) + "A", 1000},
	} {
		var p Parser
		n := 0
		for i := range len(c.s) {
			n += len(p.Feed([]byte{c.s[i]}, t0))
		}
		n += len(p.Close())
		if n != c.want {
			t.Errorf("%q…: %d events", c.s[:4], n)
		}
		if p.work > 2*len(c.s) {
			t.Errorf("%q…: looked at %d bytes for %d", c.s[:4], p.work, len(c.s))
		}
	}
}

// The time each piece was read decides, however late Feed is called:
// a piece read past a deadline finds it settled; one read before it is
// joined.
func TestFeedStamps(t *testing.T) {
	for _, c := range []struct {
		a, b string
		at   time.Duration
		want []uv.Event
	}{
		{"\x1b", "j", 100 * time.Millisecond, []uv.Event{key(uv.KeyEscape, 0), text("j")}},
		{"\x1b[", "A", 300 * time.Millisecond, []uv.Event{key('[', uv.ModAlt), key('a', uv.ModShift)}},
		{"\x1b[", "A", 10 * time.Millisecond, []uv.Event{key(uv.KeyUp, 0)}},
		{"\x1b", "j", 10 * time.Millisecond, []uv.Event{key('j', uv.ModAlt)}},
	} {
		var p Parser
		got := append(p.Feed([]byte(c.a), t0), p.Feed([]byte(c.b), t0.Add(c.at))...)
		if show(got) != show(fix(c.want)) {
			t.Errorf("%q, %q at %v: got %s, want %s", c.a, c.b, c.at, show(got), show(fix(c.want)))
		}
	}
}

// A string streaming steadily, a byte every 150 ms, isn't cut off.
func TestStringStreams(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testStringStreams(t, mouse) })
	}
}

func testStringStreams(t *testing.T, mouse bool) {
	s := "\x1b]11;rgb:0000/0000/0000\x1b\\"
	pieces := []piece{{0, s[:3]}} // the introducer and a byte, at once
	for i := 3; i < len(s); i++ {
		pieces = append(pieces, piece{150 * time.Millisecond, s[i : i+1]})
	}
	if got := run(&Parser{Mouse: mouse}, pieces...); show(got) != show([]uv.Event{decoded(s)}) {
		t.Errorf("got %s", show(got))
	}
}

// fix gives a shifted letter its text and shifted code, as decoded.
func fix(evs []uv.Event) []uv.Event {
	out := make([]uv.Event, len(evs))
	for i, e := range evs {
		k, ok := e.(uv.KeyPressEvent)
		if ok && k.Mod == uv.ModShift && k.Code >= 'a' && k.Code <= 'z' {
			k.ShiftedCode, k.Text = k.Code-'a'+'A', string(k.Code-'a'+'A')
		}
		if ok {
			out[i] = k
		} else {
			out[i] = e
		}
	}
	return out
}

// The deadline runs from the first byte of its phase: EscTimeout from the
// first ESC, SeqTimeout from a body's first byte. More bytes of the same
// phase don't extend it.
func TestDeadlines(t *testing.T) {
	var p Parser
	p.Feed([]byte("\x1b"), t0)
	p.Feed([]byte("["), t0.Add(5*time.Millisecond))
	if d := p.Deadline(); !d.Equal(t0.Add(EscTimeout)) {
		t.Fatalf("deadline %v", d.Sub(t0))
	}
	p.Feed([]byte("1"), t0.Add(10*time.Millisecond))
	if d := p.Deadline(); !d.Equal(t0.Add(10*time.Millisecond + SeqTimeout)) {
		t.Fatalf("deadline %v", d.Sub(t0))
	}
	p.Feed([]byte(";"), t0.Add(100*time.Millisecond))
	if d := p.Deadline(); !d.Equal(t0.Add(10*time.Millisecond + SeqTimeout)) {
		t.Fatalf("deadline moved to %v", d.Sub(t0))
	}
	if evs := p.Expire(t0.Add(SeqTimeout)); evs != nil {
		t.Errorf("expired early: %s", show(evs))
	}
	if evs := p.Expire(t0.Add(10*time.Millisecond + SeqTimeout)); len(evs) != 0 || !p.Deadline().IsZero() {
		t.Errorf("expiry gave %s, deadline %v", show(evs), p.Deadline())
	}
	// A completed sequence clears the deadline; a new waiting one starts
	// its own.
	p.Feed([]byte("\x1b[A\x1b"), t0.Add(time.Second))
	if d := p.Deadline(); !d.Equal(t0.Add(time.Second + EscTimeout)) {
		t.Errorf("deadline %v", d.Sub(t0))
	}
}

func TestInvalidUTF8Dropped(t *testing.T) {
	var logs []string
	p := &Parser{Logf: func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }}
	// A lone continuation byte, a C1 byte, a cut-short character, an
	// overlong form, a surrogate, F5: none reaches the decoder, which
	// would read 0x9f as the start of an APC string and swallow the rest.
	got := run(p, piece{0, "a\x82b\x9fc\xe2\x82d\xc0\xafe\xed\xa0\x80f\xf5g"})
	want := []uv.Event{text("a"), text("b"), text("c"), text("d"), text("e"), text("f"), text("g")}
	if show(got) != show(want) {
		t.Errorf("got %s", show(got))
	}
	if len(logs) != 1 {
		t.Errorf("logs (rate-limited to one) %q", logs)
	}
	p.Feed([]byte("\xff"), t0.Add(time.Second))
	if len(logs) != 2 || !strings.Contains(logs[1], "(and 8 more since the last)") {
		t.Errorf("logs %q", logs)
	}
	// U+FFFD itself is a character.
	if got := run(&Parser{}, piece{0, "�"}); show(got) != show([]uv.Event{text("�")}) {
		t.Errorf("U+FFFD: %s", show(got))
	}
}

func TestStrings(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testStrings(t, mouse) })
	}
}

func testStrings(t *testing.T, mouse bool) {
	for _, c := range []struct {
		s    string
		want []uv.Event
	}{
		// CAN or SUB aborts a string; so does an ESC not starting ST.
		{"\x1b]11;rgb\x18x", []uv.Event{text("x")}},
		{"\x1bP>|k\x1ax", []uv.Event{text("x")}},
		{"\x1b]11;rgb\x1b[A", []uv.Event{key(uv.KeyUp, 0)}},
		// An introducer cut off at once is the key with alt.
		{"\x1b]\x1b[A", []uv.Event{key(']', uv.ModAlt), key(uv.KeyUp, 0)}},
		{"\x1b[\x01", []uv.Event{key('[', uv.ModAlt), key('a', uv.ModCtrl)}},
		// A CSI cut off later is dropped, and the byte that cut it is input.
		{"\x1b[1;\x01", []uv.Event{key('a', uv.ModCtrl)}},
		// The decoder stops at 0x9C inside ✓ (E2 9C 93); only its first
		// event counts, so nothing of the rest is typed.
		{"\x1b]0;\u2713\ax", []uv.Event{decoded("\x1b]0;\u2713\a"), text("x")}},
		{"\x1b_\u2713\x1b\\x", []uv.Event{decoded("\x1b_\u2713\x1b\\"), text("x")}},
		// urxvt's shifted keys end at $, and don't swallow the next key.
		{"\x1b[2$x", []uv.Event{key(uv.KeyInsert, uv.ModShift), text("x")}},
		{"\x1b[3$\x1b[5^", []uv.Event{key(uv.KeyDelete, uv.ModShift), key(uv.KeyPgUp, uv.ModCtrl)}},
	} {
		if got := run(&Parser{Mouse: mouse}, piece{0, c.s}); show(got) != show(c.want) {
			t.Errorf("%q: got %s, want %s", c.s, show(got), show(c.want))
		}
	}
}

func decoded(s string) uv.Event {
	var dec uv.EventDecoder
	_, ev := dec.Decode([]byte(s))
	return ev
}

func TestMaxSeq(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testMaxSeq(t, mouse) })
	}
}

func testMaxSeq(t *testing.T, mouse bool) {
	long := "\x1b]2;" + strings.Repeat("x", 100) + "\x1b\\"
	for _, pieces := range [][]piece{
		{{0, long + "a"}},
		{{0, long[:30]}, {time.Millisecond, long[30:70]}, {time.Millisecond, long[70:] + "a"}},
		{{0, long[:len(long)-1]}, {time.Millisecond, long[len(long)-1:] + "a"}},
	} {
		p := &Parser{Mouse: mouse, MaxSeq: 16}
		if got := run(p, pieces...); show(got) != show([]uv.Event{text("a")}) {
			t.Errorf("got %s", show(got))
		}
		if len(p.buf) != 0 {
			t.Errorf("buffered %d", len(p.buf))
		}
	}
	// Discarding never holds more than MaxSeq, and a string's ends only
	// when the bytes stop for PasteLost.
	p := &Parser{Mouse: mouse, MaxSeq: 16}
	now := t0
	p.Feed([]byte("\x1b]2;"), now)
	for range 1000 {
		now = now.Add(time.Millisecond)
		p.Feed([]byte(strings.Repeat("y", 64)), now)
		if len(p.buf) > 16 {
			t.Fatalf("buffered %d", len(p.buf))
		}
	}
	if got := p.Feed([]byte("z"), now.Add(time.Second)); len(got) != 0 {
		t.Errorf("after a pause in a discarded string: %s", show(got))
	}
	now = now.Add(time.Second)
	p.Expire(now.Add(PasteLost))
	if got := p.Feed([]byte("z"), now.Add(PasteLost+time.Millisecond)); show(got) != show([]uv.Event{text("z")}) {
		t.Errorf("after discarding: %s", show(got))
	}
	// A long CSI is discarded to its final byte.
	if got := run(&Parser{Mouse: mouse, MaxSeq: 8}, piece{0, "\x1b[" + strings.Repeat("1;", 20)}, piece{0, "2Ab"}); show(got) != show([]uv.Event{text("b")}) {
		t.Errorf("long CSI: %s", show(got))
	}
}

func TestPaste(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testPaste(t, mouse) })
	}
}

func testPaste(t *testing.T, mouse bool) {
	// Markers split anywhere, keys around.
	s := "a\x1b[200~x\x1b[A\ry\x1b[201~b"
	want := show([]uv.Event{text("a"), uv.PasteEvent{Content: "x\x1b[A\ry"}, PasteEnd{}, text("b")})
	for i := 1; i < len(s); i++ {
		if got := show(run(&Parser{Mouse: mouse}, piece{0, s[:i]}, piece{allowed(s[:i], mouse), s[i:]})); got != want {
			t.Errorf("split at %d: %s", i, got)
		}
	}
	// An empty paste is just its end; a stray end marker gives nothing.
	if got := run(&Parser{Mouse: mouse}, piece{0, "\x1b[200~\x1b[201~\x1b[201~"}); show(got) != show([]uv.Event{PasteEnd{}}) {
		t.Errorf("empty paste: %s", show(got))
	}
	// A paste with a start marker in it keeps it as text.
	if got := run(&Parser{Mouse: mouse}, piece{0, "\x1b[200~\x1b[200~z\x1b[201~"}); show(got) != show([]uv.Event{uv.PasteEvent{Content: "\x1b[200~z"}, PasteEnd{}}) {
		t.Errorf("nested start: %s", show(got))
	}
}

// pasteText checks that evs are all paste pieces and returns their text.
func pasteText(t *testing.T, evs []uv.Event) (string, int) {
	t.Helper()
	var b strings.Builder
	n := 0
	for _, e := range evs {
		if _, ok := e.(PasteEnd); ok {
			continue
		}
		n++
		pe, ok := e.(uv.PasteEvent)
		if !ok {
			t.Fatalf("not a paste: %s in %s", show([]uv.Event{e}), show(evs))
		}
		b.WriteString(pe.Content)
	}
	return b.String(), n
}

// A paste that stalls is delivered in pieces, and nothing of it is ever
// typed: its newlines don't run.
func TestPasteStalls(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testPasteStalls(t, mouse) })
	}
}

func testPasteStalls(t *testing.T, mouse bool) {
	got := run(&Parser{Mouse: mouse},
		piece{0, "\x1b[200~echo hell"},
		piece{PasteIdle + 100*time.Millisecond, "o\rrm -rf scratch\r"},
		piece{2 * PasteIdle, "ls\r\x1b[201~"},
		piece{0, "x"})
	text, n := pasteText(t, got[:len(got)-1])
	if text != "echo hello\rrm -rf scratch\rls\r" || n != 3 {
		t.Errorf("pasted %q in %d pieces", text, n)
	}
	if show(got[len(got)-1:]) != show([]uv.Event{text1("x")}) {
		t.Errorf("after the paste: %s", show(got[len(got)-1:]))
	}
}

func text1(s string) uv.Event { return text(s) }

// With the end marker lost, typing is pasted text, in pieces, until a
// pause of PasteLost; then a key is a key.
func TestPasteLostMarker(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testPasteLostMarker(t, mouse) })
	}
}

func testPasteLostMarker(t *testing.T, mouse bool) {
	var logs []string
	p := &Parser{Mouse: mouse, Logf: func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }}
	pieces := []piece{{0, "\x1b[200~abc"}}
	for _, c := range "typing\r" {
		pieces = append(pieces, piece{300 * time.Millisecond, string(c)})
	}
	pieces = append(pieces, piece{PasteLost, "q"})
	got := run(p, pieces...)
	text, _ := pasteText(t, got[:len(got)-1])
	if text != "abctyping\r" {
		t.Errorf("pasted %q", text)
	}
	if show(got[len(got)-1:]) != show([]uv.Event{text1("q")}) {
		t.Errorf("after the pause: %s", show(got[len(got)-1:]))
	}
	if len(logs) != 1 || strings.Contains(logs[0], "abc") {
		t.Errorf("logs %q", logs)
	}
	// A late end marker is dropped.
	if got := p.Feed([]byte("\x1b[201~r"), t0.Add(time.Hour)); show(got) != show([]uv.Event{text1("r")}) {
		t.Errorf("late marker: %s", show(got))
	}
}

// An end marker split across a piece's delivery still ends the paste:
// its first part is held, not delivered.
func TestPasteEndSplitAcrossFlush(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testPasteEndSplitAcrossFlush(t, mouse) })
	}
}

func testPasteEndSplitAcrossFlush(t *testing.T, mouse bool) {
	got := run(&Parser{Mouse: mouse},
		piece{0, "\x1b[200~ab\x1b[20"},
		piece{PasteIdle * 2, "1~c"})
	if show(got) != show([]uv.Event{uv.PasteEvent{Content: "ab"}, PasteEnd{}, text1("c")}) {
		t.Errorf("got %s", show(got))
	}
	// At the end of the input the held part is pasted text.
	p := Parser{Mouse: mouse}
	p.Feed([]byte("\x1b[200~e\x1b[2"), t0)
	if got := p.Close(); show(got) != show([]uv.Event{uv.PasteEvent{Content: "e\x1b[2"}, PasteEnd{}}) {
		t.Errorf("close: %s", show(got))
	}
}

// A paste that keeps coming is delivered every PasteLimit, and goes on.
func TestPasteLimit(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testPasteLimit(t, mouse) })
	}
}

func testPasteLimit(t *testing.T, mouse bool) {
	p := Parser{Mouse: mouse}
	evs := p.Feed([]byte("\x1b[200~"), t0)
	now, fed := t0, 0
	for now.Before(t0.Add(PasteLimit + time.Second)) {
		now = now.Add(400 * time.Millisecond)
		evs = append(evs, p.Feed([]byte("x"), now)...)
		fed++
	}
	if len(evs) != 1 || !p.pasting {
		t.Fatalf("after %v: %s, pasting %v", now.Sub(t0), show(evs), p.pasting)
	}
	evs = append(evs, p.Feed([]byte("\x1b[201~"), now)...)
	text, n := pasteText(t, evs)
	if n != 2 || len(text) != fed {
		t.Errorf("%d pieces, %d bytes", n, len(text))
	}
}

func TestMaxPaste(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testMaxPaste(t, mouse) })
	}
}

func testMaxPaste(t *testing.T, mouse bool) {
	// Pieces never exceed MaxPaste, don't cut a character or CR LF, and
	// add up to the paste.
	body := strings.Repeat("ab€\r\n😀", 50)
	for _, max := range []int{5, 6, 7, 8, 9, 10, 64} {
		for _, chunk := range []int{1, 3, 1000} {
			p := &Parser{Mouse: mouse, MaxPaste: max}
			s := "\x1b[200~" + body + "\x1b[201~"
			var pieces []piece
			for i := 0; i < len(s); i += chunk {
				pieces = append(pieces, piece{0, s[i:min(i+chunk, len(s))]})
			}
			var got strings.Builder
			for _, e := range run(p, pieces...) {
				pe, ok := e.(uv.PasteEvent)
				if !ok {
					continue // PasteEnd
				}
				c := pe.Content
				if len(c) > max || len(c) == 0 {
					t.Fatalf("max %d chunk %d: piece of %d", max, chunk, len(c))
				}
				if !utf8Valid(c) || strings.HasSuffix(c, "\r") {
					t.Fatalf("max %d chunk %d: piece %q", max, chunk, c)
				}
				got.WriteString(c)
			}
			if got.String() != body {
				t.Errorf("max %d chunk %d: pieces don't add up", max, chunk)
			}
		}
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "\x00") == s }

// Any input chunked any way, with no deadline passing, gives the events
// it gives whole (for sequences within MaxSeq).
func TestRandomChunking(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var atoms []string
	for _, c := range corpus {
		atoms = append(atoms, c.s)
	}
	atoms = append(atoms, "\x1b", "\x1b[", "\x9f", "\xe2\x82", "\x18", "\r", "\x1b\x1b", "\x1b[201~", "\x1b[200~")
	for range 3000 {
		var b strings.Builder
		for range r.IntN(12) {
			b.WriteString(atoms[r.IntN(len(atoms))])
		}
		s := b.String()
		checkChunking(t, s, r)
	}
}

func checkChunking(t *testing.T, s string, r *rand.Rand) {
	t.Helper()
	var pieces []piece
	for i := 0; i < len(s); {
		n := 1 + r.IntN(len(s)-i)
		pieces = append(pieces, piece{0, s[i : i+n]})
		i += n
	}
	for _, mouse := range []bool{false, true} {
		want := show(run(&Parser{Mouse: mouse}, piece{0, s}))
		if got := show(run(&Parser{Mouse: mouse}, pieces...)); got != want {
			t.Errorf("mouse %v, %q in %d pieces:\n got %s\nwant %s", mouse, s, len(pieces), got, want)
		}
	}
}

func FuzzChunking(f *testing.F) {
	for _, c := range corpus {
		f.Add([]byte(c.s), uint64(1))
	}
	f.Add([]byte("\x1b[200~\x1b\x1b[201\x1b[201~\x9f\x1b]"), uint64(7))
	f.Fuzz(func(t *testing.T, b []byte, seed uint64) {
		if len(b) > 512 {
			return
		}
		checkChunking(t, string(b), rand.New(rand.NewPCG(seed, seed)))
	})
}

// An ESC that ends a dropped string's tail is ordinary input, waiting
// with its own deadline: Escape, not alt+ the next key.
func TestTailEndingESC(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testTailEndingESC(t, mouse) })
	}
}

func testTailEndingESC(t *testing.T, mouse bool) {
	p := Parser{Mouse: mouse}
	evs := p.Feed([]byte("\x1b]2;ab"), t0)
	evs = append(evs, p.Feed([]byte("\x1b"), t0.Add(250*time.Millisecond))...)
	if d := p.Deadline(); !d.Equal(t0.Add(270 * time.Millisecond)) {
		t.Errorf("deadline %v with an ESC held", d.Sub(t0))
	}
	evs = append(evs, p.Feed([]byte("x"), t0.Add(400*time.Millisecond))...)
	if show(evs) != show([]uv.Event{key(uv.KeyEscape, 0), text("x")}) {
		t.Errorf("got %s", show(evs))
	}
	// A split ST's ESC alone, then its \: nothing typed.
	p = Parser{Mouse: mouse}
	evs = p.Feed([]byte("\x1b]2;ab"), t0)
	evs = append(evs, p.Feed([]byte("cd\x1b"), t0.Add(250*time.Millisecond))...)
	if p.Deadline().IsZero() {
		t.Error("an ESC held with no deadline")
	}
	evs = append(evs, p.Feed([]byte("\\y"), t0.Add(260*time.Millisecond))...)
	if show(evs) != show([]uv.Event{text("y")}) {
		t.Errorf("split ST: %s", show(evs))
	}
}

// A string's discarded rest is discarded while it keeps coming.
func TestStringTailRestarts(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testStringTailRestarts(t, mouse) })
	}
}

func testStringTailRestarts(t *testing.T, mouse bool) {
	got := run(&Parser{Mouse: mouse},
		piece{0, "\x1b]52;c;ab"},
		piece{250 * time.Millisecond, "cd"},
		piece{190 * time.Millisecond, "ef\ag"})
	if show(got) != show([]uv.Event{text("g")}) {
		t.Errorf("got %s", show(got))
	}
	// However long it is: past MaxSeq, still up to its terminator.
	got = run(&Parser{Mouse: mouse, MaxSeq: 16},
		piece{0, "\x1b]52;c;ab"},
		piece{250 * time.Millisecond, strings.Repeat("x", 20)},
		piece{time.Second, strings.Repeat("y", 20) + "\x1b\\z"})
	if show(got) != show([]uv.Event{text("z")}) {
		t.Errorf("past MaxSeq: %s", show(got))
	}
}

// A piece delivered at a pause ends on a character boundary, not after a
// CR that an LF may follow.
func TestPastePiecesSafe(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testPastePiecesSafe(t, mouse) })
	}
}

func testPastePiecesSafe(t *testing.T, mouse bool) {
	got := run(&Parser{Mouse: mouse},
		piece{0, "\x1b[200~caf\xc3"},
		piece{600 * time.Millisecond, "\xa9 a\r"},
		piece{600 * time.Millisecond, "\nb\x1b[201~"})
	want := []uv.Event{uv.PasteEvent{Content: "caf"}, uv.PasteEvent{Content: "é a"}, uv.PasteEvent{Content: "\r\nb"}, PasteEnd{}}
	if show(got) != show(want) {
		t.Errorf("got %s", show(got))
	}
}

// PasteEnd follows every paste: its end marker, a lost marker, the end
// of the input.
func TestPasteEndEvent(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testPasteEndEvent(t, mouse) })
	}
}

func testPasteEndEvent(t *testing.T, mouse bool) {
	for _, pieces := range [][]piece{
		{{0, "\x1b[200~ab\x1b[201~"}},
		{{0, "\x1b[200~ab"}, {PasteLost, "x"}},
		{{0, "\x1b[200~ab"}},
	} {
		got := run(&Parser{Mouse: mouse}, pieces...)
		if len(got) < 2 || show(got[:2]) != show([]uv.Event{uv.PasteEvent{Content: "ab"}, PasteEnd{}}) {
			t.Errorf("%v: got %s", pieces, show(got))
		}
	}
}

// When a lost marker ends a paste, bytes held as the start of the end
// marker are dropped, and so is the rest of it if it comes.
func TestLostMarkerHeldStart(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testLostMarkerHeldStart(t, mouse) })
	}
}

func testLostMarkerHeldStart(t *testing.T, mouse bool) {
	got := run(&Parser{Mouse: mouse},
		piece{0, "\x1b[200~ab\x1b[20"},
		piece{PasteLost + 100*time.Millisecond, "1~x"})
	if show(got) != show([]uv.Event{uv.PasteEvent{Content: "ab"}, PasteEnd{}, text("x")}) {
		t.Errorf("got %s", show(got))
	}
}

// The rest of the held end marker is dropped however late it comes, and
// the first byte that doesn't match it cancels it.
func TestLostMarkerRestTimeFree(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		t.Run(fmt.Sprintf("mouse=%v", mouse), func(t *testing.T) { testLostMarkerRestTimeFree(t, mouse) })
	}
}

func testLostMarkerRestTimeFree(t *testing.T, mouse bool) {
	for _, c := range []struct {
		gap  time.Duration
		rest string
		want []uv.Event
	}{
		{PasteLost + 210*time.Millisecond, "1~x", []uv.Event{text("x")}},
		{PasteLost + time.Minute, "1~x", []uv.Event{text("x")}},
		{PasteLost + time.Minute, "x1~", []uv.Event{text("x"), text("1"), text("~")}},
		{PasteLost + time.Minute, "1x", []uv.Event{text("x")}},
	} {
		got := run(&Parser{Mouse: mouse}, piece{0, "\x1b[200~ab\x1b[20"}, piece{c.gap, c.rest})
		want := append([]uv.Event{uv.PasteEvent{Content: "ab"}, PasteEnd{}}, c.want...)
		if show(got) != show(want) {
			t.Errorf("%v %q: got %s", c.gap, c.rest, show(got))
		}
	}
}

// Feeding no bytes changes nothing.
func TestFeedNothing(t *testing.T) {
	var p Parser
	p.Feed([]byte("\x1b[200~ab"), t0)
	d := p.Deadline()
	if evs := p.Feed(nil, t0.Add(400*time.Millisecond)); evs != nil || !p.Deadline().Equal(d) {
		t.Errorf("events %s, deadline %v (was %v)", show(evs), p.Deadline().Sub(t0), d.Sub(t0))
	}
}

// A stamp a little older than an expiry already run doesn't reorder or
// repeat anything.
func TestStampStepBack(t *testing.T) {
	var p Parser
	evs := p.Feed([]byte("\x1b"), t0)
	evs = append(evs, p.Expire(t0.Add(EscTimeout))...)
	evs = append(evs, p.Feed([]byte("x"), t0.Add(EscTimeout-time.Millisecond))...)
	if show(evs) != show([]uv.Event{key(uv.KeyEscape, 0), text("x")}) {
		t.Errorf("got %s", show(evs))
	}
	p = Parser{}
	evs = p.Feed([]byte("\x1b[200~ab"), t0)
	evs = append(evs, p.Expire(t0.Add(PasteIdle))...)
	evs = append(evs, p.Feed([]byte("c"), t0.Add(PasteIdle-time.Millisecond))...)
	if d := p.Deadline(); !d.Equal(t0.Add(2 * PasteIdle)) {
		t.Errorf("deadline %v", d.Sub(t0))
	}
	evs = append(evs, p.Feed([]byte("\x1b[201~"), t0.Add(PasteIdle))...)
	if show(evs) != show([]uv.Event{uv.PasteEvent{Content: "ab"}, uv.PasteEvent{Content: "c"}, PasteEnd{}}) {
		t.Errorf("paste: %s", show(evs))
	}
}

// With Mouse set, a mouse report split right after its ESC or ESC [ by
// more than EscTimeout isn't typed: ESC [ waits SeqTimeout, and after a
// lone ESC taken as the Escape key the rest of a report is dropped.
func TestMouseSplitAfterIntroducer(t *testing.T) {
	esc := key(uv.KeyEscape, 0)
	click := uv.MouseClickEvent{X: 2, Y: 3, Button: uv.MouseLeft}
	for _, c := range []struct {
		mouse bool
		a     string
		gap   time.Duration
		b     string
		want  []uv.Event
	}{
		{true, "\x1b[", EscTimeout, "<0;3;4M", []uv.Event{click}},
		{true, "\x1b[", SeqTimeout - time.Millisecond, "<0;3;4Mx", []uv.Event{click, text("x")}},
		{true, "\x1b[", SeqTimeout, "x", []uv.Event{key('[', uv.ModAlt), text("x")}},
		{true, "\x1b\x1b[", EscTimeout, "A", []uv.Event{key(uv.KeyUp, uv.ModAlt)}},
		{false, "\x1b[", EscTimeout, "<0;3;4M", []uv.Event{key('[', uv.ModAlt), text("<"), text("0"), text(";"), text("3"), text(";"), text("4"), key('m', uv.ModShift)}},
		// After a lone ESC: the Escape key, then the report's rest dropped.
		{true, "\x1b", EscTimeout, "[<0;3;4Mx", []uv.Event{esc, text("x")}},
		{true, "\x1b", SeqTimeout, "[<0;3;4m", []uv.Event{esc}},
		{true, "\x1b", SeqTimeout + EscTimeout, "[<0;3;4M", []uv.Event{esc, text("["), text("<"), text("0"), text(";"), text("3"), text(";"), text("4"), key('m', uv.ModShift)}},
		// Anything else after it is typed, held bytes included.
		{true, "\x1b", EscTimeout, "[x", []uv.Event{esc, text("["), text("x")}},
		{true, "\x1b", EscTimeout, "x", []uv.Event{esc, text("x")}},
		{true, "\x1b", EscTimeout, "[<1;2x", []uv.Event{esc, text("["), text("<"), text("1"), text(";"), text("2"), text("x")}},
	} {
		got := run(&Parser{Mouse: c.mouse}, piece{0, c.a}, piece{c.gap, c.b})
		if show(got) != show(fix(c.want)) {
			t.Errorf("mouse %v %q | %v | %q: got %s, want %s", c.mouse, c.a, c.gap, c.b, show(got), show(fix(c.want)))
		}
	}
	// The held start of a report that never ends is typed at the deadline.
	got := run(&Parser{Mouse: true}, piece{0, "\x1b"}, piece{EscTimeout, "[<1"}, piece{SeqTimeout, "x"})
	if want := []uv.Event{esc, text("["), text("<"), text("1"), text("x")}; show(got) != show(want) {
		t.Errorf("held start: got %s", show(got))
	}
	// The report's rest split again is still dropped.
	got = run(&Parser{Mouse: true}, piece{0, "\x1b"}, piece{EscTimeout, "[<0;3"}, piece{10 * time.Millisecond, ";4M"})
	if show(got) != show([]uv.Event{esc}) {
		t.Errorf("split rest: got %s", show(got))
	}
}
