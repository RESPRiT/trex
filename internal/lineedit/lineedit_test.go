package lineedit

import (
	"runtime"
	"strings"
	"testing"
)

// edit runs keys on an editor holding text with the cursor at pos (-1
// for the end). A key in quotes ('ab') is inserted text.
func edit(text string, pos int, keys ...string) *Editor {
	e := New(text)
	if pos >= 0 {
		e.pos = pos
	}
	for _, k := range keys {
		if strings.HasPrefix(k, "'") {
			e.Insert(strings.Trim(k, "'"))
			continue
		}
		e.Key(k)
	}
	return e
}

// show renders the line with | at the cursor.
func show(e *Editor) string {
	return strings.Join(e.buf[:e.pos], "") + "|" + strings.Join(e.buf[e.pos:], "")
}

func TestKeys(t *testing.T) {
	for _, tc := range []struct {
		text string
		pos  int
		keys []string
		want string
	}{
		{"", -1, []string{"'abc'"}, "abc|"},
		{"abc", 1, []string{"'X'"}, "aX|bc"},
		{"abc", -1, []string{"Left", "Left"}, "a|bc"},
		{"abc", -1, []string{"C-b", "C-b", "C-b", "C-b"}, "|abc"},
		{"abc", 0, []string{"Right", "C-f", "C-f", "C-f"}, "abc|"},
		{"abc", 2, []string{"Home"}, "|abc"},
		{"abc", 1, []string{"C-a", "C-e"}, "abc|"},
		{"abc", 1, []string{"End"}, "abc|"},
		{"abc", -1, []string{"BSpace"}, "ab|"},
		{"abc", 1, []string{"C-h"}, "|bc"},
		{"abc", 0, []string{"BSpace"}, "|abc"},
		{"abc", 1, []string{"DC"}, "a|c"},
		{"abc", -1, []string{"C-d"}, "abc|"},
		{"abc def", 4, []string{"C-u"}, "|"},
		{"abc def", 4, []string{"C-k"}, "abc |"},
		{"abc def", -1, []string{"C-w"}, "abc |"},
		{"abc def  ", -1, []string{"C-w"}, "abc |"},
		{"foo/bar", -1, []string{"C-w"}, "foo/|"},
		{"foo//", -1, []string{"C-w"}, "foo|"},
		{"abc def", -1, []string{"C-w", "C-a", "C-y"}, "def|abc "},
		{"abc def", -1, []string{"M-b"}, "abc |def"},
		{"abc def", -1, []string{"C-Left", "C-Left"}, "|abc def"},
		{"abc def", 0, []string{"M-f"}, "abc| def"},
		{"abc def", 3, []string{"C-Right"}, "abc def|"},
		{"a.b", 0, []string{"M-f", "M-f"}, "a.|b"},
		{"abc", 1, []string{"C-t"}, "ba|c"},
		{"abc", -1, []string{"C-t"}, "acb|"},
		{"漢字x", 2, []string{"BSpace"}, "漢|x"},
		{"éx", -1, []string{"Left", "Left"}, "|éx"},
	} {
		if got := show(edit(tc.text, tc.pos, tc.keys...)); got != tc.want {
			t.Errorf("%q at %d, %v: %q, want %q", tc.text, tc.pos, tc.keys, got, tc.want)
		}
	}
	if New("").Key("Enter") || New("").Key("x") {
		t.Error("Enter or text taken as an editing key")
	}
}

func TestView(t *testing.T) {
	for _, tc := range []struct {
		text  string
		pos   int
		width int
		want  string
		col   int
	}{
		{"abc", -1, 10, "abc", 3},
		{"abcdef", -1, 4, "def", 3},
		{"abcdef", 1, 4, "abcd", 1},
		{"abcdef", 4, 4, "bcde", 3},
		{"漢字", -1, 10, "漢字", 4},
		{"漢字漢", -1, 4, " 漢", 3},
		{"a\x01", -1, 10, "a\x01", 3},
	} {
		e := New(tc.text)
		if tc.pos >= 0 {
			e.pos = tc.pos
		}
		vis, col := e.View(tc.width)
		if got := strings.Join(vis, ""); got != tc.want || col != tc.col {
			t.Errorf("%q at %d in %d: %q col %d, want %q col %d", tc.text, tc.pos, tc.width, vis, col, tc.want, tc.col)
		}
	}
	if Width("a漢") != 3 {
		t.Errorf("Width(a漢) = %d", Width("a漢"))
	}
}

func TestHistory(t *testing.T) {
	var h History
	h.Limit = 3
	for _, s := range []string{"a", "", "b", "b", "c", "d"} {
		h.Add(s)
	}
	if got := strings.Join(h.Lines(), ","); got != "b,c,d" {
		t.Fatalf("history %q", got)
	}
	idx := 0
	var got []string
	for {
		s, ok := h.Up(&idx)
		if !ok {
			break
		}
		got = append(got, s)
	}
	if strings.Join(got, ",") != "d,c,b" || idx != 3 {
		t.Errorf("up %v, idx %d", got, idx)
	}
	got = nil
	for range 4 {
		got = append(got, h.Down(&idx))
	}
	if strings.Join(got, ",") != "c,d,," || idx != 0 {
		t.Errorf("down %q, idx %d", got, idx)
	}
	var empty History
	if _, ok := empty.Up(&idx); ok || empty.Down(&idx) != "" {
		t.Error("empty history moved")
	}
}

// Characters typed one key at a time join as they would in the text (a
// combining mark onto its letter, a joiner sequence into one), so the
// cursor stays where the drawn text ends.
func TestJoining(t *testing.T) {
	for _, tc := range []struct {
		keys  []string
		chars int
		col   int
	}{
		{[]string{"e", "\u0301"}, 1, 1},
		{[]string{"\u0301"}, 0, 0},           // nothing to attach to: dropped
		{[]string{"a", "\u200b", "b"}, 2, 2}, // a zero-width space joins the a
		{[]string{"👨", "\u200d", "👩"}, 1, 2},
		{[]string{"a", "\u200d"}, 1, 1},
		{[]string{"x", "e", "\u0301", "y"}, 3, 3},
	} {
		e := New("")
		for _, k := range tc.keys {
			e.Insert(k)
		}
		vis, col := e.View(20)
		w := 0
		for _, c := range vis {
			w += CellWidth(c)
		}
		if len(e.buf) != tc.chars || col != tc.col || col != w || e.Cursor() != len(e.buf) {
			t.Errorf("%q: %d characters %q, cursor col %d (drawn %d), want %d chars col %d", tc.keys, len(e.buf), e.buf, col, w, tc.chars, tc.col)
		}
	}
	// Deleting the joiner parts the sequence again.
	e := New("👨\u200d👩")
	e.Key("Left")
	if e.Cursor() != 0 {
		t.Fatalf("cursor %d", e.Cursor())
	}
	e.Set("👨\u200d👩")
	e.pos = 1
	if e.Key("C-h"); e.Text() != "" || e.Cursor() != 0 {
		t.Errorf("after C-h: %q at %d", e.Text(), e.Cursor())
	}
}

// Every control character is a character of its own, even inside a
// cluster, and invalid UTF-8 comes out as U+FFFD, so a character never
// carries a control or a raw byte to the terminal.
func TestGraphemesSanitize(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"a\r\nb", []string{"a", "\r", "\n", "b"}},
		{"\r\ń", []string{"\r", "\n"}}, // the mark has nothing to join
		{"a\xffb", []string{"a", "�", "b"}},
		{"\xff\xfe", []string{"�", "�"}},
		{"é\xff\r\n", []string{"é", "�", "\r", "\n"}},
		{"日\x01", []string{"日", "\x01"}},
	} {
		got := Graphemes(tc.in)
		if strings.Join(got, "|") != strings.Join(tc.want, "|") || len(got) != len(tc.want) {
			t.Errorf("Graphemes(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := Printable("a\xffb\r\n"); got != "a�b^M^J" {
		t.Errorf("Printable = %q", got)
	}
	if got := Width("a\r\nb\xff"); got != 7 {
		t.Errorf("Width = %d, want 7", got)
	}
	e := New("x")
	e.Insert("\xffy")
	if e.Text() != "x�y" || e.Cursor() != 3 {
		t.Errorf("after inserting invalid UTF-8: %q at %d", e.Text(), e.Cursor())
	}
}

// A character carries at most maxCarried code points after its first, so
// a run of zero-width characters costs linear time and a bounded cell.
func TestCarriedBound(t *testing.T) {
	zw := strings.Repeat("​", maxCarried)
	marks := strings.Repeat("́", maxCarried)
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"a" + strings.Repeat("​", 100) + "b", []string{"a" + zw, "b"}},
		{"a" + strings.Repeat("́", 40) + "b", []string{"a" + marks, "b"}},
		{"👨‍👩‍👧‍👦", []string{"👨‍👩‍👧‍👦"}},
	} {
		if got := Graphemes(tc.in); strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("Graphemes(%+q) = %+q, want %+q", tc.in, got, tc.want)
		}
	}
	run := "a" + strings.Repeat("​", 100000)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	n := len(Graphemes(run))
	runtime.ReadMemStats(&after)
	if a := after.TotalAlloc - before.TotalAlloc; n != 1 || a > 64<<10 {
		t.Errorf("a run of 100000 zero-width characters: %d characters, %d bytes allocated", n, a)
	}
}

// Only a cluster of zero-width characters joins the character before it;
// one with visible content gets a cell even if it measures zero wide.
func TestVisibleZeroWidthCluster(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"؀1", []string{"؀1"}},
		{"x؀1", []string{"x", "؀1"}},
		{"؀", nil}, // a lone format character: dropped
		{"a️", []string{"a️"}},
	} {
		if got := Graphemes(tc.in); strings.Join(got, "|") != strings.Join(tc.want, "|") || len(got) != len(tc.want) {
			t.Errorf("Graphemes(%+q) = %+q, want %+q", tc.in, got, tc.want)
		}
	}
	if w := Width("؀1"); w != 1 {
		t.Errorf("Width = %d, want 1", w)
	}
}

// Splitting is stable: an editor set from text with invalid bytes holds
// the characters its own text splits into, at the same widths.
func TestSplitStable(t *testing.T) {
	for _, s := range []string{"é👨\xc3\xc3\xffि", "a\r\n\xff́", "x" + strings.Repeat("́", 30) + "\xff"} {
		e := New(s)
		again := Graphemes(e.Text())
		if strings.Join(e.buf, "|") != strings.Join(again, "|") || len(e.buf) != len(again) {
			t.Errorf("New(%+q): buf %+q, Graphemes(Text()) %+q", s, e.buf, again)
		}
		if w := e.width(0, len(e.buf)); w != Width(e.Text()) {
			t.Errorf("New(%+q): width %d, Width(Text()) %d", s, w, Width(e.Text()))
		}
	}
}
