package client

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/copymode"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
)

// rawPane builds a ready cols×rows pane that was sent raw, with no
// scrollback.
func rawPane(t *testing.T, block string, cols, rows int, raw string) *pane.Pane {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(uint16(cols), uint16(rows)), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	src.VTWrite([]byte(raw))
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

// returns runs fn and fails if it hangs.
func returns(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s didn't return", what)
	}
}

// A match that fills a view with no history: /, n and N return, and the
// client goes on answering keys.
func TestCopyModeSearchFillsView(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	c.panes["b0"] = &paneState{p: rawPane(t, "b0", 10, 4, strings.Repeat("x", 40))}
	press(c, "ctrl+b", "[")
	m := copyModeOf(t, c, "b0")
	if sb, _ := m.term.ScrollbackRows(); sb != 0 {
		t.Fatalf("%d rows of history", sb)
	}
	returns(t, "/.+ n N", func() {
		press(c, "/")
		typeText(c, ".+")
		press(c, "Enter", "n", "n", "N")
		c.frame()
	})
	if !m.search.Marking {
		t.Error("no highlights")
	}
	press(c, "q")
	if c.paneModes["b0"] != nil {
		t.Error("q didn't leave copy mode")
	}
}

// The key that ends a -N prompt goes on only if the prompt is done and no
// other overlay opened.
func TestCommandPromptNumericKeyCases(t *testing.T) {
	c := promptClient(t)
	if err := bindKey(c.tables, "root", "j", "test-prompt-record j", ""); err != nil {
		t.Fatal(err)
	}
	// The template opens another prompt: j is not passed on.
	openPrompt(t, c, `command-prompt -N "command-prompt -p next 'test-prompt-record %%'"`)
	typeText(c, "5")
	press(c, "j")
	if _, ok := c.overlay.(*Prompt); !ok || len(promptRecord) != 0 {
		t.Errorf("opened another: overlay %#v, ran %q", c.overlay, promptRecord)
	}
	press(c, "Escape")
	// Two fields: the first's ending key isn't passed on.
	openPrompt(t, c, `command-prompt -N -p a,b "test-prompt-record %1 %2"`)
	typeText(c, "1")
	press(c, "j")
	if c.overlay == nil || len(promptRecord) != 0 {
		t.Errorf("first of two: overlay %#v, ran %q", c.overlay, promptRecord)
	}
	typeText(c, "2")
	press(c, "j")
	if got := strings.Join(promptRecord, "|"); got != "1 2|j" {
		t.Errorf("second of two: ran %q", got)
	}
}

// The template closes copy mode: the ending key goes on to normal handling.
func TestCommandPromptNumericClosesMode(t *testing.T) {
	c, m := searchClient(t, "one", "two")
	promptRecord = nil
	defer func() { promptRecord = nil }()
	if err := bindKey(c.tables, "root", "j", "test-prompt-record j", ""); err != nil {
		t.Fatal(err)
	}
	if err := bindKey(c.tables, "copy-mode-vi", "5", `command-prompt -N "send -X cancel"`, ""); err != nil {
		t.Fatal(err)
	}
	press(c, "5")
	press(c, "j")
	if c.paneModes["b0"] == m || strings.Join(promptRecord, "|") != "j" {
		t.Errorf("mode %v, ran %q", c.paneModes["b0"], promptRecord)
	}
}

// A pane's prompt blanks its row first: no pane text or highlight shows
// through.
func TestPromptPaneRowBlank(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	c.panes["b0"] = &paneState{p: rawPane(t, "b0", 20, 5, strings.Repeat("foo foo foo foo foo\r\n", 4)+"foo foo foo foo foo")}
	press(c, "ctrl+b", "[")
	if err := run(t, c, "send -X search-backward foo"); err != nil {
		t.Fatal(err)
	}
	c.w, c.h = 42, 6 // the pane's rect is its 5 rows, so its last row has text
	c.applyView()
	press(c, "/")
	f, _ := c.frame()
	r := c.lay.Panes[0].Rect
	y := r.Y + r.H - 1
	if r.H != 5 {
		t.Fatalf("rect %+v", r)
	}
	for x := r.X + len("(search down) "); x < r.X+r.W; x++ {
		if cell := f.At(x, y); cell.Text != " " || cell.Style != (render.Style{}) {
			t.Fatalf("cell %d of the prompt row: %q %+v", x-r.X, cell.Text, cell.Style)
		}
	}
}

// No control character reaches the terminal raw: C1 controls typed or
// given are shown like C0 ones, a lone zero-width character gets no cell,
// and a message is made printable.
func TestPromptControls(t *testing.T) {
	c := promptClient(t)
	p := openPrompt(t, c, `command-prompt -p ">" -I "a\u0085b" "test-prompt-record %%"`)
	c.handleInput(uv.KeyPressEvent{Code: 0x9b, Text: "\u009b"})
	typeText(c, "x​y")
	f, _ := c.frame()
	y := c.h - 1
	var row strings.Builder
	end := 0
	for x := range f.W {
		cell := f.At(x, y)
		for _, r := range cell.Text {
			if r < 0x20 || r >= 0x7f && r <= 0x9f {
				t.Fatalf("raw control %U drawn at %d", r, x)
			}
		}
		row.WriteString(cell.Text)
		if cell.Width > 0 && strings.TrimSpace(cell.Text) != "" {
			end = x + int(cell.Width)
		}
	}
	if !strings.HasPrefix(row.String(), "> a^Eb") || f.Cursor.X != end {
		t.Errorf("row %q, cursor %d, text ends %d (input %q)", row.String(), f.Cursor.X, end, p.Text())
	}
	press(c, "Escape")
	c.flash("bad key: \x1b[1m\u009b")
	if strings.ContainsFunc(c.message, func(r rune) bool { return r < 0x20 || r >= 0x7f && r <= 0x9f }) {
		t.Errorf("message %q", c.message)
	}
}

// A resize schedules the recount rather than making the whole text while
// drawing; the count arrives after it.
func TestCopyModeRecountDebounced(t *testing.T) {
	c, m := searchClient(t, "foo", "bar", "foo")
	run(t, c, "send -X search-backward foo")
	waitCount(t, c, m)
	for _, cols := range []int{30, 31, 32} {
		c.pane("b0").Feed(fmt.Appendf(nil, resizeMsg, cols, 6))
		c.frame()
		if m.text != nil || m.count != -1 {
			t.Fatalf("resize to %d made the text in Draw (count %d)", cols, m.count)
		}
	}
	waitCount(t, c, m)
	if m.count != 2 {
		t.Errorf("count %d", m.count)
	}
	// Closing cancels a recount still to come.
	c.pane("b0").Feed(fmt.Appendf(nil, resizeMsg, 33, 6))
	c.frame()
	press(c, "q")
	time.Sleep(150 * time.Millisecond)
	pump(c)
	if m.text != nil {
		t.Error("a recount ran after close")
	}
}

// resize-pane -Z reads the zoom of the window holding the pane it acts on.
func TestResizePaneZoomWindow(t *testing.T) {
	c, l := testClient(t, "ctrl+b")
	x := c.newCtx(SrcPrompt, withPane("b1")) // b1 is zoomed in w1; w0 is active
	cmds, err := commands.Parse("resize-pane -Z")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.runList(x, cmds); err != nil {
		t.Fatal(err)
	}
	sent := l.sent()
	if len(sent) != 1 || !strings.Contains(sent[0].Payload, `"block_id":"b1"`) || !strings.Contains(sent[0].Payload, `"zoom":false`) {
		t.Errorf("sent %+v", sent)
	}
}

var _ = errors.New
var _ = command.Spec{}
var _ = copymode.ErrSearchTimeout
