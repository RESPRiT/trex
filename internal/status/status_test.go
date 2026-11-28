package status

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/RESPRiT/trex/internal/render"
)

// row renders row y as text and as a style code per cell: '-' plain status,
// 'B' active window, 'I' window with a bell, 'M' message/indicator. A wide character's text is
// followed by "|" for its spacer cell, whose style code is still written.
func row(t *testing.T, f *render.Frame, y int) (text, styles string) {
	t.Helper()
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
		case styleStatus:
			sb.WriteByte('-')
		case styleActive:
			sb.WriteByte('B')
		case styleBell:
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
			text:   "[work] 0:vim 1:sh* 2:logs     ",
			styles: "-------------BBBBBB-----------",
		},
		{
			name:   "a bell",
			w:      30,
			m:      Model{Session: "work", Windows: []Window{{Label: "vim"}, {Label: "b", Bell: true}, {Label: "sh", Active: true}}},
			text:   "[work] 0:vim 1:b! 2:sh*       ",
			styles: "-------------IIII-BBBBBB------",
		},
		{
			name:   "the active window never shows a bell",
			w:      20,
			m:      Model{Session: "s", Windows: []Window{{Label: "a", Active: true, Bell: true}, {Label: "b", Bell: true}}},
			text:   "[s] 0:a* 1:b!       ",
			styles: "----BBBBBIIII-------",
		},
		{
			name:   "a bell cut at the edge",
			w:      15,
			m:      Model{Session: "s", Windows: []Window{{Label: "a"}, {Label: "bb", Bell: true}}},
			text:   "[s] 0:a 1:bb!  ",
			styles: "--------IIIII--",
		},
		{
			name:   "a bell flag cut at the edge",
			w:      12,
			m:      Model{Session: "s", Windows: []Window{{Label: "a"}, {Label: "bb", Bell: true}, {Label: "c"}}},
			text:   "[s] 0:a 1:bb",
			styles: "--------IIII",
		},
		{
			name:   "a bell flag cut by indicators",
			w:      15,
			m:      Model{Session: "s", Windows: []Window{{Label: "a"}, {Label: "bb", Bell: true}}, Indicators: []string{"x"}},
			text:   "[s] 0:a 1:bb x ",
			styles: "--------IIIIMMM",
		},
		{
			name:   "indicator",
			w:      30,
			m:      Model{Session: "work", Windows: []Window{{Label: "sh", Active: true}}, Indicators: []string{"ctrl+b"}},
			text:   "[work] 0:sh*           ctrl+b ",
			styles: "-------BBBBBB---------MMMMMMMM",
		},
		{
			name:   "window list wider than the frame",
			w:      16,
			m:      Model{Session: "work", Windows: []Window{{Label: "alpha"}, {Label: "beta", Active: true}}, Indicators: []string{"ctrl+b"}},
			text:   "[work] 0 ctrl+b ",
			styles: "--------MMMMMMMM",
		},
		{
			name:   "indicators win over the window list",
			w:      24,
			m:      Model{Session: "work", Windows: []Window{{Label: "alpha"}, {Label: "beta", Active: true}}, Indicators: []string{"hello"}},
			text:   "[work] 0:alpha 1: hello ",
			styles: "---------------BBMMMMMMM",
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
			name:   "nothing follows a cut label",
			w:      9,
			m:      Model{Session: "s", Windows: []Window{{Label: "日本"}, {Label: "sh", Active: true}}},
			text:   "[s] 0:日| ",
			styles: "---------",
		},
		{
			name:   "nothing follows a label cut by indicators",
			w:      9,
			m:      Model{Session: "s", Windows: []Window{{Label: "日本"}, {Label: "sh", Active: true}}, Indicators: []string{"x"}},
			text:   "[s] 0: x ",
			styles: "------MMM",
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
			text:   "[s] 0:sh ab ",
			styles: "----BBBBMMMM",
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
			w:      12,
			m:      Model{Session: "s", Windows: []Window{{Label: "a\r\nb"}}},
			text:   "[s] 0:a^M^Jb",
			styles: "------------",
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
		{"label", Model{Session: "s", Windows: []Window{{Label: long}}}, "[s] 0:abéé"},
		{"zero-width run in a label", Model{Session: "s", Windows: []Window{{Label: zw}, {Label: "b"}}}, "[s] 0:a\u200b"},
		{"zero-width run in a message", Model{Message: zw + "b"}, "a"},
		{"long session with indicators", Model{Session: long, Indicators: []string{"x"}}, "[abééééééé"},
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
		{"two", 40, Model{Session: "s", Windows: two}, []Span{{4, 9}, {10, 18}}},
		{"cut", 14, Model{Session: "s", Windows: two}, []Span{{4, 9}, {10, 14}}},
		{"cut before the second", 10, Model{Session: "s", Windows: two}, []Span{{4, 9}}},
		{"indicators", 22, Model{Session: "s", Windows: two, Indicators: []string{"x"}}, []Span{{4, 9}, {10, 18}}},
		{"indicators cut", 15, Model{Session: "s", Windows: two, Indicators: []string{"x"}}, []Span{{4, 9}, {10, 12}}},
		// A bell's flag is the window's too; the space after it isn't.
		{"bell", 40, Model{Session: "s", Windows: []Window{{Label: "ab", Active: true}, {Label: "cd", Bell: true}, {Label: "ef"}}},
			[]Span{{4, 9}, {10, 15}, {16, 20}}},
		{"bell cut after its flag", 15, Model{Session: "s", Windows: []Window{{Label: "ab", Active: true}, {Label: "cd", Bell: true}}},
			[]Span{{4, 9}, {10, 15}}},
		{"message", 40, Model{Session: "s", Windows: two, Message: "hi"}, nil},
		{"no windows", 40, Model{Session: "s"}, nil},
		{"session fills the row", 4, Model{Session: "s", Windows: two}, nil},
	} {
		f := render.NewFrame(tc.w, 1)
		if got := Draw(f, 0, tc.m); fmt.Sprint(got) != fmt.Sprint(tc.want) {
			text, _ := row(t, f, 0)
			t.Errorf("%s: spans %v, want %v (row %q)", tc.name, got, tc.want, text)
		}
	}
	if got := Draw(render.NewFrame(10, 1), 1, Model{Windows: two}); got != nil {
		t.Errorf("off the frame: %v", got)
	}
}
