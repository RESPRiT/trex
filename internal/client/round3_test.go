package client

import (
	"slices"
	"strings"
	"testing"

	"github.com/RESPRiT/trex/internal/command"
)

// command-prompt templates: a command the answer reaches is judged only
// by its name (when the answer isn't in it); one it doesn't reach is
// resolved and checked; the template must split.
func TestCommandPromptTemplates(t *testing.T) {
	c, _ := testClient(t, "")
	for _, tmpl := range []string{
		`select-pane -%%`,
		`send-keys -X %%`,
		`command-prompt '%%'`,
		`if -F '#{pane_in_mode}' '%%' 'display notmode'`,
		`next-window %%`,
		`%%`, `%1`, `%9`, `%1 %2 %3 %4 %5 %6 %7 %8 %9`, `%%%`, `display '%%'`, `display "%%"`,
		`select-window -t %1`, `rename-window -- '%%'`, `rename-window "%%" ; display done`,
		`send -X -N %% cursor-up`, `%% ; display done`,
	} {
		if err := runCmd(c, SrcPrompt, "bind x command-prompt "+quoteWord(tmpl)); err != nil {
			t.Errorf("%s: %v", tmpl, err)
		}
	}
	for tmpl, want := range map[string]string{
		`nosuch %%`:                      "unknown command: nosuch",
		`choose-tree %%`:                 "not supported in trex: choose-tree",
		`split-window -l 1 ; display %%`: "command split-window: unknown flag -l (usage: split-window [-hv] [-c start-directory] [-t target-pane])",
		`display a ; send-keys C-l`:      "send-keys: only -X and -M are supported",
		`rename-window 'a`:               "unterminated single quote",
		`if -F '#{nope}' '%%'`:           "", // reached: only the name is judged
	} {
		err := runCmd(c, SrcPrompt, "bind x command-prompt "+quoteWord(tmpl))
		if want == "" && err != nil || want != "" && (err == nil || err.Error() != want) {
			t.Errorf("%s: %v, want %q", tmpl, err, want)
		}
	}
	// The defaults still bind: prefix , $ : and copy mode's search.
	for _, k := range [][2]string{{"prefix", ","}, {"prefix", "$"}, {"prefix", ":"}, {"copy-mode-vi", "/"}, {"copy-mode-vi", "?"}} {
		b := c.binding(k[0], k[1])
		if b == nil {
			t.Errorf("%s %s isn't bound", k[0], k[1])
			continue
		}
		if _, err := commands.Parse(b.Cmds.String()); err != nil {
			t.Errorf("%s %s: %v", k[0], k[1], err)
		}
	}
}

func quoteWord(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Answered, a template whose answer is a flag runs: select-pane -L.
func TestCommandPromptAnswered(t *testing.T) {
	c, rec := testClient(t, "")
	mustRun(t, c, `bind x command-prompt -p dir "select-pane -%%"`)
	press(c, "C-b", "x")
	typeText(c, "L")
	press(c, "Enter")
	pump(c)
	checkCalls(t, "select-pane -L", rec.calls, call{"session.focus_direction", `{"direction":"left","session_id":"sess","wrap":true}`})
}

// Values trex set at startup aren't the user's: -o works on them.
func TestOnlyIfUnsetFresh(t *testing.T) {
	for _, flag := range []string{"", "C-a"} {
		c, _ := testClient(t, flag)
		mustRun(t, c, "set -o mouse on", "set -o prefix C-s")
		if err := runCmd(c, SrcPrompt, "set -o mouse off"); err == nil || err.Error() != "already set: mouse" {
			t.Errorf("-prefix %q: -o after set: %v", flag, err)
		}
	}
}

// A note or repeat flag alone on the key -prefix bound keeps it trex's:
// it still follows the prefix.
func TestSendPrefixNoteKeepsIt(t *testing.T) {
	c, rec := testClient(t, "d")
	mustRun(t, c, "bind -N note d", "bind -r d", "set -g prefix C-x")
	if b := c.binding("prefix", "d"); b == nil || b.Cmds.String() != "detach-client" {
		t.Errorf("d: %+v", b)
	}
	press(c, "C-x", "C-x")
	checkCalls(t, "C-x C-x", rec.calls, call{"client.key", keyJSON(t, "C-x")})
}

// display-message looks a pane up only for text with a #.
func TestDisplayNoPaneLookup(t *testing.T) {
	c, _ := testClient(t, "")
	mustRun(t, c, "display -t 99 hello")
	if c.message != "hello" {
		t.Errorf("message %q", c.message)
	}
	if err := runCmd(c, SrcPrompt, "display -t 99 '#S'"); err == nil {
		t.Error("#S with a bad -t: no error")
	}
}

// Checks are safe on empty Args, as Exec gives a command without any.
func TestChecksEmptyArgs(t *testing.T) {
	for _, s := range commands.Specs() {
		if s.Check == nil {
			continue
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s: Check panics on empty Args: %v", s.Name, r)
				}
			}()
			s.Check(&command.Args{})
		}()
	}
	c, _ := testClient(t, "")
	l, _ := commands.Parse("if -F 1 next-window")
	l[0].Args = nil
	if err := c.runList(c.newCtx(SrcPrompt), l); err == nil {
		t.Error("if-shell with no Args ran")
	}
}

func TestIfShellFormatChecks(t *testing.T) {
	c, _ := testClient(t, "")
	for line, want := range map[string]string{
		`bind x if -F '#{pane_in_mode' new-window`:    "if-shell: unterminated format: #{pane_in_mode",
		`bind x if -F '#{==:#{pane_in_mode},1}' next`: "if-shell: unsupported format: #{==:#{pane_in_mode},1}",
		`bind x if -F '#{||:1,#{alternate_on' next`:   "if-shell: unterminated format: #{||:1,#{alternate_on",
	} {
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
	}
}

// A key the mode's table doesn't bind runs the root table's binding, as
// tmux does; one bound in both runs the mode's; one bound in neither is
// swallowed. The prefix still comes first.
func TestRootFromMode(t *testing.T) {
	c, rec := copyClient(t)
	mustRun(t, c, "bind -n M-Left next-window", "bind -n k previous-window", "copy-mode")
	m := copyModeOf(t, c, "b0")
	press(c, "M-Left")
	checkCalls(t, "M-Left in copy mode", rec.calls, nextCall)
	rec.calls = nil
	before := m.v.Cursor()
	press(c, "k", "F7")
	if m.v.Cursor() == before {
		t.Error("k didn't move copy mode's cursor")
	}
	checkCalls(t, "k and F7 in copy mode", rec.calls)
	press(c, "C-b", "c")
	checkCalls(t, "prefix in copy mode", rec.calls, newCall)
	if c.paneModes["b0"] == nil {
		t.Error("copy mode left")
	}
}

// A prefix a legacy terminal can't send warns.
func TestPrefixWarning(t *testing.T) {
	for line, want := range map[string]string{
		"set -g prefix C-A":      "prefix C-S-a: only terminals with the kitty keyboard protocol send this key",
		"set -g prefix C-i":      "prefix C-i: only terminals with the kitty keyboard protocol send this key",
		"set -g prefix C-m":      "prefix C-m: only terminals with the kitty keyboard protocol send this key",
		"set -g prefix C-[":      "prefix C-[: only terminals with the kitty keyboard protocol send this key",
		"set -g prefix2 M-C-S-x": "prefix2 C-M-S-x: only terminals with the kitty keyboard protocol send this key",
		"set -g prefix C-a":      "",
		"set -g prefix M-a":      "",
	} {
		c, _ := testClient(t, "")
		mustRun(t, c, line)
		if c.message != want {
			t.Errorf("%s: message %q, want %q", line, c.message, want)
		}
	}
	c, _ := testClient(t, "C-S-b")
	if !strings.Contains(c.message, "prefix C-S-b: only terminals") {
		t.Errorf("-prefix C-S-b: %q", c.message)
	}
}

// set-option is refused at the bind when it can only fail.
func TestSetOptionBindCheck(t *testing.T) {
	c, _ := testClient(t, "")
	for line, want := range map[string]string{
		"bind x set -g nosuchoption 1": "invalid option: nosuchoption",
		"bind x set -g prefix bogus":   "bad key: bogus",
		"bind x set -g mouse maybe":    "bad value: maybe",
		"bind x set -gF @x '#{a}'":     "set-option -F: trex doesn't expand formats: #{a}",
	} {
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
	}
	mustRun(t, c, "bind x set -gq nosuchoption 1", "bind y set -g mouse", "bind z set -ga status-left x")
	if b := c.binding("prefix", "x"); b == nil {
		t.Error("-q bind refused")
	}
	if got := slices.Collect(func(yield func(string) bool) {
		for _, k := range []string{"x", "y", "z"} {
			if c.binding("prefix", k) != nil && !yield(k) {
				return
			}
		}
	}); len(got) != 3 {
		t.Errorf("bound %v", got)
	}
}
