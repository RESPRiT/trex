package client

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/render"
)

// mustRun runs command lines from the prompt, failing on an error.
func mustRun(t *testing.T, c *Client, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if err := runCmd(c, SrcPrompt, l); err != nil {
			t.Fatalf("%s: %v", l, err)
		}
	}
}

// The commonest tmux.conf stanza, typed at the prompt: C-a becomes the
// prefix, pressed twice it reaches the pane, and C-b is the pane's.
func TestPrefixStanza(t *testing.T) {
	c, rec := testClient(t, "")
	mustRun(t, c, "unbind C-b", "set -g prefix C-a", "bind C-a send-prefix")
	press(c, "C-a")
	if c.table != "prefix" || len(rec.calls) != 0 {
		t.Fatalf("after C-a: table %q, calls %v", c.table, rec.calls)
	}
	if m := c.statusModel(); !slices.Equal(m.Indicators, []string{"C-a"}) {
		t.Errorf("indicators %q", m.Indicators)
	}
	press(c, "C-a")
	checkCalls(t, "C-a C-a", rec.calls, call{"client.key", keyJSON(t, "C-a")})
	rec.calls = nil
	press(c, "C-b")
	checkCalls(t, "C-b", rec.calls, call{"client.key", keyJSON(t, "C-b")})
	rec.calls = nil
	press(c, "C-a", "C-b") // unbound now: swallowed, as tmux does
	checkCalls(t, "C-a C-b", rec.calls)
	press(c, "C-a", "c")
	checkCalls(t, "C-a c", rec.calls, call{"session.new_window", `{"layout":` + shellJSON + `,"session_id":"sess"}`})
	if got := c.msgNoWindows(); got != "no windows: C-a c creates one" {
		t.Errorf("msgNoWindows = %q", got)
	}

	// Help names prefix keys after the new prefix.
	mustRun(t, c, "list-keys")
	if h := openedHelp(t, c); !hasLine(h, "C-a %", "split-window -h") || !hasLine(h, "C-a C-a", "send-prefix") {
		t.Errorf("help %+v", h.lines)
	}
}

// Without -prefix the prefix is the option's, C-b, and the default
// tables bind C-b to send-prefix, as tmux's do.
func TestDefaultPrefix(t *testing.T) {
	c, rec := testClient(t, "")
	press(c, "C-b", "C-b")
	checkCalls(t, "C-b C-b", rec.calls, call{"client.key", keyJSON(t, "C-b")})
	press(c, "C-b")
	if m := c.statusModel(); !slices.Equal(m.Indicators, []string{"C-b"}) {
		t.Errorf("indicators %q", m.Indicators)
	}
}

func TestPrefix2(t *testing.T) {
	c, rec := testClient(t, "")
	mustRun(t, c, "set -g prefix2 C-s")
	press(c, "C-s", "c")
	checkCalls(t, "C-s c", rec.calls, call{"session.new_window", `{"layout":` + shellJSON + `,"session_id":"sess"}`})
	rec.calls = nil
	press(c, "C-b", "z") // prefix still works
	checkCalls(t, "C-b z", rec.calls, call{"session.zoom_block", `{"session_id":"sess","window_id":"w0"}`})
	rec.calls = nil
	// send-prefix -2 sends prefix2; bound to it, the key as pressed.
	mustRun(t, c, "bind C-s send-prefix -2")
	press(c, "C-s", "C-s")
	checkCalls(t, "C-s C-s", rec.calls, call{"client.key", keyJSON(t, "C-s")})
	rec.calls = nil
	mustRun(t, c, "send-prefix -2")
	checkCalls(t, "send-prefix -2", rec.calls, call{"client.key", keyJSON(t, "C-s")})
	rec.calls = nil

	// None turns a prefix off: its key goes to the pane, and send-prefix
	// sends nothing; with prefix None, prefix2 names the prefix.
	mustRun(t, c, "set -g prefix None")
	press(c, "C-b")
	checkCalls(t, "C-b with prefix None", rec.calls, call{"client.key", keyJSON(t, "C-b")})
	rec.calls = nil
	mustRun(t, c, "send-prefix")
	checkCalls(t, "send-prefix with None", rec.calls)
	press(c, "C-s")
	if m := c.statusModel(); c.table != "prefix" || !slices.Equal(m.Indicators, []string{"C-s"}) {
		t.Errorf("table %q, indicators %q", c.table, m.Indicators)
	}
	mustRun(t, c, "set -g prefix2 none")
	press(c, "Escape", "C-s")
	if c.prefix2Name != "" || c.table != "root" {
		t.Errorf("prefix2 %q, table %q", c.prefix2Name, c.table)
	}
}

func TestUnbind(t *testing.T) {
	c, _ := testClient(t, "")
	mustRun(t, c, "unbind -a")
	if n := len(c.tables.Find("prefix").List()); n != 0 {
		t.Errorf("%d prefix bindings after unbind -a", n)
	}
	if c.binding("root", "MouseDown1Pane") == nil || c.binding("copy-mode-vi", "q") == nil {
		t.Error("unbind -a touched other tables")
	}
	mustRun(t, c, "unbind -n MouseDown1Pane", "unbind -T copy-mode-vi q", "unbind F11")
	if c.binding("root", "MouseDown1Pane") != nil || c.binding("copy-mode-vi", "q") != nil {
		t.Error("unbind -n / -T didn't")
	}
	mustRun(t, c, "unbind -a -T copy-mode-vi", "unbind -q Nope", "unbind -q -T nosuch x")
	if n := len(c.tables.Find("copy-mode-vi").List()); n != 0 {
		t.Errorf("%d copy-mode-vi bindings", n)
	}
	for line, want := range map[string]string{
		"unbind Nope":          "unknown key: Nope",
		"unbind -T nosuch x":   "table nosuch doesn't exist",
		"unbind":               "missing key",
		"unbind -a x":          "key given with -a",
		"unbind -a -T nosuch2": "table nosuch2 doesn't exist",
	} {
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
	}
	// After unbind -a, the prefix still switches to the (empty) prefix
	// table, and a key there is swallowed.
	c2, rec := testClient(t, "")
	mustRun(t, c2, "unbind -a")
	press(c2, "C-b", "c")
	checkCalls(t, "after unbind -a", rec.calls)
}

// A bind whose commands can't all run is refused, and the key keeps its
// binding, as tmux does with an unknown command.
func TestRefusedBind(t *testing.T) {
	c, _ := testClient(t, "")
	for line, want := range map[string]string{
		"bind c nosuchcmd":                                           "unknown command: nosuchcmd",
		"bind c new -s x":                                            "not supported in trex: new-session",
		"bind c choose-tree":                                         "not supported in trex: choose-tree",
		"bind c split-window -l 1":                                   "command split-window: unknown flag -l (usage: split-window [-hv] [-c start-directory] [-t target-pane])",
		"bind c display a b":                                         "command display-message: too many arguments (need at most 1) (usage: display-message [-aCIjlNpv] [-c target-client] [-d delay] [-F format] [-t target-pane] [message])",
		`bind c if-shell "test -n x" "select-pane -L"`:               "if-shell without -F runs a shell command: not supported in trex",
		`bind c if -F "#{pane_current_path}" next`:                   "if-shell: unsupported format: #{pane_current_path}",
		`bind c if -F 1 "if 'true' next" prev`:                       "if-shell without -F runs a shell command: not supported in trex",
		`bind c if -F 1 "nosuch" prev`:                               "if-shell: unknown command: nosuch",
		"bind Nope test-next-window":                                 "unknown key: Nope",
		"bind None test-next-window":                                 "unknown key: None",
		`bind c "test-next-window ; new"`:                            "not supported in trex: new-session",
		"bind c test-next-window \\; run-shell 'echo hi'":            "not supported in trex: run-shell",
		"bind -n C-h if-shell '$is_vim' 'send C-h' 'select-pane -L'": "if-shell without -F runs a shell command: not supported in trex",
	} {
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
	}
	if b := c.binding("prefix", "c"); b == nil || b.Cmds.String() != "new-window" || b.Note != "Create a new window" {
		t.Errorf("c is bound to %+v", b)
	}
	if c.binding("root", "C-h") != nil {
		t.Error("C-h was bound in root")
	}
	// bind with no command changes nothing, as in tmux.
	mustRun(t, c, "bind c")
	if b := c.binding("prefix", "c"); b == nil || b.Cmds.String() != "new-window" {
		t.Errorf("bind c alone: %+v", b)
	}
}

func TestBind(t *testing.T) {
	c, rec := testClient(t, "")
	mustRun(t, c,
		`bind | split-window -h -c "#{pane_current_path}"`, // -c accepted, ignored
		`bind -N "Split and go left" S split-window \; select-pane -L`,
		`bind -n M-n test-next-window`,
		`bind -T copy-mode-vi v send -X begin-selection`,
		`bind -n -T mytable z test-next-window`, // -T wins over -n
		`bind m if -F "#{pane_in_mode}" "next" "prev"`,
		`bind Q "test-next-window ; test-previous-window"`,
		`bind 0x41 test-next-window`,
		`bind -n C-MouseDown1Pane test-next-window`,
	)
	for _, tc := range []struct{ table, key, cmds, note string }{
		{"prefix", "|", `split-window -h -c '#{pane_current_path}'`, ""},
		{"prefix", "S", "split-window ; select-pane -L", "Split and go left"},
		{"root", "M-n", "test-next-window", ""},
		{"copy-mode-vi", "v", "send -X begin-selection", ""},
		{"mytable", "z", "test-next-window", ""},
		{"prefix", "Q", "test-next-window ; test-previous-window", ""},
		{"prefix", "A", "test-next-window", ""},
		{"root", "C-MouseDown1Pane", "test-next-window", ""},
	} {
		b := c.binding(tc.table, tc.key)
		if b == nil || b.Cmds.String() != tc.cmds || b.Note != tc.note || b.Repeat {
			t.Errorf("%s %s: %+v", tc.table, tc.key, b)
		}
	}
	press(c, "M-n")
	checkCalls(t, "bind -n M-n", rec.calls, call{"session.focus_next_window", `{"session_id":"sess","wrap":true}`})
	rec.calls = nil
	press(c, "C-b", "|")
	checkCalls(t, "split with -c", rec.calls, call{"session.new_split", `{"anchor_id":"b0","direction":"horizontal","focus":true,"layout":` + shellJSON + `,"session_id":"sess","side":"after"}`})

	// A binding replaced without -N loses its note, as in tmux.
	mustRun(t, c, "bind S test-next-window")
	if b := c.binding("prefix", "S"); b.Note != "" {
		t.Errorf("note %q kept", b.Note)
	}
	// Help lists a user binding with its -N note, and not one without.
	mustRun(t, c, `bind -N "My own note" y test-next-window`, "bind w test-next-window", "list-keys -N")
	h := openedHelp(t, c)
	if !hasLine(h, "C-b y", "My own note") || hasLine(h, "C-b w", "") {
		t.Errorf("help %+v", h.lines)
	}
}

// Commands are looked up against tmux's names: none of these runs a
// different trex command.
func TestTmuxAliases(t *testing.T) {
	for line, want := range map[string]string{
		"new":        "not supported in trex: new-session",
		"new -s x":   "not supported in trex: new-session",
		"rotatew":    "not supported in trex: rotate-window",
		"clock":      "not supported in trex: clock-mode",
		"run 'ls'":   "not supported in trex: run-shell",
		"run 'x'":    "not supported in trex: run-shell",
		"set-hook x": "not supported in trex: set-hook",
		"sel":        "ambiguous command: sel, could be: select-layout, select-pane, select-window",
	} {
		c, rec := testClient(t, "")
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
		pump(c)
		checkCalls(t, line, rec.calls)
	}
	c, _ := testClient(t, "")
	mustRun(t, c, "display hello", "setw -g mode-keys vi", "set -g @x 1")
	if c.message != "hello" {
		t.Errorf("display: message %q", c.message)
	}
}

func TestSetOptionCommand(t *testing.T) {
	c, _ := testClient(t, "")
	for line, want := range map[string]string{
		"set -g nosuch 1":              "invalid option: nosuch",
		"set -g status-r x":            "ambiguous option: status-r",
		"set -g mouse maybe":           "bad value: maybe",
		"set -g escape-time abc":       "value is invalid: abc",
		"set -g base-index -1":         "value is too small: -1",
		"set -g mode-keys VI":          "unknown value: VI",
		"set -g prefix Nope":           "bad key: Nope",
		"set -g @q":                    "empty value",
		"set -gF @f '#{session_name}'": "set-option -F: trex doesn't expand formats: #{session_name}",
		"set -g @x a b":                "command set-option: too many arguments (need at most 2) (usage: set-option [-aFgopqsuUw] [-t target-pane] option [value])",
	} {
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
	}
	mustRun(t, c,
		"set -gq nosuch 1",
		"set -gF @f plain",
		"set -g history-limit 50000", // accepted, no effect
		"set -s escape-time 0",       // accepted, no effect
		"set -g mode-keys emacs",     // refused: stays vi
		"set -g renumber-windows off",
		"set -g status-style bg=red",
		"set -g @plugin tmux-plugins/tpm",
		"set -ga update-environment FOO",
		"setw -g automatic-rename on",
	)
	for name, want := range map[string]string{
		"@f": "plain", "history-limit": "50000", "escape-time": "0", "mode-keys": "vi",
		"renumber-windows": "on", "status-style": "bg=red", "@plugin": "tmux-plugins/tpm",
	} {
		if got := c.opt.String(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	// mouse applies at once, saying nothing.
	c.message = ""
	mustRun(t, c, "set -g mouse on")
	if !c.opt.Flag("mouse") || !c.mouseReporting || c.message != "" {
		t.Errorf("mouse: %v %v, message %q", c.opt.Flag("mouse"), c.mouseReporting, c.message)
	}
}

func TestDisplayTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := testClient(t, "")
		mustRun(t, c, "display first")
		if d := time.Until(c.msgUntil); d != messageTime {
			t.Errorf("default: shown for %v", d)
		}
		mustRun(t, c, "set -g display-time 500", "display second")
		if d := time.Until(c.msgUntil); d != 500*time.Millisecond {
			t.Errorf("500: shown for %v", d)
		}
		mustRun(t, c, "display -d 1200 third")
		if d := time.Until(c.msgUntil); d != 1200*time.Millisecond {
			t.Errorf("-d 1200: shown for %v", d)
		}
		mustRun(t, c, "set -g display-time 0", "display fourth")
		time.Sleep(time.Hour)
		synctest.Wait()
		pump(c)
		if m := c.statusModel(); m.Message != "fourth" {
			t.Errorf("display-time 0: message %q after an hour", m.Message)
		}
		press(c, "a")
		if m := c.statusModel(); m.Message != "" {
			t.Errorf("after a key: message %q", m.Message)
		}
		if err := runCmd(c, SrcPrompt, "display -d x y"); err == nil || err.Error() != "invalid delay: x" {
			t.Errorf("-d x: %v", err)
		}
		mustRun(t, c, "display '#{session_name}'") // shown as written
		if c.message != "#{session_name}" {
			t.Errorf("message %q", c.message)
		}
	})
}

func TestWordSeparators(t *testing.T) {
	c, _ := copyClient(t)
	mustRun(t, c, "set -g word-separators ' -'", "copy-mode")
	m := copyModeOf(t, c, "b0")
	if m.v.Separators != " -" {
		t.Errorf("separators %q", m.v.Separators)
	}
	mustRun(t, c, "set -g word-separators ''")
	if m.v.Separators != "" {
		t.Errorf("after a change: %q", m.v.Separators)
	}
}

// Rex's bindings that trex shadows are logged again when the prefix or
// the root table changes.
func TestShadowsRelogged(t *testing.T) {
	c, _ := testClient(t, "")
	c.setKeymap(keymapReply{Bindings: []rexBinding{
		{Keys: []string{"ctrl+a"}, Action: keymapForward, Source: "init.lua"},
		{Keys: []string{"alt+n"}, Action: keymapForward, Source: "init.lua"},
	}})
	if len(c.keymap.logged) != 0 {
		t.Fatalf("logged %q", c.keymap.logged)
	}
	mustRun(t, c, "set -g prefix C-a")
	if len(c.keymap.logged) != 1 || !strings.Contains(c.keymap.logged[0], "taken by trex's prefix key C-a") {
		t.Errorf("after set prefix: %q", c.keymap.logged)
	}
	mustRun(t, c, "bind -n M-n test-next-window")
	if len(c.keymap.logged) != 2 || !strings.Contains(c.keymap.logged[1], "shadowed by trex's root table binding for M-n") {
		t.Errorf("after bind -n: %q", c.keymap.logged)
	}
	mustRun(t, c, "unbind -n M-n", "set -g prefix2 M-n")
	if len(c.keymap.logged) != 2 || !strings.Contains(c.keymap.logged[1], "taken by trex's prefix key M-n") {
		t.Errorf("after prefix2: %q", c.keymap.logged)
	}
}

// The send-prefix rule (options.go): set -g prefix moves no binding, as
// in tmux; -prefix binds its key to send-prefix, and that binding follows
// later prefix changes until the user rebinds the key.
func TestSendPrefixRule(t *testing.T) {
	sendsOnTwice := func(t *testing.T, c *Client, rec *fakeLink, k string) {
		t.Helper()
		rec.calls = nil
		press(c, k, k)
		checkCalls(t, k+" twice", rec.calls, call{"client.key", keyJSON(t, k)})
		rec.calls = nil
	}
	// No flag: set -g prefix leaves C-b's send-prefix and binds nothing.
	c, rec := testClient(t, "")
	mustRun(t, c, "set -g prefix C-a")
	if b := c.binding("prefix", "C-b"); b == nil || !isSendPrefix(b) || c.binding("prefix", "C-a") != nil {
		t.Errorf("no flag: C-b %+v, C-a %+v", b, c.binding("prefix", "C-a"))
	}
	press(c, "C-a", "C-a") // the prefix again: still pending (tmux)
	if c.table != "prefix" {
		t.Errorf("C-a C-a with C-a unbound: table %q", c.table)
	}

	// -prefix c sets c's new-window aside; set -g prefix C-b moves the
	// send-prefix back to C-b and gives c its new-window again.
	c, rec = testClient(t, "c")
	if b := c.binding("prefix", "c"); b == nil || !isSendPrefix(b) || c.binding("prefix", "C-b") != nil {
		t.Fatalf("-prefix c: c %+v, C-b %+v", b, c.binding("prefix", "C-b"))
	}
	sendsOnTwice(t, c, rec, "c")
	mustRun(t, c, "set -g prefix C-b")
	if b := c.binding("prefix", "c"); b == nil || b.Cmds.String() != "new-window" || b.Note != "Create a new window" {
		t.Errorf("c after set prefix C-b: %+v", b)
	}
	sendsOnTwice(t, c, rec, "C-b")
	press(c, "C-b", "c")
	checkCalls(t, "C-b c", rec.calls, newCall)
	// It keeps following: to C-s, leaving C-b unbound.
	mustRun(t, c, "set -g prefix C-s")
	sendsOnTwice(t, c, rec, "C-s")
	if c.binding("prefix", "C-b") != nil {
		t.Error("C-b still bound")
	}
	// None removes it.
	mustRun(t, c, "set -g prefix None")
	if c.binding("prefix", "C-s") != nil {
		t.Error("C-s still bound after prefix None")
	}

	// Once the user rebinds the key, it is theirs: nothing follows.
	c, rec = testClient(t, "C-a")
	mustRun(t, c, "bind C-a test-next-window", "set -g prefix C-s")
	if b := c.binding("prefix", "C-a"); b == nil || b.Cmds.String() != "test-next-window" || c.binding("prefix", "C-s") != nil {
		t.Errorf("user's C-a %+v, C-s %+v", b, c.binding("prefix", "C-s"))
	}
	// A user's binding on the flag's key is never replaced: -prefix d
	// over a user's d isn't possible at startup, but a later move onto a
	// key the user bound keeps theirs.
	c, rec = testClient(t, "C-a")
	mustRun(t, c, "bind C-s test-next-window", "set -g prefix C-s")
	if b := c.binding("prefix", "C-s"); b.Cmds.String() != "test-next-window" {
		t.Errorf("C-s replaced: %+v", b)
	}

	// -prefix None: no prefix, and C-b goes to the pane.
	c, rec = testClient(t, "None")
	press(c, "C-b")
	checkCalls(t, "-prefix None, C-b", rec.calls, call{"client.key", keyJSON(t, "C-b")})
	if _, err := newClient(Options{Prefix: "ctrl+nope"}); err == nil || err.Error() != "prefix: unknown key: ctrl+nope" {
		t.Errorf("bad -prefix: %v", err)
	}
}

func TestAutomaticRename(t *testing.T) {
	c, _ := testClient(t, "")
	c.procs.blocks = map[string]*procEntry{"b1": {name: "vim"}}
	w := &c.view.Windows[1]
	if got := c.windowLabel(w); got != "vim" {
		t.Errorf("on: %q", got)
	}
	mustRun(t, c, "setw -g automatic-rename off")
	if got := c.windowLabel(w); got != "zsh" {
		t.Errorf("off: %q", got)
	}
	mustRun(t, c, "setw -g automatic-rename on")
	if got := c.windowLabel(w); got != "vim" {
		t.Errorf("on again: %q", got)
	}
}

// set-clipboard as tmux 3.8 takes it (measured): on forwards programs'
// copies and copy mode's, external only copy mode's, off neither. Copy
// mode's y copies (or not) and leaves either way.
func TestSetClipboardOption(t *testing.T) {
	for _, tc := range []struct {
		mode            string
		program, copied bool
	}{{"on", true, true}, {"external", false, true}, {"off", false, false}} {
		c, _ := copyClient(t)
		mustRun(t, c, "set -s set-clipboard "+tc.mode)
		c.programClipboard("b0", []byte(`{"id":1,"text":"prog","bytes":4}`))
		if queued := c.oob.seq[outClipboard] != nil; queued != tc.program {
			t.Errorf("%s: program copy queued %v", tc.mode, queued)
		}
		s := c.r.(*fakeScreen)
		mustRun(t, c, "copy-mode")
		press(c, "k", "V", "y")
		copied := slices.ContainsFunc(s.sent, func(b []byte) bool { return strings.Contains(string(b), "\x1b]52;") })
		if copied != tc.copied || c.paneModes["b0"] != nil {
			t.Errorf("%s: copy mode's copy sent %v (sent %q), mode %v", tc.mode, copied, s.sent, c.paneModes["b0"])
		}
	}
}

// set-titles off stops titles being queued; the title pushed before is
// still popped at exit; -title=false wins over set-titles on.
func TestSetTitles(t *testing.T) {
	c := titleClient(t, "vim", "")
	mustDraw(t, c)
	if got := sent(c); len(got) != 1 {
		t.Fatalf("first frame sent %q", got)
	}
	mustRun(t, c, "set -g set-titles off")
	setPaneTitle(t, c, "b0", "nvim")
	for range 3 {
		mustDraw(t, c)
	}
	if got := sent(c); len(got) != 1 {
		t.Errorf("titles off: sent %q", got)
	}
	c.finish(errDetached)
	if got := sent(c); len(got) != 2 || got[1] != render.TitlePop {
		t.Errorf("at exit: sent %q", got)
	}
	c2, _ := testClient(t, "")
	mustRun(t, c2, "set -g set-titles on")
	if c2.titles() {
		t.Error("-title=false lost to set-titles on")
	}
}
