package client

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/keys"
)

var (
	nextW = call{"session.focus_next_window", `{"session_id":"sess","wrap":true}`}
	prevW = call{"session.focus_previous_window", `{"session_id":"sess","wrap":true}`}
	newW  = call{"session.new_window", `{"layout":` + shellJSON + `,"session_id":"sess"}`}
)

// if-shell -F runs the branch the condition picks, right after itself
// and before the rest of the list.
func TestIfShell(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []call
		err  string
	}{
		{`if -F 1 test-next-window test-previous-window`, []call{nextW}, ""},
		{`if-shell -F 0 test-next-window test-previous-window`, []call{prevW}, ""},
		{`if -F 0 test-next-window`, nil, ""},
		{`if -F "" test-next-window; new-window`, []call{newW}, ""},
		{`if -F 1 "test-next-window; new-window"; test-previous-window`, []call{nextW, newW, prevW}, ""},
		// Nested, each running before what follows it.
		{`if -F 1 "if -F 0 'test-next-window' 'new-window'; test-next-window"; test-previous-window`, []call{newW, nextW, prevW}, ""},
		{`if -F '#{||:0,#{&&:1,1}}' "if -F '#{!:1}' 'test-next-window'"; test-previous-window`, []call{prevW}, ""},
		// A branch that fails stops the list there: an error before the
		// list waits for a view is returned, and one after it is shown.
		{`if -F 1 "test-fail; new-window"; test-previous-window`, nil, "failed"},
		{`if -F 1 "test-next-window; test-fail; new-window"; test-previous-window`, []call{nextW}, "shown: failed"},
		{`if -F 1 "test-next-window; no-such-command"; test-previous-window`, nil, "if-shell: unknown command: no-such-command"},
		// Refused before anything runs (checkIfShell).
		{`test-next-window; if-shell 1 new-window; test-previous-window`, nil, "if-shell without -F runs a shell command: not supported in trex"},
		{`if -F 1`, nil, "command if-shell: too few arguments"},
		{`if -F -t = 1 test-next-window`, nil, "if-shell: no mouse target"},
	} {
		c, rec := testClient(t, "ctrl+b")
		err := runCmd(c, SrcPrompt, tc.line)
		pump(c) // the rest after a view-changing command (waitView)
		if shown, ok := strings.CutPrefix(tc.err, "shown: "); ok {
			if err != nil || c.message != shown {
				t.Errorf("%s: error %v, message %q, want %q shown", tc.line, err, c.message, shown)
			}
		} else if (err == nil) != (tc.err == "") || err != nil && !strings.HasPrefix(err.Error(), tc.err) {
			t.Errorf("%s: error %v, want %q", tc.line, err, tc.err)
		}
		checkCalls(t, tc.line, rec.calls, tc.want...)
	}
}

// A branch that suspends holds up the rest of the list until resumed;
// quitting in a branch stops everything.
func TestIfShellSuspendAndQuit(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	if err := runCmd(c, SrcPrompt, `if -F 1 "test-next-window; test-suspend; new-window"; test-previous-window`); err != nil {
		t.Fatal(err)
	}
	pump(c) // test-next-window's view (waitView)
	checkCalls(t, "before resume", rec.calls, nextW)
	lastResume()
	pump(c)
	checkCalls(t, "after resume", rec.calls, nextW, newW, prevW)

	// Suspending in a nested branch.
	rec.calls = nil
	runCmd(c, SrcPrompt, `if -F 1 "if -F 1 'test-suspend; test-next-window'; new-window"; test-previous-window`)
	checkCalls(t, "nested, before resume", rec.calls)
	lastResume()
	pump(c)
	pump(c) // each command's view in turn (waitView)
	checkCalls(t, "nested, after resume", rec.calls, nextW, newW, prevW)

	rec.calls = nil
	if err := runCmd(c, SrcConfig, `if -F 1 "detach-client; test-next-window"; test-previous-window`); err != nil {
		t.Fatal(err)
	}
	if c.quit != errDetached || len(rec.calls) != 0 {
		t.Errorf("quit in a branch: quit %v, calls %v", c.quit, rec.calls)
	}
}

// The condition's variables, for the pane -t names or the binding's.
func TestCondFormat(t *testing.T) {
	c, _ := mouseClient(t) // b0, b1, b2 in mode 1002
	c.panes["b1"] = &paneState{p: modePane(t, "b1", "\x1b[?1049h")}
	c.panes["b2"] = &paneState{}
	c.paneModes["b0"] = &fakePaneMode{table: "copy-mode-vi"}
	for _, tc := range []struct{ s, block, want, err string }{
		{"#{pane_in_mode}", "b0", "1", ""},
		{"#{pane_in_mode}", "b1", "0", ""},
		{"#{alternate_on}", "b0", "0", ""},
		{"#{alternate_on}", "b1", "1", ""},
		{"#{mouse_any_flag}", "b0", "1", ""},
		{"#{mouse_any_flag}", "b1", "0", ""},
		{"#{mouse_any_flag}", "b2", "", ""}, // no mirror
		{"#{alternate_on}", "", "", ""},
		{"#{pane_in_mode}", "", "", ""},
		{"#{||:#{alternate_on},#{pane_in_mode},#{mouse_any_flag}}", "b1", "1", ""},
		{"#{&&:#{alternate_on},#{pane_in_mode}}", "b1", "0", ""},
		{"#{!:#{pane_in_mode}}", "b1", "1", ""},
		{"#{||:#{pane_in_mode},#{mouse_any_flag}}", "b2", "0", ""},
		{"#{||:}", "b0", "0", ""},
		{"#{&&:}", "b0", "0", ""},   // an empty argument is false
		{"#{||:00}", "b0", "1", ""}, // an argument is false only empty or 0
		{"#{!:a,b}", "b0", "0", ""},
		{"a#{pane_in_mode}b", "b0", "a1b", ""},
		{"plain", "b0", "plain", ""},
		// Unterminated: nothing (false).
		{"#{pane_in_mode", "b0", "", ""},
		{"#{||:#{pane_in_mode},#{!:#{||:0,0}}", "b1", "", ""},
		{"#{!:1", "b1", "", ""},
		{"1#{pane_in_mode", "b1", "1", ""}, // what comes before is kept, as tmux
		{"a#{||:1,#{pane_in_mode}", "b1", "a", ""},
		{"#漢", "b0", "#漢", ""}, // a # before what tmux gives no meaning is itself (measured)
		// Anything else is unsupported, and says what.
		{"#{pane_index}", "b0", "", "unsupported format: #{pane_index}"},
		{"#{pane_active}", "b0", "", "unsupported format: #{pane_active}"},
		{"#{?pane_in_mode,yes,no}", "b0", "yes", ""},
		{"#{?pane_in_mode,yes,no}", "b1", "no", ""},
		{"#{?1,yes,no}", "b0", "", "unsupported format: #{1}"},                               // a condition without # is a variable's name
		{"#{?pane_in_mode,#{pane_index},no}", "b1", "", "unsupported format: #{pane_index}"}, // a branch not taken too
		{"#{?pane_in_mode}", "b0", "", "#{?...} takes a condition and a value"},
		{"#{==:1,1}", "b0", "1", ""},
		{"#{!=:1,1}", "b0", "0", ""},
		{"#{==:a,#{pane_in_mode}}", "b0", "0", ""},
		{"#{m:1,1}", "b0", "1", ""},
		{"#{m/x:1,1}", "b0", "", "unsupported format: #{m/x:...}"},
		{"#{!!:1}", "b0", "1", ""},
		{"#{m/r:copy,#{pane_mode}}", "b0", "", "unsupported format: #{pane_mode}"},
		{"#P", "b0", "", "unsupported format: #P"},
		{"x##", "b0", "x#", ""},
		{"#S", "b0", "", "unsupported format: #S"},
		{"#(true)", "b0", "", "unsupported format: #("},
		{"#", "b0", "", "unsupported format: #"},
		{"#{||:1,#{pane_active}}", "b0", "", "unsupported format: #{pane_active}"},
	} {
		got, err := c.condFormat(tc.s, tc.block)
		if got != tc.want || (err == nil) != (tc.err == "") || err != nil && err.Error() != tc.err {
			t.Errorf("%q for %q: %q, %v; want %q, %q", tc.s, tc.block, got, err, tc.want, tc.err)
		}
	}
}

// The condition is true unless it expands to nothing or starts with 0,
// as tmux's if-shell -F has it.
func TestCondTruth(t *testing.T) {
	c, _ := mouseClient(t)
	for s, want := range map[string]bool{"1": true, "x": true, "10": true, " 0": true,
		"": false, "0": false, "00": false, "0x": false, "#{pane_in_mode": false, "#{pane_in_mode}": false,
		"1#{pane_in_mode": true} {
		if got, err := c.condTrue(s, "b0"); got != want || err != nil {
			t.Errorf("%q: %v, %v; want %v", s, got, err, want)
		}
	}
}

// Nesting is capped, and the cost is linear in the input.
func TestCondBounded(t *testing.T) {
	c, _ := mouseClient(t)
	nest := func(n int) string { return strings.Repeat("#{!:", n) + "1" + strings.Repeat("}", n) }
	if got, err := c.condFormat(nest(32), "b0"); got != "1" || err != nil {
		t.Errorf("32 deep: %q, %v", got, err)
	}
	if _, err := c.condFormat(nest(33), "b0"); err == nil || !strings.Contains(err.Error(), "nested too deep") {
		t.Errorf("33 deep: %v", err)
	}
	for _, s := range []string{nest(1_000_000), "#{||:" + strings.Repeat("0,", 1_000_000) + "1}",
		strings.Repeat("#{pane_in_mode}", 200_000), strings.Repeat("#{||:0,", 30) + strings.Repeat("x", 1_000_000)} {
		start := time.Now()
		c.condFormat(s, "b0")
		if d := time.Since(start); d > time.Second {
			t.Errorf("%d bytes took %v", len(s), d)
		}
	}
}

// if-shell fails on an unsupported format, naming it.
func TestIfShellUnsupported(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	err := runCmd(c, SrcPrompt, `if -F "#{pane_active}" test-next-window test-previous-window; new-window`)
	if err == nil || err.Error() != "if-shell: unsupported format: #{pane_active}" || len(rec.calls) != 0 {
		t.Errorf("error %v, calls %v", err, rec.calls)
	}
}

// mouse_any_flag and the forwarding oracle agree: wherever the terminal
// would report the wheel or a press, the flag is on, so the default
// bindings never enter copy mode over a program that wants the mouse.
// Where the flag is on but the event isn't reported (X10 has no wheel),
// the binding forwards and nothing is sent.
func TestMouseAnyFlagMatchesOracle(t *testing.T) {
	for _, tc := range []struct {
		setup string
		flag  string
		wheel bool
	}{
		{modeNone, "0", false},
		{modeX10, "1", false},
		{"\x1b[?1000h", "1", true},
		{modeNormal, "1", true},
		{modeButton, "1", true},
		{modeAny, "1", true},
		{"\x1b[?1000h\x1b[?1002h\x1b[?1002l", "0", false},
		{"\x1b[?1002h\x1b[?1003h\x1b[?1003l", "0", false},
		{"\x1b[?1000h\x1b[?1006h\x1b[?9l", "0", false},
		{"\x1b[?1049h", "0", false},
		{"\x1b[?1049h\x1b[?1000h", "1", true},
	} {
		c, _ := mouseClient(t)
		c.panes["b0"] = &paneState{p: modePane(t, "b0", tc.setup)}
		flag, _ := c.condFormat("#{mouse_any_flag}", "b0")
		wheel := c.wouldReport("b0", &mouseEvent{Kind: keys.WheelUp, Button: uv.MouseWheelUp, Target: "b0"})
		press := c.wouldReport("b0", &mouseEvent{Kind: keys.MouseDown, Button: left, Target: "b0"})
		if flag != tc.flag || wheel != tc.wheel {
			t.Errorf("%q: flag %s wheel %v, want %s %v", tc.setup, flag, wheel, tc.flag, tc.wheel)
		}
		if (wheel || press) && flag != "1" {
			t.Errorf("%q: reported (wheel %v, press %v) with the flag off", tc.setup, wheel, press)
		}
	}
}

// A select-pane of a block whose focus call is in flight sends nothing;
// the state is cleared by the answer, by a view that shows the focus,
// and doesn't count on a later connection.
func TestSelectPaneFocusDedupe(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	sel := func(src Source, block string) {
		t.Helper()
		x := c.newCtx(src, withPane(block))
		l, _ := commands.Parse("select-pane")
		if err := c.runList(x, l); err != nil {
			t.Fatal(err)
		}
	}
	sel(SrcKey, "b2")
	sel(SrcKey, "b2")
	checkCalls(t, "in flight", rec.calls, focusCall("b2"))
	sel(SrcKey, "b0") // focused in the view, but b2's call will move focus: sent
	sel(SrcKey, "b1") // another block: sent
	sel(SrcKey, "b2")
	checkCalls(t, "other blocks", withoutResizes(rec.calls), focusCall("b2"), focusCall("b0"), focusCall("b1"), focusCall("b2"))

	// The answer clears it (the fake answers at once; the loop takes it).
	rec.calls = nil
	pump(c)
	sel(SrcKey, "b2")
	checkCalls(t, "after the answer", rec.calls, focusCall("b2"))

	// A view that shows the focus clears it.
	rec.calls = nil
	c.view.Windows[0].FocusedBlockID = "b2"
	c.applyView()
	c.view.Windows[0].FocusedBlockID = "b0"
	c.applyView()
	sel(SrcKey, "b2")
	checkCalls(t, "after a view showed it", rec.calls, focusCall("b2"))

	// On a later connection it counts for nothing.
	pump(c)
	rec.calls = nil
	c.focusing.block = "b2" // as if still in flight when the link went
	c.setLink(rec, "me")
	sel(SrcKey, "b2")
	checkCalls(t, "after a reconnect", rec.calls, focusCall("b2"))

	// A call not counted (not the user's here) isn't tracked.
	rec.calls = nil
	pump(c)
	sel(SrcModeKey, "b2")
	sel(SrcModeKey, "b2")
	checkCalls(t, "not use", rec.calls, focusCall("b2"), focusCall("b2"))
	if n := c.viewCalls; n != 0 {
		t.Errorf("%d view calls counted after their answers", n)
	}
}

// Any other view-changing call (which may move focus) invalidates the
// focus call in flight: select-pane of its block sends again. (A window
// change in trex makes no call, so it doesn't: the call in flight still
// focuses the block, and trex shows its window again.)
func TestFocusDedupeInvalidated(t *testing.T) {
	for _, other := range []string{"select-pane -R", "select-pane -t :.+", "test-next-window", "select-pane -t =", "split-window"} {
		c, rec := testClient(t, "ctrl+b")
		c.opts.Mouse, c.mouseReporting = true, true
		sel := func(line string) {
			t.Helper()
			x := c.newCtx(SrcKey, withPane("b2"))
			x.Mouse = &mouseEvent{Hit: hit{Kind: hitPane, Block: "b0"}}
			l, err := commands.Parse(line)
			if err != nil {
				t.Fatal(err)
			}
			c.runList(x, l)
		}
		sel("select-pane")
		sel(other)
		rec.calls = nil
		sel("select-pane")
		if len(rec.calls) != 1 || rec.calls[0] != focusCall("b2") {
			t.Errorf("after %s: %v, want a focus of b2", other, rec.calls)
		}
	}
}

// An error never cuts a character in two.
func TestCondErrorUTF8(t *testing.T) {
	c, _ := mouseClient(t)
	for _, s := range []string{"#{" + strings.Repeat("a", 39) + "漢漢}", "#{" + strings.Repeat("a", 199) + "é}", "x#{\xff}"} {
		_, err := c.condFormat(s, "b0")
		if err == nil || !utf8.ValidString(err.Error()) {
			t.Errorf("%q: %q", s, err)
		}
	}
}
