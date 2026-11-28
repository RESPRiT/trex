package client

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/RESPRiT/trex/internal/copymode"
	"github.com/RESPRiT/trex/internal/render"
)

// sent returns the sequences c sent to the outer terminal.
func sent(c *Client) []string {
	var out []string
	for _, s := range c.r.(*fakeScreen).sent {
		out = append(out, string(s))
	}
	return out
}

func osc52(text string) string {
	seq, err := render.OSC52("", []byte(text))
	if err != nil {
		panic(err)
	}
	return string(seq)
}

// The keys select and copy: v and $ select a line's text, y copies it with
// OSC 52 and leaves; V selects the line with its newline; Enter, C-j and
// A copy too; Escape clears a selection and stays.
func TestCopyModeCopyKeys(t *testing.T) {
	for _, tc := range []struct {
		keys []string
		want []string
		exit bool
	}{
		{[]string{"k", "0", "v", "$", "y"}, []string{osc52("line 029")}, true},
		{[]string{"k", "V", "Enter"}, []string{osc52("line 029\n")}, true},
		{[]string{"k", "k", "0", "Space", "j", "l", "C-j"}, []string{osc52("line 028\nli")}, true},
		{[]string{"k", "0", "v", "l", "A"}, []string{osc52("li")}, true},
		{[]string{"k", "0", "l", "D"}, []string{osc52("ine 029")}, true},
		{[]string{"k", "0", "v", "l", "Escape"}, nil, false},
		{[]string{"k", "0", "v", "l", "M-Escape"}, nil, false}, // two quick Escapes, legacy terminal
		// A rectangle ending past its last row's end keeps the newline.
		{[]string{"k", "0", "v", "C-v", "j", "l", "y"}, []string{osc52("li\n$\n")}, true},
		{[]string{"k", "Enter"}, nil, true}, // no selection, no search: just leaves
		{[]string{"k", "y"}, nil, true},
	} {
		c, _ := copyClient(t)
		press(c, "ctrl+b", "[")
		press(c, tc.keys...)
		if got := sent(c); strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%v: sent %q, want %q", tc.keys, got, tc.want)
		}
		if exited := c.paneModes["b0"] == nil; exited != tc.exit {
			t.Errorf("%v: exited %v", tc.keys, exited)
		}
		if strings.HasSuffix(tc.keys[len(tc.keys)-1], "Escape") && copyModeOf(t, c, "b0").v.HasSelection() {
			t.Errorf("%v: still a selection", tc.keys)
		}
	}
}

// With no selection, a copy copies the highlighted match under the cursor,
// as tmux does.
func TestCopyModeCopyMatchAtCursor(t *testing.T) {
	c, _ := copyClient(t)
	x := c.newCtx(SrcPrompt)
	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b0")
	if err := m.Command(x, "search-backward", []string{"ne 02"}, 1); err != nil {
		t.Fatal(err)
	}
	press(c, "Enter")
	if got := sent(c); len(got) != 1 || got[0] != osc52("ne 02") {
		t.Errorf("sent %q", got)
	}

	// The match is the one under the cursor before the command: here the
	// copy's clear moves the cursor back from a match among the blanks
	// past a line's end onto the line, where there is none.
	c, _ = copyClient(t)
	x = c.newCtx(SrcPrompt)
	press(c, "ctrl+b", "[", "k")
	m = copyModeOf(t, c, "b0")
	if err := m.Command(x, "search-forward-text", []string{"   "}, 1); err != nil {
		t.Fatal(err)
	}
	if m.v.Cursor().X != 8 {
		t.Fatalf("the search found %+v", m.v.Cursor())
	}
	press(c, "Enter")
	if got := sent(c); len(got) != 1 || got[0] != osc52("   ") {
		t.Errorf("a match past the line's end: sent %q", got)
	}
}

// copy-pipe's command is ignored but the copy still goes to the clipboard;
// -C copies nothing; too many arguments is an error.
func TestCopyModeCopyArgs(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []string
		err  string
	}{
		{"send-keys -X copy-pipe-no-clear pbcopy", []string{osc52("l")}, ""},
		{"send-keys -X copy-pipe-no-clear -- 'xclip -i' pfx", []string{osc52("l")}, ""},
		{"send-keys -X copy-selection-no-clear pfx", []string{osc52("l")}, ""},
		{"send-keys -X copy-selection-no-clear -P", []string{osc52("l")}, ""},
		{"send-keys -X copy-selection-no-clear -C", nil, ""},
		{"send-keys -X copy-selection-no-clear a b", nil, "send-keys: copy-selection-no-clear: too many arguments"},
		{"send-keys -X copy-pipe-no-clear a b c", nil, "send-keys: copy-pipe-no-clear: too many arguments"},
		{"send-keys -X copy-selection-no-clear -x", nil, "send-keys: copy-selection-no-clear: unknown flag -x"},
		{"send-keys -X copy-selection-no-clear -- -x", []string{osc52("l")}, ""},
		{"send-keys -X copy-selection-no-clear -C -- -x", nil, ""},
	} {
		c, _ := copyClient(t)
		for _, l := range []string{"copy-mode", "send-keys -X cursor-up", "send-keys -X start-of-line", "send-keys -X begin-selection"} {
			if err := run(t, c, l); err != nil {
				t.Fatal(err)
			}
		}
		err := run(t, c, tc.line)
		if (err == nil) != (tc.err == "") || err != nil && err.Error() != tc.err {
			t.Errorf("%s: %v, want %q", tc.line, err, tc.err)
		}
		if got := sent(c); strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%s: sent %q, want %q", tc.line, got, tc.want)
		}
	}
}

// setClipboard sends data whose OSC 52 payload fits maxOSCPayload, and
// refuses one byte more with the sizes; empty data sends nothing; a write
// error is wrapped; a bad selection parameter is refused.
func TestSetClipboard(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	limit := clipboardLimit("")
	if n := osc52Len("", make([]byte, limit)); n > maxOSCPayload || osc52Len("", make([]byte, limit+3)) <= maxOSCPayload {
		t.Errorf("limit %d makes a payload of %d, max %d", limit, n, maxOSCPayload)
	}
	if limit != 786417 {
		t.Errorf("limit %d", limit)
	}
	if err := c.setClipboard("", make([]byte, limit)); err != nil || len(sent(c)) != 1 {
		t.Errorf("at the limit: %v, sent %d", err, len(sent(c)))
	}
	err := c.setClipboard("", make([]byte, limit+1))
	var tooLarge *ClipboardTooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Size != limit+1 || tooLarge.Limit != limit || len(sent(c)) != 1 {
		t.Errorf("past the limit: %v, sent %d", err, len(sent(c)))
	}
	if err.Error() != "clipboard text too large: 786418 bytes (limit 786417 bytes)" {
		t.Errorf("message %q", err)
	}
	if got := (&ClipboardTooLargeError{Size: 822272, Limit: limit}).Error(); got != "clipboard text too large: 803 KiB (limit 768 KiB)" {
		t.Errorf("message %q", got)
	}
	if got := (&ClipboardTooLargeError{Size: 1572864, Limit: limit}).Error(); got != "clipboard text too large: 1.5 MiB (limit 768 KiB)" {
		t.Errorf("message %q", got)
	}
	if err := c.setClipboard("", nil); err != nil || len(sent(c)) != 1 {
		t.Errorf("empty: %v, sent %d", err, len(sent(c)))
	}
	if err := c.setClipboard("x;", []byte("a")); !errors.Is(err, render.ErrBadSelection) || len(sent(c)) != 1 {
		t.Errorf("bad selection: %v", err)
	}
	broken := errors.New("broken pipe")
	c.r.(*fakeScreen).sendErr = broken
	if err := c.setClipboard("", []byte("a")); !errors.Is(err, broken) {
		t.Errorf("write error: %v", err)
	}
	if c.message != "" {
		t.Errorf("setClipboard flashed %q", c.message)
	}
}

// A copy that is refused, or whose write fails, changes nothing: the
// selection, the cursor, the view and the mode stay, and the command
// fails, so the rest of its list doesn't run; from a key, the status line
// says why, once. One that then works clears or leaves as usual, and
// takes the refusal off the status line.
func TestCopyModeCopyRefused(t *testing.T) {
	old := maxOSCPayload
	defer func() { maxOSCPayload = old }()
	for _, k := range []string{"y", "Enter", "C-j", "A", "D", "send-keys -X copy-selection", "send-keys -X copy-line"} {
		for _, fail := range []string{"too large", "write"} {
			maxOSCPayload = old
			c, _ := copyClient(t)
			if fail == "too large" {
				maxOSCPayload = len("52;;") + 3 // no text at all
			} else {
				c.r.(*fakeScreen).sendErr = errors.New("broken pipe")
			}
			press(c, "ctrl+b", "[", "k", "k", "0", "v", "j", "$")
			m := copyModeOf(t, c, "b0")
			before, sel, top := m.v.Cursor(), m.v.SelectionPoints(), m.v.Top()
			want := "clipboard text too large: "
			if fail == "write" {
				want = "writing the clipboard: broken pipe"
			}
			what := fmt.Sprintf("%s, %s", k, fail)
			if strings.HasPrefix(k, "send-keys") {
				// The command list stops at the failed copy, and only
				// its caller reports the error.
				err := run(t, c, k+" ; send-keys -X cursor-up")
				if err == nil || !strings.HasPrefix(err.Error(), want) || c.message != "" {
					t.Errorf("%s: %v, message %q", what, err, c.message)
				}
			} else {
				press(c, k)
				if !strings.HasPrefix(c.message, want) {
					t.Errorf("%s: message %q", what, c.message)
				}
			}
			if c.paneModes["b0"] != m {
				t.Fatalf("%s: left copy mode", what)
			}
			if m.v.Cursor() != before || m.v.Top() != top || fmt.Sprint(m.v.SelectionPoints()) != fmt.Sprint(sel) {
				t.Errorf("%s: cursor %+v top %d selection %v, was %+v %d %v", what, m.v.Cursor(), m.v.Top(), m.v.SelectionPoints(), before, top, sel)
			}
			if len(sent(c)) != 0 {
				t.Errorf("%s: sent %d", what, len(sent(c)))
			}
			if inv := c.r.(*fakeScreen).invalidated; (inv > 0) != (fail == "write") {
				t.Errorf("%s: %d invalidations", what, inv)
			}
			// With the cause gone, the same key copies.
			maxOSCPayload, c.r.(*fakeScreen).sendErr = old, nil
			if strings.HasPrefix(k, "send-keys") {
				run(t, c, k)
			} else {
				press(c, k)
			}
			if len(sent(c)) != 1 || c.message != "" {
				t.Errorf("%s: then sent %d, message %q", what, len(sent(c)), c.message)
			}
		}
	}
}

// selectedCells returns the frame cells of b0 drawn with the selection's
// style, as "x,y" in the pane.
func selectedCells(t *testing.T, c *Client) []string {
	t.Helper()
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	r := c.lay.Panes[0].Rect
	var out []string
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			if f.At(x, y).Style == styleSelection && f.At(x, y).Width != 0 {
				out = append(out, fmt.Sprintf("%d,%d", x-r.X, y-r.Y))
			}
		}
	}
	return out
}

// The selection is drawn in mode-style over everything else, search
// matches included, in both draw paths: a rect as large as the copy, and
// one smaller (drawWindow).
func TestCopyModeSelectionDrawn(t *testing.T) {
	c, _ := copyClient(t)
	x := c.newCtx(SrcPrompt)
	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b0")
	if err := m.Command(x, "search-backward", []string{"029"}, 1); err != nil {
		t.Fatal(err)
	}
	// From "line 028"'s 'n' to "line 029"'s 'l', with the match 029 not
	// selected and the cursor's cell selected.
	press(c, "P") // the position is drawn in the same style
	press(c, "k", "0", "l", "l", "v", "j", "0")
	got := strings.Join(selectedCells(t, c), " ")
	r := c.lay.Panes[0].Rect
	if r.W < m.grid.sx || r.H < m.grid.sy || m.scratch != nil {
		t.Fatalf("the first half should draw the rect directly: %dx%d for %dx%d, scratch %v", r.W, r.H, m.grid.sx, m.grid.sy, m.scratch != nil)
	}
	var want []string
	for xx := 2; xx < 20 && xx < r.W; xx++ {
		want = append(want, fmt.Sprintf("%d,2", xx))
	}
	want = append(want, "0,3")
	if got != strings.Join(want, " ") {
		t.Errorf("selected %s, want %s", got, strings.Join(want, " "))
	}

	// The smaller rect: the pane half as wide.
	c.lay.Panes[0].Rect.W = 10
	got = strings.Join(selectedCells(t, c), " ")
	if m.scratch == nil {
		t.Error("the smaller rect wasn't drawn through drawWindow")
	}
	if !strings.HasPrefix(got, "2,") || !strings.HasSuffix(got, "9,2 0,3") {
		t.Errorf("in a smaller rect, selected %s", got)
	}
}

// copyText is what copy-selection-no-clear would copy now.
func copyText(t *testing.T, c *Client, m *copyMode) string {
	t.Helper()
	saved := m.v.Save()
	r, err := m.v.Do("copy-selection-no-clear", 1)
	if err != nil {
		t.Fatal(err)
	}
	m.v.Restore(saved)
	return string(r.Text)
}

// resizePane resizes b0's pane and draws, as a resize from Rex does.
func resizePane(t *testing.T, c *Client, cols, rows int) {
	t.Helper()
	c.panes["b0"].p.Feed(fmt.Appendf(nil, resizeMsg, cols, rows))
	if _, err := c.frame(); err != nil {
		t.Fatal(err)
	}
}

// A resize that reflows the copy keeps the selection on the same text,
// with a position past a line's end still past it: the copy and the
// highlight are the same before and after a round trip, and the copy the
// same at each width. Without the tracking (positions clamped onto the
// last character) the copied text changes.
func TestCopyModeSelectionReflow(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cols   int
		lines  []string
		anchor copymode.Pos
		end    copymode.Pos
		widths []int
		want   string
	}{
		{"one past a line's text", 10, []string{"abcdefgh", "xyz"}, copymode.Pos{Y: 0, X: 8}, copymode.Pos{Y: 1, X: 1}, []int{5, 10}, "\nxy"},
		{"one past a full row, widened", 6, []string{"abcdef", "xyz"}, copymode.Pos{Y: 0, X: 6}, copymode.Pos{Y: 1, X: 1}, []int{9, 6}, "\nxy"},
		{"a wrapped line, narrowed and back", 10, []string{"abcdefghij", "klm"}, copymode.Pos{Y: 0, X: 2}, copymode.Pos{Y: 1, X: 1}, []int{4, 10}, "cdefghij\nkl"},
		{"one past a full row whose row moves", 6, []string{"123456789", "abcdef", "xyz"}, copymode.Pos{Y: 2, X: 6}, copymode.Pos{Y: 3, X: 1}, []int{9, 6}, "\nxy"},
		// The end on a wide character that a narrower pane moves to the
		// next row, leaving a spacer behind.
		{"a wide character at a wrap", 9, []string{"ab漢x"}, copymode.Pos{Y: 0, X: 0}, copymode.Pos{Y: 0, X: 2}, []int{3, 9}, "ab漢"},
		{"a wide character at a row start, round trip", 3, []string{"ab三c"}, copymode.Pos{Y: 1, X: 0}, copymode.Pos{Y: 1, X: 0}, []int{13, 3}, "三"},
		// A blank that ends a wrapped row is text, not past its end.
		{"a space at a wrap", 6, []string{"abcdef ghi"}, copymode.Pos{Y: 0, X: 0}, copymode.Pos{Y: 1, X: 0}, []int{7, 6}, "abcdef "},
		{"a space ending a wrapped row", 6, []string{"abcde fgh"}, copymode.Pos{Y: 0, X: 0}, copymode.Pos{Y: 0, X: 5}, []int{5}, "abcde "},
	} {
		c, _ := testClient(t, "ctrl+b")
		addDrawer(t, c)
		c.panes["b0"] = &paneState{p: sizedPane(t, "b0", tc.cols, 5, tc.lines...)}
		press(c, "ctrl+b", "[")
		m := copyModeOf(t, c, "b0")
		press(c, "P")
		m.v.MoveTo(copymode.Pos{Y: m.v.Top() + tc.anchor.Y, X: tc.anchor.X})
		press(c, "Space")
		m.v.MoveTo(copymode.Pos{Y: m.v.Top() + tc.end.Y, X: tc.end.X})
		if got := copyText(t, c, m); got != tc.want {
			t.Fatalf("%s: before, copied %q, want %q", tc.name, got, tc.want)
		}
		cellsBefore := strings.Join(selectedCells(t, c), " ")
		curBefore := m.v.Cursor()
		for _, w := range tc.widths {
			resizePane(t, c, w, 5)
			if !m.v.HasSelection() {
				t.Fatalf("%s: the resize to %d cleared the selection", tc.name, w)
			}
			if got := copyText(t, c, m); got != tc.want {
				t.Errorf("%s: at %d columns, copied %q, want %q", tc.name, w, got, tc.want)
			}
			for _, p := range append(m.v.SelectionPoints()[:2], m.v.Cursor()) {
				if p.X < m.grid.sx {
					if cl := m.grid.Line(p.Y).Cells; p.X < len(cl) && (cl[p.X].Spacer || cl[p.X].Width == 0) {
						t.Errorf("%s: at %d columns, a point rests on a spacer at %+v", tc.name, w, p)
					}
				}
			}
		}
		if tc.widths[len(tc.widths)-1] != tc.cols {
			continue
		}
		if got := strings.Join(selectedCells(t, c), " "); got != cellsBefore {
			t.Errorf("%s: highlight after the round trip\n %s\nwas\n %s", tc.name, got, cellsBefore)
		}
		if m.v.Cursor() != curBefore || m.v.Cursor().X >= m.grid.sx {
			t.Errorf("%s: cursor after the round trip %+v, was %+v", tc.name, m.v.Cursor(), curBefore)
		}
	}
}

// The cursor alone goes through a reflow as a selection's end does: one
// past a line's text stays one past it, and on a blank that ends a
// wrapped row stays on it.
func TestCopyModeCursorReflow(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cols   int
		lines  []string
		at     copymode.Pos
		widths []int
		mid    copymode.Pos // where it is after the first resize
	}{
		{"one past a line's text", 10, []string{"abcdefgh", "xyz"}, copymode.Pos{Y: 0, X: 8}, []int{5, 10}, copymode.Pos{Y: 1, X: 3}},
		{"on a space at a wrap", 6, []string{"abcdef ghi"}, copymode.Pos{Y: 1, X: 0}, []int{7, 6}, copymode.Pos{Y: 0, X: 6}},
	} {
		c, _ := testClient(t, "ctrl+b")
		addDrawer(t, c)
		c.panes["b0"] = &paneState{p: sizedPane(t, "b0", tc.cols, 5, tc.lines...)}
		press(c, "ctrl+b", "[")
		m := copyModeOf(t, c, "b0")
		first := m.v.Top()
		for first > 0 && m.grid.Line(first).Cells[0].Text != tc.lines[0][:1] {
			first--
		}
		m.v.MoveTo(copymode.Pos{Y: first + tc.at.Y, X: tc.at.X})
		for i, w := range tc.widths {
			resizePane(t, c, w, 5)
			first := 0
			for first < m.grid.rows && (len(m.grid.Line(first).Cells) == 0 || m.grid.Line(first).Cells[0].Text != tc.lines[0][:1]) {
				first++
			}
			want := tc.at
			if i == 0 {
				want = tc.mid
			}
			if got := m.v.Cursor(); got != (copymode.Pos{Y: first + want.Y, X: want.X}) {
				t.Errorf("%s: at %d columns, cursor %+v, want %+v", tc.name, w, got, copymode.Pos{Y: first + want.Y, X: want.X})
			}
		}
	}
}

// After a reflow the highlight covers the reflowed text: at 5 columns the
// anchor one past "abcdefgh" is one past "fgh".
func TestCopyModeSelectionReflowHighlight(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	c.panes["b0"] = &paneState{p: sizedPane(t, "b0", 10, 5, "abcdefgh", "xyz")}
	press(c, "ctrl+b", "[", "P")
	m := copyModeOf(t, c, "b0")
	m.v.MoveTo(copymode.Pos{Y: m.v.Top(), X: 8})
	press(c, "Space")
	m.v.MoveTo(copymode.Pos{Y: m.v.Top() + 1, X: 1})
	resizePane(t, c, 5, 5)
	top := m.v.Top()
	start := m.v.SelectionPoints()[0]
	if start.X != 3 || m.grid.Line(start.Y).Cells[0].Text != "f" {
		t.Fatalf("anchor at %+v", start)
	}
	y := start.Y - top
	want := fmt.Sprintf("3,%d 4,%d 0,%d 1,%d", y, y, y+1, y+1)
	if got := strings.Join(selectedCells(t, c), " "); got != want {
		t.Errorf("highlight %s, want %s", got, want)
	}
}

// refresh-now clears the selection.
func TestCopyModeSelectionRefresh(t *testing.T) {
	c, _ := copyClient(t)
	press(c, "ctrl+b", "[", "k", "v", "k", "r")
	if copyModeOf(t, c, "b0").v.HasSelection() {
		t.Error("refresh-now kept the selection")
	}
}

// A copy of the whole 96,000-row history completes, is refused at the
// default limit and sent above it, and leaves the clone compressed again;
// drawing a whole-view selection reads no rows.
func TestCopyModeCopyWholeHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 100,000-row terminal")
	}
	c, _ := bigClient(t)
	x := c.newCtx(SrcPrompt)
	if err := run(t, c, "copy-mode"); err != nil {
		t.Fatal(err)
	}
	m := copyModeOf(t, c, "b0")
	resident := func() uint64 {
		mu, err := m.term.MemoryUsage()
		if err != nil {
			t.Fatal(err)
		}
		return mu.Total().ResidentBytes
	}
	entry := resident()
	for _, cmd := range []string{"history-top", "begin-selection", "history-bottom"} {
		if err := m.Command(x, cmd, nil, 1); err != nil {
			t.Fatal(err)
		}
	}
	rows := m.grid.rows

	// Drawing a selection over the whole view reads no rows.
	m.recompress()
	touched, read := m.grid.touched, m.grid.read
	if _, err := c.frame(); err != nil {
		t.Fatal(err)
	}
	if m.grid.touched != touched || m.grid.read != read {
		t.Errorf("drawing the selection read rows: touched %d -> %d, read %d -> %d", touched, m.grid.touched, read, m.grid.read)
	}
	if r, ok := m.v.Selection(); !ok || r.SY != 0 || r.EY != m.grid.sy-1 {
		t.Errorf("selection in view %+v %v", r, ok)
	}

	t0 := time.Now()
	err := m.Command(x, "copy-selection-no-clear", nil, 1)
	took := time.Since(t0)
	if err == nil || err.Error() != "clipboard text too large: 2.5 MiB (limit 768 KiB)" {
		t.Errorf("copy: %v", err)
	}
	after := resident()
	t.Logf("copy of %d rows: %v; clone resident %d on entry, %d after", rows, took, entry, after)
	if len(sent(c)) != 0 || c.message != "" || !m.v.HasSelection() {
		t.Errorf("sent %d, message %q, selection %v", len(sent(c)), c.message, m.v.HasSelection())
	}
	if m.grid.scans > 1 || m.grid.read > scanAfter+m.grid.sy {
		t.Errorf("%d text passes, %d rows read cell by cell", m.grid.scans, m.grid.read)
	}
	if after > 2*entry+1<<20 {
		t.Errorf("clone resident %d after the copy, %d on entry", after, entry)
	}

	old := maxOSCPayload
	maxOSCPayload = math.MaxInt
	defer func() { maxOSCPayload = old }()
	if err := m.Command(x, "copy-selection-and-cancel", nil, 1); err != nil {
		t.Fatal(err)
	}
	got := sent(c)
	if len(got) != 1 {
		t.Fatalf("sent %d sequences", len(got))
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(got[0], "\x1b]52;;"), "\a"))
	if err != nil {
		t.Fatal(err)
	}
	// The last row is empty, so the copy ends with its newline.
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != rows || !strings.HasSuffix(lines[0], " some text here") || c.paneModes["b0"] != nil {
		t.Errorf("copied %d lines of %d rows, first %q", len(lines), rows, lines[0])
	}
}

// The copies with the largest count, over a selection of the whole
// history, do bounded work like every other command (see
// TestCopyModeHugeCounts, which runs them without a selection).
func TestCopyModeCopyHugeCounts(t *testing.T) {
	c, _ := historyClient(t, 2000)
	x := c.newCtx(SrcPrompt)
	for _, name := range copymode.Commands() {
		if isCopy, _ := copymode.CopyCommand(name); !isCopy && name != "select-line" && name != "other-end" {
			continue
		}
		for _, from := range [][2]string{{"history-top", "history-bottom"}, {"history-bottom", "history-top"}} {
			if err := run(t, c, "copy-mode"); err != nil {
				t.Fatal(err)
			}
			m := copyModeOf(t, c, "b0")
			for _, cmd := range []string{from[0], "begin-selection", from[1]} {
				if err := m.Command(x, cmd, nil, 1); err != nil {
					t.Fatal(err)
				}
			}
			c.r.(*fakeScreen).sent = nil
			if err := m.Command(x, name, nil, math.MaxInt); err != nil {
				t.Fatalf("%s -N max: %v", name, err)
			}
			if m.grid.scans > 1 || m.grid.read > scanAfter+m.grid.sy {
				t.Errorf("%s -N max from %s: %d text passes, %d rows read cell by cell", name, from[0], m.grid.scans, m.grid.read)
			}
			if strings.HasPrefix(name, "copy-selection") || name == "copy-pipe" || name == "copy-pipe-and-cancel" {
				if got := sent(c); len(got) != 1 || len(got[0]) < 2000*20 {
					t.Errorf("%s -N max from %s: sent %d sequences", name, from[0], len(got))
				}
			}
			if c.paneModes["b0"] == m {
				c.exitPaneMode("b0")
			}
		}
	}
}

// A wide character that didn't fit at the end of a row leaves a spacer
// there, which isn't copied, and the wrapped row has no line end.
func TestCopyModeCopySpacer(t *testing.T) {
	for _, tc := range []struct {
		end  copymode.Pos
		want string
	}{{copymode.Pos{Y: 1, X: 0}, "abcde漢"}, {copymode.Pos{Y: 0, X: 4}, "abcde"}} {
		c, _ := testClient(t, "ctrl+b")
		addDrawer(t, c)
		c.panes["b0"] = &paneState{p: sizedPane(t, "b0", 6, 5, "abcde漢fg")}
		press(c, "ctrl+b", "[")
		m := copyModeOf(t, c, "b0")
		top := m.v.Top()
		for top > 0 && m.grid.Line(top).Cells[0].Text != "a" {
			top--
		}
		m.v.MoveTo(copymode.Pos{Y: top})
		press(c, "Space")
		m.v.MoveTo(copymode.Pos{Y: top + tc.end.Y, X: tc.end.X})
		if got := copyText(t, c, m); got != tc.want {
			t.Errorf("to %+v: copied %q, want %q", tc.end, got, tc.want)
		}
	}
}

// A change of the pane's width clears a rectangle selection; a change of
// its height keeps it.
func TestCopyModeRectangleResize(t *testing.T) {
	for _, tc := range []struct {
		cols, rows int
		kept       bool
	}{{12, 5, false}, {20, 4, true}} {
		c, _ := copyClient(t)
		press(c, "ctrl+b", "[", "k", "k", "0", "v", "C-v", "j", "l")
		m := copyModeOf(t, c, "b0")
		resizePane(t, c, tc.cols, tc.rows)
		if m.v.HasSelection() != tc.kept {
			t.Errorf("to %dx%d: selection %v", tc.cols, tc.rows, m.v.HasSelection())
		}
	}
}

// Where a wide character wrapped, trex copies the line without the blank
// it left (tmux copies "abcdefghi 漢字xyz", and "i\n" for the i alone).
func TestCopyModeCopyWideWrap(t *testing.T) {
	for _, tc := range []struct {
		from, to copymode.Pos
		want     string
	}{{copymode.Pos{}, copymode.Pos{Y: 1, X: 6}, "abcdefghi漢字xyz"}, {copymode.Pos{X: 8}, copymode.Pos{X: 8}, "i"}} {
		c, _ := testClient(t, "ctrl+b")
		addDrawer(t, c)
		c.panes["b0"] = &paneState{p: sizedPane(t, "b0", 10, 5, "abcdefghi漢字xyz")}
		press(c, "ctrl+b", "[")
		m := copyModeOf(t, c, "b0")
		top := m.v.Top()
		for top > 0 && m.grid.Line(top).Cells[0].Text != "a" {
			top--
		}
		m.v.MoveTo(copymode.Pos{Y: top + tc.from.Y, X: tc.from.X})
		press(c, "Space")
		m.v.MoveTo(copymode.Pos{Y: top + tc.to.Y, X: tc.to.X})
		if got := copyText(t, c, m); got != tc.want {
			t.Errorf("copied %q, want %q", got, tc.want)
		}
	}
}

// A copy when the terminal has gone (a hangup) is refused like a failed
// write: nothing panics and the selection stays.
func TestCopyModeCopyTerminalGone(t *testing.T) {
	c, _ := copyClient(t)
	press(c, "ctrl+b", "[", "k", "0", "v", "$")
	scr := &failScreen{}
	c.r = scr
	m := copyModeOf(t, c, "b0")
	sel := fmt.Sprint(m.v.SelectionPoints())
	press(c, "y")
	if scr.sends != 1 || c.paneModes["b0"] != m || fmt.Sprint(m.v.SelectionPoints()) != sel {
		t.Errorf("%d sends, mode %v, selection %v (was %s)", scr.sends, c.paneModes["b0"] == m, m.v.SelectionPoints(), sel)
	}
	if !strings.HasPrefix(c.message, "writing the clipboard: ") {
		t.Errorf("message %q", c.message)
	}
}

// Once the loop has ended, nothing copies: cleanup closes the copy mode,
// which then ignores commands, and a command list waiting on a prompt
// isn't resumed (its resume checks quit), so no Send can follow the
// terminal's restore.
func TestCopyModeNoCopyAfterCleanup(t *testing.T) {
	c, _ := copyClient(t)
	press(c, "ctrl+b", "[", "k", "0", "v", "$")
	m := copyModeOf(t, c, "b0")
	// A list suspended on a prompt, with a copy after it.
	if err := run(t, c, `command-prompt "send -X cursor-up" ; send-keys -X copy-selection`); err != nil {
		t.Fatal(err)
	}
	c.quit = errDetached
	c.cleanup()
	pump(c)
	if err := m.Command(c.newCtx(SrcPrompt), "copy-selection", nil, 1); err != nil {
		t.Fatal(err)
	}
	if got := sent(c); len(got) != 0 {
		t.Errorf("sent %q after cleanup", got)
	}
}
