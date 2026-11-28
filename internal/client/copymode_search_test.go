package client

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/copymode"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
)

// blank reports whether row y has no characters, as copy mode decides it:
// from the text when RowText knows, else from the cells.
func blank(g *termGrid, y int) bool {
	if text, ok := g.RowText(y); ok {
		return len(text) == 0
	}
	for _, c := range g.Line(y).Cells {
		if c.Width == 0 || (c.Text != "" && c.Text != " ") {
			return false
		}
	}
	return true
}

// RowWrapped agrees with the cells' wrap flag, cached or not.
func TestTermGridRowWrapped(t *testing.T) {
	term, err := libghostty.NewTerminal(libghostty.WithSize(10, 4), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.VTWrite([]byte("abc\r\nwrapwrapwrapwrap\r\n123456789漢z\r\nend"))
	g, cells := newTermGrid(term), newTermGrid(term)
	wrapped := 0
	for y := -1; y <= cells.rows; y++ {
		want := cells.Line(y).Wrapped
		if want {
			wrapped++
		}
		if got := g.RowWrapped(y); got != want {
			t.Errorf("row %d: RowWrapped %v, cells %v", y, got, want)
		}
		g.Line(y)
		if got := g.RowWrapped(y); got != want {
			t.Errorf("row %d cached: RowWrapped %v, cells %v", y, got, want)
		}
	}
	if wrapped != 2 {
		t.Errorf("%d wrapped rows", wrapped)
	}
}

// searchPane builds a ready 20x5 pane that printed lines.
func searchPane(t *testing.T, block string, lines ...string) *pane.Pane {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(20, 5), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	src.VTWrite([]byte(strings.Join(lines, "\r\n") + "\r\n$ "))
	snap, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	p, err := pane.New(block, 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if err := p.Feed(append(snap, fmt.Sprintf(resizeMsg, 20, 5)...)); err != nil || !p.Ready() {
		t.Fatalf("pane not ready: %v", err)
	}
	return p
}

// waitCount pumps the loop until the copy mode's count arrives, and fails
// if it doesn't.
func waitCount(t *testing.T, c *Client, m *copyMode) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for m.count < 0 && time.Now().Before(deadline) {
		pump(c)
		time.Sleep(time.Millisecond)
	}
	if m.count < 0 {
		t.Fatal("no count arrived")
	}
}

// matchStyles returns, for each of b0's rows in the frame, a string with
// c for the current match's cells, m for the other matches', . otherwise.
func matchStyles(t *testing.T, c *Client) []string {
	t.Helper()
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	r := c.lay.Panes[0].Rect
	var rows []string
	for y := r.Y; y < r.Y+r.H; y++ {
		var b strings.Builder
		for x := r.X; x < r.X+r.W; x++ {
			switch f.At(x, y).Style {
			case styleCurrentMatch:
				b.WriteByte('c')
			case styleMatch:
				b.WriteByte('m')
			default:
				b.WriteByte('.')
			}
		}
		rows = append(rows, strings.TrimRight(b.String(), "."))
	}
	return rows
}

func searchClient(t *testing.T, lines ...string) (*Client, *copyMode) {
	t.Helper()
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	c.panes["b0"] = &paneState{p: searchPane(t, "b0", lines...)}
	press(c, "ctrl+b", "[")
	return c, copyModeOf(t, c, "b0")
}

// / opens the search prompt on the pane's last row; Enter searches down,
// highlighting the matches in view and the current one, and the count
// arrives in the position indicator; n and N repeat it.
func TestCopyModeSearchPrompt(t *testing.T) {
	c, m := searchClient(t, "it's foo", "bar foo", "it's", "baz")
	press(c, "g")
	press(c, "/")
	p, ok := c.overlay.(*Prompt)
	if !ok {
		t.Fatalf("overlay %#v", c.overlay)
	}
	if p.opts.Pane != "b0" || p.opts.Type != "search" {
		t.Errorf("prompt options %+v", p.opts)
	}
	f, _ := c.frame()
	r := c.lay.Panes[0].Rect
	var row strings.Builder
	for x := r.X; x < r.X+r.W; x++ {
		row.WriteString(f.At(x, r.Y+r.H-1).Text)
	}
	if !strings.HasPrefix(row.String(), "(search down) ") || f.Cursor != (render.Cursor{X: r.X + 14, Y: r.Y + r.H - 1, Visible: true}) {
		t.Errorf("prompt row %q, cursor %+v", row.String(), f.Cursor)
	}
	typeText(c, "it's")
	press(c, "Enter")
	if c.overlay != nil {
		t.Fatal("prompt still open")
	}
	if cur := m.v.Cursor(); cur.X != 0 || cur.Y != 2 {
		t.Errorf("cursor %+v after /it's", cur)
	}
	waitCount(t, c, m)
	if m.count != 2 || m.searchStatus() != " (2 results)" {
		t.Errorf("count %d, status %q", m.count, m.searchStatus())
	}
	// The indicator covers the end of the top row.
	if got := matchStyles(t, c); !strings.HasPrefix(got[0], "mmm") || got[2] != "cccc" || got[1] != "" {
		t.Errorf("highlights %q", got)
	}
	rows, _ := paneRows(t, c)
	if !strings.HasSuffix(rows[0], "[0/0] (2 results)") {
		t.Errorf("indicator row %q", rows[0])
	}
	press(c, "n")
	if cur := m.v.Cursor(); cur.Y != 0 {
		t.Errorf("n went to %+v", cur)
	}
	press(c, "N")
	if cur := m.v.Cursor(); cur.Y != 2 {
		t.Errorf("N went to %+v", cur)
	}
	// Motions keep the highlights; Escape (clear-selection) clears them
	// and the count, and n then finds the next match without a count.
	press(c, "j")
	if !m.search.Marking {
		t.Error("j cleared the highlights")
	}
	press(c, "Escape")
	if m.search.Marking || m.count != -1 || matchStyles(t, c)[0] != "" {
		t.Errorf("Escape left marking %v, count %d", m.search.Marking, m.count)
	}
	press(c, "n")
	pump(c)
	if !m.search.Marking || m.count != -1 {
		t.Errorf("n after clearing: marking %v, count %d", m.search.Marking, m.count)
	}
	// ? searches up, and history recalls the last search.
	press(c, "?")
	press(c, "Up")
	if got := c.overlay.(*Prompt).Text(); got != "it's" {
		t.Errorf("history recalled %q", got)
	}
	press(c, "C-u")
	typeText(c, "ba")
	press(c, "Enter")
	// Up from the top wraps to the bottom.
	if cur := m.v.Cursor(); cur.Y != 3 {
		t.Errorf("?ba went to %+v", cur)
	}
}

// Escape in the prompt cancels without searching; an invalid regex says
// so; a search with no match leaves the cursor.
func TestCopyModeSearchErrors(t *testing.T) {
	c, m := searchClient(t, "one", "two")
	press(c, "g")
	before := m.v.Cursor()
	press(c, "/")
	typeText(c, "two")
	press(c, "Escape")
	if c.overlay != nil || m.v.Cursor() != before || m.search.Query != nil {
		t.Errorf("Escape searched: %+v", m.v.Cursor())
	}
	press(c, "/")
	typeText(c, "(")
	press(c, "Enter")
	if !strings.HasPrefix(c.message, "invalid regex: ") {
		t.Errorf("message %q", c.message)
	}
	if err := run(t, c, "send -X search-forward zzz"); err != nil || m.v.Cursor() != before {
		t.Errorf("no match: %v, cursor %+v", err, m.v.Cursor())
	}
}

// refresh-now replaces the search text (made again for the count), a
// resize drops it until resizing settles, and both keep the search and
// its highlights; closing the mode drops the text and stops a count in
// progress.
func TestCopyModeSearchText(t *testing.T) {
	c, m := searchClient(t, "foo", "bar", "foo")
	if err := run(t, c, "send -X search-backward foo"); err != nil {
		t.Fatal(err)
	}
	if m.text == nil || !m.search.Marking {
		t.Fatal("no text or highlights after a search")
	}
	first := m.text
	if err := run(t, c, "send -X refresh-now"); err != nil {
		t.Fatal(err)
	}
	if m.text == nil || m.text == first || !m.search.Marking {
		t.Errorf("refresh-now: text replaced %v, marking %v", m.text != first, m.search.Marking)
	}
	if got := matchStyles(t, c); !strings.Contains(strings.Join(got, ","), "ccc") {
		t.Errorf("highlights after refresh %q", got)
	}
	c.pane("b0").Feed(fmt.Appendf(nil, resizeMsg, 30, 6))
	c.frame()
	// The whole text waits for resizing to settle (TestCopyModeRecountDebounced).
	if m.grid.sx != 30 || m.text != nil {
		t.Errorf("after resize: %d columns, text %v", m.grid.sx, m.text != nil)
	}
	if err := run(t, c, "send -X search-again"); err != nil {
		t.Errorf("search after resize: %v", err)
	}
	gen := m.countGen
	press(c, "q")
	if m.text != nil || m.countGen == gen {
		t.Error("close kept the text or the count")
	}
}

// The first search over a 100,000-row history makes one text pass and
// stays bounded; n reuses the text. The copy is compressed again after,
// and the count arrives.
func TestCopyModeSearchLargeHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 100,000-row terminal")
	}
	// The budget is tested through its clock seam (copymode's
	// TestSearchBudget); here, under -race, a full scan can exceed it.
	old := copymode.SearchBudget
	copymode.SearchBudget = time.Minute
	defer func() { copymode.SearchBudget = old }()
	c, _ := bigClient(t)
	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b0")
	resident := func() uint64 {
		mu, err := m.term.MemoryUsage()
		if err != nil {
			t.Fatal(err)
		}
		return mu.Total().ResidentBytes
	}
	entry := resident()
	t0 := time.Now()
	if err := run(t, c, "send -X search-backward 'line 0500[0-9]0 '"); err != nil {
		t.Fatal(err)
	}
	first := time.Since(t0)
	afterFirst := resident()
	t0 = time.Now()
	if err := run(t, c, "send -X search-again"); err != nil {
		t.Fatal(err)
	}
	again := time.Since(t0)
	t0 = time.Now()
	if err := run(t, c, "send -X search-forward '(?:ERROR|zzz)[0-9]+'"); err != nil {
		t.Fatal(err)
	}
	noMatch := time.Since(t0)
	t.Logf("first search %v, n %v, a regex with no match %v; clone %d bytes on entry, %d after; text %d bytes",
		first, again, noMatch, entry, afterFirst, m.text.Size())
	if m.grid.scans != 1 || m.grid.read > scanAfter {
		t.Errorf("%d text passes, %d rows read by cells", m.grid.scans, m.grid.read)
	}
	if afterFirst > 2*entry+1<<20 {
		t.Errorf("clone resident %d after the search, %d on entry", afterFirst, entry)
	}
	run(t, c, "send -X search-backward 'line 0999'")
	waitCount(t, c, m)
	if m.count != 100 || m.partial {
		t.Errorf("count %d partial %v", m.count, m.partial)
	}
	if cur := m.v.Cursor(); m.term != nil && cur.X != 0 {
		t.Errorf("cursor %+v", cur)
	}
}

// Rows that aren't ASCII map matches to cells by walking the cells, so a
// wrong padding estimate only affects matches at the end of the row.
func TestSearchTextWideRows(t *testing.T) {
	c, m := searchClient(t, "漢字 x 字y", "é q")
	for _, tc := range []struct {
		cmd string
		x   int
	}{{"字y", 7}, {"x", 5}, {"q", 2}, {"y", 9}} {
		run(t, c, "send -X history-top")
		if err := run(t, c, "send -X search-forward-text '"+tc.cmd+"'"); err != nil {
			t.Fatal(err)
		}
		if cur := m.v.Cursor(); cur.X != tc.x {
			t.Errorf("%s: cursor %+v, want column %d", tc.cmd, cur, tc.x)
		}
	}
}
