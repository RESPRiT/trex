package client

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/copymode"
	"github.com/RESPRiT/trex/internal/pane"
)

// sizedPane builds a ready cols×rows pane that printed lines.
func sizedPane(t *testing.T, block string, cols, rows int, lines ...string) *pane.Pane {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(uint16(cols), uint16(rows)), libghostty.WithMaxScrollbackBytes(1<<20))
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
	if err := p.Feed(append(snap, fmt.Sprintf(resizeMsg, cols, rows)...)); err != nil || !p.Ready() {
		t.Fatalf("pane not ready: %v", err)
	}
	return p
}

// cellOfText finds the cell whose text is s, scanning the copy's rows.
func cellOfText(m *copyMode, s string) (copymode.Pos, bool) {
	for y := range m.grid.rows {
		for x, c := range m.grid.Line(y).Cells {
			if c.Text == s {
				return copymode.Pos{Y: y, X: x}, true
			}
		}
	}
	return copymode.Pos{}, false
}

// Text after a cluster on a row that wraps is found where it is: the
// wrapped row isn't padded from a width estimate.
func TestSearchWrappedClusters(t *testing.T) {
	for _, line := range []string{"👍🏽abcdefghXYZ", "🇯🇵abcdefghXYZ", "กำabcdefghiXYZ", "漢abcdefghXYZ"} {
		c, _ := testClient(t, "ctrl+b")
		addDrawer(t, c)
		c.panes["b0"] = &paneState{p: sizedPane(t, "b0", 10, 5, line)}
		press(c, "ctrl+b", "[")
		m := copyModeOf(t, c, "b0")
		after := line[strings.Index(line, "a"):] // the text after the cluster, across the wrap
		x, ok := cellOfText(m, "X")
		a, ok2 := cellOfText(m, "a")
		if !ok || !ok2 {
			t.Fatalf("%q: no X or a in the cells", line)
		}
		for _, tc := range []struct {
			pat  string
			want copymode.Pos
		}{{"XYZ", x}, {after, a}} {
			run(t, c, "send -X history-bottom")
			if err := run(t, c, "send -X search-backward-text '"+tc.pat+"'"); err != nil {
				t.Fatal(err)
			}
			if got := m.v.Cursor(); got != tc.want {
				t.Errorf("%q: %q found at %+v, want %+v", line, tc.pat, got, tc.want)
			}
		}
	}
}

// refresh-now and a resize make the count again, as tmux does.
func TestCopyModeSearchRecount(t *testing.T) {
	c, m := searchClient(t, "foo", "bar", "foo")
	run(t, c, "send -X search-backward foo")
	waitCount(t, c, m)
	if m.count != 2 {
		t.Fatalf("count %d", m.count)
	}
	run(t, c, "send -X refresh-now")
	if m.count != -1 {
		t.Errorf("count %d kept through refresh-now", m.count)
	}
	waitCount(t, c, m)
	if m.count != 2 {
		t.Errorf("count %d after refresh-now", m.count)
	}
	c.pane("b0").Feed(fmt.Appendf(nil, resizeMsg, 30, 6))
	c.frame()
	if m.grid.sx != 30 || m.count != -1 {
		t.Errorf("after resize: %d columns, count %d", m.grid.sx, m.count)
	}
	waitCount(t, c, m)
	if m.count != 2 {
		t.Errorf("count %d after a resize", m.count)
	}
}

// In a narrow pane the count goes first, then the position.
func TestCopyModeIndicatorNarrow(t *testing.T) {
	c, m := searchClient(t, "foo", "bar", "foo")
	run(t, c, "send -X search-backward foo")
	waitCount(t, c, m)
	for _, tc := range []struct {
		w    int
		want string
	}{{40, "[0/0] (2 results)"}, {16, "[0/0]"}, {9, ""}} {
		c.w = tc.w
		c.applyView()
		rows, _ := paneRows(t, c)
		r := c.lay.Panes[0].Rect
		got := strings.TrimSpace(strings.TrimPrefix(rows[0], "foo"))
		if got != tc.want {
			t.Errorf("width %d (pane %d): indicator %q, want %q", tc.w, r.W, got, tc.want)
		}
	}
}

// With the text pass failing, making the text cell by cell runs out of
// the budget and says so, rather than blocking.
func TestCopyModeSearchFallbackBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 100,000-row terminal")
	}
	old, oldBudget := formatScreen, copymode.SearchBudget
	formatScreen = func(*libghostty.Terminal) ([]byte, error) { return nil, fmt.Errorf("injected") }
	copymode.SearchBudget = time.Nanosecond
	defer func() { formatScreen, copymode.SearchBudget = old, oldBudget }()
	c, _ := bigClient(t)
	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b0")
	err := run(t, c, "send -X search-backward 'line 05'")
	if err == nil || err.Error() != "search timed out" || m.text != nil {
		t.Fatalf("err %v, text %v", err, m.text != nil)
	}
	// The budget is looked at every 256 rows.
	if m.grid.read > 2*256 {
		t.Errorf("read %d rows by cells", m.grid.read)
	}
	if !m.search.TimedOut || m.searchStatus() != " (timed out)" {
		t.Errorf("timed out %v, status %q", m.search.TimedOut, m.searchStatus())
	}
}

// A count that arrives for an older search is dropped, and the newer
// search's count shown.
func TestCopyModeSearchStaleCount(t *testing.T) {
	c, m := searchClient(t, "foo", "bar", "foo bar foo")
	release := make(chan struct{})
	old := countMatches
	countMatches = func(q *copymode.Query, ctx context.Context, tx *copymode.Text, budget time.Duration) (int, bool) {
		if q.Pattern == "foo" {
			<-release // the old search's count is late
		}
		return q.Count(ctx, tx, budget)
	}
	defer func() { countMatches = old }()
	posted := 0
	run(t, c, "send -X search-backward foo") // 3 matches
	run(t, c, "send -X search-backward bar") // 2
	waitCount(t, c, m)
	if m.count != 2 {
		t.Fatalf("count %d, want bar's 2", m.count)
	}
	// Let foo's count go and wait until it has been delivered.
	countDelivered = func() { posted++ }
	defer func() { countDelivered = nil }()
	close(release)
	deadline := time.Now().Add(10 * time.Second)
	for posted == 0 && time.Now().Before(deadline) {
		pump(c)
		time.Sleep(time.Millisecond)
	}
	if posted == 0 {
		t.Fatal("the late count never arrived")
	}
	if m.count != 2 {
		t.Errorf("the late count replaced the count: %d", m.count)
	}
}
