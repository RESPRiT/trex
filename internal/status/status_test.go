package status

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/render"
)

// row renders row y as text and as a style code per cell: '-' plain status,
// 'B' active window, 'I' window with a bell, 'M' message/indicator. A wide character's text is
// followed by "|" for its spacer cell, whose style code is still written.
func row(t *testing.T, f *render.Frame, y int, ms ...Model) (text, styles string) {
	t.Helper()
	rs := (&Model{}).styles() // the styles of ms[0], if given
	if len(ms) > 0 {
		rs = ms[0].styles()
	}
	var tb, sb strings.Builder
	for x := 0; x < f.W; x++ {
		c := f.At(x, y)
		switch c.Width {
		case 1:
			tb.WriteString(c.Text)
		case 2:
			if x+1 >= f.W || f.At(x+1, y).Width != 0 {
				t.Fatalf("wide cell %d has no spacer", x)
			}
			tb.WriteString(c.Text)
		case 0:
			if x == 0 || f.At(x-1, y).Width != 2 {
				t.Fatalf("spacer cell %d follows no wide cell", x)
			}
			tb.WriteString("|")
		default:
			t.Fatalf("cell %d has width %d", x, c.Width)
		}
		switch c.Style {
		case rs.status:
			sb.WriteByte('-')
		case rs.active:
			sb.WriteByte('B')
		case rs.bell:
			sb.WriteByte('I')
		case styleRight:
			sb.WriteByte('M')
		default:
			t.Fatalf("cell %d has unexpected style %+v", x, c.Style)
		}
	}
	return tb.String(), sb.String()
}

func TestDraw(t *testing.T) {
	tests := []struct {
		name   string
		w      int
		m      Model
		text   string
		styles string
	}{
		{
			name:   "empty",
			w:      12,
			m:      Model{Session: "s"},
			text:   "[s]         ",
			styles: "------------",
		},
		{
			name:   "windows",
			w:      30,
			m:      Model{Session: "work", Windows: []Window{{Label: "vim"}, {Label: "sh", Active: true}, {Label: "logs"}}},
			text:   "[work] 0:vim  1:sh* 2:logs    ",
			styles: "--------------BBBBBB----------",
		},
		{
			name:   "a bell",
			w:      30,
			m:      Model{Session: "work", Windows: []Window{{Label: "vim"}, {Label: "b", Bell: true}, {Label: "sh", Active: true}}},
			text:   "[work] 0:vim  1:b! 2:sh*      ",
			styles: "--------------IIII-BBBBBB-----",
		},
		{
			name:   "the active window never shows a bell",
			w:      20,
			m:      Model{Session: "s", Windows: []Window{{Label: "a", Active: true, Bell: true}, {Label: "b", Bell: true}}},
			text:   "[s] 0:a* 1:b!       ",
			styles: "----BBBBBIIII-------",
		},
		{
			name:   "the last window, in the status style",
			w:      30,
			m:      Model{Session: "work", Windows: []Window{{Label: "vim", Last: true}, {Label: "sh", Active: true}, {Label: "logs"}}},
			text:   "[work] 0:vim- 1:sh* 2:logs    ",
			styles: "--------------BBBBBB----------",
		},
		{
			name:   "the last window with a bell: ! then -, in the bell style",
			w:      30,
			m:      Model{Session: "work", Windows: []Window{{Label: "vim"}, {Label: "b", Bell: true, Last: true}, {Label: "sh", Active: true}}},
			text:   "[work] 0:vim  1:b!- 2:sh*     ",
			styles: "--------------IIIII-BBBBBB----",
		},
		{
			name:   "the last window's flag cut at the edge",
			w:      14,
			m:      Model{Session: "s", Windows: []Window{{Label: "a"}, {Label: "bb", Bell: true, Last: true}, {Label: "c"}}},
			text:   "[s] 0:a  1:bb>",
			styles: "---------IIII-",
		},
		{
			name:   "the last window numbered from 1",
			w:      30,
			m:      Model{Session: "work", Base: 1, Windows: []Window{{Label: "vim", Last: true}, {Label: "sh", Active: true}}},
			text:   "[work] 1:vim- 2:sh*           ",
			styles: "--------------BBBBBB----------",
		},
		{
			name:   "a bell cut at the edge",
			w:      16,
			m:      Model{Session: "s", Windows: []Window{{Label: "a"}, {Label: "bb", Bell: true}}},
			text:   "[s] 0:a  1:bb!  ",
			styles: "---------IIIII--",
		},
		{
			name:   "a bell flag cut at the edge",
			w:      13,
			m:      Model{Session: "s", Windows: []Window{{Label: "a"}, {Label: "bb", Bell: true}, {Label: "c"}}},
			text:   "[s] 0:a  1:b>",
			styles: "---------III-",
		},
		{
			name:   "a bell flag cut by indicators",
			w:      16,
			m:      Model{Session: "s", Windows: []Window{{Label: "a"}, {Label: "bb", Bell: true}}, Indicators: []string{"x"}},
			text:   "[s] 0:a  1:b> x ",
			styles: "---------III-MMM",
		},
		{
			name:   "zoomed windows: Z after the other flags, or alone",
			w:      33,
			m:      Model{Session: "s", Windows: []Window{{Label: "aa", Active: true, Zoomed: true}, {Label: "bb", Zoomed: true}, {Label: "cc", Bell: true, Last: true, Zoomed: true}}},
			text:   "[s] 0:aa*Z 1:bbZ 2:cc!-Z         ",
			styles: "----BBBBBBB------IIIIIII---------",
		},
		{
			name:   "indicator",
			w:      30,
			m:      Model{Session: "work", Windows: []Window{{Label: "sh", Active: true}}, Indicators: []string{"ctrl+b"}},
			text:   "[work] 0:sh*           ctrl+b ",
			styles: "-------BBBBBB---------MMMMMMMM",
		},
		{
			name:   "one column for the list shows the active window's index",
			w:      16,
			m:      Model{Session: "work", Windows: []Window{{Label: "alpha"}, {Label: "beta", Active: true}}, Indicators: []string{"ctrl+b"}},
			text:   "[work] 1 ctrl+b ",
			styles: "-------BMMMMMMMM",
		},
		{
			name:   "indicators win over the window list",
			w:      24,
			m:      Model{Session: "work", Windows: []Window{{Label: "alpha"}, {Label: "beta", Active: true}}, Indicators: []string{"hello"}},
			text:   "[work] <  1:beta* hello ",
			styles: "----------BBBBBBBMMMMMMM",
		},
		{
			name:   "indicators in order",
			w:      24,
			m:      Model{Session: "s", Indicators: []string{"ctrl+b", "copy"}},
			text:   "[s]         ctrl+b copy ",
			styles: "-----------MMMMMMMMMMMMM",
		},
		{
			name:   "wide labels take their width",
			w:      20,
			m:      Model{Session: "é", Windows: []Window{{Label: "日本", Active: true}}, Indicators: []string{"ok…"}},
			text:   "[é] 0:日|本|*     ok… ",
			styles: "----BBBBBBBB---MMMMM",
		},
		{
			name:   "an active entry too wide for the marks keeps its index",
			w:      9,
			m:      Model{Session: "s", Windows: []Window{{Label: "日本"}, {Label: "sh", Active: true}}},
			text:   "[s] <1:s>",
			styles: "-----BBB-",
		},
		{
			name:   "two columns: '<' and the active window's index",
			w:      9,
			m:      Model{Session: "s", Windows: []Window{{Label: "日本"}, {Label: "sh", Active: true}}, Indicators: []string{"x"}},
			text:   "[s] <1 x ",
			styles: "-----BMMM",
		},
		{
			name:   "nothing follows a cut session",
			w:      4,
			m:      Model{Session: "日本語", Windows: []Window{{Label: "a"}}},
			text:   "[日| ",
			styles: "----",
		},
		{
			name:   "indicators start where the window list ends",
			w:      14,
			m:      Model{Session: "s", Windows: []Window{{Label: "sh", Active: true}}, Indicators: []string{"ab"}},
			text:   "[s] 0:sh*  ab ",
			styles: "----BBBBBBMMMM",
		},
		{
			name:   "indicators cut the window list",
			w:      12,
			m:      Model{Session: "s", Windows: []Window{{Label: "sh", Active: true}}, Indicators: []string{"ab"}},
			text:   "[s] 0:s> ab ",
			styles: "----BBB-MMMM",
		},
		{
			name:   "reconnecting shows with two windows at 20 columns",
			w:      20,
			m:      Model{Session: "work", Windows: []Window{{Label: "vim", Active: true}, {Label: "sh"}}, Indicators: []string{"reconnecting…"}},
			text:   "[work] econnecting… ",
			styles: "-------MMMMMMMMMMMMM",
		},
		{
			name:   "the prefix shows while down at 20 columns",
			w:      20,
			m:      Model{Session: "work", Windows: []Window{{Label: "vim", Active: true}, {Label: "sh"}}, Indicators: []string{"reconnecting…", "ctrl+b"}},
			text:   "[work] ting… ctrl+b ",
			styles: "-------MMMMMMMMMMMMM",
		},
		{
			name:   "the session is never cut by indicators",
			w:      12,
			m:      Model{Session: "session", Windows: []Window{{Label: "sh"}}, Indicators: []string{"ab"}},
			text:   "[session] b ",
			styles: "----------MM",
		},
		{
			name:   "a session wider than the row is cut, without indicators",
			w:      6,
			m:      Model{Session: "session", Indicators: []string{"ab"}},
			text:   "[sessi",
			styles: "------",
		},
		{
			name:   "indicators wider than the row",
			w:      5,
			m:      Model{Session: "s", Indicators: []string{"reconnecting…"}},
			text:   "[s]  ",
			styles: "----M",
		},
		{
			name:   "an indicator cut at a wide character",
			w:      6,
			m:      Model{Indicators: []string{"日x"}},
			text:   "[]  x ",
			styles: "---MMM",
		},
		{
			name:   "an indicator cut to one cell",
			w:      4,
			m:      Model{Indicators: []string{"\x01日"}},
			text:   "[]  ",
			styles: "---M",
		},
		{
			name:   "an indicator cut at a control character",
			w:      6,
			m:      Model{Indicators: []string{"\x01x"}},
			text:   "[]  x ",
			styles: "---MMM",
		},
		{
			name:   "an empty indicator draws nothing",
			w:      12,
			m:      Model{Session: "s", Indicators: []string{""}},
			text:   "[s]         ",
			styles: "------------",
		},
		{
			name:   "a visible cluster that measures zero wide",
			w:      8,
			m:      Model{Session: "\u06001"},
			text:   "[\u06001]     ",
			styles: "--------",
		},
		{
			name:   "CR LF in a label",
			w:      14,
			m:      Model{Session: "s", Windows: []Window{{Label: "a\r\nb"}}},
			text:   "[s] 0:a^M^Jb  ",
			styles: "--------------",
		},
		{
			name:   "invalid UTF-8 in a label",
			w:      14,
			m:      Model{Session: "s\xff", Windows: []Window{{Label: "a\xffb\x01"}}},
			text:   "[s\ufffd] 0:a\ufffdb^A  ",
			styles: "--------------",
		},
		{
			name:   "emoji and combining marks",
			w:      16,
			m:      Model{Session: "e\u0301", Windows: []Window{{Label: "🙂x"}}},
			text:   "[e\u0301] 0:🙂|x       ",
			styles: "----------------",
		},
		{
			name:   "control character in a label",
			w:      12,
			m:      Model{Session: "a\tb"},
			text:   "[a^Ib]      ",
			styles: "------------",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := render.NewFrame(tt.w, 3)
			Draw(f, 2, tt.m)
			text, styles := row(t, f, 2)
			if text != tt.text || styles != tt.styles {
				t.Errorf("got\n %q\n %q\nwant\n %q\n %q", text, styles, tt.text, tt.styles)
			}
			untouched(t, f, 2)
		})
	}
}

// untouched fails unless every row of f but y is still blank.
func untouched(t *testing.T, f *render.Frame, y int) {
	t.Helper()
	for j := 0; j < f.H; j++ {
		if j == y {
			continue
		}
		for x := 0; x < f.W; x++ {
			if c := f.At(x, j); c != (render.Cell{Text: " ", Width: 1}) {
				t.Fatalf("Draw touched (%d, %d): %+v", x, j, c)
			}
		}
	}
}

func TestDrawMessage(t *testing.T) {
	windows := []Window{{Label: "alpha"}, {Label: "beta", Active: true}}
	tests := []struct {
		name   string
		w      int
		m      Model
		text   string
		styles string
	}{
		{
			name:   "blank message",
			w:      12,
			m:      Model{Session: "s", Message: " "},
			text:   "            ",
			styles: "MMMMMMMMMMMM",
		},
		{
			name:   "short",
			w:      20,
			m:      Model{Session: "work", Windows: windows, Message: "hello"},
			text:   "hello               ",
			styles: "MMMMMMMMMMMMMMMMMMMM",
		},
		{
			name:   "exactly as wide as the row",
			w:      20,
			m:      Model{Session: "work", Windows: windows, Message: "abcdefghijklmnopqrst"},
			text:   "abcdefghijklmnopqrst",
			styles: "MMMMMMMMMMMMMMMMMMMM",
		},
		{
			name:   "longer than the row",
			w:      20,
			m:      Model{Session: "work", Windows: windows, Message: "clipboard text too large: 1.5 MiB (limit 768 KiB)"},
			text:   "clipboard text too l",
			styles: "MMMMMMMMMMMMMMMMMMMM",
		},
		{
			name:   "wide character fits at the edge",
			w:      10,
			m:      Model{Message: "abcdefgh日x"},
			text:   "abcdefgh日|",
			styles: "MMMMMMMMMM",
		},
		{
			name:   "wide character doesn't fit at the edge",
			w:      10,
			m:      Model{Message: "abcdefghi日"},
			text:   "abcdefghi ",
			styles: "MMMMMMMMMM",
		},
		{
			name:   "wide characters stay aligned",
			w:      12,
			m:      Model{Message: "no 日本 🙂!"},
			text:   "no 日|本| 🙂|! ",
			styles: "MMMMMMMMMMMM",
		},
		{
			name:   "one column",
			w:      1,
			m:      Model{Session: "s", Message: "error"},
			text:   "e",
			styles: "M",
		},
		{
			name:   "one column, wide character",
			w:      1,
			m:      Model{Session: "s", Message: "日"},
			text:   " ",
			styles: "M",
		},
		{
			name:   "CR LF and invalid UTF-8 in a message",
			w:      10,
			m:      Model{Message: "a\r\nb\xffc"},
			text:   "a^M^Jb\ufffdc  ",
			styles: "MMMMMMMMMM",
		},
		{
			name:   "message wins over indicators",
			w:      30,
			m:      Model{Session: "work", Windows: []Window{{Label: "sh", Active: true}}, Message: "unknown command: q", Indicators: []string{"ctrl+b", "copy"}},
			text:   "unknown command: q            ",
			styles: "MMMMMMMMMMMMMMMMMMMMMMMMMMMMMM",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := render.NewFrame(tt.w, 3)
			Draw(f, 1, tt.m)
			text, styles := row(t, f, 1)
			if text != tt.text || styles != tt.styles {
				t.Errorf("got\n %q\n %q\nwant\n %q\n %q", text, styles, tt.text, tt.styles)
			}
			untouched(t, f, 1)
		})
	}
}

// TestDrawOutside checks that Draw writes nothing for a zero-width frame
// or a row outside the frame.
func TestDrawOutside(t *testing.T) {
	m := Model{Session: "s", Windows: []Window{{Label: "sh"}}, Message: "error", Indicators: []string{"ctrl+b"}}
	f := render.NewFrame(0, 2)
	Draw(f, 1, m) // must not panic
	if len(f.Cells) != 0 {
		t.Fatalf("zero-width frame has %d cells", len(f.Cells))
	}
	f = render.NewFrame(5, 2)
	for _, y := range []int{-1, 2} {
		Draw(f, y, m)
		untouched(t, f, -1)
	}
}

// Drawing costs what the row shows, not what the model holds: a long
// message, a long label, and a label with a long run of zero-width
// characters joining one cell.
func TestDrawLongCost(t *testing.T) {
	long := "ab" + strings.Repeat("é", 1<<20)
	zw := "a" + strings.Repeat("\u200b", 100000)
	for _, tc := range []struct {
		name string
		m    Model
		text string
	}{
		{"message", Model{Message: long}, "abéééééééé"},
		{"label", Model{Session: "s", Windows: []Window{{Label: long}}}, "[s] 0:abé>"},
		{"zero-width run in a label", Model{Session: "s", Windows: []Window{{Label: zw}, {Label: "b"}}}, "[s] 0:a\u200b"},
		{"zero-width run in a message", Model{Message: zw + "b"}, "a"},
		{"long session with indicators", Model{Session: long, Indicators: []string{"x"}}, "[abééééééé"},
		{"long label before the active window", Model{Session: "s", Windows: []Window{{Label: long}, {Label: "b", Active: true}}}, "[s] < 1:b*"},
	} {
		f := render.NewFrame(10, 1)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		Draw(f, 0, tc.m)
		runtime.ReadMemStats(&after)
		if n := after.TotalAlloc - before.TotalAlloc; n > 64<<10 {
			t.Errorf("%s: Draw allocated %d bytes for a 10-column row", tc.name, n)
		}
		if text, _ := row(t, f, 0); !strings.HasPrefix(text, tc.text) {
			t.Errorf("%s: row %q", tc.name, text)
		}
	}
}

// Draw returns the columns of each window's entry it drew: none with a
// message, and only the part drawn of an entry the row cuts.
func TestSpans(t *testing.T) {
	two := []Window{{Label: "ab", Active: true}, {Label: "wide界"}}
	for _, tc := range []struct {
		name string
		w    int
		m    Model
		want []Span
	}{
		// A window without flags has a space in their place: its own, in its
		// span, as it is in tmux's format.
		{"two", 40, Model{Session: "s", Windows: two}, []Span{{4, 9}, {10, 19}}},
		{"cut", 14, Model{Session: "s", Windows: two}, []Span{{4, 9}, {10, 13}}},
		{"cut before the second", 10, Model{Session: "s", Windows: two}, []Span{{4, 9}}},
		{"indicators", 23, Model{Session: "s", Windows: two, Indicators: []string{"x"}}, []Span{{4, 9}, {10, 19}}},
		{"indicators cut", 15, Model{Session: "s", Windows: two, Indicators: []string{"x"}}, []Span{{4, 9}, {10, 11}}},
		// A bell's flag is the window's too; the space after it isn't.
		{"bell", 40, Model{Session: "s", Windows: []Window{{Label: "ab", Active: true}, {Label: "cd", Bell: true}, {Label: "ef"}}},
			[]Span{{4, 9}, {10, 15}, {16, 21}}},
		{"bell cut after its flag", 15, Model{Session: "s", Windows: []Window{{Label: "ab", Active: true}, {Label: "cd", Bell: true}}},
			[]Span{{4, 9}, {10, 15}}},
		// So is the last window's, after a bell's as in tmux.
		{"last", 40, Model{Session: "s", Windows: []Window{{Label: "ab", Active: true}, {Label: "cd", Last: true}, {Label: "ef"}}},
			[]Span{{4, 9}, {10, 15}, {16, 21}}},
		{"last with a bell", 40, Model{Session: "s", Windows: []Window{{Label: "ab", Active: true}, {Label: "cd", Bell: true, Last: true}, {Label: "ef"}}},
			[]Span{{4, 9}, {10, 16}, {17, 22}}},
		{"last before the active", 40, Model{Session: "s", Windows: []Window{{Label: "cd", Last: true}, {Label: "ab", Active: true}}},
			[]Span{{4, 9}, {10, 15}}},
		{"active, marked last too", 40, Model{Session: "s", Windows: []Window{{Label: "ab", Active: true, Last: true, Bell: true}, {Label: "cd"}}},
			[]Span{{4, 9}, {10, 15}}},
		{"last cut in its flags", 15, Model{Session: "s", Windows: []Window{{Label: "ab", Active: true}, {Label: "cd", Bell: true, Last: true}}},
			[]Span{{4, 9}, {10, 14}}},
		{"last, numbered from 1", 40, Model{Session: "s", Base: 1, Windows: []Window{{Label: "ab", Active: true}, {Label: "cd", Bell: true, Last: true}, {Label: "ef"}}},
			[]Span{{4, 9}, {10, 16}, {17, 22}}},
		{"last, numbered from 9: 10 is wider", 40, Model{Session: "s", Base: 9, Windows: []Window{{Label: "ab", Active: true}, {Label: "cd", Last: true}}},
			[]Span{{4, 9}, {10, 16}}},
		{"last's flags just fit", 16, Model{Session: "s", Windows: []Window{{Label: "ab", Active: true}, {Label: "cd", Bell: true, Last: true}}},
			[]Span{{4, 9}, {10, 16}}},
		// Z follows the other flags, in the span.
		{"zoomed", 40, Model{Session: "s", Windows: []Window{{Label: "ab", Active: true, Zoomed: true}, {Label: "cd", Zoomed: true}, {Label: "ef", Last: true, Zoomed: true}}},
			[]Span{{4, 10}, {11, 16}, {17, 23}}},
		{"message", 40, Model{Session: "s", Windows: two, Message: "hi"}, nil},
		{"no windows", 40, Model{Session: "s"}, nil},
		{"session fills the row", 4, Model{Session: "s", Windows: two}, nil},
	} {
		f := render.NewFrame(tc.w, 1)
		if got := Draw(f, 0, tc.m).Windows; fmt.Sprint(got) != fmt.Sprint(tc.want) {
			text, _ := row(t, f, 0)
			t.Errorf("%s: spans %v, want %v (row %q)", tc.name, got, tc.want, text)
		}
	}
	if got := Draw(render.NewFrame(10, 1), 1, Model{Windows: two}); got.Windows != nil {
		t.Errorf("off the frame: %v", got)
	}
}

// plain is row y's text as a terminal shows it: a wide character once,
// its spacer cell not at all.
func plain(f *render.Frame, y int) string {
	var b strings.Builder
	for x := 0; x < f.W; x++ {
		if c := f.At(x, y); c.Width != 0 {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

// tmuxWindows is n windows named w, active the active one, as tmux 3.8
// has them after "new-window" n-1 times and "select-window -t active":
// tmux marks the window that was current before (0, unless it is active)
// with '-' (Last). Like tmux, trex puts a space after a window with no
// flag, before the separator.
func tmuxWindows(n, active int) []Window {
	names := make([]string, n)
	for i := range names {
		names[i] = "w"
	}
	return tmuxLabels(active, names)
}

func tmuxLabels(active int, names []string) []Window {
	ws := make([]Window, len(names))
	for i, n := range names {
		switch {
		case i == active:
			ws[i] = Window{Label: n, Active: true}
		case i == 0:
			ws[i] = Window{Label: n, Last: true}
		default:
			ws[i] = Window{Label: n}
		}
	}
	return ws
}

// labeled is windows with these labels, active the active one.
func labeled(active int, labels ...string) []Window {
	ws := make([]Window, len(labels))
	for i, l := range labels {
		ws[i] = Window{Label: l, Active: i == active}
	}
	return ws
}

// The window list cut to its columns, as tmux 3.8 draws it: each row
// here is what tmux 3.8 showed on its status line (tmux -f /dev/null,
// status-right set to "", so the list has the columns after "[s1] "),
// read from outside with capture-pane of a client in a pty of that
// width. The labels make trex's entries the same text as tmux's (see
// tmuxWindows). A character half inside, or under a mark, shows blank.
func TestDrawTmux(t *testing.T) {
	long := strings.Repeat("L", 190)
	wide := strings.Repeat("日本語", 6)
	for i, tc := range []struct {
		w    int
		ws   []Window
		want string
	}{
		{20, tmuxWindows(3, 0), "[s1] 0:w* 1:w  2:w  "},
		{20, tmuxWindows(3, 1), "[s1] 0:w- 1:w* 2:w  "},
		{20, tmuxWindows(3, 2), "[s1] 0:w- 1:w  2:w* "},
		{20, tmuxWindows(10, 0), "[s1] 0:w* 1:w  2:w >"},
		{20, tmuxWindows(10, 5), "[s1] <:w  5:w* 6:w >"},
		{20, tmuxWindows(10, 9), "[s1] <7:w  8:w  9:w*"},
		{20, tmuxWindows(30, 0), "[s1] 0:w* 1:w  2:w >"},
		{20, tmuxWindows(30, 15), "[s1] <:w  15:w* 16:>"},
		{20, tmuxWindows(30, 29), "[s1] <w  28:w  29:w*"},
		{40, tmuxWindows(3, 0), "[s1] 0:w* 1:w  2:w                      "},
		{40, tmuxWindows(3, 1), "[s1] 0:w- 1:w* 2:w                      "},
		{40, tmuxWindows(3, 2), "[s1] 0:w- 1:w  2:w*                     "},
		{40, tmuxWindows(10, 0), "[s1] 0:w* 1:w  2:w  3:w  4:w  5:w  6:w >"},
		{40, tmuxWindows(10, 5), "[s1] <:w  3:w  4:w  5:w* 6:w  7:w  8:w >"},
		{40, tmuxWindows(10, 9), "[s1] <3:w  4:w  5:w  6:w  7:w  8:w  9:w*"},
		{40, tmuxWindows(30, 0), "[s1] 0:w* 1:w  2:w  3:w  4:w  5:w  6:w >"},
		{40, tmuxWindows(30, 15), "[s1] <  13:w  14:w  15:w* 16:w  17:w  1>"},
		{40, tmuxWindows(30, 29), "[s1] <4:w  25:w  26:w  27:w  28:w  29:w*"},
		{80, tmuxWindows(3, 0), "[s1] 0:w* 1:w  2:w                                                              "},
		{80, tmuxWindows(3, 1), "[s1] 0:w- 1:w* 2:w                                                              "},
		{80, tmuxWindows(3, 2), "[s1] 0:w- 1:w  2:w*                                                             "},
		{80, tmuxWindows(10, 0), "[s1] 0:w* 1:w  2:w  3:w  4:w  5:w  6:w  7:w  8:w  9:w                           "},
		{80, tmuxWindows(10, 5), "[s1] 0:w- 1:w  2:w  3:w  4:w  5:w* 6:w  7:w  8:w  9:w                           "},
		{80, tmuxWindows(10, 9), "[s1] 0:w- 1:w  2:w  3:w  4:w  5:w  6:w  7:w  8:w  9:w*                          "},
		{80, tmuxWindows(30, 0), "[s1] 0:w* 1:w  2:w  3:w  4:w  5:w  6:w  7:w  8:w  9:w  10:w  11:w  12:w  13:w  >"},
		{80, tmuxWindows(30, 15), "[s1] <:w  10:w  11:w  12:w  13:w  14:w  15:w* 16:w  17:w  18:w  19:w  20:w  21:>"},
		{80, tmuxWindows(30, 29), "[s1] <w  18:w  19:w  20:w  21:w  22:w  23:w  24:w  25:w  26:w  27:w  28:w  29:w*"},
		{20, tmuxLabels(2, []string{"w", long, "w"}), "[s1] <LLLLLLLL  2:w*"},
		{20, tmuxLabels(0, []string{"w", long, "w"}), "[s1] 0:w* 1:LLLLLLL>"},
		{20, tmuxLabels(1, []string{"w", "w", long}), "[s1] 0:w- 1:w* 2:LL>"},
		{20, tmuxLabels(5, []string{"w", "w", long, "w", "w", "w", "w", "w", "w", "w"}), "[s1] <:w  5:w* 6:w >"},
		{20, tmuxLabels(5, []string{"w", "w", "w", "w", "w", "w", "w", "w", long, "w"}), "[s1] <:w  5:w* 6:w >"},
		{40, tmuxLabels(2, []string{"w", long, "w"}), "[s1] <" + strings.Repeat("L", 28) + "  2:w*"},
		{40, tmuxLabels(0, []string{"w", long, "w"}), "[s1] 0:w* 1:" + strings.Repeat("L", 27) + ">"},
		{40, tmuxLabels(1, []string{"w", "w", long}), "[s1] 0:w- 1:w* 2:" + strings.Repeat("L", 22) + ">"},
		{40, tmuxLabels(5, []string{"w", "w", long, "w", "w", "w", "w", "w", "w", "w"}), "[s1] <LL  3:w  4:w  5:w* 6:w  7:w  8:w >"},
		{40, tmuxLabels(5, []string{"w", "w", "w", "w", "w", "w", "w", "w", long, "w"}), "[s1] <:w  3:w  4:w  5:w* 6:w  7:w  8:LL>"},
		{80, tmuxLabels(2, []string{"w", long, "w"}), "[s1] <" + strings.Repeat("L", 68) + "  2:w*"},
		{80, tmuxLabels(0, []string{"w", long, "w"}), "[s1] 0:w* 1:" + strings.Repeat("L", 67) + ">"},
		{80, tmuxLabels(1, []string{"w", "w", long}), "[s1] 0:w- 1:w* 2:" + strings.Repeat("L", 62) + ">"},
		{80, tmuxLabels(5, []string{"w", "w", long, "w", "w", "w", "w", "w", "w", "w"}), "[s1] <" + strings.Repeat("L", 38) + "  3:w  4:w  5:w* 6:w  7:w  8:w  9:w "},
		{80, tmuxLabels(5, []string{"w", "w", "w", "w", "w", "w", "w", "w", long, "w"}), "[s1] 0:w- 1:w  2:w  3:w  4:w  5:w* 6:w  7:w  8:" + strings.Repeat("L", 32) + ">"},
		{18, tmuxLabels(1, []string{wide, "w", wide}), "[s1] < - 1:w* 2: >"},
		{19, tmuxLabels(1, []string{wide, "w", wide}), "[s1] <語- 1:w* 2: >"},
		{20, tmuxLabels(1, []string{wide, "w", wide}), "[s1] <語- 1:w* 2:日>"},
		{21, tmuxLabels(1, []string{wide, "w", wide}), "[s1] < 語- 1:w* 2:日>"},
	} {
		f := render.NewFrame(tc.w, 1)
		spans := Draw(f, 0, Model{Session: "s1", Windows: tc.ws}).Windows
		if got := plain(f, 0); got != tc.want {
			t.Errorf("%d: width %d:\n got %q\nwant %q", i, tc.w, got, tc.want)
		}
		checkSpans(t, f, 0, Model{Session: "s1", Windows: tc.ws}, spans)
	}
}

// Centring when the area and the active entry differ in parity, as tmux
// 3.8 drew it (measured as for TestDrawTmux): the active entry starts at
// area/2 - width/2, each halved rounding down.
func TestDrawTmuxCentring(t *testing.T) {
	names := []string{"vim", "sh", "htop", "sh", "logs", "make", "sh", "top", "ssh", "git"}
	for _, tc := range []struct {
		w, active int
		want      string
	}{
		{20, 2, "[s10] <h  2:htop* 3>"},
		{20, 5, "[s10] <s  5:make* 6>"},
		{21, 2, "[s10] <h  2:htop* 3:>"},
		{21, 5, "[s10] <s  5:make* 6:>"},
		{40, 2, "[s10] 0:vim- 1:sh  2:htop* 3:sh  4:logs>"},
		{40, 5, "[s10] <:sh  4:logs  5:make* 6:sh  7:top>"},
		{41, 2, "[s10] 0:vim- 1:sh  2:htop* 3:sh  4:logs >"},
		{41, 5, "[s10] <:sh  4:logs  5:make* 6:sh  7:top >"},
	} {
		m := Model{Session: "s10", Windows: tmuxLabels(tc.active, names)}
		f := render.NewFrame(tc.w, 1)
		spans := Draw(f, 0, m).Windows
		if got := plain(f, 0); got != tc.want {
			t.Errorf("width %d, active %d:\n got %q\nwant %q", tc.w, tc.active, got, tc.want)
		}
		checkSpans(t, f, 0, m, spans)
	}
	// In trex's own format: an even area of 14 and an entry 7 wide.
	f := render.NewFrame(20, 1)
	Draw(f, 0, Model{Session: "s10", Windows: labeled(2, "sh", "vim", "htop", "sh", "a", "b", "c", "d", "e", "f")})
	if got, want := plain(f, 0), "[s10] <m  2:htop* 3>"; got != want {
		t.Errorf("trex's format:\n got %q\nwant %q", got, want)
	}
}

// Where trex differs from tmux 3.8: tmux centres an active entry wider
// than the list's columns too, showing the middle of its name with '<'
// and '>' around it ("[s1] <LLLLLLLLLLLLL>" at 20 columns for a window 0
// of 190 L's, even with nothing before it); trex starts it at the left,
// after '<' if windows precede it, so its index shows. With one column
// tmux draws no mark, and with two only '<'; trex too.
func TestDrawActiveTooWide(t *testing.T) {
	long := strings.Repeat("L", 190)
	for _, tc := range []struct {
		name string
		w    int
		ws   []Window
		text string
	}{
		{"first", 20, labeled(0, long, "w", "w"), "[s1] 0:LLLLLLLLLLLL>"},
		{"middle", 20, labeled(1, "w", long, "w"), "[s1] <1:LLLLLLLLLLL>"},
		{"last", 20, labeled(2, "w", "w", long), "[s1] <2:LLLLLLLLLLL>"},
		{"wide, cut at a mark", 12, labeled(1, "w", "日本語"), "[s1] <1:日 >"},
		{"one column", 6, labeled(1, "aaaa", "bbbb", "cccc"), "[s1] 1"},
		{"two columns", 7, labeled(1, "aaaa", "bbbb", "cccc"), "[s1] <1"},
		{"two columns, first", 7, labeled(0, "aaaa", "bbbb", "cccc"), "[s1] 0:"},
		{"three columns", 8, labeled(1, "aaaa", "bbbb", "cccc"), "[s1] <1>"},
		{"three columns, first", 8, labeled(0, "aaaa", "bbbb", "cccc"), "[s1] 0:>"},
		{"between indicators", 20, labeled(1, "w", long, "w"), "[s1] <1:LLL> ctrl+b "},
	} {
		m := Model{Session: "s1", Windows: tc.ws}
		if tc.name == "between indicators" {
			m.Indicators = []string{"ctrl+b"}
		}
		f := render.NewFrame(tc.w, 1)
		spans := Draw(f, 0, m).Windows
		if got := plain(f, 0); got != tc.text {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.text)
		}
		checkSpans(t, f, 0, m, spans)
	}
}

// The case that was reported: a 190-column name on window 1 pushed the
// active window 2 off the row.
func TestDrawLongNameKeepsActive(t *testing.T) {
	ws := labeled(2, "sleep", strings.Repeat("L", 190), "sh")
	for _, tc := range []struct {
		w    int
		text string
	}{
		{20, "[s1] <LLLLLLL  2:sh*"},
		{40, "[s1] <LLLLLLLLLLLLLLLLLLLLLLLLLLL  2:sh*"},
		{80, "[s1] <" + strings.Repeat("L", 67) + "  2:sh*"},
	} {
		f := render.NewFrame(tc.w, 1)
		m := Model{Session: "s1", Windows: ws}
		spans := Draw(f, 0, m).Windows
		if got := plain(f, 0); got != tc.text {
			t.Errorf("width %d:\n got %q\nwant %q", tc.w, got, tc.text)
		}
		want := []Span{{}, {6, tc.w - 6}, {tc.w - 5, tc.w}}
		if fmt.Sprint(spans) != fmt.Sprint(want) {
			t.Errorf("width %d: spans %v, want %v", tc.w, spans, want)
		}
	}
}

// listArea is the columns Draw gives the window list, worked out apart
// from Draw: after "[session] ", up to the indicators, which take what
// they need of the row but the session's part.
func listArea(w int, m Model) (int, int) {
	start := lineedit.Width("[" + clip(m.Session, w) + "] ")
	end := w
	ind := make([]string, len(m.Indicators))
	for i, s := range m.Indicators {
		ind[i] = clipTail(s, w)
	}
	if ind := strings.Join(ind, " "); ind != "" {
		end = w - min(lineedit.Width(" "+ind+" "), max(w-start, 0))
	}
	return start, end
}

// checkSpans checks Draw's spans against the row it drew (numbers from
// m.Base): each span
// lies in the list's columns, after the one before; its cells show a
// run of its window's entry's characters, whole; every other cell of the
// list's columns is blank, or a mark at either end; and the active
// window's span is not empty, and starts with its index, whenever the
// list has a column.
func checkSpans(t *testing.T, f *render.Frame, y int, m Model, spans []Span) {
	t.Helper()
	start, end := listArea(f.W, m)
	if len(spans) > len(m.Windows) {
		t.Fatalf("%d spans for %d windows", len(spans), len(m.Windows))
	}
	in := make([]bool, f.W)
	last := start
	for i, s := range spans {
		if s.Start == s.End {
			continue
		}
		if s.Start > s.End || s.Start < last || s.End > end {
			t.Fatalf("span %d %v out of place (list %d-%d, previous end %d): %v", i, s, start, end, last, spans)
		}
		last = s.End
		if f.At(s.Start, y).Width == 0 || f.At(s.End-1, y).Width == 2 {
			t.Fatalf("span %d %v splits a wide character", i, s)
		}
		var got []string
		for x := s.Start; x < s.End; x++ {
			in[x] = true
			if c := f.At(x, y); c.Width != 0 {
				got = append(got, c.Text)
			}
		}
		w := m.Windows[i]
		flag := flags(w)
		// Drawn in parts, so a mark starting the label doesn't join ':'.
		entry := cells(lineedit.Graphemes(strconv.Itoa(m.Base+i)+":"), lineedit.Graphemes(clip(w.Label, f.W)), lineedit.Graphemes(flag))
		if !contains(entry, got) {
			t.Fatalf("span %d %v shows %q, not part of %q", i, s, got, entry)
		}
	}
	for x := max(start, 0); x < end; x++ {
		c := f.At(x, y)
		if in[x] || c.Text == " " || c.Width == 0 && in[x-1] {
			continue
		}
		if c.Text == "<" && x == start || c.Text == ">" && x == end-1 {
			continue
		}
		t.Fatalf("cell %d %q is in no span: %v, row %q", x, c.Text, spans, plain(f, y))
	}
	if end-start < 1 {
		return
	}
	for i, w := range m.Windows {
		if !w.Active {
			continue
		}
		if i >= len(spans) || spans[i].Start == spans[i].End {
			t.Fatalf("active window %d not drawn in %d columns: %v, row %q", i, end-start, spans, plain(f, y))
		}
		if c := f.At(spans[i].Start, y).Text; c != strconv.Itoa(m.Base + i)[:1] {
			t.Fatalf("active window %d starts with %q: row %q", i, c, plain(f, y))
		}
		// Whole, when it fits between the marks.
		aw := lineedit.Width(strconv.Itoa(m.Base+i)+":") + lineedit.Width(clip(w.Label, f.W)) + len(flags(w))
		if aw <= end-start-2 && spans[i].End-spans[i].Start != aw {
			t.Fatalf("active window %d, %d wide, shows as %v in %d columns: row %q", i, aw, spans[i], end-start, plain(f, y))
		}
		break
	}
}

// cells is the characters of parts, each as its cells show it: a control
// character as the two of its picture, ^X.
func cells(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		for _, ch := range p {
			if pic := lineedit.Picture(ch); pic != ch {
				out = append(out, pic[:1], pic[1:])
			} else {
				out = append(out, ch)
			}
		}
	}
	return out
}

// contains reports whether sub is a run of s.
func contains(s, sub []string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if slices.Equal(s[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

// Random lists, labels (wide, joined, control and invalid characters),
// widths, indicators and active windows: Draw never panics or touches
// another row, its spans hold (checkSpans), and indicators move the list
// only when and as far as they must.
func TestDrawProperty(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	pieces := []string{"a", "b", "sh", "vim", " ", "日", "本", "🙂", "e\u0301", "\u0301", "👩\u200d💻", "x\u200b", "-", "*", "<", ">", "\x01", "\t", "\r\n", "\x7f", "\u0085", "\xff", "\x80", "\xe6\x97"}
	label := func() string {
		var b strings.Builder
		n := r.IntN(8)
		if r.IntN(10) == 0 {
			n = 20 + r.IntN(200)
		}
		for range n {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		return b.String()
	}
	moved, unmoved := 0, 0
	for iter := range 4000 {
		n := r.IntN(6)
		switch r.IntN(10) {
		case 0:
			n = r.IntN(200)
		case 1:
			n = 1
		}
		m := Model{Session: label(), Windows: make([]Window, n), Base: []int{0, 0, 1, 5, 98, 9999}[r.IntN(6)]}
		if r.IntN(3) == 0 {
			m.Style = &render.Style{Fg: render.Color{Kind: render.ColorRGB, V: 0xff0000}, Bg: render.Color{Kind: render.ColorPalette, V: uint32(r.IntN(256))}, Attrs: render.Attr(r.IntN(4))}
		}
		for i := range m.Windows {
			m.Windows[i] = Window{Label: label(), Bell: r.IntN(5) == 0, Last: r.IntN(5) == 0}
		}
		if n > 0 && r.IntN(8) != 0 {
			m.Windows[r.IntN(n)].Active = true
		}
		if r.IntN(3) == 0 {
			m.Indicators = []string{label()}
		}
		w := r.IntN(120)
		f := render.NewFrame(w, 3)
		lay := Draw(f, 1, m)
		spans := lay.Windows
		untouched(t, f, 1)
		if w == 0 {
			continue
		}
		if start, end := listArea(w, m); start < w && lay.List != (Span{start, end}) {
			t.Fatalf("iteration %d: list %v, want %v", iter, lay.List, Span{start, end})
		}
		// The indicators don't move the list unless they would cover the
		// active window: then only as far as they must.
		if len(m.Indicators) > 0 {
			bare := m
			bare.Indicators = nil
			g := render.NewFrame(w, 3)
			was := Draw(g, 1, bare).Windows
			start, end := listArea(w, m)
			a := activeIndex(m)
			var aw int
			if a >= 0 {
				aw = lineedit.Width(strconv.Itoa(m.Base+a)+":") + lineedit.Width(clip(m.Windows[a].Label, w)) + 1
			}
			// Only an active entry that fits between the marks moves the
			// least it can; a wider one starts at the left (see list).
			if a >= 0 && aw <= end-start-2 && a < len(was) && a < len(spans) {
				now, then := spans[a], was[a]
				gt := f.At(end-1, 1).Text == ">"
				if now == then {
					unmoved++
				} else {
					moved++
				}
				switch {
				case now == then:
					// Unmoved: then it wasn't in the indicators' way,
					// nor under the '>' before them.
					if then.End > end || gt && then.End > end-1 {
						t.Fatalf("iteration %d: active window at %v, under the indicators at %d: %q", iter, now, end, plain(f, 1))
					}
				case now.End-now.Start != then.End-then.Start || now.Start > then.Start:
					t.Fatalf("iteration %d: active window %v, was %v: not moved left whole: %q, %q", iter, now, then, plain(f, 1), plain(g, 1))
				case gt && now.End != end-1 || !gt && now.End != end:
					t.Fatalf("iteration %d: active window moved from %v to %v, not to end just before %d ('>' %v): %q, %q", iter, then, now, end, gt, plain(f, 1), plain(g, 1))
				}
			}
		}
		row(t, f, 1, m) // wide cells have spacers
		func() {
			defer func() {
				if t.Failed() {
					t.Logf("iteration %d, width %d, model %#v", iter, w, m)
				}
			}()
			checkSpans(t, f, 1, m, spans)
		}()
		if t.Failed() {
			return
		}
	}
	if moved < 20 || unmoved < 20 {
		t.Errorf("indicators moved the active window %d times, left it %d: too few to judge", moved, unmoved)
	}
}

// A thousand windows cost what is drawn, plus a pass over the list for
// the active window: spans for each window up to the last drawn.
func TestDrawManyWindows(t *testing.T) {
	ws := make([]Window, 1000)
	for i := range ws {
		ws[i].Label = "w"
	}
	for _, a := range []int{0, 500, 999} {
		ws[a].Active = true
		for _, w := range []int{0, 1, 5, 6, 7, 20, 80, 400} {
			f := render.NewFrame(w, 1)
			m := Model{Session: "s", Windows: ws}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			spans := Draw(f, 0, m).Windows
			runtime.ReadMemStats(&after)
			if n := after.TotalAlloc - before.TotalAlloc; n > 64<<10 {
				t.Errorf("active %d, width %d: Draw allocated %d bytes", a, w, n)
			}
			if w > 0 {
				checkSpans(t, f, 0, m, spans)
			}
		}
		ws[a].Active = false
	}
}

// activeIndex is m's first active window, or -1.
func activeIndex(m Model) int {
	for i, w := range m.Windows {
		if w.Active {
			return i
		}
	}
	return -1
}

// The indicators come and go without moving the list, unless they would
// cover the active window; then it moves left only as far as it must.
func TestDrawIndicatorsKeepList(t *testing.T) {
	ws := tmuxWindows(30, 15)
	bare := render.NewFrame(40, 1)
	Draw(bare, 0, Model{Session: "s1", Windows: ws})
	if got, want := plain(bare, 0), "[s1] <  13:w  14:w  15:w* 16:w  17:w  1>"; got != want {
		t.Fatalf("without indicators:\n got %q\nwant %q", got, want)
	}
	for _, tc := range []struct {
		ind  []string
		want string
	}{
		// The active entry still shows before the indicator: unmoved.
		{[]string{"ctrl+b"}, "[s1] <  13:w  14:w  15:w* 16:w > ctrl+b "},
		// It wouldn't: moved left until it and '>' show, no further.
		{[]string{"reconnecting…"}, "[s1] < 13:w  14:w  15:w*> reconnecting… "},
		{[]string{"reconnecting…", "ctrl+b"}, "[s1] <14:w  15:w*> reconnecting… ctrl+b "},
	} {
		f := render.NewFrame(40, 1)
		m := Model{Session: "s1", Windows: ws, Indicators: tc.ind}
		spans := Draw(f, 0, m).Windows
		if got := plain(f, 0); got != tc.want {
			t.Errorf("%q:\n got %q\nwant %q", tc.ind, got, tc.want)
		}
		checkSpans(t, f, 0, m, spans)
	}
}

// A huge label cut at the left of the list, where its end shows, costs
// about what an ordinary one does: text is read no further than clip
// allows, and nothing is allocated in proportion to it.
func TestDrawHugeLabelCost(t *testing.T) {
	cost := func(label string) (time.Duration, uint64) {
		m := Model{Session: "s", Windows: []Window{{Label: "a"}, {Label: label}, {Label: "b", Active: true}, {Label: "c"}},
			Indicators: []string{label}}
		f := render.NewFrame(80, 1)
		best := time.Duration(1 << 62)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for range 20 {
			start := time.Now()
			Draw(f, 0, m)
			best = min(best, time.Since(start))
		}
		runtime.ReadMemStats(&after)
		return best, (after.TotalAlloc - before.TotalAlloc) / 20
	}
	// Each huge label against 2 KiB of the same: an ordinary long name.
	for _, tc := range []struct {
		name string
		unit string
	}{{"é", "é"}, {"invalid UTF-8", "\xff"}, {"stray continuation bytes", "\x80"}, {"zero-width", "\u200b"}, {"wide", "日"}} {
		ordinary, ordAlloc := cost("a" + strings.Repeat(tc.unit, 2048/len(tc.unit)))
		d, n := cost("a" + strings.Repeat(tc.unit, 1<<20/len(tc.unit)))
		t.Logf("%s: 1 MiB %v, %d bytes; 2 KiB %v, %d bytes", tc.name, d, n, ordinary, ordAlloc)
		if d > 4*ordinary+100*time.Microsecond {
			t.Errorf("1 MiB of %s: Draw took %v, 2 KiB %v", tc.name, d, ordinary)
		}
		if n > ordAlloc+4<<10 {
			t.Errorf("1 MiB of %s: Draw allocated %d bytes, 2 KiB %d", tc.name, n, ordAlloc)
		}
	}
}

// clip cuts at a code point boundary, keeping at least clipBytes bytes and
// 16 a cell of a wider row.
func TestClip(t *testing.T) {
	s := strings.Repeat("a", clipBytes-1) + "é" + "z"
	if got := clip(s, 10); got != strings.Repeat("a", clipBytes-1) {
		t.Errorf("clip cut inside é: %d bytes, ends %q", len(got), got[len(got)-2:])
	}
	if got := clip(s, 100); got != s {
		t.Errorf("a 100-cell row keeps 1600 bytes: got %d", len(got))
	}
	if got := clip("short", 0); got != "short" {
		t.Errorf("clip(short) = %q", got)
	}
	// A run of stray continuation bytes is cut at the limit, not erased.
	for _, s := range []string{strings.Repeat("\x80", 1025), "abc" + strings.Repeat("\x80", 1100)} {
		if got := clip(s, 40); len(got) != clipBytes || got != s[:clipBytes] {
			t.Errorf("clip(%q…) kept %d bytes", s[:4], len(got))
		}
	}
	// The cut falls between characters: not inside the family emoji,
	// leaving a joiner at the end.
	family := "👨🏻\u200d👩🏻\u200d👧🏻\u200d👦🏻"
	fam := strings.Repeat(family, 30)
	got := clip(fam, 40)
	if len(got)%len(family) != 0 || len(got) == 0 || len(got) > clipBytes {
		t.Errorf("clip cut a family: kept %d bytes of %d-byte families", len(got), len(family))
	}
	// One character longer than the limit is cut inside, at a code point.
	marks := "a" + strings.Repeat("\u0301", 600) + "b"
	if got := clip(marks, 40); len(got) != clipBytes-1 || !utf8.ValidString(got) {
		t.Errorf("clip of one long character kept %d bytes", len(got))
	}
	// Indicators keep their tail.
	ind := strings.Repeat("x", 2000) + "end"
	if got := clipTail(ind, 40); len(got) != clipBytes || !strings.HasSuffix(got, "end") {
		t.Errorf("clipTail kept %d bytes, %q at the end", len(got), got[len(got)-3:])
	}
	if got := clipTail("é"+strings.Repeat("é", 600), 40); !utf8.ValidString(got) || len(got) != clipBytes {
		t.Errorf("clipTail cut inside é: %d bytes", len(got))
	}
}

// A huge label of stray continuation bytes still shows, as U+FFFD to the
// edge (and the '>' of an entry cut there); and an indicator longer than the limit keeps its end.
func TestDrawClipped(t *testing.T) {
	f := render.NewFrame(40, 1)
	Draw(f, 0, Model{Session: "s", Windows: []Window{{Label: strings.Repeat("\x80", 1025), Active: true}}})
	if got, want := plain(f, 0), "[s] 0:"+strings.Repeat("\ufffd", 33)+">"; got != want {
		t.Errorf("stray continuation bytes:\n got %q\nwant %q", got, want)
	}
	Draw(f, 0, Model{Session: "s", Windows: []Window{{Label: "abc" + strings.Repeat("\x80", 1100), Active: true}}})
	if got, want := plain(f, 0), "[s] 0:abc"+strings.Repeat("\ufffd", 30)+">"; got != want {
		t.Errorf("abc and stray continuation bytes:\n got %q\nwant %q", got, want)
	}
	Draw(f, 0, Model{Session: "s", Indicators: []string{strings.Repeat("x", 5000) + "tail"}})
	if got := plain(f, 0); !strings.HasSuffix(got, "xxtail ") {
		t.Errorf("a long indicator lost its end: %q", got)
	}
}

// Windows are numbered from Model.Base: the entries, and the cut list
// with numbers wider than the positions'.
func TestDrawBase(t *testing.T) {
	for _, tc := range []struct {
		m    Model
		w    int
		want string
	}{
		{Model{Session: "s", Windows: labeled(0, "a", "b"), Base: 1}, 20, "[s] 1:a* 2:b        "},
		{Model{Session: "s", Windows: labeled(1, "a", "b"), Base: 5}, 20, "[s] 5:a  6:b*       "},
		{Model{Session: "s", Windows: labeled(1, "a", "b", "c"), Base: 99}, 20, "[s] <:a  100:b* 101>"},
		{Model{Session: "s", Windows: labeled(5, "a", "b", "c", "d", "e", "f", "g", "h"), Base: 98}, 20, "[s] <:e  103:f* 104>"},
	} {
		f := render.NewFrame(tc.w, 1)
		lay := Draw(f, 0, tc.m)
		if got := plain(f, 0); got != tc.want {
			t.Errorf("base %d: %q, want %q", tc.m.Base, got, tc.want)
		}
		checkSpans(t, f, 0, tc.m, lay.Windows)
	}
}

// An alert is drawn first and never cut: in its longest form that fits,
// ahead of the indicators and of a message; the session and the window
// list give way to it.
func TestAlert(t *testing.T) {
	forms := []string{"focus: hidden pane", "hidden!", "!"}
	ws := []Window{{Label: "one", Active: true}, {Label: "two"}}
	m := Model{Session: "fl", Windows: ws, Alert: forms}
	pre := m
	pre.Indicators = []string{"^B"}
	msg := m
	msg.Message = "no such pane"
	for _, tc := range []struct {
		w    int
		m    Model
		want string
	}{
		{40, m, "[fl] 0:one* 1:two    focus: hidden pane "},
		{30, m, "[fl] 0:on> focus: hidden pane "},
		{20, m, " focus: hidden pane "},
		{19, m, "[focus: hidden pane"},
		{18, m, "focus: hidden pane"},
		{12, m, "[fl hidden! "},
		{9, m, " hidden! "},
		{3, m, " ! "},
		{1, m, "!"},
		{41, pre, "[fl] 0:one* 1:two  focus: hidden pane ^B "},
		{24, pre, "[fl] focus: hidden pane "}, // the prefix gives way, as to "[session] "
		{20, pre, " focus: hidden pane "},
		{12, pre, "[fl hidden! "},
		{40, msg, "focus: hidden pane no such pane         "},
		{20, msg, "focus: hidden pane n"},
		{10, msg, "hidden! no"},
		{1, msg, "!"},
	} {
		f := render.NewFrame(tc.w, 1)
		Draw(f, 0, tc.m)
		got, _ := row(t, f, 0)
		if got != tc.want {
			t.Errorf("%d columns, prefix %v, message %q:\n got %q\nwant %q", tc.w, tc.m.Indicators, tc.m.Message, got, tc.want)
		}
	}
}

// Model.Style: the default style given explicitly draws exactly what nil
// does; another colours every cell of the row but a message's and the
// indicators', the active window in bold and a bell reversed.
func TestDrawStyle(t *testing.T) {
	ws := labeled(1, "a", "b", "c")
	ws[2].Bell = true
	m := Model{Session: "s", Windows: ws, Indicators: []string{"^B"}}
	f, g := render.NewFrame(30, 1), render.NewFrame(30, 1)
	Draw(f, 0, m)
	def := styleStatus
	m.Style = &def
	Draw(g, 0, m)
	for x := range 30 {
		if f.At(x, 0) != g.At(x, 0) {
			t.Fatalf("cell %d: %+v with nil, %+v with the default given", x, f.At(x, 0), g.At(x, 0))
		}
	}
	red := render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 7}, Bg: render.Color{Kind: render.ColorPalette, V: 1}}
	m.Style = &red
	h := render.NewFrame(30, 1)
	lay := Draw(h, 0, m)
	checkSpans(t, h, 0, m, lay.Windows)
	bold, inv := red, red
	bold.Attrs |= render.AttrBold
	inv.Attrs |= render.AttrInverse
	for x := range 30 {
		got, want := h.At(x, 0).Style, red
		switch {
		case x >= lay.List.End:
			want = styleRight // the indicators keep message-style
		case x >= lay.Windows[1].Start && x <= lay.Windows[1].End:
			want = bold // the active entry and the space after it
		case x >= lay.Windows[2].Start && x < lay.Windows[2].End:
			want = inv
		}
		if got != want {
			t.Errorf("cell %d %q: %+v, want %+v (row %q)", x, h.At(x, 0).Text, got, want, plain(h, 0))
		}
	}
	m.Message = "hi"
	Draw(h, 0, m)
	if h.At(0, 0).Style != styleRight {
		t.Errorf("a message's style: %+v", h.At(0, 0).Style)
	}
}
