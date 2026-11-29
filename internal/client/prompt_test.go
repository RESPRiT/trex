package client

import (
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/input"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// promptRecord is what test-prompt-record ran with, in order, its
// arguments joined by spaces; promptArgs the same, apart; promptPanes the
// pane each ran against (Ctx.Pane).
var (
	promptRecord []string
	promptArgs   [][]string
	promptPanes  []string
)

func init() {
	commands.Register(command.Spec{Name: "test-prompt-view", MaxArgs: -1, ViewChanging: true}, func(x *Ctx, a *command.Args) error {
		pane, err := x.Pane(a)
		promptRecord = append(promptRecord, "view "+strings.Join(a.Positional, " "))
		promptPanes = append(promptPanes, pane)
		x.goView("session.focus_block", map[string]any{"session_id": x.c.session, "block_id": pane})
		return err
	})
	// test-prompt-close stands for kill-pane whose view has come back:
	// its pane (b2) leaves the view and b0 has the focus.
	commands.Register(command.Spec{Name: "test-prompt-close", ViewChanging: true}, func(x *Ctx, a *command.Args) error {
		pane, err := x.Pane(a)
		promptRecord = append(promptRecord, "close")
		promptPanes = append(promptPanes, pane)
		x.goView("block.close", map[string]any{"session_id": x.c.session, "block_id": pane})
		w := &x.c.view.Windows[0]
		w.Layers[0].Layout = &rex.Node{BlockID: "b0"}
		w.Layers[0].Blocks = w.Layers[0].Blocks[:1]
		w.FocusedBlockID = "b0"
		return err
	})
	commands.Register(command.Spec{Name: "test-prompt-record", MaxArgs: -1}, func(x *Ctx, a *command.Args) error {
		promptRecord = append(promptRecord, strings.Join(a.Positional, " "))
		promptArgs = append(promptArgs, a.Positional)
		pane, err := x.Pane(a)
		if err != nil {
			return err
		}
		promptPanes = append(promptPanes, pane)
		return nil
	})
}

// typeText presses a key for each character of s.
func typeText(c *Client, s string) {
	for _, r := range s {
		c.handleInput(uv.KeyPressEvent{Code: r, Text: string(r)})
	}
}

func promptClient(t *testing.T) *Client {
	t.Helper()
	c, _ := testClient(t, "ctrl+b")
	promptRecord, promptArgs, promptPanes = nil, nil, nil
	t.Cleanup(func() { promptRecord, promptArgs, promptPanes = nil, nil, nil })
	return c
}

func openPrompt(t *testing.T, c *Client, line string) *Prompt {
	t.Helper()
	if err := run(t, c, line); err != nil {
		t.Fatal(err)
	}
	p, ok := c.overlay.(*Prompt)
	if !ok {
		t.Fatalf("%s: overlay %#v", line, c.overlay)
	}
	return p
}

// The answer goes into the template, which runs before the rest of the
// list; a cancel runs just the rest.
func TestCommandPromptRuns(t *testing.T) {
	c := promptClient(t)
	openPrompt(t, c, `command-prompt -p name "test-prompt-record got '%%'" ; test-prompt-record after`)
	if len(promptRecord) != 0 {
		t.Fatalf("ran before the answer: %q", promptRecord)
	}
	typeText(c, "it's here")
	press(c, "Enter")
	pump(c)
	if got := strings.Join(promptRecord, "|"); got != "got it's here|after" || c.overlay != nil {
		t.Errorf("ran %q, overlay %v", got, c.overlay)
	}

	promptRecord = nil
	for _, k := range []string{"Escape", "C-c", "C-g", "C-["} {
		openPrompt(t, c, `command-prompt "test-prompt-record %%" ; test-prompt-record after`)
		typeText(c, "x")
		press(c, k)
		pump(c)
		if got := strings.Join(promptRecord, "|"); got != "after" || c.overlay != nil {
			t.Errorf("%s: ran %q, overlay %v", k, got, c.overlay)
		}
		promptRecord = nil
	}

	// Replacing the prompt cancels it too.
	openPrompt(t, c, `command-prompt "test-prompt-record %%" ; test-prompt-record after`)
	c.setOverlay(nil)
	pump(c)
	if got := strings.Join(promptRecord, "|"); got != "after" {
		t.Errorf("replaced: ran %q", got)
	}
}

// Labels and inputs: -p and -I split at commas into one field each, %1 and
// %2 take the answers, the default label is the template in parentheses,
// and without a template the answer is the command.
func TestCommandPromptFields(t *testing.T) {
	c := promptClient(t)
	p := openPrompt(t, c, `command-prompt -p "first,second" -I "a,b" "test-prompt-record %1 %2"`)
	if p.opts.Fields[0] != (PromptField{Label: "first ", Input: "a"}) || p.opts.Fields[1] != (PromptField{Label: "second ", Input: "b"}) || p.Text() != "a" {
		t.Errorf("fields %+v, text %q", p.opts.Fields, p.Text())
	}
	typeText(c, "1")
	press(c, "Enter")
	if p.Text() != "b" || c.overlay != p {
		t.Errorf("second field %q", p.Text())
	}
	press(c, "BSpace")
	typeText(c, "2")
	press(c, "Enter")
	if got := strings.Join(promptRecord, "|"); got != "a1 2" {
		t.Errorf("ran %q", got)
	}

	p = openPrompt(t, c, `command-prompt "test-prompt-record x"`)
	if p.opts.Fields[0].Label != "(test-prompt-record) " {
		t.Errorf("default label %q", p.opts.Fields[0].Label)
	}
	press(c, "Escape")
	p = openPrompt(t, c, `command-prompt`)
	if p.opts.Fields[0].Label != ":" || p.opts.Type != "command" {
		t.Errorf("bare prompt %+v", p.opts)
	}
	promptRecord = nil
	typeText(c, "test-prompt-record typed")
	press(c, "Enter")
	if got := strings.Join(promptRecord, "|"); got != "typed" {
		t.Errorf("ran %q", got)
	}
	if err := runCmd(c, SrcPrompt, "command-prompt -T nope"); err == nil || err.Error() != "unknown type: nope" {
		t.Errorf("bad type: %v", err)
	}
}

// A second command-prompt while one is open does nothing.
func TestCommandPromptAlreadyOpen(t *testing.T) {
	c := promptClient(t)
	p := openPrompt(t, c, `command-prompt -p one "test-prompt-record %%"`)
	if err := run(t, c, `command-prompt -p two "test-prompt-record %%"`); err != nil || c.overlay != p {
		t.Errorf("second prompt: %v, overlay %#v", err, c.overlay)
	}
}

// -1 takes one key, -N digits until another key.
func TestCommandPromptSingleNumeric(t *testing.T) {
	c := promptClient(t)
	for _, tc := range []struct {
		key, want string
	}{{"x", "x"}, {"Space", " "}, {"C-a", "\x01"}, {"Enter", "\r"}, {"BSpace", "\x7f"}} {
		promptRecord = nil
		openPrompt(t, c, `command-prompt -1 "test-prompt-record '%%'"`)
		press(c, "Left") // no character: ignored
		press(c, tc.key)
		if len(promptRecord) != 1 || promptRecord[0] != tc.want || c.overlay != nil {
			t.Errorf("-1 %s: ran %q", tc.key, promptRecord)
		}
	}
	promptRecord = nil
	openPrompt(t, c, `command-prompt -N "test-prompt-record %%"`)
	typeText(c, "12a")
	if got := strings.Join(promptRecord, "|"); got != "12" || c.overlay != nil {
		t.Errorf("-N: ran %q", got)
	}
}

// History is kept per type: Up and Down walk it.
func TestCommandPromptHistory(t *testing.T) {
	c := promptClient(t)
	for _, s := range []string{"one", "two"} {
		openPrompt(t, c, `command-prompt -T search "test-prompt-record %%"`)
		typeText(c, s)
		press(c, "Enter")
	}
	openPrompt(t, c, `command-prompt "test-prompt-record %%"`)
	press(c, "Up")
	if p := c.overlay.(*Prompt); p.Text() != "" {
		t.Errorf("command history has %q", p.Text())
	}
	press(c, "Escape")
	p := openPrompt(t, c, `command-prompt -T search "test-prompt-record %%"`)
	typeText(c, "draft")
	var got []string
	for _, k := range []string{"Up", "Up", "Up", "Down", "C-n", "C-p"} {
		press(c, k)
		got = append(got, p.Text())
	}
	if strings.Join(got, ",") != "two,one,one,two,,two" {
		t.Errorf("history walk %q", got)
	}
}

// A paste is typed without its tabs up to its first other control
// character; a numeric prompt
// takes its leading digits, and a one-key prompt ignores it.
func TestPromptPaste(t *testing.T) {
	c := promptClient(t)
	p := openPrompt(t, c, `command-prompt "test-prompt-record %%"`)
	c.handleInput(uv.PasteEvent{Content: "a\t\tb\x01cd"})
	if p.Text() != "a b" || c.overlay != p {
		t.Errorf("paste typed %q", p.Text())
	}
	// A further piece of the same paste is cut too, even after a key;
	// the paste's end ends that, and a second paste is typed.
	c.handleInput(uv.PasteEvent{Content: "zz"})
	typeText(c, "!")
	c.handleInput(uv.PasteEvent{Content: "zz"})
	c.handleInput(input.PasteEnd{})
	c.handleInput(uv.PasteEvent{Content: "x\t"})
	c.handleInput(uv.PasteEvent{Content: "\ty"}) // a tab run split across pieces
	c.handleInput(input.PasteEnd{})
	if p.Text() != "a b!x y" {
		t.Errorf("pieces, a key, a second paste: %q", p.Text())
	}
	c.handleInput(uv.PasteEvent{Content: "foo\nbar"})
	c.handleInput(input.PasteEnd{})
	c.handleInput(uv.PasteEvent{Content: "baz"})
	if p.Text() != "a b!x yfoobaz" {
		t.Errorf("a paste after one cut: %q", p.Text())
	}
	press(c, "Escape")

	p = openPrompt(t, c, `command-prompt -N "test-prompt-record %%"`)
	c.handleInput(uv.PasteEvent{Content: "12a3"})
	if p.Text() != "12" || c.overlay != p {
		t.Errorf("-N paste typed %q", p.Text())
	}
	press(c, "Enter")
	promptRecord = nil

	rec := c.link.(*fakeLink)
	rec.calls = nil
	p = openPrompt(t, c, `command-prompt -1 "test-prompt-record '%%'"`)
	c.handleInput(uv.PasteEvent{Content: "yes\r"})
	if len(promptRecord) != 0 || c.overlay != p || len(rec.calls) != 0 {
		t.Errorf("-1 paste: ran %q, overlay %v, calls %v", promptRecord, c.overlay, rec.calls)
	}
	press(c, "n")
	if len(promptRecord) != 1 || promptRecord[0] != "n" {
		t.Errorf("-1 after a paste: ran %q", promptRecord)
	}
	// alt+Escape (two quick Escapes on a legacy terminal) is Escape.
	promptRecord = nil
	openPrompt(t, c, `command-prompt -1 "test-prompt-record '%%'"`)
	press(c, "M-Escape")
	if len(promptRecord) != 1 || promptRecord[0] != "\x1b" {
		t.Errorf("-1 M-Escape: ran %q", promptRecord)
	}
}

// The prompt takes every key: the prefix doesn't start a table. Opened
// from a prefix binding, it leaves the table at root.
func TestPromptBlocksPrefix(t *testing.T) {
	c := promptClient(t)
	if err := bindKey(c.tables, "prefix", ":", `command-prompt "test-prompt-record %%"`, ""); err != nil {
		t.Fatal(err)
	}
	press(c, "ctrl+b", ":")
	p, ok := c.overlay.(*Prompt)
	if !ok || c.table != "root" {
		t.Fatalf("overlay %#v, table %s", c.overlay, c.table)
	}
	typeText(c, "ab")
	press(c, "ctrl+b") // C-b is cursor left in the prompt
	typeText(c, "X")
	if c.table != "root" || p.Text() != "aXb" {
		t.Errorf("table %s, text %q", c.table, p.Text())
	}
	c.handleInput(uv.FocusEvent{})
	if c.overlay != p {
		t.Error("an event fell through")
	}
}

// The prompt fills the status line in message-style, or with a pane draws
// on its last row without filling; the cursor is after the input, by
// display width, and a long input scrolls.
func TestPromptDraw(t *testing.T) {
	c := promptClient(t)
	openPrompt(t, c, `command-prompt -p "ask" "test-prompt-record %%"`)
	typeText(c, "漢x")
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	y := c.h - 1
	if got := promptRow(f, y, 0, f.W); got != "ask 漢x" || f.At(f.W-1, y).Style != stylePrompt || f.At(0, y).Style != stylePrompt {
		t.Errorf("status row %q", got)
	}
	if f.Cursor != (render.Cursor{X: 7, Y: y, Visible: true}) {
		t.Errorf("cursor %+v", f.Cursor)
	}
	typeText(c, strings.Repeat("y", 50))
	f, _ = c.frame()
	if f.Cursor.X != f.W-1 || !strings.HasSuffix(promptRow(f, y, 0, f.W), "yyy") {
		t.Errorf("long input: cursor %+v, row %q", f.Cursor, promptRow(f, y, 0, f.W))
	}
	press(c, "Escape")

	openPrompt(t, c, `command-prompt -P -p "(pane)" "test-prompt-record %%"`)
	f, _ = c.frame()
	r := c.lay.Panes[0].Rect
	py := r.Y + r.H - 1
	if got := promptRow(f, py, r.X, r.X+r.W); got != "(pane)" {
		t.Errorf("pane row %q", got)
	}
	if f.At(r.X+r.W-1, py).Style == stylePrompt || f.At(0, c.h-1).Style == stylePrompt {
		t.Error("the pane prompt filled its row or the status line")
	}
	if f.Cursor != (render.Cursor{X: r.X + 7, Y: py, Visible: true}) {
		t.Errorf("pane prompt cursor %+v", f.Cursor)
	}
}

func promptRow(f *render.Frame, y, x0, x1 int) string {
	var b strings.Builder
	for x := x0; x < x1; x++ {
		b.WriteString(f.At(x, y).Text)
	}
	return strings.TrimRight(b.String(), " ")
}

// The default label is the template's first word; a comma in the template
// doesn't split it.
func TestCommandPromptDefaultLabel(t *testing.T) {
	c := promptClient(t)
	for template, want := range map[string]string{
		"display %%":                "(display) ",
		"test-prompt-record a,b %%": "(test-prompt-record) ",
	} {
		p := openPrompt(t, c, "command-prompt '"+template+"'")
		if len(p.opts.Fields) != 1 || p.opts.Fields[0].Label != want {
			t.Errorf("%s: fields %+v", template, p.opts.Fields)
		}
		press(c, "Escape")
	}
}

// What is typed is only inserted: an answer can't pull in another answer
// or end its quoting.
func TestCommandPromptInjection(t *testing.T) {
	c := promptClient(t)
	openPrompt(t, c, `command-prompt -p a,b "test-prompt-record '%1' '%2'"`)
	typeText(c, "%2")
	press(c, "Enter")
	typeText(c, "'; test-prompt-record INJECTED; '")
	press(c, "Enter")
	if len(promptArgs) != 1 || len(promptArgs[0]) != 2 || promptArgs[0][0] != "%2" || promptArgs[0][1] != "'; test-prompt-record INJECTED; '" {
		t.Errorf("ran %q", promptArgs)
	}
}

// The template runs against the pane the prompt was opened on, even if
// the focus moved meanwhile; if that pane has gone, it fails.
func TestCommandPromptTarget(t *testing.T) {
	c := promptClient(t)
	openPrompt(t, c, `command-prompt "test-prompt-record %%"`)
	c.view.Windows[0].FocusedBlockID = "b2"
	typeText(c, "x")
	press(c, "Enter")
	if len(promptPanes) != 1 || promptPanes[0] != "b0" {
		t.Errorf("ran against %q", promptPanes)
	}
	c.view.Windows[0].FocusedBlockID = "b0"
	openPrompt(t, c, `command-prompt "test-prompt-record %%"`)
	w := &c.view.Windows[0]
	w.Layers[0].Blocks = w.Layers[0].Blocks[1:] // b0 leaves
	w.FocusedBlockID = "b2"
	press(c, "Enter")
	if len(promptPanes) != 1 || c.message != "the pane this was for has closed" {
		t.Errorf("ran against %q, message %q", promptPanes, c.message)
	}
}

// A pane's prompt is cancelled when its pane stops being shown.
func TestCommandPromptPaneLeaves(t *testing.T) {
	c := promptClient(t)
	openPrompt(t, c, `command-prompt -P "test-prompt-record %%" ; test-prompt-record after`)
	c.view.ActiveWindowID = "w1"
	c.applyView()
	if _, err := c.frame(); err != nil {
		t.Fatal(err)
	}
	pump(c)
	if c.overlay != nil || strings.Join(promptRecord, "|") != "after" {
		t.Errorf("overlay %#v, ran %q", c.overlay, promptRecord)
	}
}

// The key that ends a -N prompt goes on to the key tables.
func TestCommandPromptNumericPassesKey(t *testing.T) {
	c := promptClient(t)
	if err := bindKey(c.tables, "root", "j", "test-prompt-record j", ""); err != nil {
		t.Fatal(err)
	}
	openPrompt(t, c, `command-prompt -N "test-prompt-record %%"`)
	typeText(c, "5")
	press(c, "j")
	if got := strings.Join(promptRecord, "|"); got != "5|j" || c.overlay != nil {
		t.Errorf("ran %q", got)
	}
}

// What a nested command-prompt does to the outer list: the outer rest
// runs once the inner prompt is open, not after it is answered (see
// cmdCommandPrompt).
func TestCommandPromptNested(t *testing.T) {
	c := promptClient(t)
	openPrompt(t, c, `command-prompt ; test-prompt-record after`)
	typeText(c, `command-prompt -p inner "test-prompt-record inner %%"`)
	press(c, "Enter")
	pump(c)
	inner, ok := c.overlay.(*Prompt)
	if !ok || inner.opts.Fields[0].Label != "inner " {
		t.Fatalf("overlay %#v", c.overlay)
	}
	if got := strings.Join(promptRecord, "|"); got != "after" {
		t.Errorf("before the inner answer, ran %q", got)
	}
	typeText(c, "x")
	press(c, "Enter")
	if got := strings.Join(promptRecord, "|"); got != "after|inner x" {
		t.Errorf("ran %q", got)
	}
}

// Characters typed one key at a time that join (a joiner sequence, a
// combining mark) leave the cursor where the drawn text ends.
func TestPromptCursorJoining(t *testing.T) {
	c := promptClient(t)
	openPrompt(t, c, `command-prompt -p ">" "test-prompt-record %%"`)
	typeText(c, "👨\u200d👩e\u0301")
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	y := c.h - 1
	end := 0
	for x := range f.W {
		if cell := f.At(x, y); cell.Width > 0 && strings.TrimSpace(cell.Text) != "" {
			end = x + int(cell.Width)
		}
	}
	if f.Cursor.X != end || end != 5 {
		t.Errorf("cursor at %d, text ends at %d", f.Cursor.X, end)
	}
}

// A prompt draws CR LF as two pictures and invalid UTF-8 as U+FFFD, in its
// label and its input, never as raw bytes in a cell.
func TestPromptDrawsControlsAndInvalid(t *testing.T) {
	c := promptClient(t)
	c.OpenPrompt(PromptOptions{Fields: []PromptField{{Label: "a\r\nb\xff ", Input: "x\r\ny\xfe"}}})
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	if got := promptRow(f, c.h-1, 0, f.W); got != "a^M^Jb� x^M^Jy�" {
		t.Errorf("status row %q", got)
	}
}

// prefix : opens the command prompt; what is typed runs as a command
// line against the pane it opened on; an empty line does nothing; an
// unknown command shows an error.
func TestPrefixColonPrompt(t *testing.T) {
	c := promptClient(t)
	press(c, "C-b", ":")
	p, ok := c.overlay.(*Prompt)
	if !ok || p.opts.Fields[0].Label != ":" || p.opts.Type != "command" {
		t.Fatalf("overlay %#v", c.overlay)
	}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	if row := strings.TrimRight(rowText(f, f.H-1), " "); row != ":" {
		t.Errorf("status row %q", row)
	}
	typeText(c, "test-prompt-record one ; test-prompt-record two")
	press(c, "Enter")
	if got := strings.Join(promptRecord, "|"); got != "one|two" || c.overlay != nil {
		t.Errorf("ran %q, overlay %v", got, c.overlay)
	}

	promptRecord = nil
	press(c, "C-b", ":", "Enter")
	if c.overlay != nil || c.message != "" || promptRecord != nil {
		t.Errorf("empty line: overlay %v, message %q, ran %q", c.overlay, c.message, promptRecord)
	}

	press(c, "C-b", ":")
	typeText(c, "test-prompt-record x ; bogus")
	press(c, "Enter")
	if c.message != "unknown command: bogus" || promptRecord != nil {
		t.Errorf("unknown: message %q, ran %q", c.message, promptRecord)
	}

	// Up brings back the last line.
	press(c, "C-b", ":", "Up")
	if p := c.overlay.(*Prompt); p.Text() != "test-prompt-record x ; bogus" {
		t.Errorf("history %q", p.Text())
	}
	press(c, "Escape")
}

// The prompt's pane holds for the commands typed until one that may
// change the view has run; those after it act on the focused pane, as a
// key binding's do.
func TestPromptPaneUntilView(t *testing.T) {
	c := promptClient(t)
	press(c, "C-b", ":")
	c.view.Windows[0].FocusedBlockID = "b2" // the focus moves while the prompt is open
	typeText(c, "test-prompt-record a ; test-prompt-view b ; test-prompt-record c ; test-prompt-view d")
	press(c, "Enter")
	pump(c) // the rest after a view-changing command (waitView)
	if got := strings.Join(promptRecord, "|"); got != "a|view b|c|view d" {
		t.Fatalf("ran %q", got)
	}
	if got := strings.Join(promptPanes, " "); got != "b0 b0 b2 b2" {
		t.Errorf("panes %q, want b0 b0 b2 b2", got)
	}
}

// A line of only spaces runs nothing and isn't kept in the history.
func TestPromptBlankHistory(t *testing.T) {
	c := promptClient(t)
	press(c, "C-b", ":")
	typeText(c, "test-prompt-record x")
	press(c, "Enter", "C-b", ":")
	typeText(c, "   ")
	press(c, "Enter")
	if c.message != "" || len(promptRecord) != 1 {
		t.Errorf("blank line: message %q, ran %q", c.message, promptRecord)
	}
	press(c, "C-b", ":", "Up")
	if p := c.overlay.(*Prompt); p.Text() != "test-prompt-record x" {
		t.Errorf("history %q", p.Text())
	}
}

// Once the pin is dropped, the prompt's commands act as a binding's do,
// even though the pane they were for has closed: they reach the focused
// pane, not the closed-pane error.
func TestPromptPinDroppedPaneClosed(t *testing.T) {
	c := promptClient(t)
	c.view.Windows[0].FocusedBlockID = "b2"
	press(c, "C-b", ":")
	typeText(c, "test-prompt-close ; test-prompt-record after ; select-window -t :1")
	press(c, "Enter")
	pump(c)
	if c.message != "" || strings.Join(promptRecord, "|") != "close|after" || strings.Join(promptPanes, " ") != "b2 b0" {
		t.Errorf("message %q, ran %q on %q", c.message, promptRecord, promptPanes)
	}
}

// A search for spaces is kept in the search history.
func TestPromptBlankSearchHistory(t *testing.T) {
	c := promptClient(t)
	openPrompt(t, c, `command-prompt -T search "test-prompt-record %%"`)
	typeText(c, "  ")
	press(c, "Enter")
	openPrompt(t, c, `command-prompt -T search "test-prompt-record %%"`)
	press(c, "Up")
	if p := c.overlay.(*Prompt); p.Text() != "  " {
		t.Errorf("search history %q", p.Text())
	}
}
