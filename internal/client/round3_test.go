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
		`if -F '#{pane_in_mode}' '%%' 'display notmode'`,
		`test-next-window %%`,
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
		`command-prompt '%%'`:            "template: in a nested command-prompt's template (%%)",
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
	l, _ := commands.Parse("if -F 1 test-next-window")
	l[0].Args = nil
	if err := c.runList(c.newCtx(SrcPrompt), l); err == nil {
		t.Error("if-shell with no Args ran")
	}
}

func TestIfShellFormatChecks(t *testing.T) {
	c, _ := testClient(t, "")
	for line, want := range map[string]string{
		`bind x if -F '#{pane_in_mode' new-window`:   "if-shell: unterminated format: #{pane_in_mode",
		`bind x if -F '#{m:#{pane_in_mode},1}' next`: "if-shell: unsupported format: #{m:#{pane_in_mode},1}",
		`bind x if -F '#{||:1,#{alternate_on' next`:  "if-shell: unterminated format: #{||:1,#{alternate_on",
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
	mustRun(t, c, "bind -n M-Left test-next-window", "bind -n k test-previous-window", "copy-mode")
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

// The prefix then a key the prefix table lacks runs the root table's
// binding, in copy mode or not (tmux 3.8); one neither binds is
// swallowed.
func TestPrefixThenRoot(t *testing.T) {
	c, rec := copyClient(t)
	mustRun(t, c, "bind -n F7 test-next-window")
	press(c, "C-b", "F7")
	checkCalls(t, "C-b F7", rec.calls, nextCall)
	rec.calls = nil
	press(c, "C-b", "F8")
	checkCalls(t, "C-b F8", rec.calls)
	mustRun(t, c, "copy-mode")
	press(c, "C-b", "F7")
	checkCalls(t, "C-b F7 in copy mode", rec.calls, nextCall)
	if c.paneModes["b0"] == nil || c.table != "root" {
		t.Errorf("mode %v, table %q", c.paneModes["b0"], c.table)
	}
}

// bind's words split at a ; ending a word, as tmux does.
func TestBindSemicolonWords(t *testing.T) {
	c, _ := testClient(t, "")
	mustRun(t, c, `bind x display a\; display b`, `bind y display "a;"`, `bind z '#;'`)
	for k, want := range map[string]string{"x": "display a ; display b", "y": "display a", "z": ""} {
		if b := c.binding("prefix", k); b == nil || b.Cmds.String() != want {
			t.Errorf("%s: %+v", k, b)
		}
	}
	if err := runCmd(c, SrcPrompt, `bind x '; display a'`); err == nil || err.Error() != "syntax error" {
		t.Errorf("leading ;: %v", err)
	}
}

// set -u goes back to a flag's startup value; Check refuses no value
// for an option that doesn't toggle, and an empty name.
func TestUnsetToStartup(t *testing.T) {
	c, _ := testClient(t, "C-a")
	mustRun(t, c, "set -g prefix C-s", "set -gu prefix")
	if c.prefixName != "C-a" {
		t.Errorf("prefix after -u: %q", c.prefixName)
	}
	mustRun(t, c, "set -g mouse on", "set -gu mouse")
	if c.opt.Flag("mouse") {
		t.Error("mouse after -u isn't -mouse's off")
	}
	for line, want := range map[string]string{
		"bind x set -g prefix": "empty value",
		"bind x set -g '' x":   "invalid option: ",
		"set -g prefix":        "empty value",
	} {
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
	}
	mustRun(t, c, "bind x set -g mouse")
}

// A name with what the parser expands or groups ($, ~, { }, a trailing
// backslash) reaches the server exactly, typed into prefix , or $ or
// shown there (the templates' answers are quoted for where they go).
func TestRenamePromptExpansionSafe(t *testing.T) {
	for _, name := range []string{"$HOME", "${HOME}x", "~", "~/x", "a{b}", "{", "}", `x\`, `\`, "$", "%if 1", "a\\\nb"} {
		for _, k := range []string{",", "$"} {
			c, rec := testClient(t, "")
			press(c, "C-b", k, "C-u")
			typeText(c, strings.ReplaceAll(name, "\n", ""))
			press(c, "Enter")
			want := []labelCall{{"w0", strings.ReplaceAll(name, "\n", "")}}
			if k == "$" {
				want = []labelCall{{"", strings.ReplaceAll(name, "\n", "")}}
			}
			if got := labelCalls(t, rec.calls); !slices.Equal(got, want) || len(rec.calls) != 1 {
				t.Errorf("%s %q: sent %v, message %q", k, name, rec.calls, c.message)
			}
		}
	}
}

// A template nesting its answer in an if-shell's double quotes: the
// answer arrives as one argument, unexpanded.
func TestPromptNestedAnswer(t *testing.T) {
	c, _ := testClient(t, "")
	for _, answer := range []string{`' ; test-prompt-record INJECTED ; display '`, "$HOME", "~", "}", `x\`} {
		promptRecord = nil
		openPrompt(t, c, `command-prompt "if -F 1 \"test-prompt-record '%%'\""`)
		typeText(c, answer)
		press(c, "Enter")
		pump(c)
		if !slices.Equal(promptRecord, []string{answer}) {
			t.Errorf("%q: recorded %q, message %q", answer, promptRecord, c.message)
		}
	}
}
