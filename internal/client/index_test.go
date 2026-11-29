package client

import (
	"strconv"
	"testing"
)

// base-index and pane-base-index number windows and panes everywhere a
// number shows or is read: the status line, the title, #I and #P, every
// numeric target form, and prefix 0 to 9; a change renumbers at once.
func TestBaseIndexes(t *testing.T) {
	for _, base := range []int{0, 1, 5} {
		n := func(pos int) string { return strconv.Itoa(base + pos) }
		c, rec := testClient(t, "ctrl+b")
		mustRun(t, c, "set -g base-index "+n(0), "setw -g pane-base-index "+n(0))

		if m := c.statusModel(); m.Base != base {
			t.Errorf("base %d: status Base %d", base, m.Base)
		}
		if got, want := c.titleString(), "work:"+n(0)+":one"; got != want {
			t.Errorf("base %d: title %q, want %q", base, got, want)
		}
		if got, want := c.expandFormats("#I.#P #I", "b2"), n(0)+"."+n(1)+" "+n(0); got != want {
			t.Errorf("base %d: #I.#P %q, want %q", base, got, want)
		}
		if got, want := c.expandFormats("#I.#P", "b1"), n(1)+"."+n(0); got != want {
			t.Errorf("base %d: b1's #I.#P %q, want %q", base, got, want)
		}

		x := &Ctx{c: c}
		for target, want := range map[string]string{
			n(0): "w0", n(1): "w1", ":" + n(1): "w1", ":=" + n(0): "w0", "=" + n(1): "w1", "work:" + n(1): "w1",
			"^": "w0", "{end}": "w1", "{start}": "w0",
		} {
			if w, err := findWindow(x.targetEnv(), target); err != nil || w.WindowID != want {
				t.Errorf("base %d: window %q: %v, want %s", base, target, winOrErr(w, err), want)
			}
		}
		bad := []string{n(2), ":=" + n(2)}
		if base > 0 {
			bad = append(bad, strconv.Itoa(base-1), ":="+strconv.Itoa(base-1))
		}
		for _, target := range bad {
			if w, err := findWindow(x.targetEnv(), target); err == nil {
				t.Errorf("base %d: window %q found %s", base, target, w.WindowID)
			}
		}
		for target, want := range map[string]string{
			"." + n(0): "b0", "." + n(1): "b2", n(1): "b2", ":." + n(1): "b2", ":" + n(1) + "." + n(0): "b1",
			"=" + n(0) + "." + n(1): "b2", "work:" + n(0) + "." + n(0): "b0",
		} {
			if w, b, err := findPane(x.targetEnv(), target); err != nil || b != want {
				t.Errorf("base %d: pane %q: %v, want %s", base, target, paneOrErr(w, b, err), want)
			}
		}
		bad = []string{"." + n(2), ":" + n(1) + "." + n(1)}
		if base > 0 {
			bad = append(bad, "."+strconv.Itoa(base-1))
		}
		for _, target := range bad {
			if _, b, err := findPane(x.targetEnv(), target); err == nil {
				t.Errorf("base %d: pane %q found %s", base, target, b)
			}
		}

		mustRun(t, c, "select-window -t "+n(1))
		if c.win != "w1" {
			t.Errorf("base %d: select-window -t %s: trex's window %s, want w1", base, n(1), c.win)
		}

		// prefix 0 to 9 are select-window -t :=N whatever base-index is,
		// as in tmux: with base 1, prefix 1 is the first window and
		// prefix 0 finds none.
		for k := 0; k <= 9; k++ {
			setWin(c, "w1")
			rec.calls = nil
			c.message = ""
			press(c, "ctrl+b", strconv.Itoa(k))
			want := ""
			switch k {
			case base:
				want = "w0"
			case base + 1:
				want = "w1"
			}
			if fw := focusWindows(rec.calls); len(fw) != 0 {
				t.Errorf("base %d: prefix %d: focus calls %v (a window change is trex's alone)", base, k, fw)
			}
			if want != "" && c.win != want {
				t.Errorf("base %d: prefix %d: trex's window %s, want %s", base, k, c.win, want)
			}
			if want == "" && c.message != "can't find window: "+strconv.Itoa(k) {
				t.Errorf("base %d: prefix %d: message %q", base, k, c.message)
			}
			setWin(c, "w0")
		}
	}
}

// Changing base-index renumbers the windows at once (trex numbers them by
// position): the next frame's status line and title, #I and targets.
func TestBaseIndexRenumbers(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.dirty = false
	mustRun(t, c, "set -g base-index 3")
	if !c.dirty || c.statusModel().Base != 3 || c.titleString() != "work:3:one" || c.expandFormats("#I", "b1") != "4" {
		t.Errorf("after 3: dirty %v, base %d, title %q, #I %q", c.dirty, c.statusModel().Base, c.titleString(), c.expandFormats("#I", "b1"))
	}
	mustRun(t, c, "set -gu base-index", "setw -g pane-base-index 2")
	if c.statusModel().Base != 0 || c.expandFormats("#P", "b2") != "3" {
		t.Errorf("after -u: base %d, #P %q", c.statusModel().Base, c.expandFormats("#P", "b2"))
	}
	if got := runCmd(c, SrcPrompt, "select-pane -t .0"); got == nil || got.Error() != "can't find pane: 0" {
		t.Errorf("select-pane -t .0 with pane-base-index 2: %v", got)
	}
}
