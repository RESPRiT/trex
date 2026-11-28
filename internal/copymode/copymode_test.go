package copymode

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// The texts the table runs on. Each ends with a newline, so the cursor
// starts on the empty row after it, as a shell's would after output.
var (
	// textA, 10 columns: an empty line, a wrapped line, wide characters,
	// indentation, and separators.
	textA = "one two\n\nabcdefghijklmn\n漢字ab\n  indent\nend.x\n"
	// textB, 10 columns: 30 lines with paragraph breaks, for paging.
	textB = func() string {
		var b strings.Builder
		for i := range 30 {
			if i%7 == 3 {
				b.WriteString("\n")
				continue
			}
			fmt.Fprintf(&b, "l%02d %s\n", i, strings.Repeat("x", i%5))
		}
		return b.String()
	}()
	// textC, 12 columns: separators and wide characters for word motion.
	textC = "foo.bar baz--qux\n(x) [y]\n漢字 字 z\n"
)

// want is the state after a command: the cursor's viewport position, the
// rows scrolled up, or that the mode exits.
type want struct {
	X, Y, OY int
	Exit     bool
}

type s = []string

// copyCases were checked against tmux 3.8 with mode-keys vi, -f /dev/null,
// and these texts printed by cat into a pane of the given size.
var copyCases = []struct {
	name  string
	text  string
	w, h  int
	exitE bool // copy-mode -e
	setup []string
	cmd   string
	n     int
	want  want
}{
	{"enter", textA, 10, 4, false, nil, "", 1, want{X: 0, Y: 3, OY: 0}},
	{"left from column 0 wraps to the line above's last character", textA, 10, 4, false, nil, "cursor-left", 1, want{X: 4, Y: 2, OY: 0}},
	{"left at the top left stays", textA, 10, 4, false, s{"history-top"}, "cursor-left", 1, want{X: 0, Y: 0, OY: 4}},
	{"right skips a wide character's padding", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-down", "cursor-down", "cursor-down"}, "cursor-right", 1, want{X: 2, Y: 3, OY: 3}},
	{"right wraps on through the lines below", textA, 10, 4, false, s{"history-top"}, "cursor-right", 10, want{X: 2, Y: 2, OY: 4}},
	{"right at the end wraps to the next line", textA, 10, 4, false, s{"history-top", "end-of-line"}, "cursor-right", 1, want{X: 0, Y: 1, OY: 4}},
	{"left over wide characters", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-down", "cursor-down", "cursor-down", "end-of-line"}, "cursor-left", 3, want{X: 1, Y: 3, OY: 3}},
	{"right at the bottom right stays", textA, 10, 4, false, s{"cursor-up", "end-of-line", "cursor-down"}, "cursor-right", 1, want{X: 0, Y: 3, OY: 0}},
	{"down keeps the wanted column through an empty line", textA, 10, 4, false, s{"history-top", "cursor-right", "cursor-right"}, "cursor-down", 2, want{X: 2, Y: 2, OY: 4}},
	{"down onto a wide character stays in its column, padding or not", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-down", "cursor-right"}, "cursor-down", 2, want{X: 1, Y: 3, OY: 3}},
	{"down past a short line goes back to the wanted column", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-down", "cursor-right", "cursor-right", "cursor-right", "cursor-right", "cursor-right", "cursor-right"}, "cursor-down", 2, want{X: 3, Y: 3, OY: 3}},
	{"down from the end of a line keeps to line ends", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-down", "cursor-down", "cursor-down", "end-of-line"}, "cursor-down", 1, want{X: 5, Y: 3, OY: 2}},
	{"up at the top stays", textA, 10, 4, false, s{"history-top"}, "cursor-up", 1, want{X: 0, Y: 0, OY: 4}},
	{"down at the bottom stays", textA, 10, 4, false, nil, "cursor-down", 1, want{X: 0, Y: 3, OY: 0}},
	{"up from the top row scrolls", textA, 10, 4, false, s{"top-line"}, "cursor-up", 2, want{X: 0, Y: 0, OY: 2}},
	{"down from the bottom row scrolls", textA, 10, 4, false, s{"history-top", "bottom-line"}, "cursor-down", 2, want{X: 0, Y: 3, OY: 2}},
	{"start of a wrapped line", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-down", "cursor-down", "end-of-line"}, "start-of-line", 1, want{X: 0, Y: 2, OY: 4}},
	{"end of a wrapped line", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-down"}, "end-of-line", 1, want{X: 3, Y: 3, OY: 4}},
	{"end of an empty line", textA, 10, 4, false, s{"history-top", "cursor-down"}, "end-of-line", 1, want{X: 0, Y: 1, OY: 4}},
	{"end of a line ending in a wide character", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-down", "cursor-down", "cursor-down"}, "end-of-line", 1, want{X: 5, Y: 3, OY: 3}},
	{"back to indentation", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-down", "cursor-down", "cursor-down", "cursor-down", "end-of-line"}, "back-to-indentation", 1, want{X: 2, Y: 3, OY: 2}},
	{"back to indentation on an empty line", textA, 10, 4, false, s{"history-top", "cursor-down"}, "back-to-indentation", 1, want{X: 0, Y: 1, OY: 4}},
	{"next word", textA, 10, 4, false, s{"history-top"}, "next-word", 1, want{X: 4, Y: 0, OY: 4}},
	{"next word over an empty line and into a wrapped one", textA, 10, 4, false, s{"history-top"}, "next-word", 2, want{X: 0, Y: 2, OY: 4}},
	{"next word at the end stays", textA, 10, 4, false, nil, "next-word", 1, want{X: 0, Y: 3, OY: 0}},
	{"next word end", textA, 10, 4, false, s{"history-top"}, "next-word-end", 2, want{X: 6, Y: 0, OY: 4}},
	{"next word end at the end of a line stays", textA, 10, 4, false, s{"history-top", "end-of-line"}, "next-word-end", 1, want{X: 6, Y: 0, OY: 4}},
	{"previous word", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-down", "cursor-down", "cursor-down", "cursor-down", "cursor-down", "end-of-line"}, "previous-word", 2, want{X: 0, Y: 3, OY: 1}},
	{"previous word into a wrapped line", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-down", "cursor-down", "cursor-down"}, "previous-word", 1, want{X: 0, Y: 1, OY: 3}},
	{"previous word at the top stays", textA, 10, 4, false, s{"history-top"}, "previous-word", 1, want{X: 0, Y: 0, OY: 4}},
	{"next word scrolls down", textA, 10, 4, false, s{"top-line", "cursor-up", "cursor-up"}, "next-word", 3, want{X: 0, Y: 3, OY: 1}},
	{"top line", textA, 10, 4, false, s{"history-top", "cursor-down", "cursor-right"}, "top-line", 1, want{X: 0, Y: 0, OY: 4}},
	{"middle line", textA, 10, 4, false, s{"history-top"}, "middle-line", 1, want{X: 0, Y: 1, OY: 4}},
	{"bottom line", textA, 10, 4, false, s{"history-top"}, "bottom-line", 1, want{X: 0, Y: 3, OY: 4}},
	{"history top", textA, 10, 4, false, nil, "history-top", 1, want{X: 0, Y: 0, OY: 4}},
	{"history bottom", textA, 10, 4, false, s{"history-top"}, "history-bottom", 1, want{X: 0, Y: 3, OY: 0}},
	{"history bottom from elsewhere on the screen", textA, 10, 4, false, s{"cursor-up"}, "history-bottom", 1, want{X: 0, Y: 3, OY: 0}},
	{"previous paragraph", textA, 10, 4, false, nil, "previous-paragraph", 1, want{X: 0, Y: 1, OY: 4}},
	{"previous paragraph twice", textA, 10, 4, false, nil, "previous-paragraph", 2, want{X: 0, Y: 0, OY: 4}},
	{"next paragraph", textA, 10, 4, false, s{"history-top"}, "next-paragraph", 1, want{X: 0, Y: 1, OY: 4}},
	{"next paragraph twice", textA, 10, 4, false, s{"history-top"}, "next-paragraph", 2, want{X: 0, Y: 3, OY: 0}},
	{"scroll up keeps the cursor on its line", textA, 10, 4, false, nil, "scroll-up", 1, want{X: 4, Y: 3, OY: 1}},
	{"scroll up from the top", textA, 10, 4, false, s{"history-top"}, "scroll-up", 1, want{X: 0, Y: 0, OY: 4}},
	{"scroll up with the cursor on the bottom row", textA, 10, 4, false, s{"history-top", "bottom-line", "history-bottom"}, "scroll-up", 1, want{X: 4, Y: 3, OY: 1}},
	{"scroll down", textA, 10, 4, false, s{"history-top"}, "scroll-down", 2, want{X: 0, Y: 0, OY: 2}},
	{"scroll down at the bottom", textA, 10, 4, false, nil, "scroll-down", 1, want{X: 0, Y: 3, OY: 0}},
	{"scroll down with the cursor on the top row", textA, 10, 4, false, s{"history-top", "cursor-right", "cursor-right"}, "scroll-down", 1, want{X: 0, Y: 0, OY: 3}},
	{"scroll middle", textA, 10, 4, false, s{"history-top", "bottom-line"}, "scroll-middle", 1, want{X: 0, Y: 1, OY: 2}},
	{"scroll middle when the history is too short", textA, 10, 4, false, nil, "scroll-middle", 1, want{X: 0, Y: 3, OY: 0}},
	{"cancel", textA, 10, 4, false, nil, "cancel", 1, want{Exit: true}},
	{"page up", textB, 10, 5, false, nil, "page-up", 1, want{X: 5, Y: 4, OY: 3}},
	{"page up twice", textB, 10, 5, false, nil, "page-up", 2, want{X: 0, Y: 4, OY: 6}},
	{"page up clamps at the top", textB, 10, 5, false, nil, "page-up", 20, want{X: 2, Y: 0, OY: 26}},
	{"page up keeps the wanted column", textB, 10, 5, false, s{"cursor-up", "end-of-line"}, "page-up", 1, want{X: 4, Y: 3, OY: 3}},
	{"page down", textB, 10, 5, false, s{"history-top"}, "page-down", 1, want{X: 0, Y: 0, OY: 23}},
	{"page down to the bottom", textB, 10, 5, false, s{"history-top"}, "page-down", 20, want{X: 0, Y: 4, OY: 0}},
	{"half page up", textB, 10, 5, false, nil, "halfpage-up", 1, want{X: 6, Y: 4, OY: 2}},
	{"half page up three times", textB, 10, 5, false, nil, "halfpage-up", 3, want{X: 0, Y: 4, OY: 6}},
	{"half page down", textB, 10, 5, false, s{"history-top"}, "halfpage-down", 1, want{X: 0, Y: 0, OY: 24}},
	{"half page down near the bottom", textB, 10, 5, false, s{"halfpage-up"}, "halfpage-down", 1, want{X: 0, Y: 4, OY: 0}},
	{"page down at the bottom without -e stays", textB, 10, 5, false, nil, "page-down", 1, want{X: 0, Y: 4, OY: 0}},
	{"-e: page down reaching the bottom exits", textB, 10, 5, true, s{"page-up"}, "page-down", 1, want{Exit: true}},
	{"-e: page down short of the bottom", textB, 10, 5, true, s{"page-up", "page-up"}, "page-down", 1, want{X: 5, Y: 4, OY: 3}},
	{"-e: half page down reaching the bottom exits", textB, 10, 5, true, s{"halfpage-up"}, "halfpage-down", 2, want{Exit: true}},
	{"-e: scroll down reaching the bottom exits", textB, 10, 5, true, s{"scroll-up", "scroll-up"}, "scroll-down", 2, want{Exit: true}},
	{"-e: scroll down short of the bottom", textB, 10, 5, true, s{"scroll-up", "scroll-up"}, "scroll-down", 1, want{X: 7, Y: 3, OY: 1}},
	{"-e: scroll down at the bottom exits", textB, 10, 5, true, nil, "scroll-down", 1, want{Exit: true}},
	{"page down and cancel", textB, 10, 5, false, s{"page-up"}, "page-down-and-cancel", 1, want{Exit: true}},
	{"page down and cancel short of the bottom", textB, 10, 5, false, s{"page-up", "page-up"}, "page-down-and-cancel", 1, want{X: 5, Y: 4, OY: 3}},
	{"half page down and cancel", textB, 10, 5, false, s{"halfpage-up"}, "halfpage-down-and-cancel", 1, want{Exit: true}},
	{"scroll down and cancel", textB, 10, 5, false, s{"scroll-up"}, "scroll-down-and-cancel", 1, want{Exit: true}},
	{"scroll down and cancel short of the bottom", textB, 10, 5, false, s{"scroll-up", "scroll-up"}, "scroll-down-and-cancel", 1, want{X: 7, Y: 3, OY: 1}},
	{"scroll up by a count", textB, 10, 5, false, nil, "scroll-up", 7, want{X: 2, Y: 4, OY: 7}},
	{"scroll middle", textB, 10, 5, false, s{"page-up", "top-line"}, "scroll-middle", 1, want{X: 0, Y: 2, OY: 5}},
	{"previous paragraph", textB, 10, 5, false, nil, "previous-paragraph", 2, want{X: 0, Y: 4, OY: 13}},
	{"next paragraph scrolls", textB, 10, 5, false, s{"history-top"}, "next-paragraph", 2, want{X: 0, Y: 4, OY: 20}},
	{"next paragraph to the end", textB, 10, 5, false, s{"history-top"}, "next-paragraph", 20, want{X: 0, Y: 4, OY: 0}},
	{"next word stops at separators", textC, 12, 4, false, s{"history-top"}, "next-word", 1, want{X: 3, Y: 0, OY: 1}},
	{"next word over a run of separators", textC, 12, 4, false, s{"history-top"}, "next-word", 3, want{X: 8, Y: 0, OY: 1}},
	{"next space ignores separators", textC, 12, 4, false, s{"history-top"}, "next-space", 1, want{X: 8, Y: 0, OY: 1}},
	{"next space end", textC, 12, 4, false, s{"history-top"}, "next-space-end", 1, want{X: 6, Y: 0, OY: 1}},
	{"next word end on separators", textC, 12, 4, false, s{"history-top", "next-word"}, "next-word-end", 1, want{X: 6, Y: 0, OY: 1}},
	{"previous word over separators", textC, 12, 4, false, s{"history-top", "end-of-line"}, "previous-word", 2, want{X: 11, Y: 0, OY: 1}},
	{"previous space", textC, 12, 4, false, s{"history-top", "end-of-line"}, "previous-space", 1, want{X: 8, Y: 0, OY: 1}},
	{"next word over wide characters", textC, 12, 4, false, s{"history-top", "cursor-down", "cursor-down"}, "next-word", 1, want{X: 1, Y: 2, OY: 1}},
	{"next space end over wide characters", textC, 12, 4, false, s{"history-top", "cursor-down", "cursor-down"}, "next-space-end", 1, want{X: 2, Y: 2, OY: 1}},
}

// start returns a view of text as tmux enters copy mode after printing it.
func start(text string, w, h int) *View {
	g := newGrid(w, h, strings.TrimSuffix(text, "\n")+"\n")
	used := len(newGrid(w, 0, strings.TrimSuffix(text, "\n")+"\n").lines)
	return New(g, h, 0, min(used, h)-1)
}

func TestCommands(t *testing.T) {
	for _, tc := range copyCases {
		t.Run(tc.name, func(t *testing.T) {
			v := start(tc.text, tc.w, tc.h)
			v.ExitAtBottom = tc.exitE
			for _, c := range tc.setup {
				if r, err := v.Do(c, 1); err != nil || r.Exit {
					t.Fatalf("setup %s: %v %v", c, r, err)
				}
			}
			var r Result
			if tc.cmd != "" {
				var err error
				if r, err = v.Do(tc.cmd, tc.n); err != nil {
					t.Fatal(err)
				}
			}
			if tc.want.Exit {
				if !r.Exit {
					t.Errorf("didn't exit")
				}
				return
			}
			oy, _ := v.Position()
			got := want{X: v.cx, Y: v.cy, OY: oy, Exit: r.Exit}
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Every command is in the table, so each was checked against tmux, except
// those with nothing of tmux's to compare.
func TestEveryCommandChecked(t *testing.T) {
	inTable := map[string]bool{"toggle-position": true, "clear-selection": true}
	for _, tc := range copyCases {
		inTable[tc.cmd] = true
	}
	for _, tc := range selectionCases {
		for _, c := range tc.cmds {
			inTable[strings.Fields(c)[len(strings.Fields(c))-1]] = true
		}
	}
	for _, n := range Commands() {
		if !inTable[n] {
			t.Errorf("%s isn't in the table", n)
		}
	}
}

func TestDo(t *testing.T) {
	v := start(textA, 10, 4)
	if _, err := v.Do("select-word", 1); !errors.Is(err, ErrUnknownCommand) {
		t.Errorf("unknown command: %v", err)
	}
	// Counts below 1 are 1.
	v.Do("cursor-up", 0)
	if v.Cursor() != (Pos{Y: 6, X: 4}) {
		t.Errorf("cursor-up 0: %+v", v.Cursor())
	}
	// A count doesn't repeat a toggle.
	v.Do("toggle-position", 2)
	if !v.HidePosition {
		t.Error("toggle-position 2 toggled twice")
	}
	v.Do("toggle-position", 1)
	if v.HidePosition {
		t.Error("toggle-position didn't toggle back")
	}
	before := v.state()
	if r, err := v.Do("clear-selection", 1); err != nil || r.Exit || v.state() != before || v.HasSelection() {
		t.Errorf("clear-selection: %v %v", r, err)
	}
	if oy, hsize := v.Position(); oy != 0 || hsize != 4 || v.Top() != 4 {
		t.Errorf("position [%d/%d], top %d", oy, hsize, v.Top())
	}
	names := Commands()
	slices.Sort(names)
	if len(names) != len(commands) || names[0] != "append-selection" {
		t.Errorf("Commands() = %v", names)
	}
}

func TestLineHelpers(t *testing.T) {
	g := &testGrid{cols: 6, lines: []Line{
		{Cells: []Cell{{Text: "a", Width: 1}, {Text: " ", Width: 1}, {Text: "", Width: 1}}},
		{Cells: []Cell{{Text: "漢", Width: 2}, {Text: "", Width: 0}, {Text: "　", Width: 2}, {Text: "", Width: 0}, {Text: "b", Width: 1}}},
		{Cells: []Cell{{Text: "x", Width: 1}, {Text: "漢", Width: 2}, {Text: "", Width: 0}}},
		{},
	}}
	v := New(g, 4, 0, 0)
	for _, c := range []struct{ y, length, limit int }{{0, 1, 0}, {1, 5, 4}, {2, 3, 1}, {3, 0, 0}, {9, 0, 0}} {
		if got := v.lineLength(c.y); got != c.length {
			t.Errorf("lineLength(%d) = %d, want %d", c.y, got, c.length)
		}
		if got := v.lineLimit(c.y); got != c.limit {
			t.Errorf("lineLimit(%d) = %d, want %d", c.y, got, c.limit)
		}
	}
	for _, c := range []struct {
		x, y int
		set  string
		want int
	}{
		{0, 0, whitespace, 0}, {1, 0, whitespace, 1}, {2, 0, whitespace, 1}, {5, 0, whitespace, 1},
		{0, 1, whitespace, 0}, {1, 1, whitespace, 0}, {1, 1, DefaultSeparators, 0},
		{2, 1, whitespace, 2}, {3, 1, whitespace, 1}, // a wide space and its padding
		{0, 0, "a", 1}, {0, 0, DefaultSeparators, 0},
	} {
		if got := v.inSet(c.x, c.y, c.set); got != c.want {
			t.Errorf("inSet(%d, %d, %q) = %d, want %d", c.x, c.y, c.set, got, c.want)
		}
	}
}

// After a reflow the view keeps its top row and the cursor its character,
// clamped, with the top moved only to keep the cursor in view.
func TestResize(t *testing.T) {
	g := newGrid(5, 3, textB) // a narrower grid: some lines wrap
	_, rows := g.Size()
	h := rows - 3
	for _, c := range []struct {
		cur        Pos
		top        int
		cx, cy, oy int
	}{
		{Pos{Y: 10, X: 2}, 9, 2, 1, h - 9},           // both kept
		{Pos{Y: 10, X: 2}, 10, 2, 0, h - 10},         // the cursor on the top row
		{Pos{Y: 10, X: 2}, 12, 2, 0, h - 10},         // the cursor above: the top moves up to it
		{Pos{Y: 10, X: 2}, 2, 2, 2, h - 8},           // the cursor below: the top moves down
		{Pos{Y: rows + 5, X: 99}, rows + 9, 5, 2, 0}, // clamped to the grid
		{Pos{Y: -3, X: -1}, -2, 0, 0, h},             // and from below
	} {
		v := start(textB, 10, 5)
		v.Resize(g, 3, c.cur, c.top)
		if v.cx != c.cx || v.cy != c.cy || v.oy != c.oy {
			t.Errorf("Resize to %+v top %d: cursor (%d, %d) oy %d, want (%d, %d) oy %d", c.cur, c.top, v.cx, v.cy, v.oy, c.cx, c.cy, c.oy)
		}
	}
}

// Refresh keeps the top row where it was, or follows the bottom from the
// bottom row (tmux's refresh-now).
func TestRefresh(t *testing.T) {
	more := textB + "added 1\nadded 2\n"
	v := start(textB, 10, 5)
	v.Do("page-up", 1)
	v.Do("cursor-up", 1)
	top, cur := v.Top(), v.Cursor()
	v.Refresh(newGrid(10, 5, more), 5)
	if v.Top() != top || v.Cursor() != cur {
		t.Errorf("scrolled: top %d cursor %+v, want %d %+v", v.Top(), v.Cursor(), top, cur)
	}
	if oy, hsize := v.Position(); hsize != 28 || oy != 5 {
		t.Errorf("scrolled: position [%d/%d]", oy, hsize)
	}

	v = start(textB, 10, 5)
	v.Do("end-of-line", 1)
	v.Refresh(newGrid(10, 5, more), 5)
	if oy, _ := v.Position(); oy != 0 || v.cy != 4 || v.cx != 0 {
		t.Errorf("at the bottom: oy %d cursor (%d, %d)", oy, v.cx, v.cy)
	}

	// A refresh onto less history clamps.
	v = start(textB, 10, 5)
	v.Do("history-top", 1)
	v.Refresh(newGrid(10, 5, "short\n"), 5)
	if oy, hsize := v.Position(); oy != 0 || hsize != 0 || v.cy != 0 {
		t.Errorf("shorter: position [%d/%d], cy %d", oy, hsize, v.cy)
	}
}

// A motion that ends a row above a one-row view (next-word-end stepping
// left off a padding cell onto the row above) scrolls up to it, where
// tmux's acquire_cursor_down would underflow.
func TestAcquireAboveView(t *testing.T) {
	pad := Cell{Width: 0}
	for _, lines := range [][]Line{
		{{Cells: []Cell{{Text: "a", Width: 1}, {Text: "漢", Width: 2}}, Wrapped: true}, {Cells: []Cell{{Text: ".", Width: 1}, pad}, Wrapped: true}},
		{{Cells: []Cell{{Text: "\u3000", Width: 2}, pad}}, {Cells: []Cell{{Text: ".", Width: 1}, pad}, Wrapped: true}, {Cells: []Cell{pad}}},
	} {
		g := &testGrid{cols: 2, lines: lines}
		v := New(g, 1, 0, 0)
		v.oy = 1 // the cursor on the second-last row
		v.Do("next-word-end", 1)
		if v.cy != 0 || v.Cursor().Y < 0 || v.Top() != v.Cursor().Y {
			t.Errorf("%+v: cursor %+v, cy %d, top %d", lines, v.Cursor(), v.cy, v.Top())
		}
	}
}

// randomGrid is a grid of random cells, wide characters, padding (even in
// odd places) and wrap flags.
func randomGrid(rng *rand.Rand, cols, rows int) *testGrid {
	alpha := [][]Cell{{{Text: "a", Width: 1}}, {{Text: "b", Width: 1}}, {{Text: " ", Width: 1}}, {{Text: ".", Width: 1}}, {{Text: "漢", Width: 2}, {Text: "", Width: 0}}, {{Text: "\u3000", Width: 2}, {Text: "", Width: 0}}, {{Text: "", Width: 0}}, {{Text: "", Width: 1}}}
	g := &testGrid{cols: cols}
	for range rows {
		var l Line
		for len(l.Cells) < cols && rng.IntN(6) > 0 {
			l.Cells = append(l.Cells, alpha[rng.IntN(len(alpha))]...)
		}
		l.Cells = l.Cells[:min(len(l.Cells), cols)]
		l.Wrapped = rng.IntN(3) == 0
		g.lines = append(g.lines, l)
	}
	return g
}

// checkBounds fails unless the cursor and the view are inside the grid.
func checkBounds(t *testing.T, v *View, what string) {
	t.Helper()
	oy, hsize := v.Position()
	if v.cy < 0 || v.cy >= v.sy || oy < 0 || oy > hsize || v.cx < 0 || v.cx > v.sx ||
		v.Top() < 0 || v.Cursor().Y < 0 || v.Cursor().Y >= v.rows {
		t.Fatalf("%s: cursor (%d, %d) [%d/%d] in %dx%d (%d rows)", what, v.cx, v.cy, oy, hsize, v.sx, v.sy, v.rows)
	}
}

// Random command sequences, with counts small and huge, resizes and
// refreshes, over texts and random grids of many sizes, keep the cursor
// and the view in bounds after every step.
func TestInvariants(t *testing.T) {
	texts := []string{textA, textB, textC, "", "\n\n\n", "漢漢漢漢漢漢漢漢漢\n a b \n", strings.Repeat("word ", 40) + "\n"}
	names := Commands()
	slices.Sort(names)
	counts := []int{1, 1, 1, 2, 3, 7, 50, 1 << 20, math.MaxInt}
	rng := rand.New(rand.NewPCG(1, 2))
	grid := func(i, w, h int) Grid {
		if i < len(texts) {
			return newGrid(w, h, texts[i])
		}
		return randomGrid(rng, w, h+rng.IntN(12))
	}
	for i := range len(texts) + 6 {
		for w := 1; w <= 13; w += 3 {
			for h := 1; h <= 7; h += 2 {
				v := New(grid(i, w, h), h, rng.IntN(w+1), rng.IntN(h))
				for step := range 300 {
					switch r := rng.IntN(40); {
					case r == 0:
						nw, nh := 1+rng.IntN(13), 1+rng.IntN(7)
						v.Resize(grid(i, nw, nh), nh, Pos{Y: rng.IntN(60) - 5, X: rng.IntN(20) - 3}, rng.IntN(60)-5)
						checkBounds(t, v, fmt.Sprintf("grid %d %dx%d step %d resize", i, w, h, step))
					case r == 1:
						nh := 1 + rng.IntN(7)
						v.Refresh(grid(i, v.sx, nh), nh)
						checkBounds(t, v, fmt.Sprintf("grid %d %dx%d step %d refresh", i, w, h, step))
					case r < 6:
						// The mouse: pointers may be off the view while dragging.
						x, y := rng.IntN(w+6)-3, rng.IntN(h+6)-3
						var what string
						switch rng.IntN(5) {
						case 0:
							what = "start drag"
							v.StartDrag(rng.IntN(w+2)-1, rng.IntN(h+2)-1, x, y)
						case 1:
							what = "drag to"
							v.DragTo(x, y)
						case 2:
							what = "drag scroll"
							v.DragScroll(x, []int{-1, 1}[rng.IntN(2)])
						case 3:
							what = "end drag"
							v.EndDrag()
						default:
							what = "pointer to"
							v.PointerTo(x, y)
						}
						checkBounds(t, v, fmt.Sprintf("grid %d %dx%d step %d %s %d,%d", i, w, h, step, what, x, y))
					default:
						name, n := names[rng.IntN(len(names))], counts[rng.IntN(len(counts))]
						if name == "cancel" {
							continue
						}
						pre := fmt.Sprintf("%+v rect %v sel %+v", v.state(), v.rect, v.sel)
						v.Do(name, n)
						checkBounds(t, v, fmt.Sprintf("grid %d %dx%d step %d %s -N %d (before %s)", i, w, h, step, name, n, pre))
					}
				}
			}
		}
	}
}

// countingGrid counts the rows a View reads.
type countingGrid struct {
	*testGrid
	reads int
}

func (g *countingGrid) Line(y int) Line { g.reads++; return g.testGrid.Line(y) }

// Every command with a huge count on a 100,000-row grid does work bounded
// by the grid, not the count: repeats stop once a step changes nothing.
func TestHugeCounts(t *testing.T) {
	var b strings.Builder
	for i := range 100000 {
		fmt.Fprintf(&b, "w%d x\n", i%10)
	}
	g := &countingGrid{testGrid: newGrid(10, 24, b.String())}
	names := Commands()
	slices.Sort(names)
	for _, name := range names {
		for _, from := range []string{"history-top", "history-bottom", "middle-line"} {
			v := New(g, 24, 0, 23)
			v.Do(from, 1)
			g.reads = 0
			v.Do(name, math.MaxInt)
			// The character motions step once per character (5 a row
			// here) and read a few rows per step.
			if rows := len(g.lines); g.reads > 40*rows {
				t.Errorf("%s -N max from %s read %d rows of %d", name, from, g.reads, rows)
			}
			checkBounds(t, v, name)
		}
	}
}
