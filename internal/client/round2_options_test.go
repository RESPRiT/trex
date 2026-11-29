package client

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

// A key that ends a repeat is handled as if no repeat were pending: an
// open overlay gets it first (help closes on q; the prompt takes it as
// text), never the pane.
func TestRepeatEndsIntoOverlay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "")
		mustRun(t, c, "bind -r a refresh-client")
		press(c, "C-b", "?")
		openedHelp(t, c)
		press(c, "C-b", "a")
		if !c.repeating() {
			t.Fatal("no repeat over help")
		}
		press(c, "a") // still a repeat over help
		press(c, "q")
		if c.overlay != nil || c.table != "root" {
			t.Errorf("q ended the repeat but help %v, table %q", c.overlay, c.table)
		}
		checkCalls(t, "over help", rec.calls)

		// The prompt takes the prefix key itself, so a repeat can't start
		// over it; one can be pending when a prompt opens (a waiting list
		// reaching command-prompt, say): the next key is the prompt's.
		press(c, "C-b", "a")
		if err := runCmd(c, SrcKey, "command-prompt"); err != nil {
			t.Fatal(err)
		}
		press(c, "x")
		p, ok := c.overlay.(*Prompt)
		if !ok || p.Text() != "x" {
			t.Errorf("prompt %v", c.overlay)
		}
		checkCalls(t, "over the prompt", rec.calls)
	})
}

// A -r binding whose list is waiting for the view still repeats; the
// repeats queue behind it and run once it is answered.
func TestRepeatWhileListWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "")
		mustRun(t, c, "bind -r a new-window \\; test-next-window")
		hold(rec, "session.new_window")
		press(c, "C-b", "a")
		repeatWait(c, 300*time.Millisecond)
		press(c, "a")
		if !c.repeating() {
			t.Fatal("the repeat ended while the list waited")
		}
		if got := methodsOf(rec.calls); !slices.Equal(got, []string{"session.new_window"}) {
			t.Errorf("while waiting: %v", got)
		}
		rec.releaseHeld()
		repeatWait(c, 10*time.Millisecond)
		rec.releaseHeld()
		repeatWait(c, time.Second)
		if got := methodsOf(rec.calls); !slices.Equal(got, []string{"session.new_window", "session.focus_next_window", "session.new_window", "session.focus_next_window"}) {
			t.Errorf("after the answers: %v", got)
		}
		if c.table != "root" {
			t.Errorf("table %q", c.table)
		}
	})
}

func methodsOf(cs []call) []string {
	var ms []string
	for _, c := range cs {
		ms = append(ms, c.Method)
	}
	return ms
}

// The prefix key with no binding in the prefix table keeps the prefix
// pending, as tmux 3.8 does: prefix or prefix2, either order.
func TestPrefixAgainStaysPending(t *testing.T) {
	for _, keys := range [][]string{{"C-b", "C-b", "c"}, {"C-b", "C-b", "C-b", "c"}, {"C-a", "C-a", "c"}, {"C-a", "C-b", "c"}, {"C-b", "C-a", "c"}} {
		c, rec := testClient(t, "")
		mustRun(t, c, "unbind C-b", "set -g prefix2 C-a")
		press(c, keys...)
		checkCalls(t, strings.Join(keys, " "), rec.calls, newCall)
	}
}

// The pending prefix shows the key pressed; everything spells prefixes
// as keys.Name does, however they were set.
func TestPrefixSpelling(t *testing.T) {
	for _, flag := range []string{"", "ctrl+b", "C-b", "^b"} {
		c, _ := testClient(t, flag)
		press(c, "C-b")
		if m := c.statusModel(); !slices.Equal(m.Indicators, []string{"C-b"}) {
			t.Errorf("-prefix %q: indicators %q", flag, m.Indicators)
		}
		if got := c.msgNoWindows(); got != "no windows: C-b c creates one" {
			t.Errorf("-prefix %q: %q", flag, got)
		}
	}
	c, _ := testClient(t, "")
	mustRun(t, c, "set -g prefix2 M-a")
	press(c, "M-a")
	if m := c.statusModel(); !slices.Equal(m.Indicators, []string{"M-a"}) {
		t.Errorf("after prefix2: indicators %q", m.Indicators)
	}
	press(c, "Escape", "C-b")
	if m := c.statusModel(); !slices.Equal(m.Indicators, []string{"C-b"}) {
		t.Errorf("after prefix: indicators %q", m.Indicators)
	}
	// ^A is C-a (tmux's rule), C-A is ctrl+shift+a, as in tmux.
	mustRun(t, c, "set -g prefix ^A")
	if c.prefixName != "C-a" {
		t.Errorf("^A: %q", c.prefixName)
	}
	mustRun(t, c, "set -g prefix C-A")
	if c.prefixName != "C-S-a" {
		t.Errorf("C-A: %q", c.prefixName)
	}
	mustRun(t, c, "bind -n ^D next-window")
	if c.binding("root", "C-d") == nil {
		t.Error("^D isn't C-d")
	}
	for _, k := range []string{"0x7f", "0x85", "0x9f"} {
		if err := runCmd(c, SrcPrompt, "bind "+k+" next-window"); err == nil || err.Error() != "unknown key: "+k {
			t.Errorf("bind %s: %v", k, err)
		}
		if err := runCmd(c, SrcPrompt, "set -g prefix "+k); err == nil || err.Error() != "bad key: "+k {
			t.Errorf("prefix %s: %v", k, err)
		}
	}
}

// prefix2, like the prefix, is matched by either of a key's names: on a
// Russian layout with base-layout keys, ctrl+и is C-b's key.
func TestPrefix2NonLatin(t *testing.T) {
	for _, tc := range []struct{ prefix2, seq string }{
		{"C-b", "\x1b[1080::98;5u"}, {"C-и", "\x1b[1080::98;5u"}, {"C-и", "\x1b[1080;5u"},
	} {
		c, rec := testClient(t, "None")
		mustRun(t, c, "set -g prefix2 "+tc.prefix2)
		c.handleInput(uv.KeyPressEvent(parsed(t, tc.seq)))
		if c.table != "prefix" {
			t.Fatalf("%s %q: table %q", tc.prefix2, tc.seq, c.table)
		}
		c.handleInput(uv.KeyPressEvent(parsed(t, "c")))
		checkCalls(t, tc.prefix2+" "+tc.seq, rec.calls, newCall)
	}
}

// Bind-time checks come from the commands' own Check, with the message
// running them gives.
func TestBindChecks(t *testing.T) {
	c, _ := testClient(t, "")
	for line, want := range map[string]string{
		"bind C-l send-keys C-l":                   "send-keys: only -X and -M are supported",
		"bind y send -X":                           "send-keys: no command given",
		"bind y send -X no-such-motion":            "send-keys: unknown copy-mode command: no-such-motion",
		"bind y send -X -N 0 cursor-up":            "send-keys: repeat count too small",
		`bind y command-prompt "nosuch %%"`:        "unknown command: nosuch",
		`bind y command-prompt "choose-tree %%"`:   "not supported in trex: choose-tree",
		`bind y command-prompt "rename-window 'a"`: "unterminated single quote",
		"bind y command-prompt -T nope":            "unknown type: nope",
		`bind y if -F "#{nope}" next`:              "if-shell: unsupported format: #{nope}",
		`bind y if -F 1 "if -F 1 'if true next'"`:  "if-shell without -F runs a shell command: not supported in trex",
		`bind y if -F 1 "send-keys x"`:             "if-shell: send-keys: only -X and -M are supported",
	} {
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
	}
	if c.binding("prefix", "y") != nil || c.binding("prefix", "C-l") != nil {
		t.Error("a refused bind bound")
	}
	// What can work is bound: a template whose command is the answer, a
	// count placeholder, copy mode commands.
	mustRun(t, c,
		`bind y command-prompt "%%"`,
		`bind Y command-prompt -p count "send -X -N %% cursor-up"`,
		"bind v send -X begin-selection",
		`bind V send -X search-forward -- foo`,
	)
	// The same answer at run time: a list built without Resolve still
	// meets the check.
	l, _ := commands.Parse("send-keys -X cursor-up")
	l[0].Args, _ = l[0].Spec.Parse([]string{"C-l"})
	if err := c.runList(c.newCtx(SrcKey), l); err == nil || err.Error() != "send-keys: only -X and -M are supported" {
		t.Errorf("run time: %v", err)
	}
}

// Empty command lists, as tmux 3.8 takes them at its prompt and in a
// file (measured from bind -N orig x display orig): nothing after the key
// changes only -N's note and -r; one word of only ; is a syntax error;
// ” or several ; words bind the key to nothing, dropping the note.
func TestEmptyBinds(t *testing.T) {
	orig := func(t *testing.T) (*Client, *fakeLink) {
		c, rec := testClient(t, "")
		mustRun(t, c, "bind -N orig x display orig")
		return c, rec
	}
	for _, line := range []string{`bind x \;`, `bind x ';'`, `bind -N n3 x \;`, `bind -r x ';'`, `bind x ' ; '`} {
		c, _ := orig(t)
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != "syntax error" {
			t.Errorf("%s: %v", line, err)
		}
		if b := c.binding("prefix", "x"); b == nil || b.Cmds.String() != "display orig" || b.Note != "orig" || b.Repeat {
			t.Errorf("%s: %+v", line, b)
		}
	}
	for _, line := range []string{`bind x \; \;`, `bind x ';' ';'`, `bind x ''`, `bind x ' '`} {
		c, rec := orig(t)
		mustRun(t, c, line)
		b := c.binding("prefix", "x")
		if b == nil || len(b.Cmds) != 0 || b.Note != "" {
			t.Errorf("%s: %+v", line, b)
		}
		press(c, "C-b", "x")
		checkCalls(t, line, rec.calls)
	}
	c, _ := orig(t)
	mustRun(t, c, `bind x`)
	if b := c.binding("prefix", "x"); b.Cmds.String() != "display orig" || b.Note != "orig" {
		t.Errorf("bind x: %+v", b)
	}
	mustRun(t, c, `bind -N n x`, `bind -r x`)
	if b := c.binding("prefix", "x"); b.Cmds.String() != "display orig" || b.Note != "n" || !b.Repeat {
		t.Errorf("-N/-r alone: %+v", b)
	}
	mustRun(t, c, `bind -N "x" Q`, `bind -T nosuch x`)
	if c.binding("prefix", "Q") != nil || c.tables.Find("nosuch") != nil {
		t.Error("bind with no command made a binding or a table")
	}
	mustRun(t, c, `bind x display a \; \;`, `bind y \; display b`)
	if b := c.binding("prefix", "x"); b.Cmds.String() != "display a" {
		t.Errorf("trailing ; words: %+v", b)
	}
	if b := c.binding("prefix", "y"); b.Cmds.String() != "display b" {
		t.Errorf("leading ; word: %+v", b)
	}
}

// Refused option values say so on the status line when typed or bound;
// options with no effect stay silent.
func TestRefusedValueShown(t *testing.T) {
	c, _ := testClient(t, "")
	mustRun(t, c, "set -g mode-keys emacs")
	if c.message != "mode-keys: trex has vi keys only" {
		t.Errorf("message %q", c.message)
	}
	mustRun(t, c, "set -g renumber-windows off")
	if c.message != "renumber-windows: trex always numbers windows by position" {
		t.Errorf("message %q", c.message)
	}
	c.message = ""
	mustRun(t, c, "set -g history-limit 1", "set -s escape-time 0")
	if c.message != "" {
		t.Errorf("no-effect option: message %q", c.message)
	}
	// -o: a default isn't set; a value set is.
	mustRun(t, c, "set -go display-time 100")
	if err := runCmd(c, SrcPrompt, "set -go display-time 200"); err == nil || err.Error() != "already set: display-time" {
		t.Errorf("-o again: %v", err)
	}
}

// list-keys marks repeatable bindings as tmux prints them; the arrows'
// select-pane bindings repeat, as in tmux's defaults.
func TestListKeysRepeat(t *testing.T) {
	c, _ := testClient(t, "")
	for _, k := range []string{"Up", "Down", "Left", "Right"} {
		if b := c.binding("prefix", k); b == nil || !b.Repeat {
			t.Errorf("%s: %+v", k, b)
		}
	}
	if c.binding("prefix", "o").Repeat {
		t.Error("o repeats")
	}
	mustRun(t, c, "bind -r H next-window", "list-keys")
	h := openedHelp(t, c)
	if !hasLine(h, "C-b H", "-r next-window") || !hasLine(h, "C-b Up", "-r select-pane -U") || !hasLine(h, "C-b o", "select-pane -t :.+") {
		t.Errorf("help %+v", h.lines)
	}
	mustRun(t, c, "list-keys -N")
	if h := openedHelp(t, c); !hasLine(h, "C-b Up", "Select the pane above the active pane") {
		t.Errorf("notes %+v", h.lines)
	}
}

func TestDisplayFormats(t *testing.T) {
	c, _ := testClient(t, "")
	mustRun(t, c, "display '#S:#I:#W ##'")
	if c.message != "work:0:one #" {
		t.Errorf("message %q", c.message)
	}
	mustRun(t, c, "display")
	if c.message != "[work] 0:one, current pane 0" {
		t.Errorf("default: %q", c.message)
	}
	mustRun(t, c, "display -t :1 '#I #W'")
	if c.message != "1 zsh" {
		t.Errorf("-t: %q", c.message)
	}
	mustRun(t, c, "display '#{session_name} #S'")
	if c.message != "#{session_name} work" {
		t.Errorf("other formats: %q", c.message)
	}
	mustRun(t, c, "display -l '#S'")
	if c.message != "#S" {
		t.Errorf("-l: %q", c.message)
	}
}
