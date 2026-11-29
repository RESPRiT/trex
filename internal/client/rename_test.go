package client

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// Tests of rename-window and rename-session (features.md #16), their
// bindings, and the formats in prompt fields.

// labelCall is a set_window_label or set_label call: the window it names
// ("" for the session's) and the label.
type labelCall struct{ window, label string }

// labelCalls is the label calls among calls, in order.
func labelCalls(t *testing.T, calls []call) []labelCall {
	t.Helper()
	var out []labelCall
	for _, cl := range calls {
		if cl.Method != "session.set_window_label" && cl.Method != "session.set_label" {
			continue
		}
		var p struct {
			SessionID string `json:"session_id"`
			WindowID  string `json:"window_id"`
			Label     string `json:"label"`
		}
		if err := json.Unmarshal([]byte(cl.Payload), &p); err != nil {
			t.Fatal(err)
		}
		if p.SessionID != "sess" {
			t.Errorf("%s for session %q", cl.Method, p.SessionID)
		}
		out = append(out, labelCall{p.WindowID, p.Label})
	}
	return out
}

// rename-window labels the window -t names, the current one without it;
// rename-session the attached session, which -t may name by label or
// ID, whole or before a :; it refuses a name that is only whitespace,
// and makes each : and . in the name a _, as tmux does.
// Both go through goView.
func TestRenameCommands(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []labelCall
		err  string
	}{
		{"rename-window logs", []labelCall{{"w0", "logs"}}, ""},
		{"renamew -t 1 logs", []labelCall{{"w1", "logs"}}, ""},
		{"rename-window -t :=1 logs", []labelCall{{"w1", "logs"}}, ""},
		{"rename-window -t work:one logs", []labelCall{{"w0", "logs"}}, ""},
		{"rename-window -t nope logs", nil, "can't find window: nope"},
		{"rename-window -t other:1 logs", nil, "can't find session: other"},
		{"rename-window ''", []labelCall{{"w0", ""}}, ""},
		{"rename-window -- -t", []labelCall{{"w0", "-t"}}, ""},
		{"rename-window", nil, "command rename-window: too few arguments (need at least 1) (usage: rename-window [-t target-window] new-name)"},
		{"rename-window a b", nil, "command rename-window: too many arguments (need at most 1) (usage: rename-window [-t target-window] new-name)"},
		{"rename-session dev", []labelCall{{"", "dev"}}, ""},
		{"rename -t work dev", []labelCall{{"", "dev"}}, ""},
		{"rename-session -t sess dev", []labelCall{{"", "dev"}}, ""},
		{"rename-session -t '' dev", []labelCall{{"", "dev"}}, ""},
		{"rename-session -t nope dev", nil, "can't find session: nope"},
		{"rename-session -t wor dev", nil, "can't find session: wor"},
		{"rename-session -t work: dev", []labelCall{{"", "dev"}}, ""},
		{"rename-session -t work:0 dev", []labelCall{{"", "dev"}}, ""},
		{"rename-session -t work:0.0 dev", []labelCall{{"", "dev"}}, ""},
		{"rename-session -t sess:1 dev", []labelCall{{"", "dev"}}, ""},
		{"rename-session -t nope: dev", nil, "can't find session: nope"},
		{"rename-session -t nope:work dev", nil, "can't find session: nope"},
		{"rename-session -t =work dev", nil, "can't find session: =work"},
		{"rename-session ''", nil, "rename-session: name is empty"},
		{"rename-session '   '", nil, "rename-session: name is empty"},
		{"rename-session \"\u3000\u00a0\t \"", nil, "rename-session: name is empty"},
		{"rename-session ' a '", []labelCall{{"", " a "}}, ""},
		{"rename-session c:d.e:", []labelCall{{"", "c_d_e_"}}, ""},
		{"rename-window c:d.e", []labelCall{{"w0", "c:d.e"}}, ""},
		{"rename-session", nil, "command rename-session: too few arguments (need at least 1) (usage: rename-session [-t target-session] new-name)"},
	} {
		c, rec := testClient(t, "ctrl+b")
		err := runCmd(c, SrcKey, tc.line)
		if msg := ""; err != nil {
			msg = err.Error()
			if msg != tc.err {
				t.Errorf("%s: error %q, want %q", tc.line, msg, tc.err)
			}
		} else if tc.err != "" {
			t.Errorf("%s: no error, want %q", tc.line, tc.err)
		}
		if got := labelCalls(t, rec.calls); !slices.Equal(got, tc.want) {
			t.Errorf("%s: sent %v, want %v", tc.line, got, tc.want)
		}
		if tc.want != nil && len(rec.thenMethods()) != 1 {
			t.Errorf("%s: not sent through goView", tc.line)
		}
	}
}

// With no window rename-window does nothing.
func TestRenameWindowNoWindow(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	c.view.Windows, c.view.ActiveWindowID = nil, ""
	if err := runCmd(c, SrcKey, "rename-window x"); err != nil || len(rec.calls) != 0 {
		t.Errorf("error %v, sent %v", err, rec.calls)
	}
}

// expandFormats expands #S, #W, #I, #P and ## for a pane, in one pass,
// and leaves any other # sequence; for a pane not in the view only #S.
func TestExpandFormats(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	for _, tc := range []struct{ s, block, want string }{
		{"#S:#I:#W.#P", "b0", "work:0:one.0"},
		{"#S:#I:#W.#P", "b2", "work:0:one.1"},
		{"#S:#I:#W.#P", "b1", "work:1:zsh.0"}, // w1 has no label of its own: its automatic name
		{"##", "b0", "#"},
		{"###W", "b0", "#one"},
		{"##W", "b0", "#W"},
		{"#{window_name} #x #w #", "b0", "#{window_name} #x #w #"},
		{"%% %1 #W%%", "b0", "%% %1 one%%"},
		{"no formats", "b0", "no formats"},
		{"#S|#W|#I|#P|##", "gone", "work||||#"},
		{"#S|#W|#I|#P", "", "work|||"},
	} {
		if got := c.expandFormats(tc.s, tc.block); got != tc.want {
			t.Errorf("expandFormats(%q, %s) = %q, want %q", tc.s, tc.block, got, tc.want)
		}
	}
	// A block in a window's blocks that its layout doesn't place has no
	// pane index.
	c.view.Windows[0].Layers[0].Blocks = append(c.view.Windows[0].Layers[0].Blocks, rex.Block{BlockID: "b9"})
	if got := c.expandFormats("#I.#P", "b9"); got != "0." {
		t.Errorf("unplaced block: %q", got)
	}
	// What a format puts in is never read again.
	c.view.Windows[0].Label = "#S ##W #{x}"
	c.view.Label = "#W"
	if got := c.expandFormats("#W|#S", "b0"); got != "#S ##W #{x}|#W" {
		t.Errorf("one pass: %q", got)
	}
}

// prefix , prompts with the window's name as shown, automatic names
// included, and Enter labels the window with what the input holds; a
// name with a comma stays one input. prefix $ does the same for the
// session. Escape sends nothing.
func TestPrefixCommaPrompt(t *testing.T) {
	for _, tc := range []struct {
		keys   []string
		window string // the active window
		label  string // w0's label
		edit   func(c *Client)
		input  string
		want   []labelCall
	}{
		{[]string{"C-b", ","}, "w0", "", nil, "one", []labelCall{{"w0", "one"}}},
		{[]string{"C-b", ","}, "w1", "", nil, "zsh", []labelCall{{"w1", "zsh"}}},
		{[]string{"C-b", ","}, "w0", "a,b", nil, "a,b", []labelCall{{"w0", "a,b"}}},
		{[]string{"C-b", ","}, "w0", "", func(c *Client) { press(c, "C-u"); typeText(c, "logs") }, "one", []labelCall{{"w0", "logs"}}},
		{[]string{"C-b", ","}, "w0", "", func(c *Client) { press(c, "C-u") }, "one", []labelCall{{"w0", ""}}},
		{[]string{"C-b", "$"}, "w0", "", nil, "work", []labelCall{{"", "work"}}},
		{[]string{"C-b", "$"}, "w0", "", func(c *Client) { press(c, "C-u"); typeText(c, "dev") }, "work", []labelCall{{"", "dev"}}},
	} {
		c, rec := testClient(t, "ctrl+b")
		c.view.ActiveWindowID = tc.window
		if tc.label != "" {
			c.view.Windows[0].Label = tc.label
		}
		press(c, tc.keys...)
		p, ok := c.overlay.(*Prompt)
		if !ok {
			t.Fatalf("%v: overlay %#v", tc.keys, c.overlay)
		}
		wantLabel := "(rename-window) "
		if tc.keys[1] == "$" {
			wantLabel = "(rename-session) "
		}
		if p.opts.Fields[0].Label != wantLabel || p.Text() != tc.input || p.opts.Type != "command" {
			t.Errorf("%v: label %q, input %q, type %q", tc.keys, p.opts.Fields[0].Label, p.Text(), p.opts.Type)
		}
		if tc.edit != nil {
			tc.edit(c)
		}
		press(c, "Enter")
		if got := labelCalls(t, rec.calls); !slices.Equal(got, tc.want) || c.message != "" {
			t.Errorf("%v: sent %v, want %v; message %q", tc.keys, got, tc.want, c.message)
		}

		rec.calls = nil
		press(c, tc.keys...)
		typeText(c, "x")
		press(c, "Escape")
		if c.overlay != nil || len(rec.calls) != 0 {
			t.Errorf("%v Escape: overlay %v, sent %v", tc.keys, c.overlay, rec.calls)
		}
	}
}

// A name shown as prefix ,'s input and accepted unchanged reaches the
// server exactly, as one argument, whatever it holds: quotes and a ;
// can't end the argument or add a command, # inside the quotes isn't a
// comment, % and #W in the answer aren't expanded again, and -- keeps
// a leading - from being a flag. Likewise for prefix $, and for a name
// typed into the prompt.
func TestRenamePromptInjection(t *testing.T) {
	names := []string{
		`x'; kill-session; '#W%%`,
		`x'; new-window; '`,
		`it's "quoted" \a \' \; ;`,
		`-t 1`,
		`-`,
		`# not a comment`,
		`a%1b %% %%% #{x}`,
		`a,b`,
		"漢字 ä 🙂",
	}
	for _, name := range names {
		for _, k := range []string{",", "$"} {
			c, rec := testClient(t, "ctrl+b")
			if k == "," {
				c.view.Windows[0].Label = name
			} else {
				c.view.Label = name
			}
			press(c, "C-b", k)
			if p, _ := c.overlay.(*Prompt); p == nil || p.Text() != name {
				t.Fatalf("%s %q: prompt %v", k, name, c.overlay)
			}
			press(c, "Enter")
			want := []labelCall{{"w0", name}}
			if k == "$" {
				want = []labelCall{{"", name}}
			}
			if got := labelCalls(t, rec.calls); !slices.Equal(got, want) || len(rec.calls) != 1 || c.message != "" {
				t.Errorf("%s %q: sent %v (%d calls), message %q", k, name, got, len(rec.calls), c.message)
			}

			// Typed rather than shown.
			rec.calls = nil
			press(c, "C-b", k, "C-u")
			typeText(c, name)
			press(c, "Enter")
			if got := labelCalls(t, rec.calls); !slices.Equal(got, want) || len(rec.calls) != 1 {
				t.Errorf("%s %q typed: sent %v", k, name, rec.calls)
			}
		}
	}
}

// -T takes tmux's four prompt types, each with its own history; any
// other is an error.
func TestCommandPromptTypes(t *testing.T) {
	c := promptClient(t)
	for _, typ := range []string{"command", "search", "target", "window-target"} {
		p := openPrompt(t, c, "command-prompt -T "+typ+` "test-prompt-record %%"`)
		if p.opts.Type != typ {
			t.Errorf("-T %s: type %q", typ, p.opts.Type)
		}
		typeText(c, typ+"-answer")
		press(c, "Enter")
	}
	for _, typ := range []string{"command", "search", "target", "window-target"} {
		openPrompt(t, c, "command-prompt -T "+typ+` "test-prompt-record %%"`)
		press(c, "Up")
		if p := c.overlay.(*Prompt); p.Text() != typ+"-answer" {
			t.Errorf("-T %s: history %q", typ, p.Text())
		}
		press(c, "Up")
		if p := c.overlay.(*Prompt); p.Text() != typ+"-answer" {
			t.Errorf("-T %s: another type's history reached: %q", typ, p.Text())
		}
		press(c, "Escape")
	}
	for _, typ := range []string{"nope", "Target", "window"} {
		if err := runCmd(c, SrcPrompt, "command-prompt -T "+typ); err == nil || err.Error() != "unknown type: "+typ {
			t.Errorf("-T %s: %v", typ, err)
		}
	}
}

// -p and -I fields have their formats expanded for the prompt's pane,
// after the comma split; the template doesn't.
func TestCommandPromptFormats(t *testing.T) {
	c := promptClient(t)
	c.view.Windows[0].Label = "a,b"
	p := openPrompt(t, c, `command-prompt -p "#S:#I.#P,##W" -I "#W,#{x}" "test-prompt-record '#W' %1 '%2'"`)
	if p.opts.Fields[0] != (PromptField{Label: "work:0.0 ", Input: "a,b"}) || p.opts.Fields[1] != (PromptField{Label: "#W ", Input: "#{x}"}) {
		t.Errorf("fields %+v", p.opts.Fields)
	}
	press(c, "Enter", "Enter")
	if len(promptArgs) != 1 || !slices.Equal(promptArgs[0], []string{"#W", "a,b", "#{x}"}) {
		t.Errorf("ran %q", promptArgs)
	}
	// The formats are for the prompt's pane.
	c.view.ActiveWindowID = "w1"
	p = openPrompt(t, c, `command-prompt -I "#W/#I.#P" "test-prompt-record %%"`)
	if p.Text() != "zsh/1.0" {
		t.Errorf("w1: input %q", p.Text())
	}
	press(c, "Escape")
}

// Help lists the two bindings with tmux's notes, and list-keys their
// commands.
func TestRenameBindingsInHelp(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.w, c.h = 80, 24
	press(c, "C-b", "?")
	h := openedHelp(t, c)
	if !hasLine(h, "C-b ,", "Rename current window") || !hasLine(h, "C-b $", "Rename current session") {
		t.Errorf("lines %+v", h.lines)
	}
	press(c, "q")
	if err := run(t, c, "list-keys -T prefix"); err != nil {
		t.Fatal(err)
	}
	h = openedHelp(t, c)
	if !hasLine(h, "C-b ,", `command-prompt -I '#W' "rename-window -- '%%'"`) ||
		!hasLine(h, "C-b $", `command-prompt -I '#S' "rename-session -- '%%'"`) {
		t.Errorf("lines %+v", h.lines)
	}
}

// renameClient is a loop client on the fake server, its second window's
// ID long enough for Rex's default label to be recognized as one
// (isDefaultWindowLabel), with the loop started.
func renameClient(t *testing.T) (*Client, *fakeRex, *fakeLink) {
	t.Helper()
	c, f, l := loopClient(t, paneCalls, func(f *fakeRex) {
		f.layout.Windows[1].WindowID = "window:0123abcd"
	})
	startLoop(t, c)
	synctest.Wait()
	l.sent()
	return c, f, l
}

// shown is what the client shows: the session's label, each window's
// label in the view and its name as shown, the title and the message.
type shown struct {
	session string
	labels  []string
	names   []string
	title   string
	message string
}

// shownOf reads what c shows, on the loop.
func shownOf(t *testing.T, c *Client) shown {
	t.Helper()
	var s shown
	onLoop(t, c, func() {
		s.session, s.title, s.message = c.view.Label, c.titleString(), c.message
		for i := range c.view.Windows {
			w := &c.view.Windows[i]
			s.labels = append(s.labels, w.Label)
			s.names = append(s.names, c.windowLabel(w))
		}
	})
	return s
}

// Through prefix , on the fake server: Enter labels the window, which
// the status line and the title show; a name the server trims arrives
// trimmed; an empty one restores Rex's default label, so the window's
// automatic name is back; prefix $ renames the session, which the
// title follows, and an empty name restores the server's.
func TestRenameOnServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := renameClient(t)
		send(t, c, "ctrl+b", ",", "ctrl+u")
		onLoop(t, c, func() { typeText(c, "  logs  ") })
		send(t, c, "Enter")
		settle(time.Second)
		s := shownOf(t, c)
		if s.labels[0] != "logs" || s.names[0] != "logs" || !strings.HasPrefix(s.title, "work:0:logs") || s.message != "" {
			t.Errorf("after prefix ,: %+v", s)
		}
		onLoop(t, c, func() {
			f, err := c.frame()
			if err != nil {
				t.Error(err)
				return
			}
			if row := rowText(f, f.H-1); !strings.Contains(row, "logs") {
				t.Errorf("status row %q", row)
			}
		})

		runOnLoop(t, c, SrcKey, "select-window -t 1 ; rename-window build")
		settle(time.Second)
		if s := shownOf(t, c); s.labels[1] != "build" || s.names[1] != "build" {
			t.Errorf("after rename-window build: %+v", s)
		}
		runOnLoop(t, c, SrcKey, "rename-window ''")
		settle(time.Second)
		if s := shownOf(t, c); s.labels[1] != "Window 0123abcd" || s.names[1] != "zsh" {
			t.Errorf("after rename-window '': %+v", s)
		}

		send(t, c, "ctrl+b", "$")
		onLoop(t, c, func() {
			if p, _ := c.overlay.(*Prompt); p == nil || p.Text() != "work" {
				t.Errorf("prefix $: %v", c.overlay)
			}
		})
		send(t, c, "ctrl+u", "d", "e", "v", "Enter")
		settle(time.Second)
		if s := shownOf(t, c); s.session != "dev" || !strings.HasPrefix(s.title, "dev:1:zsh") {
			t.Errorf("after prefix $: %+v", s)
		}
		if err := runOnLoop(t, c, SrcKey, "rename-session -t dev ''"); err != errEmptySessionName {
			t.Errorf("rename-session '': %v", err)
		}
		settle(time.Second)
		if s := shownOf(t, c); s.session != "dev" {
			t.Errorf("after rename-session '': %+v", s)
		}
	})
}

// The server's refusals: a name past 128 characters (a 128-character
// one, wide characters included, is fine), or holding a control
// character, shows the server's reason alone; a window gone from the
// server shows tmux's "can't find window".
func TestRenameRefused(t *testing.T) {
	long := strings.Repeat("漢", 128)
	for _, tc := range []struct {
		line, label, message string
	}{
		{"rename-window " + long, long, ""},
		{"rename-window " + long + "x", "one-10", "rename-window: name must be at most 128 characters"},
		{`rename-window "a\ab"`, "one-10", "rename-window: name contains control character U+0007"},
		{`rename-window "a\u0085b"`, "one-10", "rename-window: name contains control character U+0085"},
		{`rename-window "a‮b​"`, "a‮b​", ""},
		{"rename-session " + long + "x", "one-10", "rename-session: name must be at most 128 characters"},
		{`rename-session "a\ab"`, "one-10", "rename-session: name contains control character U+0007"},
		{"rename-window -t 1 x", "one-10", "can't find window"},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, f, _ := renameClient(t)
			if strings.Contains(tc.line, "-t 1") {
				f.mu.Lock()
				f.layout.Windows = f.layout.Windows[:1] // gone from the server, not yet from the view
				f.mu.Unlock()
			}
			runOnLoop(t, c, SrcKey, tc.line)
			settle(time.Second)
			if s := shownOf(t, c); s.labels[0] != tc.label || s.message != tc.message || s.session != "work" {
				t.Errorf("%.40s: %+v", tc.line, s)
			}
		})
	}
}

// new-window ; rename-window names the new window, typed at prefix : or
// bound; rename-window a ; rename-window b ends at b, the second sent
// once the first's view is in.
func TestRenameAfterNewWindow(t *testing.T) {
	for _, how := range []string{"typed", "bound"} {
		synctest.Test(t, func(t *testing.T) {
			c, _, l := renameClient(t)
			hold(l, "session.new_window")
			if how == "typed" {
				send(t, c, "ctrl+b", ":")
				onLoop(t, c, func() { typeText(c, "new-window ; rename-window build") })
				send(t, c, "Enter")
			} else {
				onLoop(t, c, func() { mustBind(t, c, "prefix", "F1", "new-window ; rename-window build") })
				send(t, c, "ctrl+b", "F1")
			}
			if got := labelCalls(t, l.sent()); len(got) != 0 {
				t.Errorf("%s: sent %v before new_window's reply", how, got)
			}
			l.releaseHeld()
			settle(time.Second)
			if got := labelCalls(t, l.sent()); !slices.Equal(got, []labelCall{{"nw1", "build"}}) {
				t.Errorf("%s: sent %v", how, got)
			}
			if s := shownOf(t, c); len(s.labels) != 3 || s.labels[2] != "build" || s.labels[0] == "build" {
				t.Errorf("%s: %+v", how, s)
			}
		})
	}
	synctest.Test(t, func(t *testing.T) {
		c, _, l := renameClient(t)
		hold(l, "session.set_window_label")
		runOnLoop(t, c, SrcKey, "rename-window a ; rename-window b")
		if got := labelCalls(t, l.sent()); !slices.Equal(got, []labelCall{{"w0", "a"}}) {
			t.Errorf("before the reply: sent %v", got)
		}
		l.releaseOne()
		settle(time.Second)
		l.releaseHeld()
		settle(time.Second)
		if got := labelCalls(t, l.sent()); !slices.Equal(got, []labelCall{{"w0", "b"}}) {
			t.Errorf("after the reply: sent %v", got)
		}
		if s := shownOf(t, c); s.labels[0] != "b" {
			t.Errorf("%+v", s)
		}
	})
}

// prefix , with no list waiting renames the window of the pane it was
// opened on, though another client switched windows meanwhile; opened
// while a list waits, it renames the window current when its turn
// comes, the list's new window. Its pane closed before Enter, it says
// so.
func TestRenamePromptPin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := renameClient(t)
		send(t, c, "ctrl+b", ",")
		f.setActive("window:0123abcd") // another client's switch
		settle(time.Second)
		if s := shownOf(t, c); !strings.HasPrefix(s.title, "work:1:") {
			t.Fatalf("the switch didn't arrive: %+v", s)
		}
		send(t, c, "ctrl+u", "x", "Enter")
		settle(time.Second)
		if got := labelCalls(t, l.sent()); !slices.Equal(got, []labelCall{{"w0", "x"}}) {
			t.Errorf("pinned: sent %v", got)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, _, l := renameClient(t)
		hold(l, "session.new_window")
		runOnLoop(t, c, SrcKey, "new-window ; split-window")
		l.sent()
		send(t, c, "ctrl+b", ",")
		onLoop(t, c, func() {
			if p, _ := c.overlay.(*Prompt); p == nil || p.Text() != "one-10" {
				t.Errorf("prompt %v", c.overlay)
			}
		})
		send(t, c, "ctrl+u", "x", "Enter")
		if got := labelCalls(t, l.sent()); len(got) != 0 {
			t.Errorf("sent %v before its turn", got)
		}
		l.releaseHeld()
		settle(time.Second)
		if got := labelCalls(t, l.sent()); !slices.Equal(got, []labelCall{{"nw1", "x"}}) {
			t.Errorf("unpinned: sent %v", got)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, f, l := renameClient(t)
		runOnLoop(t, c, SrcKey, "split-window")
		settle(time.Second)
		send(t, c, "ctrl+b", ",")
		f.removeBlock("n1") // the prompt's pane closes
		settle(time.Second)
		l.sent()
		send(t, c, "Enter")
		if s := shownOf(t, c); len(labelCalls(t, l.sent())) != 0 || s.message != errCtxPaneClosed.Error() {
			t.Errorf("pane closed: %+v", s)
		}
	})
}

// Another client renaming the window while prefix , is open: Enter sets
// the name the input holds, the one shown when the prompt opened.
func TestRenameConcurrent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := renameClient(t)
		runOnLoop(t, c, SrcKey, "rename-window mine")
		settle(time.Second)
		send(t, c, "ctrl+b", ",")
		f.setLabel("w0", "theirs")
		settle(time.Second)
		if s := shownOf(t, c); s.labels[0] != "theirs" {
			t.Fatalf("their rename didn't arrive: %+v", s)
		}
		l.sent()
		send(t, c, "Enter")
		settle(time.Second)
		if s := shownOf(t, c); s.labels[0] != "mine" {
			t.Errorf("%+v", s)
		}
	})
}

// A refusal of a label call that isn't a bad_request shows as before.
func TestLabelRefusalText(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&rex.CallError{Method: "session.set_label", Err: &rex.APIError{Code: "bad_request", Message: "input: validating: label must be at most 128 characters"}}, "rename-session: name must be at most 128 characters"},
		{&rex.CallError{Method: "session.set_window_label", Err: &rex.APIError{Code: "bad_request", Message: "label is odd"}}, "rename-window: name is odd"},
		{&rex.CallError{Method: "session.set_window_label", Err: &rex.APIError{Code: "bad_request", Message: "input: validating: labels clash"}}, "rename-window: labels clash"},
		{&rex.CallError{Method: "session.set_window_label", Err: &rex.APIError{Code: "conflict", Message: "x"}}, ""},
		{&rex.CallError{Method: "session.new_window", Err: &rex.APIError{Code: "bad_request", Message: "x"}}, ""},
		{&rex.CallError{Method: "session.set_label", Err: &rex.APIError{Code: "bad_request"}}, ""},
	} {
		if got := labelRefusalText(tc.err); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.err, got, tc.want)
		}
	}
}

// A rename is a use (see use): once its view is in, trex takes the
// panes it shows, the same panes as before the rename, here b0 back
// from another client; the config's rename takes nothing.
func TestRenameIsUse(t *testing.T) {
	for _, src := range []Source{SrcKey, SrcConfig} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := renameClient(t)
			f.setOwner("b0", "other")
			settle(time.Second)
			l.sent()
			runOnLoop(t, c, src, "rename-window x")
			settle(time.Second)
			calls := l.sent()
			took := slices.ContainsFunc(calls, func(cl call) bool { return cl == take("b0") })
			if took != (src == SrcKey) || slices.ContainsFunc(calls, func(cl call) bool { return cl.Method == "session.own_block" && cl != take("b0") }) {
				t.Errorf("source %d: sent %v", src, calls)
			}
		})
	}
}

// Names the server accepts may hold bidirectional and invisible
// characters: what reaches the terminal, through the status line, the
// prompt's input and the title, holds none of them, as for any text.
func TestRenameNamesFiltered(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.w = 80
	name := "a‮b​c⁦d"
	c.view.Windows[0].Label = name
	c.view.Label = name
	for _, k := range []string{"", ","} {
		if k != "" {
			press(c, "C-b", k)
			if p, _ := c.overlay.(*Prompt); p == nil || p.Text() != name {
				t.Fatalf("prompt %v", c.overlay)
			}
		}
		f, err := c.frame()
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := render.New(&out).Draw(f); err != nil {
			t.Fatal(err)
		}
		if s := out.String(); strings.ContainsAny(s, "‮​⁦") || !strings.Contains(s, "a") {
			t.Errorf("prompt %q: the terminal got %q", k, s)
		}
	}
	if title := string(render.Title(c.titleString())); strings.ContainsAny(title, "‮​⁦") {
		t.Errorf("title %q", title)
	}
}

// Control characters can't be typed into prefix ,'s input, and a paste
// is typed in up to its first one, so the name sent holds none.
func TestRenamePromptControls(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	press(c, "C-b", ",", "C-u")
	c.handleInput(uv.PasteEvent{Content: "ab\x07cd"})
	press(c, "C-v")
	typeText(c, "\x1b[")
	press(c, "Enter")
	if got := labelCalls(t, rec.calls); len(got) != 1 || strings.IndexFunc(got[0].label, lineedit.IsControl) >= 0 || !strings.HasPrefix(got[0].label, "ab") {
		t.Errorf("sent %q", got)
	}
}

// A session labeled outside trex with a : in it is named by -t whole;
// the part before the : names nothing then.
func TestRenameSessionColonLabel(t *testing.T) {
	for line, want := range map[string]string{
		"rename-session -t a:b x":   "",
		"rename-session -t a:b:0 x": "can't find session: a",
		"rename-session -t a: x":    "can't find session: a",
		"rename-window -t a:b:1 x":  "can't find session: a", // a target's session part ends at its first :
	} {
		c, rec := testClient(t, "ctrl+b")
		c.view.Label = "a:b"
		err := runCmd(c, SrcKey, line)
		if got := ""; err != nil {
			got = err.Error()
			if got != want {
				t.Errorf("%s: %q, want %q", line, got, want)
			}
		} else if want != "" || len(labelCalls(t, rec.calls)) != 1 {
			t.Errorf("%s: no error, sent %v; want %q", line, rec.calls, want)
		}
	}
}

// prefix , opened right after prefix c, before its reply, finds no
// list waiting (a list's last command holds nothing started after it):
// it is pinned to the pane it opened on, so accepted unchanged it gives
// the old window its own name. Opened while a list waits (new-window ;
// split-window), it opens at once on the view as it is, its input the
// current window's name, but its template takes its turn unpinned:
// accepted unchanged, the old window's name goes to the window current
// then, the list's new one. This pins the documented behaviour
// (cmdCommandPrompt).
func TestRenamePromptWhileListWaits(t *testing.T) {
	for _, tc := range []struct {
		list string
		want labelCall
	}{
		{"new-window", labelCall{"w0", "one-10"}},
		{"new-window ; split-window", labelCall{"nw1", "one-10"}},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, _, l := renameClient(t)
			hold(l, "session.new_window")
			runOnLoop(t, c, SrcKey, tc.list)
			send(t, c, "ctrl+b", ",")
			onLoop(t, c, func() {
				if p, _ := c.overlay.(*Prompt); p == nil || p.Text() != "one-10" {
					t.Errorf("%s: prompt %v", tc.list, c.overlay)
				}
			})
			send(t, c, "Enter")
			l.releaseHeld()
			settle(time.Second)
			if got := labelCalls(t, l.sent()); !slices.Equal(got, []labelCall{tc.want}) {
				t.Errorf("%s: sent %v, want %v", tc.list, got, tc.want)
			}
		})
	}
}
